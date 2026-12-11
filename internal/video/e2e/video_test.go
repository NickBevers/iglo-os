package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"iglo/dev/videofixture/fixture"
	"iglo/internal/video"
	"iglo/internal/video/api"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

const controlToken = "test-manager-token"

type harness struct {
	t            *testing.T
	dir          string
	lib          fixture.Library
	key          [32]byte
	binary       string
	tlsFiles     fixture.TLSFiles
	db           *store.Store
	scanner      *scan.Scanner
	service      *api.Server
	lan, control *httptest.Server
	cancel       context.CancelFunc
}

func (h *harness) start() {
	h.t.Helper()
	t := h.t
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	dbPath := filepath.Join(h.dir, "test.sqlite")
	var err error
	h.db, err = store.Open(ctx, store.Options{DatabasePath: dbPath, MediaRoot: h.lib.Root})
	check(t, err)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.scanner, err = scan.New(ctx, h.db, meta.NewFFProbe(h.binary, 15*time.Second, 2), scan.Config{
		Libraries: h.lib.Configs, Logger: logger,
	})
	check(t, err)
	h.service, err = api.New(api.Config{
		Store: h.db, Scanner: h.scanner, DatabasePath: dbPath, ControlCredential: controlToken,
		PairingKey: h.key, Logger: logger, ShareLabel: "Fixture Videos",
	})
	check(t, err)
	check(t, h.service.Recover(ctx))
	pair, err := tls.LoadX509KeyPair(h.tlsFiles.Cert, h.tlsFiles.Key)
	check(t, err)
	ca, err := os.ReadFile(h.tlsFiles.CA)
	check(t, err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("fixture CA did not parse")
	}
	h.lan = fixtureHTTPS(h.service.LAN(), pair, roots)
	h.control = fixtureHTTPS(h.service.Control(), pair, roots)
}

func fixtureHTTPS(handler http.Handler, pair tls.Certificate, roots *x509.CertPool) *httptest.Server {
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	transport := server.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.RootCAs = roots
	transport.TLSClientConfig.ServerName = "video.iglo.local"
	return server
}

func (h *harness) stop() {
	h.t.Helper()
	h.lan.Close()
	h.control.Close()
	h.cancel()
	check(h.t, h.service.Close())
	check(h.t, h.db.Close())
	h.db = nil
}

func newHarness(t *testing.T, ffmpeg, ffprobe string) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), binary: ffprobe}
	rand.Read(h.key[:])
	var err error
	h.lib, err = fixture.Build(context.Background(), h.dir, ffmpeg)
	check(t, err)
	h.tlsFiles, err = fixture.CreateTLS(h.dir)
	check(t, err)
	h.start()
	t.Cleanup(func() {
		if h.db != nil {
			h.stop()
		}
	})
	return h
}

type result struct {
	header http.Header
	body   []byte
}

func (r result) decode(t *testing.T, v any) {
	t.Helper()
	check(t, json.Unmarshal(r.body, v))
}

func (r result) code(t *testing.T, want string) {
	t.Helper()
	var response struct{ Error struct{ Code string } }
	r.decode(t, &response)
	if response.Error.Code != want {
		t.Fatalf("error %q, want %q (%s)", response.Error.Code, want, r.body)
	}
}

func (h *harness) send(server *httptest.Server, method, path, token string, body any, headers map[string]string, status int) result {
	h.t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		check(h.t, err)
	}
	req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(raw))
	check(h.t, err)
	if len(raw) != 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := server.Client().Do(req)
	check(h.t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	check(h.t, err)
	if res.StatusCode != status {
		h.t.Fatalf("%s %s returned %d, want %d (%s)", method, path, res.StatusCode, status, data)
	}
	return result{res.Header, data}
}

func (h *harness) device(method, path, token string, body any, headers map[string]string, status int) result {
	h.t.Helper()
	return h.send(h.lan, method, "/api/v1"+path, token, body, headers, status)
}

func (h *harness) manager(method, path string, body any, status int) result {
	h.t.Helper()
	return h.send(h.control, method, "/api/v1/control"+path, controlToken, body, nil, status)
}

func (h *harness) viewer(name string, ids []string) store.Viewer {
	h.t.Helper()
	viewer, err := h.db.SaveViewer(context.Background(), "", name, ids)
	check(h.t, err)
	return viewer
}

type credential struct {
	ID         string `json:"device_id"`
	Token      string
	LibraryIDs []string `json:"library_ids"`
}

