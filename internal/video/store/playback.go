package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"slices"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
)

const (
	sessionLifetime   = 24 * time.Hour
	unstartedLifetime = 5 * time.Minute
)

type Playback struct {
	ItemID            string
	SessionID         string
	MediaRevision     string
	Media             *video.Media
	VideoDisplay      meta.VideoDisplay
	SourceStartMS     *int64
	SourceEndMS       *int64
	UnsupportedReason string
	// File belongs to the caller after a successful PreparePlayback.
	File *os.File
}

type asset struct {
	folder  string
	path    string
	library string
}

type playbackFile struct {
	asset
	id                   string
	revision             string
	probe                meta.ProbeResult
	start, end, duration sql.NullInt64
	reason               string
	whole                bool
	fingerprint          Fingerprint
}

func intPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return new(n.Int64)
}

func (s *Store) mediaTarget(ctx context.Context, tx *sql.Tx, scope Scope, item string) (playbackFile, error) {
	var file playbackFile
	library, err := lookupLibrary(ctx, tx, scope, item, "")
	if err != nil {
		return file, err
	}
	libraries, err := scopedLibraries(ctx, tx, scope, library)
	if err != nil {
		return file, err
	}
	if _, _, err := collectionState(libraries); err != nil {
		return file, err
	}
	var rawProbe, rawItem string
	var display sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT l.folder,f.path,f.library_id,f.id,f.revision,f.probe,f.video_display,
			i.source_start,i.source_end,i.unplayable,i.whole_file,i.data,f.size,f.mtime
		FROM items i JOIN files f ON f.id=i.file_id JOIN libraries l ON l.id=i.library_id
		WHERE i.id=? AND f.active
	`, item).Scan(&file.folder, &file.path, &file.library, &file.id, &file.revision, &rawProbe, &display,
		&file.start, &file.end, &file.reason, &file.whole, &rawItem, &file.fingerprint.Size, &file.fingerprint.MTime)
	if err != nil {
		return file, dbError(err)
	}
	if file.probe, err = decodeProbe(rawProbe, display); err != nil {
		return file, err
	}
	var row video.Item
	if err := decode(rawItem, &row); err != nil {
		return file, err
	}
	if row.DurationMS != nil {
		file.duration = sql.NullInt64{Int64: *row.DurationMS, Valid: true}
	}
	return file, nil
}

func (s *Store) openAsset(a asset) (*os.File, error) {
	if !safeRelative(a.path) {
		return nil, video.ErrNotFound
	}
	root, err := s.openLibrary(a.folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(a.path)
	if err != nil || !info.Mode().IsRegular() {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, video.ErrMediaChanged
		}
		return nil, video.ErrNotFound
	}
	file, err := root.Open(a.path)
	if err != nil {
		return nil, video.Unavailable{Reason: "share_unreachable"}
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(opened, info) {
		file.Close()
		return nil, video.ErrMediaChanged
	}
	return file, nil
}

func (s *Store) openMedia(target playbackFile) (*os.File, error) {
	file, err := s.openAsset(target.asset)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != target.fingerprint.Size || info.ModTime().UnixNano() != target.fingerprint.MTime {
		file.Close()
		return nil, video.ErrMediaChanged
	}
	return file, nil
}

// ResolveFile opens current media within the authorized library.
func (s *Store) ResolveFile(ctx context.Context, scope Scope, item string) (*os.File, error) {
	var target playbackFile
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		target, err = s.mediaTarget(ctx, tx, scope, item)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.openMedia(target)
}

// PreparePlayback pairs one media revision with an opened file and issued session.
func (s *Store) PreparePlayback(ctx context.Context, scope Scope, item string) (Playback, error) {
	p := Playback{ItemID: item}
	var target playbackFile
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		target, err = s.mediaTarget(ctx, tx, scope, item)
		if err != nil {
			return err
		}
		p.MediaRevision, p.Media, p.UnsupportedReason = target.revision, target.probe.Media, target.reason
		if p.Media == nil {
			return nil
		}
		if target.probe.VideoDisplay != nil {
			p.VideoDisplay = *target.probe.VideoDisplay
		}
		p.Media.DurationMS = intPtr(target.duration)
		p.Media.AudioTracks = []video.Track{}
		p.Media.SubtitleTracks = []video.Track{}
		return eachRow(ctx, tx,
			"SELECT kind,data,COALESCE(id,'') FROM tracks WHERE file_id=? ORDER BY kind,idx",
			[]any{target.id}, func(rows *sql.Rows) error {
				var kind, data, id string
				if err := rows.Scan(&kind, &data, &id); err != nil {
					return dbError(err)
				}
				var track video.Track
				if err := decode(data, &track); err != nil {
					return err
				}
				track.ID = id
				if kind == "audio" {
					p.Media.AudioTracks = append(p.Media.AudioTracks, track)
				} else {
					p.Media.SubtitleTracks = append(p.Media.SubtitleTracks, track)
				}
				return nil
			})
	})
	if err != nil {
		return Playback{}, err
	}
	if p.UnsupportedReason != "" {
		return p, nil
	}
	if scope.DeviceID == "" || scope.ViewerID == "" {
		return Playback{}, video.ErrUnauthorized
	}
	p.File, err = s.openMedia(target)
	if err != nil {
		return Playback{}, err
	}
	p.SessionID = video.NewID("ps")
	p.SourceStartMS, p.SourceEndMS = intPtr(target.start), intPtr(target.end)
	err = s.write(ctx, func(tx *sql.Tx) error {
		var current string
		err := tx.QueryRowContext(ctx, `
			SELECT f.revision FROM files f JOIN items i ON i.file_id=f.id
			JOIN libraries l ON l.id=i.library_id
			WHERE i.id=? AND i.active AND f.active AND l.configured
		`, item).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && current != target.revision) {
			return video.ErrMediaChanged
		}
		if err != nil {
			return dbError(err)
		}
		now := stamp(time.Now())
		_, err = tx.ExecContext(ctx, `
			INSERT INTO play_sessions(id,device_id,viewer_id,item_id,media_revision,issued,activity,duration,whole_file)
			VALUES(?,?,?,?,?,?,?,?,?)
		`, p.SessionID, scope.DeviceID, scope.ViewerID, item, target.revision, now, now, target.duration, target.whole)
		if err != nil {
			return dbError(err)
		}
		if target.whole {
			_, err = tx.ExecContext(ctx, "INSERT INTO session_items(session_id,item_id) SELECT ?,id FROM items WHERE file_id=? AND active",
				p.SessionID, target.id)
			if err != nil {
				return dbError(err)
			}
		}
		return nil
	})
	if err != nil {
		p.File.Close()
		return Playback{}, err
	}
	return p, nil
}

type artworkAsset struct {
	asset
	source      artworkSource
	frame       string
	published   string
	cached      sql.NullString
	size, mtime sql.NullInt64
}

func (s *Store) artworkTarget(ctx context.Context, scope Scope, item, kind string, skipFrame bool) (artworkAsset, error) {
	var a artworkAsset
	if kind != "primary" && kind != "backdrop" {
		return a, video.ErrNotFound
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		library, err := lookupLibrary(ctx, tx, scope, item, "")
		if err != nil {
			return err
		}
		libraries, err := scopedLibraries(ctx, tx, scope, library)
		if err != nil {
			return err
		}
		if _, _, err := collectionState(libraries); err != nil {
			return err
		}
		a.source = artworkSource{itemID: item, art: video.Artwork{Kind: kind}}
		if kind == "primary" {
			var data string
			if err := tx.QueryRowContext(ctx, "SELECT data FROM items WHERE id=?", item).Scan(&data); err != nil {
				return dbError(err)
			}
			var child video.Item
			if err := decode(data, &child); err != nil {
				return err
			}
			child.LibraryID = library
			if art := primaryArtwork(child); art.Generated {
				if !skipFrame {
					a.frame, a.published = s.framePath(art.Revision), art.Revision
					return nil
				}
				child.Artwork = slices.DeleteFunc(child.Artwork, func(art video.Artwork) bool { return art.Generated })
			}
			parents, err := artworkParents(ctx, tx, []video.Item{child}, nil)
			if err != nil {
				return err
			}
			if inherited := parents.inheritedPrimary(child); inherited.itemID != "" {
				a.source = inherited
			}
		}
		err = tx.QueryRowContext(ctx, `
			SELECT l.folder,a.path,a.revision,a.checked_revision,a.size,a.mtime FROM artwork a JOIN items i ON i.id=a.item_id
			JOIN libraries l ON l.id=i.library_id WHERE a.item_id=? AND a.kind=? AND i.library_id=? AND i.active
		`, a.source.itemID, a.source.art.Kind, library).Scan(&a.folder, &a.path, &a.published, &a.cached, &a.size, &a.mtime)
		if errors.Is(err, sql.ErrNoRows) {
			return video.ErrArtworkMissing
		}
		return dbError(err)
	})
	return a, err
}

func (a artworkAsset) checked(info os.FileInfo) bool {
	return a.cached.Valid && a.size.Valid && a.mtime.Valid &&
		a.size.Int64 == info.Size() && a.mtime.Int64 == info.ModTime().UnixNano()
}

// ArtworkRevision returns a checked revision without opening the artwork file.
// Empty revisions with no error mean the source needs fingerprinting.
func (s *Store) ArtworkRevision(ctx context.Context, scope Scope, item, kind string) (ArtworkRevisions, error) {
	a, err := s.artworkTarget(ctx, scope, item, kind, false)
	if err != nil {
		return ArtworkRevisions{}, err
	}
	if a.frame != "" {
		if info, err := os.Stat(a.frame); err == nil && info.Mode().IsRegular() {
			return a.source.revisions(a.published), nil
		}
		a, err = s.artworkTarget(ctx, scope, item, kind, true)
		if err != nil {
			return ArtworkRevisions{}, err
		}
	}
	if !safeRelative(a.path) {
		return ArtworkRevisions{}, video.ErrArtworkMissing
	}
	root, err := s.openLibrary(a.folder)
	if err != nil {
		return ArtworkRevisions{}, err
	}
	defer root.Close()
	info, err := root.Stat(a.path)
	if err != nil || !info.Mode().IsRegular() {
		return ArtworkRevisions{}, video.ErrArtworkMissing
	}
	if !a.checked(info) {
		return ArtworkRevisions{}, nil
	}
	if a.cached.String == "" {
		return ArtworkRevisions{}, video.ErrArtworkMissing
	}
	return a.source.revisions(a.cached.String), nil
}

func (s *Store) OpenArtwork(ctx context.Context, scope Scope, item, kind string) (*os.File, ArtworkRevisions, error) {
	a, err := s.artworkTarget(ctx, scope, item, kind, false)
	if err != nil {
		return nil, ArtworkRevisions{}, err
	}
	if a.frame != "" {
		file, err := os.Open(a.frame)
		if err == nil {
			if info, err := file.Stat(); err == nil && info.Mode().IsRegular() {
				return file, a.source.revisions(a.published), nil
			}
			file.Close()
		}
		a, err = s.artworkTarget(ctx, scope, item, kind, true)
		if err != nil {
			return nil, ArtworkRevisions{}, err
		}
	}
	file, err := s.openAsset(a.asset)
	if errors.Is(err, video.ErrMediaChanged) || errors.Is(err, video.ErrNotFound) {
		return nil, ArtworkRevisions{}, video.ErrArtworkMissing
	}
	if err != nil {
		return nil, ArtworkRevisions{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, ArtworkRevisions{}, video.Unavailable{Reason: "share_unreachable"}
	}
	nextSize, nextMTime := info.Size(), info.ModTime().UnixNano()
	if a.checked(info) {
		if a.cached.String == "" {
			file.Close()
			return nil, ArtworkRevisions{}, video.ErrArtworkMissing
		}
		return file, a.source.revisions(a.cached.String), nil
	}
	revision, err := meta.AssetRevision(file, false)
	if err != nil {
		file.Close()
		return nil, ArtworkRevisions{}, video.Unavailable{Reason: "share_unreachable"}
	}
	after, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, ArtworkRevisions{}, video.Unavailable{Reason: "share_unreachable"}
	}
	if after.Size() != nextSize || after.ModTime().UnixNano() != nextMTime {
		file.Close()
		return nil, ArtworkRevisions{}, video.ErrMediaChanged
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE artwork SET checked_revision=?,size=?,mtime=? WHERE item_id=? AND kind=? AND path=? AND revision=?
			AND (checked_revision,size,mtime) IS (?,?,?)
	`, revision, nextSize, nextMTime, a.source.itemID, a.source.art.Kind, a.path, a.published, a.cached, a.size, a.mtime)
	if err != nil {
		file.Close()
		return nil, ArtworkRevisions{}, dbError(err)
	}
	if revision == "" {
		file.Close()
		return nil, ArtworkRevisions{}, video.ErrArtworkMissing
	}
	return file, a.source.revisions(revision), nil
}

