package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
)

const (
	frameBudget  = 64 << 20
	maxFrame     = 2 << 20
	frameTimeout = 20 * time.Second
)

type frameRecord struct {
	fileRevision, revision string
	start, end             sql.NullInt64
}

type frameJob struct {
	itemID string
	file   playbackFile
}

func generatedArtwork(revision string) video.Artwork {
	return video.Artwork{Kind: "primary", Revision: revision, Generated: true}
}

func (s *Store) framePath(revision string) string {
	return filepath.Join(s.framesDir, revision+".jpg")
}

const frameCandidate = `i.active AND i.kind='episode' AND i.source_end>i.source_start
	AND NOT i.whole_file AND i.unplayable='' AND f.active AND f.library_id=i.library_id AND l.configured`

func (s *Store) frameJobs(ctx context.Context, after string) ([]frameJob, error) {
	var jobs []frameJob
	err := s.read(ctx, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, `
			SELECT i.id,l.folder,f.path,f.revision,f.size,f.mtime,i.source_start,i.source_end,f.probe,f.video_display
			FROM items i JOIN files f ON f.id=i.file_id JOIN libraries l ON l.id=i.library_id
			WHERE i.id>? AND `+frameCandidate+` AND l.state='ok'
				AND NOT EXISTS (SELECT 1 FROM artwork WHERE item_id=i.id AND kind='primary')
				AND NOT EXISTS (SELECT 1 FROM episode_frames e WHERE e.item_id=i.id AND e.file_revision=f.revision
					AND (e.revision='' OR (e.source_start=i.source_start AND e.source_end=i.source_end)))
			ORDER BY i.id LIMIT 32
		`, []any{after}, func(rows *sql.Rows) error {
			var j frameJob
			var probe string
			var display sql.NullString
			f := &j.file
			if err := rows.Scan(&j.itemID, &f.folder, &f.path, &f.revision, &f.fingerprint.Size, &f.fingerprint.MTime,
				&f.start, &f.end, &probe, &display); err != nil {
				return dbError(err)
			}
			var err error
			f.probe, err = decodeProbe(probe, display)
			jobs = append(jobs, j)
			return err
		})
	})
	return jobs, err
}

func (j frameJob) sdr() bool {
	probe := j.file.probe
	if probe.Media == nil || probe.Media.Video == nil {
		return false
	}
	if hdr := probe.Media.Video.HDRFormat; hdr != "" && hdr != "sdr" {
		return false
	}
	if d := probe.VideoDisplay; d != nil && d.ColorTransfer != nil {
		return *d.ColorTransfer != "smpte2084" && *d.ColorTransfer != "arib-std-b67"
	}
	return true
}

type frameBuffer struct{ buf bytes.Buffer }

func (b *frameBuffer) Write(p []byte) (int, error) {
	if len(p) > maxFrame-b.buf.Len() {
		return 0, errors.New("video frame exceeds size limit")
	}
	return b.buf.Write(p)
}

func (s *Store) captureFrame(ctx context.Context, job frameJob, grabber meta.FrameGrabber) ([]byte, bool) {
	f := job.file
	file, err := s.openMedia(f)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	seek := f.start.Int64 + (f.end.Int64-f.start.Int64)/3
	attempt, cancel := context.WithTimeout(ctx, frameTimeout)
	defer cancel()
	var out frameBuffer
	interval := meta.FrameInterval{StartMS: f.start.Int64, SeekMS: seek, EndMS: f.end.Int64}
	if display := f.probe.VideoDisplay; display != nil && display.Width != nil {
		interval.Width = *display.Width
	}
	err = grabber.GrabFrame(attempt, file, interval, &out)
	if attempt.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, meta.ErrFrameUnavailable) {
		return nil, false
	}
	if err != nil {
		return nil, true
	}
	info, err := file.Stat()
	if err != nil || info.Size() != f.fingerprint.Size || info.ModTime().UnixNano() != f.fingerprint.MTime {
		return nil, false
	}
	data := out.buf.Bytes()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 1280 || cfg.Height > 2560 || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return nil, true
	}
	return data, true
}

// GenerateFrames is called by the scanner's single background worker.
func (s *Store) GenerateFrames(ctx context.Context, grabber meta.FrameGrabber) error {
	used, err := s.cleanFrames(ctx)
	if err != nil {
		return err
	}
	after := ""
	for used+maxFrame <= frameBudget {
		jobs, err := s.frameJobs(ctx, after)
		if err != nil || len(jobs) == 0 {
			return err
		}
		for _, job := range jobs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if used+maxFrame > frameBudget {
				return nil
			}
			after = job.itemID
			if !job.sdr() {
				continue
			}
			data, attempted := s.captureFrame(ctx, job, grabber)
			if err := ctx.Err(); err != nil {
				return err
			}
			if !attempted {
				continue
			}
			size, err := s.saveFrame(ctx, job, data)
			if err != nil {
				return err
			}
			used += int64(size)
		}
	}
	return nil
}

