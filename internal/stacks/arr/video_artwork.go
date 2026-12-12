package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	VideoArtworkEnv         = "IGLO_VIDEO_ARTWORK"
	VideoArtworkRetrySonarr = "IGLO_VIDEO_ARTWORK_RETRY_SONARR"
	VideoArtworkRetryRadarr = "IGLO_VIDEO_ARTWORK_RETRY_RADARR"
	kodiMetadata            = "XbmcMetadata"
)

type VideoArtworkRetry struct {
	Sonarr bool `json:"sonarr,omitempty"`
	Radarr bool `json:"radarr,omitempty"`
}

// VideoArtworkResult is the credential-free reply from iglo-arr to the host.
type VideoArtworkResult struct {
	Enabled bool              `json:"enabled"`
	Warning bool              `json:"warning"`
	Retry   VideoArtworkRetry `json:"retry,omitzero"`
}

// SetVideoArtwork enables Kodi sidecars in both apps and queues backfills
// independently. The returned error is safe to log.
func SetVideoArtwork(ctx context.Context, cfg RescanConfig, retry VideoArtworkRetry) (VideoArtworkResult, error) {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	apps := rescanApps(cfg)
	var group sync.WaitGroup
	var sonarrErr, radarrErr error
	group.Go(func() {
		sonarrErr = apps["sonarr"].setVideoArtwork(ctx, "RescanSeries", retry.Sonarr,
			"seriesMetadata", "episodeMetadata", "seriesImages", "seasonImages", "episodeImages")
	})
	group.Go(func() {
		radarrErr = apps["radarr"].setVideoArtwork(ctx, "RescanMovie", retry.Radarr,
			"movieMetadata", "movieImages")
	})
	group.Wait()
	err := errors.Join(sonarrErr, radarrErr)
	return VideoArtworkResult{
		Enabled: err == nil,
		Warning: err != nil,
		Retry:   VideoArtworkRetry{Sonarr: sonarrErr != nil, Radarr: radarrErr != nil},
	}, err
}

// Checked Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on 2026-12-12.
// MetadataResource exposes enable. XbmcMetadataSettings supplies the fields
// in camel case. Sonarr writes tvshow.nfo, episode NFOs and local series,
// season and episode images. EpisodeImageThumb only adds a URL to the NFO.
// Radarr writes film NFOs and local film images. Its existing useMovieNfo
// preference chooses movie.nfo instead of the video stem.
func (s *servarr) setVideoArtwork(ctx context.Context, command string, retry bool, required ...string) error {
	const collection = "/metadata"
	failure := fmt.Errorf("%s could not enable Kodi artwork metadata", s.name)

	var existing []map[string]any
	if s.do(ctx, http.MethodGet, collection, nil, &existing) != nil {
		return failure
	}
	var item map[string]any
	method, target := http.MethodPut, collection
	for _, entry := range existing {
		if entry["implementation"] == kodiMetadata {
			item = entry
			target = fmt.Sprintf("%s/%v", collection, entry["id"])
			break
		}
	}
	if item == nil {
		var schemas []map[string]any
		if s.do(ctx, http.MethodGet, collection+"/schema", nil, &schemas) != nil {
			return failure
		}
		for _, schema := range schemas {
			if schema["implementation"] == kodiMetadata {
				item = schema
				item["name"] = "Kodi (XBMC) / Emby"
				break
			}
		}
		method = http.MethodPost
	}
	if item == nil {
		return failure
	}

	changed := method == http.MethodPost || item["enable"] != true
	item["enable"] = true
	fields, _ := item["fields"].([]any)
	byName := make(map[string]map[string]any, len(fields))
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		if name, ok := field["name"].(string); ok {
			byName[name] = field
		}
	}
	for _, name := range required {
		field := byName[name]
		if field == nil {
			return failure
		}
		changed = changed || field["value"] != true
		field["value"] = true
	}
	if changed && s.do(ctx, method, target, item, nil) != nil {
		return failure
	}
	if !changed && !retry {
		return nil
	}

	// DiskScanService scans all titles when the ID is omitted. Its scanned
	// event reaches ExtraService and runs MetadataService for existing files.
	if s.do(ctx, http.MethodPost, "/command", map[string]string{"name": command}, nil) != nil {
		return fmt.Errorf("%s could not queue the Kodi metadata backfill", s.name)
	}
	return nil
}
