package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

func addMusicRoutes(mux *http.ServeMux) error {
	library := statePath("music-library")
	if err := os.MkdirAll(library, 0700); err != nil {
		return err
	}
	library, _ = filepath.EvalSymlinks(library)
	worker, err := downloader.New(statePath("music-worker"), library)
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
			return "", downloader.ErrNoVPN
		}
		if _, err := os.Stat(statePath("music-vpn-down")); err == nil {
			return "", downloader.ErrVPNDown
		}
		return "mock-proxy", nil
	}
	worker.Execute = func(ctx context.Context, in downloader.Input, stage, proxy string) error {
		if _, err := os.Stat(statePath("music-blocked")); err == nil && proxy != "" {
			return downloader.BlockedError("The site refused the request (HTTP 403)")
		}
		ext := ".m4a"
		if in.Video {
			ext = ".mp4"
		}
		names := []string{"clip"}
		if downloader.IsAlbum(in.URL) {
			names = []string{"001", "002"}
		}
		link, _ := url.Parse(in.URL)
		title := strings.NewReplacer("-", " ", "_", " ").Replace(filepath.Base(link.Path))
		if link.Host == "www.youtube.com" {
			title = "Live at the Harbour"
		}
		for i, name := range names {
			update := downloader.TrackUpdate{Index: i + 1, Count: len(names), Title: title, Artist: "Example Artist"}
			if len(names) > 1 {
				update.Album = title
				update.Track = []string{"First Light", "Balancing Act"}[i]
			}
			downloader.ReportTrack(ctx, update)
			for percent := 20; percent <= 80; percent += 20 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(1500 * time.Millisecond):
				}
				downloader.ReportTrack(ctx, downloader.TrackUpdate{Index: i + 1, Percent: percent})
			}
			if err := os.WriteFile(filepath.Join(stage, name+ext), []byte("Development media fixture"), 0600); err != nil {
				return err
			}
			downloader.ReportTrack(ctx, downloader.TrackUpdate{Index: i + 1, Done: true})
		}
		return nil
	}
	go worker.Run(context.Background())
	handler := worker.Handler()
	mux.HandleFunc("GET /v1/music/{vmid}/library-token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, strings.Repeat("abcd", 16))
	})
	mux.HandleFunc("GET /v1/music/{vmid}", func(w http.ResponseWriter, r *http.Request) { v := worker.Status(); v.Sample = true; writeJSON(w, v) })
	mux.HandleFunc("GET /v1/music/{vmid}/events", func(w http.ResponseWriter, r *http.Request) {
		changed, stop := worker.Watch()
		defer stop()
		w.Header().Set("Content-Type", "text/event-stream")
		controller := http.NewResponseController(w)
		keepAlive := time.NewTicker(25 * time.Second)
		defer keepAlive.Stop()
		fmt.Fprint(w, ": open\n\n")
		for controller.Flush() == nil {
			select {
			case <-r.Context().Done():
				return
			case <-keepAlive.C:
				fmt.Fprint(w, ": keep-alive\n\n")
			case <-changed:
				fmt.Fprint(w, "data: music\n\n")
			}
		}
	})
	for _, route := range []struct{ method, path, target string }{
		{"POST", "", "/jobs"},
		{"PUT", "/pause", "/pause"},
		{"POST", "/jobs/batch", "/jobs/batch"},
		{"POST", "/jobs/action", "/jobs/action"},
	} {
		mux.HandleFunc(route.method+" /v1/music/{vmid}"+route.path, func(w http.ResponseWriter, r *http.Request) {
			clone := r.Clone(r.Context())
			clone.URL.Path = route.target
			clone.URL.RawPath = ""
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
