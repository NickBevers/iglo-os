package scan_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

type fakeProbe struct {
	calls           atomic.Int64
	boundaries      []video.Boundary
	unknownDuration bool
}

func (p *fakeProbe) Probe(_ context.Context, _ *os.File) (meta.ProbeResult, error) {
	p.calls.Add(1)
	duration := new(int64(600_000))
	if p.unknownDuration {
		duration = nil
	}
	return meta.ProbeResult{
		Media:      &video.Media{Container: "matroska", DurationMS: duration, Video: &video.Video{Codec: "h264"}},
		Boundaries: p.boundaries,
	}, nil
}

type fixture struct {
	t        testing.TB
	root, db string
	store    *store.Store
	scanner  *scan.Scanner
	probe    *fakeProbe
	scope    store.Scope
	library  string
}

func libraryFixture(t testing.TB, kind video.LibraryKind, fileLimit int) *fixture {
	t.Helper()
	tmp := t.TempDir()
	f := &fixture{t: t, root: filepath.Join(tmp, "media"), db: filepath.Join(tmp, "video.sqlite"), probe: &fakeProbe{}}
	f.put(".iglo-library", "empty folder marker")
	f.open(kind, fileLimit)
	t.Cleanup(func() { f.store.Close() })
	return f
}

func (f *fixture) open(kind video.LibraryKind, fileLimit int) {
	f.t.Helper()
	var err error
	f.store, err = store.Open(f.t.Context(), store.Options{MediaRoot: f.root, DatabasePath: f.db})
	check(f.t, err)
	f.scanner, err = scan.New(f.t.Context(), f.store, f.probe, scan.Config{
		FileLimit: fileLimit,
		Libraries: []video.LibraryConfig{{Name: "Fixture", Folder: "library", Kind: kind}},
	})
	check(f.t, err)
	libraries, err := f.store.LibraryStatus(f.t.Context())
	check(f.t, err)
	f.library = libraries[0].ID
	f.scope = store.Scope{DeviceID: "device-a", ViewerID: "viewer-a", LibraryIDs: []string{f.library}}
}

func (f *fixture) path(name string) string { return filepath.Join(f.root, "library", name) }

func (f *fixture) put(name, body string) {
	f.t.Helper()
	path := f.path(name)
	check(f.t, os.MkdirAll(filepath.Dir(path), 0755))
	check(f.t, os.WriteFile(path, []byte(body), 0600))
}

func (f *fixture) run() scan.LibraryResult {
	f.t.Helper()
	result, err := f.scanner.Scan(f.t.Context())
	check(f.t, err)
	if len(result.Libraries) != 1 {
		f.t.Fatalf("scan libraries = %d", len(result.Libraries))
	}
	return result.Libraries[0]
}

func (f *fixture) browse() []video.Item {
	f.t.Helper()
	page, err := f.store.Browse(f.t.Context(), f.scope, f.library, "", store.PageRequest{})
	check(f.t, err)
	return page.Items
}

func (f *fixture) detail(id string) video.Item {
	f.t.Helper()
	detail, err := f.store.Item(f.t.Context(), f.scope, id)
	check(f.t, err)
	return detail.Item
}

func (f *fixture) play(id string) store.Playback {
	f.t.Helper()
	p, err := f.store.PreparePlayback(f.t.Context(), f.scope, id)
	check(f.t, err)
	if p.File == nil {
		f.t.Fatalf("unsupported item %s: %s", id, p.UnsupportedReason)
	}
	f.t.Cleanup(func() { p.File.Close() })
	return p
}

