package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/NickBevers/iglo-remote/encode"
	"github.com/NickBevers/iglo-remote/importer"
	"github.com/NickBevers/iglo-remote/shrink"

	"iglo/internal/agent"
	"iglo/internal/stacks/arr"
)

const mockShrinkAdmissionDelay = 3 * time.Second

// Hold briefly so the admission state can be seen before simulated work runs.
const mockHDRMarker = "iglo-mock-hdr10"

func mockShrinkAdmission(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lease, err := filepath.Abs(filepath.Join(dir, "admit-until"))
	if err != nil {
		return err
	}
	if err = os.WriteFile(lease, []byte("0"), 0600); err != nil {
		return err
	}
	time.AfterFunc(mockShrinkAdmissionDelay, func() {
		if err := os.WriteFile(lease, []byte("-1"), 0600); err != nil {
			slog.Warn("mock shrink admission", "error", err)
		}
	})
	return nil
}

// These sparse files and probes simulate the pipeline. They contain no video.
func addShrinkRoutes(mux *http.ServeMux, in *importer.Service) (*shrink.Service, error) {
	root, err := filepath.Abs(statePath("shrink-videos"))
	if err != nil {
		return nil, err
	}
	for _, kind := range shrink.LibraryFolders {
		if err = os.MkdirAll(filepath.Join(root, kind), 0700); err != nil {
			return nil, err
		}
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	samples := map[string]int64{"anime/Sample show (2026)/Season 01/episode.mkv": 400000000}
	for _, kind := range shrink.LibraryFolders {
		for _, name := range []string{"Ready title/Season 01/episode.mkv", "Already small/episode.mkv", "HDR title/hdr.mkv", "Dolby Vision title/dv.mkv", "Dolby Vision 8.1 title/dv81.mkv", "4K title/uhd.mkv", "Camera video/video.mp4", "Not smaller/episode.mkv"} {
			size := int64(400000000)
			if strings.HasPrefix(name, "Already small/") {
				size = 310000000
			}
			samples[kind+"/"+name] = size
		}
	}
	samples["anime/Size scored title/Season 01/episode.mkv"] = 400000000
	// Large enough for the automatic pass, which needs a 60 percent saving.
	samples["anime/Big show (2026)/Season 01/episode.mkv"] = 2000000000
	// A film whose 4K result fits within its size, so it can be upscaled.
	samples["anime-movies/Film to upscale (1988)/film.mkv"] = 2000000000
	for name, size := range samples {
		sample := filepath.Join(root, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(sample), 0700); err != nil {
			return nil, err
		}
		if _, err = os.Stat(sample); os.IsNotExist(err) {
			f, e := os.Create(sample)
			if e != nil {
				return nil, e
			}
			err = f.Truncate(size)
			f.Close()
			if err != nil {
				return nil, err
			}
			old := time.Now().Add(-time.Hour)
			if err = os.Chtimes(sample, old, old); err != nil {
				return nil, err
			}
		}
	}
	s, err := shrink.New(statePath("shrink-worker"), root)
	if err != nil {
		return nil, err
	}
	s.AdmissionDir = in.AdmissionDir
	if err = mockShrinkAdmission(s.AdmissionDir); err != nil {
		return nil, err
	}
	s.MountOK = func() bool { return true }
	s.Inspect = func(_ context.Context, f *os.File) (shrink.Probe, error) {
		info, err := f.Stat()
		if err != nil {
			return shrink.Probe{}, err
		}
		p := shrink.Probe{}
		p.Format.Duration = "1440"
		codec, pixel := "h264", "yuv420p"
		if info.Size() < 400000000 {
			codec, pixel = "hevc", "yuv420p10le"
		}
		video := shrink.Stream{Index: 0, Type: "video", Duration: "1440", Codec: codec, Width: 1920, Height: 1080, Pixel: pixel}
		// The fake encoder marks the result of an HDR source, so its HDR
		// metadata passes verification like a real encode.
		marker := make([]byte, len(mockHDRMarker))
		f.ReadAt(marker, 0)
		uhd := make([]byte, len(mockUHDMarker))
		f.ReadAt(uhd, 0)
		upscale := make([]byte, len(mockUpscaleMarker))
		f.ReadAt(upscale, 0)
		if string(upscale) == mockUpscaleMarker {
			p.Format.Tags = map[string]string{encode.ProfileTag: encode.Upscale}
		}
		if strings.Contains(f.Name(), "uhd.mkv") || string(uhd) == mockUHDMarker {
			video.Width, video.Height = 3840, 2160
		}
		dv81 := strings.Contains(f.Name(), "dv81.mkv")
		if strings.Contains(f.Name(), "hdr.mkv") || strings.Contains(f.Name(), "dv.mkv") || dv81 || string(marker) == mockHDRMarker {
			video.Transfer, video.Primaries, video.Space = "smpte2084", "bt2020", "bt2020nc"
			video.SideData = []shrink.SideData{{Type: "Content light level metadata", MaxContent: 1000, MaxAverage: 400}}
			p.FramesChecked = true
		}
		// dv.mkv has a Dolby Vision profile without an HDR10 picture, so it
		// stays skipped. dv81.mkv is profile 8.1 with HDR10+, like a 4K
		// remux: it shrinks when the user lets those layers go.
		if strings.Contains(f.Name(), "dv.mkv") {
			video.SideData = append(video.SideData, shrink.SideData{Type: "DOVI configuration record", DVProfile: 5})
		}
		if dv81 {
			video.SideData = append(video.SideData, shrink.SideData{Type: "DOVI configuration record", DVProfile: 8, DVCompat: 1})
			p.HDR10Plus = true
		}
		p.Streams = []shrink.Stream{video, {Index: 1, Type: "audio", Codec: "aac", Channels: 2, Tags: map[string]string{"language": "jpn"}}}
		return p, nil
	}
	s.Encode = func(ctx context.Context, source *os.File, out string, _ shrink.Probe, _, _ string, progress func(float64)) error {
		for i := 1; i <= 4; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				progress(float64(i) / 4)
			}
		}
		f, err := os.Create(out)
		if err != nil {
			return err
		}
		defer f.Close()
		if strings.Contains(source.Name(), "Not smaller/") {
			return f.Truncate(380000000)
		}
		if strings.Contains(source.Name(), "hdr.mkv") || strings.Contains(source.Name(), "dv81.mkv") {
			if _, err := f.WriteString(mockHDRMarker); err != nil {
				return err
			}
		}
		// A 4K job sent to the local GPU with Run on Elite Mini.
		if strings.Contains(source.Name(), "uhd.mkv") {
			if _, err := f.WriteString(mockUHDMarker); err != nil {
				return err
			}
		}
		return f.Truncate(40000000)
	}
	h := s.Handler()
	fake := newFakeEncoder(s)
	mux.HandleFunc("POST /v1/inbox/{vmid}/remote/pairing", fake.pairingRoute)
	for _, route := range []struct{ method, target string }{{"GET", "/library"}, {"POST", "/library/scan"}, {"GET", "/shrink"}, {"POST", "/shrink"}, {"PUT", "/shrink/settings"}, {"POST", "/shrink/clear"}, {"POST", "/shrink/cancel/{id}"}, {"POST", "/shrink/rescanned/{id}"}, {"POST", "/shrink/upscale-backfill/prepare"}, {"POST", "/shrink/upscale-backfill"}, {"POST", "/shrink/local/{id}"}, {"DELETE", "/remote"}} {
		mux.HandleFunc(route.method+" /v1/inbox/{vmid}"+route.target, func(w http.ResponseWriter, r *http.Request) {
			clone := r.Clone(r.Context())
			u := *r.URL
			u.Path = strings.ReplaceAll(route.target, "{id}", r.PathValue("id"))
			clone.URL = &u
			h.ServeHTTP(w, clone)
		})
	}
	for _, command := range []string{"shrink-check", "rescan", "protect-upscale"} {
		mux.HandleFunc("POST /v1/apps/media/"+command, func(w http.ResponseWriter, r *http.Request) {
			var request agent.MediaLibraryRequest
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&request) != nil || request.VMID < 100 || request.VMID > 999999999 || arr.ValidateLibraryPaths(request.Paths) != nil {
				http.Error(w, "invalid library request", 400)
				return
			}
			if command == "protect-upscale" && arr.ValidateUpscalePaths(request.Paths) != nil {
				http.Error(w, "invalid upscale paths", 400)
				return
			}
			if command == "shrink-check" {
				if _, err := os.Stat(statePath("shrink-check-error")); err == nil {
					http.Error(w, "simulated shrink check failure", 502)
					return
				}
			}
			checks := []arr.ShrinkCheckResult{}
			rescans := []arr.RescanResult{}
			seen := map[string]int{}
			for _, p := range request.Paths {
				parts := strings.Split(p, "/")
				title := strings.Join(parts[:2], "/")
				if i, ok := seen[title]; ok {
					checks[i].Paths = append(checks[i].Paths, p)
					continue
				}
				seen[title] = len(checks)
				check := arr.ShrinkCheckResult{Path: title, Paths: []string{p}, Title: parts[1], State: "ok-unmanaged", Reason: "not managed by Sonarr or Radarr"}
				if title == "anime/Sample show (2026)" {
					check.State = "ok"
					check.Reason = ""
					check.App = "sonarr"
					check.ID = 1
					check.ProfileID = 1
					if _, err := os.Stat(statePath("shrink-size-format")); err == nil {
						check.State = "refused"
						check.Reason = "quality profile scores a custom format with SizeSpecification: Sample size"
					}
					rescans = append(rescans, arr.RescanResult{App: "sonarr", ID: 1, Path: title})
				}
				switch title {
				case "anime-movies/Film to upscale (1988)", "anime-movies/My Neighbor Totoro (1988) [tmdbid-8392]",
					"anime-movies/Spirited Away (2001) [tmdbid-129]":
					check.State, check.Reason, check.App = "ok", "", "radarr"
					check.ProfileID = 1
					check.ID = 3
					if title == "anime-movies/My Neighbor Totoro (1988) [tmdbid-8392]" {
						check.ID = 8392
					} else if title == "anime-movies/Spirited Away (2001) [tmdbid-129]" {
						check.ID = 129
					}
					rescans = append(rescans, arr.RescanResult{App: "radarr", ID: check.ID, Path: title})
				}
				if title == "anime/Size scored title" {
					check.State = "refused"
					check.App = "sonarr"
					check.ID = 2
					check.ProfileID = 2
					check.Reason = "quality profile scores a size custom format"
				}
				checks = append(checks, check)
			}
			switch command {
			case "shrink-check":
				writeJSON(w, checks)
			case "protect-upscale":
				slog.Info("mock media protect upscale", "paths", request.Paths)
				results := make([]arr.UpscaleProtectionResult, 0, len(checks))
				for _, check := range checks {
					results = append(results, arr.UpscaleProtectionResult{App: check.App, ID: check.ID, Path: check.Path, Paths: check.Paths})
				}
				writeJSON(w, results)
			case "rescan":
				slog.Info("mock media rescan", "paths", request.Paths)
				writeJSON(w, rescans)
			}
		})
	}
	return s, nil
}

