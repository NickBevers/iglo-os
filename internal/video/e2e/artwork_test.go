package e2e

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func TestInheritedArtwork(t *testing.T) {
	h := playbackHarness(t)
	defer h.scanner.StreamStarted()()
	showDir := filepath.Join(h.lib.Root, "Series", "River Signal")
	ownStem := filepath.Join(showDir, "Season 01", "River Signal S01E01")
	missingStem := filepath.Join(showDir, "Season 02", "River Signal S02E01-E02")
	poster, err := os.ReadFile(ownStem + "-poster.jpg")
	check(t, err)
	backdrop, err := os.ReadFile(ownStem + "-fanart.jpg")
	check(t, err)
	thumb, err := os.ReadFile(ownStem + "-thumb.jpg")
	check(t, err)
	longClip, err := os.ReadFile(filepath.Join(h.dir, "fixture-resume.mp4"))
	check(t, err)
	check(t, os.WriteFile(missingStem+".mp4", longClip, 0600))
	seriesPoster := filepath.Join(showDir, "poster.jpg")
	seriesBackdrop := filepath.Join(showDir, "fanart.jpg")
	seasonPoster := filepath.Join(showDir, "season02-poster.jpg")
	check(t, os.WriteFile(seriesPoster, poster, 0600))
	check(t, os.WriteFile(seriesBackdrop, backdrop, 0600))

	libraries := h.scanPlaybackLibraries()
	viewer := h.viewer("River Signal viewer", []string{libraries["Series"]})
	token := h.pair(viewer).Token
	animeToken := h.pair(h.viewer("Anime viewer", []string{libraries["Anime"]})).Token
	show := h.items("/libraries/"+libraries["Series"]+"/browse", token)[0]
	seasons := h.items("/series/"+show.ID+"/seasons", token)
	season := seasons[1]
	seasonPrimary := assertPrimary(t, season, video.SeriesItem)
	seasonPath := "/items/" + season.ID
	assertArtworkJPEG(t, h.device("GET", seasonPath+"/artwork/primary?width=320", token, nil, nil, 200), seasonPrimary, 320, 480)
	ownEpisode := h.items("/seasons/"+seasons[0].ID+"/episodes", token)[0]
	assertPrimary(t, ownEpisode, "")
	episodesPath := "/seasons/" + season.ID + "/episodes"
	episodes := h.items(episodesPath, token)
	episode, sibling := episodes[0], episodes[1]
	original := assertPrimary(t, episode, video.SeriesItem)
	assertPrimary(t, sibling, video.SeriesItem)
	var first store.Page[video.Item]
	h.device("GET", episodesPath+"?limit=1", token, nil, nil, 200).decode(t, &first)
	if first.NextCursor == nil {
		t.Fatal("expected a second episode page")
	}

	itemPath := "/items/" + episode.ID
	artPath := itemPath + "/artwork/primary?width=320&rev=" + original.Revision
	art := h.device("GET", artPath, token, nil, nil, 200)
	assertArtworkJPEG(t, art, original, 320, 180)
	parent := h.device("GET", "/items/"+show.ID+"/artwork/backdrop?width=320", token, nil, nil, 200)
	if !bytes.Equal(art.body, parent.body) {
		t.Fatal("episode primary differs from the series backdrop")
	}
	tag := art.header.Get("ETag")
	conditional := map[string]string{"If-None-Match": tag}
	cached := h.device("HEAD", artPath, token, nil, conditional, 304)
	if len(cached.body) != 0 || cached.header.Get("ETag") != tag ||
		cached.header.Get("Iglo-Artwork-Revision") != original.Revision ||
		cached.header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("unexpected conditional artwork headers: %v", cached.header)
	}
	narrow := h.device("HEAD", itemPath+"/artwork/primary?width=160", token, nil, conditional, 200)
	if narrow.header.Get("ETag") == tag || narrow.header.Get("Iglo-Artwork-Revision") != original.Revision {
		t.Fatal("requested width should change only the variant ETag")
	}
	h.device("GET", artPath, animeToken, nil, conditional, 404).code(t, "not_found")
	h.device("GET", itemPath+"/artwork/backdrop?width=320", token, nil, nil, 404).code(t, "artwork_missing")

	anime := h.items("/libraries/"+libraries["Anime"]+"/browse", animeToken)[0]
	animeSeason := h.items("/series/"+anime.ID+"/seasons", animeToken)[0]
	missing := h.items("/seasons/"+animeSeason.ID+"/episodes", animeToken)[1]
	if len(missing.Artwork) != 0 {
		t.Fatalf("expected no artwork, got %v", missing.Artwork)
	}
	h.device("GET", "/items/"+missing.ID+"/artwork/primary?width=320", animeToken, nil, nil, 404).code(t, "artwork_missing")

	h.device("POST", "/items/"+ownEpisode.ID+"/watched", token, map[string]string{"event_id": "watched-first"}, nil, 200)
	for _, path := range []string{"/search?q=First%20Light", "/next-up"} {
		if got := h.items(path, token)[0]; got.ID != episode.ID || assertPrimary(t, got, video.SeriesItem) != original {
			t.Fatalf("unexpected episode at %s: %+v", path, got)
		}
	}
	session := h.prepare(episode.ID, token)
	for i, event := range []string{"start", "pause"} {
		h.device("POST", itemPath+"/progress", token, map[string]any{
			"play_session_id": session.Session, "event_id": event, "sequence": i + 1,
			"type": event, "position_ms": i * 65000, "paused": i > 0,
		}, nil, 200)
	}
	if got := h.items("/continue-watching", token)[0]; got.ID != episode.ID || assertPrimary(t, got, video.SeriesItem) != original {
		t.Fatalf("unexpected Continue Watching episode: %+v", got)
	}

	// Change the backdrop on disk before the scan updates the catalogue.
	check(t, os.WriteFile(seriesBackdrop, thumb, 0600))
	refreshed := h.device("GET", artPath, token, nil, conditional, 200)
	if refreshed.header.Get("Iglo-Artwork-Revision") == original.Revision || refreshed.header.Get("ETag") == tag {
		t.Fatal("changing the parent image kept the old artwork revision")
	}
	h.scanPlaybackLibraries()
	var pinned store.Page[video.Item]
	h.device("GET", episodesPath+"?limit=1&cursor="+*first.NextCursor, token, nil, nil, 200).decode(t, &pinned)
	if len(pinned.Items) != 1 || pinned.Items[0].Revision != sibling.Revision {
		t.Fatalf("pinned page changed with the parent artwork: %+v", pinned)
	}
	readEpisode := func(from video.ItemKind) video.Artwork {
		t.Helper()
		var detail store.Detail
		h.device("GET", itemPath, token, nil, nil, 200).decode(t, &detail)
		listed := h.items(episodesPath, token)[0]
		if detail.Item.ID != episode.ID || detail.Item.Revision != listed.Revision {
			t.Fatalf("detail and list differ: %+v, %+v", detail.Item, listed)
		}
		return assertPrimary(t, detail.Item, from)
	}
	newBackdrop := readEpisode(video.SeriesItem)
	assertArtworkJPEG(t, refreshed, newBackdrop, 320, 180)

	// Keep the bytes identical to prove the source change gets its own revision.
	check(t, os.WriteFile(seasonPoster, thumb, 0600))
	h.scanPlaybackLibraries()
	var ownSeason store.Detail
	h.device("GET", seasonPath, token, nil, nil, 200).decode(t, &ownSeason)
	if assertPrimary(t, ownSeason.Item, "").Revision == seasonPrimary.Revision {
		t.Fatal("season kept the inherited artwork revision after an own poster appeared")
	}
	if got := readEpisode(video.SeriesItem); got != newBackdrop {
		t.Fatal("season poster took priority over the series backdrop")
	}
	check(t, os.Remove(seriesBackdrop))
	h.scanPlaybackLibraries()
	seasonArt := readEpisode(video.SeasonItem)
	if seasonArt.Revision == newBackdrop.Revision {
		t.Fatal("switch from series backdrop to season poster kept the old revision")
	}
	assertArtworkJPEG(t, h.device("GET", artPath, token, nil, nil, 200), seasonArt, 320, 180)

	check(t, os.Remove(seasonPoster))
	h.scanPlaybackLibraries()
	seriesArt := readEpisode(video.SeriesItem)
	assertArtworkJPEG(t, h.device("GET", artPath, token, nil, nil, 200), seriesArt, 320, 480)

	check(t, os.WriteFile(missingStem+"-thumb.jpg", poster, 0600))
	h.scanPlaybackLibraries()
	own := readEpisode("")
	if own.Revision == seriesArt.Revision {
		t.Fatal("switch to own artwork kept the inherited revision")
	}
	assertArtworkJPEG(t, h.device("GET", artPath, token, nil, nil, 200), own, 320, 480)
}

