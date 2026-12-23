package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

func workerGuest(ctx context.Context, app string, vmid int) error {
	if (app != MusicApp && app != InboxApp) || vmid < 100 || vmid > 999999999 {
		return ErrInvalidContainer
	}
	config, err := containerConfig(ctx, vmid)
	if err != nil {
		return errors.New("could not inspect the worker container")
	}
	for line := range strings.Lines(config) {
		if tags, ok := strings.CutPrefix(line, "tags: "); ok {
			found := map[string]bool{}
			for _, tag := range strings.Split(tags, ";") {
				found[strings.TrimSpace(tag)] = true
			}
			if found["iglo"] && found[app] {
				return nil
			}
		}
	}
	return errors.New("this container is not a managed worker")
}
func musicCall(ctx context.Context, vmid int, method, path string, body any, out any) error {
	return nativeWorkerCall(ctx, MusicApp, vmid, method, path, body, out)
}
func nativeWorkerCall(ctx context.Context, app string, vmid int, method, path string, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if err := workerGuest(ctx, app, vmid); err != nil {
		return err
	}
	port := "8788"
	if app == InboxApp {
		port = "8789"
	}
	args := []string{"exec", strconv.Itoa(vmid), "--", "curl", "--fail-with-body", "--silent", "--show-error", "--max-time", "8", "--request", method, "http://127.0.0.1:" + port + path}
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
		args = append(args, "--header", "Content-Type: application/json", "--data-binary", "@-")
	}
	cmd := exec.CommandContext(ctx, "pct", args...)
	cmd.Stdin = bytes.NewReader(data)
	result, err := cmd.Output()
	if err != nil {
		if app == MusicApp && strings.HasSuffix(path, "/without-vpn") && strings.TrimSpace(string(result)) == downloader.ErrApproval.Error() {
			return downloader.ErrApproval
		}
		return fmt.Errorf("worker refused the request: %s", strings.TrimSpace(string(result)))
	}
	if out != nil {
		return json.Unmarshal(result, out)
	}
	return nil
}

// The host can update before Video tools. Choose the directory in the same
// guest call as the write. A missing Music directory has no fallback.
const writeAdmission = `set -eu
dir=$1
if [ ! -d "$dir" ]; then dir=$2; fi
test -d "$dir"
cd "$dir"
printf '%s\n' "$3" > admit-until.tmp
chmod 0644 admit-until.tmp
mv admit-until.tmp admit-until`

func SetWorkerAdmission(ctx context.Context, app string, vmid int, until int64) error {
	if until < -1 || (until > 0 && (until < time.Now().Unix() || until > time.Now().Add(2*time.Minute).Unix())) {
		return ErrInvalidAnswers
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if err := workerGuest(ctx, app, vmid); err != nil {
		return err
	}
	path, fallback := "/var/lib/iglo-music", ""
	args := []string{"exec", strconv.Itoa(vmid), "--"}
	if app == InboxApp {
		path = "/var/lib/iglo-videotools/admission"
		fallback = "/var/lib/iglo-inbox/admission"
		// During an update the installer holds admission. A failed write
		// makes the manager retry on its next check.
		args = append(args, "flock", "-n", "/run/iglo-videotools-admission.lock")
	}
	// Only fixed paths and a checked integer reach this constant shell program.
	args = append(args, "sh", "-c", writeAdmission, "admission", path, fallback, strconv.FormatInt(until, 10))
	cmd := exec.CommandContext(ctx, "pct", args...)
	if err := cmd.Run(); err != nil {
		return errors.New("could not update worker admission")
	}
	return nil
}
func RegisterWorkers(mux *http.ServeMux) {
	registerWorkers(mux, &musicVPNRefresh{active: make(map[int]*musicVPNWork), refresh: refreshMusicVPN})
	account := newMusicAccount()
	registerMusicAccount(mux, account)
	registerMusicBrowser(mux, newMusicBrowser(slog.Default(), account))
}

func registerWorkers(mux *http.ServeMux, vpn *musicVPNRefresh) {
	mux.HandleFunc("GET /v1/music/{vmid}/library-token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		if err := workerGuest(r.Context(), MusicApp, id); err != nil {
			http.Error(w, "Music container unavailable", http.StatusBadGateway)
			return
		}
		raw, err := os.ReadFile(filepath.Join("/run/iglo/secrets", strconv.Itoa(id), "music_library_token"))
		token := strings.TrimSpace(string(raw))
		if err != nil || len(token) < 16 {
			http.Error(w, "Music library token unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(token)
	})
	mux.HandleFunc("GET /v1/music/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		view, err := readMusicJobs(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		if view.NeedsVPN() {
			vpn.wake(id)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(view)
	})
	mux.HandleFunc("POST /v1/music/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		var in downloader.Input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		canonical, err := downloader.Canonical(in.URL)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		in.URL = canonical
		var j downloader.Job
		if err = musicCall(r.Context(), id, "POST", "/jobs", in, &j); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		vpn.wake(id)
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(j)
	})
	mux.HandleFunc("POST /v1/music/{vmid}/jobs/batch", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		var batch downloader.Batch
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, downloader.MaxBatchBytes)).Decode(&batch) != nil || !batch.Valid() {
			http.Error(w, "give 1 to 50 links", http.StatusBadRequest)
			return
		}
		clean, results := batch.Canonical()
		if len(clean.Links) > 0 {
			var accepted []downloader.BatchResult
			err := musicCall(r.Context(), id, http.MethodPost, "/jobs/batch", clean, &accepted)
			if err != nil || len(accepted) != len(clean.Links) {
				http.Error(w, "could not submit the Music batch", http.StatusBadGateway)
				return
			}
			added := false
			for i := range results {
				if results[i].Error == "" {
					results[i], accepted = accepted[0], accepted[1:]
					added = added || results[i].Job != nil
				}
			}
			if added {
				vpn.wake(id)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(results)
	})
	mux.HandleFunc("POST /v1/music/{vmid}/jobs/action", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		var action downloader.Action
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&action) != nil || !action.Valid() {
			http.Error(w, "invalid queue action", http.StatusBadRequest)
			return
		}
		var result downloader.ActionResult
		if err := musicCall(r.Context(), id, http.MethodPost, "/jobs/action", action, &result); err != nil {
			http.Error(w, "could not update the Music queue", http.StatusBadGateway)
			return
		}
		if result.Error == "" && (action.Kind == "retry" || action.Kind == "undo") {
			vpn.wake(id)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
	mux.HandleFunc("POST /v1/music/{vmid}/jobs/{id}/without-vpn", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		id := r.PathValue("id")
		if !downloader.ValidJobID(id) {
			http.Error(w, "invalid job ID", http.StatusBadRequest)
			return
		}
		err := musicCall(r.Context(), vmid, "POST", "/jobs/"+id+"/without-vpn", nil, nil)
		switch {
		case errors.Is(err, downloader.ErrApproval):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, "could not approve the Music job", http.StatusBadGateway)
		default:
			vpn.wake(vmid)
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("GET /v1/music/{vmid}/events", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		if err := workerGuest(r.Context(), MusicApp, id); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		relayGuestStream(w, r, id, []string{"http://127.0.0.1:8788/events?vpn=1"}, "music", func(name string) bool {
			switch name {
			case "vpn-active":
				vpn.wake(id)
			case "vpn-idle":
				vpn.idle(id)
			}
			return name == "jobs"
		})
	})
	mux.HandleFunc("PUT /v1/music/{vmid}/pause", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		var in struct {
			Paused *bool `json:"paused"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&in) != nil || in.Paused == nil {
			http.Error(w, "give paused true or false", 400)
			return
		}
		if err := musicCall(r.Context(), id, "PUT", "/pause", in, nil); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("PUT /v1/workers/{app}/{vmid}/admission", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		var in struct {
			Until int64 `json:"until"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&in) != nil {
			http.Error(w, "invalid admission lease", 400)
			return
		}
		if err := SetWorkerAdmission(r.Context(), r.PathValue("app"), id, in.Until); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.WriteHeader(204)
	})
}
func (c *Client) MusicLibraryToken(ctx context.Context, vmid int) (string, error) {
	var token string
	err := c.do(ctx, http.MethodGet, "/v1/music/"+strconv.Itoa(vmid)+"/library-token", nil, &token)
	return token, err
}

