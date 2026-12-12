package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

const jellyfinAddr = "127.0.0.1:18096"

// fakeLibrary is a library of the fake Jellyfin, as GET /Library/VirtualFolders lists it.
type fakeLibrary struct {
	Name           string   `json:"Name"`
	CollectionType string   `json:"CollectionType"`
	Locations      []string `json:"Locations"`
}

// newJellyfin fakes the parts of the Jellyfin API that the manager reads:
// the server info, the library counts, what plays now and what is new. It
// also keeps libraries, which the played installs and updates of Jellyfin
// add through jellyfinsetup, like the real installer. They live in memory.
func newJellyfin() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /Library/Refresh", func(w http.ResponseWriter, r *http.Request) {
		slog.Info("mock Jellyfin library refresh")
		w.WriteHeader(http.StatusNoContent)
	})
	var mu sync.Mutex
	libraries := []fakeLibrary{
		{"Movies", "movies", []string{"/data/media/movies"}},
		{"Series", "tvshows", []string{"/data/media/series"}},
	}
	mux.HandleFunc("GET /System/Info/Public", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ServerName": "jellyfin", "Version": "10.11.2", "StartupWizardCompleted": true})
	})
	mux.HandleFunc("GET /Library/VirtualFolders", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		writeJSON(w, libraries)
	})
	mux.HandleFunc("POST /Library/VirtualFolders", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			LibraryOptions struct {
				PathInfos []struct{ Path string } `json:"PathInfos"`
			} `json:"LibraryOptions"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.LibraryOptions.PathInfos) == 0 || r.URL.Query().Get("name") == "" {
			http.Error(w, "invalid library", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		libraries = append(libraries, fakeLibrary{r.URL.Query().Get("name"), r.URL.Query().Get("collectionType"), []string{body.LibraryOptions.PathInfos[0].Path}})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /System/Info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ServerName": "jellyfin", "Version": "10.11.2"})
	})
	mux.HandleFunc("GET /System/Configuration/branding", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"LoginDisclaimer": "", "CustomCss": ""})
	})
	mux.HandleFunc("GET /Items/Counts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]int{
			"MovieCount": 412, "SeriesCount": 38, "EpisodeCount": 1290,
			"AlbumCount": 97, "SongCount": 1534, "MusicVideoCount": 12,
		})
	})
	mux.HandleFunc("GET /Users", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]string{{"Id": mockJellyfinUser, "Name": "nick"}})
	})
	mux.HandleFunc("GET /Items", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("userId") {
			mockJellyfinProgress(w, r)
			return
		}
		writeJSON(w, map[string]any{"Items": []map[string]any{
			{"Id": "frieren", "Name": "Frieren: Beyond Journey's End", "Type": "Series", "ProductionYear": 2023},
			{"Id": "spirited", "Name": "Spirited Away", "Type": "Movie", "ProductionYear": 2001},
			{"Id": "dune2", "Name": "Dune: Part Two", "Type": "Movie", "ProductionYear": 2024},
			{"Id": "samurai", "Name": "Blue Eye Samurai", "Type": "Series", "ProductionYear": 2023},
			{"Id": "perfect", "Name": "Perfect Days", "Type": "Movie", "ProductionYear": 2023},
		}})
	})
	mux.HandleFunc("GET /Sessions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{
				"Id": "1", "UserName": "nick", "Client": "Kodi", "DeviceName": "Living room",
				"NowPlayingItem": map[string]any{
					"Id": "frieren-e5", "Name": "Phantoms of the Dead", "Type": "Episode", "SeriesName": "Frieren: Beyond Journey's End",
					"SeriesId": "frieren", "ParentIndexNumber": 1, "IndexNumber": 5, "RunTimeTicks": 14_400_000_000,
				},
				"PlayState": map[string]any{"PositionTicks": 6_100_000_000, "IsPaused": false, "PlayMethod": "DirectPlay"},
			},
			{
				"Id": "2", "UserName": "nick", "Client": "Finamp", "DeviceName": "Phone",
				"NowPlayingItem": map[string]any{
					"Id": "song", "Name": "Merry-Go-Round of Life", "Type": "Audio", "RunTimeTicks": 3_000_000_000,
				},
				"PlayState": map[string]any{"PositionTicks": 1_200_000_000, "IsPaused": true, "PlayMethod": "DirectPlay"},
			},
		})
	})
	// Images are not faked, so the pages show their placeholders.
	return mux
}

// ensureJellyfin connects the manager to the fake Jellyfin once, unless
// .dev/no-jellyfin asks for a host without Jellyfin.
func ensureJellyfin() error {
	path := filepath.Join(dataDir, "jellyfin.json")
	if _, err := os.Stat(statePath("no-jellyfin")); err == nil {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	}

	data, err := json.Marshal(map[string]string{"url": "http://" + jellyfinAddr, "apiKey": "dev"})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

const mockJellyfinUser = "df71280c15f24ad886540337bdcee93c"

func mockJellyfinProgress(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Get("userId") != mockJellyfinUser {
		http.NotFound(w, r)
		return
	}
	played := map[string]any{"Played": true, "LastPlayedDate": "2026-10-12T19:00:00Z"}
	var items []map[string]any
	switch query.Get("filters") {
	case "IsPlayed":
		items = []map[string]any{
			{"Id": "53cfb814f45c49daaa86baec5f660a61", "Name": "Dune: Part Two", "Type": "Movie", "Path": "/data/media/movies/" + mockImportFilm, "UserData": played},
			{"Id": "7ffae075cbe94ead91a557bd55559e1a", "Name": "An unindexed film", "Type": "Movie", "Path": "/data/media/movies/unindexed.mkv", "UserData": played},
			{"Id": "86ffee59a5f44bf5a842aef82a551948", "Name": "A film outside the share", "Type": "Movie", "Path": "/other/film.mkv", "UserData": played},
		}
	case "IsResumable":
		items = []map[string]any{{
			"Id": "6994d935ebef4fc29101a5c0767273c0", "Name": "The Arrival", "Type": "Episode",
			"Path": "/data/media/series/" + mockImportEpisode, "ParentIndexNumber": 1, "IndexNumber": 1,
			"UserData": map[string]any{"PlaybackPositionTicks": 4_200_000_000, "LastPlayedDate": "2026-11-02T18:00:00Z"},
		}}
	default:
		http.Error(w, "unknown progress filter", http.StatusBadRequest)
		return
	}
	offset, _ := strconv.Atoi(query.Get("startIndex"))
	limit, _ := strconv.Atoi(query.Get("limit"))
	if offset < 0 || limit < 1 {
		http.Error(w, "invalid progress page", http.StatusBadRequest)
		return
	}
	offset = min(offset, len(items))
	end := offset + min(limit, len(items)-offset)
	writeJSON(w, map[string]any{"Items": items[offset:end], "TotalRecordCount": len(items)})
}
