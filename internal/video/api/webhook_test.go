package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

const webhookTestToken = "fixture-webhook-credential"

func deliverArr(handler http.Handler, token, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, video.WebhookPath, strings.NewReader(body))
	if token != "" {
		r.Header.Set(video.WebhookHeader, token)
	}
	handler.ServeHTTP(w, r)
	return w
}

func TestArrWebhookLimits(t *testing.T) {
	handler := NewArrWebhook(webhookTestToken, func([]string) { t.Error("unexpected scan") })
	body := `{"eventType":"Test","series":{"path":"/data/media/tv/Fixture"}}`
	for _, token := range []string{"", "manager-credential", "device-token"} {
		if status := deliverArr(handler, token, body).Code; status != http.StatusUnauthorized {
			t.Fatalf("invalid credential got HTTP %d", status)
		}
	}
	for i, example := range []struct {
		body string
		want int
	}{
		{body, http.StatusOK},
		{`{"eventType":"Other","series":"future payload shape"}`, http.StatusOK},
		{`{"eventType":`, http.StatusBadRequest},
		{body + strings.Repeat(" ", webhookLimit), http.StatusRequestEntityTooLarge},
	} {
		if status := deliverArr(handler, webhookTestToken, example.body).Code; status != example.want {
			t.Errorf("case %d got HTTP %d, want %d", i, status, example.want)
		}
	}

	handler = NewArrWebhook(webhookTestToken, func([]string) { t.Error("unexpected scan") })
	for range webhookBurst {
		if status := deliverArr(handler, webhookTestToken, body).Code; status != http.StatusOK {
			t.Fatalf("request within the window got HTTP %d", status)
		}
	}
	w := deliverArr(handler, webhookTestToken, body)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit got HTTP %d with headers %v", w.Code, w.Header())
	}
}

