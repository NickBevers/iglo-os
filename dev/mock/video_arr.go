package main

import (
	"encoding/json"
	"net/http"
	"os"

	"iglo/internal/agent"
)

func (f *fakeVideo) arrConnection(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("vmid") != "220" || !videoSwitch("video-installed") || videoSwitch("video-stopped") {
		http.Error(w, "the Video guest is unavailable", http.StatusServiceUnavailable)
		return
	}
	var request agent.VideoArrRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&request) != nil {
		http.Error(w, "invalid Video notification request", http.StatusBadRequest)
		return
	}
	if videoSwitch("video-arr-old-video") {
		writeMockVideo(w, http.StatusConflict, map[string]string{"code": agent.ErrVideoNeedsUpdate.Error()})
		return
	}
	if request.Action != agent.VideoArrSync && videoSwitch("video-arr-old-media") {
		writeMockVideo(w, http.StatusConflict, map[string]string{"code": agent.ErrMediaNeedsUpdate.Error()})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.MediaVMID != f.arrArtworkVMID {
		f.arrArtworkVMID, f.arrArtwork = request.MediaVMID, ""
	}
	switch request.Action {
	case agent.VideoArrSync:
		if f.arrVMID == request.MediaVMID {
			f.arrIP = request.MediaAddress
		} else {
			f.arrVMID, f.arrIP = 0, ""
		}
	case agent.VideoArrConnect:
		if request.MediaVMID != 130 || request.MediaAddress == "" || !videoSwitch("media-installed") || videoSwitch("video-arr-fail") {
			http.Error(w, "could not configure the notifications", http.StatusBadGateway)
			return
		}
		f.arrVMID, f.arrIP = request.MediaVMID, request.MediaAddress
		if request.EnableArtwork {
			f.arrArtwork = agent.VideoArrArtworkOn
			if videoSwitch("video-arr-artwork-fail") {
				f.arrArtwork = agent.VideoArrArtworkAttention
			}
		}
	case agent.VideoArrDisconnect:
		f.arrVMID, f.arrIP = 0, ""
	default:
		http.Error(w, "invalid Video notification request", http.StatusBadRequest)
		return
	}
	writeJSON(w, agent.VideoArrState{Connected: f.arrIP != "", SourceVMID: f.arrVMID, ArtworkMetadata: f.arrArtwork})
}

func (f *fakeVideo) removeArrConnection(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("vmid") != "130" || !videoSwitch("media-installed") {
		http.Error(w, "the media stack guest is unavailable", http.StatusServiceUnavailable)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.arrVMID, f.arrIP = 0, ""
	if err := os.WriteFile(statePath("video-arr-removed"), nil, 0600); err != nil {
		http.Error(w, "could not record the mock removal", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
