package scan_test

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

type frameGrabFunc func(context.Context, *os.File, meta.FrameInterval, io.Writer) error

const testPlaybackQuietPeriod = 100 * time.Millisecond

func (g frameGrabFunc) GrabFrame(ctx context.Context, file *os.File, interval meta.FrameInterval, dst io.Writer) error {
	return g(ctx, file, interval, dst)
}

type frameProbe struct{ fakeProbe }

func (p *frameProbe) Probe(ctx context.Context, file *os.File) (meta.ProbeResult, error) {
	result, err := p.fakeProbe.Probe(ctx, file)
	switch name := file.Name(); {
	case strings.HasSuffix(name, "E02.mkv"):
		result.Boundaries = []video.Boundary{{StartMS: 60_000, EndMS: 120_000}, {StartMS: 300_000, EndMS: 420_000}}
	case strings.HasSuffix(name, "E03.mkv"):
		result.Media.Video.HDRFormat = "hdr10"
	case strings.HasSuffix(name, "E04.mkv"):
		result.VideoDisplay = &meta.VideoDisplay{ColorTransfer: new("smpte2084")}
	case strings.HasSuffix(name, "E05.mkv"):
		result.Media.Video.HDRFormat = "sdr"
		result.VideoDisplay = &meta.VideoDisplay{ColorTransfer: new("arib-std-b67")}
	}
	return result, err
}

func (f *fixture) useFrameGrabber(prober meta.Prober, grabber meta.FrameGrabber) {
	f.t.Helper()
	var err error
	f.scanner, err = scan.New(f.t.Context(), f.store, prober, scan.Config{
		Concurrency: 1, FrameGrabber: grabber, PlaybackQuietPeriod: testPlaybackQuietPeriod,
		Libraries: []video.LibraryConfig{{Name: "Fixture", Folder: "library", Kind: video.Series}},
	})
	check(f.t, err)
}

func (f *fixture) frameEpisodes() []video.Item {
	f.t.Helper()
	ctx := f.t.Context()
	show := f.browse()[0]
	seasons, err := f.store.Seasons(ctx, f.scope, show.ID, store.PageRequest{})
	check(f.t, err)
	episodes, err := f.store.Episodes(ctx, f.scope, seasons.Items[0].ID, store.PageRequest{})
	check(f.t, err)
	return episodes.Items
}

func (f *fixture) frameFiles() []os.DirEntry {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(f.db), "frames"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	check(f.t, err)
	return entries
}

func (f *fixture) frameRows() int {
	f.t.Helper()
	db, err := sql.Open("sqlite", f.db)
	check(f.t, err)
	defer db.Close()
	var count int
	check(f.t, db.QueryRowContext(f.t.Context(), "SELECT count(*) FROM episode_frames").Scan(&count))
	return count
}

func frameJPEG(w io.Writer) error {
	return jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 64, 36)), nil)
}

