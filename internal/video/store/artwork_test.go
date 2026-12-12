package store

import (
	"errors"
	"path/filepath"
	"testing"

	"iglo/internal/video"
	"iglo/internal/video/meta"
)

func TestArtworkRejectsAncestorsInAnotherLibrary(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, Options{DatabasePath: filepath.Join(t.TempDir(), "video.sqlite"), MediaRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	libraries, err := s.ConfigureLibraries(ctx, []video.LibraryConfig{
		{Name: "First", Folder: "first", Kind: video.Series},
		{Name: "Second", Folder: "second", Kind: video.Series},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, second := libraries[0].ID, libraries[1].ID
	update := ScanUpdate{
		Parents: []ScanItem{
			{Identity: "show", Kind: video.SeriesItem, Metadata: video.Metadata{Title: "Show"}},
			{Identity: "season", Kind: video.SeasonItem, SeriesKey: "show", Season: new(1)},
		},
		Files: []ScanFile{{Path: "episode.mkv", Identity: "episode", Items: []ScanItem{{
			Identity: "episode", Kind: video.EpisodeItem, Metadata: video.Metadata{Title: "Episode"},
			SeriesKey: "show", SeasonKey: "season", Season: new(1), Episode: new(1),
		}}}},
	}
	if err := s.Publish(ctx, first, update); err != nil {
		t.Fatal(err)
	}
	update.Parents[0].Artwork = []meta.LocalArt{
		{Artwork: video.Artwork{Kind: "backdrop", Revision: "series-art"}, Path: "fanart.jpg"},
	}
	update.Parents[1].Artwork = []meta.LocalArt{
		{Artwork: video.Artwork{Kind: "primary", Revision: "season-art"}, Path: "poster.jpg"},
	}
	if err := s.Publish(ctx, second, update); err != nil {
		t.Fatal(err)
	}

	var firstSeries, firstEpisode, secondSeries, secondSeason string
	for _, row := range []struct {
		library string
		kind    video.ItemKind
		id      *string
	}{
		{first, video.SeriesItem, &firstSeries}, {first, video.EpisodeItem, &firstEpisode},
		{second, video.SeriesItem, &secondSeries}, {second, video.SeasonItem, &secondSeason},
	} {
		if err := s.db.QueryRowContext(ctx, "SELECT id FROM items WHERE library_id=? AND kind=?", row.library, row.kind).Scan(row.id); err != nil {
			t.Fatal(err)
		}
	}
	for _, series := range []string{secondSeries, firstSeries} {
		// Make the numbering point to foreign ancestors. A scan only links items in its own library.
		if _, err := s.db.ExecContext(ctx, `
			UPDATE items SET data=json_set(data,'$.numbering.series_id',?,'$.numbering.season_id',?) WHERE id=?
		`, series, secondSeason, firstEpisode); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, "UPDATE items SET data=json_set(data,'$.numbering.series_id',?) WHERE id=?", series, secondSeason); err != nil {
			t.Fatal(err)
		}
		for _, ids := range [][]string{{first}, {first, second}} {
			scope := Scope{DeviceID: "device", ViewerID: "viewer", LibraryIDs: ids}
			detail, err := s.Item(ctx, scope, firstEpisode)
			if err != nil || len(detail.Item.Artwork) != 0 {
				t.Fatalf("detail exposed cross-library artwork: %+v, %v", detail, err)
			}
			if _, err := s.artworkTarget(ctx, scope, firstEpisode, "primary", false); !errors.Is(err, video.ErrArtworkMissing) {
				t.Fatalf("artwork target should be missing, got %v", err)
			}
		}
	}
}
