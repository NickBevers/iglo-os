package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"iglo/internal/requests"
)

// Checked on 2026-12-11 against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685.
// SeriesLookupController and MovieLookupController expose term, remotePoster
// and provider IDs. SeriesResource and MovieResource expose originalLanguage,
// genres and library fields. Radarr exposes TMDB keywords as names.
type requestMedia struct {
	ID               int
	TmdbID           int
	TvdbID           int
	Title            string
	Year             int
	Overview         string
	RemotePoster     string
	OriginalLanguage struct {
		ID   int
		Name string
	}
	Genres     []string
	Keywords   []string
	SeriesType string
	Monitored  bool
	HasFile    bool
	Seasons    []struct {
		SeasonNumber int
		Monitored    bool
		Statistics   struct {
			EpisodeCount     int
			EpisodeFileCount int
		}
	}
	Tags             []int
	QualityProfileID int
	Added            time.Time
}

const requestTag = "iglo-request"

type requestTagResource struct {
	ID    int
	Label string
}

type RequestApp struct {
	kind    requests.Kind
	api     *servarr
	routing RequestRouting
}

func NewRequestApp(kind requests.Kind, endpoint, key string, client *http.Client, routing RequestRouting) RequestApp {
	name := "radarr"
	if kind == requests.Series {
		name = "sonarr"
	}
	return RequestApp{kind: kind, api: newServarr(name, endpoint, "v3", key, client), routing: routing}
}

func (a RequestApp) resource() (path, idField string) {
	if a.kind == requests.Series {
		return "/series", "tvdbId"
	}
	return "/movie", "tmdbId"
}

func (a RequestApp) externalID(m requestMedia) int {
	if a.kind == requests.Series {
		return m.TvdbID
	}
	return m.TmdbID
}

func (a RequestApp) title(m requestMedia) requests.Title {
	anime := hasRequestLabel(m.Keywords, "anime")
	if a.kind == requests.Series {
		// Sonarr lookup does not expose TMDB keywords. Use TVDB's Anime genre
		// or Japanese animation, and honor the series type for existing titles.
		anime = m.SeriesType == "anime" || hasRequestLabel(m.Genres, "anime") ||
			(m.OriginalLanguage.ID == 8 && hasRequestLabel(m.Genres, "animation"))
	}
	return requests.Title{
		Kind: a.kind, ID: a.externalID(m), Title: m.Title, Year: m.Year,
		Overview: m.Overview, Poster: m.RemotePoster, Language: m.OriginalLanguage.Name,
		Anime: anime, Status: requests.Absent,
	}
}

func hasRequestLabel(values []string, label string) bool {
	return slices.ContainsFunc(values, func(value string) bool { return strings.EqualFold(value, label) })
}

func (a RequestApp) profiles(ctx context.Context) ([]seerrProfile, error) {
	var profiles []seerrProfile
	err := a.api.do(ctx, http.MethodGet, "/qualityprofile", nil, &profiles)
	return profiles, err
}

func (a RequestApp) library(ctx context.Context, id int) ([]requestMedia, error) {
	path, idField := a.resource()
	if id != 0 {
		path += "?" + idField + "=" + strconv.Itoa(id)
	}
	var titles []requestMedia
	err := a.api.do(ctx, http.MethodGet, path, nil, &titles)
	return titles, err
}

func (a RequestApp) lookup(ctx context.Context, term string) ([]requestMedia, error) {
	path, _ := a.resource()
	var titles []requestMedia
	err := a.api.do(ctx, http.MethodGet, path+"/lookup?term="+url.QueryEscape(term), nil, &titles)
	return titles, err
}