func TestBackgroundFramesUseEpisodeBoundsAndSkipHDR(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	const shared = "Frames/Season 01/Frames S01E01-E02"
	f.put(shared+".mkv", "shared clip")
	for _, name := range []string{"E03", "E04", "E05", "E06-E07"} {
		f.put("Frames/Season 01/Frames S01"+name+".mkv", "clip")
	}
	f.put("Frames/fanart.jpg", "series backdrop")

	calls := make(chan meta.FrameInterval, 16)
	f.useFrameGrabber(&frameProbe{}, frameGrabFunc(func(_ context.Context, _ *os.File, interval meta.FrameInterval, dst io.Writer) error {
		calls <- interval
		return frameJPEG(dst)
	}))
	stopStream := f.scanner.StreamStarted()
	f.run()
	episodes := f.frameEpisodes()
	for _, item := range episodes {
		if len(item.Artwork) != 1 || item.Artwork[0].InheritedFrom != video.SeriesItem {
			t.Fatalf("expected series artwork while playback is active: %+v", item.Artwork)
		}
	}
	stopStream()
	waitForFrames(t, func() bool {
		return f.detail(episodes[0].ID).Artwork[0].Generated && f.detail(episodes[1].ID).Artwork[0].Generated
	})
	got := []meta.FrameInterval{<-calls, <-calls}
	slices.SortFunc(got, func(a, b meta.FrameInterval) int { return int(a.SeekMS - b.SeekMS) })
	if !slices.Equal(got, []meta.FrameInterval{
		{StartMS: 60_000, SeekMS: 80_000, EndMS: 120_000}, {StartMS: 300_000, SeekMS: 340_000, EndMS: 420_000},
	}) {
		t.Fatalf("frame times %+v", got)
	}
	for _, item := range episodes[2:] {
		if art := f.detail(item.ID).Artwork[0]; art.Generated || art.InheritedFrom != video.SeriesItem {
			t.Fatalf("HDR or unbounded episode should use the series backdrop: %+v", art)
		}
	}

	f.put(shared+"-thumb.jpg", "own thumbnail")
	f.run()
	for _, ep := range episodes[:2] {
		if art := f.detail(ep.ID).Artwork[0]; art.Generated || art.InheritedFrom != "" {
			t.Fatalf("own thumb did not win: %+v", art)
		}
	}
	file, revision, err := f.store.OpenArtwork(t.Context(), f.scope, episodes[0].ID, "primary")
	check(t, err)
	body, err := io.ReadAll(file)
	check(t, err)
	check(t, file.Close())
	if string(body) != "own thumbnail" || revision.Advertised != f.detail(episodes[0].ID).Artwork[0].Revision {
		t.Fatal("artwork route source did not switch to the thumb")
	}
	waitForFrames(t, func() bool { return len(f.frameFiles()) == 0 && f.frameRows() == 0 })
	if len(calls) != 0 {
		t.Fatal("worker attempted an HDR, unbounded or already generated episode")
	}
}

func TestFailedFrameWaitsForFileRevision(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	const file = "Frames/Season 01/Frames S01E01.mkv"
	f.put(file, "broken")
	f.put("Frames/fanart.jpg", "series backdrop")
	attempts := 0
	grab := frameGrabFunc(func(_ context.Context, file *os.File, _ meta.FrameInterval, dst io.Writer) error {
		attempts++
		data, err := io.ReadAll(file)
		if err != nil {
			return err
		}
		if string(data) == "broken" {
			return errors.New("fake frame failure")
		}
		return frameJPEG(dst)
	})
	f.run()
	check(t, f.store.GenerateFrames(t.Context(), grab))
	id := f.frameEpisodes()[0].ID
	if art := f.detail(id).Artwork[0]; art.Generated || art.InheritedFrom != video.SeriesItem || attempts != 1 {
		t.Fatalf("failed grab should use the series backdrop: %+v, attempts %d", art, attempts)
	}
	check(t, f.store.Close())
	f.open(video.Series, 0)
	f.run()
	check(t, f.store.GenerateFrames(t.Context(), grab))
	if attempts != 1 {
		t.Fatalf("retried the same file revision after restart: %d attempts", attempts)
	}
	f.put(file, "replaced file")
	f.run()
	check(t, f.store.GenerateFrames(t.Context(), grab))
	first := f.detail(id).Artwork[0]
	if !first.Generated || attempts != 2 || len(f.frameFiles()) != 1 {
		t.Fatalf("file revision should allow a fresh attempt: %+v, attempts %d", first, attempts)
	}
	f.put(file, "upgraded to another file")
	f.run()
	if art := f.detail(id).Artwork[0]; art.Generated {
		t.Fatalf("scan kept the old frame before generating a new one: %+v", art)
	}
	check(t, f.store.GenerateFrames(t.Context(), grab))
	second := f.detail(id).Artwork[0]
	frames := f.frameFiles()
	if !second.Generated || second.Revision == first.Revision || len(frames) != 1 || frames[0].Name() != second.Revision+".jpg" {
		t.Fatalf("file revision should replace the old frame: before %+v, after %+v, files %v", first, second, frames)
	}
	check(t, os.Remove(f.path(file)))
	f.run()
	check(t, f.store.GenerateFrames(t.Context(), grab))
	if len(f.frameFiles()) != 0 || f.frameRows() != 0 {
		t.Fatal("media removal kept stale frame files or rows")
	}
}

