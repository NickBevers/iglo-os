package api

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"strconv"

	"golang.org/x/image/draw"

	"iglo/internal/video"
)

func (s *Server) artwork(r *request) (err error) {
	kind := r.PathValue("kind")
	if kind != "primary" && kind != "backdrop" {
		return video.ErrNotFound
	}
	width := r.query.Get("width")
	switch width {
	case "160", "320", "640", "1280":
	default:
		return video.ErrInvalidRequest
	}
	if rev := r.query.Get("rev"); rev != "" && !validID(rev) {
		return video.ErrInvalidRequest
	}
	defer func() {
		if err != nil {
			r.Header().Del("ETag")
			r.Header().Del("Iglo-Artwork-Revision")
		}
	}()

	revision, err := s.store.ArtworkRevision(r.Context(), r.scope, r.itemID, kind)
	if err != nil {
		return err
	}
	var variant io.ReadCloser
	var size int64
	if revision != "" {
		key := artworkKey(revision, width)
		if artworkCached(r, revision, key) {
			return nil
		}
		if file, length := s.artworkCache.open(key); file != nil {
			variant, size = file, length
		}
	}
	if variant == nil {
		variant, size, err = s.generateArtwork(r, kind, width)
		if err != nil || variant == nil {
			return err
		}
	}
	defer variant.Close()
	writeArtwork(r, size, variant)
	return nil
}

func (s *Server) generateArtwork(r *request, kind, width string) (io.ReadCloser, int64, error) {
	select {
	case s.artworkSlots <- struct{}{}:
		defer func() { <-s.artworkSlots }()
	case <-r.Context().Done():
		return nil, 0, r.Context().Err()
	}

	file, revision, err := s.store.OpenArtwork(r.Context(), r.scope, r.itemID, kind)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	key := artworkKey(revision, width)
	if artworkCached(r, revision, key) {
		return nil, 0, nil
	}
	if cached, size := s.artworkCache.open(key); cached != nil {
		return cached, size, nil
	}
	pixels, _ := strconv.Atoi(width)
	data, err := encodeArtwork(file, pixels)
	if err != nil {
		return nil, 0, err
	}
	s.artworkCache.put(key, data)
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func artworkKey(revision, width string) string {
	return video.Revision("jpeg", [2]string{revision, width})
}

func artworkCached(r *request, revision, key string) bool {
	r.Header().Set("Iglo-Artwork-Revision", revision)
	return r.cached(strconv.Quote(key))
}

func writeArtwork(r *request, size int64, src io.Reader) {
	r.Header().Set("Content-Type", "image/jpeg")
	r.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	r.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(r, src)
	}
}

const maxArtworkBytes = 20 << 20

func encodeArtwork(file *os.File, width int) ([]byte, error) {
	before, err := file.Stat()
	if err != nil {
		return nil, video.ErrMediaChanged
	}
	// A 4K PNG backdrop can reach 15 MB, TMDB originals are usually under 5 MB.
	// Refuse larger files before reading them over the share.
	if before.Size() > maxArtworkBytes {
		return nil, video.ErrArtworkMissing
	}
	cfg, _, err := image.DecodeConfig(file)
	// Bound progressive JPEG coefficients, interlaced PNG pixels and row buffers.
	// Radarr and Sonarr copy original TMDB art: posters of 2000x3000 and
	// backdrops of 3840x2160 are common. At 4096x4096 a decode stays under
	// about 80 MB, and artworkSlots allows two at once in the 896 MB service.
	const maxPixels, maxDimension = 4096 * 4096, 8192
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxDimension ||
		cfg.Height > maxDimension || cfg.Width > maxPixels/cfg.Height {
		return nil, video.ErrArtworkMissing
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, video.Unavailable{Reason: "share_unreachable"}
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return nil, video.ErrArtworkMissing
	}
	after, err := file.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, video.ErrMediaChanged
	}
	var data bytes.Buffer
	if err := jpeg.Encode(&data, fitArtwork(src, width), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func fitArtwork(src image.Image, width int) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= width && h <= 2*width {
		return src
	}
	if w*2 >= h {
		w, h = width, max(1, h*width/w)
	} else {
		w, h = max(1, w*2*width/h), 2*width
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	// The Go project's x/image v0.47.0 uses BSD-3-Clause. Checked 2026-12-11.
	draw.ApproxBiLinear.Scale(out, out.Bounds(), src, bounds, draw.Src, nil)
	return out
}
