package scan_test

import (
	"slices"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func TestIncrementalScanPicksUpRadarrSidecars(t *testing.T) {
	f := libraryFixture(t, video.Movies, 0)
	dirs := []string{"My Neighbor Totoro (1988) [tmdbid-8392]/", "Another Film (2021) [tmdbid-321]/"}
	stems := []string{"Totoro (1988)", "Another Film (2021)"}
	for i, dir := range dirs {
		f.put(dir+stems[i]+".mkv", "film")
	}
	f.run()
	ctx := t.Context()
	before, err := f.store.Browse(ctx, f.scope, f.library, "", store.PageRequest{})
	check(t, err)

	f.put(dirs[0]+stems[0]+".nfo", `<movie><title>My Neighbor Totoro</title><uniqueid type="tmdb" default="true">8392</uniqueid></movie>`)
	f.put(dirs[1]+"movie.nfo", `<movie><title>Another Film</title><uniqueid type="tmdb" default="true">321</uniqueid></movie>`)
	for _, dir := range dirs {
		f.put(dir+"poster.jpg", "Radarr poster")
		f.put(dir+"fanart.jpg", "Radarr backdrop")
	}
	f.scanArrSidecars(dirs[0] + stems[0] + ".mkv")
	after, err := f.store.Browse(ctx, f.scope, f.library, "", store.PageRequest{})
	check(t, err)
	if len(before.Items) != 2 || len(after.Items) != 2 || before.Revision == after.Revision || *before.Snapshot == *after.Snapshot {
		t.Fatalf("expected a new catalogue revision: before %+v, after %+v", before, after)
	}
	for _, old := range before.Items {
		newItem := f.detail(old.ID)
		if newItem.ProviderIDs["tmdb"] == "" {
			t.Fatalf("missing Radarr NFO metadata: %+v", newItem)
		}
		checkNewArtwork(t, old, newItem, "primary", "backdrop")
	}

	f.put(dirs[0]+"poster.jpg", "new Radarr poster")
	f.scanArrSidecars(dirs[0] + stems[0] + ".mkv")
	index := slices.IndexFunc(after.Items, func(item video.Item) bool { return item.ProviderIDs["tmdb"] == "8392" })
	if index < 0 {
		t.Fatal("expected Radarr metadata for Totoro")
	}
	old := after.Items[index]
	next := f.detail(old.ID)
	if next.Revision == old.Revision || len(next.Artwork) != 2 || next.Artwork[0].Revision == old.Artwork[0].Revision ||
		next.Artwork[1].Revision != old.Artwork[1].Revision {
		t.Fatalf("expected only the replaced poster to get a new artwork revision: before %+v, after %+v", old.Artwork, next.Artwork)
	}
}

func TestIncrementalScanPicksUpSonarrSidecars(t *testing.T) {
	f := libraryFixture(t, video.Series, 0)
	show := "Blue Planet II (2017) [tvdbid-330942]/"
	episode := show + "Season 01/Blue Planet II - S01E01"
	f.put(episode+".mkv", "episode")
	f.run()
	ctx := t.Context()
	before, err := f.store.Browse(ctx, f.scope, f.library, "", store.PageRequest{})
	check(t, err)
	series := before.Items[0]
	seasons, err := f.store.Seasons(ctx, f.scope, series.ID, store.PageRequest{})
	check(t, err)
	season := seasons.Items[0]
	episodes, err := f.store.Episodes(ctx, f.scope, season.ID, store.PageRequest{})
	check(t, err)
	oldEpisode := episodes.Items[0]

	f.put(show+"tvshow.nfo", `<tvshow><title>Blue Planet II</title><uniqueid type="tvdb" default="true">330942</uniqueid></tvshow>`)
	f.put(show+"poster.jpg", "Sonarr series poster")
	f.put(show+"fanart.jpg", "Sonarr series backdrop")
	f.put(show+"banner.jpg", "Sonarr series banner")
	f.put(show+"season01-poster.jpg", "Sonarr season poster")
	f.put(episode+"-thumb.jpg", "Sonarr episode thumbnail")
	f.put(episode+".nfo", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<episodedetails><title>One Ocean</title><season>1</season><episode>1</episode><uniqueid type="tvdb" default="true">6309530</uniqueid></episodedetails>`)
	f.scanArrSidecars(episode + ".mkv")

	after, err := f.store.Browse(ctx, f.scope, f.library, "", store.PageRequest{})
	check(t, err)
	newSeries, newSeason, newEpisode := f.detail(series.ID), f.detail(season.ID), f.detail(oldEpisode.ID)
	if before.Revision == after.Revision || *before.Snapshot == *after.Snapshot ||
		newSeries.ProviderIDs["tvdb"] != "330942" || newEpisode.ProviderIDs["tvdb"] != "6309530" || newEpisode.Title != "One Ocean" {
		t.Fatalf("expected Sonarr NFOs and a new catalogue revision: series %+v, episode %+v", newSeries, newEpisode)
	}
	checkNewArtwork(t, series, newSeries, "primary", "backdrop")
	checkNewArtwork(t, season, newSeason, "primary")
	checkNewArtwork(t, oldEpisode, newEpisode, "primary")
}

func (f *fixture) scanArrSidecars(path string) {
	f.t.Helper()
	ctx := f.t.Context()
	before, err := f.scanner.Last(ctx)
	check(f.t, err)
	f.scanner.QueueMediaPaths([]string{"/data/media/library/" + path})
	deadline := time.After(8 * time.Second)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			f.t.Fatal("incremental scan did not finish")
		case <-ticker.C:
			after, err := f.scanner.Last(ctx)
			check(f.t, err)
			if after.ID == before.ID {
				continue
			}
			if after.Outcome != "succeeded" || len(after.Libraries) != 1 || after.Libraries[0].Probed != 0 {
				f.t.Fatalf("expected an incremental scan without probing again: %+v", after)
			}
			return
		}
	}
}

func checkNewArtwork(t *testing.T, before, after video.Item, kinds ...string) {
	t.Helper()
	if len(before.Artwork) != 0 || before.Revision == after.Revision || len(after.Artwork) != len(kinds) {
		t.Fatalf("expected a revised item with new artwork: before %+v, after %+v", before, after)
	}
	for i, want := range kinds {
		if art := after.Artwork[i]; art.Kind != want || art.Revision == "" {
			t.Errorf("expected %s artwork with a revision, got %+v", want, art)
		}
	}
}
