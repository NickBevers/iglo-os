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
	if err := m.seedCatalogue(ctx); err != nil {
		return nil, viewer, err
	}
	m.libraries, err = m.store.LibraryStatus(ctx)
	if err != nil {
		return nil, viewer, err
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
