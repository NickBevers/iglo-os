package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"iglo/internal/video"
)

const (
	webhookLimit = 256 << 10
	webhookBurst = 120
)

// NewArrWebhook serves a single authenticated route on its own listener.
func NewArrWebhook(token string, queue func([]string)) http.Handler {
	configured := token != ""
	digest := sha256.Sum256([]byte(token))
	var limit limiter
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != video.WebhookPath || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if retry := limit.allow("arr", webhookBurst, time.Minute); retry != 0 {
			w.Header().Set("Retry-After", secondsString(retry))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		values := r.Header.Values(video.WebhookHeader)
		provided := sha256.Sum256([]byte(r.Header.Get(video.WebhookHeader)))
		if !configured || len(values) != 1 || subtle.ConstantTimeCompare(digest[:], provided[:]) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		defer r.Body.Close()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookLimit))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		var event struct{ EventType string }
		if err != nil || json.Unmarshal(body, &event) != nil || event.EventType == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch event.EventType {
		case "Download", "Rename", "EpisodeFileDelete", "MovieFileDelete", "SeriesDelete", "MovieDelete":
			var payload arrWebhook
			if json.Unmarshal(body, &payload) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if paths := payload.paths(event.EventType); len(paths) != 0 {
				queue(paths)
			}
		}
		w.WriteHeader(http.StatusOK)
	})
}

// Checked against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on 2026-12-12.
// WebhookBase names both imports and upgrades Download. Series uses path,
// movie uses folderPath, and renamed files carry the previous absolute path.
type arrWebhook struct {
	Series struct{ Path string }
	Movie  struct{ FolderPath string }

	EpisodeFile         arrFile
	MovieFile           arrFile
	EpisodeFiles        []arrFile
	DeletedFiles        json.RawMessage
	RenamedEpisodeFiles []arrFile
	RenamedMovieFiles   []arrFile
}

type arrFile struct {
	Path         string
	PreviousPath string
}

func (p arrWebhook) paths(event string) []string {
	var paths []string
	switch event {
	case "Download":
		var deleted []arrFile
		_ = json.Unmarshal(p.DeletedFiles, &deleted)
		for _, group := range [][]arrFile{{p.EpisodeFile, p.MovieFile}, p.EpisodeFiles, deleted} {
			for _, file := range group {
				paths = appendPath(paths, file.Path)
			}
		}
	case "Rename":
		for _, group := range [][]arrFile{p.RenamedEpisodeFiles, p.RenamedMovieFiles} {
			for _, file := range group {
				paths = appendPath(paths, file.Path)
				paths = appendPath(paths, file.PreviousPath)
			}
		}
	case "EpisodeFileDelete":
		paths = appendPath(paths, p.EpisodeFile.Path)
	case "MovieFileDelete":
		paths = appendPath(paths, p.MovieFile.Path)
	}
	paths = appendPath(paths, p.Series.Path)
	return appendPath(paths, p.Movie.FolderPath)
}

func appendPath(paths []string, value string) []string {
	if value != "" {
		return append(paths, value)
	}
	return paths
}
