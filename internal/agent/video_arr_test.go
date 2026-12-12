package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVideoArrSourceAndStdin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IGLO_VIDEO_ARR_TEST", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.Mkdir(filepath.Join(dir, "video"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configs.Lock()
		defer configs.Unlock()
		delete(configs.entries, 722001)
		delete(configs.entries, 722002)
	})
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("source", "0 - 0\n")
	write("address", "192.168.1.150")
	write("pct", `#!/bin/bash
set -eu
dir="$IGLO_VIDEO_ARR_TEST"
printf 'pct\n' >> "$dir/calls"
case "$*" in
    "config 722001")
        printf 'tags: iglo;video\ndescription: iglo-video-address: 192.168.1.220/24\n'
        ;;
    "config 722002")
        printf 'tags: iglo;media\n'
        ;;
    "exec 722001 -- sh -c "*)
        if [[ -f "$dir/old-video" ]]; then exit 78; fi
        cat "$dir/source"
        ;;
    "exec 722001 -- /opt/iglo-video/guest.sh arr-token")
        printf '%064d' 1
        ;;
    "exec 722002 -- ip -j -4 address show dev eth0")
        printf '[{"addr_info":[{"local":"%s"}]}]\n' "$(cat "$dir/address")"
        ;;
    "exec 722002 -- /usr/local/bin/iglo-arr video-webhook connect 192.168.1.220")
        read -r token || [[ -n "$token" ]]
        [[ "$token" == "$(printf '%064d' 1)" ]]
        [[ "$(cat "$dir/source")" == "722002 $(cat "$dir/address") 0" ]]
        if [[ -f "$dir/old-media" ]]; then
            printf '%s\n' 'iglo-arr: unknown command' >&2
            exit 2
        fi
        if [[ -f "$dir/legacy-media" ]]; then
            printf '%s\n' 'usage: iglo-arr configure [--env FILE] [--data-dir DIR] [--bazarr-config FILE] < passwords' >&2
            exit 2
        fi
        touch "$dir/arr-entry"
        if [[ -f "$dir/panic-media" ]]; then
            printf 'panic: simulated Arr crash\niglo-arr: unknown command\n' >&2
            exit 2
        fi
        ;;
    "exec 722002 -- /usr/bin/env IGLO_VIDEO_ARTWORK=1 /usr/local/bin/iglo-arr video-webhook connect 192.168.1.220")
        read -r token || [[ -n "$token" ]]
        [[ "$token" == "$(printf '%064d' 1)" ]]
        touch "$dir/arr-entry"
        if [[ -f "$dir/backfill-fail" ]]; then
            printf '{"enabled":false,"warning":true,"retry":{"sonarr":true}}\n'
        elif [[ ! -f "$dir/legacy-artwork" ]]; then
            printf '{"enabled":true,"warning":false}\n'
        fi
        ;;
    "exec 722002 -- /usr/bin/env IGLO_VIDEO_ARTWORK=1 IGLO_VIDEO_ARTWORK_RETRY_SONARR=1 /usr/local/bin/iglo-arr video-webhook connect 192.168.1.220")
        read -r token || [[ -n "$token" ]]
        [[ "$token" == "$(printf '%064d' 1)" ]]
        printf '{"enabled":true,"warning":false}\n'
        touch "$dir/backfill-retried"
        ;;
    "exec 722002 -- /usr/local/bin/iglo-arr video-webhook disconnect")
        printf 'cleanup\n' >> "$dir/cleanup"
        if [[ -f "$dir/old-media" ]]; then
            printf '%s\n' 'iglo-arr: unknown command' >&2
            exit 2
        fi
        if [[ -f "$dir/legacy-media" ]]; then
            printf '%s\n' 'usage: iglo-arr configure [--env FILE] [--data-dir DIR] [--bazarr-config FILE] < passwords' >&2
            exit 2
        fi
        rm -f "$dir/arr-entry"
        ;;
    *) exit 1 ;;
esac
`)
	write("video/install.sh", `#!/bin/bash
set -eu
[[ "$1" == --ctid && "$2" == 722001 && "$3" == --arr-source ]]
printf '%s %s %s\n' "$4" "$5" "$6" > "$IGLO_VIDEO_ARR_TEST/source"
`)
	mux := http.NewServeMux()
	operations := registerVideoArr(mux, &AppInstaller{StacksDir: dir})
	run := func(action, address string, connected bool, expectedSource string) {
		t.Helper()
		out, err := operations.videoArr(t.Context(), 722001, VideoArrRequest{Action: action, MediaVMID: 722002, MediaAddress: address})
		wantSource := 0
		if strings.HasPrefix(expectedSource, "722002 ") {
			wantSource = 722002
		}
		if err != nil || out.Connected != connected || out.SourceVMID != wantSource {
			t.Fatalf("%s returned %v, %v", action, out, err)
		}
		source, err := os.ReadFile(filepath.Join(dir, "source"))
		if err != nil || string(source) != expectedSource {
			t.Fatalf("%s set the wrong source: %q, %v", action, source, err)
		}
	}
	run(VideoArrConnect, "192.168.1.150", true, "722002 192.168.1.150 1\n")
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	// Expire the container config independently of the notification state.
	configs.Lock()
	delete(configs.entries, 722001)
	configs.Unlock()
	for range 3 {
		run(VideoArrSync, "192.168.1.150", true, "722002 192.168.1.150 1\n")
	}
	if after, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(after) != string(calls) {
		t.Fatalf("warm Video status ran pct: %v", err)
	}
	write("address", "192.168.1.151")
	run(VideoArrSync, "192.168.1.151", true, "722002 192.168.1.151 1\n")
	run(VideoArrSync, "192.168.1.199", false, "722002 - 1\n")
	run(VideoArrSync, "192.168.1.151", true, "722002 192.168.1.151 1\n")
	run(VideoArrDisconnect, "", false, "0 - 0\n")

	explicit := VideoArrRequest{Action: VideoArrConnect, MediaVMID: 722002, MediaAddress: "192.168.1.151", EnableArtwork: true}
	write("legacy-artwork", "")
	result, err := operations.videoArr(t.Context(), 722001, explicit)
	if err != nil || !result.Connected || result.ArtworkMetadata != VideoArrArtworkAttention {
		t.Fatalf("older iglo-arr should connect without confirming artwork: %+v, %v", result, err)
	}
	if err := os.Remove(filepath.Join(dir, "legacy-artwork")); err != nil {
		t.Fatal(err)
	}
	write("backfill-fail", "")
	result, err = operations.videoArr(t.Context(), 722001, explicit)
	if err != nil || !result.Connected || result.ArtworkMetadata != VideoArrArtworkAttention {
		t.Fatalf("failed backfill should leave notifications connected: %+v, %v", result, err)
	}
	result, err = operations.videoArr(t.Context(), 722001, explicit)
	if _, statErr := os.Stat(filepath.Join(dir, "backfill-retried")); statErr != nil {
		t.Fatal("explicit connect did not retry the Sonarr backfill")
	}
	if err != nil || !result.Connected || result.ArtworkMetadata != VideoArrArtworkOn {
		t.Fatalf("explicit connect did not report enabled artwork: %+v, %v", result, err)
	}
	calls, err = os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	result, err = operations.videoArr(t.Context(), 722001, VideoArrRequest{Action: VideoArrSync, MediaVMID: 722002, MediaAddress: "192.168.1.151"})
	if err != nil || !result.Connected || result.ArtworkMetadata != VideoArrArtworkOn {
		t.Fatalf("sync did not keep the artwork result: %+v, %v", result, err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(after) != string(calls) {
		t.Fatalf("artwork status ran pct: %v", err)
	}
	result, err = operations.videoArr(t.Context(), 722001, VideoArrRequest{Action: VideoArrDisconnect, MediaVMID: 722002})
	if err != nil || result.Connected || result.ArtworkMetadata != VideoArrArtworkOn {
		t.Fatalf("disconnect did not keep the artwork result: %+v, %v", result, err)
	}

	req := VideoArrRequest{Action: VideoArrSync, MediaVMID: 722002, MediaAddress: "192.168.1.151", Refresh: true}
	post := func(request VideoArrRequest, wantCode error) {
		t.Helper()
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/video/722001/arr", strings.NewReader(string(body))))
		if wantCode == nil {
			if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "panic:") {
				t.Fatalf("expected a safe 502 for the command crash, got %d %s", w.Code, w.Body)
			}
			return
		}
		var response struct{ Code string }
		if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Code != wantCode.Error() {
			t.Fatalf("expected 409 %s, got %d %s", wantCode, w.Code, w.Body)
		}
	}
	write("old-video", "")
	post(req, ErrVideoNeedsUpdate)
	if err := os.Remove(filepath.Join(dir, "old-video")); err != nil {
		t.Fatal(err)
	}
	req.Refresh = false
	post(req, ErrVideoNeedsUpdate)
	req.Action = VideoArrConnect
	for _, example := range []struct {
		marker string
		code   error
	}{
		{"old-media", ErrMediaNeedsUpdate},
		{"legacy-media", ErrMediaNeedsUpdate},
		{"panic-media", nil},
	} {
		write("cleanup", "")
		write(example.marker, "")
		post(req, example.code)
		if output, err := os.ReadFile(filepath.Join(dir, "cleanup")); err != nil || string(output) != "cleanup\n" {
			t.Fatalf("%s did not attempt disconnect: %q, %v", example.marker, output, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "arr-entry")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left a notification behind: %v", example.marker, err)
		}
		if err := os.Remove(filepath.Join(dir, example.marker)); err != nil {
			t.Fatal(err)
		}
	}

	run(VideoArrConnect, "192.168.1.151", true, "722002 192.168.1.151 1\n")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/v1/apps/media/722002/video-webhook", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("removing Video notifications returned %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "arr-entry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the notification survived removal: %v", err)
	}
}
