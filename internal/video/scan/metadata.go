package scan

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/store"
)

type inspected struct {
	file store.ScanFile
	name meta.Name
}

func (s *Scanner) inspectFile(ctx context.Context, b binding, root *os.Root, c candidate, entries []fs.DirEntry, singleFilm bool, probed, failed *atomic.Int64) (inspected, error) {
	name := meta.ParseName(c.path, b.kind)
	fp := store.Fingerprint{Size: c.info.Size(), MTime: c.info.ModTime().UnixNano()}
	record, err := s.probe(ctx, b, root, c, fp, probed, failed)
	if err != nil {
		return inspected{}, err
	}
	if record.Media != nil && record.Tags.DurationMS == nil {
		record.Tags.DurationMS = record.Media.DurationMS
	}
	subtitles, err := meta.Subtitles(root, c.path, entries)
	if err != nil {
		return inspected{}, errEntry
	}
	f := store.ScanFile{Path: c.path, Fingerprint: fp, Probe: record, Subtitles: subtitles, MoveEligible: true}
	stem := strings.TrimSuffix(c.path, filepath.Ext(c.path))
	dir := filepath.Dir(c.path)
	nfo, err := meta.ReadNFO(root, stem+".nfo")
	if err != nil {
		return inspected{}, errEntry
	}
	if b.kind.Films() {
		if len(nfo) == 0 && singleFilm {
			nfo, err = meta.ReadNFO(root, filepath.Join(dir, "movie.nfo"))
			if err != nil {
				return inspected{}, errEntry
			}
		}
		identity := store.Identity(name.Title, decimal(name.Year))
		info := pickNFO(nfo).Metadata.WithFallback(record.Tags).WithFallback(video.Metadata{Title: name.Title, Year: name.Year})
		art, err := meta.Artwork(root,
			artPaths(dir, filepath.Base(stem)+"-poster", "poster", "folder", filepath.Base(stem)+"-thumb"),
			artPaths(dir, filepath.Base(stem)+"-fanart", "fanart", "backdrop"))
		if err != nil {
			return inspected{}, errEntry
		}
		f.Identity = identity
		f.Items = []store.ScanItem{{Identity: identity, Kind: video.FilmItem, Metadata: info, Artwork: art}}
		return inspected{file: f, name: name}, nil
	}

	series := store.Identity("series", name.SeriesTitle, decimal(name.SeriesYear))
	identities := make([]string, 0, len(name.Episodes))
	art, err := meta.Artwork(root, artPaths(dir, filepath.Base(stem)+"-thumb"), artPaths(dir, filepath.Base(stem)+"-fanart"))
	if err != nil {
		return inspected{}, errEntry
	}
	for idx, episode := range name.Episodes {
		var identity string
		switch {
		case episode.Season != nil && episode.Number != nil:
			identity = store.Identity(series, "episode", decimal(episode.Season), decimal(episode.Number))
		case episode.Absolute != nil:
			identity = store.Identity(series, "absolute", decimal(episode.Absolute))
		default:
			identity = store.Identity(series, "unknown", decimal(episode.Season), episode.Title)
			f.MoveEligible = false
		}
		identities = append(identities, identity)
		sidecar := episodeNFO(nfo, episode, idx, len(name.Episodes))
		tags := record.Tags
		if len(name.Episodes) > 1 {
			// A file tag describes the file and cannot identify each episode.
			tags = video.Metadata{}
		}
		info := sidecar.Metadata.WithFallback(tags).WithFallback(video.Metadata{Title: episode.Title})
		season, num, absolute := episode.Season, episode.Number, episode.Absolute
		if sidecar.Season != nil {
			season = sidecar.Season
		}
		if sidecar.Episode != nil {
			num = sidecar.Episode
		}
		if sidecar.Absolute != nil {
			absolute = sidecar.Absolute
		}
		f.Items = append(f.Items, store.ScanItem{Identity: identity, Kind: video.EpisodeItem, Metadata: info, Artwork: art,
			SeriesKey: series, Season: season, Episode: num, Absolute: absolute,
			Synthetic: (season == nil || num == nil) && absolute != nil && (season == nil || *season != 0)})
	}
	slices.Sort(identities)
	f.Identity = store.Identity(identities...)
	return inspected{file: f, name: name}, nil
}

