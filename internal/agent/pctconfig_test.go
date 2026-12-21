package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func stubPctConfig(t *testing.T, run func(ctx context.Context, vmid int) ([]byte, error)) {
	t.Helper()
	old := runPctConfig
	runPctConfig = run
	configs.Lock()
	configs.entries = nil
	configs.Unlock()
	t.Cleanup(func() {
		runPctConfig = old
		configs.Lock()
		configs.entries = nil
		configs.Unlock()
	})
}

// A page of game covers asks for the same container dozens of times at once.
// On the host each pct config is a Perl program, and 40 of them in parallel
// took longer than the 10 seconds the covers waited.
func TestContainerConfigRunsPctOnceForCallersAtTheSameTime(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	stubPctConfig(t, func(ctx context.Context, vmid int) ([]byte, error) {
		runs.Add(1)
		<-release
		return []byte("mp0: /mnt/iglo/shares/games,mp=/data/games,ro=1\n"), nil
	})

	const callers = 40
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			config, err := containerConfig(t.Context(), 108)
			if err == nil && config == "" {
				t.Error("empty config")
			}
			errs <- err
		})
	}
	// Let every caller reach the shared run before it finishes.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("pct config ran %d times, want 1", got)
	}
	// The result is cached for the next caller.
	if _, err := containerConfig(t.Context(), 108); err != nil || runs.Load() != 1 {
		t.Fatalf("second call: err %v, runs %d", err, runs.Load())
	}
}

// A caller that gives up doesn't stop the run that the others wait for.
func TestContainerConfigKeepsRunningWhenTheFirstCallerLeaves(t *testing.T) {
	release := make(chan struct{})
	stubPctConfig(t, func(ctx context.Context, vmid int) ([]byte, error) {
		select {
		case <-release:
			return []byte("ok"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	first, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := containerConfig(first, 108)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	second := make(chan string, 1)
	go func() {
		config, _ := containerConfig(t.Context(), 108)
		second <- config
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("the first caller should stop with its context")
	}
	close(release)
	if got := <-second; got != "ok" {
		t.Fatalf("second caller got %q, want ok", got)
	}
}

func TestContainerConfigKeepsNoErrors(t *testing.T) {
	var runs atomic.Int32
	stubPctConfig(t, func(ctx context.Context, vmid int) ([]byte, error) {
		if runs.Add(1) == 1 {
			return nil, context.DeadlineExceeded
		}
		return []byte("ok"), nil
	})
	if _, err := containerConfig(t.Context(), 108); err == nil {
		t.Fatal("want the error of the first run")
	}
	if config, err := containerConfig(t.Context(), 108); err != nil || config != "ok" {
		t.Fatalf("second call: %q, %v", config, err)
	}
}

// A run that started before an install cleared the cache keeps its answer
// out of the cache, and a caller after the clear starts a fresh run.
func TestContainerConfigDropsARunFromBeforeAClear(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	stubPctConfig(t, func(ctx context.Context, vmid int) ([]byte, error) {
		if runs.Add(1) == 1 {
			<-release
			return []byte("old"), nil
		}
		return []byte("new"), nil
	})

	old := make(chan string, 1)
	go func() {
		config, _ := containerConfig(t.Context(), 108)
		old <- config
	}()
	for runs.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	forgetConfigs()
	if config, err := containerConfig(t.Context(), 108); err != nil || config != "new" {
		t.Fatalf("after the clear: %q, %v", config, err)
	}
	close(release)
	if got := <-old; got != "old" {
		t.Fatalf("the first caller got %q", got)
	}
	configs.Lock()
	kept := configs.entries[108].text
	configs.Unlock()
	if kept != "new" {
		t.Fatalf("cache holds %q, want new", kept)
	}
}