func (s *Store) OpenSubtitle(ctx context.Context, scope Scope, id string) (*os.File, video.Track, error) {
	var a asset
	var track video.Track
	var sourceRevision string
	err := s.read(ctx, func(tx *sql.Tx) error {
		var issued, current string
		var active bool
		var data, path sql.NullString
		err := tx.QueryRowContext(ctx, `
			SELECT l.id,l.folder,f.revision,sl.revision,sl.source_revision,f.active,t.path,t.data FROM (
				SELECT id,file_id,revision,source_revision FROM subtitle_links WHERE id=?
				UNION ALL SELECT id,file_id,'','' FROM old_subtitle_links WHERE id=?
			) sl
			JOIN files f ON f.id=sl.file_id JOIN libraries l ON l.id=f.library_id
			LEFT JOIN tracks t ON t.id=sl.id WHERE l.configured
		`, id, id).Scan(&a.library, &a.folder, &current, &issued, &sourceRevision, &active, &path, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return video.ErrNotFound
		}
		if err != nil {
			return dbError(err)
		}
		libraries, err := scopedLibraries(ctx, tx, scope, a.library)
		if err != nil {
			return err
		}
		if _, _, err := collectionState(libraries); err != nil {
			return err
		}
		if !active || current != issued || !path.Valid {
			return video.ErrMediaChanged
		}
		a.path = path.String
		track.ID = id
		return decode(data.String, &track)
	})
	if err != nil {
		return nil, video.Track{}, err
	}
	file, err := s.openAsset(a)
	if err != nil {
		return nil, video.Track{}, err
	}
	revision, err := meta.AssetRevision(file, true)
	if err != nil || revision != sourceRevision {
		file.Close()
		return nil, video.Track{}, video.ErrMediaChanged
	}
	return file, track, nil
}