func TestFrameTimeoutIsRetried(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	f.put("Frames/Season 01/Frames S01E01.mkv", "clip")
	f.run()
	attempts := 0
	grab := frameGrabFunc(func(_ context.Context, _ *os.File, _ meta.FrameInterval, dst io.Writer) error {
		attempts++
		if attempts == 1 {
			return context.DeadlineExceeded
		}
		return frameJPEG(dst)
	})
	check(t, f.store.GenerateFrames(t.Context(), grab))
	if f.frameRows() != 0 {
		t.Fatal("a frame timeout was persisted as a failure")
	}
	check(t, f.store.GenerateFrames(t.Context(), grab))
	art := f.frameEpisodes()[0].Artwork
	if attempts != 2 || len(art) != 1 || !art[0].Generated {
		t.Fatalf("frame was not retried on the next pass: %d attempts, %+v", attempts, art)
	}
}

func TestFrameBudgetStopsNewGrabs(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	f.put("Frames/Season 01/Frames S01E01.mkv", "clip")
	f.run()
	attempts := 0
	grab := frameGrabFunc(func(_ context.Context, _ *os.File, _ meta.FrameInterval, dst io.Writer) error {
		attempts++
		return frameJPEG(dst)
	})
	check(t, f.store.GenerateFrames(t.Context(), grab))
	frames := f.frameFiles()
	if len(frames) != 1 {
		t.Fatalf("expected one generated frame, got %v", frames)
	}
	// Reserve less than 2 MiB of headroom under the 64 MiB cap.
	check(t, os.Truncate(filepath.Join(filepath.Dir(f.db), "frames", frames[0].Name()), (62<<20)+1))
	f.put("Frames/Season 01/Frames S01E02.mkv", "second clip")
	f.run()
	check(t, f.store.GenerateFrames(t.Context(), grab))
	if attempts != 1 || f.frameRows() != 1 || len(f.frameFiles()) != 1 {
		t.Fatal("another frame was attempted without room under the budget")
	}
}

func TestFrameGrabYieldsToPlayback(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	f.put("Frames/Season 01/Frames S01E01.mkv", "clip")
	started, interrupted := make(chan struct{}), make(chan struct{})
	attempt := 0
	restarted := make(chan time.Time, 1)
	f.useFrameGrabber(f.probe, frameGrabFunc(func(ctx context.Context, _ *os.File, _ meta.FrameInterval, dst io.Writer) error {
		attempt++
		if attempt == 1 {
			close(started)
			<-ctx.Done()
			close(interrupted)
			return ctx.Err()
		}
		restarted <- time.Now()
		return frameJPEG(dst)
	}))
	f.run()
	waitForFrames(t, func() bool { return closed(started) })
	stopStream := f.scanner.StreamStarted()
	waitForFrames(t, func() bool { return closed(interrupted) })
	if got := f.frameEpisodes()[0]; len(got.Artwork) != 0 {
		t.Fatalf("interrupted grab published artwork: %+v", got.Artwork)
	}
	earliestResume := time.Now().Add(testPlaybackQuietPeriod)
	stopStream()
	select {
	case resumed := <-restarted:
		if resumed.Before(earliestResume) {
			t.Fatal("frame work started during the playback quiet period")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("frame work did not resume")
	}
	waitForFrames(t, func() bool {
		art := f.frameEpisodes()[0].Artwork
		return len(art) == 1 && art[0].Generated
	})
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func waitForFrames(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("frame worker did not reach the expected state")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
