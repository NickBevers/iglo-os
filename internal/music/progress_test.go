package music

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRealYTDLPProgressOutput(t *testing.T) {
	// Captured with yt-dlp 2026.10.21 and a local HTTP WAV on 2026-12-14.
	const output = `iglo-track:[1,3,"Underscore Orkestra - Balancing Act","The Underscore Orkestra","Live \u201cAcoustic\u201d","Underscore Orkestra - Balancing Act",null,[]]
iglo-progress:[1024,882044,null,"0"]
iglo-progress:[523264,882044,null,"0"]
iglo-progress:[882044,882044,null,"0"]
iglo-progress:[882044,882044,null,"0"]
iglo-done:[1]
`
	var got []TrackUpdate
	parser := &downloadOutput{report: func(update TrackUpdate) { got = append(got, update) }}
	for i := 0; i < len(output); i += 17 {
		if _, err := io.WriteString(parser, output[i:min(i+17, len(output))]); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) < 5 || got[0].Count != 3 || got[0].Album != "Live “Acoustic”" || got[0].Artist != "The Underscore Orkestra" ||
		got[2].Index != 1 || got[2].Percent != 59 || !got[len(got)-1].Done {
		t.Fatal(got)
	}
	estimated, ok := parseTrackLine([]byte(`iglo-progress:[100,null,400,null]`))
	if !ok || estimated.Percent != 25 || len(parser.tail.data) != 0 {
		t.Fatal(estimated, ok)
	}
}

func TestProgressIsThrottledAndNeverSaved(t *testing.T) {
	s := fixture(t)
	if err := os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600); err != nil {
		t.Fatal(err)
	}
	job, err := s.Submit(Input{URL: "https://archive.org/details/album"})
	if err != nil {
		t.Fatal(err)
	}
	changed, stop := s.Watch()
	defer stop()
	checkEvent := func(want bool) {
		t.Helper()
		select {
		case <-changed:
			if !want {
				t.Fatal("unexpected event")
			}
		default:
			if want {
				t.Fatal("missing event")
			}
		}
	}
	state := filepath.Join(s.Dir, "queue.json")
	info := func() os.FileInfo {
		t.Helper()
		info, err := os.Stat(state)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	synctest.Test(t, func(t *testing.T) {
		var runningState os.FileInfo
		s.Execute = func(ctx context.Context, _ Input, stage, _ string) error {
			checkEvent(true)
			if view := s.Status().Jobs[0]; view.Progress != nil {
				t.Fatal("progress was reported before the first track")
			}
			runningState = info()
			ReportTrack(ctx, TrackUpdate{Index: 1, Count: 3, Artist: "The Underscore Orkestra", Album: "Live", Title: "Underscore Orkestra - Balancing Act"})
			checkEvent(true)
			ReportTrack(ctx, TrackUpdate{Index: 1, Percent: 30})
			ReportTrack(ctx, TrackUpdate{Index: 1, Percent: 60})
			checkEvent(false)
			time.Sleep(progressInterval - time.Millisecond)
			synctest.Wait()
			checkEvent(false)
			time.Sleep(time.Millisecond)
			synctest.Wait()
			checkEvent(true)
			view := s.Status().Jobs[0]
			if view.ID != job.ID || view.Title != "Balancing Act" || view.Artist != "The Underscore Orkestra" ||
				view.Progress.TrackIndex != 1 || !slices.Equal(view.Progress.Percent, []int{60, 0, 0}) {
				t.Fatal(view)
			}
			if !os.SameFile(info(), runningState) {
				t.Fatal("a progress tick replaced queue.json")
			}
			data, _ := os.ReadFile(state)
			if strings.Contains(string(data), "Balancing Act") || strings.Contains(string(data), "progress") {
				t.Fatal("active progress and metadata reached disk")
			}
			ReportTrack(ctx, TrackUpdate{Index: 1, Percent: 90})
			checkEvent(false)
			ReportTrack(ctx, TrackUpdate{Index: 1, Done: true})
			checkEvent(true)
			ReportTrack(ctx, TrackUpdate{Index: 2, Count: 3, Title: "Second track"})
			checkEvent(true)
			time.Sleep(progressInterval)
			synctest.Wait()
			checkEvent(false)
			return os.WriteFile(filepath.Join(stage, "001.flac"), []byte("fixture"), 0600)
		}
		s.step(t.Context())
		if os.SameFile(info(), runningState) || s.Status().Jobs[0].State != "succeeded" {
			t.Fatal("completion did not save a new state")
		}
		data, _ := os.ReadFile(state)
		if strings.Contains(string(data), "progress") || !strings.Contains(string(data), "Balancing Act") {
			t.Fatal("completion should save names and omit live progress")
		}
	})
}

func TestArtistPrefixCleanup(t *testing.T) {
	for _, test := range []struct{ title, artist, want string }{
		{"Underscore Orkestra - Balancing Act", "The Underscore Orkestra", "Balancing Act"},
		{"THE BAND - Song - Live", "The Band", "Song - Live"},
		{"Calexico - Song", "Other Artist", "Calexico - Song"},
		{"A - B - Song", "A - B", "Song"},
		{"Artist - ", "Artist", "Artist - "},
	} {
		if got := cleanTrackTitle(test.title, test.artist); got != test.want {
			t.Errorf("%q cleaned to %q, want %q", test.title, got, test.want)
		}
	}
}

func TestYTDLPProgressAcrossSeparateFormats(t *testing.T) {
	// Captured with yt-dlp 2026.10.21 and separate local HTTP streams on 2026-12-14.
	const output = `iglo-track:[1,1,"Separate streams","Example Artist",null,null,null,["video", "audio"]]
iglo-progress:[1024,408990,null,"video"]
iglo-progress:[261120,408990,null,"video"]
iglo-progress:[408990,408990,null,"video"]
iglo-progress:[408990,408990,null,"video"]
iglo-progress:[1024,106909,null,"audio"]
iglo-progress:[106909,106909,null,"audio"]
iglo-done:[1]
`
	var percents []int
	parser := &downloadOutput{report: func(update TrackUpdate) { percents = append(percents, update.Percent) }}
	if _, err := io.WriteString(parser, output); err != nil {
		t.Fatal(err)
	}
	if want := []int{0, 0, 31, 50, 50, 50, 100, 0}; !slices.Equal(percents, want) {
		t.Fatalf("percentages %v, want %v", percents, want)
	}
}
