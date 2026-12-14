package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"

	"iglo/internal/agent"
	"iglo/internal/apps"
	"iglo/internal/events"
	"iglo/internal/jellyfin"
	"iglo/internal/tlsca"
	"iglo/internal/video"
	"iglo/internal/videosvc"
)

type Video interface {
	Catalogue(context.Context, string, string) (json.RawMessage, error)
	CatalogueArtwork(context.Context, string, string, string, int64) (videosvc.CatalogueImage, error)
	Status(context.Context) (videosvc.Status, error)
	Pairings(context.Context) (videosvc.Items[videosvc.Pairing], error)
	Approve(context.Context, videosvc.ApproveRequest) (videosvc.Approval, error)
	Devices(context.Context) (videosvc.Items[videosvc.Device], error)
	Revoke(context.Context, string) (videosvc.Revocation, error)
	Viewers(context.Context) (videosvc.Items[videosvc.Viewer], error)
	SaveViewer(context.Context, videosvc.Viewer) (videosvc.ViewerResult, error)
	Rescan(context.Context) (videosvc.QueuedScan, error)
	PreviewImport(context.Context, video.ImportInput) (video.ImportPreview, error)
	ApplyImport(context.Context, video.ImportRequest) (video.ImportResult, error)
	Imports(context.Context, int64) (video.ImportHistory, error)
	RollbackImport(context.Context, string) (video.ImportRollback, error)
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
	onInstalled := guests.OnInstalled
	guests.OnInstalled = func(ctx context.Context, app string, status agent.AppInstallStatus) error {
		if app == agent.VideoApp {
			video.ArrChangedAfterInstall(status.VMID)
		}
		if onInstalled != nil {
			return onInstalled(ctx, app, status)
		}
		return nil
	}
	onRemoved := guests.OnRemoved
	guests.OnRemoved = func(ctx context.Context, app, ip string) error {
		var err error
		if onRemoved != nil {
			err = onRemoved(ctx, app, ip)
		}
		switch app {
		case agent.VideoApp:
			err = errors.Join(err, video.VideoRemoved(ctx))
		case agent.MediaStackApp:
			err = errors.Join(err, video.MediaRemoved(ctx))
			s.Events.Publish(events.Video)
		}
		return err
	}
	go video.Run(s.Background)
}

func (s *server) registerVideo(mux *http.ServeMux) {
	s.registerVideoCatalogue(mux)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		mux.Handle(method+" /api/video/arr", s.requireSession(s.videoRoute(s.videoArr)))
	}
	mux.Handle("GET /api/video/status", s.requireSession(s.videoRoute(s.videoStatus)))
	mux.Handle("GET /api/video/pairings", s.requireSession(s.videoRoute(s.videoPairings)))
	mux.Handle("POST /api/video/approve", s.requireSession(s.videoRoute(s.videoApprove)))
	mux.Handle("GET /api/video/devices", s.requireSession(s.videoRoute(s.videoDevices)))
	mux.Handle("DELETE /api/video/devices/{id}", s.requireSession(s.videoRoute(s.videoRevoke)))
	mux.Handle("GET /api/video/viewers", s.requireSession(s.videoRoute(s.videoViewers)))
	mux.Handle("PUT /api/video/viewers", s.requireSession(s.videoRoute(s.videoSaveViewer)))
	mux.Handle("POST /api/video/rescan", s.requireSession(s.videoRoute(s.videoRescan)))
	mux.Handle("GET /api/video/import/users", s.requireSession(s.videoRoute(s.videoImportUsers)))
	mux.Handle("POST /api/video/import/preview", s.requireSession(s.videoRoute(s.videoImportPreview)))
	mux.Handle("POST /api/video/import", s.requireSession(s.videoRoute(s.videoImport)))
	mux.Handle("GET /api/video/import", s.requireSession(s.videoRoute(s.videoImports)))
	mux.Handle("DELETE /api/video/import/{id}", s.requireSession(s.videoRoute(s.videoImportRollback)))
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
	return readVideoLimit(w, r, input, 16<<10)
}