func (a RequestApp) Search(ctx context.Context, in requests.Search) ([]requests.Title, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	var found []requestMedia
	var profiles []seerrProfile
	var errs [2]error
	var reads sync.WaitGroup
	reads.Go(func() { found, errs[0] = a.lookup(ctx, in.Query) })
	reads.Go(func() { profiles, errs[1] = a.profiles(ctx) })
	reads.Wait()
	if err := errors.Join(errs[:]...); err != nil {
		return nil, err
	}

	var queue map[int]*int
	var library []requestMedia
	if slices.ContainsFunc(found, func(m requestMedia) bool { return m.ID > 0 }) {
		reads.Go(func() { queue, errs[0] = a.queue(ctx) })
		// Checked on 2026-12-12. Sonarr v4.0.20.3014 lookup omits season
		// statistics. Radarr v6.4.4.10685 lookup skips LinkMovieStatistics,
		// which sets hasFile.
		reads.Go(func() { library, errs[1] = a.library(ctx, 0) })
		reads.Wait()
		if err := errors.Join(errs[:]...); err != nil {
			return nil, err
		}
	}

	byID := make(map[int]requestMedia, len(library))
	for _, m := range library {
		if m.ID > 0 {
			byID[a.externalID(m)] = m
		}
	}
	result := make([]requests.Title, 0, min(len(found), 24))
	seen := map[int]bool{}
	for _, m := range found {
		t := a.title(m)
		if t.ID <= 0 || seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		if local, exists := byID[t.ID]; exists {
			a.applyStatus(&t, local, queue)
			t.Profile = requestProfileName(profiles, local.QualityProfileID)
		} else {
			dutch := m.OriginalLanguage.ID == 7
			normal := a.route(false, dutch, false, profiles)
			anime := a.route(true, dutch, false, profiles)
			t.Routing = &requests.RoutingOptions{
				NormalProfile: normal.profile.Name, AnimeProfile: anime.profile.Name,
				AnimeRoot: anime.animeRoot,
				FourKDefault: a.kind == requests.Film && a.routing.UHDFilms &&
					(normal.profile.Name == films4KProfile || normal.profile.Name == dutch4KProfile),
			}
			if a.kind == requests.Film && !a.routing.UHDFilms {
				uhd := a.route(false, dutch, true, profiles)
				if uhd.profile.ID != normal.profile.ID && (!dutch || uhd.profile.Name == dutch4KProfile) {
					t.Routing.FourKProfile = uhd.profile.Name
				}
			}
		}
		result = append(result, t)
		if len(result) == 24 {
			break
		}
	}
	return result, nil
}

type RequestRouting struct {
	UHDFilms      bool
	RegularFolder string
	AnimeFolder   string
}

// LoadRequestRouting uses the same folder defaults as configure on older stacks.
func LoadRequestRouting(kind requests.Kind, settingsPath string, cfg Config) (RequestRouting, error) {
	movies, series := cfg.folders()
	anime, animeMovies := cfg.animeFolders()
	if kind == requests.Series {
		return RequestRouting{RegularFolder: series, AnimeFolder: anime}, nil
	}
	saved, err := readMediaSettings(settingsPath)
	if err != nil {
		return RequestRouting{}, err
	}
	return RequestRouting{UHDFilms: saved.Settings.UHDFilms, RegularFolder: movies, AnimeFolder: animeMovies}, nil
}

func (a RequestApp) roots(ctx context.Context) ([]string, error) {
	var roots []struct{ Path string }
	if err := a.api.do(ctx, http.MethodGet, "/rootfolder", nil, &roots); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(roots))
	for _, root := range roots {
		paths = append(paths, strings.TrimRight(root.Path, "/"))
	}
	return paths, nil
}

type requestRoute struct {
	profile   seerrProfile
	animeRoot bool
	tag       string
}

func (a RequestApp) route(anime, dutch, force4K bool, profiles []seerrProfile) requestRoute {
	isFilm := a.kind == requests.Film
	uhd := isFilm && (a.routing.UHDFilms || force4K)
	normalProfiles := sonarrProfiles
	if isFilm {
		normalProfiles = radarrProfiles
		if uhd {
			// Seerr's Films in 4K setting changes the normal Radarr profile.
			normalProfiles = append([]string{films4KProfile}, normalProfiles...)
		}
	}
	normal, _ := pickProfile(profiles, normalProfiles)
	if anime {
		if !isFilm {
			// Seerr's anime TV route keeps its root, type and tag if the
			// anime profile falls back to the normal Sonarr profile.
			profile, _ := pickProfile(profiles, animeProfiles)
			return requestRoute{profile, true, animeTag}
		}
		// Seerr's TMDB anime keyword override (210024) needs its named
		// profile. Without it the film uses the normal profile and root.
		if profile := namedRequestProfile(profiles, animeFilmProfile); profile.ID > 0 {
			return requestRoute{profile, true, animeTag}
		}
		return requestRoute{profile: normal}
	}
	if dutch {
		// Seerr's nl override selects the Dutch profile and tag when they
		// have been configured. The film override follows Films in 4K.
		if uhd {
			if profile := namedRequestProfile(profiles, dutch4KProfile); profile.ID > 0 {
				return requestRoute{profile, false, "dutch"}
			}
		}
		// Keep the Dutch route when the Dutch 4K profile is missing.
		if profile := namedRequestProfile(profiles, dutchProfile); profile.ID > 0 {
			return requestRoute{profile, false, "dutch"}
		}
	}
	return requestRoute{profile: normal}
}

func requestProfileName(profiles []seerrProfile, id int) string {
	for _, profile := range profiles {
		if profile.ID == id {
			return profile.Name
		}
	}
	return ""
}

