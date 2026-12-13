package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestTorrentExclusionsKeepUserPatterns(t *testing.T) {
	applyCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	patterns := "cover-?.png\n*.EXE\n*.nfo"
	enabled := false
	reads := 0
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/app/preferences":
			reads++
			if reads == 1 {
				cancel()
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"excluded_file_names_enabled": enabled,
				"excluded_file_names":         patterns,
			})
		case "POST /api/v2/app/setPreferences":
			var settings map[string]any
			if err := json.Unmarshal([]byte(r.FormValue("json")), &settings); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(settings) != 2 {
				t.Errorf("update changed unrelated preferences: %v", settings)
			}
			enabled = settings["excluded_file_names_enabled"] == true
			patterns, _ = settings["excluded_file_names"].(string)
			writes++
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	if err := EnableTorrentExclusions(applyCtx, server.URL, server.Client()); err == nil {
		t.Fatal("apply succeeded while qBittorrent was unavailable")
	}
	cfg := Config{Endpoints: Endpoints{QBittorrent: server.URL}}
	for range 2 {
		if err := CheckTorrentDownloads(context.Background(), cfg, server.Client()); err != nil {
			t.Fatal(err)
		}
	}
	want := "cover-?.png\n*.EXE\n*.nfo\n*.scr\n*.bat\n*.cmd\n*.com\n*.pif\n*.lnk\n*.msi\n*.vbs\n*.js\n*.jar\n*.ps1\n*.apk\n*.dmg"
	mu.Lock()
	defer mu.Unlock()
	if !enabled || reads != 3 || writes != 1 || patterns != want {
		t.Errorf("enabled=%v reads=%d writes=%d patterns=%q", enabled, reads, writes, patterns)
	}
}

