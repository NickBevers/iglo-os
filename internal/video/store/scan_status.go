package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ScanResult struct {
	ID         string
	StartedAt  time.Time
	FinishedAt time.Time
	Outcome    string
	Reason     string
	Libraries  []LibraryScanResult
	Warnings   []string
}

type LibraryScanResult struct {
	LibraryID       string
	State           string
	Reason          string
	Files           int
	Probed          int
	ProbeFailures   int
	SkippedSymlinks int
	SkippedEntries  int
	Incomplete      bool
}

func (s *Store) RecordScan(ctx context.Context, result ScanResult) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO last_scan(id,data) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", encode(result))
	return dbError(err)
}

func (s *Store) LastScan(ctx context.Context) (*ScanResult, error) {
	var data string
	err := s.reader.QueryRowContext(ctx, "SELECT data FROM last_scan WHERE id=1").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError(err)
	}
	var result ScanResult
	if err := decode(data, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
