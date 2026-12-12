package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"iglo/internal/video"
)

func validateImport(input video.ImportInput) error {
	if !video.ValidImportID(input.ViewerID) || input.Entries == nil {
		return video.ErrInvalidRequest
	}
	if len(input.Entries) > video.ImportMaxEntries {
		return video.ErrImportTooLarge
	}
	seen := make(map[string]bool, len(input.Entries))
	for _, e := range input.Entries {
		if !video.ValidImportID(e.SourceItemID) || seen[e.SourceItemID] ||
			len(e.Path) > 4096 || len(e.Title) > video.ImportMaxTitleBytes || e.PositionMS < 0 ||
			(!e.Played && e.PositionMS == 0) || e.LastPlayedAt != nil &&
			(e.LastPlayedAt.Year() < 1970 || e.LastPlayedAt.Year() > 2261) {
			return video.ErrInvalidRequest
		}
		seen[e.SourceItemID] = true
	}
	return nil
}

type importTarget struct {
	video.Item
	start, end sql.NullInt64
	allowed    bool
}

type importChange struct {
	item          string
	before, after savedProgress
}

func (s *Store) PreviewImport(ctx context.Context, input video.ImportInput) (video.ImportPreview, error) {
	var preview video.ImportPreview
	if err := validateImport(input); err != nil {
		return preview, err
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		preview, _, err = planImport(ctx, tx, input)
		return err
	})
	return preview, err
}

func planImport(ctx context.Context, tx *sql.Tx, input video.ImportInput) (video.ImportPreview, []importChange, error) {
	preview := video.ImportPreview{Matched: []video.ImportMatch{}, Unmatched: []video.ImportMiss{}}
	var viewer string
	if err := tx.QueryRowContext(ctx, "SELECT id FROM viewers WHERE id=?", input.ViewerID).Scan(&viewer); err != nil {
		return preview, nil, dbError(err)
	}
	entries := slices.Clone(input.Entries)
	slices.SortStableFunc(entries, func(a, b video.ImportEntry) int {
		var at, bt time.Time
		if a.LastPlayedAt != nil {
			at = *a.LastPlayedAt
		}
		if b.LastPlayedAt != nil {
			bt = *b.LastPlayedAt
		}
		if order := bt.Compare(at); order != 0 {
			return order
		}
		if a.Played != b.Played {
			if a.Played {
				return -1
			}
			return 1
		}
		return strings.Compare(a.SourceItemID, b.SourceItemID)
	})
	var changes []importChange
	chosen := make(map[string]bool)
	for _, entry := range entries {
		targets, reason, err := matchImport(ctx, tx, viewer, entry)
		if err != nil {
			return preview, nil, err
		}
		if reason != "" {
			preview.Unmatched = append(preview.Unmatched, video.ImportMiss{SourceItemID: entry.SourceItemID, Reason: reason})
		}
		if len(preview.Matched)+len(targets) > video.ImportMaxTargets {
			return preview, nil, video.ErrImportTooLarge
		}
		for _, target := range targets {
			action := "skip_duplicate_source"
			if !chosen[target.ID] {
				chosen[target.ID] = true
				before, err := readProgress(ctx, tx, viewer, target.ID)
				if err != nil {
					return preview, nil, err
				}
				action = "skip_local_newer"
				if !keepLocal(before, entry) {
					after := savedProgress{}
					after.LastPlayedAt = entry.LastPlayedAt
					after.Watched = entry.Played
					action = "mark_watched"
					if !entry.Played {
						action = "set_resume"
						after.ResumeMS = max(0, entry.PositionMS-target.start.Int64)
						if target.DurationMS != nil && *target.DurationMS > 0 {
							after.ResumeMS = min(after.ResumeMS, *target.DurationMS)
						}
					}
					changes = append(changes, importChange{target.ID, before, after})
				}
			}
			preview.Matched = append(preview.Matched, video.ImportMatch{
				SourceItemID: entry.SourceItemID, ItemID: target.ID, Action: action,
			})
		}
	}
	return preview, changes, nil
}

func keepLocal(before savedProgress, entry video.ImportEntry) bool {
	if !before.exists {
		return false
	}
	if entry.LastPlayedAt == nil {
		return true
	}
	var last int64
	known := false
	for _, t := range []sql.NullInt64{before.localChanged, before.watchedAt} {
		if t.Valid && (!known || t.Int64 > last) {
			last, known = t.Int64, true
		}
	}
	source := stamp(*entry.LastPlayedAt)
	if before.LastPlayedAt != nil {
		return source <= stamp(*before.LastPlayedAt) || known && source <= last
	}
	return !known || source <= last
}

