package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	// modernc.org/sqlite v1.64.0, BSD-3-Clause, checked 2026-12-11.
	_ "modernc.org/sqlite"

	"iglo/internal/video"
)

type Store struct {
	db           *sql.DB
	reader       *sql.DB
	mediaRoot    string
	framesDir    string
	requireMount bool
	cursorMu     sync.Mutex
	cursors      map[string]cursor
	firstPages   map[string]*lease
}

type Options struct {
	DatabasePath string
	MediaRoot    string
	RequireMount bool
}

func Open(ctx context.Context, opts Options) (*Store, error) {
	if opts.DatabasePath == "" {
		return nil, video.ErrInvalidRequest
	}
	if opts.MediaRoot == "" {
		opts.MediaRoot = "/data/media"
	}
	if filepath.Clean(opts.MediaRoot) == "/data/media" {
		opts.RequireMount = true
	}
	if !filepath.IsAbs(opts.MediaRoot) {
		return nil, video.ErrInvalidRequest
	}
	path, err := filepath.Abs(opts.DatabasePath)
	if err != nil {
		return nil, errors.New("locate video database")
	}
	state, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errors.New("open video database")
	}
	if err := state.Close(); err != nil {
		return nil, errors.New("close video database file")
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_txlock=immediate"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, errors.New("open video database")
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, mediaRoot: opts.MediaRoot, framesDir: filepath.Join(filepath.Dir(path), "frames"),
		requireMount: opts.RequireMount, cursors: make(map[string]cursor), firstPages: make(map[string]*lease)}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	dsn.RawQuery = "mode=ro&_pragma=busy_timeout(5000)&_txlock=deferred"
	reader, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		db.Close()
		return nil, dbError(err)
	}
	reader.SetMaxOpenConns(4)
	reader.SetMaxIdleConns(4)
	if err := reader.PingContext(ctx); err != nil {
		reader.Close()
		db.Close()
		return nil, dbError(err)
	}
	s.reader = reader
	return s, nil
}

func (s *Store) Close() error { return errors.Join(dbError(s.reader.Close()), dbError(s.db.Close())) }

