package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/NickBevers/iglo-remote/shrink"

	"iglo/internal/agent"
	"iglo/internal/stacks/arr"
)

type upscaleBackfillAgent interface {
	UpscaleBackfill(context.Context, int) (shrink.UpscaleBackfill, error)
	CompleteUpscaleBackfill(context.Context, int) error
	ProtectUpscale(context.Context, agent.MediaLibraryRequest) ([]arr.UpscaleProtectionResult, error)
}

func (s *Service) backfillUpscales(ctx context.Context, a upscaleBackfillAgent, inboxID, mediaID int) error {
	view, err := a.UpscaleBackfill(ctx, inboxID)
	if err != nil || view.Complete {
		return err
	}
	var reports []arr.UpscaleProtectionResult
	var retryErr error
	for paths := range slices.Chunk(view.Paths, 100) {
		results, err := a.ProtectUpscale(ctx, agent.MediaLibraryRequest{VMID: mediaID, Paths: paths})
		reports = append(reports, results...)
		if _, err := failedUpscaleProtection(paths, results, err); err != nil {
			retryErr = err
		}
	}
	if retryErr != nil {
		return fmt.Errorf("protect existing upscale: %w", retryErr)
	}
	if err := a.CompleteUpscaleBackfill(ctx, inboxID); err != nil {
		return err
	}
	s.logUpscaleProtection(reports)
	if view.Ambiguous > 0 {
		s.Logger.Warn("could not identify the profile of older 4K replacements", "files", view.Ambiguous, "paths", view.AmbiguousPaths)
	}
	return nil
}

func failedUpscaleProtection(paths []string, results []arr.UpscaleProtectionResult, err error) (map[string]bool, error) {
	failed := map[string]bool{}
	if err != nil {
		for _, path := range paths {
			failed[path] = true
		}
		return failed, err
	}
	for _, result := range results {
		if result.Error == "" {
			continue
		}
		err = errors.New(result.Error)
		failedPaths := result.Paths
		if len(failedPaths) == 0 {
			failedPaths = paths
		}
		for _, path := range failedPaths {
			failed[path] = true
		}
	}
	return failed, err
}

func (s *Service) logUpscaleProtection(results []arr.UpscaleProtectionResult) {
	for _, result := range results {
		if result.Error != "" {
			continue
		}
		if result.App == "" {
			s.warnUpscalePaths("upscale file has no Arr title", "", result.Paths)
		}
		s.warnUpscalePaths("Arr does not know this file", result.App, result.MissingPaths)
	}
}

func (s *Service) warnUpscalePaths(message, app string, paths []string) {
	if len(paths) == 0 {
		return
	}
	var unreported []string
	s.mu.Lock()
	if s.upscaleWarnings == nil {
		s.upscaleWarnings = make(map[string]bool)
	}
	for _, path := range paths {
		key := app + ":" + path
		if !s.upscaleWarnings[key] {
			s.upscaleWarnings[key] = true
			unreported = append(unreported, path)
		}
	}
	s.mu.Unlock()
	if len(unreported) > 0 {
		s.Logger.Warn(message, "app", app, "paths", unreported)
	}
}
