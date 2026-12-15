package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

func TestMusicBatchPassesOnlyCanonicalLinksInOneGuestCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	input := filepath.Join(dir, "batch")
	t.Setenv("MUSIC_BATCH_INPUT", input)
	if err := os.WriteFile(filepath.Join(dir, "pct"), []byte(`#!/bin/bash
if [[ "$1" == config ]]; then
    printf 'tags: iglo;music\n'
    exit 0
fi
if [[ "$*" != *"--request POST http://127.0.0.1:8788/jobs/batch"* ]]; then
    exit 1
fi
cat >> "$MUSIC_BATCH_INPUT"
printf '%s\n' '[{"job":{"id":"0123456789abcdef0123456789abcdef"}},{"error":"duplicate"}]'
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
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/music/721200/jobs/batch", strings.NewReader(
		`{"links":["https://youtu.be/12345678901","https://invalid.example","https://music.youtube.com/watch?v=12345678901"],"video":true}`,
	)))
	want := `{"links":["https://www.youtube.com/watch?v=12345678901","https://www.youtube.com/watch?v=12345678901"],"video":true}`
	raw, err := os.ReadFile(input)
	if err != nil || string(raw) != want {
		t.Fatal("expected one canonical batch on stdin", string(raw), err)
	}
	var results []downloader.BatchResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &results); recorder.Code != http.StatusAccepted || err != nil ||
		len(results) != 3 || results[0].Job == nil || results[1].Error == "" || results[2].Error != "duplicate" {
		t.Fatal(recorder.Code, recorder.Body.String(), err)
	}
	select {
	case id := <-started:
		if id != 721200 {
			t.Fatal("woke the wrong guest", id)
		}
	case <-time.After(time.Second):
		t.Fatal("batch did not wake the refresh")
	}
}