func (f *fixture) event(id, session, eventID, kind string, seq, pos int64, outcome string, paused bool) store.ProgressAck {
	f.t.Helper()
	ack, err := f.store.ApplyProgress(f.t.Context(), f.scope, id, store.ProgressEvent{
		SessionID: session, EventID: eventID, Type: kind, Sequence: seq, PositionMS: pos, Outcome: outcome, Paused: paused,
	})
	check(f.t, err)
	return ack
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLibraryLifecycle(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	path := "A Light Below (2024)/A Light Below (2024).mkv"
	f.put(path, "original")
	f.put("A Light Below (2024)/movie.nfo", `<movie><title>À Light Below</title><year>2024</year><plot>A light in the city.</plot><runtime>120</runtime><uniqueid type="tmdb">900001</uniqueid></movie>`)
	f.put("A Light Below (2024)/poster.jpg", "art")
	f.put("A Light Below (2024)/A Light Below (2024).nl.forced.srt", "1\n00:00:00,000 --> 00:00:01,000\nHallo\n")
	f.put("A Light Below (2023).mkv", "")
	f.put("Missing Art (2022).mkv", "")
	outside := filepath.Join(t.TempDir(), "escape.mkv")
	check(t, os.WriteFile(outside, []byte("outside"), 0600))
	check(t, os.Symlink(outside, f.path("escape.mkv")))
	scanned := f.run()
	if scanned.Files != 3 || scanned.Probed != 3 || scanned.SkippedSymlinks != 1 {
		t.Fatalf("first scan %+v", scanned)
	}
	matches, err := f.store.Search(t.Context(), f.scope, "a light below", store.PageRequest{})
	check(t, err)
	if len(matches.Items) != 2 {
		t.Fatalf("search result count %d", len(matches.Items))
	}
	var film, other video.Item
	for _, item := range matches.Items {
		if *item.Year == 2024 {
			film = item
		} else {
			other = item
		}
	}
	if film.ID == other.ID || film.ProviderIDs["tmdb"] != "900001" || film.Title != "À Light Below" ||
		len(film.Artwork) != 1 || *film.DurationMS != 7_200_000 || other.Title != "A Light Below" || len(other.Artwork) != 0 {
		t.Fatalf("unexpected metadata: %+v %+v", film, other)
	}
	if unchanged := f.run(); unchanged.Probed != 0 || f.probe.calls.Load() != 3 {
		t.Fatalf("unchanged scans reprobed %d files", unchanged.Probed)
	}
	f.put("A New Import (2025).mkv", "")
	if newScan := f.run(); newScan.Probed != 1 || newScan.Files != 4 {
		t.Fatalf("import scan %+v", newScan)
	}
	p := f.play(film.ID)
	if len(p.Media.SubtitleTracks) != 1 || p.Media.SubtitleTracks[0].Language != "nl" || !p.Media.SubtitleTracks[0].Forced {
		t.Fatalf("subtitles %+v", p.Media.SubtitleTracks)
	}
	subID := p.Media.SubtitleTracks[0].ID
	sub, _, err := f.store.OpenSubtitle(t.Context(), f.scope, subID)
	check(t, err)
	sub.Close()
	f.event(film.ID, p.SessionID, "start", "start", 1, 0, "", false)
	f.event(film.ID, p.SessionID, "progress", "progress", 2, 123_000, "", false)

	moved := "A Light Below (2024)/A Light Below (2024) [1080p].mkv"
	check(t, os.Rename(f.path(path), f.path(moved)))
	f.run()
	same := f.detail(film.ID)
	if same.AddedAt != film.AddedAt || same.Viewer.ResumeMS != 123_000 {
		t.Fatalf("move lost identity or resume %+v", same)
	}
	if _, _, err := f.store.OpenSubtitle(t.Context(), f.scope, subID); !errors.Is(err, video.ErrMediaChanged) {
		t.Fatalf("old subtitle %v", err)
	}
	f.put("replacement.tmp", "replacement")
	check(t, os.Rename(f.path("replacement.tmp"), f.path(moved)))
	f.run()
	if got := f.detail(film.ID); got.Viewer.ResumeMS != 123_000 {
		t.Fatalf("replacement lost resume %+v", got.Viewer)
	}
	old, err := io.ReadAll(p.File)
	check(t, err)
	if string(old) != "original" {
		t.Fatalf("retained handle reads %q", old)
	}
	current, err := f.store.ResolveFile(t.Context(), f.scope, film.ID)
	check(t, err)
	defer current.Close()
	data, err := io.ReadAll(current)
	check(t, err)
	if string(data) != "replacement" {
		t.Fatalf("new handle reads %q", data)
	}
	_, err = f.store.ResolveFile(t.Context(), store.Scope{}, film.ID)
	if !errors.Is(err, video.ErrNotFound) {
		t.Fatalf("ungranted resolution %v", err)
	}
	if _, _, err := f.store.OpenArtwork(t.Context(), f.scope, other.ID, "primary"); !errors.Is(err, video.ErrArtworkMissing) {
		t.Fatalf("missing artwork %v", err)
	}

	check(t, os.Rename(f.root, f.root+".offline"))
	result, err := f.scanner.Scan(t.Context())
	var unavailable video.Unavailable
	if !errors.As(err, &unavailable) || result.Libraries[0].Reason != "mount_missing" {
		t.Fatalf("offline scan %+v %v", result, err)
	}
	libraries, err := f.store.LibraryStatus(t.Context())
	check(t, err)
	if libraries[0].ItemCount != 4 || libraries[0].State != "unavailable" {
		t.Fatalf("offline status %+v", libraries)
	}
	if _, err := f.store.Item(t.Context(), f.scope, film.ID); !errors.As(err, &unavailable) {
		t.Fatalf("offline read %v", err)
	}
	f.event(film.ID, p.SessionID, "offline", "progress", 3, 150_000, "", false)
	check(t, os.Rename(f.root+".offline", f.root))
	f.run()
	if got := f.detail(film.ID); got.Viewer.ResumeMS != 150_000 {
		t.Fatalf("recovery lost progress %+v", got.Viewer)
	}

	check(t, os.Remove(f.path(moved)))
	f.run()
	if _, err := f.store.Item(t.Context(), f.scope, film.ID); !errors.Is(err, video.ErrNotFound) {
		t.Fatalf("removed detail %v", err)
	}
	f.put(moved, "returned")
	f.run()
	check(t, f.store.Close())
	f.open(video.Movies, 0)
	last, err := f.scanner.Last(t.Context())
	check(t, err)
	if last == nil || last.Libraries[0].Files != 4 {
		t.Fatalf("persisted last scan %+v", last)
	}
	if got := f.detail(film.ID); got.Viewer.ResumeMS != 150_000 {
		t.Fatalf("retired item did not recover %+v", got.Viewer)
	}
	if got := f.run(); got.Probed != 0 {
		t.Fatalf("restart reprobed %+v", got)
	}
}

func TestEmptyAndBoundedScan(t *testing.T) {
	f := libraryFixture(t, video.Movies, 1)
	if got := f.run(); got.State != "empty" {
		t.Fatalf("marked empty root %+v", got)
	}
	check(t, os.Remove(f.path(".iglo-library")))
	if got := f.run(); got.State != "empty" {
		t.Fatalf("empty root %+v", got)
	}
	f.put("First (2020).mkv", "")
	f.run()
	id := f.browse()[0].ID
	check(t, os.Remove(f.path("First (2020).mkv")))
	f.put("Second (2020).mkv", "")
	f.put("Third (2020).mkv", "")
	_, err := f.scanner.Scan(t.Context())
	if !errors.Is(err, scan.ErrFileLimit) {
		t.Fatalf("budget result %v", err)
	}
	rows, err := f.store.LibraryStatus(t.Context())
	check(t, err)
	if rows[0].ItemCount != 1 {
		t.Fatalf("budget removed published rows %+v", rows)
	}
	f.put("First (2020).mkv", "")
	check(t, os.Remove(f.path("Second (2020).mkv")))
	check(t, os.Remove(f.path("Third (2020).mkv")))
	f.run()
	f.detail(id)
}

func TestPinnedPages(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("Alpha (2020).mkv", "")
	f.put("Beta (2020).mkv", "")
	f.put("Gamma (2020).mkv", "")
	f.run()
	beta := f.browse()[1]
	request := store.PageRequest{Limit: 1}
	first, err := f.store.Browse(t.Context(), f.scope, f.library, "title_asc", request)
	check(t, err)
	if first.NextCursor == nil {
		t.Fatal("missing next cursor")
	}
	request.Cursor = *first.NextCursor
	_, err = f.store.MarkWatched(t.Context(), f.scope, beta.ID, "watched-beta", true)
	check(t, err)
	f.put("Aardvark (2020).mkv", "")
	f.run()
	page, err := f.store.Browse(t.Context(), f.scope, f.library, "title_asc", request)
	check(t, err)
	if len(page.Items) != 1 || page.Items[0].ID != beta.ID || page.Items[0].Viewer.Watched ||
		*first.Snapshot != *page.Snapshot {
		t.Fatalf("pinned page changed %+v", page)
	}
	other := f.scope
	other.DeviceID = "other"
	if _, err := f.store.Browse(t.Context(), other, f.library, "title_asc", request); !errors.Is(err, video.ErrInvalidCursor) {
		t.Fatalf("cursor on another device %v", err)
	}
	other = f.scope
	other.LibraryIDs = nil
	if _, err := f.store.Browse(t.Context(), other, f.library, "title_asc", request); !errors.Is(err, video.ErrCursorExpired) {
		t.Fatalf("cursor after grant reduction %v", err)
	}
	check(t, os.Rename(f.root, f.root+".offline"))
	f.scanner.Scan(t.Context())
	var unavailable video.Unavailable
	if _, err := f.store.Browse(t.Context(), f.scope, f.library, "title_asc", request); !errors.As(err, &unavailable) {
		t.Fatalf("cursor during outage %v", err)
	}
}

func TestAnimeAndSharedFile(t *testing.T) {
	f := libraryFixture(t, video.Anime, 0)
	f.put("Kite Observatory/tvshow.nfo", `<tvshow><title>Kite Observatory</title><uniqueid type="tvdb">900003</uniqueid></tvshow>`)
	f.put("Kite Observatory/Season 00/Kite Observatory - S00E01.mkv", "")
	f.put("Kite Observatory/Season 01/Kite Observatory - S01E02-E03 - Signal.mkv", "")
	f.put("Kite Observatory/Season 01/Kite Observatory - S01E04E05.mkv", "")
	f.put("Kite Observatory/[Group] Kite Observatory - 100 [1080p].mkv", "")
	f.put("Kite Observatory/[Group] Kite Observatory - 99 [1080p].mkv", "")
	f.run()
	series := f.browse()[0]
	if series.ProviderIDs["tvdb"] != "900003" {
		t.Fatalf("series provider IDs %+v", series.ProviderIDs)
	}
	seasons, err := f.store.Seasons(t.Context(), f.scope, series.ID, store.PageRequest{})
	check(t, err)
	if len(seasons.Items) != 3 || *seasons.Items[0].Numbering.Season != 0 || seasons.Items[2].Numbering.Season != nil {
		t.Fatalf("seasons %+v", seasons)
	}
	regular, err := f.store.Episodes(t.Context(), f.scope, seasons.Items[1].ID, store.PageRequest{})
	check(t, err)
	absolute, err := f.store.Episodes(t.Context(), f.scope, seasons.Items[2].ID, store.PageRequest{})
	check(t, err)
	if len(regular.Items) != 4 || *regular.Items[0].Numbering.Episode != 2 || *regular.Items[3].Numbering.Episode != 5 {
		t.Fatalf("multi episode order %+v", regular.Items)
	}
	ep2, ep3 := regular.Items[0], regular.Items[1]
	second, err := f.store.PreparePlayback(t.Context(), f.scope, ep3.ID)
	check(t, err)
	if second.UnsupportedReason != "episode_boundary_unknown" || second.File != nil || second.SourceStartMS != nil {
		t.Fatalf("second shared episode playback %+v", second)
	}
	p := f.play(ep2.ID)
	f.event(ep2.ID, p.SessionID, "s", "start", 1, 0, "", false)
	f.event(ep2.ID, p.SessionID, "e", "stop", 2, 560_000, "ended", false)
	if !f.detail(ep2.ID).Viewer.Watched || !f.detail(ep3.ID).Viewer.Watched {
		t.Fatal("whole file did not mark all episodes watched")
	}
	if len(absolute.Items) != 2 || *absolute.Items[0].Numbering.Absolute != 99 || *absolute.Items[1].Numbering.Absolute != 100 {
		t.Fatalf("absolute episode order %+v", absolute.Items)
	}
	_, err = f.store.MarkWatched(t.Context(), f.scope, absolute.Items[0].ID, "m", true)
	check(t, err)
	next, err := f.store.NextUp(t.Context(), f.scope, store.PageRequest{})
	check(t, err)
	if len(next.Items) != 1 || next.Items[0].ID != absolute.Items[1].ID {
		t.Fatalf("next up %+v", next.Items)
	}
}

func TestKnownSharedFileBoundaries(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	f.probe.boundaries = []video.Boundary{{StartMS: 0, EndMS: 250_000}, {StartMS: 250_000, EndMS: 600_000}}
	f.put("Show/Season 01/Show - S01E02E03.mkv", "")
	f.run()
	seasons, err := f.store.Seasons(t.Context(), f.scope, f.browse()[0].ID, store.PageRequest{})
	check(t, err)
	episodes, err := f.store.Episodes(t.Context(), f.scope, seasons.Items[0].ID, store.PageRequest{})
	check(t, err)
	first, second := episodes.Items[0], episodes.Items[1]
	p := f.play(second.ID)
	if *p.SourceStartMS != 250_000 || *p.SourceEndMS != 600_000 || *p.Media.DurationMS != 350_000 {
		t.Fatalf("second playback %+v", p)
	}
	f.event(second.ID, p.SessionID, "start", "start", 1, 0, "", false)
	f.event(second.ID, p.SessionID, "stop", "stop", 2, 350_000, "ended", false)
	if !f.detail(second.ID).Viewer.Watched || f.detail(first.ID).Viewer.Watched {
		t.Fatal("bounded playback changed sibling")
	}
}

func TestProgressOrderingAndThreshold(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("Film (2024).mkv", "")
	f.run()
	id := f.browse()[0].ID
	p := f.play(id)
	bad := store.ProgressEvent{SessionID: p.SessionID, EventID: "early", Type: "progress", Sequence: 2, PositionMS: 100_000}
	if _, err := f.store.ApplyProgress(t.Context(), f.scope, id, bad); !errors.Is(err, video.ErrStartRequired) {
		t.Fatalf("no start %v", err)
	}
	f.event(id, p.SessionID, "s", "start", 1, 0, "", false)
	applied := f.event(id, p.SessionID, "new", "progress", 3, 130_000, "", false)
	f.event(id, p.SessionID, "seek", "seek", 4, 90_000, "", false)
	ignored := f.event(id, p.SessionID, "old", "progress", 2, 60_000, "", false)
	if ignored.Applied || ignored.LastSequence != 4 || ignored.Viewer.ResumeMS != 90_000 {
		t.Fatalf("ignored %+v", ignored)
	}
	retry := f.event(id, p.SessionID, "new", "progress", 3, 130_000, "", false)
	if retry.LastSequence != applied.LastSequence || retry.Viewer.ResumeMS != applied.Viewer.ResumeMS {
		t.Fatalf("retry %+v %+v", retry, applied)
	}
	bad.EventID, bad.Sequence = "reused-sequence", 3
	if _, err := f.store.ApplyProgress(t.Context(), f.scope, id, bad); !errors.Is(err, video.ErrEventConflict) {
		t.Fatalf("sequence conflict %v", err)
	}
	oldUnstarted := f.play(id)
	newer := f.play(id)
	start := f.event(id, newer.SessionID, "new-start", "start", 1, 0, "", false)
	if start.Viewer.ResumeMS != 90_000 {
		t.Fatalf("start lowered resume %+v", start)
	}
	for _, older := range []store.Playback{p, oldUnstarted} {
		stale := store.ProgressEvent{SessionID: older.SessionID, EventID: "s", Type: "start", Sequence: 1}
		if _, err := f.store.ApplyProgress(t.Context(), f.scope, id, stale); !errors.Is(err, video.ErrSessionClosed) {
			t.Fatalf("superseded session %v", err)
		}
	}
	failed := f.event(id, newer.SessionID, "failed", "stop", 2, 0, "failed", false)
	if failed.Viewer.ResumeMS != 90_000 || failed.Viewer.Watched {
		t.Fatalf("failed stop changed resume %+v", failed)
	}
	other := f.scope
	other.ViewerID = "viewer-b"
	detail, err := f.store.Item(t.Context(), other, id)
	check(t, err)
	if detail.Item.Viewer.ResumeMS != 0 || detail.Item.Viewer.Watched {
		t.Fatalf("viewer progress leaked %+v", detail.Item.Viewer)
	}

	third := f.play(id)
	f.event(id, third.SessionID, "third-start", "start", 1, 552_000, "", false)
	if got := f.event(id, third.SessionID, "third-pause", "pause", 2, 562_000, "", true); got.Viewer.Watched {
		t.Fatal("marked early")
	}
	if got := f.event(id, third.SessionID, "third-stalled", "progress", 3, 562_000, "", false); got.Viewer.Watched {
		t.Fatal("paused time counted")
	}
	if got := f.event(id, third.SessionID, "third-play", "progress", 4, 582_000, "", false); !got.Viewer.Watched || got.Viewer.ResumeMS != 0 {
		t.Fatalf("above threshold %+v", got)
	}
	before := f.detail(id).Viewer.LastPlayedAt
	ack, err := f.store.MarkWatched(t.Context(), f.scope, id, "manual", false)
	check(t, err)
	if ack.Viewer.Watched || !ack.Viewer.LastPlayedAt.Equal(*before) {
		t.Fatalf("manual unwatched %+v", ack)
	}
	bad = store.ProgressEvent{SessionID: third.SessionID, EventID: "after-manual", Type: "progress", Sequence: 5, PositionMS: 595_000}
	if _, err := f.store.ApplyProgress(t.Context(), f.scope, id, bad); !errors.Is(err, video.ErrSessionClosed) {
		t.Fatalf("manual closure %v", err)
	}
	_, err = f.store.MarkWatched(t.Context(), f.scope, id, "manual-again", true)
	check(t, err)
	ack, err = f.store.MarkWatched(t.Context(), f.scope, id, "manual", false)
	check(t, err)
	if ack.Viewer.Watched || !f.detail(id).Viewer.Watched {
		t.Fatal("manual retry changed current state")
	}
}

func TestAmbiguousMoveGetsNewID(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	f.put("First/Same (2024).mkv", "1")
	f.put("Second/Same (2024).mkv", "2")
	f.run()
	before := f.browse()
	if len(before) != 2 {
		t.Fatalf("initial duplicates %+v", before)
	}
	check(t, os.MkdirAll(f.path("Third"), 0755))
	check(t, os.Rename(f.path("First/Same (2024).mkv"), f.path("Third/Same (2024).mkv")))
	f.run()
	after := f.browse()
	if len(after) != 2 {
		t.Fatalf("duplicates after move %+v", after)
	}
	var kept int
	for _, item := range after {
		for _, old := range before {
			if item.ID == old.ID {
				kept++
			}
		}
	}
	if kept != 1 {
		t.Fatalf("continuity matched %d IDs", kept)
	}
}

func TestAbsoluteOnlyAndUnknownDuration(t *testing.T) {
	f := libraryFixture(t, video.Anime, 0)
	f.probe.unknownDuration = true
	f.put("Show/[Group] Show - 13 [1080p].mkv", "")
	f.put("Show/[Group] Show - 14 [1080p].mkv", "")
	f.run()
	seasons, err := f.store.Seasons(t.Context(), f.scope, f.browse()[0].ID, store.PageRequest{})
	check(t, err)
	if len(seasons.Items) != 1 || seasons.Items[0].Title != "Episodes" || *seasons.Items[0].Numbering.Season != 1 {
		t.Fatalf("synthetic seasons %+v", seasons)
	}
	episodes, err := f.store.Episodes(t.Context(), f.scope, seasons.Items[0].ID, store.PageRequest{})
	check(t, err)
	ep := episodes.Items[0]
	if ep.Numbering.Season != nil || ep.Numbering.Episode != nil || ep.DurationMS != nil || *ep.Numbering.Absolute != 13 {
		t.Fatalf("absolute episode %+v", ep)
	}
	p := f.play(ep.ID)
	f.event(ep.ID, p.SessionID, "start", "start", 1, 95_000, "", false)
	ack := f.event(ep.ID, p.SessionID, "progress", "progress", 2, 123_000, "", false)
	if ack.Viewer.ResumeMS != 123_000 || ack.Viewer.Watched {
		t.Fatalf("unknown duration progress %+v", ack)
	}
	ack = f.event(ep.ID, p.SessionID, "ended", "stop", 3, 123_000, "ended", false)
	if ack.Viewer.ResumeMS != 0 || !ack.Viewer.Watched {
		t.Fatalf("unknown duration completion %+v", ack)
	}
}

func TestVerifiedNumberingCorrection(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	first := "Show/Season 01/Show - S01E02"
	second := "Show/Season 01/Show - S01E03"
	f.put(first+".mkv", "episode")
	f.put(first+".nfo", `<episodedetails><title>Signal</title><uniqueid type="tvdb">42</uniqueid></episodedetails>`)
	f.run()
	seasons, err := f.store.Seasons(t.Context(), f.scope, f.browse()[0].ID, store.PageRequest{})
	check(t, err)
	episodes, err := f.store.Episodes(t.Context(), f.scope, seasons.Items[0].ID, store.PageRequest{})
	check(t, err)
	id := episodes.Items[0].ID
	_, err = f.store.MarkWatched(t.Context(), f.scope, id, "watched", true)
	check(t, err)
	for _, suffix := range []string{".mkv", ".nfo"} {
		check(t, os.Rename(f.path(first+suffix), f.path(second+suffix)))
	}
	f.run()
	item := f.detail(id)
	if *item.Numbering.Episode != 3 || !item.Viewer.Watched {
		t.Fatalf("corrected episode %+v", item)
	}
}