func TestDownloadGuard(t *testing.T) {
	var mu sync.Mutex
	var failed, logged []string
	skips := 0

	app := func(name string, queue string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Api-Key") != name+"-test-key" {
				t.Error("queue request has the wrong API key")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/queue":
				if r.URL.Query().Get("protocol") != "torrent" {
					t.Error("queue is missing the torrent filter")
				}
				fmt.Fprint(w, queue)
			case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v3/queue/"):
				query := r.URL.Query()
				if query.Get("removeFromClient") != "true" || query.Get("blocklist") != "true" || query.Get("skipRedownload") == "true" {
					t.Errorf("queue removal must delete data, blocklist and allow a new search: %v", query)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				failed = append(failed, name+":"+strings.TrimPrefix(r.URL.Path, "/api/v3/queue/"))
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			default:
				t.Errorf("unexpected %s request %s %s", name, r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
	}
	sonarr := app("sonarr", `{"totalRecords":7,"records":[
		{"id":11,"downloadId":"AAA","downloadClient":"qBittorrent"},
		{"id":12,"downloadId":"BBB","downloadClient":"qBittorrent"},
		{"id":13,"downloadId":"CCC","downloadClient":"qBittorrent"},
		{"id":14,"downloadId":"DDD","downloadClient":"qBittorrent"},
		{"id":15,"downloadId":"EEE","downloadClient":"another client"},
		{"id":16,"downloadId":"FFF","downloadClient":"qBittorrent"},
		{"id":17,"downloadId":"HHH","downloadClient":"qBittorrent"}
	]}`)
	defer sonarr.Close()
	radarr := app("radarr", `{"totalRecords":2,"records":[
		{"id":21,"downloadId":"GGG","downloadClient":"qBittorrent"},
		{"id":22,"downloadId":"III","downloadClient":"qBittorrent"}
	]}`)
	defer radarr.Close()

	qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/app/preferences":
			json.NewEncoder(w).Encode(map[string]any{
				"excluded_file_names_enabled": true,
				"excluded_file_names":         strings.Join(executablePatterns, "\n"),
			})
		case "GET /api/v2/torrents/info":
			query := r.URL.Query()
			if query.Get("includeFiles") != "true" {
				t.Error("torrent list is missing metadata file lists")
			}
			hashes := strings.Split(query.Get("hashes"), "|")
			slices.Sort(hashes)
			switch query.Get("category") {
			case sonarrCategory:
				if !slices.Equal(hashes, []string{"aaa", "bbb", "ccc", "ddd", "fff", "hhh"}) {
					t.Errorf("unexpected Sonarr hashes %v", hashes)
				}
				// Return extra records to exercise the local ownership and category checks.
				fmt.Fprint(w, `[
					{"hash":"aaa","category":"tv-sonarr","name":"Fake.Episode","files":[{"index":0,"name":"Fake.Episode.EXE","priority":0,"size":853000000}]},
					{"hash":"bbb","category":"tv-sonarr","name":"Real.Episode","files":[{"index":0,"name":"Real.Episode.MKV","priority":1,"size":20000000},{"index":1,"name":"stray.ExE","priority":1,"size":200},{"index":2,"name":"already-skipped.js","priority":0,"size":200}]},
					{"hash":"ccc","category":"manual","files":[{"name":"manual.exe","priority":1,"size":200}]},
					{"hash":"ddd","category":"tv-sonarr","name":"MagnetWithoutMetadata"},
					{"hash":"eee","category":"tv-sonarr","files":[{"name":"other-client.exe","priority":1,"size":200}]},
					{"hash":"fff","category":"tv-sonarr","name":"Excluded.Episode","files":[{"index":0,"name":"Episode.mp4","priority":1,"size":20000000},{"index":1,"name":"stray.exe","priority":0,"size":200}]},
					{"hash":"hhh","category":"tv-sonarr","name":"Private.Folder.com","files":[{"name":"Private.Folder.com/Episode.mkv","priority":0,"size":500000000}]},
					{"hash":"unowned","category":"tv-sonarr","files":[{"name":"unowned.exe","priority":1,"size":200}]}
				]`)
			case radarrCategory:
				if !slices.Equal(hashes, []string{"ggg", "iii"}) {
					t.Errorf("unexpected Radarr hashes %v", hashes)
				}
				fmt.Fprint(w, `[
					{"hash":"ggg","category":"radarr","name":"Fake.Movie","files":[{"name":"readme.txt","priority":1,"size":200}]},
					{"hash":"iii","category":"radarr","name":"Uncertain.Movie","files":[{"name":"movie.mkv","priority":1}]}
				]`)
			default:
				t.Errorf("unexpected category %s", query.Get("category"))
				http.NotFound(w, r)
			}
		case "POST /api/v2/torrents/filePrio":
			if r.FormValue("hash") != "bbb" || r.FormValue("id") != "1" || r.FormValue("priority") != "0" {
				t.Errorf("priority change must only skip the stray executable: %v", r.Form)
			}
			mu.Lock()
			skips++
			mu.Unlock()
		default:
			t.Errorf("unexpected qBittorrent request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer qbit.Close()

	err := CheckTorrentDownloads(context.Background(), Config{
		Endpoints:    Endpoints{Sonarr: sonarr.URL, Radarr: radarr.URL, QBittorrent: qbit.URL},
		SonarrAPIKey: "sonarr-test-key",
		RadarrAPIKey: "radarr-test-key",
		Logf: func(format string, args ...any) {
			mu.Lock()
			logged = append(logged, fmt.Sprintf(format, args...))
			mu.Unlock()
		},
	}, qbit.Client())
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(failed)
	slices.Sort(logged)
	if !slices.Equal(failed, []string{"radarr:21", "sonarr:11", "sonarr:17"}) || skips != 1 {
		t.Errorf("failed %v, priority changes %d", failed, skips)
	}
	if !slices.Equal(logged, []string{
		"radarr queue item 21 removed and blocklisted because it has no eligible video",
		"sonarr queue item 11 removed and blocklisted because it has no eligible video",
		"sonarr queue item 17 removed and blocklisted because it has no eligible video",
	}) {
		t.Errorf("expected one log per failed release, got %v", logged)
	}
}

func TestDownloadGuardRecognizesSelectedVideo(t *testing.T) {
	type testCase struct {
		name string
		size int64
		want bool
	}
	tests := []testCase{
		{"Releases/Episode.MKV", minimumVideoBytes, true},
		{"The Sampler/Sampling.Episode.mp4", minimumVideoBytes, true},
		{"Camcorder/Film.MTS", minimumVideoBytes, true},
		{"Film.iso", minimumVideoBytes, true},
		{"Tiny.Episode.mkv", minimumVideoBytes - 1, false},
		{"Release/SaMpLe/Clip.mp4", minimumVideoBytes, false},
		{"Release/Film_sample-clip.mkv", minimumVideoBytes, false},
	}
	for _, extension := range []string{"bin", "dat", "img", "nrg", "m3u", "strm", "wpl", "ifo"} {
		tests = append(tests, testCase{"data." + extension, minimumVideoBytes, false})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var torrent torrentWithFiles
			files := fmt.Sprintf(`{"files":[{"name":"setup.exe","size":500000000,"priority":0},{"name":%q,"size":%d,"priority":1}]}`, test.name, test.size)
			if err := json.Unmarshal([]byte(files), &torrent); err != nil {
				t.Fatal(err)
			}
			if got := torrent.hasVideo(); got != test.want {
				t.Errorf("has video = %v, want %v", got, test.want)
			}
		})
	}
}
