package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnableTorrentExclusions updates the same preferences as the fresh install.
// The guest calls it through qBittorrent's existing loopback auth bypass.
func EnableTorrentExclusions(ctx context.Context, endpoint string, client *http.Client) error {
	qbit := newQBittorrent(endpoint, client)
	return waitFor(ctx, func(ctx context.Context) error {
		return qbit.excludeExecutables(ctx, map[string]any{})
	})
}

// CheckTorrentDownloads checks each app's queue against its qBittorrent
// category. Sonarr 4.0.20.3014 and Radarr 6.4.4.10685 only check executable
// files at completed import (CompletedDownloadService.cs:68 and :62).
// RejectedImportService.cs:41 only fails them when the indexer opts in.
// Checked 2026-12-12.
func CheckTorrentDownloads(ctx context.Context, cfg Config, qbitClient *http.Client) error {
	client := &http.Client{Timeout: 10 * time.Second}
	qbit := newQBittorrent(cfg.Endpoints.QBittorrent, qbitClient)
	sonarr := newServarr("sonarr", cfg.Endpoints.Sonarr, "v3", cfg.SonarrAPIKey, client)
	radarr := newServarr("radarr", cfg.Endpoints.Radarr, "v3", cfg.RadarrAPIKey, client)
	preferencesErr := qbit.excludeExecutables(ctx, map[string]any{})

	var sonarrErr, radarrErr error
	var checks sync.WaitGroup
	checks.Go(func() { sonarrErr = checkTorrentQueue(ctx, sonarr, qbit, sonarrCategory, cfg.Logf) })
	checks.Go(func() { radarrErr = checkTorrentQueue(ctx, radarr, qbit, radarrCategory, cfg.Logf) })
	checks.Wait()
	return errors.Join(preferencesErr, sonarrErr, radarrErr)
}

const torrentQueuePageSize = 100

func checkTorrentQueue(ctx context.Context, app *servarr, qbit *qbittorrent, category string, logf func(string, ...any)) error {
	if app.headers["X-Api-Key"] == "" {
		return nil
	}
	queueIDs, err := app.torrentQueueIDs(ctx)
	if err != nil {
		return err
	}
	hashes := make([]string, 0, len(queueIDs))
	for hash := range queueIDs {
		hashes = append(hashes, hash)
	}

	var checkErr error
	for batch := range slices.Chunk(hashes, torrentQueuePageSize) {
		torrents, err := qbit.torrentFiles(ctx, category, batch)
		if err != nil {
			return errors.Join(checkErr, err)
		}
		for _, torrent := range torrents {
			hash := strings.ToLower(torrent.Hash)
			id, owned := queueIDs[hash]
			if !owned || torrent.Category != category || !torrent.hasFileDetails() {
				continue
			}
			if torrent.hasVideo() {
				checkErr = errors.Join(checkErr, qbit.skipExecutables(ctx, torrent))
				continue
			}
			if err := app.failTorrent(ctx, id); err != nil {
				checkErr = errors.Join(checkErr, err)
				continue
			}
			delete(queueIDs, hash)
			logf("%s queue item %d removed and blocklisted because it has no eligible video", app.name, id)
		}
	}
	return checkErr
}

func (s *servarr) torrentQueueIDs(ctx context.Context) (map[string]int, error) {
	ids := map[string]int{}
	for page := 1; ; page++ {
		var result struct {
			TotalRecords int
			Records      []struct {
				ID             *int
				DownloadID     string
				DownloadClient string
			}
		}
		query := url.Values{
			"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(torrentQueuePageSize)},
			"protocol": {"torrent"}, "sortKey": {"added"},
		}
		if err := s.do(ctx, http.MethodGet, "/queue?"+query.Encode(), nil, &result); err != nil {
			return nil, err
		}
		for _, item := range result.Records {
			if item.DownloadClient == qbittorrentName && item.DownloadID != "" && item.ID != nil {
				ids[strings.ToLower(item.DownloadID)] = *item.ID
			}
		}
		if len(result.Records) == 0 || page*torrentQueuePageSize >= result.TotalRecords {
			return ids, nil
		}
	}
}

func (s *servarr) failTorrent(ctx context.Context, id int) error {
	// Sonarr QueueController.cs:331 and Radarr QueueController.cs:319 remove
	// the data through the configured client, then publish the download failure
	// that blocklists the grab and allows a new search.
	err := s.do(ctx, http.MethodDelete, "/queue/"+strconv.Itoa(id)+"?removeFromClient=true&blocklist=true", nil, nil)
	if err != nil {
		var status *statusError
		if errors.As(err, &status) {
			return fmt.Errorf("%s queue item %d removal failed with HTTP %d", s.name, id, status.status)
		}
		return fmt.Errorf("%s queue item %d removal request failed", s.name, id)
	}
	return nil
}

type torrentWithFiles struct {
	Hash     string
	Category string
	Files    []struct {
		Index    int
		Name     string
		Priority *int
		Size     *int64
	}
}

func (q *qbittorrent) torrentFiles(ctx context.Context, category string, hashes []string) ([]torrentWithFiles, error) {
	// In qBittorrent 5.3.0, torrentscontroller.cpp:696 omits files until
	// metadata arrives. Each file has a priority and size in bytes (:419 and
	// :420). Request only the hashes still on the owning app's queue.
	query := url.Values{"category": {category}, "hashes": {strings.Join(hashes, "|")}, "includeFiles": {"true"}}
	var torrents []torrentWithFiles
	err := q.do(ctx, http.MethodGet, "/torrents/info?"+query.Encode(), nil, &torrents)
	return torrents, err
}

func (t torrentWithFiles) hasFileDetails() bool {
	// Leave the torrent alone if qBittorrent omits any field needed to classify it.
	if len(t.Files) == 0 {
		return false
	}
	for _, file := range t.Files {
		if file.Name == "" || file.Priority == nil || *file.Priority < 0 || file.Size == nil || *file.Size < 0 {
			return false
		}
	}
	return true
}

const minimumVideoBytes = 20_000_000

var sampleWord = regexp.MustCompile(`(?i)(^|[^\pL\pN])sample($|[^\pL\pN])`)

func (t torrentWithFiles) hasVideo() bool {
	for _, file := range t.Files {
		if *file.Priority == 0 || *file.Size < minimumVideoBytes || sampleWord.MatchString(file.Name) {
			continue
		}
		switch strings.ToLower(path.Ext(file.Name)) {
		case ".mkv", ".mp4", ".m4v", ".avi", ".mov", ".wmv", ".mpg", ".mpeg",
			".ts", ".m2ts", ".mts", ".vob", ".webm", ".ogm", ".flv", ".iso":
			return true
		}
	}
	return false
}

func (q *qbittorrent) skipExecutables(ctx context.Context, torrent torrentWithFiles) error {
	// Torrents added before the exclusion preference changed can still have
	// executable files selected. Keep all other priorities as they were.
	var ids []string
	for _, file := range torrent.Files {
		pattern := "*" + strings.ToLower(path.Ext(file.Name))
		if *file.Priority != 0 && slices.Contains(executablePatterns, pattern) {
			ids = append(ids, strconv.Itoa(file.Index))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return q.post(ctx, "/torrents/filePrio", url.Values{
		"hash": {torrent.Hash}, "id": {strings.Join(ids, "|")}, "priority": {"0"},
	})
}
