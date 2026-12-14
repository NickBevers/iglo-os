package server

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"iglo/internal/videosvc"
)

var catalogueSegment = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)

func (s *server) registerVideoCatalogue(mux *http.ServeMux) {
	const prefix = "GET /api/video/catalogue/"
	slots := make(chan struct{}, 4)
	for _, pattern := range []string{
		"libraries", "libraries/{id}/browse", "search", "items/{id}",
		"series/{id}/seasons", "seasons/{id}/episodes", "libraries/{id}/recently-added",
		"items/{id}/artwork/{kind}",
	} {
		mux.Handle(prefix+pattern, s.requireSession(s.videoRoute(func(w http.ResponseWriter, r *http.Request) {
			id, kind := r.PathValue("id"), r.PathValue("kind")
			if strings.Contains(pattern, "{id}") && !catalogueSegment.MatchString(id) ||
				strings.Contains(pattern, "{kind}") && !catalogueSegment.MatchString(kind) {
				writeVideo(w, 0, nil, &videosvc.Error{Status: 404, Code: "not_found", Message: "The Video item was not found."})
				return
			}
			path := strings.NewReplacer("{id}", id, "{kind}", kind).Replace(pattern)
			if kind == "" {
				result, err := s.Video.Catalogue(r.Context(), path, r.URL.RawQuery)
				writeVideo(w, http.StatusOK, result, err)
				return
			}

			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-r.Context().Done():
				return
			}
			image, err := s.Video.CatalogueArtwork(r.Context(), path, r.URL.RawQuery, r.Header.Get("If-None-Match"), maxPosterBytes)
			if err != nil {
				writeVideo(w, 0, nil, err)
				return
			}
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Add("Vary", "Cookie")
			if image.ETag != "" {
				w.Header().Set("ETag", image.ETag)
			}
			if image.NotModified {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", strconv.Itoa(len(image.Data)))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = w.Write(image.Data)
		})))
	}
}