type PlaySession struct {
	ID            string
	ItemID        string
	MediaRevision string
	LibraryID     string
	ExpiresAt     time.Time
}

// Session checks access and expiration before a retained handle is used.
func (s *Store) Session(ctx context.Context, scope Scope, id string) (PlaySession, error) {
	var result PlaySession
	err := s.read(ctx, func(tx *sql.Tx) error {
		session, err := loadSession(ctx, tx, scope, id, "")
		if err != nil {
			return err
		}
		if session.closed.Valid {
			if session.closeReason == "media_changed" {
				return video.ErrMediaChanged
			}
			return video.ErrSessionClosed
		}
		if isExpired(session, time.Now()) {
			return video.ErrSessionClosed
		}
		libraries, err := scopedLibraries(ctx, tx, scope, session.library)
		if err != nil {
			return err
		}
		if _, _, err := collectionState(libraries); err != nil {
			return err
		}
		result = PlaySession{ID: id, ItemID: session.item, MediaRevision: session.revision, LibraryID: session.library,
			ExpiresAt: session.expiresAt()}
		return nil
	})
	return result, err
}

func (s *Store) CloseSession(ctx context.Context, scope Scope, id string, mediaChanged bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := loadSession(ctx, tx, scope, id, ""); err != nil {
			return err
		}
		reason := "closed"
		if mediaChanged {
			reason = "media_changed"
		}
		_, err := tx.ExecContext(ctx, "UPDATE play_sessions SET closed=?,close_reason=? WHERE id=? AND closed IS NULL",
			stamp(time.Now()), reason, id)
		return dbError(err)
	})
}