// mockShrinkChanged mirrors the worker's state notifications. Progress can
// notify once per 30 seconds. Final states, pause and acknowledgement are
// immediate, even when the last progress notification was just sent.
func mockShrinkChanged(before, after shrink.View, elapsed time.Duration) bool {
	if reflect.DeepEqual(before, after) {
		return false
	}
	before.Jobs = append([]shrink.Job{}, before.Jobs...)
	after.Jobs = append([]shrink.Job{}, after.Jobs...)
	for i := range before.Jobs {
		before.Jobs[i].Progress = 0
	}
	for i := range after.Jobs {
		after.Jobs[i].Progress = 0
	}
	return !reflect.DeepEqual(before, after) || elapsed >= 30*time.Second
}
func streamInboxChanges(w http.ResponseWriter, r *http.Request, in *importer.Service, s *shrink.Service) {
	snapshot := func() map[string]string {
		a, _ := json.Marshal(in.Status())
		b, _ := json.Marshal(s.Library())
		return map[string]string{"inbox": string(a), "library": string(b)}
	}
	last := snapshot()
	lastShrink := s.Status()
	lastSent := time.Now()
	w.Header().Set("Content-Type", "text/event-stream")
	controller := http.NewResponseController(w)
	fmt.Fprint(w, ": open\n\n")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for controller.Flush() == nil {
		select {
		case <-r.Context().Done():
			return
		case now := <-ticker.C:
			current := snapshot()
			for _, name := range []string{"inbox", "library"} {
				if last[name] != current[name] {
					fmt.Fprintf(w, "data: %s\n\n", name)
				}
			}
			currentShrink := s.Status()
			if mockShrinkChanged(lastShrink, currentShrink, now.Sub(lastSent)) {
				fmt.Fprint(w, "data: shrink\n\n")
				lastShrink = currentShrink
				lastSent = now
			}
			last = current
			fmt.Fprint(w, ": keep-alive\n\n")
		}
	}
}