func TestArrWebhookScans(t *testing.T) {
	for _, example := range []struct {
		name, body string
		folders    []string
	}{
		{"film import", `{"eventType":"Download","movie":{"folderPath":"/data/media/movies/Film"},"movieFile":{"path":"/data/media/movies/Film/Film.mkv"}}`, []string{"movies"}},
		{"episode import", `{"eventType":"Download","episodeFile":{"path":"/data/media/tv/Series/episode.mkv"}}`, []string{"tv"}},
		{"anime import", `{"eventType":"Download","series":{"path":"/data/media/anime/Series"},"episodeFiles":[{"path":"/data/media/anime/Series/episode.mkv"}]}`, []string{"anime"}},
		{"rename", `{"eventType":"Rename","renamedEpisodeFiles":[{"path":"/data/media/anime/Series/New.mkv","previousPath":"/data/media/tv/Series/Old.mkv"}]}`, []string{"tv", "anime"}},
		{"upgrade", `{"eventType":"Download","isUpgrade":true,"movieFile":{"path":"/data/media/movies/New.mkv"},"deletedFiles":[{"path":"/data/media/movies/Old.mkv"}]}`, []string{"movies"}},
		{"episode delete", `{"eventType":"EpisodeFileDelete","episodeFile":{"path":"/data/media/tv/Series/old.mkv"}}`, []string{"tv"}},
		{"series delete", `{"eventType":"SeriesDelete","series":{"path":"/data/media/anime/Series"},"deletedFiles":true}`, []string{"anime"}},
		{"film file delete", `{"eventType":"MovieFileDelete","movieFile":{"path":"/data/media/movies/Film/old.mkv"}}`, []string{"movies"}},
		{"film delete", `{"eventType":"MovieDelete","movie":{"folderPath":"/data/media/movies/Film"},"deletedFiles":true}`, []string{"movies"}},
		{"outside", `{"eventType":"Download","movieFile":{"path":"/data/media/movies-4k/Film.mkv","sourcePath":"/data/media/movies/Other.mkv"}}`, nil},
	} {
		t.Run(example.name, func(t *testing.T) {
			t.Parallel()
			db, scanner := webhookTestScanner(t, meta.NewFFProbe("", time.Second, 1))
			handler := NewArrWebhook(webhookTestToken, scanner.QueueMediaPaths)
			for range 10 {
				if status := deliverArr(handler, webhookTestToken, example.body).Code; status != http.StatusOK {
					t.Fatalf("webhook got HTTP %d", status)
				}
			}
			if id, _ := scanner.Active(); id != "" {
				t.Fatal("scan started before the debounce window")
			}
			libraries, err := db.LibraryStatus(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ids := make(map[string]string)
			for _, library := range libraries {
				ids[library.Label] = library.ID
			}
			var want []string
			for _, folder := range example.folders {
				want = append(want, ids[folder])
			}
			if len(want) == 0 {
				time.Sleep(2200 * time.Millisecond)
				last, err := scanner.Last(t.Context())
				if err != nil || last != nil {
					t.Fatalf("outside path caused a scan: %v, %v", last, err)
				}
				return
			}
			last := waitForWebhookScan(t, scanner)
			var got []string
			for _, library := range last.Libraries {
				got = append(got, library.LibraryID)
			}
			if !reflect.DeepEqual(got, want) || last.Outcome != "succeeded" {
				t.Fatalf("scan = %+v, want libraries %v", last, want)
			}
			time.Sleep(2200 * time.Millisecond)
			next, err := scanner.Last(t.Context())
			if err != nil || next == nil || next.ID != last.ID {
				t.Fatalf("burst did not collapse to one scan: %v, %v", next, err)
			}
		})
	}
}

func TestManualRescanDuringWebhookScan(t *testing.T) {
	probe := webhookProbeGate{started: make(chan struct{}), release: make(chan struct{})}
	db, scanner := webhookTestScanner(t, probe)
	libraries, err := db.LibraryStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, library := range libraries {
		if library.Label != "movies" {
			continue
		}
		root, err := db.ResolveLibrary(t.Context(), library.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.WriteFile("Sample (2026).mkv", []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scanner.QueueMediaPaths([]string{"/data/media/movies/Sample (2026).mkv"})
	select {
	case <-probe.started:
	case <-time.After(5 * time.Second):
		t.Fatal("webhook scan did not reach the probe")
	}
	active, _ := scanner.Active()
	full := scanner.RequestIfActive()
	if full == "" || full == active || scanner.RequestIfActive() != full {
		t.Fatal("expected one queued full scan behind the webhook scan")
	}
	close(probe.release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		last, err := scanner.Last(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if last != nil && last.ID == full {
			if last.Outcome != "succeeded" || len(last.Libraries) != len(libraries) {
				t.Fatalf("manual scan did not cover all libraries: %+v", last)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the manual scan")
}

type webhookProbeGate struct {
	started chan struct{}
	release chan struct{}
}

func (p webhookProbeGate) Probe(ctx context.Context, _ *os.File) (meta.ProbeResult, error) {
	select {
	case <-p.started:
	default:
		close(p.started)
	}
	select {
	case <-p.release:
		return meta.ProbeResult{Media: &video.Media{Container: "matroska", Video: &video.Video{Codec: "h264"}}}, nil
	case <-ctx.Done():
		return meta.ProbeResult{}, ctx.Err()
	}
}

func webhookTestScanner(t *testing.T, prober meta.Prober) (*store.Store, *scan.Scanner) {
	t.Helper()
	root := t.TempDir()
	libraries := []video.LibraryConfig{
		{Name: "movies", Folder: "movies", Kind: video.Movies},
		{Name: "tv", Folder: "tv", Kind: video.Series},
		{Name: "anime", Folder: "anime", Kind: video.Anime},
	}
	for _, library := range libraries {
		if err := os.Mkdir(filepath.Join(root, library.Folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(t.Context(), store.Options{DatabasePath: filepath.Join(t.TempDir(), "catalogue.sqlite"), MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	scanner, err := scan.New(t.Context(), db, prober, scan.Config{Libraries: libraries})
	if err != nil {
		t.Fatal(err)
	}
	return db, scanner
}

func waitForWebhookScan(t *testing.T, scanner *scan.Scanner) *scan.Result {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		last, err := scanner.Last(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if last != nil {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for a webhook scan")
	return nil
}
