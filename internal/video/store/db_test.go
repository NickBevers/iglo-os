package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"iglo/internal/video/meta"
)

func TestMigrateVideoDisplay(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "video.sqlite")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, statement := range []string{
		migrations[0], migrations[1], "PRAGMA user_version=2",
		"INSERT INTO libraries(id,label,kind,folder,state) VALUES('library','Films','movies','films','ok')",
		`INSERT INTO files(id,library_id,path,identity,size,mtime,revision,probe,active)
		VALUES('file','library','film.mkv','film',12,34,'revision','{"Media":{"container":"matroska","video":{"codec":"h264"}}}',1)`,
	} {
		if _, err := legacy.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, Options{DatabasePath: path, MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema version = %d, want %d, error = %v", version, len(migrations), err)
	}
	fp := Fingerprint{Size: 12, MTime: 34}
	probe, hit, err := s.CachedProbe(ctx, "library", "film.mkv", fp)
	if err != nil || hit || probe.VideoDisplay != nil ||
		probe.Media == nil || probe.Media.Video == nil || probe.Media.Video.Codec != "h264" {
		t.Fatalf("legacy probe = %+v, hit = %v, error = %v", probe, hit, err)
	}

	for _, display := range []*meta.VideoDisplay{{FrameRate: &meta.FrameRate{Num: 25, Den: 1}}, {}} {
		probe.VideoDisplay = display
		file := ScanFile{Path: "film.mkv", Identity: "film", Fingerprint: fp, Probe: probe}
		if err := s.Publish(ctx, "library", ScanUpdate{Files: []ScanFile{file}}); err != nil {
			t.Fatal(err)
		}
		got, hit, err := s.CachedProbe(ctx, "library", "film.mkv", fp)
		if err != nil || !hit || got.VideoDisplay == nil || encode(got.VideoDisplay) != encode(display) {
			t.Fatalf("refreshed probe = %+v, hit = %v, error = %v", got, hit, err)
		}
	}
}
