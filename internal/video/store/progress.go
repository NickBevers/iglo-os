package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"iglo/internal/video"
)

type ProgressEvent struct {
	SessionID  string `json:"play_session_id"`
	EventID    string `json:"event_id"`
	Sequence   int64  `json:"sequence"`
	Type       string `json:"type"`
	PositionMS int64  `json:"position_ms"`
	Paused     bool   `json:"paused"`
	Outcome    string `json:"outcome,omitempty"`
}

type ProgressAck struct {
	ClosedSessionIDs []string          `json:"-"`
	EventID          string            `json:"event_id"`
	Applied          bool              `json:"applied"`
	LastSequence     int64             `json:"last_sequence"`
	Viewer           video.ViewerState `json:"viewer"`
}

type WatchedAck struct {
	ClosedSessionIDs []string          `json:"-"`
	EventID          string            `json:"event_id"`
	ItemID           string            `json:"item_id"`
	Viewer           video.ViewerState `json:"viewer"`
}

type playState struct {
	item, library, revision string
	issuedOrder, activity   int64
	closed                  sql.NullInt64
	closeReason             string
	lastSeq, position       int64
	paused, observed        bool
	above                   int64
	duration                sql.NullInt64
	whole                   bool
}

func loadSession(ctx context.Context, tx *sql.Tx, scope Scope, id, item string) (playState, error) {
	var state playState
	err := tx.QueryRowContext(ctx, `
		SELECT ps.item_id,i.library_id,ps.media_revision,ps.issued_order,ps.activity,ps.closed,
			ps.close_reason,ps.last_seq,ps.position,ps.paused,ps.observed,ps.above,ps.duration,ps.whole_file
		FROM play_sessions ps JOIN items i ON i.id=ps.item_id JOIN libraries l ON l.id=i.library_id
		WHERE ps.id=? AND ps.device_id=? AND ps.viewer_id=? AND l.configured
	`, id, scope.DeviceID, scope.ViewerID).Scan(&state.item, &state.library, &state.revision, &state.issuedOrder,
		&state.activity, &state.closed, &state.closeReason, &state.lastSeq, &state.position, &state.paused, &state.observed,
		&state.above, &state.duration, &state.whole)
	if err != nil {
		return state, dbError(err)
	}
	if !scope.allows(state.library) || item != "" && item != state.item {
		return state, video.ErrNotFound
	}
	return state, nil
}

func isExpired(state playState, now time.Time) bool {
	return !now.Before(state.expiresAt())
}

func (state playState) expiresAt() time.Time {
	lifetime := sessionLifetime
	if state.lastSeq == 0 {
		lifetime = unstartedLifetime
	}
	return instant(state.activity).Add(lifetime)
}

type savedProgress struct {
	video.ViewerState
	watchedAt, localChanged sql.NullInt64
	importID                sql.NullString
	exists                  bool
}

func readProgress(ctx context.Context, tx *sql.Tx, viewer, item string) (savedProgress, error) {
	var p savedProgress
	var activity sql.NullInt64
	err := tx.QueryRowContext(ctx, "SELECT watched,resume,last_played,watched_at,local_changed,import_id FROM progress WHERE viewer_id=? AND item_id=?",
		viewer, item).Scan(&p.Watched, &p.ResumeMS, &activity, &p.watchedAt, &p.localChanged, &p.importID)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.exists = err == nil
	p.LastPlayedAt = timePtr(activity)
	return p, dbError(err)
}

func saveProgress(ctx context.Context, tx *sql.Tx, viewer, item string, p savedProgress) error {
	var activity *int64
	if p.LastPlayedAt != nil {
		activity = new(stamp(*p.LastPlayedAt))
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO progress(viewer_id,item_id,watched,resume,last_played,watched_at,local_changed,import_id)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(viewer_id,item_id) DO UPDATE SET
		watched=excluded.watched,resume=excluded.resume,last_played=excluded.last_played,watched_at=excluded.watched_at,
		local_changed=excluded.local_changed,import_id=excluded.import_id
	`, viewer, item, p.Watched, p.ResumeMS, activity, p.watchedAt, p.localChanged, p.importID)
	return dbError(err)
}

func (p *savedProgress) touch(now time.Time) {
	p.localChanged = sql.NullInt64{Int64: stamp(now), Valid: true}
	p.importID = sql.NullString{}
}

func replayEvent(ctx context.Context, tx *sql.Tx, device, event, fingerprint string, dst any) (bool, error) {
	var stored, ack string
	err := tx.QueryRowContext(ctx, "SELECT fingerprint,ack FROM processed_events WHERE device_id=? AND event_id=?",
		device, event).Scan(&stored, &ack)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbError(err)
	}
	if stored != fingerprint {
		return false, video.ErrEventConflict
	}
	return true, decode(ack, dst)
}

func recordEvent(ctx context.Context, tx *sql.Tx, device, event string, session *string, sequence *int64, now time.Time, fingerprint string, ack any) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO processed_events(device_id,event_id,session_id,sequence,created,fingerprint,ack) VALUES(?,?,?,?,?,?,?)
	`, device, event, session, sequence, stamp(now), fingerprint, encode(ack))
	return dbError(err)
}

