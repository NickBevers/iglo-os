package music

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSourceURLs(t *testing.T) {
	accepted := map[string]string{
		"https://www.archive.org/details/item":                   "https://archive.org/details/item",
		"https://ARCHIVE.ORG/details/gd77.01_02-abc?ref=discard": "https://archive.org/details/gd77.01_02-abc",
		"https://archive.org/details/tape/A%20%2B%20B.flac":      "https://archive.org/details/tape/A%20%2B%20B.flac",
		"https://jazz-press.bandcamp.com/album/something?x=y":    "https://jazz-press.bandcamp.com/album/something",
		"https://artist.bandcamp.com/track/one-track":            "https://artist.bandcamp.com/track/one-track",
	}
	for raw, want := range accepted {
		if got, err := Canonical(raw); err != nil || got != want {
			t.Errorf("%s: got %q with %v, want %q", raw, got, err, want)
		}
		if got, err := Canonical(want); err != nil || got != want {
			t.Errorf("canonical URL changed: %q, %v", got, err)
		}
	}
	for _, raw := range []string{
		"https://archive.org.evil.com/details/a", "https://bandcamp.com.evil.com/album/a",
		"https://artist.bandcamp.com.evil.com/track/a", "https://artist.other.bandcamp.com/track/a",
		"https://artist.bandcamp.com:/album/a", "https://archive.org:443/details/a",
		"https://user:password@archive.org/details/a", "https://archive.org@evil.com/details/a",
		"https://192.168.1.1/details/a", "https://[::1]/details/a", "https://music.local/track/a",
		"https://archive.org/details/..", "https://archive.org/details/a/%2e%2e",
		"https://archive.org/details/a/other%2Ffile.flac", "https://archive.org/details/a/%252F",
		"https://archive.org/details/a/file/child", "https://archive.org/download/a",
		"https://artist.bandcamp.com/music", "https://artist.bandcamp.com/track/a/extra",
		"ftp://archive.org/details/a", "https://www.youtube.com/watch?v=12345678901&v=12345678901",
	} {
		if got, err := Canonical(raw); err == nil {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
}

func TestDownloadCommandCapsAndProxy(t *testing.T) {
	password := strings.Repeat("a", 64)
	proxy, err := proxyFromConnection("192.168.1.20\n" + password)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		url, cap, playlist, extractor string
	}{
		{"https://archive.org/details/item", "50", "--yes-playlist", `archive[.]org`},
		{"https://artist.bandcamp.com/album/album", "50", "--yes-playlist", "bandcamp,bandcamp:album"},
		{"https://archive.org/details/item/song.flac", "1", "--no-playlist", `archive[.]org`},
		{"https://artist.bandcamp.com/track/track", "1", "--no-playlist", "bandcamp,bandcamp:album"},
		{"https://www.youtube.com/watch?v=12345678901", "1", "--no-playlist", "youtube"},
	} {
		cmd := downloadCommand(t.Context(), "/bin/false", Input{URL: tc.url}, t.TempDir(), proxy)
		pos := slices.Index(cmd.Args, "--playlist-end")
		if pos < 0 || cmd.Args[pos+1] != tc.cap || !slices.Contains(cmd.Args, tc.playlist) {
			t.Errorf("%s: incorrect playlist options", tc.url)
		}
		if index := slices.Index(cmd.Args, "--use-extractors"); index < 0 || cmd.Args[index+1] != tc.extractor {
			t.Errorf("%s: wrong yt-dlp extractor name", tc.url)
		}
		if slices.Contains(cmd.Args, "--proxy") || slices.Index(cmd.Args, "--config-locations") < 0 ||
			strings.Contains(strings.Join(cmd.Args, "\n"), password) || strings.Contains(strings.Join(cmd.Env, "\n"), password) {
			t.Fatal("proxy credentials were not confined to stdin")
		}
		stdin, err := io.ReadAll(cmd.Stdin)
		if err != nil || string(stdin) != "--proxy "+proxy+"\n" {
			t.Fatal("missing proxy on stdin")
		}
		if strings.Contains(tc.url, "archive.org") && !strings.Contains(strings.Join(cmd.Args, " "), "ba*[format_note=original][ext=flac]/ba*[format_note=original][ext=mp3]/ba*") {
			t.Fatal("missing original audio preference")
		}
	}
	direct := downloadCommand(t.Context(), "/bin/false", Input{URL: "https://www.youtube.com/watch?v=12345678901"}, t.TempDir(), "")
	index := slices.Index(direct.Args, "--proxy")
	if index < 0 || direct.Args[index+1] != "" || slices.Contains(direct.Args, "--config-locations") {
		t.Fatal("direct approval did not disable the proxy")
	}
}

func TestDownloadErrorUsesSafeReasons(t *testing.T) {
	for _, line := range []string{
		"ERROR: unable to download video data: HTTP Error 403: Forbidden",
		"ERROR: [youtube] abc: HTTP Error 429: Too Many Requests",
		"ERROR: [youtube] abc: The uploader has not made this video available in your country",
		"ERROR: [youtube] abc: YouTube is requiring a captcha challenge before playback",
		"ERROR: [youtube] abc: The current session has been rate-limited by YouTube for up to an hour",
		"ERROR: [youtube] abc: Sign in to confirm you’re not a bot",
		"ERROR: This video is not available from your location due to geo restriction",
	} {
		withSecret := line + " http://music:secret@proxy.local:8878/?token=hidden"
		var blocked BlockedError
		err := downloadError(withSecret, true)
		if !errors.As(err, &blocked) || strings.ContainsAny(err.Error(), "/@") {
			t.Errorf("expected a safe blocked reason for %q", line)
		}
		if err := downloadError(withSecret, false); errors.As(err, &blocked) {
			t.Errorf("direct attempt changed to blocked for %q", line)
		}
	}
	if !errors.Is(downloadError("ERROR: <urlopen error Tunnel connection failed: 407 Proxy Authentication Required>", true), proxyAuth) {
		t.Fatal("a proxy auth failure must use the retry budget")
	}
	var blocked BlockedError
	if errors.As(downloadError("WARNING: This format may yield HTTP Error 403.\nERROR: no formats", true), &blocked) {
		t.Fatal("classified a warning as a site refusal")
	}
}

func TestVPNTransitionsAndApproval(t *testing.T) {
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	s := fixture(t)
	os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600)
	password := strings.Repeat("a", 64)
	proxy, err := proxyFromConnection("192.168.1.20 " + password)
	if err != nil {
		t.Fatal(err)
	}
	vpn := error(ErrVPNDown)
	s.VPN = func() (string, error) { return proxy, vpn }
	var attempts []bool
	s.Execute = func(_ context.Context, in Input, stage, connection string) error {
		attempts = append(attempts, connection == "")
		if got := s.Status().Jobs[len(s.Status().Jobs)-1].State; got != "running" {
			t.Fatalf("execution state = %s", got)
		}
		if connection != "" {
			return downloadError("ERROR: HTTP Error 403: Forbidden "+connection, true)
		}
		if IsAlbum(in.URL) {
			return errors.New("fixture failure")
		}
		return os.WriteFile(filepath.Join(stage, "clip.mp3"), []byte("fixture"), 0600)
	}

	first, err := s.Submit(Input{URL: "https://artist.bandcamp.com/track/song"})
	if err != nil || first.State != "queued" {
		t.Fatal(first, err)
	}
	s.step(t.Context())
	if job := s.Status().Jobs[0]; job.State != "vpn" || job.CanRunWithoutVPN || len(attempts) != 0 {
		t.Fatal(job)
	}
	if !errors.Is(s.Approve(first.ID), ErrApproval) {
		t.Fatal("approved a job while a configured VPN was down")
	}
	vpn = nil
	s.resumeVPNJobs()
	s.step(t.Context())
	if job := s.Status().Jobs[0]; job.State != "blocked" || !job.CanRunWithoutVPN || s.step(t.Context()) {
		t.Fatal(job)
	}
	if err := s.Approve(first.ID); err != nil || !errors.Is(s.Approve(first.ID), ErrApproval) {
		t.Fatal("approval was not limited to one attempt", err)
	}
	s.step(t.Context())

	second, err := s.Submit(Input{URL: "https://archive.org/details/album"})
	if err != nil {
		t.Fatal(err)
	}
	vpn = ErrNoVPN
	s.step(t.Context())
	if job := s.Status().Jobs[1]; job.State != "vpn" || !job.CanRunWithoutVPN || job.Error != ErrNoVPN.Error() {
		t.Fatal(job)
	}
	if err := s.Approve(second.ID); err != nil {
		t.Fatal(err)
	}
	s.step(t.Context())
	if jobs := s.Status().Jobs; jobs[0].State != "succeeded" || jobs[1].State != "failed" ||
		!jobs[0].WithoutVPN || !jobs[1].WithoutVPN || !slices.Equal(attempts, []bool{false, true, true}) {
		t.Fatal(jobs, attempts)
	}

	disk, err := os.ReadFile(filepath.Join(s.Dir, "queue.json"))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/jobs", nil))
	if err != nil || bytes.Contains(disk, []byte(password)) || strings.Contains(response.Body.String(), password) ||
		strings.Contains(logs.String(), password) {
		t.Fatal("proxy secret leaked into the queue, API or log")
	}
	if strings.Count(logs.String(), "music_without_vpn_approved") != 2 ||
		strings.Contains(logs.String(), first.ID) || strings.Contains(logs.String(), second.ID) {
		t.Fatal("approval logs must report the event name alone")
	}
}