func TestArtworkWarming(t *testing.T) {
	h := playbackHarness(t)
	showDir := filepath.Join(h.lib.Root, "Series", "River Signal")
	stem := filepath.Join(showDir, "Season 01", "River Signal S01E01")
	thumb, err := os.ReadFile(stem + "-thumb.jpg")
	check(t, err)
	check(t, os.Remove(stem+"-thumb.jpg"))
	poster, err := os.ReadFile(stem + "-poster.jpg")
	check(t, err)
	check(t, os.WriteFile(filepath.Join(showDir, "poster.jpg"), poster, 0600))
	series := h.scanPlaybackLibraries()["Series"]
	token := h.pair(h.viewer("Frame viewer", []string{series})).Token
	browse := "/libraries/" + series + "/browse"
	show := h.items(browse, token)[0]
	season := h.items("/series/"+show.ID+"/seasons", token)[0]
	episodes := "/seasons/" + season.ID + "/episodes"
	var episode video.Item
	deadline := time.Now().Add(5 * time.Second)
	for {
		episode = h.items(episodes, token)[0]
		if len(episode.Artwork) != 0 && episode.Artwork[0].Generated {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("FFmpeg did not publish an episode frame: %+v", episode.Artwork)
		}
		time.Sleep(20 * time.Millisecond)
	}
	art := episode.Artwork[0]
	if art.Kind != "primary" || art.InheritedFrom != "" {
		t.Fatalf("unexpected generated artwork entry: %+v", art)
	}
	own := assertPrimary(t, show, "")
	inherited := assertPrimary(t, season, video.SeriesItem)
	if len(episode.Artwork) != 2 || episode.Artwork[1].Kind != "backdrop" {
		t.Fatalf("missing the episode's own backdrop: %+v", episode.Artwork)
	}
	h.waitForVariants(own, art, episode.Artwork[1])
	inheritedPath := "/items/" + season.ID + "/artwork/primary?width=320"
	seriesPath := "/items/" + show.ID + "/artwork/primary?width=320"
	ownImage := h.device("GET", seriesPath, token, nil, nil, 200)
	inheritedImage := h.device("GET", inheritedPath, token, nil, nil, 200)
	assertArtworkJPEG(t, inheritedImage, inherited, 320, 480)
	if !bytes.Equal(ownImage.body, inheritedImage.body) || ownImage.header.Get("ETag") == inheritedImage.header.Get("ETag") {
		t.Fatal("inherited artwork should share the rendered bytes and keep its own ETag")
	}
	if _, err := os.Stat(h.cachedVariant(inherited.Revision, 320)); !os.IsNotExist(err) {
		t.Fatalf("inherited artwork created a duplicate cache entry: %v", err)
	}

	cacheFile := h.cachedVariant(art.Revision, 160)
	old := time.Now().Add(-time.Hour)
	check(t, os.Chtimes(cacheFile, old, old))
	before, err := os.Stat(cacheFile)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(showDir, "poster.jpg"), thumb, 0600))
	h.scanPlaybackLibraries()
	newOwn := assertPrimary(t, h.items(browse, token)[0], "")
	newInherited := assertPrimary(t, h.items("/series/"+show.ID+"/seasons", token)[0], video.SeriesItem)
	if newOwn.Revision == own.Revision || newInherited.Revision == inherited.Revision {
		t.Fatal("changing the poster kept the old artwork revisions")
	}
	h.waitForVariants(newOwn)
	after, err := os.Stat(cacheFile)
	check(t, err)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("warming replaced or touched a cached frame variant")
	}

	path := "/items/" + episode.ID
	var detail store.Detail
	h.device("GET", path, token, nil, nil, 200).decode(t, &detail)
	if detail.Item.Revision != episode.Revision {
		t.Fatal("catalogue and detail disagree on the generated frame")
	}
	frame := h.device("GET", path+"/artwork/primary?width=320", token, nil, nil, 200)
	assertArtworkJPEG(t, frame, art, 160, 90)
	h.device("GET", path+"/artwork/primary?width=320", token, nil,
		map[string]string{"If-None-Match": frame.header.Get("ETag")}, 304)
	check(t, os.Remove(filepath.Join(h.dir, "frames", art.Revision+".jpg")))
	replacement := h.device("GET", path+"/artwork/primary?width=320", token, nil,
		map[string]string{"If-None-Match": frame.header.Get("ETag")}, 200)
	assertArtworkJPEG(t, replacement, newInherited, 320, 180)
	file, revisions, err := h.db.OpenArtwork(t.Context(), store.Scope{LibraryIDs: []string{series}}, episode.ID, "primary")
	check(t, err)
	check(t, file.Close())
	if revisions.Advertised != newInherited.Revision || revisions.Content != newOwn.Revision {
		t.Fatalf("opening a missing frame resolved the wrong fallback: %+v", revisions)
	}
}

