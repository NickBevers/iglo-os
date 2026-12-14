package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"iglo/internal/videosvc"
)

func (fakeVideoRoutes) Catalogue(_ context.Context, path, query string) (json.RawMessage, error) {
	if path == "search" {
		return nil, &videosvc.Error{Status: 410, Code: "cursor_expired", Message: "Start again from the first page."}
	}
	return json.Marshal(map[string]string{"path": path, "query": query})
}

func (fakeVideoRoutes) CatalogueArtwork(_ context.Context, path, query, etag string, maxBytes int64) (videosvc.CatalogueImage, error) {
	if path != "items/it_film/artwork/primary" || query != "width=160&viewer_id=vwr_test" || maxBytes != maxPosterBytes {
		return videosvc.CatalogueImage{}, &videosvc.Error{Status: 400, Code: "invalid_request", Message: "Unexpected artwork request."}
	}
	return videosvc.CatalogueImage{Data: []byte("\xff\xd8\xffmock"), ETag: `"art-revision"`, NotModified: etag == `"art-revision"`}, nil
}

func TestVideoCatalogueManagerRoutes(t *testing.T) {
	s, _ := newTestServerWithOptions(t, func(o *Options) { o.Video = fakeVideoRoutes{} })
	cookie := login(t, s)
	prefix := s.URL + "/api/video/catalogue/"
	for _, path := range []string{
		"libraries", "libraries/lb_film/browse", "search", "items/it_film", "series/it_show/seasons",
		"seasons/it_season/episodes", "libraries/lb_film/recently-added", "items/it_film/artwork/primary",
	} {
		res := request(t, "GET", prefix+path, "", nil)
		if res.StatusCode != 401 {
			t.Errorf("%s without a session: %d", path, res.StatusCode)
		}
	}
	for _, test := range []struct {
		path     string
		status   int
		contains string
	}{
		{"libraries/lb_film/browse?viewer_id=vwr_test&limit=2", 200, `"query":"viewer_id=vwr_test\u0026limit=2"`},
		{"search?q=film&cursor=old", 410, `"code":"cursor_expired"`},
		{"items/%2e%2e%2fstatus", 404, `"code":"not_found"`},
		{"items/it_film/playback-info", 404, "not found"},
	} {
		res := request(t, "GET", prefix+test.path, "", cookie)
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != test.status || !strings.Contains(string(body), test.contains) {
			t.Errorf("%s: status %d, body %s, error %v", test.path, res.StatusCode, body, err)
		}
	}

	imageURL := prefix + "items/it_film/artwork/primary?width=160&viewer_id=vwr_test"
	res := request(t, "GET", imageURL, "", cookie)
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || string(body) != "\xff\xd8\xffmock" ||
		res.Header.Get("Content-Type") != "image/jpeg" || res.Header.Get("Content-Length") != "7" ||
		res.Header.Get("Cache-Control") != "private, no-cache" || res.Header.Get("ETag") != `"art-revision"` {
		t.Fatalf("artwork: status %d, headers %v, body %q, error %v", res.StatusCode, res.Header, body, err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, imageURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set("If-None-Match", `"art-revision"`)
	cached, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer cached.Body.Close()
	if cached.StatusCode != 304 || cached.Header.Get("ETag") != `"art-revision"` {
		t.Fatalf("conditional artwork: status %d, headers %v", cached.StatusCode, cached.Header)
	}
}
