package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iglo/internal/requests"
)

func TestRequestRoutingAndAdd(t *testing.T) {
	profiles := []seerrProfile{
		{1, "HD-1080p"}, {2, "WEB-1080p"}, {3, "HD Bluray + WEB"},
		{4, animeFilmProfile}, {5, dutchProfile}, {6, films4KProfile}, {7, dutch4KProfile},
	}
	for _, test := range []struct {
		name      string
		input     requests.Add
		metadata  string
		profileID int
		animeRoot bool
		tag       int
		uhd       bool
		omit      int
		noRoot    bool
	}{
		{"anime series", requests.Add{Kind: requests.Series, ID: 42, Seasons: "first", Anime: new(true)}, `"genres":["Anime"],"originalLanguage":{"id":8,"name":"Japanese"}`, 4, true, 12, false, 0, false},
		{"anime film keyword", requests.Add{Kind: requests.Film, ID: 42, Anime: new(true)}, `"keywords":["anime"],"genres":["Adventure"]`, 4, true, 12, false, 0, false},
		{"Dutch series", requests.Add{Kind: requests.Series, ID: 42, Seasons: "all", Anime: new(false)}, `"originalLanguage":{"id":7,"name":"Dutch"}`, 5, false, 13, false, 0, false},
		{"Dutch film", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"originalLanguage":{"id":7,"name":"Dutch"}`, 5, false, 13, false, 0, false},
		{"Dutch 4K film", requests.Add{Kind: requests.Film, ID: 42, FourK: true, Anime: new(false)}, `"originalLanguage":{"id":7,"name":"Dutch"}`, 7, false, 13, false, 0, false},
		{"4K film", requests.Add{Kind: requests.Film, ID: 42, FourK: true, Anime: new(false)}, `"keywords":[]`, 6, false, 0, false, 0, false},
		{"plain film", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"keywords":["based on anime"],"genres":["Animation"]`, 3, false, 0, false, 0, false},
		{"plain series", requests.Add{Kind: requests.Series, ID: 42, Seasons: "all", Anime: new(false)}, `"genres":["Action"]`, 2, false, 0, false, 0, false},
		{"UHD default", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"keywords":[]`, 6, false, 0, true, 0, false},
		{"Dutch UHD default", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"originalLanguage":{"id":7}`, 7, false, 13, true, 0, false},
		{"Dutch UHD fallback", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"originalLanguage":{"id":7}`, 5, false, 13, true, 7, false},
		{"Dutch forced 4K fallback", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false), FourK: true}, `"originalLanguage":{"id":7}`, 5, false, 13, false, 7, false},
		{"Dutch fallback", requests.Add{Kind: requests.Series, ID: 42, Seasons: "all", Anime: new(false)}, `"originalLanguage":{"id":7}`, 2, false, 0, false, 5, false},
		{"anime film fallback", requests.Add{Kind: requests.Film, ID: 42, Anime: new(true)}, `"keywords":["anime"]`, 3, false, 0, false, 4, false},
		{"anime series fallback", requests.Add{Kind: requests.Series, ID: 42, Seasons: "all", Anime: new(true)}, `"genres":["Anime"]`, 2, true, 12, false, 4, false},
		{"force anime on", requests.Add{Kind: requests.Film, ID: 42, Anime: new(true)}, `"keywords":[]`, 4, true, 12, true, 0, false},
		{"force anime off", requests.Add{Kind: requests.Series, ID: 42, Seasons: "all", Anime: new(false)}, `"genres":["Anime"]`, 2, false, 0, false, 0, false},
		{"configured root missing", requests.Add{Kind: requests.Film, ID: 42, Anime: new(false)}, `"keywords":[]`, 3, false, 0, false, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			resource, idField, prefix := "movie", "tmdbId", "tmdb:"
			if test.input.Kind == requests.Series {
				resource, idField, prefix = "series", "tvdbId", "tvdb:"
			}
			var added atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Api-Key") != "fixture" {
					t.Error("API key header missing")
				}
				switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v3/") {
				case "GET " + resource:
					if r.URL.Query().Get(idField) != "42" {
						t.Errorf("missing library ID filter: %s", r.URL)
					}
					fmt.Fprint(w, "[]")
				case "GET " + resource + "/lookup":
					if r.URL.Query().Get("term") != prefix+"42" {
						t.Errorf("wrong lookup: %s", r.URL)
					}
					fmt.Fprintf(w, `[{"%s":42,"title":"Fixture",%s}]`, idField, test.metadata)
				case "GET qualityprofile":
					json.NewEncoder(w).Encode(slices.DeleteFunc(slices.Clone(profiles), func(p seerrProfile) bool { return p.ID == test.omit }))
				case "GET rootfolder":
					fmt.Fprint(w, `[{"id":3,"path":"/data/media/custom-anime/"},{"id":1,"path":"/data/media/unrelated"},{"id":9,"path":"/data/media/custom-primary/"}]`)
				case "GET tag":
					fmt.Fprint(w, `[{"id":11,"label":"iglo-request"},{"id":12,"label":"anime"},{"id":13,"label":"dutch"}]`)
				case "POST " + resource:
					if added.Swap(true) {
						t.Error("added twice")
					}
					var in struct {
						RootFolderPath      string
						QualityProfileID    int
						MinimumAvailability string
						SeriesType          string
						SeasonFolder        bool
						MonitorNewItems     string
						Monitored           bool
						Tags                []int
						AddOptions          struct {
							Monitor                  string
							SearchForMovie           bool
							SearchForMissingEpisodes bool
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
						t.Errorf("invalid add body: %v", err)
					}
					root, seriesType := "/data/media/custom-primary", "standard"
					if test.animeRoot {
						root, seriesType = "/data/media/custom-anime", "anime"
					}
					if in.RootFolderPath != root || in.QualityProfileID != test.profileID || !in.Monitored {
						t.Errorf("wrong route: %+v", in)
					}
					if len(in.Tags) == 0 || in.Tags[0] != 11 || test.tag != 0 && (len(in.Tags) != 2 || in.Tags[1] != test.tag) {
						t.Errorf("wrong tags: %v", in.Tags)
					}
					if test.input.Kind == requests.Series {
						monitor, newItems := "all", "all"
						if test.input.Seasons == "first" {
							monitor, newItems = "firstSeason", "none"
						}
						if in.SeriesType != seriesType || !in.SeasonFolder || !in.AddOptions.SearchForMissingEpisodes ||
							in.AddOptions.Monitor != monitor || in.MonitorNewItems != newItems {
							t.Errorf("wrong series options: %+v", in)
						}
					} else if !in.AddOptions.SearchForMovie || in.MinimumAvailability != "released" {
						t.Errorf("wrong movie options: %+v", in)
					}
					w.WriteHeader(http.StatusCreated)
					fmt.Fprint(w, `{"id":1,"monitored":true}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			routing := RequestRouting{UHDFilms: test.uhd, RegularFolder: "custom-primary", AnimeFolder: "custom-anime"}
			if test.noRoot {
				routing.RegularFolder = "missing"
			}
			app := NewRequestApp(test.input.Kind, server.URL, "fixture", server.Client(), routing)
			result, err := app.Add(t.Context(), test.input)
			if test.noRoot {
				if err != nil || result.Problem == "" || added.Load() {
					t.Fatalf("add with missing root: %+v, %v", result, err)
				}
				return
			}
			if err != nil || result.Duplicate || result.Problem != "" || !added.Load() ||
				result.Title.Status != requests.Missing || result.Title.Profile != requestProfileName(profiles, test.profileID) {
				t.Fatalf("add result: %+v, %v", result, err)
			}
		})
	}
}

