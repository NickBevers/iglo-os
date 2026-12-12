package server

import (
	"context"
	"net/http"

	"iglo/internal/videosvc"
)

type videoArr interface {
	ArrStatus(context.Context) (videosvc.ArrStatus, error)
	SetArr(context.Context, bool) (videosvc.ArrStatus, error)
}

func (s *server) videoArr(w http.ResponseWriter, r *http.Request) {
	arr, ok := s.Video.(videoArr)
	if !ok {
		writeVideo(w, 0, nil, &videosvc.Error{Status: 503, Code: "service_down", Message: "Video notifications are unavailable."})
		return
	}
	if r.Method == http.MethodGet {
		result, err := arr.ArrStatus(r.Context())
		writeVideo(w, http.StatusOK, result, err)
		return
	}
	result, err := arr.SetArr(r.Context(), r.Method == http.MethodPut)
	writeVideo(w, http.StatusOK, result, err)
}
