package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"iglo/internal/music"
)

func addMusicRoutes(mux *http.ServeMux) error {
	library := statePath("music-library")
	if err := os.MkdirAll(library, 0700); err != nil {
		return err
	}
	library, _ = filepath.EvalSymlinks(library)
	worker, err := music.New(statePath("music-worker"), library)
	if err != nil {
		return err
	}
	lease := filepath.Join(worker.Dir, "admit-until")
	if _, err = os.Stat(lease); os.IsNotExist(err) {
		os.WriteFile(lease, []byte("-1"), 0600)
	}
	worker.MountOK = func() bool { return true }
	worker.VPN = func() (string, error) {
		if _, err := os.Stat(statePath("media-installed")); os.IsNotExist(err) {
			return "", music.ErrNoVPN
		}
		if _, err := os.Stat(statePath("music-vpn-down")); err == nil {
			return "", music.ErrVPNDown
		}
		return "mock-proxy", nil
	}
	worker.Execute = func(ctx context.Context, in music.Input, stage, proxy string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(750 * time.Millisecond):
		}
		if _, err := os.Stat(statePath("music-blocked")); err == nil && proxy != "" {
			return music.BlockedError("The site refused the request (HTTP 403)")
		}
		ext := ".m4a"
		if in.Video {
			ext = ".mp4"
		}
		names := []string{"clip"}
		if music.IsAlbum(in.URL) {
			names = []string{"001", "002"}
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(stage, name+ext), []byte("Development media fixture"), 0600); err != nil {
				return err
			}
		}
		return nil
	}
	go worker.Run(context.Background())
	handler := worker.Handler()
	mux.HandleFunc("GET /v1/music/{vmid}", func(w http.ResponseWriter, r *http.Request) { v := worker.Status(); v.Sample = true; writeJSON(w, v) })
	mux.HandleFunc("GET /v1/music/{vmid}/events", func(w http.ResponseWriter, r *http.Request) {
		streamChanges(w, r, "music", func() string { return fmt.Sprint(worker.Status()) })
	})
	for _, method := range []string{"POST", "PUT"} {
		path := "/v1/music/{vmid}"
		target := "/jobs"
		if method == "PUT" {
			path += "/pause"
			target = "/pause"
		}
		mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, r *http.Request) {
			clone := r.Clone(r.Context())
			u := *r.URL
			u.Path = target
			clone.URL = &u
			handler.ServeHTTP(w, clone)
		})
	}
	mux.HandleFunc("POST /v1/music/{vmid}/jobs/{id}/without-vpn", func(w http.ResponseWriter, r *http.Request) {
		clone := r.Clone(r.Context())
		clone.URL.Path = "/jobs/" + r.PathValue("id") + "/without-vpn"
		clone.URL.RawPath = ""
		handler.ServeHTTP(w, clone)
	})
	mux.HandleFunc("PUT /v1/workers/{app}/{vmid}/admission", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Until int64 `json:"until"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "invalid lease", 400)
			return
		}
		target := map[string]string{"music": lease, "inbox": inboxLease}[r.PathValue("app")]
		if target != "" {
			data, _ := json.Marshal(in.Until)
			if err := os.WriteFile(target, data, 0600); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		w.WriteHeader(204)
	})
	return nil
}
