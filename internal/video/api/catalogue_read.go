package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

// The core exposes neither the reserved grants nor snapshots of unavailable
// libraries. Read those fields from SQLite without opening it for writing.
type catalogueRead struct{ *sql.DB }

func openCatalogueRead(path string) (*catalogueRead, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &catalogueRead{db}, nil
}

func (c *catalogueRead) grants(ctx context.Context, id string, pairing bool) ([]string, error) {
	query := "SELECT json_group_array(library_id ORDER BY library_id) FROM device_libraries WHERE device_id=?"
	if pairing {
		query = "SELECT json_group_array(library_id ORDER BY library_id) FROM pairing_libraries WHERE pairing_id=?"
	}
	var raw string
	if err := c.QueryRowContext(ctx, query, id).Scan(&raw); err != nil {
		return nil, err
	}
	var ids []string
	err := json.Unmarshal([]byte(raw), &ids)
	return ids, err
}

func (c *catalogueRead) snapshot(ctx context.Context) (*string, error) {
	rows, err := c.QueryContext(ctx, "SELECT id,snapshot FROM libraries WHERE configured AND snapshot<>'' ORDER BY label COLLATE NOCASE,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var snapshots []string
	for rows.Next() {
		var id, snapshot string
		if err := rows.Scan(&id, &snapshot); err != nil {
			return nil, err
		}
		snapshots = append(snapshots, id, snapshot)
	}
	if len(snapshots) == 0 || rows.Err() != nil {
		return nil, rows.Err()
	}
	return new(video.Revision("cs", snapshots)), nil
}

type openSession struct {
	id    string
	scope store.Scope
}

func (c *catalogueRead) openSessions(ctx context.Context) ([]openSession, error) {
	rows, err := c.QueryContext(ctx, `
		SELECT ps.id, ps.device_id, ps.viewer_id, i.library_id
		FROM play_sessions ps JOIN items i ON i.id=ps.item_id WHERE ps.closed IS NULL
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []openSession
	for rows.Next() {
		var session openSession
		var library string
		if err := rows.Scan(&session.id, &session.scope.DeviceID, &session.scope.ViewerID, &library); err != nil {
			return nil, err
		}
		session.scope.LibraryIDs = []string{library}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}
