package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"iglo/internal/music"
)

type musicApps interface {
	MusicJobs(context.Context) (music.View, error)
	SubmitMusic(context.Context, music.Input) (music.Job, error)
	PauseMusic(context.Context, bool) error
}

func (s *server) musicJobs(w http.ResponseWriter, r *http.Request) {
	a, ok := s.Apps.(musicApps)
	if !ok {
		writeError(w, 503, "update Iglo-OS to manage music work")
		return
	}
	if r.Method == http.MethodGet {
		v, err := a.MusicJobs(r.Context())
		if err != nil {
			s.writeAppsResult(w, err, 0)
			return
		}
		writeJSON(w, 200, v)
		return
	}
	if r.Method == http.MethodPost {
		var in music.Input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			writeError(w, 400, "invalid request")
			return
		}
		if _, err := music.Canonical(in.URL); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		j, err := a.SubmitMusic(r.Context(), in)
		if err != nil {
			s.writeAppsResult(w, err, 0)
			return
		}
		writeJSON(w, 202, j)
		return
	}
	var in struct {
		Paused *bool `json:"paused"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&in) != nil || in.Paused == nil {
		writeError(w, 400, "give paused true or false")
		return
	}
	s.writeAppsResult(w, a.PauseMusic(r.Context(), *in.Paused), 204)
}

func (s *server) approveMusic(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !music.ValidJobID(id) {
		writeError(w, http.StatusBadRequest, "invalid job ID")
		return
	}
	a, ok := s.Apps.(interface {
		ApproveMusic(context.Context, string) error
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "update Iglo-OS to manage music work")
		return
	}
	err := a.ApproveMusic(r.Context(), id)
	if errors.Is(err, music.ErrApproval) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.writeAppsResult(w, err, http.StatusNoContent)
}

func (s *server) submitMusicBatch(w http.ResponseWriter, r *http.Request) {
	var batch music.Batch
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, music.MaxBatchBytes)).Decode(&batch) != nil || !batch.Valid() {
		writeError(w, http.StatusBadRequest, "Give 1 to 50 links")
		return
	}
	a, ok := s.Apps.(interface {
		SubmitMusicBatch(context.Context, music.Batch) ([]music.BatchResult, error)
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Update Iglo-OS to manage music work")
		return
	}
	results, err := a.SubmitMusicBatch(r.Context(), batch)
	if err != nil {
		s.writeAppsResult(w, err, 0)
		return
	}
	writeJSON(w, http.StatusAccepted, results)
}

func (s *server) actOnMusic(w http.ResponseWriter, r *http.Request) {
	var action music.Action
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&action) != nil || !action.Valid() {
		writeError(w, http.StatusBadRequest, "Invalid queue action")
		return
	}
	a, ok := s.Apps.(interface {
		ActOnMusic(context.Context, music.Action) (music.ActionResult, error)
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Update Iglo-OS to manage music work")
		return
	}
	result, err := a.ActOnMusic(r.Context(), action)
	if err != nil {
		s.writeAppsResult(w, err, 0)
		return
	}
	if result.Error != "" {
		writeError(w, http.StatusConflict, result.Error)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
