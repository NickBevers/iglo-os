package music

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NickBevers/iglo-remote/worker"
	"golang.org/x/text/unicode/norm"
)

var trackNumber = regexp.MustCompile(`^[0-9]{3}$`)

func audioExtension(ext string) bool {
	return slices.Contains([]string{".m4a", ".opus", ".mp3", ".flac", ".ogg", ".wav"}, ext)
}

func boundedFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxFile
}

func albumTracks(stage string, video bool) ([]string, error) {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return nil, err
	}
	var files []string
	seen := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		ext := filepath.Ext(name)
		number := strings.TrimSuffix(name, ext)
		if !trackNumber.MatchString(number) || (video && ext != ".mp4") || (!video && !audioExtension(ext)) {
			continue
		}
		if seen[number] || !boundedFile(filepath.Join(stage, name)) {
			return nil, errors.New("The album has a duplicate or invalid track")
		}
		seen[number] = true
		files = append(files, name)
	}
	if len(files) == 0 || len(files) > maxTracks {
		return nil, errors.New("The album must contain 1 to 50 valid tracks")
	}
	return files, nil
}

func publishDownload(ctx context.Context, stage, library string, job Job, meta *Metadata, mountOK func() bool, commit func(func() error) error) (string, error) {
	if meta == nil {
		meta = &Metadata{}
	}
	folder := "audio"
	if job.Video {
		folder = "videos"
	}
	folder = filepath.Join(folder, safeName(meta.Artist, "Unknown Artist"))
	fallback := sourceLabel(job.URL)
	if IsAlbum(job.URL) {
		tracks, err := albumTracks(stage, job.Video)
		if err != nil {
			return "", err
		}
		files := make([]worker.MediaFile, len(tracks))
		for i, name := range tracks {
			ext := filepath.Ext(name)
			number, _ := strconv.Atoi(strings.TrimSuffix(name, ext))
			title := ""
			if number > 0 && number <= len(meta.Tracks) {
				title = meta.Tracks[number-1]
			}
			title = safeName(title, fmt.Sprintf("Track %d", number))
			files[i] = worker.MediaFile{Source: name, Name: fmt.Sprintf("%02d %s%s", number, title, ext)}
		}
		return worker.PublishNamed(ctx, stage, library, folder, safeName(firstText(meta.Album, meta.Title), fallback), "", files, maxFile, mountOK, commit)
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return "", err
	}
	var file worker.MediaFile
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if strings.TrimSuffix(entry.Name(), ext) != "clip" || (job.Video && ext != ".mp4") || (!job.Video && !audioExtension(ext)) {
			continue
		}
		if file.Source != "" {
			return "", errors.New("The download produced multiple outputs")
		}
		file = worker.MediaFile{Source: entry.Name(), Name: entry.Name()}
	}
	if !boundedFile(filepath.Join(stage, file.Source)) {
		return "", errors.New("The download did not produce a valid media file")
	}
	return worker.PublishNamed(ctx, stage, library, folder, safeName(meta.Title, fallback), filepath.Ext(file.Source), []worker.MediaFile{file}, maxFile, mountOK, commit)
}

// Leave room for track numbers, extensions and collision suffixes.
func safeName(value, fallback string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, norm.NFC.String(value))
	name = strings.Trim(strings.TrimSpace(name), ". ")
	name = strings.TrimRight(limitText(name, 120), ". ")
	if name == "" {
		return fallback
	}
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimRight(stem, " ")
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
		return "_" + name
	}
	return name
}