func (s *Store) saveFrame(ctx context.Context, job frameJob, data []byte) (int, error) {
	f := job.file
	revision := ""
	if len(data) != 0 {
		revision = video.Revision("ar", []any{job.itemID, f.revision, f.start.Int64, f.end.Int64, sha256.Sum256(data)})
		if err := s.writeFrameFile(revision, data); err != nil {
			return 0, err
		}
	}
	saved := false
	err := s.write(ctx, func(tx *sql.Tx) error {
		var raw, library string
		err := tx.QueryRowContext(ctx, `
			SELECT i.data,i.library_id FROM items i JOIN files f ON f.id=i.file_id JOIN libraries l ON l.id=i.library_id
			WHERE i.id=? AND f.revision=? AND i.source_start=? AND i.source_end=? AND `+frameCandidate+`
				AND NOT EXISTS (SELECT 1 FROM artwork WHERE item_id=i.id AND kind='primary')
		`, job.itemID, f.revision, f.start, f.end).Scan(&raw, &library)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return dbError(err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO episode_frames(item_id,file_revision,source_start,source_end,revision) VALUES(?,?,?,?,?)
			ON CONFLICT(item_id) DO UPDATE SET file_revision=excluded.file_revision,source_start=excluded.source_start,
				source_end=excluded.source_end,revision=excluded.revision
		`, job.itemID, f.revision, f.start, f.end, revision); err != nil {
			return dbError(err)
		}
		saved = true
		if revision == "" {
			return nil
		}
		var item video.Item
		if err := decode(raw, &item); err != nil {
			return err
		}
		item.Artwork = slices.Insert(item.Artwork, 0, generatedArtwork(revision))
		if _, err := tx.ExecContext(ctx, "UPDATE items SET data=? WHERE id=?", encode(item), job.itemID); err != nil {
			return dbError(err)
		}
		_, err = tx.ExecContext(ctx, "UPDATE libraries SET snapshot=? WHERE id=?", video.NewID("cs"), library)
		return dbError(err)
	})
	if revision != "" && (err != nil || !saved) {
		_ = os.Remove(s.framePath(revision))
		return 0, err
	}
	return len(data), err
}

func (s *Store) writeFrameFile(revision string, data []byte) error {
	file, err := os.CreateTemp(s.framesDir, ".pending-")
	if err != nil {
		return errors.New("create video frame")
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if errors.Join(writeErr, file.Sync(), file.Close()) != nil || os.Rename(file.Name(), s.framePath(revision)) != nil {
		return errors.New("store video frame")
	}
	return nil
}

func (s *Store) cleanFrames(ctx context.Context) (int64, error) {
	if err := os.MkdirAll(s.framesDir, 0700); err != nil {
		return 0, errors.New("open video frames directory")
	}
	live := map[string]string{}
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM episode_frames AS e WHERE NOT EXISTS (
				SELECT 1 FROM items i JOIN files f ON f.id=i.file_id JOIN libraries l ON l.id=i.library_id
				WHERE i.id=e.item_id AND f.revision=e.file_revision AND
					(e.revision='' OR (i.source_start=e.source_start AND i.source_end=e.source_end AND `+frameCandidate+`
						AND NOT EXISTS (SELECT 1 FROM artwork WHERE item_id=i.id AND kind='primary')))
			)
		`); err != nil {
			return dbError(err)
		}
		return eachRow(ctx, tx, "SELECT revision,item_id FROM episode_frames WHERE revision<>''", nil, func(rows *sql.Rows) error {
			var revision, id string
			if err := rows.Scan(&revision, &id); err != nil {
				return dbError(err)
			}
			live[revision+".jpg"] = id
			return nil
		})
	})
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(s.framesDir)
	if err != nil {
		return 0, errors.New("list video frames")
	}
	var used int64
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".pending-") &&
			(!strings.HasPrefix(name, "ar_") || !strings.HasSuffix(name, ".jpg")) {
			continue
		}
		if live[name] != "" && entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return 0, errors.New("check video frame size")
			}
			used += info.Size()
			delete(live, name)
		} else if err := os.Remove(filepath.Join(s.framesDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, errors.New("remove stale video frame")
		}
	}
	if len(live) != 0 {
		err = s.forgetMissingFrames(ctx, live)
	}
	return used, err
}

func (s *Store) forgetMissingFrames(ctx context.Context, missing map[string]string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for name, id := range missing {
			revision := strings.TrimSuffix(name, ".jpg")
			if _, err := tx.ExecContext(ctx, "DELETE FROM episode_frames WHERE item_id=? AND revision=?", id, revision); err != nil {
				return dbError(err)
			}
			var library string
			err := tx.QueryRowContext(ctx, `
				UPDATE items SET data=json_remove(data,'$.artwork[0]')
				WHERE id=? AND json_extract(data,'$.artwork[0].generated') AND json_extract(data,'$.artwork[0].revision')=?
				RETURNING library_id
			`, id, revision).Scan(&library)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return dbError(err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE libraries SET snapshot=? WHERE id=?", video.NewID("cs"), library); err != nil {
				return dbError(err)
			}
		}
		return nil
	})
}
