package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

func TestMusicApprovalAgentRoute(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(dir, "calls")
	t.Setenv("MUSIC_APPROVAL_CALLS", path)
	if err := os.WriteFile(filepath.Join(dir, "pct"), []byte(`#!/bin/bash
printf '%s\n' "$*" >> "$MUSIC_APPROVAL_CALLS"
if [[ "$1" == config ]]; then
    printf 'tags: iglo;music\n'
    exit 0
fi
if [[ "$*" == *0123456789abcdef0123456789abcdef* ]]; then
    exit 0
fi
printf 'this job cannot run without VPN\n'
exit 22
`), 0700); err != nil {
		t.Fatal(err)
	}
	started := make(chan int, 1)
	vpn := &musicVPNRefresh{
		active: make(map[int]*musicVPNWork),
		refresh: func(_ context.Context, id int) (downloader.View, bool, error) {
			started <- id
			return downloader.View{}, false, nil
		},
	}
	mux := http.NewServeMux()
	registerWorkers(mux, vpn)
	for _, tc := range []struct {
		job    string
		status int
	}{
		{"bad", http.StatusBadRequest},
		{"0123456789abcdef0123456789abcdef", http.StatusNoContent},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", http.StatusConflict},
	} {
		w := httptest.NewRecorder()
		url := fmt.Sprintf("/v1/music/721199/jobs/%s/without-vpn", tc.job)
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, url, nil))
		if w.Code != tc.status {
			t.Fatalf("job %s received %d, want %d", tc.job, w.Code, tc.status)
		}
		if w.Code == http.StatusConflict && strings.TrimSpace(w.Body.String()) != downloader.ErrApproval.Error() {
			t.Fatal("the worker conflict did not reach the caller")
		}
	}
	select {
	case id := <-started:
		if id != 721199 {
			t.Fatal("woke the wrong guest")
		}
	case <-time.After(time.Second):
		t.Fatal("approval did not wake the refresh")
	}
	calls, err := os.ReadFile(path)
	if err != nil || strings.Count(string(calls), "--request POST") != 2 || strings.Contains(string(calls), "/jobs/bad/") {
		t.Fatal("unexpected worker calls", err)
	}
}
