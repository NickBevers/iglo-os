package music

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCancelAtPublicationBoundary(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		name := "committing"
		if cancelFirst {
			name = "canceled"
		}
		t.Run(name, func(t *testing.T) {
			s := fixture(t)
			job, err := s.Submit(Input{URL: "https://archive.org/details/album"})
			if err != nil {
				t.Fatal(err)
			}
			stage := t.TempDir()
			if err := os.WriteFile(filepath.Join(stage, "001.flac"), []byte("track"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			run := &runningJob{id: job.ID, cancel: cancel}
			s.state.Jobs[0].State = "running"
			s.running = run

			waiting, release := make(chan struct{}), make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			pause := func() {
				close(waiting)
				<-release
			}
			type publication struct {
				file string
				err  error
			}
			published := make(chan publication, 1)
			go func() {
				file, err := publishDownload(ctx, stage, s.Library, job, &Metadata{Artist: "Artist", Album: "Album"},
					func() bool { return true }, func(rename func() error) error {
						if cancelFirst {
							pause()
						}
						return s.commit(ctx, run, func() error {
							if !cancelFirst {
								pause()
							}
							return rename()
						})
					})
				published <- publication{file, err}
			}()
			waitCommit(t, waiting)

			type snapshot struct {
				job    Job
				action ActionResult
				err    error
			}
			results := make(chan snapshot, 1)
			go func() {
				view := s.Status()
				s.report(run, TrackUpdate{Index: 1, Percent: 30})
				result, err := s.Act(Action{Kind: "cancel", ID: job.ID})
				results <- snapshot{view.Jobs[0], result, err}
			}()
			outcome := waitCommit(t, results)
			if outcome.err != nil || outcome.job.Committing == cancelFirst {
				t.Fatalf("unexpected state before rename: %+v", outcome)
			}
			if cancelFirst && outcome.action.Error != "" || !cancelFirst && outcome.action.Error != "This job is publishing and can no longer be canceled" {
				t.Fatal(outcome.action)
			}
			close(release)
			result := waitCommit(t, published)
			if cancelFirst {
				if !errors.Is(result.err, context.Canceled) || result.file != "" {
					t.Fatal(result)
				}
				if got := s.Status().Jobs[0]; got.State != "canceled" || got.Committing {
					t.Fatal(got)
				}
				if _, err := os.Stat(filepath.Join(s.Library, "audio", "Artist")); !os.IsNotExist(err) {
					t.Fatal("canceled publication left an artist folder", err)
				}
				return
			}
			if result.err != nil || result.file != filepath.Join("audio", "Artist", "Album") {
				t.Fatal(result)
			}
			response, err := s.Act(Action{Kind: "cancel", ID: job.ID})
			if err != nil || response.Error != "This job has already finished" {
				t.Fatal(response, err)
			}
			if _, err := os.Stat(filepath.Join(s.Library, result.file, "01 Track 1.flac")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func waitCommit[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("publication blocked another queue operation")
		var zero T
		return zero
	}
}