func (c *Client) MusicJobs(ctx context.Context, vmid int) (downloader.View, error) {
	var v downloader.View
	err := c.do(ctx, http.MethodGet, "/v1/music/"+strconv.Itoa(vmid), nil, &v)
	return v, err
}

func MusicStats(ctx context.Context, vmid int) (AppStats, error) {
	var view downloader.View
	if err := musicCall(ctx, vmid, "GET", "/jobs", nil, &view); err != nil {
		return AppStats{}, err
	}
	counts := map[string]int64{}
	activity := []Activity{}
	for _, j := range view.Jobs {
		counts[j.State]++
		if j.State == "queued" || j.State == "running" {
			activity = append(activity, Activity{Title: j.URL, Detail: j.State, Progress: -1})
		}
	}
	return AppStats{Figures: []Figure{{Label: "Queued", Value: counts["queued"]}, {Label: "Running", Value: counts["running"]}, {Label: "Completed (recent jobs)", Value: counts["succeeded"]}, {Label: "Failed (recent jobs)", Value: counts["failed"]}}, Activity: activity}, nil
}
func (c *Client) SubmitMusic(ctx context.Context, vmid int, in downloader.Input) (downloader.Job, error) {
	var j downloader.Job
	err := c.do(ctx, http.MethodPost, "/v1/music/"+strconv.Itoa(vmid), in, &j)
	return j, err
}
func (c *Client) SubmitMusicBatch(ctx context.Context, vmid int, batch downloader.Batch) ([]downloader.BatchResult, error) {
	var results []downloader.BatchResult
	err := c.do(ctx, http.MethodPost, "/v1/music/"+strconv.Itoa(vmid)+"/jobs/batch", batch, &results)
	return results, err
}

func (c *Client) ActOnMusic(ctx context.Context, vmid int, action downloader.Action) (downloader.ActionResult, error) {
	var result downloader.ActionResult
	err := c.do(ctx, http.MethodPost, "/v1/music/"+strconv.Itoa(vmid)+"/jobs/action", action, &result)
	return result, err
}

func (c *Client) PauseMusic(ctx context.Context, vmid int, paused bool) error {
	return c.do(ctx, http.MethodPut, "/v1/music/"+strconv.Itoa(vmid)+"/pause", map[string]bool{"paused": paused}, nil)
}
func (c *Client) ApproveMusic(ctx context.Context, vmid int, id string) error {
	if !downloader.ValidJobID(id) {
		return ErrInvalidAnswers
	}
	path := "/v1/music/" + strconv.Itoa(vmid) + "/jobs/" + id + "/without-vpn"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, nil)
	if err != nil {
		return err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusConflict:
		return downloader.ErrApproval
	default:
		return errors.New("could not approve the Music job")
	}
}

func (c *Client) WorkerAdmission(ctx context.Context, app string, vmid int, until int64) error {
	if app != MusicApp && app != InboxApp {
		return ErrUnknownApp
	}
	return c.do(ctx, http.MethodPut, "/v1/workers/"+app+"/"+strconv.Itoa(vmid)+"/admission", map[string]int64{"until": until}, nil)
}
