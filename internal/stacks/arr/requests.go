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
	"unicode/utf8"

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

	var queue map[int]queuedTitle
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
	var queue map[int]queuedTitle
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

func (a RequestApp) applyStatus(t *requests.Title, m requestMedia, queue map[int]queuedTitle) {
	files, episodes := 0, 0
	available := m.HasFile
	if a.kind == requests.Series {
		for _, season := range m.Seasons {
			if season.SeasonNumber > 0 && (season.Monitored || !m.Monitored) {
				files += season.Statistics.EpisodeFileCount
				episodes += season.Statistics.EpisodeCount
			}
		}
		// Checked on 2026-12-14 in SeriesStatisticsRepository of Sonarr
		// v4.0.20.3014: episodeCount counts monitored aired episodes and every
		// episode with a file. So a file count at or above it means nothing
		// is missing, even if the count is 0.
		available = files > 0 && files >= episodes
		t.EpisodeFiles, t.Episodes = files, episodes
	}
	if queued, ok := queue[m.ID]; ok {
		t.Status, t.Reason = queued.status, queued.reason
		if queued.status == requests.Downloading {
			t.Progress = queued.progress
		}
		return
	}
	switch {
	case available:
		t.Status = requests.Available
	case m.Monitored && files > 0:
		t.Status = requests.Partial
	case m.Monitored:
		t.Status = requests.Missing
	default:
		t.Status = requests.Unmonitored
	}
}

// queuedTitle is the queue of one title, collapsed over its records.
type queuedTitle struct {
	status   requests.Status
	progress *int
	reason   string
}

// queueRecord holds the QueueResource fields that set a title's state.
// Checked on 2026-12-14 against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685:
// QueueResource has status (QueueStatus), trackedDownloadStatus (ok, warning,
// error), trackedDownloadState (downloading, importBlocked, importPending,
// importing, imported, failedPending, failed, ignored) and statusMessages,
// each with a title and messages. STJson writes enums in camel case.
type queueRecord struct {
	ID                    int
	SeriesID              int
	MovieID               int
	DownloadID            string
	Size                  float64
	SizeLeft              float64
	Status                string
	TrackedDownloadStatus string
	TrackedDownloadState  string
	StatusMessages        []struct {
		Title    string
		Messages []string
	}
}

// queueStatus ranks a record: an import problem beats importing, and
// importing beats downloading. A state from a newer Arr counts as
// downloading. The tracked fields are nullable upstream, so a queue status of
// failed or warning on its own is a problem too.
func queueStatus(d queueRecord) requests.Status {
	is := strings.EqualFold
	switch {
	case is(d.TrackedDownloadStatus, "warning") || is(d.TrackedDownloadStatus, "error") ||
		is(d.TrackedDownloadState, "importBlocked") || is(d.TrackedDownloadState, "failedPending") ||
		is(d.TrackedDownloadState, "failed") || is(d.Status, "failed") || is(d.Status, "warning"):
		return requests.ImportProblem
	case is(d.TrackedDownloadState, "importPending") || is(d.TrackedDownloadState, "importing") ||
		is(d.Status, "completed"):
		return requests.Importing
	}
	return requests.Downloading
}

var queueRank = map[requests.Status]int{requests.Downloading: 0, requests.Importing: 1, requests.ImportProblem: 2}