func TestRequestDuplicate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.String() != "/api/v3/movie?tmdbId=603" {
			t.Errorf("duplicate triggered %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `[{"id":8,"tmdbId":603,"title":"The Matrix","monitored":true,"hasFile":true}]`)
	}))
	defer server.Close()
	app := NewRequestApp(requests.Film, server.URL, "fixture", server.Client(), RequestRouting{})
	result, err := app.Add(t.Context(), requests.Add{Kind: requests.Film, ID: 603, FourK: true, Anime: new(false)})
	if err != nil || !result.Duplicate || result.Title.Status != requests.Available {
		t.Fatalf("duplicate result: %+v, %v", result, err)
	}
}

func TestRequestQueueCountsASeasonPackOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.String(), "/api/v3/queue?") {
			t.Errorf("unexpected request %s", r.URL)
		}
		fmt.Fprint(w, `{"totalRecords":3,"records":[
			{"seriesId":2,"downloadId":"pack","size":1000,"sizeleft":250},
			{"seriesId":2,"downloadId":"pack","size":1000,"sizeleft":250},
			{"seriesId":2,"downloadId":"another","size":1000,"sizeleft":750}
		]}`)
	}))
	defer server.Close()
	app := NewRequestApp(requests.Series, server.URL, "fixture", server.Client(), RequestRouting{})
	queue, err := app.queue(t.Context())
	if err != nil || queue[2].status != requests.Downloading || queue[2].progress == nil || *queue[2].progress != 50 {
		t.Fatalf("queue: %v, %v", queue, err)
	}
}

