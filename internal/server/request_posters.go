package server

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const maxPosterBytes = 2 << 20

type posterImage struct {
	data    []byte
	mime    string
	expires time.Time
}

type posterProxy struct {
	client *http.Client
	slots  chan struct{}
	mu     sync.Mutex
	bytes  int
	cache  map[string]posterImage
}

func newPosterProxy() *posterProxy {
	transport := &http.Transport{MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second}
	return &posterProxy{
		client: &http.Client{
			Transport: transport,
			Timeout:   6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		slots: make(chan struct{}, 4),
		cache: make(map[string]posterImage),
	}
}

// Radarr v6.4.4.10685 uses TMDB posters. Sonarr v4.0.20.3014 forwards
// SkyHook's TVDB image URLs. Checked on 2026-12-11.
func posterURL(raw string) *url.URL {
	if len(raw) > 1024 || strings.Contains(raw, "#") {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.RawPath != "" || path.Clean(u.Path) != u.Path {
		return nil
	}
	switch u.Host {
	case "image.tmdb.org":
		if strings.HasPrefix(u.Path, "/t/p/") {
			return u
		}
	case "artworks.thetvdb.com":
		if strings.HasPrefix(u.Path, "/banners/") {
			return u
		}
	}
	return nil
}

func (p *posterProxy) serve(w http.ResponseWriter, r *http.Request) {
	target := posterURL(r.URL.Query().Get("url"))
	if target == nil {
		http.NotFound(w, r)
		return
	}
	key := target.String()
	p.mu.Lock()
	image := p.cache[key]
	p.mu.Unlock()
	if time.Now().After(image.expires) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		select {
		case p.slots <- struct{}{}:
			defer func() { <-p.slots }()
		case <-ctx.Done():
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var err error
		image, err = p.fetch(ctx, target)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		p.mu.Lock()
		if p.bytes+len(image.data) > 8<<20 || len(p.cache) >= 64 {
			clear(p.cache)
			p.bytes = 0
		}
		p.bytes += len(image.data) - len(p.cache[key].data)
		p.cache[key] = image
		p.mu.Unlock()
	}
	w.Header().Set("Content-Type", image.mime)
	w.Header().Set("Cache-Control", "private, max-age=120")
	w.Write(image.data)
}

func (p *posterProxy) fetch(ctx context.Context, target *url.URL) (posterImage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return posterImage{}, err
	}
	req.Header.Set("Accept", "image/jpeg, image/png, image/webp")
	response, err := p.client.Do(req)
	if err != nil {
		return posterImage{}, err
	}
	defer response.Body.Close()
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK || response.ContentLength > maxPosterBytes ||
		(contentType != "image/jpeg" && contentType != "image/png" && contentType != "image/webp") {
		return posterImage{}, errors.New("invalid poster response")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxPosterBytes+1))
	if err != nil || len(data) > maxPosterBytes || http.DetectContentType(data) != contentType {
		return posterImage{}, errors.New("invalid poster image")
	}
	return posterImage{data, contentType, time.Now().Add(2 * time.Minute)}, nil
}