func decimal(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

func pickNFO(entries []meta.NFO) meta.NFO {
	if len(entries) > 0 {
		return entries[0]
	}
	return meta.NFO{}
}

func episodeNFO(entries []meta.NFO, episode meta.Episode, index, count int) meta.NFO {
	for _, entry := range entries {
		if episode.Number != nil && entry.Episode != nil && *episode.Number == *entry.Episode &&
			(entry.Season == nil || episode.Season == nil || *entry.Season == *episode.Season) {
			return entry
		}
		if episode.Absolute != nil && entry.Absolute != nil && *episode.Absolute == *entry.Absolute {
			return entry
		}
	}
	if len(entries) == count {
		return entries[index]
	}
	if len(entries) == 1 && index == 0 && entries[0].Episode == nil && entries[0].Absolute == nil {
		return entries[0]
	}
	return meta.NFO{}
}

func artPaths(dir string, bases ...string) []string {
	var paths []string
	for _, base := range bases {
		for _, extension := range []string{".jpg", ".jpeg", ".png", ".JPG", ".PNG"} {
			paths = append(paths, filepath.Join(dir, base+extension))
		}
	}
	return paths
}

func buildUpdate(ctx context.Context, root *os.Root, files []inspected, progress func()) (store.ScanUpdate, error) {
	update := store.ScanUpdate{Files: make([]store.ScanFile, 0, len(files))}
	seriesFolders := map[string]meta.Name{}
	realSeason := map[string]bool{}
	for _, entry := range files {
		for _, episode := range entry.file.Items {
			if episode.Kind != video.EpisodeItem {
				continue
			}
			seriesFolders[episode.SeriesKey] = entry.name
			if entry.name.SeasonFolder || !episode.Synthetic && episode.Season != nil {
				realSeason[episode.SeriesKey] = true
			}
		}
	}
	for series, name := range seriesFolders {
		if err := ctx.Err(); err != nil {
			return store.ScanUpdate{}, err
		}
		item, err := seriesMetadata(root, series, name)
		progress()
		if err != nil {
			return store.ScanUpdate{}, errEntry
		}
		update.Parents = append(update.Parents, item)
	}
	slices.SortFunc(update.Parents, func(a, b store.ScanItem) int { return strings.Compare(a.Identity, b.Identity) })
	seasons := map[string]bool{}
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return store.ScanUpdate{}, err
		}
		for i := range entry.file.Items {
			episode := &entry.file.Items[i]
			if episode.Kind != video.EpisodeItem {
				continue
			}
			number := decimal(episode.Season)
			if episode.Synthetic {
				number = "absolute"
			}
			key := store.Identity(episode.SeriesKey, "season", number)
			episode.SeasonKey = key
			if seasons[key] {
				continue
			}
			seasons[key] = true
			season, err := seasonMetadata(root, key, *episode, entry.name, realSeason[episode.SeriesKey])
			progress()
			if err != nil {
				return store.ScanUpdate{}, errEntry
			}
			update.Parents = append(update.Parents, season)
		}
		update.Files = append(update.Files, entry.file)
	}
	return update, nil
}

func seriesMetadata(root *os.Root, key string, name meta.Name) (store.ScanItem, error) {
	item := store.ScanItem{Kind: video.SeriesItem, Identity: key, Metadata: video.Metadata{Title: name.SeriesTitle, Year: name.SeriesYear}}
	if name.SeriesDir == "." {
		return item, nil
	}
	nfo, err := meta.ReadNFO(root, filepath.Join(name.SeriesDir, "tvshow.nfo"))
	if err != nil {
		return item, err
	}
	item.Metadata = pickNFO(nfo).Metadata.WithFallback(item.Metadata)
	item.Metadata.DurationMS = nil
	item.Artwork, err = meta.Artwork(root, artPaths(name.SeriesDir, "poster", "folder"), artPaths(name.SeriesDir, "fanart", "backdrop"))
	return item, err
}

func seasonMetadata(root *os.Root, key string, ep store.ScanItem, name meta.Name, hasReal bool) (store.ScanItem, error) {
	item := store.ScanItem{Kind: video.SeasonItem, Identity: key, SeriesKey: ep.SeriesKey, Season: ep.Season, Synthetic: ep.Synthetic}
	if ep.Synthetic {
		item.Season = nil
		if !hasReal {
			item.Season = new(1)
		}
		item.Metadata.Title = "Episodes"
		return item, nil
	}
	if ep.Season == nil {
		item.Metadata.Title = "Episodes"
		return item, nil
	}
	if *ep.Season == 0 {
		item.Metadata.Title = "Specials"
	} else {
		item.Metadata.Title = "Season " + decimal(ep.Season)
	}
	nfo, err := meta.ReadNFO(root, filepath.Join(name.SeasonDir, "season.nfo"))
	if err != nil {
		return item, err
	}
	item.Metadata = pickNFO(nfo).Metadata.WithFallback(item.Metadata)
	item.Metadata.DurationMS = nil
	n := decimal(ep.Season)
	if len(n) == 1 {
		n = "0" + n
	}
	primary := artPaths(name.SeriesDir, "season"+n+"-poster", "season-"+n+"-poster")
	if *ep.Season == 0 {
		primary = append(primary, artPaths(name.SeriesDir, "season-specials-poster")...)
	}
	var backdrop []string
	if name.SeasonDir != name.SeriesDir {
		primary = append(artPaths(name.SeasonDir, "poster", "folder"), primary...)
		backdrop = artPaths(name.SeasonDir, "fanart", "backdrop")
	}
	item.Artwork, err = meta.Artwork(root, primary, backdrop)
	return item, err
}
