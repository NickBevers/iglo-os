package meta

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"iglo/internal/video"
)

const maxSidecar = 1 << 20

type NFO struct {
	Metadata video.Metadata
	Season   *int
	Episode  *int
	Absolute *int
}

type nfoXML struct {
	XMLName xml.Name
	Title   string `xml:"title"`
	Year    string `xml:"year"`
	Plot    string `xml:"plot"`
	Runtime string `xml:"runtime"`
	// Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 emit one element per genre. Checked 2026-12-14.
	Genres      []string `xml:"genre"`
	Season      string   `xml:"season"`
	Episode     string   `xml:"episode"`
	Absolute    string   `xml:"absolute_number"`
	AbsoluteDVD string   `xml:"absoluteNumber"`
	TMDB        string   `xml:"tmdbid"`
	TVDB        string   `xml:"tvdbid"`
	IMDB        string   `xml:"imdbid"`
	ID          string   `xml:"id"`
	IDs         []struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"uniqueid"`
}

var nfoRoot = regexp.MustCompile(`<(?:episodedetails|movie|tvshow|season)(?:\s|>)`)

// ReadNFO accepts both single entries and consecutive episode entries.
func ReadNFO(root *os.Root, path string) ([]NFO, error) {
	file, err := openSidecar(root, path, true)
	if err != nil || file == nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxSidecar+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSidecar {
		return nil, nil
	}
	start := nfoRoot.FindIndex(data)
	if start == nil {
		return nil, nil
	}
	decoder := xml.NewDecoder(strings.NewReader(string(data[start[0]:])))
	var result []NFO
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return result, nil
		}
		if err != nil {
			return nil, nil
		}
		if start, ok := token.(xml.StartElement); ok {
			var n nfoXML
			if err := decoder.DecodeElement(&n, &start); err != nil {
				return nil, nil
			}
			result = append(result, n.metadata())
		}
	}
}

func (n nfoXML) metadata() NFO {
	result := NFO{Metadata: video.Metadata{Title: strings.TrimSpace(n.Title), Year: positiveYear(n.Year),
		ProviderIDs: make(map[string]string)}, Season: nonnegative(n.Season), Episode: nonnegative(n.Episode),
		Absolute: nonnegative(n.Absolute)}
	if result.Absolute == nil {
		result.Absolute = nonnegative(n.AbsoluteDVD)
	}
	if plot := strings.TrimSpace(n.Plot); plot != "" {
		result.Metadata.Synopsis = &plot
	}
	if runtime, err := strconv.ParseInt(strings.SplitN(strings.TrimSpace(n.Runtime), " ", 2)[0], 10, 32); err == nil && runtime > 0 {
		result.Metadata.DurationMS = new(runtime * 60_000)
	}
	seenGenres := make(map[string]bool)
	for _, raw := range n.Genres {
		genre := strings.TrimSpace(raw)
		if genre != "" && !seenGenres[genre] {
			result.Metadata.Genres = append(result.Metadata.Genres, genre)
			seenGenres[genre] = true
		}
	}
	for provider, id := range map[string]string{"tmdb": n.TMDB, "tvdb": n.TVDB, "imdb": n.IMDB} {
		if id = strings.TrimSpace(id); id != "" {
			result.Metadata.ProviderIDs[provider] = id
		}
	}
	if id := strings.TrimSpace(n.ID); strings.HasPrefix(id, "tt") && result.Metadata.ProviderIDs["imdb"] == "" {
		result.Metadata.ProviderIDs["imdb"] = id
	}
	for _, entry := range n.IDs {
		provider := strings.ToLower(strings.TrimSpace(entry.Type))
		id := strings.TrimSpace(entry.Value)
		if id != "" && (provider == "tmdb" || provider == "tvdb" || provider == "imdb") {
			result.Metadata.ProviderIDs[provider] = id
		}
	}
	return result
}

func positiveYear(s string) *int {
	n := number(strings.TrimSpace(s))
	if n == nil || *n < 1800 || *n > 2999 {
		return nil
	}
	return n
}

func nonnegative(s string) *int {
	n := number(strings.TrimSpace(s))
	if n == nil || *n < 0 || *n > 999999 {
		return nil
	}
	return n
}

type LocalArt struct {
	video.Artwork
	Path  string
	Size  *int64
	MTime *int64
}

type LocalSubtitle struct {
	video.Track
	Path     string
	Revision string
}

// Artwork returns the first usable image per kind.
func Artwork(root *os.Root, primary, backdrop []string) ([]LocalArt, error) {
	result := make([]LocalArt, 0, 2)
	for _, candidates := range []struct {
		kind  string
		paths []string
	}{{"primary", primary}, {"backdrop", backdrop}} {
		for _, path := range candidates.paths {
			size, mtime, revision, err := artworkSource(root, path)
			if err != nil {
				return nil, err
			}
			if revision != "" {
				result = append(result, LocalArt{Artwork: video.Artwork{Kind: candidates.kind, Revision: revision}, Path: path, Size: &size, MTime: &mtime})
				break
			}
		}
	}
	return result, nil
}

func artworkSource(root *os.Root, path string) (int64, int64, string, error) {
	file, err := openSidecar(root, path, true)
	if err != nil || file == nil {
		return 0, 0, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, 0, "", err
	}
	revision, err := AssetRevision(file, false)
	if err != nil {
		return 0, 0, "", err
	}
	after, err := file.Stat()
	if err != nil {
		return 0, 0, "", err
	}
	if info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return 0, 0, "", video.ErrMediaChanged
	}
	return info.Size(), info.ModTime().UnixNano(), revision, nil
}

// AssetRevision validates a subtitle or fingerprints an artwork source.
func AssetRevision(f *os.File, subtitle bool) (string, error) {
	limit := int64(32 << 20)
	prefix := "ar_"
	if subtitle {
		limit, prefix = 8<<20, "sr_"
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() > limit || info.Size() == 0 {
		return "", nil
	}
	h := sha256.New()
	if subtitle {
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return "", err
		}
		if int64(len(data)) > limit || !utf8.Valid(data) {
			return "", nil
		}
		h.Write(data)
	} else {
		n, err := io.Copy(h, io.LimitReader(f, limit+1))
		if err != nil {
			return "", err
		}
		if n > limit {
			return "", nil
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(h.Sum(nil)), nil
}

func openSidecar(root *os.Root, path string, optional bool) (*os.File, error) {
	// Sidecars that are symlinks are ignored.
	info, err := root.Lstat(path)
	if optional && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	return root.Open(path)
}

func subtitleRevision(root *os.Root, path string) (string, error) {
	file, err := openSidecar(root, path, false)
	if err != nil || file == nil {
		return "", err
	}
	defer file.Close()
	return AssetRevision(file, true)
}

func Subtitles(root *os.Root, path string, entries []fs.DirEntry) ([]LocalSubtitle, error) {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var result []LocalSubtitle
	for _, entry := range entries {
		name := entry.Name()
		ext := filepath.Ext(name)
		format := strings.ToLower(strings.TrimPrefix(ext, "."))
		if format != "srt" && format != "ass" && format != "vtt" {
			continue
		}
		base := strings.TrimSuffix(name, ext)
		if base != stem && !strings.HasPrefix(base, stem+".") {
			continue
		}
		relative := filepath.Join(filepath.Dir(path), name)
		revision, err := subtitleRevision(root, relative)
		if err != nil {
			return nil, err
		}
		if revision == "" {
			continue
		}
		tr := video.Track{Codec: format, Format: format, Source: "external"}
		suffix := strings.TrimPrefix(strings.TrimPrefix(base, stem), ".")
		for _, part := range strings.Split(suffix, ".") {
			switch strings.ToLower(part) {
			case "forced":
				tr.Forced = true
			case "default":
				tr.Default = true
			default:
				if tr.Language == "" {
					tr.Language = languageTag(part)
				}
			}
		}
		result = append(result, LocalSubtitle{Track: tr, Path: relative, Revision: revision})
	}
	slices.SortFunc(result, func(a, b LocalSubtitle) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}