func TestRestartDoesNotReplayDirectApproval(t *testing.T) {
	s := fixture(t)
	s.VPN = func() (string, error) { return "", ErrNoVPN }
	os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600)
	job, err := s.Submit(Input{URL: "https://archive.org/details/album"})
	if err != nil {
		t.Fatal(err)
	}
	s.step(t.Context())
	if err := s.Approve(job.ID); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(s.Dir, s.Library)
	if err != nil {
		t.Fatal(err)
	}
	restarted.Execute = func(context.Context, Input, string, string) error {
		t.Fatal("restart replayed a direct approval")
		return nil
	}
	if restarted.step(t.Context()) || restarted.Status().Jobs[0].State != "failed" {
		t.Fatal("approval survived the restart as runnable work")
	}
}

func TestProxyFailureBudget(t *testing.T) {
	for _, tc := range []struct {
		line     string
		want     error
		attempts int
	}{
		{"ERROR: Tunnel connection failed: 421 Misdirected Request", refusedDestination, 1},
		{"ERROR: Tunnel connection failed: 407 Proxy Authentication Required", proxyAuth, maxProxyAttempts},
		{"ERROR: curl: (56) CONNECT tunnel failed, response 502", proxyUpstream, maxProxyAttempts},
		{"ERROR: Unable to connect to proxy", proxyUnavailable, maxProxyAttempts},
	} {
		t.Run(tc.line, func(t *testing.T) {
			s := fixture(t)
			os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600)
			tries := 0
			s.Execute = func(context.Context, Input, string, string) error {
				tries++
				err := downloadError(tc.line, true)
				if !errors.Is(err, tc.want) {
					t.Fatalf("classified as %v, want %v", err, tc.want)
				}
				return err
			}
			s.Submit(Input{URL: "https://archive.org/details/album"})
			for i := 1; i <= tc.attempts; i++ {
				if !s.step(t.Context()) {
					t.Fatal("job never attempted the proxy")
				}
				if i < tc.attempts && s.Status().Jobs[0].State != "vpn" {
					t.Fatal("retryable error did not wait")
				}
				s.vpnCheckAfter = time.Time{}
				s.resumeVPNJobs()
			}
			if s.step(t.Context()) || tries != tc.attempts || s.Status().Jobs[0].State != "failed" {
				t.Fatal("retry budget did not stop the job")
			}
		})
	}
}