func TestLoadRequestRouting(t *testing.T) {
	settingsPath, _, _ := MediaSettingsPaths(filepath.Join(t.TempDir(), "stack-settings"))
	settings := DefaultMediaSettings()
	settings.UHDFilms = true
	data, err := json.Marshal(savedMediaSettings{Version: 1, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{MoviesFolder: "Cinema", AnimeMoviesFolder: "AnimeFilms", SeriesFolder: "Television", AnimeFolder: "AnimeShows"}
	for _, test := range []struct {
		kind requests.Kind
		want RequestRouting
	}{
		{requests.Film, RequestRouting{true, "Cinema", "AnimeFilms"}},
		{requests.Series, RequestRouting{false, "Television", "AnimeShows"}},
	} {
		got, err := LoadRequestRouting(test.kind, settingsPath, cfg)
		if err != nil || got != test.want {
			t.Fatalf("%s: got %+v, %v", test.kind, got, err)
		}
	}
	absentPath := filepath.Join(t.TempDir(), "missing-settings.json")
	got, err := LoadRequestRouting(requests.Film, absentPath, Config{MoviesFolder: "Cinema"})
	if err != nil || got != (RequestRouting{false, "Cinema", "Cinema"}) {
		t.Fatalf("older install: %+v, %v", got, err)
	}
}

func TestRequestSearchReadsRadarrFileState(t *testing.T) {
	var libraryReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/movie/lookup":
			fmt.Fprint(w, `[{"id":8,"tmdbId":603,"title":"The Matrix","monitored":true},
				{"id":9,"tmdbId":604,"title":"The Matrix Reloaded","monitored":true},
				{"tmdbId":605,"title":"The Matrix Revolutions","originalLanguage":{"id":7},"keywords":["anime"]}]`)
		case "/api/v3/movie":
			libraryReads.Add(1)
			fmt.Fprint(w, `[{"id":8,"tmdbId":603,"title":"The Matrix","monitored":true,"hasFile":true},
				{"id":9,"tmdbId":604,"title":"The Matrix Reloaded","monitored":true,"hasFile":true}]`)
		case "/api/v3/qualityprofile":
			fmt.Fprint(w, `[{"id":3,"name":"HD Bluray + WEB"},{"id":6,"name":"4K when available (Iglo-OS)"},{"id":7,"name":"Dutch 4K (Iglo-OS)"}]`)
		case "/api/v3/queue":
			fmt.Fprint(w, `{"totalRecords":1,"records":[{"movieId":9,"size":1000,"sizeleft":250}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := NewRequestApp(requests.Film, server.URL, "fixture", server.Client(), RequestRouting{UHDFilms: true})
	titles, err := app.Search(t.Context(), requests.Search{Kind: requests.Film, Query: "Matrix"})
	if err != nil || len(titles) != 3 || libraryReads.Load() != 1 {
		t.Fatalf("search: %+v, %v, %d library reads", titles, err, libraryReads.Load())
	}
	if titles[0].Status != requests.Available || titles[1].Status != requests.Downloading || titles[1].Progress == nil || *titles[1].Progress != 75 {
		t.Fatalf("library status: %+v", titles)
	}
	routing := titles[2].Routing
	if !titles[2].Anime || routing == nil || !routing.FourKDefault || routing.FourKProfile != "" ||
		routing.NormalProfile != dutch4KProfile || routing.AnimeRoot || routing.AnimeProfile != films4KProfile {
		t.Fatalf("UHD preview: %+v", routing)
	}
}

func TestRequestRetryAfterLostResponse(t *testing.T) {
	for _, test := range []struct {
		name      string
		tagged    bool
		age       time.Duration
		firstAdd  bool
		duplicate bool
	}{
		{"recent tagged duplicate", true, time.Minute, false, true},
		{"old tagged duplicate", true, 4 * time.Minute, false, true},
		{"recent untagged duplicate", false, time.Minute, false, true},
		{"lost response after add", true, 0, true, false},
		{"failed add with untagged result", false, 0, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var posted atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v3/movie":
					if test.firstAdd && posted.Load() == 0 {
						fmt.Fprint(w, "[]")
						return
					}
					tags := "[]"
					if test.tagged {
						tags = "[11,12]"
					}
					added := time.Now().Add(-test.age).UTC().Format(time.RFC3339)
					fmt.Fprintf(w, `[{"id":8,"tmdbId":603,"title":"The Matrix","monitored":true,"tags":%s,"added":%q,"qualityProfileId":4}]`, tags, added)
				case "GET /api/v3/tag":
					if !test.firstAdd {
						t.Error("initial duplicate check read tags")
					}
					fmt.Fprint(w, `[{"id":11,"label":"iglo-request"},{"id":12,"label":"anime"}]`)
				case "GET /api/v3/qualityprofile":
					fmt.Fprint(w, `[{"id":4,"name":"[Anime] Remux-1080p"}]`)
				case "GET /api/v3/movie/lookup":
					fmt.Fprint(w, `[{"tmdbId":603,"title":"The Matrix"}]`)
				case "GET /api/v3/rootfolder":
					fmt.Fprint(w, `[{"path":"/data/media/anime-movies/"}]`)
				case "POST /api/v3/movie":
					posted.Add(1)
					w.WriteHeader(http.StatusBadGateway)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			app := NewRequestApp(requests.Film, server.URL, "fixture", server.Client(), RequestRouting{AnimeFolder: "anime-movies"})
			// Pre-existing titles were added as anime. This repeat requests 4K
			// instead, so accepting it would silently drop the new choice.
			in := requests.Add{Kind: requests.Film, ID: 603, Anime: new(test.firstAdd), FourK: !test.firstAdd}
			result, err := app.Add(t.Context(), in)
			if err != nil || result.Problem != "" || result.Duplicate != test.duplicate || result.Title.ID != 603 || (posted.Load() == 1) != test.firstAdd {
				t.Fatalf("got %+v, %v, %d posts", result, err, posted.Load())
			}
			if !test.duplicate && (result.Title.Profile != animeFilmProfile || !result.Title.Anime) {
				t.Fatalf("recovered title lost saved routing: %+v", result.Title)
			}
		})
	}
}

func TestRequestSearchDutchFilmWithoutDutch4K(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/movie/lookup":
			fmt.Fprint(w, `[{"tmdbId":42,"title":"Dutch Film","originalLanguage":{"id":7}}]`)
		case "/api/v3/qualityprofile":
			fmt.Fprint(w, `[{"id":3,"name":"HD Bluray + WEB"},{"id":5,"name":"Dutch (Iglo-OS)"},{"id":6,"name":"4K when available (Iglo-OS)"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, uhd := range []bool{false, true} {
		app := NewRequestApp(requests.Film, server.URL, "fixture", server.Client(), RequestRouting{UHDFilms: uhd})
		titles, err := app.Search(t.Context(), requests.Search{Kind: requests.Film, Query: "Dutch Film"})
		if err != nil || len(titles) != 1 {
			t.Fatalf("UHD %t: search returned %+v, %v", uhd, titles, err)
		}
		routing := titles[0].Routing
		if routing == nil || routing.NormalProfile != dutchProfile || routing.FourKProfile != "" || routing.FourKDefault {
			t.Fatalf("UHD %t: Dutch routing without Dutch 4K = %+v", uhd, routing)
		}
	}
}
