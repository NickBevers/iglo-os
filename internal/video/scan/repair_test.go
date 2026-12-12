package scan_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

type hookProbe struct {
	fakeProbe
	attempts atomic.Int64
	hook     func(*os.File) error
}

func (p *hookProbe) Probe(ctx context.Context, file *os.File) (meta.ProbeResult, error) {
	p.attempts.Add(1)
	if err := p.hook(file); err != nil {
		return meta.ProbeResult{}, err
	}
	return p.fakeProbe.Probe(ctx, file)
}

func (f *fixture) useProbe(p meta.Prober, timeout time.Duration) {
	f.t.Helper()
	var err error
	f.scanner, err = scan.New(f.t.Context(), f.store, p, scan.Config{
		Concurrency: 1,
		WalkTimeout: timeout,
		Libraries:   []video.LibraryConfig{{Name: "Fixture", Folder: "library", Kind: video.Movies}},
	})
	check(f.t, err)
}

func TestFileRemovedBetweenWalkAndProbe(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("A (2000).mkv", "a")
	f.put("B (2001).mkv", "b")
	f.run()
	before, err := f.store.Browse(t.Context(), f.scope, f.library, "", store.PageRequest{})
	check(t, err)
	play := f.play(before.Items[0].ID)
	f.event(before.Items[0].ID, play.SessionID, "start", "start", 1, 0, "", false)

	check(t, os.Remove(f.path("B (2001).mkv")))
	f.put("C (2002).mkv", "c")
	f.put("D (2003).mkv", "d")
	f.put("E (2004).mkv", "e")
	p := &hookProbe{hook: func(file *os.File) error {
		if strings.HasSuffix(file.Name(), "C (2002).mkv") {
			return os.Remove(f.path("D (2003).mkv"))
		}
		return nil
	}}
	f.useProbe(p, 0)
	result, err := f.scanner.Scan(t.Context())
	if !errors.Is(err, scan.ErrScanFailed) || result.Outcome != "failed" || len(result.Libraries) != 1 {
		t.Fatalf("scan result %+v, %v", result, err)
	}
	if got := result.Libraries[0]; got.State != "ok" || got.SkippedEntries != 1 || got.Probed != 2 {
		t.Fatalf("incomplete library %+v", got)
	}
	after, err := f.store.Browse(t.Context(), f.scope, f.library, "", store.PageRequest{})
	check(t, err)
	if after.Revision != before.Revision || len(after.Items) != 2 {
		t.Fatalf("incomplete scan changed browse %+v", after)
	}
	_, err = f.store.Session(t.Context(), f.scope, play.SessionID)
	check(t, err)
	content, err := io.ReadAll(play.File)
	check(t, err)
	if string(content) != "a" {
		t.Fatalf("retained file = %q", content)
	}
}

func TestFailedProbeRetriesAfterBackoff(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	name := "A (2000).mkv"
	f.put(name, "a")
	fail := true
	p := &hookProbe{hook: func(*os.File) error {
		if fail {
			return context.DeadlineExceeded
		}
		return nil
	}}
	f.useProbe(p, 0)
	if result := f.run(); result.ProbeFailures != 1 || result.Probed != 1 {
		t.Fatalf("failed probe scan %+v", result)
	}
	id := f.browse()[0].ID
	play, err := f.store.PreparePlayback(t.Context(), f.scope, id)
	check(t, err)
	if play.UnsupportedReason != "probe_failed" {
		t.Fatalf("failed probe verdict %+v", play)
	}
	info, err := os.Stat(f.path(name))
	check(t, err)
	fp := store.Fingerprint{Size: info.Size(), MTime: info.ModTime().UnixNano()}
	if _, hit, err := f.store.CachedProbe(t.Context(), f.library, name, fp); err != nil || hit {
		t.Fatalf("failed probe reported a cache hit: %v, %v", hit, err)
	}
	fail = false
	if result := f.run(); result.Probed != 0 {
		t.Fatalf("retried before deadline %+v", result)
	}
	check(t, f.store.RecordProbeAttempt(t.Context(), f.library, name, fp, time.Now().Add(-2*time.Hour), true))
	if result := f.run(); result.Probed != 1 || result.ProbeFailures != 0 {
		t.Fatalf("retry scan %+v", result)
	}
	f.play(id)
	if result := f.run(); result.Probed != 0 || p.attempts.Load() != 2 {
		t.Fatalf("successful retry did not populate cache %+v", result)
	}
}

func TestScanRefreshesLegacyVideoDisplay(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	name := "A (2000).mkv"
	f.put(name, "a")
	f.put("B (2001).mkv", "b")
	f.run()
	id := f.browse()[0].ID

	ctx := t.Context()
	db, err := sql.Open("sqlite", f.db)
	check(t, err)
	_, err = db.ExecContext(ctx, "UPDATE files SET video_display=NULL,revision='legacy' WHERE path=?", name)
	check(t, err)
	check(t, db.Close())

	f.useProbe(&hookProbe{hook: func(*os.File) error { return context.DeadlineExceeded }}, 0)
	if result := f.run(); result.Probed != 1 || result.ProbeFailures != 1 {
		t.Fatalf("legacy refresh scan %+v", result)
	}
	if play := f.play(id); play.VideoDisplay != (meta.VideoDisplay{}) {
		t.Fatalf("legacy display after failed refresh = %+v", play.VideoDisplay)
	}
	if result := f.run(); result.Probed != 0 {
		t.Fatalf("retried legacy refresh before backoff ended %+v", result)
	}

	info, err := os.Stat(f.path(name))
	check(t, err)
	fp := store.Fingerprint{Size: info.Size(), MTime: info.ModTime().UnixNano()}
	check(t, f.store.RecordProbeAttempt(ctx, f.library, name, fp, time.Now().Add(-2*time.Hour), true))
	f.useProbe(f.probe, 0)
	if result := f.run(); result.Probed != 1 || result.ProbeFailures != 0 {
		t.Fatalf("legacy refresh retry %+v", result)
	}
	if result := f.run(); result.Probed != 0 {
		t.Fatalf("reprobed confirmed unknown display metadata %+v", result)
	}
}