var migrations = []string{`
CREATE TABLE last_scan(id INTEGER PRIMARY KEY CHECK(id=1), data TEXT NOT NULL);
CREATE TABLE libraries (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, kind TEXT NOT NULL,
 folder TEXT NOT NULL, configured INTEGER NOT NULL DEFAULT 1,
 state TEXT NOT NULL DEFAULT 'scanning', reason TEXT NOT NULL DEFAULT '', snapshot TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX library_folder ON libraries(folder) WHERE configured;
CREATE TABLE files (
 id TEXT PRIMARY KEY, library_id TEXT NOT NULL REFERENCES libraries(id),
 path TEXT NOT NULL, identity TEXT NOT NULL, size INTEGER NOT NULL, mtime INTEGER NOT NULL,
 revision TEXT NOT NULL, probe TEXT NOT NULL, active INTEGER NOT NULL
);
CREATE UNIQUE INDEX active_file_path ON files(library_id,path) WHERE active;
CREATE INDEX file_library_path ON files(library_id,path);
CREATE TABLE items (
 id TEXT PRIMARY KEY, library_id TEXT NOT NULL REFERENCES libraries(id),
 file_id TEXT REFERENCES files(id), identity TEXT NOT NULL, kind TEXT NOT NULL,
 added INTEGER NOT NULL, active INTEGER NOT NULL, data TEXT NOT NULL,
 order_group INTEGER, order_number INTEGER, whole_file INTEGER NOT NULL DEFAULT 0,
 source_start INTEGER, source_end INTEGER, unplayable TEXT NOT NULL DEFAULT ''
);
CREATE INDEX item_library_active ON items(library_id,active);
CREATE INDEX item_file ON items(file_id);
CREATE TABLE tracks (
 file_id TEXT NOT NULL REFERENCES files(id), kind TEXT NOT NULL, idx INTEGER NOT NULL,
 data TEXT NOT NULL, path TEXT NOT NULL DEFAULT '', id TEXT UNIQUE, PRIMARY KEY(file_id,kind,idx)
);
CREATE TABLE subtitle_links (id TEXT PRIMARY KEY, file_id TEXT NOT NULL REFERENCES files(id), revision TEXT NOT NULL, source_revision TEXT NOT NULL);
CREATE TABLE artwork (
 item_id TEXT NOT NULL REFERENCES items(id), kind TEXT NOT NULL, revision TEXT NOT NULL,
 path TEXT NOT NULL, PRIMARY KEY(item_id,kind)
);
CREATE TABLE viewers (id TEXT PRIMARY KEY, label TEXT NOT NULL);
CREATE TABLE viewer_libraries (
 viewer_id TEXT NOT NULL REFERENCES viewers(id), library_id TEXT NOT NULL REFERENCES libraries(id),
 PRIMARY KEY(viewer_id,library_id)
);
CREATE TABLE devices (
 id TEXT PRIMARY KEY, viewer_id TEXT NOT NULL REFERENCES viewers(id), label TEXT NOT NULL,
 token_hash BLOB UNIQUE NOT NULL, created INTEGER NOT NULL, revoked INTEGER
);
CREATE TABLE device_libraries (
 device_id TEXT NOT NULL REFERENCES devices(id), library_id TEXT NOT NULL REFERENCES libraries(id),
 PRIMARY KEY(device_id,library_id)
);
CREATE TABLE pairing_challenges (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, source_ip TEXT NOT NULL, code TEXT NOT NULL,
 secret_hash BLOB NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL,
 viewer_id TEXT REFERENCES viewers(id), device_id TEXT, exchanged INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE pairing_libraries (
 pairing_id TEXT NOT NULL REFERENCES pairing_challenges(id) ON DELETE CASCADE,
 library_id TEXT NOT NULL REFERENCES libraries(id), PRIMARY KEY(pairing_id,library_id)
);
CREATE TABLE play_sessions (
 issued_order INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT UNIQUE NOT NULL,
 device_id TEXT NOT NULL, viewer_id TEXT NOT NULL, item_id TEXT NOT NULL REFERENCES items(id),
 media_revision TEXT NOT NULL, issued INTEGER NOT NULL, activity INTEGER NOT NULL,
 closed INTEGER, close_reason TEXT NOT NULL DEFAULT '', last_seq INTEGER NOT NULL DEFAULT 0,
 position INTEGER NOT NULL DEFAULT 0, paused INTEGER NOT NULL DEFAULT 0,
 observed INTEGER NOT NULL DEFAULT 0, above INTEGER NOT NULL DEFAULT 0,
 duration INTEGER, whole_file INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX session_viewer_item ON play_sessions(viewer_id,item_id,issued_order);
CREATE INDEX session_device ON play_sessions(device_id,closed);
CREATE TABLE session_items (
 session_id TEXT NOT NULL REFERENCES play_sessions(id) ON DELETE CASCADE,
 item_id TEXT NOT NULL REFERENCES items(id), PRIMARY KEY(session_id,item_id)
);
CREATE TABLE progress (
 viewer_id TEXT NOT NULL, item_id TEXT NOT NULL REFERENCES items(id), watched INTEGER NOT NULL,
 resume INTEGER NOT NULL, last_played INTEGER, watched_at INTEGER,
 PRIMARY KEY(viewer_id,item_id)
);
CREATE TABLE processed_events (
 device_id TEXT NOT NULL, event_id TEXT NOT NULL, session_id TEXT REFERENCES play_sessions(id) ON DELETE CASCADE,
 sequence INTEGER, created INTEGER NOT NULL, fingerprint TEXT NOT NULL, ack TEXT NOT NULL,
 PRIMARY KEY(device_id,event_id)
);
CREATE UNIQUE INDEX accepted_sequence ON processed_events(session_id,sequence) WHERE sequence IS NOT NULL;
`, `
ALTER TABLE libraries ADD COLUMN warning TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN search_title TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN sort_title TEXT NOT NULL DEFAULT '';
CREATE INDEX item_series_order ON items(json_extract(data,'$.numbering.series_id'),order_group,order_number,id)
 WHERE active AND kind='episode' AND json_extract(data,'$.numbering.special')=0;
CREATE INDEX watched_by_viewer ON progress(viewer_id,item_id) WHERE watched;
ALTER TABLE artwork ADD COLUMN size INTEGER;
ALTER TABLE artwork ADD COLUMN mtime INTEGER;
ALTER TABLE artwork ADD COLUMN checked_revision TEXT;
CREATE TABLE probe_failures (
 library_id TEXT NOT NULL REFERENCES libraries(id), path TEXT NOT NULL,
 size INTEGER NOT NULL, mtime INTEGER NOT NULL, attempted INTEGER NOT NULL,
 attempts INTEGER NOT NULL, PRIMARY KEY(library_id,path)
);
CREATE INDEX subtitle_file ON subtitle_links(file_id);
CREATE TABLE old_subtitle_links (
 id TEXT PRIMARY KEY, file_id TEXT NOT NULL REFERENCES files(id), revision TEXT NOT NULL, retired INTEGER NOT NULL
);
CREATE INDEX old_subtitle_retired ON old_subtitle_links(retired);
CREATE INDEX open_session_revision ON play_sessions(media_revision) WHERE closed IS NULL;
INSERT INTO old_subtitle_links SELECT sl.id,sl.file_id,sl.revision,unixepoch() FROM subtitle_links sl
 LEFT JOIN tracks t ON t.id=sl.id WHERE t.id IS NULL;
DELETE FROM subtitle_links WHERE id IN (SELECT id FROM old_subtitle_links);
CREATE TABLE catalogue_version(version INTEGER NOT NULL);
INSERT INTO catalogue_version VALUES(0);
CREATE TABLE item_history (
 item_id TEXT NOT NULL, version INTEGER NOT NULL, changed INTEGER NOT NULL,
 data TEXT NOT NULL, PRIMARY KEY(item_id,version)
);
CREATE TABLE progress_history (
 viewer_id TEXT NOT NULL, item_id TEXT NOT NULL, version INTEGER NOT NULL, changed INTEGER NOT NULL,
 watched INTEGER NOT NULL, resume INTEGER NOT NULL, last_played INTEGER,
 PRIMARY KEY(viewer_id,item_id,version)
);
CREATE INDEX item_history_changed ON item_history(changed);
CREATE INDEX progress_history_changed ON progress_history(changed);
CREATE TRIGGER item_history_update BEFORE UPDATE OF data ON items WHEN old.data<>new.data
BEGIN
 UPDATE catalogue_version SET version=version+1;
 INSERT INTO item_history SELECT old.id,version,unixepoch(),old.data FROM catalogue_version;
END;
CREATE TRIGGER progress_history_insert AFTER INSERT ON progress
BEGIN
 UPDATE catalogue_version SET version=version+1;
 INSERT INTO progress_history SELECT new.viewer_id,new.item_id,version,unixepoch(),0,0,NULL FROM catalogue_version;
END;
CREATE TRIGGER progress_history_update BEFORE UPDATE ON progress
 WHEN (old.watched,old.resume,old.last_played) IS NOT (new.watched,new.resume,new.last_played)
BEGIN
 UPDATE catalogue_version SET version=version+1;
 INSERT INTO progress_history SELECT old.viewer_id,old.item_id,version,unixepoch(),
  old.watched,old.resume,old.last_played FROM catalogue_version;
END;
`, `
ALTER TABLE files ADD COLUMN video_display TEXT;
`, `
ALTER TABLE progress ADD COLUMN local_changed INTEGER;
ALTER TABLE progress ADD COLUMN import_id TEXT;
-- A legacy row with no resume may have been cleared or marked manually.
-- Those writes did not record their time. Protect them as of the upgrade.
UPDATE progress SET local_changed=(unixepoch()+1)*1000000000 WHERE resume=0;
CREATE TABLE progress_imports (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
 viewer_id TEXT NOT NULL REFERENCES viewers(id),
 created INTEGER NOT NULL, fingerprint TEXT NOT NULL, result TEXT NOT NULL,
 applied INTEGER NOT NULL, unmatched INTEGER NOT NULL, rollback TEXT
);
CREATE TABLE progress_import_prior (
 import_id TEXT NOT NULL REFERENCES progress_imports(id),
 item_id TEXT NOT NULL REFERENCES items(id),
 existed INTEGER NOT NULL, watched INTEGER NOT NULL, resume INTEGER NOT NULL,
 last_played INTEGER, watched_at INTEGER, local_changed INTEGER,
 prior_import_id TEXT REFERENCES progress_imports(id),
 PRIMARY KEY(import_id,item_id)
);
CREATE TRIGGER progress_history_delete BEFORE DELETE ON progress
BEGIN
 UPDATE catalogue_version SET version=version+1;
 INSERT INTO progress_history SELECT old.viewer_id,old.item_id,version,unixepoch(),
  old.watched,old.resume,old.last_played FROM catalogue_version;
END;
`, `
CREATE TABLE episode_frames (
 item_id TEXT PRIMARY KEY NOT NULL REFERENCES items(id),
 file_revision TEXT NOT NULL, source_start INTEGER NOT NULL, source_end INTEGER NOT NULL,
 revision TEXT NOT NULL
);
CREATE INDEX episode_frame_candidates ON items(id)
 WHERE active AND kind='episode' AND source_end>source_start AND NOT whole_file AND unplayable='';
`}