func validEvent(e ProgressEvent) bool {
	if e.EventID == "" || e.SessionID == "" || len(e.EventID) > 256 || e.Sequence < 1 || e.PositionMS < 0 {
		return false
	}
	switch e.Type {
	case "start":
		return e.Sequence == 1 && e.Outcome == ""
	case "progress", "pause", "seek":
		return e.Outcome == ""
	case "stop":
		return e.Outcome == "ended" || e.Outcome == "stopped" || e.Outcome == "failed"
	default:
		return false
	}
}

func (s *Store) ApplyProgress(ctx context.Context, scope Scope, item string, event ProgressEvent) (ProgressAck, error) {
	var ack ProgressAck
	if !validEvent(event) {
		return ack, video.ErrInvalidRequest
	}
	fingerprint := video.Revision("event", []any{item, event})
	err := s.write(ctx, func(tx *sql.Tx) error {
		session, err := loadSession(ctx, tx, scope, event.SessionID, item)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if session.closeReason == "superseded" {
			return video.ErrSessionClosed
		}
		if session.closed.Valid || isExpired(session, now) {
			found, err := replayEvent(ctx, tx, scope.DeviceID, event.EventID, fingerprint, &ack)
			if found {
				return err
			}
			return video.ErrSessionClosed
		}
		if found, err := replayEvent(ctx, tx, scope.DeviceID, event.EventID, fingerprint, &ack); found || err != nil {
			return err
		}
		if session.lastSeq == 0 && event.Type != "start" {
			return video.ErrStartRequired
		}
		if event.Sequence <= session.lastSeq {
			var exists bool
			err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM processed_events WHERE session_id=? AND sequence=?)",
				event.SessionID, event.Sequence).Scan(&exists)
			if err != nil {
				return dbError(err)
			}
			if exists {
				return video.ErrEventConflict
			}
			p, err := readProgress(ctx, tx, scope.ViewerID, item)
			if err != nil {
				return err
			}
			ack = ProgressAck{EventID: event.EventID, LastSequence: session.lastSeq, Viewer: p.ViewerState}
			return recordEvent(ctx, tx, scope.DeviceID, event.EventID, &event.SessionID, nil, now, fingerprint, ack)
		}
		var closedSessions []string
		if event.Type == "start" {
			closedSessions, err = supersede(ctx, tx, scope.ViewerID, item, session.issuedOrder, now)
			if err != nil {
				return err
			}
		}
		p, err := readProgress(ctx, tx, scope.ViewerID, item)
		if err != nil {
			return err
		}
		watched, changed := advance(&session, &p, event, now)
		if changed {
			p.touch(now)
			if err := saveProgress(ctx, tx, scope.ViewerID, item, p); err != nil {
				return err
			}
		}
		if watched && session.whole {
			if err := markSiblings(ctx, tx, scope.ViewerID, item, event.SessionID, now); err != nil {
				return err
			}
		}
		var closed *int64
		reason := ""
		if event.Type == "stop" {
			closed = new(stamp(now))
			reason = "stopped"
			closedSessions = append(closedSessions, event.SessionID)
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE play_sessions SET last_seq=?,activity=?,position=?,paused=?,observed=?,above=?,closed=?,close_reason=? WHERE id=?
		`, event.Sequence, stamp(now), session.position, session.paused, session.observed, session.above, closed, reason, event.SessionID)
		if err != nil {
			return dbError(err)
		}
		ack = ProgressAck{EventID: event.EventID, Applied: true, LastSequence: event.Sequence, Viewer: p.ViewerState, ClosedSessionIDs: closedSessions}
		return recordEvent(ctx, tx, scope.DeviceID, event.EventID, &event.SessionID, &event.Sequence, now, fingerprint, ack)
	})
	return ack, err
}

func supersede(ctx context.Context, tx *sql.Tx, viewer, item string, order int64, now time.Time) ([]string, error) {
	return closeIDs(ctx, tx, `
		UPDATE play_sessions SET closed=?,close_reason='superseded'
		WHERE viewer_id=? AND item_id=? AND issued_order<? AND close_reason<>'superseded'
		RETURNING id
	`, stamp(now), viewer, item, order)
}

func closeIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	var ids []string
	err := eachRow(ctx, tx, query, args, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return dbError(err)
		}
		ids = append(ids, id)
		return nil
	})
	return ids, err
}

func advance(s *playState, p *savedProgress, e ProgressEvent, now time.Time) (watched, changed bool) {
	position := e.PositionMS
	if s.duration.Valid {
		position = min(position, s.duration.Int64)
	}
	failed := e.Type == "stop" && e.Outcome == "failed"
	sample := e.Type == "progress" || e.Type == "pause" || e.Type == "stop" && !failed
	forward := sample && !s.paused && (!e.Paused || e.Type != "progress") && position > s.position
	watched = e.Type == "stop" && e.Outcome == "ended"
	if e.Type == "seek" || position < s.position {
		s.above = 0
	}
	if forward {
		s.observed = true
		if s.duration.Valid && s.duration.Int64 > 0 {
			threshold := s.duration.Int64 - s.duration.Int64/10
			if position >= threshold {
				s.above += position - max(s.position, threshold)
				watched = watched || s.position < threshold || s.above >= 30_000
			}
		}
	}
	s.position, s.paused = position, e.Paused
	if e.Type == "pause" {
		s.paused = true
	}
	if watched {
		if !p.Watched {
			p.watchedAt = sql.NullInt64{Int64: stamp(now), Valid: true}
		}
		p.Watched, p.ResumeMS = true, 0
		p.LastPlayedAt = &now
		return true, true
	}
	if s.observed && (e.Type == "progress" || e.Type == "pause" || e.Type == "seek") {
		if !p.Watched {
			p.ResumeMS = position
			if position < 60_000 {
				p.ResumeMS = 0
			}
		}
		p.LastPlayedAt = &now
		return false, true
	}
	if forward {
		p.LastPlayedAt = &now
		return false, true
	}
	return false, false
}

func markSiblings(ctx context.Context, tx *sql.Tx, viewer, item, session string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO progress(viewer_id,item_id,watched,resume,last_played,watched_at,local_changed)
		SELECT ?,item_id,1,0,?,?,? FROM session_items WHERE session_id=? AND item_id<>?
		ON CONFLICT(viewer_id,item_id) DO UPDATE SET watched=1,resume=0,last_played=excluded.last_played,
			local_changed=excluded.local_changed,import_id=NULL,
			watched_at=CASE WHEN progress.watched THEN progress.watched_at ELSE excluded.watched_at END
	`, viewer, stamp(now), stamp(now), stamp(now), session, item)
	return dbError(err)
}