func TestQualityUpgradeAfterRetirement(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	playing, watched := "A (2000)/A (2000) WEBDL-720p.mkv", "B (2001)/B (2001) WEBDL-720p.mkv"
	f.put(playing, "a")
	f.put(watched, "b")
	f.run()
	original := f.browse()
	p := f.play(original[0].ID)
	f.event(original[0].ID, p.SessionID, "start", "start", 1, 0, "", false)
	f.event(original[0].ID, p.SessionID, "progress", "progress", 2, 123_000, "", false)
	_, err := f.store.MarkWatched(t.Context(), f.scope, original[1].ID, "watched", true)
	check(t, err)

	check(t, os.Remove(f.path(playing)))
	check(t, os.Remove(f.path(watched)))
	if result := f.run(); result.State != "empty" {
		t.Fatalf("retirement scan %+v", result)
	}
	f.put("A (2000)/A (2000) Bluray-1080p.mkv", "aa")
	f.put("B (2001)/B (2001) Bluray-1080p.mkv", "bb")
	f.run()
	items := f.browse()
	if len(items) != 2 || items[0].ID != original[0].ID || items[0].Viewer.ResumeMS != 123_000 ||
		items[1].ID != original[1].ID || !items[1].Viewer.Watched || !items[1].AddedAt.Equal(original[1].AddedAt) {
		t.Fatalf("upgrade lost identity or progress %+v", items)
	}
}

func TestDuplicateLibraryFolderWarning(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("A (2000).mkv", "a")
	scanner, err := scan.New(t.Context(), f.store, f.probe, scan.Config{Libraries: []video.LibraryConfig{
		{Name: "Movies", Folder: "library", Kind: video.Movies},
		{Name: "Anime movies", Folder: "library", Kind: video.AnimeMovies},
		{Name: "Series", Folder: "series", Kind: video.Series},
	}})
	check(t, err)
	check(t, os.MkdirAll(filepath.Join(f.root, "series"), 0755))
	result, err := scanner.Scan(t.Context())
	check(t, err)
	if len(result.Libraries) != 2 || len(result.Warnings) != 1 ||
		!strings.Contains(result.Warnings[0], "Anime movies") || !strings.Contains(result.Warnings[0], "Movies") {
		t.Fatalf("scan status %+v", result)
	}
	status, err := f.store.LibraryStatus(t.Context())
	check(t, err)
	if len(status) != 2 || status[0].ID != f.library || status[0].Label != "Movies" ||
		status[0].Warning != result.Warnings[0] || status[0].ItemCount != 1 || status[1].Label != "Series" {
		t.Fatalf("library status %+v", status)
	}
}

func TestWatchdogAbandonsStalledCollection(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("Before (2000).mkv", "b")
	f.run()
	before := f.browse()[0]
	check(t, os.Remove(f.path("Before (2000).mkv")))
	f.put("After (2001).mkv", "a")
	stalled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int64
	p := &hookProbe{hook: func(*os.File) error {
		if calls.Add(1) == 1 {
			close(stalled)
			<-release
		}
		return nil
	}}
	f.useProbe(p, 100*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := f.scanner.Scan(ctx)
	if !errors.Is(err, scan.ErrScanFailed) || len(result.Libraries) != 1 || !result.Libraries[0].Incomplete {
		t.Fatalf("watchdog result %+v, %v", result, err)
	}
	select {
	case <-stalled:
	default:
		t.Fatal("collector never reached the stall")
	}
	if items := f.browse(); len(items) != 1 || items[0].ID != before.ID {
		t.Fatalf("watchdog changed the published catalogue %+v", items)
	}
	if _, err := f.scanner.Scan(ctx); err != nil {
		t.Fatalf("reconcile after watchdog: %v", err)
	}
	if items := f.browse(); len(items) != 1 || items[0].Title != "After" {
		t.Fatalf("replacement reconcile did not publish %+v", items)
	}
}

func TestArtworkRevisionUsesSourceFingerprint(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("Film (2000).mkv", "film")
	f.put("poster.jpg", "abc")
	f.run()
	item := f.browse()[0]
	info, err := os.Stat(f.path("poster.jpg"))
	check(t, err)
	readRevision := func() string {
		t.Helper()
		file, revision, err := f.store.OpenArtwork(t.Context(), f.scope, item.ID, "primary")
		check(t, err)
		check(t, file.Close())
		return revision.Advertised
	}
	first := readRevision()
	if first != item.Artwork[0].Revision {
		t.Fatalf("first revision %q", first)
	}
	f.put("poster.jpg", "def")
	check(t, os.Chtimes(f.path("poster.jpg"), info.ModTime(), info.ModTime()))
	if cached := readRevision(); cached != first {
		t.Fatalf("unchanged fingerprint gave revision %q, want %q", cached, first)
	}
	later := info.ModTime().Add(time.Second)
	check(t, os.Chtimes(f.path("poster.jpg"), later, later))
	if refreshed := readRevision(); refreshed == first || readRevision() != refreshed {
		t.Fatalf("artwork did not keep refreshed revision %q", refreshed)
	}
}
