package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"iglo/internal/video"
)

func queryFixture(t *testing.T, count int) (*Store, Scope, string, ScanUpdate) {
	t.Helper()
	ctx := t.Context()
	s, err := Open(ctx, Options{DatabasePath: filepath.Join(t.TempDir(), "video.sqlite"), MediaRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	libraries, err := s.ConfigureLibraries(ctx, []video.LibraryConfig{{Name: "Films", Folder: "films", Kind: video.Movies}})
	if err != nil {
		t.Fatal(err)
	}
	library := libraries[0].ID
	update := ScanUpdate{}
	for i := range count {
		title := fmt.Sprintf("Élan %02d", i)
		update.Files = append(update.Files, ScanFile{Path: fmt.Sprintf("%02d.mkv", i), Identity: title,
			Items: []ScanItem{{Identity: title, Kind: video.FilmItem, Metadata: video.Metadata{Title: title}}}})
	}
	if err := s.Publish(ctx, library, update); err != nil {
		t.Fatal(err)
	}
	return s, Scope{DeviceID: "device", ViewerID: "viewer", LibraryIDs: []string{library}}, library, update
}

func TestCursorKeepsRetiredRowsAndHistoricalMetadata(t *testing.T) {
	s, scope, library, update := queryFixture(t, 3)
	ctx := t.Context()
	first, err := s.Search(ctx, scope, "elan", PageRequest{Limit: 1})
	if err != nil || len(first.Items) != 1 || first.Items[0].Title != "Élan 00" || first.NextCursor == nil {
		t.Fatalf("first page %+v, %v", first, err)
	}
	items, err := s.Browse(ctx, scope, library, "", PageRequest{})
	if err != nil || len(items.Items) != 3 {
		t.Fatalf("browse %+v, %v", items, err)
	}
	second := items.Items[1]
	if _, err := s.MarkWatched(ctx, scope, second.ID, "watched", true); err != nil {
		t.Fatal(err)
	}
	update.Files[1].Items[0].Metadata.Title = "Changed"
	update.Files = update.Files[:2]
	if err := s.Publish(ctx, library, update); err != nil {
		t.Fatal(err)
	}

	page, err := s.Search(ctx, scope, "elan", PageRequest{Limit: 1, Cursor: *first.NextCursor})
	if err != nil || len(page.Items) != 1 || page.Items[0].Title != second.Title ||
		page.Items[0].Revision != second.Revision || page.NextCursor == nil {
		t.Fatalf("second page %+v, %v", page, err)
	}
	last, err := s.Search(ctx, scope, "elan", PageRequest{Limit: 1, Cursor: *page.NextCursor})
	if err != nil || len(last.Items) != 1 || last.Items[0].Title != "Élan 02" || last.NextCursor != nil {
		t.Fatalf("last page %+v, %v", last, err)
	}
}

func TestCursorLeaseLimits(t *testing.T) {
	s, scope, library, _ := queryFixture(t, 10)
	ctx := t.Context()
	browse := func(scope Scope, limit int) string {
		t.Helper()
		page, err := s.Browse(ctx, scope, library, "", PageRequest{Limit: limit})
		if err != nil || page.NextCursor == nil {
			t.Fatalf("lease page %+v, %v", page, err)
		}
		return *page.NextCursor
	}
	oldest := browse(scope, 1)
	for limit := 2; limit <= 9; limit++ {
		browse(scope, limit)
	}
	if _, err := s.Browse(ctx, scope, library, "", PageRequest{Limit: 1, Cursor: oldest}); !errors.Is(err, video.ErrCursorExpired) {
		t.Fatalf("oldest device lease: %v", err)
	}

	oldScope := scope
	oldScope.DeviceID = "old-device"
	oldest = browse(oldScope, 1)
	for i := range 32 {
		scope.DeviceID = fmt.Sprint(i)
		browse(scope, 1)
	}
	if _, err := s.Browse(ctx, oldScope, library, "", PageRequest{Limit: 1, Cursor: oldest}); !errors.Is(err, video.ErrCursorExpired) {
		t.Fatalf("oldest global lease: %v", err)
	}
}

func TestCatalogueReadDuringWriteTransaction(t *testing.T) {
	s, scope, library, _ := queryFixture(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE items SET active=0 WHERE library_id=?", library); err != nil {
			return err
		}
		page, err := s.Browse(ctx, scope, library, "", PageRequest{})
		if err != nil || len(page.Items) != 1 {
			return fmt.Errorf("read during write returned %+v, %w", page, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProbeBackoffSchedule(t *testing.T) {
	s, _, library, _ := queryFixture(t, 0)
	ctx := t.Context()
	fp := Fingerprint{Size: 10, MTime: 50}
	at := time.Now()
	for _, delay := range []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour} {
		if err := s.RecordProbeAttempt(ctx, library, "film.mkv", fp, at, true); err != nil {
			t.Fatal(err)
		}
		failed, pending, err := s.ProbeRetryPending(ctx, library, "film.mkv", fp, at.Add(delay-time.Nanosecond))
		if err != nil || !failed || !pending {
			t.Fatalf("before %v retry: %v, %v, %v", delay, failed, pending, err)
		}
		at = at.Add(delay)
		failed, pending, err = s.ProbeRetryPending(ctx, library, "film.mkv", fp, at)
		if err != nil || !failed || pending {
			t.Fatalf("at %v retry: %v, %v, %v", delay, failed, pending, err)
		}
	}
	fp.MTime++
	failed, pending, err := s.ProbeRetryPending(ctx, library, "film.mkv", fp, at)
	if err != nil || failed || pending {
		t.Fatalf("new fingerprint backoff: %v, %v, %v", failed, pending, err)
	}
}

func TestCursorLeasePoolsKeepControlAndDevicesIndependent(t *testing.T) {
	s, device, library, _ := queryFixture(t, 12)
	control := device
	control.DeviceID = ""
	ctx := t.Context()
	first := func(scope Scope, limit int) *string {
		t.Helper()
		page, err := s.Browse(ctx, scope, library, "", PageRequest{Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return page.NextCursor
	}
	check := func(scope Scope, limit int, cursor *string, want error) {
		t.Helper()
		if cursor == nil {
			t.Fatal("expected a cursor for a multi-page list")
		}
		_, err := s.Browse(ctx, scope, library, "", PageRequest{Limit: limit, Cursor: *cursor})
		if !errors.Is(err, want) {
			t.Fatalf("cursor error %v, want %v", err, want)
		}
	}

	tvCursor := first(device, 1)
	for i := range 31 {
		other := device
		other.DeviceID = fmt.Sprint(i)
		first(other, 1)
	}
	oldControl := first(control, 1)
	for limit := 2; limit <= 8; limit++ {
		first(control, limit)
	}
	for limit := 12; limit <= 100; limit++ {
		if cursor := first(control, limit); cursor != nil {
			t.Fatal("a list that fits in one page returned a cursor")
		}
	}
	check(control, 1, oldControl, nil)
	newControl := first(control, 9)
	check(control, 1, oldControl, video.ErrCursorExpired)
	check(device, 1, tvCursor, nil)

	other := device
	other.DeviceID = "another TV"
	first(other, 1)
	check(device, 1, tvCursor, video.ErrCursorExpired)
	check(control, 9, newControl, nil)
	if len(s.firstPages) != 40 {
		t.Fatalf("got %d leases, want 32 device leases and 8 control leases", len(s.firstPages))
	}
}
