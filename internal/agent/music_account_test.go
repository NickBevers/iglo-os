package agent

import (
	"context"
	"errors"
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
