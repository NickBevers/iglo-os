package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"iglo/internal/stacks/arr"
	"iglo/internal/video"
)

const (
	VideoArrSync       = "sync"
	VideoArrConnect    = "connect"
	VideoArrDisconnect = "disconnect"

	VideoArrArtworkOn        = "on"
	VideoArrArtworkAttention = "needs_attention"
)

type VideoArrRequest struct {
	Action        string `json:"action"`
	MediaVMID     int    `json:"mediaVmid"`
	MediaAddress  string `json:"mediaAddress,omitempty"`
	Refresh       bool   `json:"refresh,omitempty"`
	EnableArtwork bool   `json:"enableArtwork,omitempty"`
}

type VideoArrState struct {
	Connected       bool   `json:"connected"`
	SourceVMID      int    `json:"sourceVmid"`
	ArtworkMetadata string `json:"artworkMetadata,omitempty"`
}

var (
	ErrVideoNeedsUpdate = errors.New("video_needs_update")
	ErrMediaNeedsUpdate = errors.New("media_stack_needs_update")
)

func (c *Client) VideoArr(ctx context.Context, vmid int, request VideoArrRequest) (VideoArrState, error) {
	var state VideoArrState
	input, err := json.Marshal(request)
	if err != nil {
		return state, err
	}
	err = c.videoArrCall(ctx, http.MethodPost, fmt.Sprintf("/v1/video/%d/arr", vmid), bytes.NewReader(input), &state)
	return state, err
}

func (c *Client) RemoveVideoArr(ctx context.Context, mediaVMID int) error {
	return c.videoArrCall(ctx, http.MethodDelete, fmt.Sprintf("/v1/apps/media/%d/video-webhook", mediaVMID), nil, nil)
}

func (c *Client) videoArrCall(ctx context.Context, method, path string, body io.Reader, state *VideoArrState) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict {
		var failure struct{ Code string }
		if json.NewDecoder(io.LimitReader(response.Body, 512)).Decode(&failure) == nil {
			switch failure.Code {
			case ErrVideoNeedsUpdate.Error():
				return ErrVideoNeedsUpdate
			case ErrMediaNeedsUpdate.Error():
				return ErrMediaNeedsUpdate
			}
		}
	}
	if response.StatusCode >= 300 {
		return fmt.Errorf("host agent Video notifications: %s", response.Status)
	}
	if state != nil {
		var reply struct {
			Connected       bool
			SourceVMID      *int
			ArtworkMetadata string
		}
		if err := json.NewDecoder(response.Body).Decode(&reply); err != nil {
			return err
		}
		if reply.SourceVMID == nil {
			return errors.New("host agent did not report the Video firewall source")
		}
		*state = VideoArrState{Connected: reply.Connected, SourceVMID: *reply.SourceVMID, ArtworkMetadata: reply.ArtworkMetadata}
	}
	return nil
}

func (r VideoArrRequest) valid() bool {
	if (r.EnableArtwork && r.Action != VideoArrConnect) || (r.MediaVMID != 0 && !validVideoArrID(r.MediaVMID)) {
		return false
	}
	if r.MediaAddress != "" {
		ip, err := netip.ParseAddr(r.MediaAddress)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || r.MediaVMID == 0 {
			return false
		}
	}
	switch r.Action {
	case VideoArrConnect:
		return r.MediaVMID != 0 && r.MediaAddress != ""
	case VideoArrDisconnect:
		return r.MediaVMID != 0 && r.MediaAddress == ""
	case VideoArrSync:
		return true
	default:
		return false
	}
}

func validVideoArrID(vmid int) bool {
	return vmid >= 100 && vmid <= 999999999
}

type videoArrSource struct {
	vmid    int
	address string
	ready   bool
}

type videoArrGuestState struct {
	address netip.Addr
	source  videoArrSource
	err     error
}