func TestDurationRejectionExitStatus(t *testing.T) {
	err := exec.Command("/bin/sh", "-c", "exit 101").Run()
	if !durationRejected(err, "") || durationRejected(errors.New("other error"), "") {
		t.Fatal("yt-dlp cancellation did not yield the duration reason")
	}
}

func TestFirstSubmitWaitsForExpiredPeerWithoutShowingAnOutage(t *testing.T) {
	s := fixture(t)
	path := filepath.Join(s.Dir, "connection")
	os.WriteFile(filepath.Join(s.Dir, "admit-until"), []byte("-1"), 0600)
	settings := []byte("192.168.1.20\n" + strings.Repeat("a", 64))
	if err := os.WriteFile(path, settings, 0600); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-101 * time.Second)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatal(err)
	}
	s.VPN = func() (string, error) { return vpnProxyFile(path) }
	s.Execute = func(_ context.Context, _ Input, stage, proxy string) error {
		if proxy == "" {
			t.Fatal("job escaped the VPN during refresh")
		}
		return os.WriteFile(filepath.Join(stage, "clip.mp3"), []byte("fixture"), 0600)
	}
	if _, err := s.Submit(Input{URL: "https://artist.bandcamp.com/track/idle"}); err != nil {
		t.Fatal(err)
	}
	if s.step(t.Context()) || s.Status().Jobs[0].State != "queued" || s.Status().Jobs[0].Error != "" {
		t.Fatal("expired lease flashed an outage on first submit")
	}
	if err := os.WriteFile(path, settings, 0600); err != nil {
		t.Fatal(err)
	}
	if !s.step(t.Context()) || s.Status().Jobs[0].State != "succeeded" {
		t.Fatal("fresh lease did not start the first job")
	}
}

func TestVPNWaitingLeaseLastsAcrossSlowRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connection")
	if err := os.WriteFile(path, []byte("off\n"), 0600); err != nil {
		t.Fatal(err)
	}
	older := time.Now().Add(-5 * time.Minute)
	if err := os.Chtimes(path, older, older); err != nil {
		t.Fatal(err)
	}
	if _, err := vpnProxyFile(path); !errors.Is(err, ErrNoVPN) {
		t.Fatal("the slow refresh lost the off state", err)
	}
}
