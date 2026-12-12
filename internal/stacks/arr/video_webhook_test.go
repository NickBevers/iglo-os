package arr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"

	"iglo/internal/video"
)

func TestVideoWebhookConnections(t *testing.T) {
	sonarr := &fakeNotifications{t: t, app: "Sonarr", entries: jellyfinNotification(), nextID: 2}
	radarr := &fakeNotifications{t: t, app: "Radarr", entries: jellyfinNotification(), nextID: 2}
	sonarrServer := httptest.NewServer(sonarr)
	radarrServer := httptest.NewServer(radarr)
	defer sonarrServer.Close()
	defer radarrServer.Close()
	cfg := RescanConfig{
		Endpoints:    Endpoints{Sonarr: sonarrServer.URL, Radarr: radarrServer.URL},
		SonarrAPIKey: "Sonarr-fixture", RadarrAPIKey: "Radarr-fixture",
	}
	apps := []*fakeNotifications{sonarr, radarr}
	checkConnections := func(address, token string) {
		t.Helper()
		for _, app := range apps {
			app.mu.Lock()
			defer app.mu.Unlock()
			if len(app.entries) != 2 || app.entries["1"]["name"] != "Jellyfin" || app.entries["2"]["name"] != videoNotificationName {
				t.Fatalf("%s expected Jellyfin and a single Iglo Video connection with ID 2", app.app)
			}
			videoEntry := app.entries["2"]
			for _, name := range app.events() {
				if videoEntry[name] != true {
					t.Errorf("%s flag %s is off", app.app, name)
				}
			}
			fields := make(map[string]any)
			for _, row := range videoEntry["fields"].([]any) {
				field := row.(map[string]any)
				fields[field["name"].(string)] = field["value"]
			}
			if fields["method"] != float64(1) || fields["url"] != "http://"+address+":8793"+video.WebhookPath {
				t.Errorf("%s did not set the POST destination", app.app)
			}
			headers := fields["headers"].([]any)
			if len(headers) != 1 || headers[0].(map[string]any)["key"] != video.WebhookHeader || headers[0].(map[string]any)["value"] != token {
				t.Errorf("%s did not set the webhook header", app.app)
			}
		}
	}
	for i, ip := range []string{"192.168.10.11", "192.168.10.12"} {
		token := strings.Repeat(string(rune('a'+i)), 64)
		if err := SetVideoWebhook(t.Context(), cfg, netip.MustParseAddr(ip), token); err != nil {
			t.Fatal(err)
		}
		checkConnections(ip, token)
	}

	for range 2 {
		if err := SetVideoWebhook(t.Context(), cfg, netip.Addr{}, ""); err != nil {
			t.Fatal(err)
		}
		for _, app := range apps {
			app.mu.Lock()
			original := len(app.entries) == 1 && app.entries["1"]["implementation"] == "MediaBrowser" && app.entries["1"]["onDownload"] == true
			app.mu.Unlock()
			if !original {
				t.Fatalf("%s expected only the original Jellyfin connection", app.app)
			}
		}
	}
}

func TestVideoWebhookRollsBackPartialConnect(t *testing.T) {
	sonarr := &fakeNotifications{t: t, app: "Sonarr", entries: jellyfinNotification(), nextID: 2}
	radarr := &fakeNotifications{t: t, app: "Radarr", entries: jellyfinNotification(), nextID: 2, fail: true}
	sonarrServer := httptest.NewServer(sonarr)
	radarrServer := httptest.NewServer(radarr)
	defer sonarrServer.Close()
	defer radarrServer.Close()
	cfg := RescanConfig{
		Endpoints:    Endpoints{Sonarr: sonarrServer.URL, Radarr: radarrServer.URL},
		SonarrAPIKey: "Sonarr-fixture", RadarrAPIKey: "Radarr-fixture",
	}
	if err := SetVideoWebhook(t.Context(), cfg, netip.MustParseAddr("192.168.10.11"), strings.Repeat("a", 64)); err == nil {
		t.Fatal("expected Radarr setup to fail")
	}
	sonarr.mu.Lock()
	defer sonarr.mu.Unlock()
	if sonarr.nextID != 3 || len(sonarr.entries) != 1 || sonarr.entries["1"]["implementation"] != "MediaBrowser" {
		t.Fatal("the successful Sonarr insert was not rolled back without touching Jellyfin")
	}
}

type fakeNotifications struct {
	mu      sync.Mutex
	t       *testing.T
	app     string
	entries map[string]map[string]any
	nextID  int
	fail    bool
}

func jellyfinNotification() map[string]map[string]any {
	return map[string]map[string]any{"1": {
		"id": 1, "name": "Jellyfin", "implementation": "MediaBrowser", "onDownload": true,
	}}
}

func (f *fakeNotifications) events() []string {
	common := []string{"onDownload", "onUpgrade", "onRename"}
	if f.app == "Sonarr" {
		return append(common, "onSeriesDelete", "onEpisodeFileDelete")
	}
	return append(common, "onMovieDelete", "onMovieFileDelete")
}

func (f *fakeNotifications) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const collection = "/api/v3/notification"
	if r.Header.Get("X-Api-Key") != f.app+"-fixture" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == collection:
		entries := make([]map[string]any, 0, len(f.entries))
		for _, entry := range f.entries {
			entries = append(entries, entry)
		}
		_ = json.NewEncoder(w).Encode(entries)
	case r.Method == http.MethodGet && r.URL.Path == collection+"/schema":
		schema := map[string]any{"implementation": "Webhook", "configContract": "WebhookSettings"}
		for _, event := range f.events() {
			schema[event] = false
		}
		var fields []map[string]any
		for _, field := range []string{"url", "method", "headers", "username", "password"} {
			fields = append(fields, map[string]any{"name": field})
		}
		schema["fields"] = fields
		_ = json.NewEncoder(w).Encode([]map[string]any{schema})
	case r.Method == http.MethodPost && r.URL.Path == collection:
		if f.fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var entry map[string]any
		if json.NewDecoder(r.Body).Decode(&entry) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		entry["id"] = f.nextID
		f.entries[strconv.Itoa(f.nextID)] = entry
		f.nextID++
		w.WriteHeader(http.StatusCreated)
	case r.URL.Path == collection+"/2" && f.entries["2"] != nil:
		switch r.Method {
		case http.MethodPut:
			var entry map[string]any
			if json.NewDecoder(r.Body).Decode(&entry) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.entries["2"] = entry
			w.WriteHeader(http.StatusAccepted)
		case http.MethodDelete:
			delete(f.entries, "2")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		f.t.Errorf("unexpected %s call to %s", f.app, r.URL.Path)
		http.NotFound(w, r)
	}
}
