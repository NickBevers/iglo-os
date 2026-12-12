package main

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/api"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
	"iglo/internal/videosvc"
)

const (
	mockImportFilm    = "Dune Part Two (2024).mkv"
	mockImportEpisode = "Kite Observatory/Season 1/Kite Observatory S01E01.mkv"
)

type mockVideoImports struct {
	dir       string
	store     *store.Store
	api       *api.Server
	control   http.Handler
	libraries []video.Library
}

func (m *mockVideoImports) close() {
	if m.api != nil {
		_ = m.api.Close()
	}
	if m.store != nil {
		_ = m.store.Close()
	}
	_ = os.RemoveAll(m.dir)
}

// Use the production import handlers and store with a small indexed catalogue.
func newMockVideoImports(credential string) (*mockVideoImports, videosvc.Viewer, error) {
	var viewer videosvc.Viewer
	base, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, viewer, err
	}
	dir, err := os.MkdirTemp(base, "video-import-")
	if err != nil {
		return nil, viewer, err
	}
	m := &mockVideoImports{dir: dir}
	ready := false
	defer func() {
		if !ready {
			m.close()
		}
	}()
	ctx := context.Background()
	dbPath := filepath.Join(dir, "catalogue.sqlite")
	m.store, err = store.Open(ctx, store.Options{DatabasePath: dbPath, MediaRoot: dir})
	if err != nil {
		return nil, viewer, err
	}
	configs := []video.LibraryConfig{
		{Name: "Movies", Kind: video.Movies, Folder: "movies"},
		{Name: "Series", Kind: video.Series, Folder: "series"},
	}
	logger := slog.New(slog.DiscardHandler)
	scanner, err := scan.New(ctx, m.store, meta.NewFFProbe("ffprobe", time.Second, 1), scan.Config{Libraries: configs, Logger: logger})
	if err != nil {
		return nil, viewer, err
	}
	m.libraries, err = m.store.LibraryStatus(ctx)
	if err != nil {
		return nil, viewer, err
	}
	m.libraries[0].ItemCount, m.libraries[1].ItemCount = 24, 12
	entries := []store.ScanFile{
		{Path: mockImportFilm, Identity: "mock-film", Items: []store.ScanItem{
			{Kind: video.FilmItem, Identity: "mock-film", Metadata: video.Metadata{Title: "Dune: Part Two"}},
		}},
		{Path: mockImportEpisode, Identity: "mock-episode", Items: []store.ScanItem{
			{Kind: video.EpisodeItem, Identity: "mock-episode", Metadata: video.Metadata{Title: "The Arrival"},
				SeriesKey: "mock-series", SeasonKey: "mock-season", Season: new(1), Episode: new(1)},
		}},
	}
	for i, entry := range entries {
		update := store.ScanUpdate{Files: []store.ScanFile{entry}}
		if i == 1 {
			update.Parents = []store.ScanItem{
				{Kind: video.SeriesItem, Identity: "mock-series", SeriesKey: "mock-series", Metadata: video.Metadata{Title: "Kite Observatory"}},
				{Kind: video.SeasonItem, Identity: "mock-season", SeriesKey: "mock-series", SeasonKey: "mock-season",
					Season: new(1), Metadata: video.Metadata{Title: "Season 1"}},
			}
		}
		if err := m.store.Publish(ctx, m.libraries[i].ID, update); err != nil {
			return nil, viewer, err
		}
	}
	ids := []string{m.libraries[0].ID, m.libraries[1].ID}
	saved, err := m.store.SaveViewer(ctx, "", "Household", ids)
	if err != nil {
		return nil, viewer, err
	}
	viewer = videosvc.Viewer{ID: saved.ID, Label: saved.Label, LibraryIDs: saved.LibraryIDs}

	var pairingKey [32]byte
	rand.Read(pairingKey[:])
	m.api, err = api.New(api.Config{
		Store: m.store, Scanner: scanner, DatabasePath: dbPath,
		PairingKey: pairingKey, ControlCredential: credential, Logger: logger,
	})
	if err != nil {
		return nil, viewer, err
	}
	m.control = m.api.Control()
	ready = true
	return m, viewer, nil
}