func namedRequestProfile(profiles []seerrProfile, name string) seerrProfile {
	index := slices.IndexFunc(profiles, func(p seerrProfile) bool { return p.Name == name && p.ID > 0 })
	if index < 0 {
		return seerrProfile{}
	}
	return profiles[index]
}

func (a RequestApp) Add(ctx context.Context, in requests.Add) (requests.AddResult, error) {
	if err := in.Validate(); err != nil {
		return requests.AddResult{}, err
	}
	existing, err := a.existingRequest(ctx, in.ID, false)
	if err != nil || existing.Title.ID != 0 {
		return existing, err
	}

	prefix := "tmdb:"
	if a.kind == requests.Series {
		prefix = "tvdb:"
	}
	var found []requestMedia
	var profiles []seerrProfile
	var roots []string
	var errs [3]error
	var reads sync.WaitGroup
	reads.Go(func() { found, errs[0] = a.lookup(ctx, prefix+strconv.Itoa(in.ID)) })
	reads.Go(func() { profiles, errs[1] = a.profiles(ctx) })
	reads.Go(func() { roots, errs[2] = a.roots(ctx) })
	reads.Wait()
	if err := errors.Join(errs[:]...); err != nil {
		return requests.AddResult{}, err
	}
	index := slices.IndexFunc(found, func(m requestMedia) bool { return a.externalID(m) == in.ID })
	if index < 0 {
		return requests.AddResult{Problem: "This title is no longer in the catalogue."}, nil
	}

	m := found[index]
	t := a.title(m)
	route := a.route(*in.Anime, m.OriginalLanguage.ID == 7, in.FourK, profiles)
	if route.profile.ID <= 0 {
		return requests.AddResult{Problem: "No quality profile is available in Sonarr or Radarr."}, nil
	}
	folder := a.routing.RegularFolder
	if route.animeRoot {
		folder = a.routing.AnimeFolder
	}
	root := "/data/media/" + folder
	if !ValidFolder(folder) || !slices.Contains(roots, root) {
		return requests.AddResult{Problem: "The configured media root is missing from Sonarr or Radarr."}, nil
	}
	t.Anime = route.animeRoot

	tag, err := a.api.ensureTag(ctx, requestTag)
	if err != nil || tag <= 0 {
		return requests.AddResult{}, errors.New("could not set the request tag")
	}
	tags := []int{tag}
	if route.tag != "" {
		id, err := a.api.ensureTag(ctx, route.tag)
		if err != nil || id <= 0 {
			return requests.AddResult{}, errors.New("could not set the routing tag")
		}
		tags = append(tags, id)
	}

	// MovieController and SeriesController create the title with the supplied
	// tags and monitoring options. The marker is saved as part of the add.
	path, idField := a.resource()
	body := map[string]any{
		idField: in.ID, "title": m.Title, "qualityProfileId": route.profile.ID,
		"rootFolderPath": root, "monitored": true, "tags": tags,
	}
	if a.kind == requests.Series {
		seriesType, monitor, monitorNew := "standard", "all", "all"
		if t.Anime {
			seriesType = "anime"
		}
		if in.Seasons == "first" {
			monitor, monitorNew = "firstSeason", "none"
		}
		body["seriesType"] = seriesType
		body["seasonFolder"] = true
		body["monitorNewItems"] = monitorNew
		body["addOptions"] = map[string]any{"monitor": monitor, "searchForMissingEpisodes": true}
	} else {
		body["minimumAvailability"] = "released"
		body["addOptions"] = map[string]bool{"searchForMovie": true}
	}

	var added requestMedia
	if err := a.api.do(ctx, http.MethodPost, path, body, &added); err != nil {
		// The app can accept another add after the initial check. Also recover
		// the result if the add was saved before the response was lost.
		if existing, readErr := a.existingRequest(ctx, in.ID, true); readErr == nil && existing.Title.ID != 0 {
			return existing, nil
		}
		return requests.AddResult{}, err
	}

	t.Profile = route.profile.Name
	t.Added = added.Added
	a.applyStatus(&t, added, nil)
	return requests.AddResult{Title: t}, nil
}

func (a RequestApp) existingRequest(ctx context.Context, id int, recoverFailedPost bool) (requests.AddResult, error) {
	found, err := a.library(ctx, id)
	if err != nil {
		return requests.AddResult{}, err
	}
	for _, local := range found {
		if local.ID > 0 && a.externalID(local) == id {
			t := a.title(local)
			a.applyStatus(&t, local, nil)
			result := requests.AddResult{Title: t, Duplicate: true}
			// Arr saves the request tag with the title. Tag assignments have
			// no timestamp, so use the title's Added time for retry recovery.
			age := time.Since(local.Added)
			if !recoverFailedPost || age < 0 || age > requests.RetryWindow {
				return result, nil
			}
			tags, err := a.tags(ctx)
			if err != nil {
				return requests.AddResult{}, err
			}
			if !hasRequestTag(local, tags, requestTag) {
				return result, nil
			}
			profiles, err := a.profiles(ctx)
			if err != nil {
				return requests.AddResult{}, err
			}
			t.Profile = requestProfileName(profiles, local.QualityProfileID)
			t.Added = local.Added
			t.Anime = hasRequestTag(local, tags, animeTag)
			return requests.AddResult{Title: t}, nil
		}
	}
	return requests.AddResult{}, nil
}

