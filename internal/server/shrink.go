package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/NickBevers/iglo-remote/shrink"

	"iglo/internal/apps"
)

type shrinkApps interface {
	Library(context.Context) (shrink.Library, error)
	ShrinkJobs(context.Context) (shrink.View, error)
	SubmitShrink(context.Context, shrink.Input) (apps.ShrinkSubmission, error)
	ShrinkCommand(context.Context, string, shrink.Settings) error
	PairShrinkEncoder(context.Context) (apps.EncoderPairing, error)
	UnpairShrinkEncoder(context.Context) error
	RunShrinkLocal(context.Context, string) error
}

func shrinkBody(w http.ResponseWriter, r *http.Request, limit int64, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
}
func (s *server) shrinkWork(w http.ResponseWriter, r *http.Request) {
	a, ok := s.Apps.(shrinkApps)
	if !ok {
		writeError(w, 503, "update Iglo-OS to manage Video tools")
		return
	}
	result := func(err error, code int) {
		if errors.Is(err, shrink.ErrInvalid) {
			writeError(w, 400, err.Error())
			return
		}
		s.writeAppsResult(w, err, code)
	}
	switch r.URL.Path {
	case "/api/inbox/library":
		v, err := a.Library(r.Context())
		if err != nil {
			result(err, 0)
			return
		}
		writeJSON(w, 200, v)
	case "/api/inbox/shrink":
		if r.Method == "GET" {
			v, err := a.ShrinkJobs(r.Context())
			if err != nil {
				result(err, 0)
				return
			}
			writeJSON(w, 200, v)
			return
		}
		var in shrink.Input
		if !shrinkBody(w, r, 512<<10, &in) || apps.ValidateShrinkInput(in) != nil {
			writeError(w, 400, "give up to 100 library .mkv file paths, a supported profile and confirmation to replace originals")
			return
		}
		v, err := a.SubmitShrink(r.Context(), in)
		if err != nil {
			result(err, 0)
			return
		}
		writeJSON(w, 202, v)
	case "/api/inbox/library/scan":
		result(a.ShrinkCommand(r.Context(), "scan", shrink.Settings{}), 202)
	case "/api/inbox/shrink/encoder/pairing":
		v, err := a.PairShrinkEncoder(r.Context())
		if err != nil {
			result(err, 0)
			return
		}
		writeJSON(w, 200, v)
	case "/api/inbox/shrink/encoder":
		result(a.UnpairShrinkEncoder(r.Context()), 204)
	case "/api/inbox/shrink/settings":
		var in shrink.Settings
		if !shrinkBody(w, r, 512, &in) || !shrink.ValidSettings(in) {
			writeError(w, 400, "give paused, or autoAnime as \"\", \"standard\" or \"high\"")
			return
		}
		result(a.ShrinkCommand(r.Context(), "settings", in), 204)
	case "/api/inbox/shrink/clear":
		result(a.ShrinkCommand(r.Context(), "clear", shrink.Settings{}), 204)
	default:
		if r.Pattern == "POST /api/inbox/shrink/local/{id}" {
			result(a.RunShrinkLocal(r.Context(), r.PathValue("id")), 204)
			return
		}
		result(a.ShrinkCommand(r.Context(), "cancel/"+r.PathValue("id"), shrink.Settings{}), 204)
	}
}