func readVideoLimit(w http.ResponseWriter, r *http.Request, input any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(input)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			return true
		}
	}
	var tooLarge *http.MaxBytesError
	if limit == video.ImportMaxBytes && errors.As(err, &tooLarge) {
		writeVideo(w, 0, nil, &videosvc.Error{Status: 413, Code: "import_too_large", Message: "This Jellyfin import exceeds the batch limit."})
		return false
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

type jellyfinImporter interface {
	ImportUsers(context.Context) ([]jellyfin.ImportUser, error)
	ImportEntries(context.Context, string) ([]video.ImportEntry, error)
}

func jellyfinImportError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jellyfin.ErrNotConfigured):
		return &videosvc.Error{Status: 409, Code: "jellyfin_not_connected", Message: "Connect Jellyfin before importing progress."}
	case errors.Is(err, jellyfin.ErrImportTooLarge):
		return &videosvc.Error{Status: 413, Code: "import_too_large", Message: "This Jellyfin import exceeds the batch limit."}
	default:
		return &videosvc.Error{Status: 502, Code: "jellyfin_unavailable", Message: "Jellyfin could not return progress. Check the Jellyfin connection."}
	}
}

func (s *server) videoImportUsers(w http.ResponseWriter, r *http.Request) {
	source, ok := s.Jellyfin.(jellyfinImporter)
	if !ok {
		writeVideo(w, 0, nil, jellyfinImportError(jellyfin.ErrNotConfigured))
		return
	}
	users, err := source.ImportUsers(r.Context())
	writeVideo(w, http.StatusOK, videosvc.Items[jellyfin.ImportUser]{Items: users}, jellyfinImportError(err))
}

func (s *server) videoImportPreview(w http.ResponseWriter, r *http.Request) {
	var input struct {
		UserID   string `json:"user_id"`
		ViewerID string `json:"viewer_id"`
	}
	if !readVideo(w, r, &input) {
		return
	}
	if !video.ValidImportID(input.UserID) || !video.ValidImportID(input.ViewerID) {
		writeVideo(w, 0, nil, &videosvc.Error{Status: 400, Code: "invalid_request", Message: "Choose a Jellyfin user and a Video viewer."})
		return
	}
	source, ok := s.Jellyfin.(jellyfinImporter)
	if !ok {
		writeVideo(w, 0, nil, jellyfinImportError(jellyfin.ErrNotConfigured))
		return
	}
	entries, err := source.ImportEntries(r.Context(), input.UserID)
	if err != nil {
		writeVideo(w, 0, nil, jellyfinImportError(err))
		return
	}
	result, err := s.Video.PreviewImport(r.Context(), video.ImportInput{ViewerID: input.ViewerID, Entries: entries})
	writeVideo(w, http.StatusOK, struct {
		Entries []video.ImportEntry `json:"entries"`
		video.ImportPreview
	}{entries, result}, err)
}

func (s *server) videoImport(w http.ResponseWriter, r *http.Request) {
	var input video.ImportRequest
	if readVideoLimit(w, r, &input, video.ImportMaxBytes) {
		result, err := s.Video.ApplyImport(r.Context(), input)
		writeVideo(w, http.StatusOK, result, err)
	}
}

func (s *server) videoImports(w http.ResponseWriter, r *http.Request) {
	var before int64
	if value := r.URL.Query().Get("before"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			writeVideo(w, 0, nil, &videosvc.Error{Status: 400, Code: "invalid_request", Message: "Check the import history page."})
			return
		}
		before = n
	}
	result, err := s.Video.Imports(r.Context(), before)
	writeVideo(w, http.StatusOK, result, err)
}

func (s *server) videoImportRollback(w http.ResponseWriter, r *http.Request) {
	result, err := s.Video.RollbackImport(r.Context(), r.PathValue("id"))
	writeVideo(w, http.StatusOK, result, err)
}
