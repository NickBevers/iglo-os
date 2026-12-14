package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"iglo/internal/requests"
)

// serveQueue answers /queue with the records as one page.
func serveQueue(t *testing.T, kind requests.Kind, records string) map[int]queuedTitle {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/queue" {
			t.Errorf("unexpected request %s", r.URL)
		}
		var list []json.RawMessage
		if err := json.Unmarshal([]byte(records), &list); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(w, `{"totalRecords":%d,"records":%s}`, len(list), records)
	}))
	defer server.Close()
	app := NewRequestApp(kind, server.URL, "fixture", server.Client(), RequestRouting{})
	queue, err := app.queue(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return queue
}

func TestRequestQueueRecordCounts(t *testing.T) {
	if queue := serveQueue(t, requests.Series, `[]`); len(queue) != 0 {
		t.Fatalf("empty queue: %+v", queue)
	}
	one := serveQueue(t, requests.Film, `[{"movieId":4,"downloadId":"a","size":100,"sizeleft":40,
		"status":"downloading","trackedDownloadStatus":"ok","trackedDownloadState":"downloading"}]`)
	if q := one[4]; q.status != requests.Downloading || q.progress == nil || *q.progress != 60 || q.reason != "" {
		t.Fatalf("one record: %+v", q)
	}
	// One season pack spread over three episodes, one import waiting for its
	// turn and one blocked import. The blocked import decides the state.
	many := serveQueue(t, requests.Series, `[
		{"seriesId":2,"downloadId":"pack","size":1000,"sizeleft":0,"trackedDownloadState":"importPending"},
		{"seriesId":2,"downloadId":"pack","size":1000,"sizeleft":0,"trackedDownloadState":"importPending"},
		{"seriesId":2,"downloadId":"pack","size":1000,"sizeleft":0,"trackedDownloadState":"importPending"},
		{"seriesId":2,"downloadId":"single","size":1000,"sizeleft":500,"trackedDownloadState":"downloading"},
		{"seriesId":2,"downloadId":"blocked","size":0,"sizeleft":0,"trackedDownloadStatus":"warning",
			"trackedDownloadState":"importBlocked","statusMessages":[{"title":"Show.S01E05.1080p.WEB-GROUP",
			"messages":["Not an upgrade for existing episode file(s)"]}]},
		{"seriesId":3,"downloadId":"pack","size":1000,"sizeleft":1000,"trackedDownloadState":"downloading"}
	]`)
	if q := many[2]; q.status != requests.ImportProblem || q.progress == nil || *q.progress != 75 ||
		q.reason != "The file is not better than the one in the library." {
		t.Fatalf("many records: %+v", q)
	}
	if q := many[3]; q.status != requests.Downloading || q.progress == nil || *q.progress != 0 {
		t.Fatalf("same download ID on another series: %+v", q)
	}
}

func TestRequestQueueStates(t *testing.T) {
	for _, test := range []struct {
		status, state, queue string
		want                 requests.Status
	}{
		{"ok", "downloading", "downloading", requests.Downloading},
		{"ok", "downloading", "queued", requests.Downloading},
		{"ok", "downloading", "paused", requests.Downloading},
		{"ok", "downloading", "completed", requests.Importing},
		{"ok", "importPending", "completed", requests.Importing},
		{"ok", "importing", "completed", requests.Importing},
		{"ok", "ignored", "completed", requests.Importing},
		{"ok", "ignored", "downloading", requests.Downloading},
		{"ok", "importBlocked", "completed", requests.ImportProblem},
		{"ok", "failedPending", "failed", requests.ImportProblem},
		{"ok", "failed", "failed", requests.ImportProblem},
		{"warning", "downloading", "warning", requests.ImportProblem},
		{"error", "downloading", "failed", requests.ImportProblem},
		{"Warning", "ImportPending", "Completed", requests.ImportProblem},
		{"", "", "failed", requests.ImportProblem},
		{"", "", "warning", requests.ImportProblem},
		{"", "", "completed", requests.Importing},
		{"", "", "", requests.Downloading},
		{"notice", "verifying", "unpacking", requests.Downloading},
	} {
		record := queueRecord{TrackedDownloadStatus: test.status, TrackedDownloadState: test.state, Status: test.queue}
		if got := queueStatus(record); got != test.want {
			t.Errorf("%s/%s/%s: got %s, want %s", test.status, test.state, test.queue, got, test.want)
		}
	}
}

