package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/NickBevers/iglo-music/downloader"

	"iglo/internal/agent"
)

type musicApps interface {
	MusicJobs(context.Context) (downloader.View, error)
	SubmitMusic(context.Context, downloader.Input) (downloader.Job, error)
	PauseMusic(context.Context, bool) error
}

func (s *server) musicLibraryToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := s.Apps.(interface {
		MusicLibraryToken(context.Context) (string, error)
	})
	if !ok {
		writeError(w, 503, "Update Iglo-OS to show the library token.")
		return
	}
	token, err := a.MusicLibraryToken(r.Context())
	if err != nil || token == "" {
		writeError(w, 503, "Could not read the library token. Check that Music is up to date and running.")
		return
	}
	writeJSON(w, 200, map[string]string{"token": token})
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
		var in downloader.Input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			writeError(w, 400, "invalid request")
			return
		}
		if _, err := downloader.Canonical(in.URL); err != nil {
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
	if !downloader.ValidJobID(id) {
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
	if errors.Is(err, downloader.ErrApproval) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.writeAppsResult(w, err, http.StatusNoContent)
}

func (s *server) submitMusicBatch(w http.ResponseWriter, r *http.Request) {
	var batch downloader.Batch
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, downloader.MaxBatchBytes)).Decode(&batch) != nil || !batch.Valid() {
		writeError(w, http.StatusBadRequest, "Give 1 to 50 links")
		return
	}
	a, ok := s.Apps.(interface {
		SubmitMusicBatch(context.Context, downloader.Batch) ([]downloader.BatchResult, error)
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
	var action downloader.Action
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&action) != nil || !action.Valid() {
		writeError(w, http.StatusBadRequest, "Invalid queue action")
		return
	}
	a, ok := s.Apps.(interface {
		ActOnMusic(context.Context, downloader.Action) (downloader.ActionResult, error)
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

// musicAccount saves or forgets the YouTube account of the Music worker. The
// cookies go to the agent and are never sent back.
func (s *server) musicAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := s.Apps.(interface {
		SaveMusicAccount(context.Context, []byte) (agent.MusicAccountResult, error)
		ForgetMusicAccount(context.Context) (agent.MusicAccountResult, error)
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Update Iglo-OS to sign in to YouTube.")
		return
	}
	var result agent.MusicAccountResult
	var err error
	if r.Method == http.MethodDelete {
		result, err = a.ForgetMusicAccount(r.Context())
	} else {
		var in struct {
			Cookies string `json:"cookies"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*agent.MaxMusicAccountBytes)).Decode(&in) != nil {
			writeError(w, http.StatusBadRequest, "Paste a cookies.txt export of up to 256 KiB.")
			return
		}
		var cookies []byte
		if cookies, err = agent.CleanYouTubeCookies([]byte(in.Cookies)); err == nil {
			result, err = a.SaveMusicAccount(r.Context(), cookies)
		}
	}
	var invalid agent.ErrMusicAccount
	if errors.As(err, &invalid) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.writeAppsResult(w, err, 0)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