type videoArrOperations struct {
	installer *AppInstaller
	mu        sync.Mutex
	guests    map[int]videoArrGuestState

	// Keep the last result for the media guest so status needs no extra pct call.
	artworkVMID     int
	artworkMetadata string
	artworkRetry    arr.VideoArtworkRetry
}

func (o *videoArrOperations) invalidate(vmid int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.guests, vmid)
}

func (o *videoArrOperations) guest(ctx context.Context, vmid int) (videoArrGuestState, error) {
	if state, ok := o.guests[vmid]; ok {
		return state, state.err
	}
	prefix, err := videoGuest(ctx, vmid)
	if err != nil {
		return videoArrGuestState{}, err
	}
	source, err := readVideoArrSource(ctx, vmid)
	if err != nil && !errors.Is(err, ErrVideoNeedsUpdate) {
		return videoArrGuestState{}, err
	}
	state := videoArrGuestState{address: prefix.Addr(), source: source, err: err}
	if o.guests == nil {
		o.guests = make(map[int]videoArrGuestState)
	}
	o.guests[vmid] = state
	return state, err
}

func readVideoArrSource(ctx context.Context, vmid int) (videoArrSource, error) {
	// Older guests lack the config file that stages the webhook listener.
	check := `test -f /etc/iglo-video/webhook.conf || exit 78; exec /opt/iglo-video/guest.sh arr-status`
	raw, err := exec.CommandContext(ctx, "pct", "exec", strconv.Itoa(vmid), "--", "sh", "-c", check).Output()
	if exitCode(err, 78) {
		return videoArrSource{}, ErrVideoNeedsUpdate
	}
	if err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) == 3 && (fields[2] == "0" || fields[2] == "1") {
			id, idErr := strconv.Atoi(fields[0])
			source := videoArrSource{vmid: id, ready: fields[2] == "1"}
			if fields[1] != "-" {
				source.address = fields[1]
			}
			if idErr == nil && (VideoArrRequest{Action: VideoArrSync, MediaVMID: id, MediaAddress: source.address}).valid() {
				return source, nil
			}
		}
	}
	return videoArrSource{}, errors.New("could not read the Video firewall status. Update Video in Apps")
}

func (o *videoArrOperations) setVideoArrSource(ctx context.Context, vmid int, source videoArrSource) error {
	script := filepath.Join(o.installer.StacksDir, "video", "install.sh")
	address, ready := source.address, "0"
	if address == "" {
		address = "-"
	}
	if source.ready {
		ready = "1"
	}
	if exec.CommandContext(ctx, script, "--ctid", strconv.Itoa(vmid), "--arr-source", strconv.Itoa(source.vmid), address, ready).Run() != nil {
		// The command might have applied the rules before its response was lost.
		delete(o.guests, vmid)
		return errors.New("could not update the Video firewall")
	}
	if state, ok := o.guests[vmid]; ok {
		state.source = source
		o.guests[vmid] = state
	}
	return nil
}

func videoArrGuest(ctx context.Context, vmid int) bool {
	config, err := containerConfig(ctx, vmid)
	if err != nil {
		return false
	}
	for line := range strings.Lines(config) {
		if value, ok := strings.CutPrefix(line, "tags: "); ok {
			tags := ";" + strings.TrimSpace(value) + ";"
			return strings.Contains(tags, ";iglo;") && strings.Contains(tags, ";media;")
		}
	}
	return false
}

func verifyVideoArrAddress(ctx context.Context, source videoArrSource) bool {
	if !videoArrGuest(ctx, source.vmid) {
		return false
	}
	raw, err := exec.CommandContext(ctx, "pct", "exec", strconv.Itoa(source.vmid), "--", "ip", "-j", "-4", "address", "show", "dev", "eth0").Output()
	var interfaces []struct {
		Addresses []struct{ Local string } `json:"addr_info"`
	}
	if err != nil || json.Unmarshal(raw, &interfaces) != nil {
		return false
	}
	for _, iface := range interfaces {
		for _, address := range iface.Addresses {
			if address.Local == source.address {
				return true
			}
		}
	}
	return false
}

