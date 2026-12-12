package api

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"iglo/internal/video"
)

func writeJPEG(t *testing.T, width, height int) *os.File {
	t.Helper()
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "art.jpg")
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func TestEncodeArtworkAcceptsOriginalTMDBSizes(t *testing.T) {
	for _, size := range [][2]int{{2000, 3000}, {3840, 2160}, {4096, 4096}} {
		data, err := encodeArtwork(writeJPEG(t, size[0], size[1]), 320)
		if err != nil {
			t.Fatalf("%dx%d: %v", size[0], size[1], err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 320 {
			t.Fatalf("%dx%d: encoded %dx%d, %v", size[0], size[1], cfg.Width, cfg.Height, err)
		}
	}
}

func TestEncodeArtworkRejectsOversizedImages(t *testing.T) {
	for _, size := range [][2]int{{4097, 4097}, {8193, 100}} {
		if _, err := encodeArtwork(writeJPEG(t, size[0], size[1]), 320); !errors.Is(err, video.ErrArtworkMissing) {
			t.Fatalf("%dx%d: err = %v, want ErrArtworkMissing", size[0], size[1], err)
		}
	}
}

func TestEncodeArtworkRejectsFilesOver20MB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "huge.jpg")
	if err := os.WriteFile(path, make([]byte, maxArtworkBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := encodeArtwork(file, 320); !errors.Is(err, video.ErrArtworkMissing) {
		t.Fatalf("err = %v, want ErrArtworkMissing", err)
	}
}
