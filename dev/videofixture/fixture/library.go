// Package fixture builds a small local video catalogue.
package fixture

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"iglo/internal/video"
)

const ResumeFilm = "Long Beacon"

type Library struct {
	Root       string
	ConfigPath string
	Configs    []video.LibraryConfig
	HasMedia   bool
}

type entry struct {
	path, nfo       string
	art, hevc, long bool
}

func Build(ctx context.Context, dir, ffmpeg string) (Library, error) {
	lib := Library{
		Root: filepath.Join(dir, "media"), ConfigPath: filepath.Join(dir, "libraries.json"), HasMedia: ffmpeg != "",
		Configs: []video.LibraryConfig{
			{Name: "Movies", Kind: video.Movies, Folder: "Movies"},
			{Name: "Series", Kind: video.Series, Folder: "Series"},
			{Name: "Anime", Kind: video.Anime, Folder: "Anime"},
		},
	}
	entries := []entry{
		{"Movies/Glass Harbor (2024)/Glass Harbor (2024).mp4", "<movie><title>Glass Harbor</title><year>2024</year><uniqueid type=\"tmdb\">900001</uniqueid></movie>", true, false, false},
		{"Movies/Paper Moon (2025)/Paper Moon (2025).mkv", "<movie><title>Paper Moon</title><year>2025</year></movie>", false, true, false},
		{"Movies/Long Beacon (2026)/Long Beacon (2026).mp4", "<movie><title>Long Beacon</title><year>2026</year></movie>", true, false, true},
		{"Series/River Signal/Season 01/River Signal S01E01.mp4", "<episodedetails><title>Low Tide</title><season>1</season><episode>1</episode></episodedetails>", true, false, false},
		{"Series/River Signal/Season 02/River Signal S02E01-E02.mp4", "<episodedetails><title>First Light</title><season>2</season><episode>1</episode></episodedetails>\n<episodedetails><title>Last Light</title><season>2</season><episode>2</episode></episodedetails>", false, false, false},
		{"Anime/Kite Observatory/Kite Observatory - 012.mkv", "<episodedetails><title>Wind Map</title><absolute_number>12</absolute_number></episodedetails>", true, true, false},
		{"Anime/Kite Observatory/Kite Observatory - 013.mkv", "<episodedetails><title>Sky Map</title><absolute_number>13</absolute_number></episodedetails>", false, true, false},
	}
	for i, entry := range entries {
		path := filepath.Join(lib.Root, entry.path)
		dir := filepath.Dir(path)
		stem := strings.TrimSuffix(path, filepath.Ext(path))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return lib, err
		}
		if err := os.WriteFile(stem+".nfo", []byte(entry.nfo), 0600); err != nil {
			return lib, err
		}
		if err := os.WriteFile(stem+".en.srt", []byte("1\n00:00:00,500 --> 00:00:02,000\nHold the light steady.\n\n"), 0600); err != nil {
			return lib, err
		}
		if entry.art {
			for _, art := range []struct {
				suffix string
				w, h   int
			}{{"poster", 400, 600}, {"fanart", 640, 360}, {"thumb", 320, 180}} {
				if err := writeArt(stem+"-"+art.suffix+".jpg", art.w, art.h, i); err != nil {
					return lib, err
				}
			}
		}
	}
	for name, title := range map[string]string{"Series/River Signal": "River Signal", "Anime/Kite Observatory": "Kite Observatory"} {
		if err := os.WriteFile(filepath.Join(lib.Root, name, "tvshow.nfo"), []byte("<tvshow><title>"+title+"</title></tvshow>"), 0600); err != nil {
			return lib, err
		}
	}
	data, err := json.MarshalIndent(map[string]any{"share_id": "sh_videofixture", "share_label": "Videos", "libraries": lib.Configs}, "", "  ")
	if err != nil {
		return lib, err
	}
	if err := os.WriteFile(lib.ConfigPath, data, 0600); err != nil {
		return lib, err
	}
	if !lib.HasMedia {
		return lib, nil
	}
	avc, hevc, long := filepath.Join(dir, "fixture-avc.mp4"), filepath.Join(dir, "fixture-hevc.mkv"), filepath.Join(dir, "fixture-resume.mp4")
	for _, clip := range []struct{ path, codec, duration, source string }{
		{avc, "libx264", "4", "testsrc2=size=160x90:rate=12"},
		{hevc, "libx265", "4", "testsrc2=size=160x90:rate=12"},
		{long, "libx264", "90", "color=c=navy:size=160x90:rate=2"},
	} {
		if err := encodeClip(ctx, ffmpeg, clip.path, clip.codec, clip.duration, clip.source); err != nil {
			return lib, err
		}
	}
	for _, entry := range entries {
		source := avc
		switch {
		case entry.hevc:
			source = hevc
		case entry.long:
			source = long
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return lib, err
		}
		if err := os.WriteFile(filepath.Join(lib.Root, entry.path), data, 0600); err != nil {
			return lib, err
		}
	}
	return lib, nil
}

func encodeClip(ctx context.Context, ffmpeg, path, codec, duration, source string) error {
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", source,
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=24000",
		"-f", "lavfi", "-i", "sine=frequency=660:sample_rate=24000",
		"-t", duration, "-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", codec,
		"-threads", "1", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "16k", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fra",
	}
	if codec == "libx265" {
		args = append(args, "-x265-params", "pools=1:frame-threads=1:log-level=error")
	}
	out, err := exec.CommandContext(ctx, ffmpeg, append(args, path)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("encode %s fixture: %w\n%s", codec, err, out)
	}
	return nil
}

func writeArt(path string, width, height, index int) error {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x*180/width + index*8), G: uint8(y * 180 / height), B: 110, A: 255})
		}
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
