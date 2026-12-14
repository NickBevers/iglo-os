package main

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/store"
)

const (
	mockLightBelow = "A Light Below (2024).mkv"
	mockNorthbound = "Northbound (2023).mkv"
)

func (m *mockVideoImports) seedCatalogue(ctx context.Context) error {
	films := store.ScanUpdate{}
	for _, film := range []struct {
		path, key, title, synopsis string
		year                       int
		runtime                    int64
		genre                      string
		ink                        color.RGBA
	}{
		{mockImportFilm, "mock-film", "Dune: Part Two", "Paul Atreides joins the Fremen on Arrakis.", 2024, 166, "Science fiction", color.RGBA{R: 191, G: 90, B: 36, A: 255}},
		{mockLightBelow, "mock-light", "A Light Below", "A diver follows a light into a flooded city.", 2024, 120, "Mystery", color.RGBA{R: 24, G: 115, B: 134, A: 255}},
		{mockNorthbound, "mock-north", "Northbound", "Two strangers share the last train across the mountains.", 2023, 104, "Drama", color.RGBA{R: 63, G: 105, B: 164, A: 255}},
	} {
		item := store.ScanItem{
			Kind: video.FilmItem, Identity: film.key, Metadata: video.Metadata{
				Title: film.title, Synopsis: &film.synopsis, Year: &film.year,
				DurationMS: new(film.runtime * 60_000), Genres: []string{film.genre},
			},
		}
		art, err := m.mockPoster("movies", film.key, film.ink)
		if err != nil {
			return err
		}
		item.Artwork = art
		films.Files = append(films.Files, mockVideoFile(film.path, item))
	}
	if err := m.store.Publish(ctx, m.libraries[0].ID, films); err != nil {
		return err
	}

	art, err := m.mockPoster("series", "kite", color.RGBA{R: 134, G: 81, B: 145, A: 255})
	if err != nil {
		return err
	}
	series := store.ScanUpdate{
		Parents: []store.ScanItem{
			{Kind: video.SeriesItem, Identity: "mock-series", SeriesKey: "mock-series", Artwork: art,
				Metadata: video.Metadata{Title: "Kite Observatory", Year: new(2025), Genres: []string{"Adventure"},
					Synopsis: new("A mountain weather station begins receiving messages from the future.")}},
			{Kind: video.SeasonItem, Identity: "mock-season", SeriesKey: "mock-series", SeasonKey: "mock-season",
				Season: new(1), Metadata: video.Metadata{Title: "Season 1"}},
			{Kind: video.SeasonItem, Identity: "mock-season-2", SeriesKey: "mock-series", SeasonKey: "mock-season-2",
				Season: new(2), Metadata: video.Metadata{Title: "Season 2"}},
		},
		Files: []store.ScanFile{
			mockVideoFile(mockImportEpisode, mockVideoEpisode("mock-episode", "The Arrival", "mock-season", 1, 1)),
			mockVideoFile("Kite Observatory/Season 1/Kite Observatory S01E02.mkv",
				mockVideoEpisode("mock-episode-2", "The Signal", "mock-season", 1, 2)),
			mockVideoFile("Kite Observatory/Season 2/Kite Observatory S02E01.mkv",
				mockVideoEpisode("mock-episode-3", "The Return", "mock-season-2", 2, 1)),
		},
	}
	return m.store.Publish(ctx, m.libraries[1].ID, series)
}

func mockVideoEpisode(id, title, seasonKey string, season, episode int) store.ScanItem {
	return store.ScanItem{
		Kind: video.EpisodeItem, Identity: id, SeriesKey: "mock-series", SeasonKey: seasonKey,
		Season: &season, Episode: &episode,
		Metadata: video.Metadata{Title: title, DurationMS: new(int64(24 * 60_000))},
	}
}

func mockVideoFile(path string, item store.ScanItem) store.ScanFile {
	return store.ScanFile{
		Path: path, Identity: item.Identity, Items: []store.ScanItem{item},
		Probe: meta.ProbeResult{Media: &video.Media{
			Container: "matroska", DurationMS: item.Metadata.DurationMS, Video: &video.Video{Codec: "h264"},
		}},
	}
}

func (m *mockVideoImports) mockPoster(folder, key string, ink color.RGBA) ([]meta.LocalArt, error) {
	dir := filepath.Join(m.dir, folder)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	name := key + ".jpg"
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	poster := image.NewRGBA(image.Rect(0, 0, 400, 600))
	for y := range 600 {
		for x := range 400 {
			light := 20 + (599-y)/5
			if dx, dy := x-205, y-205; dx*dx+dy*dy < 85*85 {
				light += 100
			}
			poster.SetRGBA(x, y, color.RGBA{
				R: uint8(int(ink.R) * light / 255), G: uint8(int(ink.G) * light / 255), B: uint8(int(ink.B) * light / 255), A: 255,
			})
		}
	}
	err = jpeg.Encode(file, poster, nil)
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return meta.Artwork(root, []string{name}, nil)
}