func (s *Store) migrate(ctx context.Context) error {
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		return errors.New("enable video database WAL")
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return dbError(err)
		}
		if version > len(migrations) {
			return errors.New("video database is newer than this service")
		}
		for i := version; i < len(migrations); i++ {
			if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
				return dbError(err)
			}
			if i == 1 {
				if err := backfillTitles(ctx, tx); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", i+1)); err != nil {
				return dbError(err)
			}
		}
		return nil
	})
}

func (s *Store) read(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	return fn(tx)
}

func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return dbError(tx.Commit())
}

// SQLite errors can contain database paths or values.
func dbError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return video.ErrNotFound
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("video database operation failed")
	}
}

func encode(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func decode(value string, dst any) error { return dbError(json.Unmarshal([]byte(value), dst)) }

func stamp(t time.Time) int64 { return t.UnixNano() }

func instant(n int64) time.Time { return time.Unix(0, n).UTC() }

func timePtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	return new(instant(n.Int64))
}

func safeRelative(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Clean(name) == name
}

// ResolveLibrary opens a confined root for scanning or media access.
func (s *Store) ResolveLibrary(ctx context.Context, id string) (*os.Root, error) {
	var folder string
	err := s.reader.QueryRowContext(ctx, "SELECT folder FROM libraries WHERE id=? AND configured", id).Scan(&folder)
	if err != nil {
		return nil, dbError(err)
	}
	return s.openLibrary(folder)
}

