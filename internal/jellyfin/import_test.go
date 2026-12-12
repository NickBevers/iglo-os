package jellyfin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestVideoLocations(t *testing.T) {
	locations := videoLocationsFromMount([]string{
		"/data/media/Feature Films/", "/data/media/TV/Anime", "/data/music",
		"/data/medialib", "/data/media/TV/../odd", `C:\media\movies`,
	}, "/data/media")
	for name, want := range map[string]string{
		"/data/media/Feature Films/A/B.mkv": "Feature Films/A/B.mkv",
		"/data/media/TV/Anime/Show/99.mkv":  "TV/Anime/Show/99.mkv",
		"/data/media/TV/Other/99.mkv":       "",
		"/data/media/Feature FilmsExtra/A":  "",
		"/data/media/Feature Films":         "",
		"/data/medialib/movie.mkv":          "",
		"/data/music/movie.mkv":             "",
		"/data/media/TV/../odd/movie.mkv":   "",
		"/data/media/TV/Anime//movie.mkv":   "",
		"/data/media/TV/Anime/m\x00.mkv":    "",
		"/data/media/TV/Anime/./movie.mkv":  "",
		"/data/media/TV/Anime/movie:\t.mkv": "",
		"/data/media/TV/Anime/../../x.mkv":  "",
		`/data/media/TV/Anime/C:\x.mkv`:     "",
		`\\server\media\movies\x.mkv`:       "",
		`C:/media/movies/x.mkv`:             "",
		"TV/Anime/Show/99.mkv":              "",
		"file:///data/media/TV/Anime/x.mkv": "",
	} {
		if got := locations.relative(name); got != want {
			t.Errorf("%q mapped to %q, want %q", name, got, want)
		}
	}
	locations = videoLocationsFromMount([]string{"/alternative/share/"}, "/alternative/share")
	if got := locations.relative("/alternative/share/TV/movie.mkv"); got != "TV/movie.mkv" {
		t.Fatalf("whole share location mapped to %q", got)
	}
}

func TestImportJellyfinPaging(t *testing.T) {
	var mu sync.Mutex
	offsets := map[string][]int{}
	const key = "test-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != `MediaBrowser Token="test-key"` {
			t.Errorf("unexpected Jellyfin method or authentication")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/Users":
			fmt.Fprint(w, `[{"Id":"user","Name":"Viewer","Policy":{"Unused":true}}]`)
		case "/Library/VirtualFolders":
			fmt.Fprint(w, `[{"Locations":["/data/media/Movies","/data/media/Anime"]}]`)
		case "/Items":
			q := r.URL.Query()
			offset, err := strconv.Atoi(q.Get("startIndex"))
			if err != nil || q.Get("userId") != "user" || q.Get("limit") != "200" ||
				q.Get("fields") != "Path" || q.Get("recursive") != "true" || q.Get("enableUserData") != "true" ||
				q.Get("includeItemTypes") != "Movie,Episode" {
				t.Errorf("unexpected Jellyfin page query %s", q.Encode())
			}
			filter := q.Get("filters")
			mu.Lock()
			offsets[filter] = append(offsets[filter], offset)
			mu.Unlock()
			var items []map[string]any
			makeItem := func(id, kind, path string, played bool, ticks int64) map[string]any {
				return map[string]any{
					"Id": id, "Type": kind, "Name": id, "Path": path,
					"IndexNumber": 99, "ParentIndexNumber": 1, "IndexNumberEnd": 100,
					"UserData": map[string]any{
						"Played": played, "PlaybackPositionTicks": ticks, "LastPlayedDate": "2026-10-12T19:00:00Z",
					},
				}
			}
			switch filter {
			case "IsPlayed":
				items = []map[string]any{
					makeItem("a", "Movie", "/data/media/Movies/A.mkv", true, 0),
					makeItem("b", "Episode", "/data/media/Anime/B.mkv", true, 0),
					makeItem("c", "Movie", "C:/media/movies/C.mkv", true, 0),
				}
			case "IsResumable":
				items = []map[string]any{
					makeItem("a", "Movie", "/data/media/Movies/A.mkv", true, 10_000_000),
					makeItem("d", "Movie", "/unmapped/D.mkv", false, 1_234_567_890),
					makeItem("e", "Trailer", "/data/media/Movies/E.mkv", false, 10_000_000),
				}
			default:
				t.Errorf("unexpected filter %q", filter)
				http.Error(w, "bad filter", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": items[offset:min(offset+2, len(items))], "TotalRecordCount": len(items),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	s := &Service{settings: Settings{URL: server.URL, APIKey: key}}
	users, err := s.ImportUsers(t.Context())
	if err != nil || !reflect.DeepEqual(users, []ImportUser{{ID: "user", Name: "Viewer"}}) {
		t.Fatalf("users = %+v, %v", users, err)
	}
	entries, err := s.ImportEntries(t.Context(), "user")
	if err != nil || len(entries) != 4 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if entries[0].Path != "Movies/A.mkv" || !entries[0].Played || entries[0].PositionMS != 0 ||
		entries[1].Path != "Anime/B.mkv" || entries[1].Episode == nil || *entries[1].Episode != 99 ||
		entries[1].EpisodeEnd == nil || *entries[1].EpisodeEnd != 100 || entries[2].Path != "" || entries[3].Path != "" ||
		entries[3].PositionMS != 123_456 || !entries[3].LastPlayedAt.Equal(time.Date(2026, 10, 12, 19, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected normalized entries: %+v", entries)
	}
	mu.Lock()
	defer mu.Unlock()
	want := map[string][]int{"IsPlayed": {0, 2}, "IsResumable": {0, 2}}
	if !reflect.DeepEqual(offsets, want) {
		t.Fatalf("paging offsets %v, want %v", offsets, want)
	}
}
