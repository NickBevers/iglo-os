package store

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/meta"
)

func TestImportPreviewApplyReplayAndRollback(t *testing.T) {
	s, scope, library, _ := queryFixture(t, 4)
	ctx := t.Context()
	viewer, err := s.SaveViewer(ctx, "", "Viewer", scope.LibraryIDs)
	if err != nil {
		t.Fatal(err)
	}
	scope.ViewerID = viewer.ID
	page, err := s.Browse(ctx, scope, library, "", PageRequest{})
	if err != nil || len(page.Items) != 4 {
		t.Fatalf("browse: %+v, %v", page, err)
	}
	prior, deleted, kept, newer := page.Items[0].ID, page.Items[1].ID, page.Items[2].ID, page.Items[3].ID
	source := time.Now().UTC().Add(-time.Hour)
	old := savedProgress{ViewerState: video.ViewerState{ResumeMS: 70_000, LastPlayedAt: new(source.Add(-time.Hour))}}
	if err := s.write(ctx, func(tx *sql.Tx) error { return saveProgress(ctx, tx, viewer.ID, prior, old) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkWatched(ctx, scope, newer, "marked-newer", false); err != nil {
		t.Fatal(err)
	}

	input := video.ImportInput{ViewerID: viewer.ID, Entries: []video.ImportEntry{
		{SourceItemID: "prior", Path: "films/00.mkv", Played: true, LastPlayedAt: &source},
		{SourceItemID: "deleted", Path: "films/01.mkv", PositionMS: 230_000, LastPlayedAt: &source},
		{SourceItemID: "kept", Path: "films/02.mkv", Played: true},
		{SourceItemID: "newer", Path: "films/03.mkv", Played: true, LastPlayedAt: &source},
		{SourceItemID: "missing", Path: "films/missing.mkv", Played: true, LastPlayedAt: &source},
		{SourceItemID: "unmappable", Path: "../films/00.mkv", Played: true, LastPlayedAt: &source},
	}}
	snapshot := func() (version, rows int) {
		t.Helper()
		err := s.reader.QueryRowContext(ctx, "SELECT version,(SELECT count(*) FROM progress) FROM catalogue_version").
			Scan(&version, &rows)
		if err != nil {
			t.Fatal(err)
		}
		return version, rows
	}
	beforeVersion, beforeRows := snapshot()
	preview, err := s.PreviewImport(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, match := range preview.Matched {
		actions[match.SourceItemID] = match.Action
	}
	if !reflect.DeepEqual(actions, map[string]string{
		"prior": "mark_watched", "deleted": "set_resume", "kept": "mark_watched", "newer": "skip_local_newer",
	}) || !reflect.DeepEqual(preview.Unmatched, []video.ImportMiss{
		{SourceItemID: "missing", Reason: "file_not_indexed"},
		{SourceItemID: "unmappable", Reason: "path_unmappable"},
	}) {
		t.Fatalf("preview = %+v", preview)
	}
	if v, n := snapshot(); v != beforeVersion || n != beforeRows {
		t.Fatalf("preview wrote progress: version %d rows %d", v, n)
	}
	history, err := s.Imports(ctx, 0)
	if err != nil || len(history.Items) != 0 {
		t.Fatalf("preview wrote a batch: %+v, %v", history, err)
	}

	request := video.ImportRequest{ImportID: "import_one", ViewerID: viewer.ID, Entries: input.Entries}
	applied, err := s.ApplyImport(ctx, request)
	if err != nil || applied.Applied != 3 || !reflect.DeepEqual(applied.ImportPreview, preview) {
		t.Fatalf("apply = %+v, %v", applied, err)
	}
	appliedVersion, appliedRows := snapshot()
	if appliedVersion <= beforeVersion || appliedRows != beforeRows+2 {
		t.Fatalf("apply version %d rows %d", appliedVersion, appliedRows)
	}
	state := func(id string) savedProgress {
		t.Helper()
		var p savedProgress
		if err := s.read(ctx, func(tx *sql.Tx) error {
			var err error
			p, err = readProgress(ctx, tx, viewer.ID, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := state(deleted); p.ResumeMS != 230_000 || p.Watched || !p.LastPlayedAt.Equal(source) {
		t.Fatalf("resume state = %+v", p)
	}
	if p := state(newer); p.Watched || !p.localChanged.Valid {
		t.Fatalf("newer manual state = %+v", p)
	}

	replay, err := s.ApplyImport(ctx, request)
	if err != nil || !reflect.DeepEqual(replay, applied) {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if v, n := snapshot(); v != appliedVersion || n != appliedRows {
		t.Fatalf("replay wrote progress: version %d rows %d", v, n)
	}
	conflict := request
	conflict.Entries = append([]video.ImportEntry(nil), request.Entries...)
	conflict.Entries[0].Path = "films/replaced.mkv"
	if _, err := s.ApplyImport(ctx, conflict); !errors.Is(err, video.ErrImportConflict) {
		t.Fatalf("conflict = %v", err)
	}
	// A repeated manual watch confirms the same visible value after the import.
	if _, err := s.MarkWatched(ctx, scope, kept, "marked-after", true); err != nil {
		t.Fatal(err)
	}
	undone, err := s.RollbackImport(ctx, request.ImportID)
	if err != nil || undone.Restored != 2 || !reflect.DeepEqual(undone.Kept, []string{kept}) {
		t.Fatalf("rollback = %+v, %v", undone, err)
	}
	if p := state(prior); !reflect.DeepEqual(p.ViewerState, old.ViewerState) || p.importID.Valid {
		t.Fatalf("restored prior = %+v", p)
	}
	if p := state(deleted); p.exists {
		t.Fatalf("new progress remains: %+v", p)
	}
	if p := state(kept); !p.Watched || !p.localChanged.Valid {
		t.Fatalf("later progress = %+v", p)
	}
	if v, _ := snapshot(); v <= appliedVersion {
		t.Fatalf("rollback revision = %d, apply revision = %d", v, appliedVersion)
	}
	if replay, err := s.RollbackImport(ctx, request.ImportID); err != nil || !reflect.DeepEqual(replay, undone) {
		t.Fatalf("rollback replay = %+v, %v", replay, err)
	}
	if replay, err := s.ApplyImport(ctx, request); err != nil || !reflect.DeepEqual(replay, applied) || state(deleted).exists {
		t.Fatalf("apply replay after rollback = %+v, %v", replay, err)
	}
	history, err = s.Imports(ctx, 0)
	if err != nil || len(history.Items) != 1 || history.Items[0].Applied != 3 ||
		history.Items[0].Rollback == nil || history.Items[0].Rollback.Kept != 1 {
		t.Fatalf("history = %+v, %v", history, err)
	}
}

func TestImportMultiEpisodeAndAbsoluteAnime(t *testing.T) {
	s, _, _, _ := queryFixture(t, 0)
	ctx := t.Context()
	libraries, err := s.ConfigureLibraries(ctx, []video.LibraryConfig{{Name: "Anime", Folder: "Anime", Kind: video.Anime}})
	if err != nil {
		t.Fatal(err)
	}
	library := libraries[0].ID
	const filename = "Observatory/Observatory - 99-100.mkv"
	episode := func(number int, title string) ScanItem {
		return ScanItem{Identity: title, Kind: video.EpisodeItem, Metadata: video.Metadata{Title: title},
			SeriesKey: "observatory", SeasonKey: "episodes", Absolute: &number, Synthetic: true}
	}
	update := ScanUpdate{
		Parents: []ScanItem{
			{Identity: "observatory", Kind: video.SeriesItem},
			{Identity: "episodes", Kind: video.SeasonItem, SeriesKey: "observatory", Synthetic: true},
		},
		Files: []ScanFile{{
			Path: filename, Identity: "anime-file", Items: []ScanItem{episode(99, "First"), episode(100, "Second")},
			Probe: meta.ProbeResult{
				Media:      &video.Media{Container: "matroska", DurationMS: new(int64(2_000_000)), Video: &video.Video{Codec: "h264"}},
				Boundaries: []video.Boundary{{StartMS: 0, EndMS: 1_000_000}, {StartMS: 1_000_000, EndMS: 2_000_000}},
			},
		}},
	}
	if err := s.Publish(ctx, library, update); err != nil {
		t.Fatal(err)
	}
	viewer, err := s.SaveViewer(ctx, "", "Anime viewer", []string{library})
	if err != nil {
		t.Fatal(err)
	}
	played := video.ImportEntry{
		SourceItemID: "watched", Path: "Anime/" + filename, Played: true,
		Season: new(1), Episode: new(99), EpisodeEnd: new(100),
	}
	preview, err := s.PreviewImport(ctx, video.ImportInput{ViewerID: viewer.ID, Entries: []video.ImportEntry{played}})
	if err != nil || len(preview.Matched) != 2 {
		t.Fatalf("watched preview: %+v, %v", preview, err)
	}
	scope := Scope{ViewerID: viewer.ID, LibraryIDs: []string{library}}
	for i, match := range preview.Matched {
		detail, err := s.Item(ctx, scope, match.ItemID)
		if err != nil || detail.Item.Numbering == nil || detail.Item.Numbering.Absolute == nil ||
			*detail.Item.Numbering.Absolute != 99+i || match.Action != "mark_watched" {
			t.Fatalf("matched episode %d: %+v, %v", i, detail, err)
		}
	}
	resume := video.ImportEntry{SourceItemID: "resume", Path: played.Path, PositionMS: 1_240_000, Episode: new(100)}
	applied, err := s.ApplyImport(ctx, video.ImportRequest{ImportID: "anime", ViewerID: viewer.ID, Entries: []video.ImportEntry{resume}})
	if err != nil || applied.Applied != 1 || applied.Matched[0].ItemID != preview.Matched[1].ItemID {
		t.Fatalf("resume import: %+v, %v", applied, err)
	}
	home, err := s.ContinueWatching(ctx, scope, PageRequest{})
	if err != nil || len(home.Items) != 1 || home.Items[0].Viewer.ResumeMS != 240_000 {
		t.Fatalf("continue watching: %+v, %v", home, err)
	}
	if _, err := s.RollbackImport(ctx, "anime"); err != nil {
		t.Fatal(err)
	}
	home, err = s.ContinueWatching(ctx, scope, PageRequest{})
	if err != nil || len(home.Items) != 0 {
		t.Fatalf("continue watching after undo: %+v, %v", home, err)
	}
	other, err := s.SaveViewer(ctx, "", "Viewer without anime", nil)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = s.PreviewImport(ctx, video.ImportInput{ViewerID: other.ID, Entries: []video.ImportEntry{played}})
	if err != nil || len(preview.Unmatched) != 1 || preview.Unmatched[0].Reason != "library_not_allowed" {
		t.Fatalf("restricted preview: %+v, %v", preview, err)
	}
}

func TestStackedImportRollback(t *testing.T) {
	for _, order := range [][]string{{"first", "second"}, {"second", "first"}} {
		t.Run(order[0]+"_then_"+order[1], func(t *testing.T) {
			s, scope, library, _ := queryFixture(t, 1)
			ctx := t.Context()
			viewer, err := s.SaveViewer(ctx, "", "Viewer", scope.LibraryIDs)
			if err != nil {
				t.Fatal(err)
			}
			scope.ViewerID = viewer.ID
			page, err := s.Browse(ctx, scope, library, "", PageRequest{})
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("browse: %+v, %v", page, err)
			}
			itemID := page.Items[0].ID
			now := time.Now().UTC()
			original := savedProgress{ViewerState: video.ViewerState{
				ResumeMS: 70_000, LastPlayedAt: new(now.Add(-3 * time.Hour)),
			}}
			if err := s.write(ctx, func(tx *sql.Tx) error { return saveProgress(ctx, tx, viewer.ID, itemID, original) }); err != nil {
				t.Fatal(err)
			}
			first := video.ImportEntry{
				SourceItemID: "source", Path: "films/00.mkv", PositionMS: 80_000,
				LastPlayedAt: new(now.Add(-2 * time.Hour)),
			}
			second := first
			second.PositionMS = 90_000
			second.LastPlayedAt = new(now.Add(-time.Hour))
			for _, batch := range []struct {
				id    string
				entry video.ImportEntry
			}{{"first", first}, {"second", second}} {
				result, err := s.ApplyImport(ctx, video.ImportRequest{
					ImportID: batch.id, ViewerID: viewer.ID, Entries: []video.ImportEntry{batch.entry},
				})
				if err != nil || result.Applied != 1 {
					t.Fatalf("apply %s: %+v, %v", batch.id, result, err)
				}
			}

			undo, err := s.RollbackImport(ctx, order[0])
			if err != nil {
				t.Fatal(err)
			}
			if order[0] == "first" {
				if undo.Restored != 0 || !reflect.DeepEqual(undo.Kept, []string{itemID}) {
					t.Fatalf("undo with later batch: %+v", undo)
				}
			} else if undo.Restored != 1 || len(undo.Kept) != 0 {
				t.Fatalf("undo latest batch: %+v", undo)
			}
			detail, err := s.Item(ctx, scope, itemID)
			wantIntermediate := first.PositionMS
			if order[0] == "first" {
				wantIntermediate = second.PositionMS
			}
			if err != nil || detail.Item.Viewer == nil || detail.Item.Viewer.ResumeMS != wantIntermediate {
				t.Fatalf("intermediate progress: %+v, %v", detail.Item.Viewer, err)
			}
			final, err := s.RollbackImport(ctx, order[1])
			if err != nil || final.Restored != 1 || len(final.Kept) != 0 {
				t.Fatalf("undo remaining batch: %+v, %v", final, err)
			}
			detail, err = s.Item(ctx, scope, itemID)
			if err != nil || !reflect.DeepEqual(detail.Item.Viewer, &original.ViewerState) {
				t.Fatalf("restored original progress: %+v, %v", detail.Item.Viewer, err)
			}
			replay, err := s.RollbackImport(ctx, order[0])
			if err != nil || !reflect.DeepEqual(replay, undo) {
				t.Fatalf("undo replay: %+v, %v", replay, err)
			}
		})
	}
}

func TestImportHistoryCursorSurvivesVacuum(t *testing.T) {
	s, _, _, _ := queryFixture(t, 0)
	ctx := t.Context()
	viewer, err := s.SaveViewer(ctx, "", "Viewer", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 55; i++ {
		_, err := s.ApplyImport(ctx, video.ImportRequest{
			ImportID: fmt.Sprintf("batch_%02d", i), ViewerID: viewer.ID, Entries: []video.ImportEntry{},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM progress_imports WHERE id='batch_03'"); err != nil {
		t.Fatal(err)
	}
	first, err := s.Imports(ctx, 0)
	if err != nil || len(first.Items) != 50 || first.Items[49].ImportID != "batch_06" || first.NextBefore == 0 {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
		t.Fatal(err)
	}
	last, err := s.Imports(ctx, first.NextBefore)
	if err != nil || len(last.Items) != 4 || last.Items[0].ImportID != "batch_05" ||
		last.Items[3].ImportID != "batch_01" || last.NextBefore != 0 {
		t.Fatalf("last page: %+v, %v", last, err)
	}
}