func (s *Store) openLibrary(folder string) (*os.Root, error) {
	unavailable := video.Unavailable{Reason: "mount_missing"}
	if s.requireMount && !isMount(s.mediaRoot) {
		return nil, unavailable
	}
	media, err := os.OpenRoot(s.mediaRoot)
	if err != nil {
		return nil, rootUnavailable(err)
	}
	defer media.Close()
	entry, err := media.Lstat(folder)
	if err != nil {
		return nil, rootUnavailable(err)
	}
	if !entry.IsDir() {
		return nil, unavailable
	}
	root, err := media.OpenRoot(folder)
	if err != nil {
		return nil, rootUnavailable(err)
	}
	return root, nil
}

func rootUnavailable(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return video.Unavailable{Reason: "share_unreachable"}
	}
	return video.Unavailable{Reason: "mount_missing"}
}

// UniqueLibraries keeps the first configuration for each folder in config order.
func UniqueLibraries(configs []video.LibraryConfig) ([]video.LibraryConfig, map[string][]string) {
	seen := make(map[string]string)
	unique := make([]video.LibraryConfig, 0, len(configs))
	warnings := make(map[string][]string)
	for _, config := range configs {
		if first, ok := seen[config.Folder]; ok {
			warnings[config.Folder] = append(warnings[config.Folder], fmt.Sprintf("Skipped library %q because it shares a folder with %q", config.Name, first))
			continue
		}
		seen[config.Folder] = config.Name
		unique = append(unique, config)
	}
	return unique, warnings
}

func (s *Store) ConfigureLibraries(ctx context.Context, configs []video.LibraryConfig) ([]video.Library, error) {
	configs, warnings := UniqueLibraries(configs)
	for _, config := range configs {
		if strings.TrimSpace(config.Name) == "" || !safeRelative(config.Folder) ||
			filepath.Base(config.Folder) != config.Folder {
			return nil, video.ErrInvalidRequest
		}
		switch config.Kind {
		case video.Movies, video.Series, video.Anime, video.AnimeMovies:
		default:
			return nil, video.ErrInvalidRequest
		}
	}
	result := make([]video.Library, 0, len(configs))
	err := s.write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,folder,kind FROM libraries WHERE configured")
		if err != nil {
			return dbError(err)
		}
		type binding struct {
			id, folder string
			kind       video.LibraryKind
		}
		existing := make(map[string]binding)
		for rows.Next() {
			var b binding
			if err := rows.Scan(&b.id, &b.folder, &b.kind); err != nil {
				rows.Close()
				return dbError(err)
			}
			existing[b.folder] = b
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return dbError(err)
		}
		rows.Close()
		for _, c := range configs {
			b := existing[c.Folder]
			if b.kind != c.Kind {
				continue
			}
			delete(existing, c.Folder)
		}
		for _, b := range existing {
			if _, err := tx.ExecContext(ctx, "UPDATE libraries SET configured=0 WHERE id=?", b.id); err != nil {
				return dbError(err)
			}
		}
		for _, c := range configs {
			warning := strings.Join(warnings[c.Folder], ". ")
			var id string
			err := tx.QueryRowContext(ctx, "SELECT id FROM libraries WHERE configured AND folder=?", c.Folder).Scan(&id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				id = video.NewID("lib")
				_, err = tx.ExecContext(ctx, "INSERT INTO libraries(id,label,kind,folder,warning) VALUES(?,?,?,?,?)", id, c.Name, c.Kind, c.Folder, warning)
			case err == nil:
				_, err = tx.ExecContext(ctx, "UPDATE libraries SET label=?,warning=? WHERE id=? AND (label<>? OR warning<>?)", c.Name, warning, id, c.Name, warning)
			}
			if err != nil {
				return dbError(err)
			}
			result = append(result, video.Library{ID: id, Label: c.Name, Kind: publicKind(c.Kind), Warning: warning})
		}
		return nil
	})
	return result, err
}

func publicKind(k video.LibraryKind) string {
	if k.Films() {
		return "films"
	}
	return "series"
}