// TrimDevicePlayback closes unstarted handles and keeps the newest started sessions.
func (s *Store) TrimDevicePlayback(ctx context.Context, scope Scope, retainedIDs []string, keepStarted int) ([]string, error) {
	var closed []string
	err := s.write(ctx, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, `
			WITH retained AS MATERIALIZED (
				SELECT id, issued_order, last_seq FROM play_sessions
				WHERE device_id=? AND viewer_id=? AND closed IS NULL
					AND id IN (SELECT value FROM json_each(?))
			)
			UPDATE play_sessions SET closed=?,close_reason='superseded'
			WHERE id IN (SELECT id FROM retained WHERE last_seq=0)
				OR id IN (SELECT id FROM retained WHERE last_seq>0 ORDER BY issued_order
					LIMIT MAX(0, (SELECT count(*) FROM retained WHERE last_seq>0) - ?))
			RETURNING id
		`, []any{scope.DeviceID, scope.ViewerID, encode(retainedIDs), stamp(time.Now()), keepStarted}, func(rows *sql.Rows) error {
			var id string
			if err := rows.Scan(&id); err != nil {
				return dbError(err)
			}
			closed = append(closed, id)
			return nil
		})
	})
	return closed, err
}

// PrunePlayback expires idle sessions and keeps their event records for another day.
func (s *Store) PrunePlayback(ctx context.Context, now time.Time) error {
	s.cursorMu.Lock()
	s.expireCursors(now)
	s.cursorMu.Unlock()
	cutoff := stamp(now.Add(-sessionLifetime))
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := pruneCatalogueHistory(ctx, tx, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE play_sessions SET closed=activity+?,close_reason='expired'
			WHERE closed IS NULL AND last_seq=0 AND activity<=?
		`, int64(unstartedLifetime), stamp(now.Add(-unstartedLifetime))); err != nil {
			return dbError(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE play_sessions SET closed=activity+?,close_reason='expired' WHERE closed IS NULL AND activity<=?
		`, int64(sessionLifetime), cutoff); err != nil {
			return dbError(err)
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM old_subtitle_links WHERE retired<=? AND NOT EXISTS (
				SELECT 1 FROM play_sessions WHERE media_revision=old_subtitle_links.revision AND closed IS NULL
			)
		`, now.Add(-sessionLifetime).Unix()); err != nil {
			return dbError(err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM play_sessions WHERE closed<=?", cutoff); err != nil {
			return dbError(err)
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM processed_events WHERE session_id IS NULL AND created<=?", cutoff)
		return dbError(err)
	})
}
