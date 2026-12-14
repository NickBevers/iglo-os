package music

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBatchQueuesValidLinksInOrder(t *testing.T) {
	s := fixture(t)
	handler := s.Handler()
	submit := func(input Batch) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/batch", bytes.NewReader(body)))
		return rec
	}
	response := submit(Batch{Links: []string{
		"https://artist.bandcamp.com/album/something?ignored=1",
		"https://soundcloud.com/invalid",
		"https://youtu.be/12345678901",
		"https://music.youtube.com/watch?v=12345678901",
	}})
	var results []BatchResult
	if err := json.Unmarshal(response.Body.Bytes(), &results); response.Code != http.StatusAccepted || err != nil {
		t.Fatal(response.Code, err, response.Body.String())
	}
	if len(results) != 4 || results[0].Job == nil || results[1].Error == "" ||
		results[2].Job == nil || results[3].Error != duplicateLink {
		t.Fatalf("unexpected batch results: %+v", results)
	}
	jobs := s.Status().Jobs
	if len(jobs) != 2 || jobs[0].URL != "https://artist.bandcamp.com/album/something" ||
		jobs[1].URL != "https://www.youtube.com/watch?v=12345678901" {
		t.Fatal(jobs)
	}
	if got := submit(Batch{Links: make([]string, MaxBatchLinks+1)}).Code; got != http.StatusBadRequest {
		t.Fatalf("oversized batch: HTTP %d", got)
	}
	if got := submit(Batch{Links: []string{jobs[1].URL}, Video: true}).Code; got != http.StatusAccepted || len(s.Status().Jobs) != 3 {
		t.Fatal("audio and video should be separate jobs")
	}
}

func TestBatchCapacityAndSaveFailure(t *testing.T) {
	s := fixture(t)
	for batch := 0; batch < 2; batch++ {
		links := make([]string, MaxBatchLinks)
		for i := range links {
			links[i] = fmt.Sprintf("https://archive.org/details/item-%d-%d", batch, i)
		}
		if _, err := s.SubmitBatch(Batch{Links: links}); err != nil {
			t.Fatal(err)
		}
	}
	full, err := s.SubmitBatch(Batch{Links: []string{"https://archive.org/details/overflow"}})
	if err != nil || len(full) != 1 || full[0].Error != "The queue is full" {
		t.Fatal(full, err)
	}
	oldJobs := s.Status().Jobs
	act(t, s, "cancel", oldJobs[0].ID)
	s.Dir = filepath.Join(s.Dir, "missing")
	if _, err := s.SubmitBatch(Batch{Links: []string{"https://archive.org/details/overflow"}}); err == nil {
		t.Fatal("expected save failure")
	}
	jobs := s.Status().Jobs
	if len(jobs) != maxJobs || jobs[0].ID != oldJobs[0].ID || jobs[0].State != "canceled" {
		t.Fatal("failed batch changed the queue")
	}
}

func act(t *testing.T, s *Service, kind, id string) {
	t.Helper()
	if result, err := s.Act(Action{Kind: kind, ID: id}); err != nil || result.Error != "" {
		t.Fatalf("%s: %+v %v", kind, result, err)
	}
}

