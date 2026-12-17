package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const exportedCookies = "# Netscape HTTP Cookie File\r\n" +
	"# This is a generated file!\r\n" +
	".youtube.com\tTRUE\t/\tTRUE\t1800000000\t__Secure-3PSID\tsecret-value\r\n" +
	"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t1800000000\tLOGIN_INFO\tlogin\r\n" +
	".google.com\tTRUE\t/\tTRUE\t1800000000\tSID\tgoogle\r\n" +
	".example.com\tTRUE\t/\tFALSE\t0\ttracker\tdropped\r\n" +
	"\r\n"

func TestCleanYouTubeCookies(t *testing.T) {
	clean, err := CleanYouTubeCookies([]byte(exportedCookies))
	if err != nil {
		t.Fatal(err)
	}
	text := string(clean)
	if strings.Contains(text, "example.com") || strings.Contains(text, "\r") || strings.Contains(text, "generated") {
		t.Fatalf("kept more than YouTube and Google:\n%s", text)
	}
	for _, want := range []string{"# Netscape HTTP Cookie File\n", "__Secure-3PSID", "#HttpOnly_.youtube.com", ".google.com"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	for name, raw := range map[string]string{
		"empty":      "",
		"too large":  strings.Repeat("x", MaxMusicAccountBytes+1),
		"json":       `[{"domain":".youtube.com","name":"SID"}]`,
		"six fields": ".youtube.com\tTRUE\t/\tTRUE\t0\tSID\n",
		"not signed": ".youtube.com\tTRUE\t/\tTRUE\t0\tPREF\tf6=40000000\n",
		"bad expiry": ".youtube.com\tTRUE\t/\tTRUE\tsoon\tSID\tx\n",
		"control":    ".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tx\x1b[2J\n",
		"google sid": ".google.com\tTRUE\t/\tTRUE\t0\tSID\tx\n",
		"invalid":    "\xff\xfe",
	} {
		_, err := CleanYouTubeCookies([]byte(raw))
		var invalid ErrMusicAccount
		if !errors.As(err, &invalid) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "x1b") {
			t.Errorf("%s: the error quotes the paste", name)
		}
	}
}

// A change while a download runs is sealed at once and applied once the
// worker is free, by one waiting loop per container.
func TestMusicAccountWaitsForTheDownload(t *testing.T) {
	var mu sync.Mutex
	var sealed [][]byte
	busy, applies := 2, 0
	done := make(chan struct{})
	m := &musicAccount{
		waiting: map[int]bool{},
		guest:   func(context.Context, int) error { return nil },
		seal: func(_ context.Context, _ int, cookies []byte) error {
			mu.Lock()
			defer mu.Unlock()
			sealed = append(sealed, cookies)
			return nil
		},
		apply: func(context.Context, int) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			applies++
			if busy > 0 {
				busy--
				return false, nil
			}
			close(done)
			return true, nil
		},
		retry:  time.Millisecond,
		giveUp: time.Minute,
	}
	applied, err := m.change(t.Context(), 105, []byte("cookies"))
	if err != nil || applied {
		t.Fatalf("applied %v, %v while a download runs", applied, err)
	}
	if applied, err = m.change(t.Context(), 105, nil); err != nil || applied {
		t.Fatalf("second change: %v %v", applied, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("never applied")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sealed) != 2 || sealed[1] != nil || applies != 3 {
		t.Fatalf("sealed %d, last %q, applies %d", len(sealed), sealed[len(sealed)-1], applies)
	}
}

// The restart script with fake curl and systemctl. JOBS holds one answer of
// /jobs per call; "fail" makes that call fail.
func runApplyScript(t *testing.T, jobs ...string) (string, string, error) {
	t.Helper()
	bin := t.TempDir()
	state := t.TempDir()
	for i, answer := range jobs {
		os.WriteFile(filepath.Join(state, "jobs."+strconv.Itoa(i+1)), []byte(answer), 0o600)
	}
	fake := `#!/bin/bash
state=` + state + `
for arg; do url=$arg; done
case "$url" in
*/pause) printf '%s\n' "${@: -2:1}" >> "$state/log"; exit 0 ;;
*/jobs)
    n=$(( $(cat "$state/count" 2>/dev/null || echo 0) + 1 )); echo $n > "$state/count"
    answer=$(cat "$state/jobs.$n" 2>/dev/null || echo '{"paused":false,"jobs":[]}')
    [[ "$answer" != fail ]] || exit 7
    printf '%s' "$answer" ;;
esac`
	os.WriteFile(filepath.Join(bin, "curl"), []byte(fake), 0o755)
	os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/bash\necho \"systemctl $*\" >> "+state+"/log\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "sleep"), []byte("#!/bin/bash\n"), 0o755)
	cmd := exec.Command("bash", "-euc", applyMusicAccount, "music-vpn")
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	out, err := cmd.Output()
	logged, _ := os.ReadFile(filepath.Join(state, "log"))
	return strings.TrimSpace(string(out)), string(logged), err
}

func TestApplyMusicAccountScript(t *testing.T) {
	running := `{"paused":false,"jobs":[{"state":"running"}]}`
	idle := `{"paused":false,"jobs":[]}`
	paused := `{"paused":true,"jobs":[]}`

	out, log, err := runApplyScript(t, running)
	if err != nil || out != "busy" || strings.Contains(log, "pause") || strings.Contains(log, "restart") {
		t.Fatalf("busy worker: %q %q %v", out, log, err)
	}
	out, log, err = runApplyScript(t, idle, idle)
	if err != nil || out != "done" || !strings.Contains(log, "restart iglo-music") ||
		!strings.Contains(log, `{"paused":true}`) || !strings.HasSuffix(log, "{\"paused\":false}\n") {
		t.Fatalf("idle worker: %q %q %v", out, log, err)
	}
	// A job that started before the pause: no restart, pause put back.
	out, log, err = runApplyScript(t, idle, running)
	if err != nil || out != "busy" || strings.Contains(log, "restart iglo-music") || !strings.HasSuffix(log, "{\"paused\":false}\n") {
		t.Fatalf("job started in between: %q %q %v", out, log, err)
	}
	// A failed check is never read as idle, and the pause goes back.
	out, log, err = runApplyScript(t, idle, "fail")
	if err == nil || strings.Contains(log, "restart iglo-music") || !strings.HasSuffix(log, "{\"paused\":false}\n") {
		t.Fatalf("failed check: %q %q %v", out, log, err)
	}
	// A paused queue stays paused.
	_, log, err = runApplyScript(t, paused, paused)
	if err != nil || !strings.HasSuffix(log, "{\"paused\":true}\n") {
		t.Fatalf("paused queue: %q %v", log, err)
	}
}

func TestMusicAccountGivesUpAfterFailures(t *testing.T) {
	calls := 0
	m := &musicAccount{
		waiting: map[int]bool{},
		guest:   func(context.Context, int) error { return nil },
		seal:    func(context.Context, int, []byte) error { return nil },
		apply: func(context.Context, int) (bool, error) {
			calls++
			return false, errors.New("worker down")
		},
		retry:  time.Millisecond,
		giveUp: time.Minute,
	}
	if applied, err := m.change(t.Context(), 105, []byte("cookies")); err != nil || applied {
		t.Fatalf("a failed restart after the seal: %v %v", applied, err)
	}
	for range 500 {
		m.mu.Lock()
		waiting := m.waiting[105]
		m.mu.Unlock()
		if !waiting {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if calls != 4 {
		t.Fatalf("applied %d times, want 1 and 3 retries", calls)
	}
}
