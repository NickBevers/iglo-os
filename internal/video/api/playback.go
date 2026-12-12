package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/store"
)

const deviceSessionLimit = 4

type retained struct {
	file      *os.File
	info      os.FileInfo
	deviceID  string
	itemID    string
	libraryID string
	revision  string
	mime      string
	subtitles map[string]struct{}
	closed    atomic.Bool
	streams   map[*http.ResponseController]net.Conn
}

func (s *Server) release(id string) {
	if media := s.sessions[id]; media != nil {
		delete(s.sessions, id)
		media.closed.Store(true)
		now := time.Now()
		for controller, conn := range media.streams {
			_ = controller.SetWriteDeadline(now)
			if conn != nil {
				_ = conn.Close()
			}
		}
		_ = media.file.Close()
	}
}

// Recover closes sessions from the prior process. Their handles were lost.
func (s *Server) Recover(ctx context.Context) error {
	sessions, err := s.catalogue.openSessions(ctx)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if err := s.store.CloseSession(ctx, session.scope, session.id, false); err != nil && !errors.Is(err, video.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (s *Server) prune(ctx context.Context, now time.Time) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	if err := s.store.PrunePlayback(ctx, now); err == nil && len(s.sessions) > 0 {
		open, err := s.catalogue.openSessions(ctx)
		if err == nil {
			active := make(map[string]bool, len(open))
			for _, session := range open {
				active[session.id] = true
			}
			for id := range s.sessions {
				if !active[id] {
					s.release(id)
				}
			}
		}
	}
	_ = s.store.PrunePairings(ctx, now.Add(-time.Hour))
}

func (s *Server) playback(r *request) error {
	if err := readBody(r, &struct{}{}); err != nil {
		return err
	}
	// Opening a file can block on the share. Recheck auth at admission, when
	// revocation and progress writes are serialized with handle registration.
	p, err := s.store.PreparePlayback(r.Context(), r.scope, r.itemID)
	if err != nil {
		return err
	}
	var streamURL, sessionID any
	if p.File != nil {
		if err := s.retain(r, p); err != nil {
			return err
		}
		sessionID, streamURL = p.SessionID, prefix+"/streams/"+p.SessionID
	} else if err := s.discardUnstarted(r); err != nil {
		return err
	}
	r.json(http.StatusOK, map[string]any{
		"item_id": p.ItemID, "play_session_id": sessionID, "stream_url": streamURL,
		"media_revision": p.MediaRevision, "source_start_ms": p.SourceStartMS, "source_end_ms": p.SourceEndMS,
		"media":    mediaResponse(p.Media, p.VideoDisplay, p.SessionID),
		"playable": map[string]any{"ok": p.File != nil, "reason": optionalString(p.UnsupportedReason)},
	})
	return nil
}

func (s *Server) retain(r *request, p store.Playback) error {
	info, statErr := p.File.Stat()
	s.mutation.Lock()
	defer s.mutation.Unlock()
	originalScope := r.scope
	retainedFile := false
	defer func() {
		if !retainedFile {
			_ = p.File.Close()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
			defer cancel()
			_ = s.store.CloseSession(ctx, originalScope, p.SessionID, statErr != nil)
		}
	}()
	if err := s.authorize(r); err != nil {
		return err
	}
	if statErr != nil {
		return video.ErrMediaChanged
	}
	session, err := s.store.Session(r.Context(), r.scope, p.SessionID)
	if err != nil {
		return err
	}
	if s.closed {
		return video.ErrSessionClosed
	}
	if err := s.trimDevicePlayback(r, deviceSessionLimit-1); err != nil {
		return err
	}
	if len(s.sessions) >= 256 {
		r.retryAfter = 10
		return video.ErrRateLimited
	}
	media := &retained{
		file: p.File, info: info, deviceID: r.scope.DeviceID, itemID: p.ItemID,
		libraryID: session.LibraryID, revision: p.MediaRevision, mime: videoMIME(p.Media.Container),
		subtitles: make(map[string]struct{}), streams: make(map[*http.ResponseController]net.Conn),
	}
	for _, track := range p.Media.SubtitleTracks {
		if track.Source == "external" && track.ID != "" {
			media.subtitles[track.ID] = struct{}{}
		}
	}
	s.sessions[p.SessionID] = media
	retainedFile = true
	return nil
}

func (s *Server) discardUnstarted(r *request) error {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	if err := s.authorize(r); err != nil {
		return err
	}
	return s.trimDevicePlayback(r, deviceSessionLimit)
}

func (s *Server) trimDevicePlayback(r *request, keepStarted int) error {
	var deviceSessions []string
	for id, media := range s.sessions {
		if media.deviceID == r.scope.DeviceID {
			deviceSessions = append(deviceSessions, id)
		}
	}
	if len(deviceSessions) > 0 {
		closed, err := s.store.TrimDevicePlayback(r.Context(), r.scope, deviceSessions, keepStarted)
		if err != nil {
			return err
		}
		for _, id := range closed {
			s.release(id)
		}
	}
	return nil
}

func mediaResponse(m *video.Media, display meta.VideoDisplay, sessionID string) any {
	if m == nil {
		return nil
	}
	var info any
	if m.Video != nil {
		v := m.Video
		var depth any
		if v.BitDepth > 0 {
			depth = v.BitDepth
		}
		info = struct {
			Codec     any `json:"codec"`
			Profile   any `json:"profile"`
			BitDepth  any `json:"bit_depth"`
			HDRFormat any `json:"hdr_format"`
			meta.VideoDisplay
		}{
			Codec: optionalString(v.Codec), Profile: optionalString(v.Profile),
			BitDepth: depth, HDRFormat: optionalString(v.HDRFormat), VideoDisplay: display,
		}
	}
	audio := make([]map[string]any, 0, len(m.AudioTracks))
	for _, track := range m.AudioTracks {
		row := trackFields(track)
		var channels any
		if track.Channels > 0 {
			channels = track.Channels
		}
		row["codec"], row["channels"] = optionalString(track.Codec), channels
		audio = append(audio, row)
	}
	subs := make([]map[string]any, 0, len(m.SubtitleTracks))
	for _, track := range m.SubtitleTracks {
		row := trackFields(track)
		row["source"], row["format"], row["forced"], row["url"] = track.Source, optionalString(track.Format), track.Forced, nil
		if track.Source == "external" && sessionID != "" && track.ID != "" {
			row["url"] = prefix + "/subtitles/" + sessionID + "." + track.ID
		}
		subs = append(subs, row)
	}
	return map[string]any{
		"container": optionalString(m.Container), "duration_ms": m.DurationMS, "video": info,
		"audio_tracks": audio, "subtitle_tracks": subs,
	}
}

func trackFields(track video.Track) map[string]any {
	row := map[string]any{
		"index": track.Index, "language": optionalString(track.Language),
		"title": optionalString(track.Title), "default": track.Default,
	}
	if track.EmbeddedOrder != nil {
		row["embedded_order"] = *track.EmbeddedOrder
	}
	return row
}

func optionalString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Server) mediaSession(r *request, id string) (*retained, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	if err := s.authorize(r); err != nil {
		return nil, err
	}
	media := s.sessions[id]
	session, err := s.store.Session(r.Context(), r.scope, id)
	if err != nil {
		if media != nil && media.deviceID == r.scope.DeviceID &&
			(errors.Is(err, video.ErrSessionClosed) || errors.Is(err, video.ErrMediaChanged) ||
				errors.Is(err, video.ErrNotFound) && !slices.Contains(r.scope.LibraryIDs, media.libraryID)) {
			s.release(id)
		}
		return nil, err
	}
	r.itemID = session.ItemID
	if media == nil {
		_ = s.store.CloseSession(r.Context(), r.scope, id, false)
		return nil, video.ErrSessionClosed
	}
	if media.deviceID != r.scope.DeviceID || media.revision != session.MediaRevision {
		return nil, video.ErrNotFound
	}
	return media, nil
}