func matchImport(ctx context.Context, tx *sql.Tx, viewer string, entry video.ImportEntry) ([]importTarget, string, error) {
	folder, file, ok := strings.Cut(entry.Path, "/")
	if !ok || !video.CleanImportPath(entry.Path, false) {
		return nil, "path_unmappable", nil
	}
	var targets []importTarget
	err := eachRow(ctx, tx, `
		SELECT i.data,i.source_start,i.source_end,EXISTS(
			SELECT 1 FROM viewer_libraries WHERE viewer_id=? AND library_id=l.id
		)
		FROM libraries l JOIN files f ON f.library_id=l.id JOIN items i ON i.file_id=f.id
		WHERE l.configured AND l.folder=? AND f.active AND f.path=? AND i.active
		AND i.kind IN ('film','episode') ORDER BY i.order_group,i.order_number,i.id LIMIT 101
	`, []any{viewer, folder, file}, func(rows *sql.Rows) error {
		var t importTarget
		var data string
		if err := rows.Scan(&data, &t.start, &t.end, &t.allowed); err != nil {
			return dbError(err)
		}
		if err := decode(data, &t.Item); err != nil {
			return err
		}
		targets = append(targets, t)
		return nil
	})
	switch {
	case err != nil:
		return nil, "", err
	case len(targets) == 0:
		return nil, "file_not_indexed", nil
	case !targets[0].allowed:
		return nil, "library_not_allowed", nil
	case len(targets) > 100:
		return nil, "episode_ambiguous", nil
	case len(targets) == 1:
		return targets, "", nil
	}
	if entry.Episode != nil {
		targets = slices.DeleteFunc(targets, func(t importTarget) bool { return !matchesEpisode(t.Numbering, entry) })
		if len(targets) == 0 {
			return nil, "episode_ambiguous", nil
		}
	}
	if entry.Played {
		return targets, "", nil
	}
	for _, t := range targets {
		if t.start.Valid && entry.PositionMS >= t.start.Int64 && (!t.end.Valid || entry.PositionMS < t.end.Int64) {
			return []importTarget{t}, "", nil
		}
	}
	return nil, "resume_boundary_unknown", nil
}

func matchesEpisode(n *video.Numbering, e video.ImportEntry) bool {
	if n == nil {
		return false
	}
	last := *e.Episode
	if e.EpisodeEnd != nil {
		last = max(last, *e.EpisodeEnd)
	}
	if (n.Season == nil || n.Episode == nil) && n.Absolute != nil {
		return *n.Absolute >= *e.Episode && *n.Absolute <= last
	}
	return n.Episode != nil && *n.Episode >= *e.Episode && *n.Episode <= last &&
		(e.Season == nil || n.Season != nil && *n.Season == *e.Season)
}

func (s *Store) ApplyImport(ctx context.Context, request video.ImportRequest) (video.ImportResult, error) {
	var result video.ImportResult
	input := video.ImportInput{ViewerID: request.ViewerID, Entries: request.Entries}
	if !video.ValidImportID(request.ImportID) {
		return result, video.ErrInvalidRequest
	}
	if err := validateImport(input); err != nil {
		return result, err
	}
	fingerprint := video.Revision("import", input)
	err := s.write(ctx, func(tx *sql.Tx) error {
		var stored, body string
		err := tx.QueryRowContext(ctx, "SELECT fingerprint,result FROM progress_imports WHERE id=?", request.ImportID).Scan(&stored, &body)
		switch {
		case err == nil:
			if stored != fingerprint {
				return video.ErrImportConflict
			}
			return decode(body, &result)
		case !errors.Is(err, sql.ErrNoRows):
			return dbError(err)
		}

		preview, changes, err := planImport(ctx, tx, input)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		result = video.ImportResult{ImportID: request.ImportID, ImportPreview: preview, Applied: len(changes)}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO progress_imports(id,viewer_id,created,fingerprint,result,applied,unmatched)
			VALUES(?,?,?,?,?,?,?)
		`, request.ImportID, input.ViewerID, stamp(now), fingerprint, encode(result), result.Applied, len(result.Unmatched))
		if err != nil {
			return dbError(err)
		}
		for _, change := range changes {
			before, after := change.before, change.after
			var played *int64
			if before.LastPlayedAt != nil {
				played = new(stamp(*before.LastPlayedAt))
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO progress_import_prior(import_id,item_id,existed,watched,resume,last_played,watched_at,local_changed,prior_import_id)
				VALUES(?,?,?,?,?,?,?,?,?)
			`, request.ImportID, change.item, before.exists, before.Watched, before.ResumeMS, played, before.watchedAt,
				before.localChanged, before.importID)
			if err != nil {
				return dbError(err)
			}
			if after.Watched {
				watchedAt := now
				if after.LastPlayedAt != nil {
					watchedAt = *after.LastPlayedAt
				}
				after.watchedAt = sql.NullInt64{Int64: stamp(watchedAt), Valid: true}
			}
			after.importID = sql.NullString{String: request.ImportID, Valid: true}
			if err := saveProgress(ctx, tx, input.ViewerID, change.item, after); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}

func (s *Store) Imports(ctx context.Context, before int64) (video.ImportHistory, error) {
	const pageSize = 50
	if before < 0 {
		return video.ImportHistory{}, video.ErrInvalidRequest
	}
	if before == 0 {
		before = 1<<63 - 1
	}
	history := video.ImportHistory{Items: []video.ImportSummary{}}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var previous int64
		return eachRow(ctx, tx, `
			SELECT sequence,id,viewer_id,created,applied,unmatched,
			       json_extract(rollback,'$.restored'),json_array_length(rollback,'$.kept')
			FROM progress_imports WHERE sequence<? ORDER BY sequence DESC LIMIT ?
		`, []any{before, pageSize + 1}, func(rows *sql.Rows) error {
			if len(history.Items) == pageSize {
				history.NextBefore = previous
				return nil
			}
			var row video.ImportSummary
			var created int64
			var restored, kept sql.NullInt64
			if err := rows.Scan(&previous, &row.ImportID, &row.ViewerID, &created, &row.Applied, &row.Unmatched, &restored, &kept); err != nil {
				return dbError(err)
			}
			if restored.Valid {
				row.Rollback = &video.ImportRollbackSummary{Restored: int(restored.Int64), Kept: int(kept.Int64)}
			}
			row.CreatedAt = instant(created)
			history.Items = append(history.Items, row)
			return nil
		})
	})
	return history, err
}

