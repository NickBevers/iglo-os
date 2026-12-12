package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"iglo/internal/video"
)

var ErrImportTooLarge = errors.New("Jellyfin has too many progress items to import in one batch")

type ImportUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type progressItem struct {
	ID, Name, Type, Path string
	ParentIndexNumber    *int
	IndexNumber          *int
	IndexNumberEnd       *int
	UserData             struct {
		Played                bool
		PlaybackPositionTicks int64
		LastPlayedDate        *time.Time
	}
}

// Jellyfin v12.4, checked 2026-12-11. UserController.GetUsers returns UserDto.
// API keys get the Administrator role and can select a user in ItemsController.
func (s *Service) ImportUsers(ctx context.Context) ([]ImportUser, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	users := []ImportUser{}
	err = c.do(ctx, http.MethodGet, "/Users", nil, &users)
	return users, err
}

func (s *Service) ImportEntries(ctx context.Context, user string) ([]video.ImportEntry, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}

	// LibraryStructureController returns VirtualFolderInfo.Locations.
	// Checked against Jellyfin v12.4 on 2026-12-11.
	var folders []struct{ Locations []string }
	var items []progressItem
	var folderErr, itemErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		folderErr = c.do(ctx, http.MethodGet, "/Library/VirtualFolders", nil, &folders)
	})
	wg.Go(func() {
		items, itemErr = c.progressItems(ctx, user)
	})
	wg.Wait()
	if err := errors.Join(itemErr, folderErr); err != nil {
		return nil, err
	}

	var locations []string
	for _, folder := range folders {
		locations = append(locations, folder.Locations...)
	}
	// The Jellyfin installer binds the Videos share at /data/media.
	mapping := videoLocationsFromMount(locations, "/data/media")
	entries := make([]video.ImportEntry, 0, len(items))
	for _, item := range items {
		entry := video.ImportEntry{
			SourceItemID: item.ID, Title: video.ImportTitle(item.Name), Path: mapping.relative(item.Path),
			Played: item.UserData.Played, PositionMS: max(0, item.UserData.PlaybackPositionTicks/10_000),
			LastPlayedAt: item.UserData.LastPlayedDate,
		}
		if item.Type == "Episode" {
			entry.Season, entry.Episode, entry.EpisodeEnd = item.ParentIndexNumber, item.IndexNumber, item.IndexNumberEnd
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// Jellyfin v12.4, checked 2026-12-11. ItemsController.GetItems accepts
// IsPlayed and IsResumable through InternalItemsQuery.ApplyFilters.
// BaseItemDto exposes Path and episode indices. UserItemDataDto stores a
// position in 100 ns ticks. LastPlayedDate can be absent.
func (c *Client) progressItems(ctx context.Context, user string) ([]progressItem, error) {
	const pageSize = 200
	items := []progressItem{}
	seen := make(map[string]bool)
	for _, filter := range []string{"IsPlayed", "IsResumable"} {
		query := url.Values{
			"userId": {user}, "filters": {filter}, "recursive": {"true"},
			"includeItemTypes": {"Movie,Episode"}, "fields": {"Path"},
			"enableUserData": {"true"}, "enableImages": {"false"}, "collapseBoxSetItems": {"false"},
			"sortBy": {"SortName,DateCreated"}, "limit": {strconv.Itoa(pageSize)},
		}
		for offset := 0; ; {
			query.Set("startIndex", strconv.Itoa(offset))
			var page struct {
				Items            []progressItem
				TotalRecordCount int
			}
			if err := c.do(ctx, http.MethodGet, "/Items?"+query.Encode(), nil, &page); err != nil {
				return nil, err
			}
			if len(page.Items) > pageSize || offset > video.ImportMaxEntries*2 {
				return nil, ErrImportTooLarge
			}
			for _, item := range page.Items {
				if !video.ValidImportID(item.ID) || seen[item.ID] ||
					(item.Type != "Movie" && item.Type != "Episode") ||
					(!item.UserData.Played && item.UserData.PlaybackPositionTicks < 10_000) {
					continue
				}
				if len(items) == video.ImportMaxEntries {
					return nil, ErrImportTooLarge
				}
				seen[item.ID] = true
				items = append(items, item)
			}
			offset += len(page.Items)
			if offset >= page.TotalRecordCount {
				break
			}
			if len(page.Items) == 0 {
				return nil, errors.New("Jellyfin returned an incomplete progress page")
			}
		}
	}
	return items, nil
}

type videoLocations map[string]string

func videoLocationsFromMount(locations []string, mount string) videoLocations {
	prefixes := make(videoLocations)
	for _, location := range locations {
		location = strings.TrimSuffix(location, "/")
		if !video.CleanImportPath(location, true) {
			continue
		}
		if location == mount {
			prefixes[location+"/"] = ""
		} else if folder, ok := strings.CutPrefix(location, mount+"/"); ok {
			prefixes[location+"/"] = folder + "/"
		}
	}
	return prefixes
}

func (m videoLocations) relative(name string) string {
	if len(name) > 4096 || !video.CleanImportPath(name, true) {
		return ""
	}
	for prefix, folder := range m {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			return folder + rest
		}
	}
	return ""
}
