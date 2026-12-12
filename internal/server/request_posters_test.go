package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRequestPosterAllowlist(t *testing.T) {
	for _, raw := range []string{
		"https://image.tmdb.org/t/p/w342/poster.jpg",
		"https://artworks.thetvdb.com/banners/v4/series/100/posters/poster.jpg",
	} {
		if posterURL(raw) == nil {
			t.Errorf("rejected %q", raw)
		}
	}
	for _, raw := range []string{
		"http://image.tmdb.org/t/p/w342/poster.jpg",
		"https://image.tmdb.org.evil.test/t/p/w342/poster.jpg",
		"https://image.tmdb.org@evil.test/t/p/w342/poster.jpg",
		"https://evil.test@image.tmdb.org/t/p/w342/poster.jpg",
		"https://image.tmdb.org:443/t/p/w342/poster.jpg",
		"https://127.0.0.1/t/p/w342/poster.jpg",
		"https://image.tmdb.org/t/p/../poster.jpg",
		"https://image.tmdb.org/t/p/%2e%2e/poster.jpg",
		"https://image.tmdb.org/t/p/w342/poster.jpg?token=sample",
		"https://image.tmdb.org/t/p/w342/poster.jpg#fragment",
		"https://image.tmdb.org/another/path.jpg",
		"https://image.tmdb.org/t/p/" + strings.Repeat("x", 1024),
		"//artworks.thetvdb.com/banners/posters/poster.jpg",
	} {
		if posterURL(raw) != nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

type posterTransport func(*http.Request) (*http.Response, error)

func (f posterTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRequestPosterLimits(t *testing.T) {
	const jpeg = "\xff\xd8\xff"
	for _, test := range []struct {
		name, mime, body string
		length           int64
		status           int
		want             int
	}{
		{"valid image", "image/jpeg", jpeg, 3, 200, 200},
		{"wrong declared type", "text/html", jpeg, 3, 200, 404},
		{"wrong actual type", "image/jpeg", "<html>", 6, 200, 404},
		{"svg", "image/svg+xml", "<svg></svg>", 11, 200, 404},
		{"too large header", "image/jpeg", jpeg, maxPosterBytes + 1, 200, 404},
		{"too large stream", "image/jpeg", jpeg + strings.Repeat("x", maxPosterBytes), -1, 200, 404},
		{"redirect", "image/jpeg", jpeg, 3, 302, 404},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := newPosterProxy()
			calls := 0
			p.client.Transport = posterTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "image.tmdb.org" || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected upstream request: %s", r.URL)
				}
				h := http.Header{"Content-Type": {test.mime}}
				if test.status == 302 {
					h.Set("Location", "https://evil.test/poster.jpg")
				}
				return &http.Response{
					StatusCode: test.status, Header: h, ContentLength: test.length,
					Body: io.NopCloser(strings.NewReader(test.body)),
				}, nil
			})
			r := httptest.NewRequest(http.MethodGet, "/api/requests/poster?url="+url.QueryEscape("https://image.tmdb.org/t/p/w342/poster.jpg"), nil)
			r.Header.Set("Cookie", "test=1")
			w := httptest.NewRecorder()
			p.serve(w, r)
			if w.Code != test.want || calls != 1 {
				t.Fatalf("status %d, attempts %d", w.Code, calls)
			}
			if test.want == 200 {
				if w.Header().Get("Content-Type") != test.mime || w.Body.String() != test.body {
					t.Fatal("proxy changed the image")
				}
				w := httptest.NewRecorder()
				p.serve(w, r)
				if w.Code != 200 || calls != 1 {
					t.Fatal("proxy missed the cache")
				}
			}
		})
	}
}

func TestRequestPosterDisallowedHostDoesNotFetch(t *testing.T) {
	p := newPosterProxy()
	p.client.Transport = posterTransport(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected connection to %s", r.URL)
		return nil, fmt.Errorf("unexpected connection")
	})
	r := httptest.NewRequest(http.MethodGet, "/api/requests/poster?url=https://evil.test/poster.jpg", nil)
	w := httptest.NewRecorder()
	p.serve(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}
