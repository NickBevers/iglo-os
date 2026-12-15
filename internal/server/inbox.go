package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/NickBevers/iglo-remote/importer"
)

type inboxApps interface {
	InboxJobs(context.Context) (importer.View, error)
	SubmitInbox(context.Context, importer.Input) (importer.Job, error)
	InboxCommand(context.Context, string, importer.Settings) error
}

func (s *server) inboxWork(w http.ResponseWriter, r *http.Request) {
	a, ok := s.Apps.(inboxApps)
	if !ok {
		writeError(w, 503, "update Iglo-OS to manage Video tools")
		return
	}
	result := func(err error, code int) {
		if errors.Is(err, importer.ErrInvalid) {
			writeError(w, 400, err.Error())
			return
		}
		s.writeAppsResult(w, err, code)
	}
	if r.Method == "GET" {
		v, err := a.InboxJobs(r.Context())
		if err != nil {
			result(err, 0)
			return
		}
		writeJSON(w, 200, v)
		return
	}
	switch r.URL.Path {
	case "/api/inbox":
		var in importer.Input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil || importer.Validate(in) != nil {
			writeError(w, 400, "give a video path inside Inbox and a supported profile")
			return
		}
		j, err := a.SubmitInbox(r.Context(), in)
		if err != nil {
			result(err, 0)
			return
		}
		writeJSON(w, 202, j)
	case "/api/inbox/settings":
		var in importer.Settings
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&in) != nil {
			writeError(w, 400, "invalid settings")
			return
		}
		result(a.InboxCommand(r.Context(), "settings", in), 204)
	case "/api/inbox/scan":
		result(a.InboxCommand(r.Context(), "scan", importer.Settings{}), 202)
	default:
		result(a.InboxCommand(r.Context(), "retry/"+r.PathValue("id"), importer.Settings{}), 202)
	}
}