func TestQueueControlsAndUndo(t *testing.T) {
	s := fixture(t)
	submit := func(id string) Job {
		t.Helper()
		job, err := s.Submit(Input{URL: "https://archive.org/details/item/" + id})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	a, b, c := submit("first"), submit("second"), submit("third")
	act(t, s, "cancel", a.ID)
	act(t, s, "up", c.ID)
	if got := s.Status().Jobs; got[0].State != "canceled" || got[1].ID != c.ID || got[2].ID != b.ID {
		t.Fatal(got)
	}
	act(t, s, "down", c.ID)
	act(t, s, "undo", a.ID)
	if got := s.Status().Jobs; got[0].State != "queued" || got[0].ID != a.ID || got[2].ID != c.ID {
		t.Fatal(got)
	}
	act(t, s, "cancel", c.ID)
	act(t, s, "retry", c.ID)
	if got := s.Status().Jobs[2]; got.State != "queued" || got.ID != c.ID || got.WithoutVPN {
		t.Fatal(got)
	}

	if err := os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Execute = func(context.Context, Input, string, string) error { return errors.New("fixture failure") }
	s.step(t.Context())
	act(t, s, "remove", a.ID)
	if got := s.Status().Jobs; len(got) != 2 {
		t.Fatal(got)
	}
	act(t, s, "undo", a.ID)
	if got := s.Status().Jobs[0]; got.State != "failed" || got.ID != a.ID {
		t.Fatal(got)
	}
	act(t, s, "retry", a.ID)
	s.Execute = func(_ context.Context, _ Input, stage, _ string) error {
		return os.WriteFile(filepath.Join(stage, "clip.mp3"), []byte("fixture"), 0600)
	}
	s.step(t.Context())
	file := s.Status().Jobs[0].File
	if file == "" {
		t.Fatal(s.Status())
	}
	act(t, s, "clear", "")
	if got := s.Status().Jobs; len(got) != 2 || got[1].ID != a.ID {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(s.Library, file)); err != nil {
		t.Fatal("clear removed the media", err)
	}
}

func TestRunningCancelKillsGroupAndCleansStage(t *testing.T) {
	s := fixture(t)
	if err := os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600); err != nil {
		t.Fatal(err)
	}
	job, err := s.Submit(Input{URL: "https://youtu.be/12345678901"})
	if err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	script := filepath.Join(tools, "yt-dlp")
	sentinel := filepath.Join(tools, "child-survived")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
(
    sleep 2
    touch "$MUSIC_TEST_SENTINEL"
) &
printf '%s\n' "$!" > child.tmp
mv child.tmp child
wait
`), 0700); err != nil {
		t.Fatal(err)
	}
	started := make(chan int, 1)
	s.Execute = func(ctx context.Context, in Input, stage, proxy string) error {
		if err := os.WriteFile(filepath.Join(stage, "clip.mp3"), []byte("partial"), 0600); err != nil {
			return err
		}
		cmd := downloadCommand(ctx, script, in, stage, proxy)
		cmd.Dir = stage
		cmd.Env = append(cmd.Env, "MUSIC_TEST_SENTINEL="+sentinel)
		if err := cmd.Start(); err != nil {
			return err
		}
		started <- cmd.Process.Pid
		return cmd.Wait()
	}
	done := make(chan bool, 1)
	go func() { done <- s.step(t.Context()) }()
	select {
	case pid := <-started:
		t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	case <-time.After(5 * time.Second):
		t.Fatal("download did not start")
	}
	stage := filepath.Join(s.Dir, "staging", job.ID)
	var child string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(filepath.Join(stage, "child")); err == nil {
			child = strings.TrimSpace(string(data))
			break
		}
	}
	if child == "" {
		t.Fatal("download child did not start")
	}
	act(t, s, "cancel", job.ID)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop the download")
	}
	// A surviving child would write outside the staging folder.
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("download child survived cancellation", err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("stage still exists", err)
	}
	entries, err := os.ReadDir(s.Library)
	if err != nil || len(entries) != 0 || s.Status().Jobs[0].State != "canceled" {
		t.Fatal(entries, err, s.Status())
	}
	act(t, s, "undo", job.ID)
	if got := s.Status().Jobs[0]; got.State != "queued" || got.WithoutVPN || got.File != "" {
		t.Fatal(got)
	}
}

func TestRetryAfterDirectFailureNeedsVPNAgain(t *testing.T) {
	s := fixture(t)
	s.VPN = func() (string, error) { return "", ErrNoVPN }
	if err := os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600); err != nil {
		t.Fatal(err)
	}
	job, err := s.Submit(Input{URL: "https://youtu.be/12345678901"})
	if err != nil {
		t.Fatal(err)
	}
	s.step(t.Context())
	if err := s.Approve(job.ID); err != nil {
		t.Fatal(err)
	}
	var proxies []string
	s.Execute = func(_ context.Context, _ Input, _, proxy string) error {
		proxies = append(proxies, proxy)
		return errors.New("fixture failure")
	}
	s.step(t.Context())
	act(t, s, "retry", job.ID)
	s.step(t.Context())
	if got := s.Status().Jobs[0]; got.State != "vpn" || !got.CanRunWithoutVPN || !slices.Equal(proxies, []string{""}) {
		t.Fatal(got, proxies)
	}
}