func (h *harness) pair(viewer store.Viewer) credential {
	h.t.Helper()
	var p struct {
		ID     string `json:"pairing_id"`
		Secret string `json:"pairing_secret"`
		Code   string
	}
	h.device("POST", "/pairing/start", "", map[string]string{"device_label": "Fixture TV"}, nil, 201).decode(h.t, &p)
	proof := map[string]string{"pairing_id": p.ID, "pairing_secret": p.Secret}
	h.device("POST", "/pairing/poll", "", proof, nil, 200)
	h.device("POST", "/pairing/exchange", "", proof, nil, 409).code(h.t, "pairing_pending")
	if pending := h.manager("GET", "/pairing/pending", nil, 200); !bytes.Contains(pending.body, []byte(p.ID)) {
		h.t.Fatalf("pending challenges omit %s", p.ID)
	}
	h.manager("POST", "/pairing/approve", map[string]string{"pairing_id": p.ID, "code": p.Code, "viewer_id": viewer.ID}, 200)
	h.device("POST", "/pairing/poll", "", proof, nil, 200)
	var c, retry credential
	h.device("POST", "/pairing/exchange", "", proof, nil, 200).decode(h.t, &c)
	h.device("POST", "/pairing/exchange", "", proof, nil, 200).decode(h.t, &retry)
	if c.Token == "" || c.ID == "" || c.ID != retry.ID || c.Token != retry.Token {
		h.t.Fatal("exchange retry returned a different credential")
	}
	return c
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestProtectedRoutes(t *testing.T) {
	h := newHarness(t, "", "")
	protected := []struct{ method, path string }{
		{"GET", "/libraries"}, {"GET", "/libraries/id/browse"}, {"GET", "/search?q=a"},
		{"GET", "/items/id"}, {"GET", "/series/id/seasons"}, {"GET", "/seasons/id/episodes"},
		{"GET", "/items/id/artwork/primary?width=320"}, {"HEAD", "/items/id/artwork/primary?width=320"},
		{"GET", "/continue-watching"}, {"GET", "/next-up"}, {"GET", "/libraries/id/recently-added"},
		{"POST", "/items/id/playback-info"}, {"GET", "/streams/id"}, {"HEAD", "/streams/id"},
		{"GET", "/subtitles/id.track"}, {"HEAD", "/subtitles/id.track"}, {"POST", "/items/id/progress"},
		{"POST", "/items/id/watched"}, {"POST", "/items/id/unwatched"},
	}
	for _, route := range protected {
		res := h.device(route.method, route.path, "", nil, map[string]string{"If-None-Match": "*"}, 401)
		if route.method != "HEAD" {
			res.code(t, "unauthorized")
		}
		if res.header.Get("WWW-Authenticate") != "Bearer" || res.header.Get("Vary") != "Authorization" {
			t.Fatalf("missing authorization headers on %s", route.path)
		}
	}
	for i, route := range []struct{ method, path string }{
		{"GET", "/status"}, {"POST", "/rescan"}, {"GET", "/viewers"}, {"GET", "/devices"},
		{"DELETE", "/devices/id"}, {"GET", "/pairing/pending"}, {"POST", "/pairing/approve"},
	} {
		h.send(h.lan, route.method, "/api/v1/control"+route.path, controlToken, nil, nil, 404).code(t, "not_found")
		status, code := 401, "unauthorized"
		if i >= 5 {
			status, code = 429, "rate_limited"
		}
		h.send(h.control, route.method, "/api/v1/control"+route.path, "", nil, nil, status).code(t, code)
	}
	h.send(h.control, "GET", "/api/v1/health", controlToken, nil, nil, 404)
	h.manager("GET", "/status", nil, 429).code(t, "rate_limited")
	limited := h.send(h.control, "GET", "/api/v1/control/status", "invalid", nil, nil, 429)
	limited.code(t, "rate_limited")
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("rate limit has no Retry-After")
	}
	h.stop()
	h.start()
	h.manager("GET", "/status", nil, 200)
	libraries, err := h.db.LibraryStatus(context.Background())
	check(t, err)
	c := h.pair(h.viewer("Empty fixture", []string{libraries[0].ID}))
	h.device("GET", "/libraries", c.Token, nil, nil, 200)
	h.device("GET", "/libraries?sort=a", c.Token, nil, nil, 400).code(t, "invalid_request")
	h.device("GET", "/search?q=a&q=b", c.Token, nil, nil, 400).code(t, "invalid_request")
	h.device("GET", "/items/%2e%2e%2fother", c.Token, nil, nil, 404).code(t, "not_found")
	h.device("GET", "/subtitles/%2e%2e%2fetc%2fpasswd", c.Token, nil, nil, 404).code(t, "not_found")
	h.device("GET", "/libraries/"+libraries[1].ID+"/browse", c.Token, nil, nil, 404).code(t, "not_found")
}

