package arr

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/NickBevers/iglo-remote/shrink"
)

const upscaleTag = "iglo-upscaled"

type UpscaleProtectionResult struct {
	App          string   `json:"app,omitempty"`
	ID           int      `json:"id,omitempty"`
	Path         string   `json:"path,omitempty"`
	Paths        []string `json:"paths"`
	MissingPaths []string `json:"missingPaths,omitempty"`
	Error        string   `json:"error,omitempty"`
}

func ValidateUpscalePaths(paths []string) error {
	if err := ValidateLibraryPaths(paths); err != nil {
		return err
	}
	for _, p := range paths {
		if strings.Count(p, "/") < 2 || !strings.EqualFold(path.Ext(p), ".mkv") {
			return shrink.ErrInvalid
		}
	}
	return nil
}

// Checked 2026-12-12 against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685.
// RssSyncService uses the monitored decision specifications. Sonarr rejects
// a pack containing any unmonitored episode. Its automatic search uses the
// monitored filter in EpisodeSearchService and SeriesSearchService. Radarr's
// MoviesSearchService filters unmonitored movies in automatic upgrade search.
// User invoked searches can bypass these checks.
func ProtectUpscale(ctx context.Context, paths []string, cfg RescanConfig) ([]UpscaleProtectionResult, error) {
	if err := ValidateUpscalePaths(paths); err != nil {
		return nil, err
	}
	apps := rescanApps(cfg)
	groups := map[string][]string{}
	for _, p := range paths {
		name := libraryApp(p)
		groups[name] = append(groups[name], p)
	}
	names := []string{"radarr", "sonarr"}
	var results [2][]UpscaleProtectionResult
	var wg sync.WaitGroup
	for i, name := range names {
		if len(groups[name]) == 0 {
			continue
		}
		wg.Go(func() {
			titles, err := lookupLibrary(ctx, groups[name], apps)
			if err != nil {
				results[i] = []UpscaleProtectionResult{{App: name, Paths: groups[name], Error: err.Error()}}
				return
			}
			tag := 0
			for _, title := range titles {
				result := UpscaleProtectionResult{App: title.App, ID: title.ID, Path: title.Path, Paths: title.Paths}
				if title.App != "" {
					if err := protectTitle(ctx, apps[name], title, &tag, &result); err != nil {
						result.Error = err.Error()
					}
				}
				results[i] = append(results[i], result)
			}
		})
	}
	wg.Wait()
	return slices.Concat(results[:]...), nil
}

func protectTitle(ctx context.Context, app *servarr, title ShrinkCheckResult, tag *int, result *UpscaleProtectionResult) error {
	route, ids := "/movie/editor", "movieIds"
	body := map[string]any{"monitored": false}
	if title.App == "sonarr" {
		missing, err := protectEpisodes(ctx, app, title)
		if err != nil {
			return err
		}
		result.MissingPaths = missing
		if len(missing) == len(title.Paths) {
			return nil
		}
		route, ids = "/series/editor", "seriesIds"
		body = map[string]any{}
	} else {
		var files []libraryFile
		if err := app.do(ctx, http.MethodGet, fmt.Sprintf("/moviefile?movieId=%d", title.ID), nil, &files); err != nil {
			return fmt.Errorf("radarr upscale file lookup failed")
		}
		byPath := libraryFileIDs(files)
		protectMovie := false
		for _, rel := range title.Paths {
			absolute, _ := MediaPath(rel)
			if byPath[absolute] > 0 {
				protectMovie = true
				continue
			}
			result.MissingPaths = append(result.MissingPaths, rel)
			if path.Dir(rel) == title.Path {
				protectMovie = true
			}
		}
		if !protectMovie {
			return nil
		}
	}
	if *tag == 0 {
		id, err := app.ensureTag(ctx, upscaleTag)
		if err != nil || id <= 0 {
			return fmt.Errorf("%s upscale tag lookup or creation failed", title.App)
		}
		*tag = id
	}
	// The pinned editor controllers add tags and update only supplied fields.
	body[ids] = []int{title.ID}
	body["tags"] = []int{*tag}
	body["applyTags"] = "add"
	if err := app.do(ctx, http.MethodPut, route, body, nil); err != nil {
		return fmt.Errorf("%s upscale title update failed", title.App)
	}
	return nil
}

type libraryFile struct {
	ID   int    `json:"id"`
	Path string `json:"path"`
}

func libraryFileIDs(files []libraryFile) map[string]int {
	byPath := make(map[string]int, len(files))
	for _, file := range files {
		byPath[file.Path] = file.ID
	}
	return byPath
}

func protectEpisodes(ctx context.Context, app *servarr, title ShrinkCheckResult) ([]string, error) {
	// EpisodeFileController and EpisodeController in the pinned Sonarr expose
	// the absolute path and episodeFileId. One file can back several episodes.
	query := fmt.Sprintf("?seriesId=%d", title.ID)
	var files []libraryFile
	if err := app.do(ctx, http.MethodGet, "/episodefile"+query, nil, &files); err != nil {
		return nil, fmt.Errorf("sonarr upscale file lookup failed")
	}
	byPath := libraryFileIDs(files)
	ids := make(map[int]bool, len(title.Paths))
	for _, rel := range title.Paths {
		absolute, _ := MediaPath(rel)
		if id := byPath[absolute]; id > 0 {
			ids[id] = true
		}
	}
	var episodes []struct {
		ID            int  `json:"id"`
		EpisodeFileID int  `json:"episodeFileId"`
		Monitored     bool `json:"monitored"`
	}
	if len(ids) > 0 {
		if err := app.do(ctx, http.MethodGet, "/episode"+query, nil, &episodes); err != nil {
			return nil, fmt.Errorf("sonarr upscale episode lookup failed")
		}
	}
	linked := map[int]bool{}
	monitored := []int{}
	for _, episode := range episodes {
		if ids[episode.EpisodeFileID] && episode.ID > 0 {
			linked[episode.EpisodeFileID] = true
			if episode.Monitored {
				monitored = append(monitored, episode.ID)
			}
		}
	}
	var missing []string
	for _, rel := range title.Paths {
		absolute, _ := MediaPath(rel)
		if !linked[byPath[absolute]] {
			missing = append(missing, rel)
		}
	}
	if len(monitored) > 0 {
		body := map[string]any{"episodeIds": monitored, "monitored": false}
		if err := app.do(ctx, http.MethodPut, "/episode/monitor", body, nil); err != nil {
			return nil, fmt.Errorf("sonarr upscale episode monitor update failed")
		}
	}
	return missing, nil
}