// Both QueueControllers return paged records. QueueResource uses bytes for
// size and sizeleft. A Sonarr download can have one record per episode.
func (a RequestApp) queue(ctx context.Context) (map[int]queuedTitle, error) {
	type downloadKey struct {
		title int
		id    string
	}
	type sizes struct{ total, left float64 }
	seen := map[downloadKey]bool{}
	totals := map[int]sizes{}
	states := map[int]requests.Status{}
	titles := map[int][]string{}
	messages := map[int][]string{}
	for page := 1; ; page++ {
		const pageSize = 100
		var result struct {
			Records      []queueRecord
			TotalRecords int
		}
		path := fmt.Sprintf("/queue?page=%d&pageSize=%d", page, pageSize)
		if err := a.api.do(ctx, http.MethodGet, path, nil, &result); err != nil {
			return nil, err
		}
		for _, d := range result.Records {
			id := max(d.MovieID, d.SeriesID)
			// Checked on 2026-12-14: DownloadMonitoringService drops imported
			// downloads on its next refresh, but QueueService can still list
			// one in between. The library decides the state of those files.
			if id == 0 || strings.EqualFold(d.TrackedDownloadState, "imported") {
				continue
			}
			// Every record counts for the state, even one of a download seen
			// before. Only the sizes are counted once per download.
			status := queueStatus(d)
			if current, ok := states[id]; !ok || queueRank[status] > queueRank[current] {
				states[id] = status
			}
			if status == requests.ImportProblem {
				for _, m := range d.StatusMessages {
					titles[id] = append(titles[id], m.Title)
					messages[id] = append(messages[id], m.Messages...)
				}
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
	queued := make(map[int]queuedTitle, len(totals))
	for id, t := range totals {
		q := queuedTitle{status: states[id]}
		if t.total > 0 {
			p := int((t.total - t.left) * 100 / t.total)
			q.progress = &p
		}
		if q.status == requests.ImportProblem {
			q.reason = problemReason(titles[id], messages[id], a.appName())
		}
		queued[id] = q
	}
	return queued, nil
}

func (a RequestApp) appName() string {
	if a.kind == requests.Series {
		return "Sonarr"
	}
	return "Radarr"
}

// problemReasons maps the start of a known queue warning to a fixed
// explanation. "%s" becomes Sonarr or Radarr. Checked on 2026-12-14 against
// Sonarr v4.0.20.3014 and Radarr v6.4.4.10685: CompletedDownloadService,
// FailedDownloadService, TrackedDownloadService, the import specifications
// and the import services. More specific entries come first.
var problemReasons = []struct{ prefix, reason string }{
	// CompletedDownloadService warns this way about a finished download.
	{"Download wasn't grabbed by Sonarr and not in a category", "%s did not grab this download. Import it by hand in %s."},
	{"Download wasn't grabbed by Radarr and not in a category", "%s did not grab this download. Import it by hand in %s."},
	// Sonarr's FailedDownloadService says only this about a download that
	// failed or is encrypted.
	{"Download wasn't grabbed by", "%s did not grab this download, and it failed or is encrypted. Remove it in the download client."},
	{"Series title mismatch", "The release name does not match the series. Import it by hand in %s."},
	{"Movie title mismatch", "The release name does not match the film. Import it by hand in %s."},
	{"Found matching series via grab history", "The release only matched by its grab. Import it by hand in %s."},
	{"Found matching movie via grab history", "The release only matched by its grab. Import it by hand in %s."},
	{"Unable to parse", "%s could not read the release name. Import it by hand."},
	{"Unable to import automatically, found multiple", "The release matches more than one title. Import it by hand in %s."},
	{"No files found are eligible for import", "The download has no files that can be imported."},
	{"Download doesn't contain intermediate path", "The download client did not report a finished folder."},
	{"Download is encrypted", "The download is encrypted and cannot be imported."},
	{"Download has failed", "The download failed in the download client."},
	{"Not an upgrade for existing", "The file is not better than the one in the library."},
	{"Not a Custom Format upgrade for existing", "The file is not better than the one in the library."},
	{"Not a quality revision upgrade", "The file is not a newer version of the one in the library."},
	{"Episode file already imported", "This file was already imported."},
	{"Movie file already imported", "This file was already imported."},
	{"Episode has already been imported", "This file was already imported."},
	{"Movie has already been imported", "This file was already imported."},
	{"Episode file on disk contains more episodes", "The file in the library holds more episodes than this one."},
	{"Single episode file contains all episodes", "One file seems to hold a whole season. Import it by hand in %s."},
	{"Single episode split into multiple files", "The episode is split over several files."},
	{"Not enough free space", "There is not enough free space to import."},
	{"Episode does not have an absolute episode number", "The episode is too new. %s waits for its details."},
	{"Episode does not have a title", "The episode is too new. %s waits for its details."},
	{"Episode has a TBA title", "The episode is too new. %s waits for its details."},
	{"This show has individual episode mappings on TheXEM", "The episode numbers wait for TheXEM."},
	{"File is suspected multi-part file", "Films in several parts are not supported."},
	{"No audio tracks detected", "The file has no audio."},
	{"Unable to determine if file is a sample", "%s could not tell if the file is a sample."},
	{"File is still being unpacked", "The download is still being unpacked."},
	{"Invalid season or episode", "The file could not be matched. Import it by hand in %s."},
	{"Invalid movie", "The file could not be matched. Import it by hand in %s."},
	{"Episodes not selected", "The file could not be matched. Import it by hand in %s."},
	{"Partial season packs are not supported", "Partial season packs are not supported."},
	{"Extras are not supported", "Extras are not supported."},
	{"Failed to import episode, Destination already exists", "A file with the same name is already in the library."},
	{"Failed to import movie, Destination already exists", "A file with the same name is already in the library."},
	{"Failed to import episode, Root folder missing", "The library folder is missing."},
	{"Failed to import movie, Root folder missing", "The library folder is missing."},
	{"Failed to import episode, unable to move existing file", "The old file could not be moved to the recycle bin."},
	{"Failed to import movie, unable to move existing file", "The old file could not be moved to the recycle bin."},
	{"Failed to import", "%s could not import the file."},
	{"Unexpected error processing file", "%s could not import the file."},
}

// problemTitles are the only status message titles that are a summary.
// Every other title is a release or file name, so titles never go through
// the tables above.
var problemTitles = map[string]string{
	"one or more episodes expected in this release were not imported or missing from the release": "Some episodes in this release were not imported.",
	"one or more movies expected in this release were not imported or missing":                    "Some films in this release were not imported.",
}

// problemContains holds known warnings whose fixed text is not at the start.
var problemContains = []struct{ part, reason string }{
	{"is not a valid local path", "%s cannot reach the download folder. Check the remote path mapping."},
	{"not found in the grabbed release", "The file does not match the grabbed release. Import it by hand in %s."},
	{"unexpected considering the", "The file does not match its folder name. Import it by hand in %s."},
}

const reasonLimit = 200

// problemReason turns queue status messages into one short reason the user
// can act on. Only known Sonarr and Radarr warnings count, and each becomes a
// fixed explanation. No text from the queue reaches the browser, because it
// can hold paths, release names, trackers and keys.
func problemReason(titles, messages []string, app string) string {
	var parts []string
	add := func(reason string) {
		reason = strings.ReplaceAll(reason, "%s", app)
		if !slices.Contains(parts, reason) {
			parts = append(parts, reason)
		}
	}
	for _, title := range titles {
		if reason, ok := problemTitles[strings.ToLower(strings.TrimSpace(title))]; ok {
			add(reason)
		}
	}
	for _, message := range messages {
		message = strings.TrimSpace(message)
		// A release name can start with Sample, so this one must match whole.
		if strings.EqualFold(message, "Sample") {
			add("The file is a sample.")
			continue
		}
		if i := slices.IndexFunc(problemReasons, func(r struct{ prefix, reason string }) bool {
			return len(message) >= len(r.prefix) && strings.EqualFold(message[:len(r.prefix)], r.prefix)
		}); i >= 0 {
			add(problemReasons[i].reason)
			continue
		}
		lower := strings.ToLower(message)
		for _, c := range problemContains {
			if strings.Contains(lower, c.part) {
				add(c.reason)
				break
			}
		}
	}
	reason := strings.Join(parts, " ")
	if reason == "" {
		return app + " could not import this download. Check its queue."
	}
	if utf8.RuneCountInString(reason) <= reasonLimit {
		return reason
	}
	// Fixed sentences only, so cut after the last whole one that fits.
	cut := ""
	for _, part := range parts {
		next := strings.TrimSpace(cut + " " + part)
		if utf8.RuneCountInString(next) > reasonLimit {
			break
		}
		cut = next
	}
	return cut
}
