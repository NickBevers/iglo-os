package e2e

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/api"
	"iglo/internal/video/store"
)

type preparedPlayback struct {
	Session string `json:"play_session_id"`
	Stream  string `json:"stream_url"`
}

func (h *harness) prepare(item, token string) preparedPlayback {
	h.t.Helper()
	var playback preparedPlayback
	h.device("POST", "/items/"+item+"/playback-info", token, struct{}{}, nil, 200).decode(h.t, &playback)
	if playback.Session == "" || playback.Stream == "" {
		h.t.Fatal("playback did not issue a stream")
	}
	playback.Stream = strings.TrimPrefix(playback.Stream, "/api/v1")
	return playback
}

func playbackHarness(t *testing.T) *harness {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is missing")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is missing")
	}
	return newHarness(t, ffmpeg, ffprobe)
}

func (h *harness) scanPlaybackLibraries() map[string]string {
	h.t.Helper()
	_, err := h.scanner.Scan(h.t.Context())
	check(h.t, err)
	statuses, err := h.db.LibraryStatus(h.t.Context())
	check(h.t, err)
	libraries := make(map[string]string)
	for _, library := range statuses {
		libraries[library.Label] = library.ID
	}
	return libraries
}

func (h *harness) items(path, token string) []video.Item {
	h.t.Helper()
	var page store.Page[video.Item]
	h.device("GET", path, token, nil, nil, 200).decode(h.t, &page)
	if len(page.Items) == 0 {
		h.t.Fatalf("no items at %s", path)
	}
	return page.Items
}

func TestPlaybackFlood(t *testing.T) {
	h := playbackHarness(t)
	libraries := h.scanPlaybackLibraries()
	movies := libraries["Movies"]
	a, b := h.pair(h.viewer("A", []string{movies})), h.pair(h.viewer("B", []string{movies}))
	films := h.items("/libraries/"+movies+"/browse", a.Token)
	old := h.prepare(films[1].ID, a.Token)
	for range 256 {
		h.prepare(films[0].ID, a.Token)
	}
	h.device("GET", old.Stream, a.Token, nil, nil, 409).code(t, "session_closed")
	other := h.prepare(films[0].ID, b.Token)
	deviceA := h.prepare(films[0].ID, a.Token)
	aTag := h.device("HEAD", deviceA.Stream, a.Token, nil, nil, 200).header.Get("ETag")
	bTag := h.device("HEAD", other.Stream, b.Token, nil, nil, 200).header.Get("ETag")
	if aTag == "" || strings.HasPrefix(aTag, "W/") || aTag != bTag {
		t.Fatalf("stream ETags must match across sessions, got %q and %q", aTag, bTag)
	}
	check(t, h.db.PrunePlayback(t.Context(), time.Now().Add(6*time.Minute)))
	h.device("GET", other.Stream, b.Token, nil, nil, 409).code(t, "session_closed")
}

func TestStartedPlaybackLimit(t *testing.T) {
	h := playbackHarness(t)
	libraries := h.scanPlaybackLibraries()
	movies, anime := libraries["Movies"], libraries["Anime"]
	a := h.pair(h.viewer("A", []string{movies, anime}))
	films := h.items("/libraries/"+movies+"/browse", a.Token)
	show := h.items("/libraries/"+anime+"/browse", a.Token)[0]
	season := h.items("/series/"+show.ID+"/seasons", a.Token)[0]
	episodes := h.items("/seasons/"+season.ID+"/episodes", a.Token)
	var sessions []preparedPlayback
	for _, item := range append(films, episodes...) {
		p := h.prepare(item.ID, a.Token)
		h.device("POST", "/items/"+item.ID+"/progress", a.Token, map[string]any{
			"play_session_id": p.Session, "event_id": p.Session, "sequence": 1,
			"type": "start", "position_ms": 0, "paused": false,
		}, nil, 200)
		sessions = append(sessions, p)
	}
	check(t, h.db.PrunePlayback(t.Context(), time.Now().Add(6*time.Minute)))
	h.device("GET", sessions[0].Stream, a.Token, nil, nil, 409).code(t, "session_closed")
	for _, p := range sessions[1:] {
		h.device("HEAD", p.Stream, a.Token, nil, nil, 200)
	}
}

func TestControlCredentialBlockedAfterFailures(t *testing.T) {
	h := newHarness(t, "", "")
	h.manager("GET", "/status", nil, 200)
	for i := range 8 {
		status := http.StatusUnauthorized
		if i >= 5 {
			status = http.StatusTooManyRequests
		}
		h.send(h.control, "GET", "/api/v1/control/status", "wrong", nil, nil, status)
	}
	limited := h.manager("GET", "/status", nil, 429)
	limited.code(t, "rate_limited")
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("blocked control response has no Retry-After")
	}
}

func TestRevocationUnblocksStreamWrite(t *testing.T) {
	h := playbackHarness(t)
	const size = 64 << 20
	file := filepath.Join(h.lib.Root, "Movies", "Glass Harbor (2024)", "Glass Harbor (2024).mp4")
	check(t, os.Truncate(file, size))
	movies := h.scanPlaybackLibraries()["Movies"]
	for _, proto := range []struct {
		name  string
		major int
	}{
		{"HTTP1", 1},
		{"HTTP2", 2},
	} {
		t.Run(proto.name, func(t *testing.T) {
			a := h.pair(h.viewer(proto.name, []string{movies}))
			film := h.items("/libraries/"+movies+"/browse", a.Token)[0]
			stream := h.prepare(film.ID, a.Token).Stream
			assertRevokedSlowStream(t, h, a, stream, proto.major, size)
		})
	}
}

func assertRevokedSlowStream(t *testing.T, h *harness, a credential, stream string, proto int, size int64) {
	t.Helper()
	exited := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(exited)
		h.service.LAN().ServeHTTP(w, r)
	}))
	server.EnableHTTP2 = proto == 2
	server.Config.ConnContext = api.ConnContext
	server.StartTLS()
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/v1"+stream, nil)
	check(t, err)
	req.Header.Set("Authorization", "Bearer "+a.Token)
	res, err := server.Client().Do(req)
	check(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength != size || res.ProtoMajor != proto {
		t.Fatalf("stream status, length and protocol = %d, %d and %s", res.StatusCode, res.ContentLength, res.Proto)
	}
	select {
	case <-exited:
		t.Fatal("stream ended before revocation")
	case <-time.After(100 * time.Millisecond):
	}

	h.manager("DELETE", "/devices/"+a.ID, nil, 200)
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("revocation left the write blocked")
	}
	n, err := io.Copy(io.Discard, res.Body)
	if err == nil || n >= size {
		t.Fatalf("revoked stream delivered %d bytes with error %v", n, err)
	}
}
