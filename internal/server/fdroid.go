package server

import (
	"context"
	"net/http"

	"iglo/internal/agent"
)

func (s *server) fdroidRepository(w http.ResponseWriter, r *http.Request) {
	apps, ok := s.Apps.(interface {
		FDroidRepository(context.Context) (agent.FDroidRepository, error)
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "F-Droid repository details are unavailable")
		return
	}
	repository, err := apps.FDroidRepository(r.Context())
	if err != nil {
		s.writeAppsResult(w, err, 0)
		return
	}
	writeJSON(w, http.StatusOK, repository)
}