func (s *Store) MarkWatched(ctx context.Context, scope Scope, item, eventID string, watched bool) (WatchedAck, error) {
	var ack WatchedAck
	if eventID == "" || len(eventID) > 256 {
		return ack, video.ErrInvalidRequest
	}
	if scope.DeviceID == "" || scope.ViewerID == "" {
		return ack, video.ErrUnauthorized
	}
	fingerprint := video.Revision("watched", []any{item, watched})
	err := s.write(ctx, func(tx *sql.Tx) error {
		var library string
		var active bool
		err := tx.QueryRowContext(ctx, `
			SELECT i.library_id,i.active FROM items i JOIN libraries l ON l.id=i.library_id
			WHERE i.id=? AND l.configured AND i.kind IN ('film','episode')
		`, item).Scan(&library, &active)
		if err != nil {
			return dbError(err)
		}
		if !scope.allows(library) {
			return video.ErrNotFound
		}
		if found, err := replayEvent(ctx, tx, scope.DeviceID, eventID, fingerprint, &ack); found || err != nil {
			return err
		}
		if !active {
			return video.ErrNotFound
		}
		now := time.Now().UTC()
		p, err := readProgress(ctx, tx, scope.ViewerID, item)
		if err != nil {
			return err
		}
		if watched && !p.Watched {
			p.watchedAt = sql.NullInt64{Int64: stamp(now), Valid: true}
		}
		if !watched {
			p.watchedAt = sql.NullInt64{}
		}
		p.Watched, p.ResumeMS = watched, 0
		p.touch(now)
		if err := saveProgress(ctx, tx, scope.ViewerID, item, p); err != nil {
			return err
		}
		closedSessions, err := closeIDs(ctx, tx, `
			UPDATE play_sessions SET closed=?,close_reason='manual'
			WHERE viewer_id=? AND item_id=? AND closed IS NULL RETURNING id
		`, stamp(now), scope.ViewerID, item)
		if err != nil {
			return err
		}
		ack = WatchedAck{EventID: eventID, ItemID: item, Viewer: p.ViewerState, ClosedSessionIDs: closedSessions}
		return recordEvent(ctx, tx, scope.DeviceID, eventID, nil, nil, now, fingerprint, ack)
	})
	return ack, err
}
