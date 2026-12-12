package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"

	"iglo/internal/apps"
	"iglo/internal/events"
	"iglo/internal/tlsca"
	"iglo/internal/videosvc"
)

type Video interface {
	Status(context.Context) (videosvc.Status, error)
	Pairings(context.Context) (videosvc.Items[videosvc.Pairing], error)
	Approve(context.Context, videosvc.ApproveRequest) (videosvc.Approval, error)
	Devices(context.Context) (videosvc.Items[videosvc.Device], error)
	Revoke(context.Context, string) (videosvc.Revocation, error)
	Viewers(context.Context) (videosvc.Items[videosvc.Viewer], error)
	SaveViewer(context.Context, videosvc.Viewer) (videosvc.ViewerResult, error)
	Rescan(context.Context) (videosvc.QueuedScan, error)
}

func (s *server) configureVideo() {
	if s.Video != nil || s.Background == nil || s.DataDir == "" {
		return
	}
	guests, hasApps := s.Apps.(*apps.Service)
	host, hasAgent := s.Agent.(videosvc.Agent)
	if !hasApps || !hasAgent || guests.Hostname == "" {
		return
	}
	authority, err := tlsca.Load(filepath.Join(s.DataDir, "tls"), guests.Hostname)
	if err != nil {
		s.Logger.Error("Could not load the manager CA for Video", "error", err)
		return
	}
	video := videosvc.New(guests, host, authority, guests.Hostname, !s.SecureCookies, func() {
		s.Events.Publish(events.Video)
	}, s.Logger)
	s.Video = video
	guests.VideoChanged = video.LifecycleChanged
	go video.Run(s.Background)
}

func (s *server) registerVideo(mux *http.ServeMux) {
	mux.Handle("GET /api/video/status", s.requireSession(s.videoRoute(s.videoStatus)))
	mux.Handle("GET /api/video/pairings", s.requireSession(s.videoRoute(s.videoPairings)))
	mux.Handle("POST /api/video/approve", s.requireSession(s.videoRoute(s.videoApprove)))
	mux.Handle("GET /api/video/devices", s.requireSession(s.videoRoute(s.videoDevices)))
	mux.Handle("DELETE /api/video/devices/{id}", s.requireSession(s.videoRoute(s.videoRevoke)))
	mux.Handle("GET /api/video/viewers", s.requireSession(s.videoRoute(s.videoViewers)))
	mux.Handle("PUT /api/video/viewers", s.requireSession(s.videoRoute(s.videoSaveViewer)))
	mux.Handle("POST /api/video/rescan", s.requireSession(s.videoRoute(s.videoRescan)))
}

func (s *server) videoRoute(handle http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.Video == nil {
			writeVideo(w, 0, nil, &videosvc.Error{Status: 503, Code: "service_down", Message: "Video management is unavailable. Check the manager CA and logs."})
			return
		}
		handle(w, r)
	}
}

func writeVideo(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		var failure *videosvc.Error
		if !errors.As(err, &failure) {
			failure = &videosvc.Error{Status: 502, Code: "service_down", Message: "Video did not answer. Check the Video guest in Apps."}
		}
		if failure.Retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(failure.Retry))
		}
		writeJSON(w, failure.Status, failure)
		return
	}
	writeJSON(w, status, value)
}

func readVideo(w http.ResponseWriter, r *http.Request, input any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err == nil && decoder.Decode(new(any)) == io.EOF {
		return true
	}
	writeVideo(w, 0, nil, &videosvc.Error{Status: 400, Code: "invalid_request", Message: "Check the Video request fields."})
	return false
}

func (s *server) videoStatus(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Status(r.Context())
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoPairings(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Pairings(r.Context())
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoApprove(w http.ResponseWriter, r *http.Request) {
	var input videosvc.ApproveRequest
	if readVideo(w, r, &input) {
		result, err := s.Video.Approve(r.Context(), input)
		writeVideo(w, http.StatusOK, result, err)
	}
}

func (s *server) videoDevices(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Devices(r.Context())
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoRevoke(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Revoke(r.Context(), r.PathValue("id"))
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoViewers(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Viewers(r.Context())
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoSaveViewer(w http.ResponseWriter, r *http.Request) {
	var input videosvc.Viewer
	if readVideo(w, r, &input) {
		result, err := s.Video.SaveViewer(r.Context(), input)
		writeVideo(w, http.StatusOK, result, err)
	}
}

func (s *server) videoRescan(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.Rescan(r.Context())
	writeVideo(w, http.StatusAccepted, result, err)
}