func TestFixturePlayback(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is missing")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is missing")
	}
	h := newHarness(t, ffmpeg, ffprobe)
	ctx := context.Background()
	_, err = h.scanner.Scan(ctx)
	check(t, err)
	libraries, err := h.db.LibraryStatus(ctx)
	check(t, err)
	var ids []string
	var movies, anime, series string
	for _, l := range libraries {
		ids = append(ids, l.ID)
		switch l.Label {
		case "Movies":
			movies = l.ID
		case "Anime":
			anime = l.ID
		case "Series":
			series = l.ID
		}
	}
	a, b := h.pair(h.viewer("Viewer A", ids)), h.pair(h.viewer("Viewer B", ids))
	h.manager("GET", "/devices", nil, 200)
	h.manager("GET", "/viewers", nil, 200)
	libraryResponse := h.device("GET", "/libraries", a.Token, nil, nil, 200)
	h.device("GET", "/libraries", a.Token, nil, map[string]string{"If-None-Match": "W/" + libraryResponse.header.Get("ETag")}, 304)
	var first store.Page[video.Item]
	path := "/libraries/" + movies + "/browse?limit=1"
	h.device("GET", path, a.Token, nil, nil, 200).decode(t, &first)
	if len(first.Items) != 1 || first.NextCursor == nil || first.Items[0].Title != "Glass Harbor" {
		t.Fatalf("unexpected first film page: %+v", first)
	}
	h.device("GET", path+"&cursor="+*first.NextCursor, b.Token, nil, nil, 400).code(t, "invalid_cursor")
	var films store.Page[video.Item]
	h.device("GET", path+"&cursor="+*first.NextCursor, a.Token, nil, nil, 200).decode(t, &films)
	if len(films.Items) != 1 || films.Items[0].Title != fixture.ResumeFilm {
		t.Fatalf("unexpected second film page: %+v", films)
	}
	verifySeries(t, h, a.Token, series, anime)

	itemPath := "/items/" + films.Items[0].ID
	artPath := itemPath + "/artwork/primary?width=160&rev=old"
	art := h.device("GET", artPath, a.Token, nil, nil, 200)
	if art.header.Get("Content-Type") != "image/jpeg" || art.header.Get("Iglo-Artwork-Revision") == "" {
		t.Fatal("artwork headers are missing")
	}
	artTag := art.header.Get("ETag")
	h.device("HEAD", artPath, a.Token, nil, map[string]string{"If-None-Match": artTag}, 304)
	cachePath := filepath.Join(h.dir, "artwork-cache", strings.Trim(artTag, `"`)+".jpg")
	cached, err := os.ReadFile(cachePath)
	check(t, err)
	if !bytes.Equal(cached, art.body) {
		t.Fatal("cached artwork differs from the response")
	}
	wider := h.device("HEAD", itemPath+"/artwork/primary?width=320", a.Token, nil, nil, 200)
	if wider.header.Get("ETag") == artTag || wider.header.Get("Iglo-Artwork-Revision") != art.header.Get("Iglo-Artwork-Revision") {
		t.Fatal("artwork width did not change just the variant ETag")
	}
	h.device("GET", itemPath, a.Token, nil, nil, 200)
	h.device("GET", "/search?q=Long%20Beacon", a.Token, nil, nil, 200)
	h.device("GET", "/libraries/"+movies+"/recently-added", a.Token, nil, nil, 200)
	h.device("GET", "/next-up", a.Token, nil, nil, 200)

	var p struct {
		Session string `json:"play_session_id"`
		Stream  string `json:"stream_url"`
		Media   struct {
			Audio []struct{ Language string } `json:"audio_tracks"`
			Subs  []struct{ URL string }      `json:"subtitle_tracks"`
			Video map[string]json.RawMessage  `json:"video"`
		}
	}
	h.device("POST", itemPath+"/playback-info", a.Token, struct{}{}, nil, 200).decode(t, &p)
	if p.Stream == "" || p.Session == "" || len(p.Media.Audio) != 2 || len(p.Media.Subs) != 1 || p.Media.Subs[0].URL == "" {
		t.Fatal("playback lacks a stream, two audio tracks or external subtitle")
	}
	var rate meta.FrameRate
	check(t, json.Unmarshal(p.Media.Video["frame_rate"], &rate))
	if rate != (meta.FrameRate{Num: 2, Den: 1}) || string(p.Media.Video["pix_fmt"]) != `"yuv420p"` {
		t.Fatalf("unexpected frame rate or pixel format: %s, %s", p.Media.Video["frame_rate"], p.Media.Video["pix_fmt"])
	}
	for _, key := range []string{"color_range", "color_primaries", "color_transfer", "color_space"} {
		if _, ok := p.Media.Video[key]; !ok {
			t.Errorf("playback video lacks %s", key)
		}
	}
	stream := strings.TrimPrefix(p.Stream, "/api/v1")
	subtitle := strings.TrimPrefix(p.Media.Subs[0].URL, "/api/v1")
	sub := h.device("GET", subtitle, a.Token, nil, nil, 200)
	if !bytes.Contains(sub.body, []byte("Hold the light steady")) {
		t.Fatal("subtitle text missing")
	}
	h.device("GET", subtitle, b.Token, nil, nil, 404).code(t, "not_found")
	h.device("GET", stream, b.Token, nil, nil, 404).code(t, "not_found")

	full := h.device("GET", stream, a.Token, nil, map[string]string{"Range": "bytes=bad"}, 200)
	tag := full.header.Get("ETag")
	if tag == "" || full.header.Get("Content-Type") != "video/mp4" || full.header.Get("Accept-Ranges") != "bytes" {
		t.Fatal("stream headers are missing")
	}
	for _, value := range []string{"bytes=0-4,9-20", "widgets=0-1", "bytes=5-4", "bytes=-"} {
		h.device("GET", stream, a.Token, nil, map[string]string{"Range": value}, 200)
	}
	head := h.device("HEAD", stream, a.Token, nil, map[string]string{"Range": "bytes=0-3"}, 200)
	if len(head.body) != 0 || head.header.Get("Content-Length") != strconv.Itoa(len(full.body)) {
		t.Fatal("HEAD did not report the full length")
	}
	outside := h.device("GET", stream, a.Token, nil, map[string]string{"Range": "bytes=99999999999999999999-"}, 416)
	outside.code(t, "range_not_satisfiable")
	if outside.header.Get("Content-Range") != "bytes */"+strconv.Itoa(len(full.body)) {
		t.Fatal("416 did not report the full length")
	}
	for _, mismatch := range []string{"W/" + tag, `"old"`, time.Now().UTC().Format(http.TimeFormat)} {
		h.device("GET", stream, a.Token, nil, map[string]string{"Range": "bytes=0-3", "If-Range": mismatch}, 200)
	}
	part := h.device("GET", stream, a.Token, nil, map[string]string{"Range": "bytes=0-3", "If-Range": tag}, 206)
	if !bytes.Equal(part.body, full.body[:4]) {
		t.Fatal("initial range bytes do not match")
	}

	// Simulate an import by replacing the file via rename, then publish the scan.
	pathOnDisk := filepath.Join(h.lib.Root, "Movies", "Long Beacon (2026)", "Long Beacon (2026).mp4")
	replacement, err := os.ReadFile(filepath.Join(h.dir, "fixture-avc.mp4"))
	check(t, err)
	check(t, os.WriteFile(pathOnDisk+".replacement", replacement, 0600))
	check(t, os.Rename(pathOnDisk+".replacement", pathOnDisk))
	_, err = h.scanner.Scan(ctx)
	check(t, err)
	part = h.device("GET", stream, a.Token, nil, map[string]string{"Range": "bytes=1024-2047", "If-Range": tag}, 206)
	if !bytes.Equal(part.body, full.body[1024:2048]) {
		t.Fatal("later range lost the original file")
	}
	h.device("GET", subtitle, a.Token, nil, nil, 410).code(t, "media_changed")
	progress := func(kind string, sequence, offset int) result {
		return h.device("POST", itemPath+"/progress", a.Token, map[string]any{
			"play_session_id": p.Session, "event_id": "event-" + strconv.Itoa(sequence),
			"sequence": sequence, "type": kind, "position_ms": offset, "paused": false,
		}, nil, 200)
	}
	progress("start", 1, 0)
	progress("progress", 2, 65000)
	assertResume(t, h, a.Token, 65000)
	assertResume(t, h, b.Token, 0)

	// A second device loses access between two byte range requests.
	var other struct {
		Stream string `json:"stream_url"`
	}
	h.device("POST", itemPath+"/playback-info", b.Token, struct{}{}, nil, 200).decode(t, &other)
	otherPath := strings.TrimPrefix(other.Stream, "/api/v1")
	h.device("GET", otherPath, b.Token, nil, map[string]string{"Range": "bytes=0-3"}, 206)
	h.manager("DELETE", "/devices/"+b.ID, nil, 200)
	h.device("GET", otherPath, b.Token, nil, map[string]string{"Range": "bytes=4-7"}, 401).code(t, "device_revoked")

	h.stop()
	h.start()
	assertResume(t, h, a.Token, 65000)
	h.device("GET", stream, a.Token, nil, nil, 409).code(t, "session_closed")
	var restarted struct {
		Stream string `json:"stream_url"`
	}
	h.device("POST", itemPath+"/playback-info", a.Token, struct{}{}, nil, 200).decode(t, &restarted)
	restartedPath := strings.TrimPrefix(restarted.Stream, "/api/v1")
	h.device("GET", restartedPath, a.Token, nil, map[string]string{"Range": "bytes=0-3"}, 206)
	hidden := h.lib.Root + "-offline"
	check(t, os.Rename(h.lib.Root, hidden))
	_, err = h.scanner.Scan(ctx)
	var unavailable video.Unavailable
	if !errors.As(err, &unavailable) {
		t.Fatalf("scan during mount loss returned %v", err)
	}
	var status struct {
		State, Reason string
		Snapshot      *string
	}
	h.manager("GET", "/status", nil, 200).decode(t, &status)
	if status.State != "unavailable" || status.Reason != "mount_missing" || status.Snapshot == nil {
		t.Fatalf("unexpected status during outage: %+v", status)
	}
	h.manager("POST", "/rescan", nil, 503).code(t, "library_unavailable")
	h.device("GET", "/continue-watching", a.Token, nil, nil, 503).code(t, "library_unavailable")
	for deadline := time.Now().Add(5 * time.Second); ; {
		if active, _ := h.scanner.Active(); active == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("outage scan did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	check(t, os.Rename(hidden, h.lib.Root))
	_, err = h.scanner.Scan(ctx)
	check(t, err)
	assertResume(t, h, a.Token, 65000)
	h.device("POST", itemPath+"/watched", a.Token, map[string]string{"event_id": "watched-manually"}, nil, 200)
	h.device("GET", restartedPath, a.Token, nil, nil, 409).code(t, "session_closed")
	assertResume(t, h, a.Token, 0)
	h.device("POST", itemPath+"/unwatched", a.Token, map[string]string{"event_id": "unwatched-manually"}, nil, 200)
}

func verifySeries(t *testing.T, h *harness, token, seriesID, animeID string) {
	t.Helper()
	for _, id := range []string{seriesID, animeID} {
		var shows, seasons, episodes store.Page[video.Item]
		h.device("GET", "/libraries/"+id+"/browse", token, nil, nil, 200).decode(t, &shows)
		if len(shows.Items) != 1 {
			t.Fatalf("expected one show: %+v", shows.Items)
		}
		h.device("GET", "/series/"+shows.Items[0].ID+"/seasons", token, nil, nil, 200).decode(t, &seasons)
		if id == animeID && len(seasons.Items) != 1 || id == seriesID && len(seasons.Items) != 2 {
			t.Fatalf("unexpected seasons: %+v", seasons.Items)
		}
		last := seasons.Items[len(seasons.Items)-1]
		h.device("GET", "/seasons/"+last.ID+"/episodes", token, nil, nil, 200).decode(t, &episodes)
		if len(episodes.Items) != 2 {
			t.Fatalf("expected two episodes: %+v", episodes.Items)
		}
		if id == animeID && (episodes.Items[0].Numbering.Absolute == nil || *episodes.Items[0].Numbering.Absolute != 12) {
			t.Fatal("anime episodes do not use absolute order")
		}
	}
}

func assertResume(t *testing.T, h *harness, token string, offset int64) {
	t.Helper()
	var page store.Page[video.Item]
	h.device("GET", "/continue-watching", token, nil, nil, 200).decode(t, &page)
	if offset == 0 && len(page.Items) == 0 {
		return
	}
	if len(page.Items) != 1 || page.Items[0].Title != fixture.ResumeFilm || page.Items[0].Viewer.ResumeMS != offset {
		t.Fatalf("unexpected Continue Watching for resume %d: %+v", offset, page)
	}
}
