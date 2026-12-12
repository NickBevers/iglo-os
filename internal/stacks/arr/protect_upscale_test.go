package arr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

func TestProtectUpscaleMovieAndEpisodes(t *testing.T) {
	type editor struct {
		MovieIDs  []int  `json:"movieIds"`
		SeriesIDs []int  `json:"seriesIds"`
		Monitored *bool  `json:"monitored"`
		Tags      []int  `json:"tags"`
		ApplyTags string `json:"applyTags"`
	}
	mux := http.NewServeMux()
	var mu sync.Mutex
	movieMonitored := true
	episodeMonitored := map[int]bool{20: true, 21: true, 22: true, 30: true, 31: true}
	tagCreates := map[string]int{}
	tags := map[string][]int{"radarr": {11}, "sonarr": {12}, "series": {13}}
	var episodeWrites int
	write := func(w http.ResponseWriter, v any) {
		t.Helper()
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Error(err)
		}
	}
	mux.HandleFunc("GET /radarr/api/v3/movie", func(w http.ResponseWriter, r *http.Request) {
		write(w, []libraryTitle{{ID: 1, Profile: 1, Path: "/data/media/anime-movies/My Neighbor Totoro (1988)"}})
	})
	mux.HandleFunc("GET /sonarr/api/v3/series", func(w http.ResponseWriter, r *http.Request) {
		write(w, []libraryTitle{{ID: 2, Profile: 1, Path: "/data/media/anime/Show"}, {ID: 3, Profile: 1, Path: "/data/media/series/Another Show"}, {ID: 4, Profile: 1, Path: "/data/media/series/Offline"}})
	})
	mux.HandleFunc("GET /radarr/api/v3/moviefile", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("movieId") != "1" {
			t.Error(r.URL)
		}
		write(w, []libraryFile{})
	})
	mux.HandleFunc("GET /sonarr/api/v3/episodefile", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("seriesId") {
		case "2":
			write(w, []libraryFile{{23, "/data/media/anime/Show/OVA/a.mkv"}, {24, "/data/media/anime/Show/OVA/b.mkv"}, {25, "/data/media/anime/Show/OVA/unlinked.mkv"}})
		case "3":
			write(w, []libraryFile{{33, "/data/media/series/Another Show/Season 01/a.mkv"}})
		case "4":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Error(r.URL)
		}
	})
	mux.HandleFunc("GET /sonarr/api/v3/episode", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		episode := func(id, file int) map[string]any {
			return map[string]any{"id": id, "episodeFileId": file, "monitored": episodeMonitored[id]}
		}
		switch r.URL.Query().Get("seriesId") {
		case "2":
			write(w, []any{episode(20, 23), episode(21, 23), episode(22, 24), episode(30, 0)})
		case "3":
			write(w, []any{episode(31, 33)})
		default:
			t.Error(r.URL)
		}
	})
	mux.HandleFunc("PUT /sonarr/api/v3/episode/monitor", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs       []int `json:"episodeIds"`
			Monitored *bool `json:"monitored"`
		}
		mu.Lock()
		defer mu.Unlock()
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Monitored == nil || *body.Monitored {
			t.Errorf("episode monitor body %+v: %v", body, err)
			w.WriteHeader(400)
			return
		}
		for _, id := range body.IDs {
			episodeMonitored[id] = false
		}
		episodeWrites++
	})
	for _, app := range []string{"radarr", "sonarr"} {
		mux.HandleFunc("GET /"+app+"/api/v3/tag", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			found := []map[string]any{}
			if tagCreates[app] > 0 {
				found = append(found, map[string]any{"id": 99, "label": upscaleTag})
			}
			write(w, found)
		})
		mux.HandleFunc("POST /"+app+"/api/v3/tag", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			var post map[string]string
			if err := json.NewDecoder(r.Body).Decode(&post); err != nil || post["label"] != upscaleTag {
				t.Errorf("tag creation body %v: %v", post, err)
			}
			tagCreates[app]++
			write(w, map[string]int{"id": 99})
		})
	}
	mux.HandleFunc("PUT /radarr/api/v3/movie/editor", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body editor
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body.MovieIDs, []int{1}) ||
			body.Monitored == nil || *body.Monitored || body.ApplyTags != "add" || !reflect.DeepEqual(body.Tags, []int{99}) {
			t.Errorf("movie editor body %+v: %v", body, err)
			w.WriteHeader(400)
			return
		}
		movieMonitored = false
		tags["radarr"] = []int{11, 99}
	})
	mux.HandleFunc("PUT /sonarr/api/v3/series/editor", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body editor
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.SeriesIDs) != 1 ||
			body.Monitored != nil || body.ApplyTags != "add" || !reflect.DeepEqual(body.Tags, []int{99}) {
			t.Errorf("series editor body %+v: %v", body, err)
			w.WriteHeader(400)
			return
		}
		switch body.SeriesIDs[0] {
		case 2:
			tags["sonarr"] = []int{12, 99}
		case 3:
			tags["series"] = []int{13, 99}
		default:
			t.Errorf("unexpected series %v", body.SeriesIDs)
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	cfg := RescanConfig{Endpoints: Endpoints{Radarr: server.URL + "/radarr", Sonarr: server.URL + "/sonarr"}}
	movie := "anime-movies/My Neighbor Totoro (1988)/film.mkv"
	missing, unlinked := "anime/Show/OVA/missing.mkv", "anime/Show/OVA/unlinked.mkv"
	paths := []string{movie, "anime/Show/OVA/a.mkv", missing, unlinked,
		"series/Offline/e.mkv", "series/Another Show/Season 01/a.mkv", "movies/Unmanaged/film.mkv"}
	for range 2 {
		results, err := ProtectUpscale(t.Context(), paths, cfg)
		if err != nil || len(results) != 5 {
			t.Fatal(results, err)
		}
		byTitle := map[string]UpscaleProtectionResult{}
		for _, result := range results {
			byTitle[result.Path] = result
		}
		if result := byTitle["anime-movies/My Neighbor Totoro (1988)"]; result.Error != "" || !reflect.DeepEqual(result.MissingPaths, []string{movie}) {
			t.Fatal(result)
		}
		if result := byTitle["anime/Show"]; result.Error != "" || !reflect.DeepEqual(result.MissingPaths, []string{missing, unlinked}) {
			t.Fatal(result)
		}
		if result := byTitle["series/Offline"]; result.Error == "" || len(result.MissingPaths) != 0 {
			t.Fatal(result)
		}
		if result := byTitle["series/Another Show"]; result.Error != "" || result.ID != 3 {
			t.Fatal(result)
		}
		if result := byTitle["movies/Unmanaged"]; result.App != "" || !reflect.DeepEqual(result.Paths, []string{paths[len(paths)-1]}) {
			t.Fatal(result)
		}
	}
	if _, err := ProtectUpscale(t.Context(), []string{"anime/Show/OVA"}, cfg); err == nil {
		t.Fatal("folder accepted as a file")
	}
	mu.Lock()
	defer mu.Unlock()
	if movieMonitored || episodeWrites != 2 || !reflect.DeepEqual(episodeMonitored, map[int]bool{20: false, 21: false, 22: true, 30: true, 31: false}) ||
		!reflect.DeepEqual(tagCreates, map[string]int{"radarr": 1, "sonarr": 1}) ||
		!reflect.DeepEqual(tags, map[string][]int{"radarr": {11, 99}, "sonarr": {12, 99}, "series": {13, 99}}) {
		t.Fatal(movieMonitored, episodeWrites, episodeMonitored, tagCreates, tags)
	}
}
