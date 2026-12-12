package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"iglo/internal/agent"
	"iglo/internal/requests"
)

type mediaRequestAgent interface {
	SearchMediaRequests(context.Context, int, requests.Search) ([]requests.Title, error)
	AddMediaRequest(context.Context, int, requests.Add) (requests.AddResult, error)
	ListMediaRequests(context.Context, int) ([]requests.Title, error)
}

type cachedRequestTitles struct {
	titles  []requests.Title
	expires time.Time
}

type requestCache struct {
	mu      sync.Mutex
	entries map[string]cachedRequestTitles
	version uint64
	fetches singleflight.Group
}

func (c *requestCache) get(ctx context.Context, key string, ttl time.Duration, load func(context.Context) ([]requests.Title, error)) ([]requests.Title, error) {
	c.mu.Lock()
	entry := c.entries[key]
	version := c.version
	c.mu.Unlock()
	if time.Now().Before(entry.expires) {
		return entry.titles, nil
	}

	result := c.fetches.DoChan(fmt.Sprintf("%d:%s", version, key), func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 42*time.Second)
		defer cancel()
		titles, err := load(ctx)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.version == version {
			if len(c.entries) >= 48 || c.entries == nil {
				c.entries = make(map[string]cachedRequestTitles)
			}
			c.entries[key] = cachedRequestTitles{titles, time.Now().Add(ttl)}
		}
		return titles, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-result:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.([]requests.Title), nil
	}
}

func (c *requestCache) invalidate() {
	c.mu.Lock()
	clear(c.entries)
	c.version++
	c.mu.Unlock()
}

func (s *server) registerRequests(mux *http.ServeMux) {
	mux.Handle("GET /api/requests/search", s.requireSession(http.HandlerFunc(s.searchRequests)))
	mux.Handle("GET /api/requests", s.requireSession(http.HandlerFunc(s.listRequests)))
	mux.Handle("POST /api/requests", s.requireSession(http.HandlerFunc(s.addRequest)))
	mux.Handle("GET /api/requests/poster", s.requireSession(http.HandlerFunc(s.requestPosters.serve)))
}

func (s *server) requestGuest(w http.ResponseWriter, r *http.Request) (mediaRequestAgent, int, bool) {
	a, ok := s.Agent.(mediaRequestAgent)
	if !ok || s.Proxmox == nil {
		writeError(w, http.StatusServiceUnavailable, "The host agent is unavailable.")
		return nil, 0, false
	}
	resources, err := s.Proxmox.Resources(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "Could not find the media stack.")
		return nil, 0, false
	}
	// Match the managed guest selection used by Shrink and media settings.
	for _, guest := range resources {
		tags := strings.Split(guest.Tags, ";")
		if guest.Type != "lxc" || guest.Template == 1 || !slices.Contains(tags, "iglo") || !slices.Contains(tags, agent.MediaStackApp) {
			continue
		}
		if guest.Status != "running" {
			writeError(w, http.StatusConflict, "Start the media stack to use Requests.")
			return nil, 0, false
		}
		return a, guest.VMID, true
	}
	writeError(w, http.StatusConflict, "Install the media stack from Apps to use Requests.")
	return nil, 0, false
}

func (s *server) searchRequests(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	in := requests.Search{Kind: requests.Kind(query.Get("kind")), Query: query.Get("q")}
	if err := in.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, id, ok := s.requestGuest(w, r)
	if !ok {
		return
	}
	key := fmt.Sprintf("%d:%s:%s", id, in.Kind, in.Query)
	titles, err := s.requests.get(r.Context(), key, 25*time.Second, func(ctx context.Context) ([]requests.Title, error) {
		titles, err := a.SearchMediaRequests(ctx, id, in)
		for index := range titles {
			remote := titles[index].Poster
			titles[index].Poster = ""
			if poster := posterURL(remote); poster != nil {
				if poster.Host == "image.tmdb.org" {
					poster.Path = strings.Replace(poster.Path, "/t/p/original/", "/t/p/w342/", 1)
				}
				titles[index].Poster = "/api/requests/poster?url=" + url.QueryEscape(poster.String())
			}
		}
		return titles, err
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "Search failed. Check that the media stack is updated and running.")
		return
	}
	writeJSON(w, http.StatusOK, titles)
}

func (s *server) addRequest(w http.ResponseWriter, r *http.Request) {
	var in requests.Add
	if requests.Decode(http.MaxBytesReader(w, r.Body, requests.BodyLimit), &in) != nil {
		writeError(w, http.StatusBadRequest, "Invalid media request.")
		return
	}
	if err := in.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, id, ok := s.requestGuest(w, r)
	if !ok {
		return
	}
	result, err := a.AddMediaRequest(r.Context(), id, in)
	s.requests.invalidate()
	if err != nil {
		writeError(w, http.StatusBadGateway, "Request failed. Check that the media stack is updated and running.")
		return
	}
	if result.Duplicate {
		writeError(w, http.StatusConflict, "This title is already in Sonarr or Radarr.")
		return
	}
	if result.Problem != "" {
		writeError(w, http.StatusUnprocessableEntity, result.Problem)
		return
	}

	result.Title.Poster = ""
	writeJSON(w, http.StatusCreated, result.Title)
}

func (s *server) listRequests(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.requestGuest(w, r)
	if !ok {
		return
	}
	titles, err := s.requests.get(r.Context(), fmt.Sprintf("%d:list", id), 10*time.Second, func(ctx context.Context) ([]requests.Title, error) {
		return a.ListMediaRequests(ctx, id)
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "Could not load requests. Check that the media stack is updated and running.")
		return
	}
	writeJSON(w, http.StatusOK, titles)
}