func (h *harness) cachedVariant(revision string, width int) string {
	key := video.Revision("jpeg", [2]string{revision, strconv.Itoa(width)})
	return filepath.Join(h.dir, "artwork-cache", key+".jpg")
}

func (h *harness) waitForVariants(art ...video.Artwork) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, entry := range art {
		for _, width := range []int{160, 320, 640, 1280} {
			path := h.cachedVariant(entry.Revision, width)
			for {
				if info, err := os.Stat(path); err == nil && info.Size() > 0 {
					break
				}
				if time.Now().After(deadline) {
					h.t.Fatalf("missing width %d in cache for %+v", width, entry)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
}

func assertPrimary(t *testing.T, item video.Item, from video.ItemKind) video.Artwork {
	t.Helper()
	for _, art := range item.Artwork {
		if art.Kind == "primary" && art.InheritedFrom == from && art.Revision != "" {
			return art
		}
	}
	t.Fatalf("expected primary artwork with source %q for %s, got %+v", from, item.Title, item.Artwork)
	return video.Artwork{}
}

func assertArtworkJPEG(t *testing.T, response result, art video.Artwork, width, height int) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(response.body))
	check(t, err)
	if img.Bounds().Size() != image.Pt(width, height) || response.header.Get("Content-Type") != "image/jpeg" ||
		response.header.Get("Iglo-Artwork-Revision") != art.Revision || response.header.Get("ETag") == "" ||
		response.header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("unexpected artwork dimensions or headers: %v, %v", img.Bounds(), response.header)
	}
}