func TestRequestQueueUnknownState(t *testing.T) {
	queue := serveQueue(t, requests.Film, `[{"movieId":7,"size":10,"sizeleft":5,"trackedDownloadState":"somethingNew",
		"trackedDownloadStatus":"later","status":"somethingNew","newField":[1,2]}]`)
	if q := queue[7]; q.status != requests.Downloading || q.progress == nil || *q.progress != 50 {
		t.Fatalf("unknown state: %+v", q)
	}
}

func TestRequestSeriesFileStates(t *testing.T) {
	app := RequestApp{kind: requests.Series}
	series := func(monitored bool, seasons string) requestMedia {
		var m requestMedia
		data := fmt.Sprintf(`{"id":5,"tvdbId":50,"monitored":%t,"seasons":[%s]}`, monitored, seasons)
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	const specials = `{"seasonNumber":0,"monitored":true,"statistics":{"episodeCount":4,"episodeFileCount":0}}`
	for _, test := range []struct {
		name            string
		monitored       bool
		seasons         string
		want            requests.Status
		files, episodes int
	}{
		{"available", true, specials + `,{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":10,"episodeFileCount":10}}`, requests.Available, 10, 10},
		{"partial", true, `{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":10,"episodeFileCount":10}},
			{"seasonNumber":2,"monitored":true,"statistics":{"episodeCount":70,"episodeFileCount":2}}`, requests.Partial, 12, 80},
		{"unmonitored season ignored", true, `{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":10,"episodeFileCount":10}},
			{"seasonNumber":2,"monitored":false,"statistics":{"episodeCount":10,"episodeFileCount":0}}`, requests.Available, 10, 10},
		{"missing", true, `{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":10,"episodeFileCount":0}}`, requests.Missing, 0, 10},
		{"unmonitored", false, `{"seasonNumber":1,"monitored":false,"statistics":{"episodeCount":10,"episodeFileCount":3}}`, requests.Unmonitored, 3, 10},
		{"no episodes yet", true, ``, requests.Missing, 0, 0},
		// Sonarr's episodeCount holds every episode with a file, so this can't
		// happen upstream. If it does, files at or above the count are enough.
		{"file without counted episodes", true, `{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":0,"episodeFileCount":1}}`, requests.Available, 1, 0},
	} {
		var title requests.Title
		app.applyStatus(&title, series(test.monitored, test.seasons), nil)
		if title.Status != test.want || title.EpisodeFiles != test.files || title.Episodes != test.episodes {
			t.Errorf("%s: got %s with %d of %d", test.name, title.Status, title.EpisodeFiles, title.Episodes)
		}
	}

	// A queue entry wins over the file counts, and only downloads show progress.
	progress := 30
	partial := series(true, `{"seasonNumber":1,"monitored":true,"statistics":{"episodeCount":10,"episodeFileCount":4}}`)
	for _, queued := range []queuedTitle{
		{status: requests.Downloading, progress: &progress},
		{status: requests.Importing, progress: &progress},
		{status: requests.ImportProblem, progress: &progress, reason: "Not an upgrade"},
	} {
		var title requests.Title
		app.applyStatus(&title, partial, map[int]queuedTitle{5: queued})
		if title.Status != queued.status || title.Reason != queued.reason || (title.Progress != nil) != (queued.status == requests.Downloading) ||
			title.EpisodeFiles != 4 || title.Episodes != 10 {
			t.Errorf("queued %s: %+v", queued.status, title)
		}
	}
}

func TestRequestFilmStates(t *testing.T) {
	app := RequestApp{kind: requests.Film}
	for _, test := range []struct {
		m    requestMedia
		want requests.Status
	}{
		{requestMedia{ID: 1, Monitored: true, HasFile: true}, requests.Available},
		{requestMedia{ID: 1, Monitored: true}, requests.Missing},
		{requestMedia{ID: 1}, requests.Unmonitored},
	} {
		var title requests.Title
		app.applyStatus(&title, test.m, nil)
		if title.Status != test.want || title.Episodes != 0 {
			t.Errorf("%+v: got %+v", test.m, title)
		}
	}
}

func TestRequestQueueEdgeCases(t *testing.T) {
	// The tracked fields are nullable upstream. A queue status alone decides.
	queue := serveQueue(t, requests.Film, `[{"movieId":4,"status":"failed","size":100,"sizeleft":0},
		{"movieId":5,"status":"warning","size":100,"sizeleft":50},
		{"movieId":6,"status":"downloading","size":0,"sizeleft":0}]`)
	for id, want := range map[int]requests.Status{4: requests.ImportProblem, 5: requests.ImportProblem, 6: requests.Downloading} {
		if queue[id].status != want {
			t.Errorf("movie %d: got %+v, want %s", id, queue[id], want)
		}
	}
	if queue[4].reason != "Radarr could not import this download. Check its queue." {
		t.Errorf("reason without messages: %q", queue[4].reason)
	}

	// A record of a download seen before still counts for the state, in
	// either order.
	const downloading = `{"seriesId":2,"downloadId":"x","size":100,"sizeleft":50,"trackedDownloadState":"downloading"}`
	const blocked = `{"seriesId":2,"downloadId":"x","size":100,"sizeleft":50,"trackedDownloadStatus":"warning",
		"trackedDownloadState":"importBlocked","statusMessages":[{"title":"x","messages":["Not enough free space"]}]}`
	for _, records := range []string{"[" + downloading + "," + blocked + "]", "[" + blocked + "," + downloading + "]"} {
		q := serveQueue(t, requests.Series, records)[2]
		if q.status != requests.ImportProblem || q.reason != "There is not enough free space to import." ||
			q.progress == nil || *q.progress != 50 {
			t.Errorf("same download twice %s: %+v", records, q)
		}
	}

	// An imported record is left to the library, so the film shows available.
	queue = serveQueue(t, requests.Film, `[{"movieId":7,"status":"completed","size":100,"sizeleft":0,
		"trackedDownloadStatus":"ok","trackedDownloadState":"imported"}]`)
	if _, ok := queue[7]; ok {
		t.Fatalf("imported record counted: %+v", queue[7])
	}
	var film requests.Title
	RequestApp{kind: requests.Film}.applyStatus(&film, requestMedia{ID: 7, Monitored: true, HasFile: true}, queue)
	if film.Status != requests.Available {
		t.Fatalf("imported film: %+v", film)
	}

	// A download of unknown size has no progress in the JSON.
	var title requests.Title
	unknown := serveQueue(t, requests.Film, `[{"movieId":6,"downloadId":"y","size":0,"sizeleft":0,"trackedDownloadState":"downloading"}]`)
	RequestApp{kind: requests.Film}.applyStatus(&title, requestMedia{ID: 6, Monitored: true}, unknown)
	data, err := json.Marshal(title)
	if err != nil || title.Status != requests.Downloading || strings.Contains(string(data), "progress") {
		t.Fatalf("unknown size: %s, %v", data, err)
	}
}

func TestProblemReason(t *testing.T) {
	for _, test := range []struct {
		name     string
		messages []string
		want     string
	}{
		{"upgrade", []string{"Not an upgrade for existing episode file(s). Existing quality: WEBDL-1080p. New Quality HDTV-720p."},
			"The file is not better than the one in the library."},
		{"no files", []string{"No files found are eligible for import in /data/downloads/Mr. Robot.S01.1080p-GROUP"},
			"The download has no files that can be imported."},
		{"remote path", []string{"[/data/downloads/x y] is not a valid local path. You may need a Remote Path Mapping."},
			"Sonarr cannot reach the download folder. Check the remote path mapping."},
		{"sample", []string{"Sample"}, "The file is a sample."},
		{"release named sample", []string{"Sample.Show.S01E01.1080p"}, "Sonarr could not import this download. Check its queue."},
		{"download not grabbed, completed", []string{"Download wasn't grabbed by Sonarr and not in a category, Skipping."},
			"Sonarr did not grab this download. Import it by hand in Sonarr."},
		{"download not grabbed, failed", []string{"Download wasn't grabbed by sonarr, skipping"},
			"Sonarr did not grab this download, and it failed or is encrypted. Remove it in the download client."},
		{"title template as a message", []string{"One or more episodes expected in this release were not imported or missing from the release"},
			"Sonarr could not import this download. Check its queue."},
		{"duplicates", []string{"Not enough free space", "not enough free space", "Sample"},
			"There is not enough free space to import. The file is a sample."},
		{"unknown text", []string{"Error (/data/private/Film.mkv)", "Tracker PrivateTracker at tracker.example/announce?passkey=demo",
			"Show.S01E05.1080p.WEB-GROUP [DEADBEEF]"}, "Sonarr could not import this download. Check its queue."},
		{"nothing", nil, "Sonarr could not import this download. Check its queue."},
	} {
		if got := problemReason(nil, test.messages, "Sonarr"); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
	var many []string
	for _, r := range problemReasons {
		many = append(many, r.prefix)
	}
	got := problemReason(nil, many, "Radarr")
	if utf8.RuneCountInString(got) > reasonLimit || !strings.HasSuffix(got, ".") || got == "" {
		t.Fatalf("long reason: %d characters, %q", utf8.RuneCountInString(got), got)
	}
}

// TestProblemReasonTitles checks that a status message title only counts
// when it is one of the summary titles. Others are file or release names.
func TestProblemReasonTitles(t *testing.T) {
	for _, test := range []struct {
		name             string
		titles, messages []string
		want             string
	}{
		{"file name like a warning", []string{"Not Enough Free Space (2024).mkv"}, []string{"Sample"}, "The file is a sample."},
		{"release name like a warning", []string{"Download wasn't grabbed by Sonarr"}, nil, "Sonarr could not import this download. Check its queue."},
		{"Sonarr summary", []string{"One or more episodes expected in this release were not imported or missing from the release", "Show.S01E02.mkv"},
			[]string{"Not enough free space"}, "Some episodes in this release were not imported. There is not enough free space to import."},
		{"Radarr summary", []string{" one or more movies expected in this release were not imported or missing "}, nil,
			"Some films in this release were not imported."},
	} {
		if got := problemReason(test.titles, test.messages, "Sonarr"); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}

	// The same through the queue, for a failed and a finished download that
	// Sonarr did not grab.
	queue := serveQueue(t, requests.Series, `[
		{"seriesId":1,"downloadId":"a","size":10,"sizeleft":0,"status":"failed","trackedDownloadStatus":"warning",
			"trackedDownloadState":"downloading","statusMessages":[{"title":"Not Enough Free Space (2024).mkv","messages":["Download wasn't grabbed by sonarr, skipping"]}]},
		{"seriesId":2,"downloadId":"b","size":10,"sizeleft":0,"status":"completed","trackedDownloadStatus":"warning",
			"trackedDownloadState":"downloading","statusMessages":[{"title":"Show.S01","messages":["Download wasn't grabbed by Sonarr and not in a category, Skipping."]}]}]`)
	if got := queue[1].reason; got != "Sonarr did not grab this download, and it failed or is encrypted. Remove it in the download client." {
		t.Errorf("failed download: %q", got)
	}
	if got := queue[2].reason; got != "Sonarr did not grab this download. Import it by hand in Sonarr." {
		t.Errorf("finished download: %q", got)
	}
}

// TestProblemReasonLeaksNothing runs queue text with private details through
// List and checks the JSON the browser gets.
func TestProblemReasonLeaksNothing(t *testing.T) {
	records := `[{"seriesId":5,"downloadId":"a","size":10,"sizeleft":0,"trackedDownloadStatus":"warning",
		"trackedDownloadState":"importBlocked","statusMessages":[
		{"title":"Show.S01E05.1080p.WEB-GROUP [DEADBEEF]","messages":[
			"No files found are eligible for import in /data/downloads/Mr. Robot.S01.1080p-GROUP",
			"Error (/data/private/Film.mkv)",
			"Tracker PrivateTracker at tracker.example/announce?passkey=demo",
			"Show.S01E05.1080p.WEB-GROUP [DEADBEEF]"]}]}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/tag":
			fmt.Fprint(w, `[{"id":11,"label":"iglo-request"}]`)
		case "/api/v3/series":
			fmt.Fprint(w, `[{"id":5,"tvdbId":50,"title":"Mr. Robot","monitored":true,"tags":[11]}]`)
		case "/api/v3/qualityprofile":
			fmt.Fprint(w, `[]`)
		case "/api/v3/queue":
			fmt.Fprintf(w, `{"totalRecords":1,"records":%s}`, records)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := NewRequestApp(requests.Series, server.URL, "fixture", server.Client(), RequestRouting{})
	titles, err := app.List(t.Context())
	if err != nil || len(titles) != 1 || titles[0].Status != requests.ImportProblem {
		t.Fatalf("list: %+v, %v", titles, err)
	}
	data, err := json.Marshal(titles)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"/data", "Robot.S01", "1080p", "GROUP", "private", "Film.mkv", "tracker.example",
		"passkey", "demo", "announce", "DEADBEEF", "WEB-"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("JSON holds %q: %s", secret, data)
		}
	}
	if titles[0].Reason != "The download has no files that can be imported." {
		t.Errorf("reason: %q", titles[0].Reason)
	}
}