// pct exec replaces itself with lxc-attach. Checked against pve-container
// 7d99e49 on 2026-12-12.
func exitCode(err error, code int) bool {
	var failure *exec.ExitError
	return errors.As(err, &failure) && failure.ExitCode() == code
}

func unknownArrCommand(err error) bool {
	var failure *exec.ExitError
	if !errors.As(err, &failure) {
		return false
	}
	// Older builds use this exact usage line when command dispatch fails.
	const legacyUsage = "usage: iglo-arr configure [--env FILE] [--data-dir DIR] [--bazarr-config FILE] < passwords"
	line, _, _ := bytes.Cut(bytes.TrimSpace(failure.Stderr), []byte("\n"))
	switch string(bytes.TrimSpace(line)) {
	case arr.UnknownCommandMarker, legacyUsage:
		return true
	default:
		return false
	}
}

func removeVideoArr(ctx context.Context, vmid int) error {
	if !videoArrGuest(ctx, vmid) {
		return errors.New("could not verify the media stack guest")
	}
	_, err := exec.CommandContext(ctx, "pct", "exec", strconv.Itoa(vmid), "--", "/usr/local/bin/iglo-arr", "video-webhook", "disconnect").Output()
	if unknownArrCommand(err) {
		return ErrMediaNeedsUpdate
	}
	if err != nil {
		return errors.New("could not remove the notifications. Check that the media stack is running")
	}
	return nil
}