func (a RequestApp) tags(ctx context.Context) ([]requestTagResource, error) {
	var tags []requestTagResource
	err := a.api.do(ctx, http.MethodGet, "/tag", nil, &tags)
	return tags, err
}

func hasRequestTag(m requestMedia, tags []requestTagResource, label string) bool {
	return slices.ContainsFunc(tags, func(tag requestTagResource) bool {
		return tag.Label == label && slices.Contains(m.Tags, tag.ID)
	})
}

func (a RequestApp) List(ctx context.Context) ([]requests.Title, error) {
	titles := []requests.Title{}
	tags, err := a.tags(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(tags, func(tag requestTagResource) bool { return tag.Label == requestTag }) {
		return titles, nil
	}
	var library []requestMedia
	var profiles []seerrProfile
	var queue map[int]*int
	var errs [3]error
	var reads sync.WaitGroup
	reads.Go(func() { library, errs[0] = a.library(ctx, 0) })
	reads.Go(func() { queue, errs[1] = a.queue(ctx) })
	reads.Go(func() { profiles, errs[2] = a.profiles(ctx) })
	reads.Wait()
	if err := errors.Join(errs[:]...); err != nil {
		return nil, err
	}
	names := make(map[int]string, len(profiles))
	for _, p := range profiles {
		names[p.ID] = p.Name
	}
	for _, m := range library {
		if !hasRequestTag(m, tags, requestTag) {
			continue
		}
		t := a.title(m)
		t.Overview, t.Poster = "", ""
		t.Anime = hasRequestTag(m, tags, animeTag)
		t.Added = m.Added
		t.Profile = names[m.QualityProfileID]
		a.applyStatus(&t, m, queue)
		titles = append(titles, t)
	}
	return titles, nil
}

func (a RequestApp) applyStatus(t *requests.Title, m requestMedia, queue map[int]*int) {
	if progress, queued := queue[m.ID]; queued {
		t.Status, t.Progress = requests.Downloading, progress
		return
	}
	available := m.HasFile
	if a.kind == requests.Series {
		files, episodes := 0, 0
		for _, season := range m.Seasons {
			if season.SeasonNumber > 0 && (season.Monitored || !m.Monitored) {
				files += season.Statistics.EpisodeFileCount
				episodes += season.Statistics.EpisodeCount
			}
		}
		available = files > 0 && files >= episodes
	}
	switch {
	case available:
		t.Status = requests.Available
	case m.Monitored:
		t.Status = requests.Missing
	default:
		t.Status = requests.Unmonitored
	}
}

// Both QueueControllers return paged records. QueueResource uses bytes for
// size and sizeleft. A Sonarr download can have one record per episode.
func (a RequestApp) queue(ctx context.Context) (map[int]*int, error) {
	type download struct {
		ID         int
		SeriesID   int
		MovieID    int
		DownloadID string
		Size       float64
		SizeLeft   float64
	}
	type downloadKey struct {
		title int
		id    string
	}
	type sizes struct{ total, left float64 }
	seen := map[downloadKey]bool{}
	totals := map[int]sizes{}
	for page := 1; ; page++ {
		const pageSize = 100
		var result struct {
			Records      []download
			TotalRecords int
		}
		path := fmt.Sprintf("/queue?page=%d&pageSize=%d", page, pageSize)
		if err := a.api.do(ctx, http.MethodGet, path, nil, &result); err != nil {
			return nil, err
		}
		for _, d := range result.Records {
			id := max(d.MovieID, d.SeriesID)
			if id == 0 {
				continue
			}
			key := downloadKey{id, d.DownloadID}
			if key.id == "" {
				key.id = strconv.Itoa(d.ID)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			t := totals[id]
			t.total += max(0, d.Size)
			t.left += min(max(0, d.SizeLeft), max(0, d.Size))
			totals[id] = t
		}
		if len(result.Records) == 0 || page*pageSize >= result.TotalRecords {
			break
		}
	}
	progress := make(map[int]*int, len(totals))
	for id, t := range totals {
		progress[id] = nil
		if t.total > 0 {
			p := int((t.total - t.left) * 100 / t.total)
			progress[id] = &p
		}
	}
	return progress, nil
}