func (s *Store) RollbackImport(ctx context.Context, id string) (video.ImportRollback, error) {
	result := video.ImportRollback{ImportID: id, Kept: []string{}}
	err := s.write(ctx, func(tx *sql.Tx) error {
		var viewer string
		var rollback sql.NullString
		err := tx.QueryRowContext(ctx, "SELECT viewer_id,rollback FROM progress_imports WHERE id=?", id).Scan(&viewer, &rollback)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return video.ErrImportNotFound
		case err != nil:
			return dbError(err)
		case rollback.Valid:
			return decode(rollback.String, &result)
		}
		var prior []importChange
		// Skip prior imports that were undone while another batch owned the row.
		err = eachRow(ctx, tx, `
			WITH RECURSIVE prior(item_id,existed,watched,resume,last_played,watched_at,local_changed,prior_import_id,unchanged) AS (
				SELECT b.item_id,b.existed,b.watched,b.resume,b.last_played,b.watched_at,b.local_changed,b.prior_import_id,
				       COALESCE(p.import_id=b.import_id,0)
				FROM progress_import_prior b LEFT JOIN progress p ON p.viewer_id=? AND p.item_id=b.item_id
				WHERE b.import_id=?
				UNION ALL
				SELECT b.item_id,b.existed,b.watched,b.resume,b.last_played,b.watched_at,b.local_changed,b.prior_import_id,1
				FROM prior r
				JOIN progress_imports undone ON undone.id=r.prior_import_id AND undone.rollback IS NOT NULL
				JOIN progress_import_prior b ON b.import_id=undone.id AND b.item_id=r.item_id
				WHERE r.unchanged
			)
			SELECT item_id,existed,watched,resume,last_played,watched_at,local_changed,prior_import_id,unchanged
			FROM prior r
			WHERE NOT r.unchanged OR NOT EXISTS (
				SELECT 1 FROM progress_imports undone WHERE undone.id=r.prior_import_id AND undone.rollback IS NOT NULL
			)
		`, []any{viewer, id}, func(rows *sql.Rows) error {
			var row importChange
			p := &row.before
			var played sql.NullInt64
			var unchanged bool
			if err := rows.Scan(&row.item, &p.exists, &p.Watched, &p.ResumeMS, &played, &p.watchedAt, &p.localChanged,
				&p.importID, &unchanged); err != nil {
				return dbError(err)
			}
			if unchanged {
				p.LastPlayedAt = timePtr(played)
				prior = append(prior, row)
			} else {
				result.Kept = append(result.Kept, row.item)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, row := range prior {
			if row.before.exists {
				err = saveProgress(ctx, tx, viewer, row.item, row.before)
			} else {
				_, err = tx.ExecContext(ctx, "DELETE FROM progress WHERE viewer_id=? AND item_id=?", viewer, row.item)
			}
			if err != nil {
				return dbError(err)
			}
		}
		result.Restored = len(prior)
		slices.Sort(result.Kept)
		_, err = tx.ExecContext(ctx, "UPDATE progress_imports SET rollback=? WHERE id=?", encode(result), id)
		return dbError(err)
	})
	return result, err
}
