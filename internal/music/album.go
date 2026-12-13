package music

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"iglo/internal/worker"
)

var trackNumber = regexp.MustCompile(`^[0-9]{3}$`)

func audioExtension(ext string) bool {
	return slices.Contains([]string{".m4a", ".opus", ".mp3", ".flac", ".ogg", ".wav"}, ext)
}

func boundedFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxFile
}

func publishAlbum(ctx context.Context, stage, library, folder, id string, video bool, mountOK func() bool) (string, error) {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return "", err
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
			return "", errors.New("The album has a duplicate or invalid track")
		}
		seen[number] = true
		files = append(files, name)
	}
	if len(files) == 0 || len(files) > maxTracks {
		return "", errors.New("The album must contain 1 to 50 valid tracks")
	}
	return worker.PublishFolder(ctx, stage, library, folder, id, files, maxFile, mountOK)
}