func (o *videoArrOperations) videoArr(ctx context.Context, vmid int, r VideoArrRequest) (VideoArrState, error) {
	if r.Refresh || (r.Action != VideoArrSync && o.guests[vmid].err != nil) {
		delete(o.guests, vmid)
	}
	guest, err := o.guest(ctx, vmid)
	if err != nil {
		return VideoArrState{}, err
	}
	if r.MediaVMID == vmid || r.MediaAddress == guest.address.String() {
		return VideoArrState{}, ErrInvalidAnswers
	}
	if o.artworkVMID != r.MediaVMID {
		o.artworkVMID, o.artworkMetadata, o.artworkRetry = r.MediaVMID, "", arr.VideoArtworkRetry{}
	}
	artwork := o.artworkMetadata
	current := guest.source
	desired := videoArrSource{vmid: r.MediaVMID, address: r.MediaAddress, ready: true}
	switch r.Action {
	case VideoArrSync:
		if !current.ready || current.vmid != desired.vmid {
			desired = videoArrSource{}
		} else if desired.address != "" && desired.address != current.address && !verifyVideoArrAddress(ctx, desired) {
			desired.address = ""
		}
		if current != desired {
			err = o.setVideoArrSource(ctx, vmid, desired)
		}
		return VideoArrState{Connected: desired.ready && desired.address != "", SourceVMID: desired.vmid, ArtworkMetadata: artwork}, err
	case VideoArrDisconnect:
		if current != (videoArrSource{}) {
			if err := o.setVideoArrSource(ctx, vmid, videoArrSource{}); err != nil {
				return VideoArrState{}, err
			}
		}
		return VideoArrState{ArtworkMetadata: artwork}, removeVideoArr(ctx, r.MediaVMID)
	case VideoArrConnect:
		if !verifyVideoArrAddress(ctx, desired) {
			return VideoArrState{}, errors.New("could not verify the media stack guest")
		}
		raw, err := videoCommand(ctx, vmid, "arr-token").Output()
		if err != nil || !video.ValidWebhookToken(string(bytes.TrimSpace(raw))) {
			return VideoArrState{}, errors.New("could not load the webhook token. Update Video in Apps")
		}
		changed := current != desired
		if changed {
			pending := desired
			pending.ready = false
			if err := o.setVideoArrSource(ctx, vmid, pending); err != nil {
				return VideoArrState{}, err
			}
		}
		args := []string{"exec", strconv.Itoa(r.MediaVMID), "--"}
		if r.EnableArtwork {
			// Older media guests can still connect notifications. They ignore
			// this setting and return no artwork result.
			args = append(args, "/usr/bin/env", arr.VideoArtworkEnv+"=1")
			if o.artworkRetry.Sonarr {
				args = append(args, arr.VideoArtworkRetrySonarr+"=1")
			}
			if o.artworkRetry.Radarr {
				args = append(args, arr.VideoArtworkRetryRadarr+"=1")
			}
		}
		args = append(args, "/usr/local/bin/iglo-arr", "video-webhook", "connect", guest.address.String())
		cmd := exec.CommandContext(ctx, "pct", args...)
		cmd.Stdin = bytes.NewReader(raw)
		output, commandErr := cmd.Output()
		if commandErr == nil && r.EnableArtwork {
			var result arr.VideoArtworkResult
			artwork = VideoArrArtworkAttention
			if json.Unmarshal(output, &result) == nil {
				o.artworkRetry = result.Retry
				if result.Enabled && !result.Warning {
					artwork = VideoArrArtworkOn
				}
			}
			if artwork != VideoArrArtworkOn {
				slog.Warn("Could not complete the Sonarr and Radarr artwork setup", "media_vmid", r.MediaVMID)
			}
			o.artworkMetadata = artwork
		}
		if commandErr == nil {
			if !changed {
				return VideoArrState{Connected: true, SourceVMID: desired.vmid, ArtworkMetadata: artwork}, nil
			}
			if err = o.setVideoArrSource(ctx, vmid, desired); err == nil {
				return VideoArrState{Connected: true, SourceVMID: desired.vmid, ArtworkMetadata: artwork}, nil
			}
		} else if unknownArrCommand(commandErr) {
			err = ErrMediaNeedsUpdate
		} else {
			err = errors.New("could not configure both notifications. Check that the media stack is running")
		}

		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		// iglo-arr rolls back a failed connect. Retry cleanup if it could not
		// finish or if saving the firewall state failed after it connected.
		if cleanupErr := removeVideoArr(cleanup, r.MediaVMID); !errors.Is(cleanupErr, ErrMediaNeedsUpdate) {
			err = errors.Join(err, cleanupErr)
		}
		firewall, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		return VideoArrState{}, errors.Join(err, o.setVideoArrSource(firewall, vmid, videoArrSource{}))
	default:
		return VideoArrState{}, ErrInvalidAnswers
	}
}

func writeVideoArrAgentError(w http.ResponseWriter, err error) {
	for _, upgrade := range []error{ErrVideoNeedsUpdate, ErrMediaNeedsUpdate} {
		if errors.Is(err, upgrade) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": upgrade.Error()})
			return
		}
	}
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func registerVideoArr(mux *http.ServeMux, i *AppInstaller) *videoArrOperations {
	operations := &videoArrOperations{installer: i}
	mux.HandleFunc("POST /v1/video/{vmid}/arr", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		var request VideoArrRequest
		if !validVideoArrID(vmid) || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&request) != nil || !request.valid() {
			http.Error(w, "invalid Video notification request", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 36*time.Second)
		defer cancel()
		operations.mu.Lock()
		defer operations.mu.Unlock()
		state, err := operations.videoArr(ctx, vmid, request)
		if err != nil {
			writeVideoArrAgentError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})
	mux.HandleFunc("DELETE /v1/apps/media/{vmid}/video-webhook", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		if !validVideoArrID(vmid) {
			http.Error(w, "invalid media stack guest", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		operations.mu.Lock()
		defer operations.mu.Unlock()
		clear(operations.guests)
		if err := removeVideoArr(ctx, vmid); err != nil {
			writeVideoArrAgentError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return operations
}
