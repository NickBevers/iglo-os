package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func (s *Server) routes() {
	s.route("GET", "/health", public, "", func(r *request) error {
		r.json(200, map[string]any{"status": "ok", "api_version": 1})
		return nil
	})
	s.route("POST", "/pairing/start", public, "", s.pairStart)
	s.route("POST", "/pairing/poll", public, "", s.pairProof(false))
	s.route("POST", "/pairing/exchange", public, "", s.pairProof(true))
	s.route("GET", "/control/pairing/pending", control, "", s.pending)
	s.route("POST", "/control/pairing/approve", control, "", s.approve)
	s.route("GET", "/control/devices", control, "", s.devices)
	s.route("DELETE", "/control/devices/{device_id}", control, "", s.revoke)
	s.route("GET", "/control/viewers", control, "", s.viewers)
	s.route("PUT", "/control/viewers", control, "", s.saveViewer)
	s.route("POST", "/control/rescan", control, "", s.rescan)
	s.route("POST", "/control/import/preview", control, "", s.previewImport)
	s.route("POST", "/control/import", control, "", s.applyImport)
	s.route("GET", "/control/imports", control, "before", s.imports)
	s.route("DELETE", "/control/imports/{import_id}", control, "", s.rollbackImport)
	s.route("GET", "/control/status", control, "", s.status)

	s.catalogueRoute("/libraries", "", s.libraries)
	s.catalogueRoute("/libraries/{library_id}/browse", "limit cursor sort", s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		return s.store.Browse(r.Context(), r.scope, r.PathValue("library_id"), r.query.Get("sort"), p)
	}))
	s.catalogueRoute("/search", "limit cursor q", s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		term := strings.TrimSpace(r.query.Get("q"))
		if !utf8.ValidString(term) {
			return store.Page[video.Item]{}, video.ErrInvalidRequest
		}
		return s.store.Search(r.Context(), r.scope, term, p)
	}))
	s.catalogueRoute("/items/{item_id}", "", s.item)
	s.catalogueRoute("/series/{series_id}/seasons", "limit cursor", s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		return s.store.Seasons(r.Context(), r.scope, r.PathValue("series_id"), p)
	}))
	s.catalogueRoute("/seasons/{season_id}/episodes", "limit cursor", s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		return s.store.Episodes(r.Context(), r.scope, r.PathValue("season_id"), p)
	}))
	s.catalogueRoute("/libraries/{library_id}/recently-added", "limit cursor", s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		return s.store.RecentlyAdded(r.Context(), r.scope, r.PathValue("library_id"), p)
	}))
	s.catalogueRoute("/items/{item_id}/artwork/{kind}", "width rev", s.artwork)
	s.route("GET", "/continue-watching", device, "limit cursor", s.collection(s.store.ContinueWatching))
	s.route("GET", "/next-up", device, "limit cursor", s.collection(s.store.NextUp))
	s.route("POST", "/items/{item_id}/playback-info", device, "", s.playback)
	s.route("GET", "/streams/{stream_id}", device, "", s.stream)
	s.route("GET", "/subtitles/{subtitle_id}", device, "", s.subtitle)
	s.route("POST", "/items/{item_id}/progress", device, "", s.progress)
	s.route("POST", "/items/{item_id}/watched", device, "", s.watched(true))
	s.route("POST", "/items/{item_id}/unwatched", device, "", s.watched(false))
}

// Register each catalogue read on both listeners with its own scope.
func (s *Server) catalogueRoute(path, keys string, fn handler) {
	s.route(http.MethodGet, path, device, keys, fn)
	s.route(http.MethodGet, "/control/catalogue"+path, control, strings.TrimSpace(keys+" viewer_id"), func(r *request) error {
		viewer := r.query.Get("viewer_id")
		if viewer != "" && !validID(viewer) {
			return video.ErrInvalidRequest
		}
		scope, err := s.store.CatalogueScope(r.Context(), viewer)
		if err != nil {
			return err
		}
		r.scope = scope
		return fn(r)
	})
}

func (r *request) cached(tag string) bool {
	r.Header().Set("ETag", tag)
	r.Header().Set("Cache-Control", "private, no-cache")
	for _, value := range r.Request.Header.Values("If-None-Match") {
		for token := range strings.SplitSeq(value, ",") {
			token = strings.TrimSpace(token)
			if token == "*" || strings.TrimPrefix(token, "W/") == tag {
				r.WriteHeader(http.StatusNotModified)
				return true
			}
		}
	}
	return false
}

func (s *Server) libraries(r *request) error {
	p, err := s.store.Libraries(r.Context(), r.scope)
	if err == nil && !r.cached(strconv.Quote(p.Revision)) {
		r.json(200, p)
	}
	return err
}

func (s *Server) item(r *request) error {
	d, err := s.store.Item(r.Context(), r.scope, r.itemID)
	if err == nil && !r.cached(strconv.Quote(d.Revision)) {
		r.json(200, d)
	}
	return err
}

type pageQuery func(*request, store.PageRequest) (store.Page[video.Item], error)

func (s *Server) collection(fn func(context.Context, store.Scope, store.PageRequest) (store.Page[video.Item], error)) handler {
	return s.paged(func(r *request, p store.PageRequest) (store.Page[video.Item], error) {
		return fn(r.Context(), r.scope, p)
	})
}

func (s *Server) paged(fn pageQuery) handler {
	return func(r *request) error {
		p := store.PageRequest{Limit: 30, Cursor: r.query.Get("cursor")}
		if raw := r.query.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 100 || strings.HasPrefix(raw, "+") {
				return video.ErrInvalidRequest
			}
			p.Limit = n
		}
		result, err := fn(r, p)
		if err == nil && !r.cached(strconv.Quote(result.Revision)) {
			r.json(200, result)
		}
		return err
	}
}