func (s *Server) mediaChanged(r *request, id string, media *retained) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	if s.sessions[id] != media {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	_ = s.store.CloseSession(ctx, r.scope, id, true)
	s.release(id)
}

func (s *Server) progress(r *request) error {
	var body struct {
		SessionID  string  `json:"play_session_id"`
		EventID    string  `json:"event_id"`
		Sequence   int64   `json:"sequence"`
		Type       string  `json:"type"`
		PositionMS *int64  `json:"position_ms"`
		Paused     *bool   `json:"paused"`
		Outcome    *string `json:"outcome"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.PositionMS == nil || body.Paused == nil || (body.Type == "stop") != (body.Outcome != nil) {
		return video.ErrInvalidRequest
	}
	event := store.ProgressEvent{
		SessionID: body.SessionID, EventID: body.EventID, Sequence: body.Sequence,
		Type: body.Type, PositionMS: *body.PositionMS, Paused: *body.Paused,
	}
	if body.Outcome != nil {
		event.Outcome = *body.Outcome
	}
	s.mutation.Lock()
	if err := s.authorize(r); err != nil {
		s.mutation.Unlock()
		return err
	}
	ack, err := s.store.ApplyProgress(r.Context(), r.scope, r.itemID, event)
	if err == nil {
		for _, id := range ack.ClosedSessionIDs {
			s.release(id)
		}
	} else if errors.Is(err, video.ErrSessionClosed) {
		s.release(event.SessionID)
	}
	s.mutation.Unlock()
	if err == nil {
		r.json(200, ack)
	}
	return err
}

func (s *Server) watched(watched bool) handler {
	return func(r *request) error {
		var body struct {
			EventID string `json:"event_id"`
		}
		if err := readBody(r, &body); err != nil {
			return err
		}
		s.mutation.Lock()
		if err := s.authorize(r); err != nil {
			s.mutation.Unlock()
			return err
		}
		ack, err := s.store.MarkWatched(r.Context(), r.scope, r.itemID, body.EventID, watched)
		if err == nil {
			for _, id := range ack.ClosedSessionIDs {
				s.release(id)
			}
		}
		s.mutation.Unlock()
		if err == nil {
			r.json(200, ack)
		}
		return err
	}
}

func videoMIME(container string) string {
	switch container {
	case "matroska":
		return "video/x-matroska"
	case "webm":
		return "video/webm"
	case "mp4":
		return "video/mp4"
	case "mov":
		return "video/quicktime"
	case "mpegts":
		return "video/mp2t"
	case "avi":
		return "video/x-msvideo"
	case "mpeg":
		return "video/mpeg"
	default:
		return "application/octet-stream"
	}
}

func splitSubtitle(id string) (string, string, bool) {
	session, track, ok := strings.Cut(id, ".")
	return session, track, ok && validID(session) && validID(track)
}
