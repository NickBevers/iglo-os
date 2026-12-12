package arr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

func TestVideoArtwork(t *testing.T) {
	tests := []struct {
		app        string
		command    string
		fields     []string
		otherField string
	}{
		{"sonarr", "RescanSeries", []string{"seriesMetadata", "episodeMetadata", "seriesImages", "seasonImages", "episodeImages"}, "episodeImageThumb"},
		{"radarr", "RescanMovie", []string{"movieMetadata", "movieImages"}, "useMovieNfo"},
	}
	for _, app := range tests {
		t.Run(app.app, func(t *testing.T) {
			for _, initial := range []string{"absent", "disabled", "incomplete", "enabled"} {
				t.Run(initial, func(t *testing.T) {
					f := &fakeMetadata{t: t, command: app.command, method: http.MethodPut,
						required: app.fields, otherField: app.otherField}
					if initial == "absent" {
						f.method = http.MethodPost
					} else {
						f.kodi = f.schema(initial != "disabled", initial != "incomplete")
						f.kodi["id"], f.kodi["name"] = 17, "Existing Kodi"
					}
					server := httptest.NewServer(f)
					defer server.Close()
					s := newServarr(app.app, server.URL, "v3", "metadata-fixture", server.Client())
					for range 2 {
						if err := s.setVideoArtwork(t.Context(), app.command, false, app.fields...); err != nil {
							t.Fatal(err)
						}
					}
					f.mu.Lock()
					defer f.mu.Unlock()
					wantWrites := 1
					if initial == "enabled" {
						wantWrites = 0
					}
					if f.saves != wantWrites || f.rescans != wantWrites {
						t.Fatalf("saves = %d, rescans = %d, want %d each", f.saves, f.rescans, wantWrites)
					}
				})
			}
		})
	}
}

func TestVideoArtworkRetriesFailedBackfill(t *testing.T) {
	sonarr := &fakeMetadata{
		t: t, command: "RescanSeries", method: http.MethodPost, otherField: "episodeImageThumb",
		required:        []string{"seriesMetadata", "episodeMetadata", "seriesImages", "seasonImages", "episodeImages"},
		failFirstRescan: true,
	}
	radarr := &fakeMetadata{
		t: t, command: "RescanMovie", method: http.MethodPost, otherField: "useMovieNfo",
		required: []string{"movieMetadata", "movieImages"},
	}
	sonarrServer, radarrServer := httptest.NewServer(sonarr), httptest.NewServer(radarr)
	defer sonarrServer.Close()
	defer radarrServer.Close()
	cfg := RescanConfig{
		Endpoints:    Endpoints{Sonarr: sonarrServer.URL, Radarr: radarrServer.URL},
		SonarrAPIKey: "metadata-fixture", RadarrAPIKey: "metadata-fixture",
	}
	first, err := SetVideoArtwork(t.Context(), cfg, VideoArtworkRetry{})
	if err == nil || first.Enabled || !first.Warning || first.Retry != (VideoArtworkRetry{Sonarr: true}) {
		t.Fatalf("failed backfill should require attention and a Sonarr retry: %+v, %v", first, err)
	}
	for _, retry := range []VideoArtworkRetry{first.Retry, {}} {
		next, err := SetVideoArtwork(t.Context(), cfg, retry)
		if err != nil || !next.Enabled || next.Warning || next.Retry != (VideoArtworkRetry{}) {
			t.Fatalf("successful backfill should clear the retry: %+v, %v", next, err)
		}
	}
	sonarr.mu.Lock()
	defer sonarr.mu.Unlock()
	radarr.mu.Lock()
	defer radarr.mu.Unlock()
	if sonarr.saves != 1 || sonarr.rescans != 2 || radarr.saves != 1 || radarr.rescans != 1 {
		t.Fatalf("Sonarr saves and rescans = %d, %d; Radarr = %d, %d",
			sonarr.saves, sonarr.rescans, radarr.saves, radarr.rescans)
	}
}

type fakeMetadata struct {
	mu              sync.Mutex
	t               *testing.T
	command         string
	method          string
	required        []string
	otherField      string
	kodi            map[string]any
	saves           int
	rescans         int
	failFirstRescan bool
}

func (f *fakeMetadata) schema(enabled, complete bool) map[string]any {
	fields := []any{map[string]any{"name": f.otherField, "value": false}}
	for i, field := range f.required {
		fields = append(fields, map[string]any{"name": field, "value": complete || i > 0})
	}
	return map[string]any{
		"id": 0, "implementation": "XbmcMetadata", "configContract": "XbmcMetadataSettings",
		"enable": enabled, "fields": fields,
	}
}

func (f *fakeMetadata) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const collection = "/api/v3/metadata"
	if r.Header.Get("X-Api-Key") != "metadata-fixture" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET " + collection:
		entries := []map[string]any{{"id": 3, "name": "Kodi Artwork", "implementation": "OtherMetadata", "enable": true}}
		if f.kodi != nil {
			entries = append(entries, f.kodi)
		}
		_ = json.NewEncoder(w).Encode(entries)
	case "GET " + collection + "/schema":
		_ = json.NewEncoder(w).Encode([]map[string]any{f.schema(false, false)})
	case "POST " + collection, "PUT " + collection + "/17":
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			f.t.Errorf("metadata payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		name := "Existing Kodi"
		id := float64(17)
		if f.method == http.MethodPost {
			name, id = "Kodi (XBMC) / Emby", 0
		}
		want := f.schema(true, true)
		want["id"], want["name"] = id, name
		if r.Method != f.method || !reflect.DeepEqual(payload, want) {
			f.t.Errorf("unexpected metadata write: %s %+v, want %s %+v", r.Method, payload, f.method, want)
		}
		payload["id"] = 17
		f.kodi = payload
		f.saves++
	case "POST /api/v3/command":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]any{"name": f.command}) {
			f.t.Errorf("expected a rescan of all titles: %+v, %v", body, err)
		}
		if f.saves != 1 || f.kodi["enable"] != true {
			f.t.Error("rescan ran before the provider was enabled")
		}
		f.rescans++
		if f.failFirstRescan && f.rescans == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	default:
		f.t.Errorf("unexpected metadata API call: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}
