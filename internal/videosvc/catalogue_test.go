package videosvc

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"iglo/internal/agent"
)

type catalogueTransport func(*http.Request) (*http.Response, error)

func (f catalogueTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCatalogueArtworkLimits(t *testing.T) {
	const limit = 16
	const jpeg = "\xff\xd8\xffmock"
	for _, tt := range []struct {
		name, mime, body string
		size             int64
		status           int
		code             string
	}{
		{"valid JPEG", "image/jpeg", jpeg, int64(len(jpeg)), 200, ""},
		{"oversized length", "image/jpeg", jpeg, limit + 1, 200, "bad_response"},
		{"oversized stream", "image/jpeg", jpeg + strings.Repeat("x", limit), -1, 200, "bad_response"},
		{"mismatched type", "image/jpeg", "<html>", -1, 200, "bad_response"},
		{"unexpected media", "text/html", jpeg, -1, 200, "bad_response"},
		{"missing artwork", "application/json", `{"error":{"code":"artwork_missing","message":"test-control"}}`, -1, 404, "artwork_missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			transport := catalogueTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.RequestURI() != "/api/v1/control/catalogue/items/it_film/artwork/primary?width=160" ||
					req.Header.Get("Authorization") != "Bearer test-control" || req.Header.Get("If-None-Match") != `"old"` {
					t.Error("Video did not receive the expected request")
				}
				return &http.Response{StatusCode: tt.status, ContentLength: tt.size,
					Header: http.Header{"Content-Type": {tt.mime}, "Etag": {`"new"`}},
					Body:   io.NopCloser(strings.NewReader(tt.body)),
				}, nil
			})
			s := Service{
				client: &Client{http: &http.Client{Transport: transport}},
				connection: ttlCache[agent.VideoConnection]{
					value:   agent.VideoConnection{Address: "192.168.1.220", Credential: "test-control"},
					expires: time.Now().Add(time.Minute),
				},
			}
			got, err := s.CatalogueArtwork(t.Context(), "items/it_film/artwork/primary", "width=160", `"old"`, limit)
			if tt.code == "" {
				if err != nil || string(got.Data) != jpeg || got.ETag != `"new"` {
					t.Fatalf("artwork %+v, error %v", got, err)
				}
				return
			}
			var failure *Error
			if !errors.As(err, &failure) || failure.Code != tt.code || strings.Contains(failure.Message, "test-control") {
				t.Fatalf("expected %s, got %v", tt.code, err)
			}
		})
	}
}

func TestCatalogueDistinguishesOldGuestFromMissingResource(t *testing.T) {
	for _, tt := range []struct {
		name, path, query, vary, code string
		status                        int
	}{
		{"old guest without viewer", "libraries", "", "", "control_route_missing", 502},
		{"old guest with viewer", "libraries", "viewer_id=vwr_nick", "", "control_route_missing", 502},
		{"unknown viewer", "libraries", "viewer_id=vwr_missing", "Authorization", "not_found", 404},
		{"unknown item", "items/it_missing", "", "Accept-Encoding, Authorization", "not_found", 404},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := Client{http: &http.Client{Transport: catalogueTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/v1/control/catalogue/"+tt.path || req.URL.RawQuery != tt.query {
					t.Errorf("unexpected catalogue request %s", req.URL.RequestURI())
				}
				headers := make(http.Header)
				if tt.vary != "" {
					headers.Set("Vary", tt.vary)
				}
				return &http.Response{StatusCode: 404, Header: headers,
					Body: io.NopCloser(strings.NewReader(`{"error":{"code":"not_found","message":"The requested resource was not found."}}`)),
				}, nil
			})}}
			guest := agent.VideoConnection{Address: "192.168.1.220", Credential: "test-control"}
			err := client.call(t.Context(), guest, "GET", cataloguePath(tt.path, tt.query), nil, new(any))
			var failure *Error
			if !errors.As(err, &failure) || failure.Code != tt.code || failure.Status != tt.status {
				t.Fatalf("expected %d %s, got %v", tt.status, tt.code, err)
			}
			if tt.status == 502 && !strings.Contains(failure.Message, "Update Video from Apps.") {
				t.Fatalf("missing update message: %s", failure.Message)
			}
		})
	}
}
