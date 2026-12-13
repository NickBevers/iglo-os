// Package arr wires the media stack together after `docker compose up`:
// logins, root folders, download client, indexer sync, subtitles and Jellyfin.
// Every step is safe to run again.
package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// How the apps reach each other on the compose network. Services behind the
// VPN share gluetun's network, so they're reached as gluetun:<port>.
const (
	radarrInternalURL   = "http://radarr:7878"
	sonarrInternalURL   = "http://sonarr:8989"
	prowlarrInternalURL = "http://gluetun:9696"
	qbittorrentHost     = "gluetun"
	qbittorrentPort     = 8080
	qbittorrentName     = "qBittorrent"
	radarrCategory      = "radarr"
	sonarrCategory      = "tv-sonarr"
	// Prowlarr shares gluetun's network with FlareSolverr.
	flaresolverrURL = "http://localhost:8191/"

	seedRatio   = 2.0
	seedMinutes = 7 * 24 * 60
	// In the qBittorrent API, share limit action 0 stops the torrent.
	qbittorrentStopTorrent = 0
	maxDownloads           = 3
	qbittorrentNoLimit     = -1
)

type Config struct {
	Username string
	Password string

	RadarrAPIKey   string
	SonarrAPIKey   string
	ProwlarrAPIKey string

	// Optional. JellyfinURL is how this tool reaches Jellyfin.
	// JellyfinInternalURL is how Radarr and Sonarr reach it (defaults to JellyfinURL).
	JellyfinURL         string
	JellyfinInternalURL string
	JellyfinAPIKey      string
	// Optional. With an OpenSubtitles.com account, Bazarr also uses that source.
	OpenSubtitlesUsername string
	OpenSubtitlesPassword string

	// Optional. With a Jellyfin admin, this tool also does the setup of Seerr.
	JellyfinAdminUsername string
	JellyfinAdminPassword string

	SubtitleLanguages []string

	// MoviesFolder and SeriesFolder are folders in the media share. Empty
	// means movies and tv, the folders of installs from before they could be chosen.
	MoviesFolder string
	SeriesFolder string
	// AnimeFolder and AnimeMoviesFolder are the folders for anime series and
	// films, each with a root folder in Sonarr or Radarr and a Jellyfin
	// library. Empty keeps anime in the series and movies folders, like
	// installs from before they existed.
	AnimeFolder       string
	AnimeMoviesFolder string

	// AnimeIndexers adds the public anime trackers Nyaa.si and Anime Tosho to Prowlarr.
	AnimeIndexers bool

	// FlareSolverr runs, for indexers behind Cloudflare. Without it, Prowlarr
	// gets no FlareSolverr proxy.
	FlareSolverr bool

	// DataDir is /data on this machine, which the containers see as /data.
	DataDir          string
	BazarrConfigPath string
	Endpoints        Endpoints

	// QBittorrentTempPassword returns the one-time password qBittorrent logs on first start.
	QBittorrentTempPassword func(context.Context) (string, error)
	// ForwardedPort returns the port that the VPN forwarded, or 0 when there
	// is none yet. Optional.
	ForwardedPort func(context.Context) (int, error)
	// SyncProfiles runs Recyclarr once, so its quality profiles exist before
	// Seerr picks them. Optional: without it, Recyclarr makes them within a day.
	SyncProfiles func(context.Context) error
	Logf         func(format string, args ...any)
}

// Endpoints are the published ports this tool uses to reach the apps.
type Endpoints struct {
	Radarr      string
	Sonarr      string
	Prowlarr    string
	QBittorrent string
	Bazarr      string
	Seerr       string
}

var DefaultEndpoints = Endpoints{
	Radarr:      "http://localhost:7878",
	Sonarr:      "http://localhost:8989",
	Prowlarr:    "http://localhost:9696",
	QBittorrent: "http://localhost:8080",
	Bazarr:      "http://localhost:6767",
	Seerr:       "http://localhost:5055",
}

func Configure(ctx context.Context, cfg Config) error {
	client := &http.Client{Timeout: 30 * time.Second}

	radarr := newServarr("radarr", cfg.Endpoints.Radarr, "v3", cfg.RadarrAPIKey, client)
	sonarr := newServarr("sonarr", cfg.Endpoints.Sonarr, "v3", cfg.SonarrAPIKey, client)
	prowlarr := newServarr("prowlarr", cfg.Endpoints.Prowlarr, "v1", cfg.ProwlarrAPIKey, client)
	qbit := newQBittorrent(cfg.Endpoints.QBittorrent, client)

	movies, series := cfg.folders()
	anime, animeMovies := cfg.animeFolders()
	for _, name := range []string{movies, series, anime, animeMovies} {
		if !ValidFolder(name) {
			return fmt.Errorf("invalid media folder %q", name)
		}
	}

	for _, dir := range []string{"media/" + movies, "media/" + series, "media/" + anime, "media/" + animeMovies, "downloads/torrents"} {
		if err := makeDataDir(filepath.Join(cfg.DataDir, dir)); err != nil {
			return err
		}
	}

	cfg.Logf("Waiting for the apps to start")
	for _, app := range []interface{ ready(context.Context) error }{radarr, sonarr, prowlarr, qbit} {
		if err := waitFor(ctx, app.ready); err != nil {
			return err
		}
	}

	steps := []struct {
		name string
		run  func(context.Context) error
	}{
		{"qBittorrent", func(ctx context.Context) error { return configureQBittorrent(ctx, cfg, qbit) }},
		{"Radarr", func(ctx context.Context) error {
			return configureServarr(ctx, cfg, radarr, []string{movies, animeMovies}, "movieCategory", radarrCategory)
		}},
		{"Sonarr", func(ctx context.Context) error {
			return configureServarr(ctx, cfg, sonarr, []string{series, anime}, "tvCategory", sonarrCategory)
		}},
		{"Prowlarr", func(ctx context.Context) error { return configureProwlarr(ctx, cfg, prowlarr) }},
		{"Bazarr", func(ctx context.Context) error { return configureBazarr(ctx, cfg, client) }},
	}
	if cfg.JellyfinURL != "" && cfg.JellyfinAPIKey != "" {
		steps = append(steps, struct {
			name string
			run  func(context.Context) error
		}{"Jellyfin libraries", func(ctx context.Context) error { return configureJellyfin(ctx, cfg, client) }})
	}

	for _, step := range steps {
		cfg.Logf("Configuring %s", step.name)
		if err := step.run(ctx); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}

	cfg.Logf("Configuring anime")
	tags := configureAnime(ctx, cfg, sonarr, radarr)
	keepAnimeOnAnimeTrackers(ctx, cfg, prowlarr, sonarr, radarr, tags)

	// Recyclarr fetches the TRaSH Guides from GitHub, so a failure only warns.
	if cfg.SyncProfiles != nil {
		cfg.Logf("Syncing the quality profiles with Recyclarr")
		if err := cfg.SyncProfiles(ctx); err != nil {
			cfg.Logf("Recyclarr could not sync now, it tries again every day: %v", err)
		}
	}

	// Seerr is last and optional: without it, the stack works, and you can
	// still do its setup in the browser.
	if cfg.JellyfinURL != "" && cfg.JellyfinAdminUsername != "" {
		cfg.Logf("Configuring Seerr")
		seerr := newSeerr(cfg.Endpoints.Seerr, 30*time.Second)
		err := waitFor(ctx, func(ctx context.Context) error {
			return seerr.do(ctx, http.MethodGet, "/settings/public", nil, nil)
		})
		if err == nil {
			err = configureSeerr(ctx, cfg, seerr, tags)
		}
		if err != nil {
			cfg.Logf("Could not set up Seerr, finish its setup in the browser: %v", err)
		}
	}

	return nil
}

func configureQBittorrent(ctx context.Context, cfg Config, qbit *qbittorrent) error {
	// After the first run the password is ours. Before that, use the temporary one.
	if err := qbit.login(ctx, cfg.Username, cfg.Password); err != nil {
		tempPassword, tempErr := cfg.QBittorrentTempPassword(ctx)
		if tempErr != nil {
			return errors.Join(err, tempErr)
		}
		if err := qbit.login(ctx, "admin", tempPassword); err != nil {
			return err
		}
	}

	if err := qbit.excludeExecutables(ctx, qbittorrentPreferences(cfg)); err != nil {
		return err
	}

	for _, category := range []string{radarrCategory, sonarrCategory} {
		if err := qbit.ensureCategory(ctx, category); err != nil {
			return err
		}
	}

	return giveForwardedPort(ctx, cfg, qbit)
}

func qbittorrentPreferences(cfg Config) map[string]any {
	return map[string]any{
		"web_ui_username":   cfg.Username,
		"web_ui_password":   cfg.Password,
		"save_path":         "/data/downloads/torrents",
		"temp_path_enabled": false,
		// Gluetun's port-forward hook calls qBittorrent on 127.0.0.1 without a login.
		"bypass_local_auth": true,
		// Radarr and Sonarr copy downloads to the NAS and only delete the local
		// file once qBittorrent stops the torrent. So stop at ratio 2 or after 7 days.
		"max_ratio_enabled":        true,
		"max_ratio":                seedRatio,
		"max_seeding_time_enabled": true,
		"max_seeding_time":         seedMinutes,
		"max_ratio_act":            qbittorrentStopTorrent,
		// At most 3 downloads at once, and no limit on seeds. A queued seed never
		// seeds, so it never reaches the limits above, and its file stays on the
		// downloads disk. The total limit counts seeds too, so it has none either.
		// In qBittorrent 5.3.0, -1 is no limit: it sends the same to libtorrent
		// when queueing is off (sessionimpl.cpp, checked 12 November 2026).
		"queueing_enabled":     true,
		"max_active_downloads": maxDownloads,
		"max_active_uploads":   qbittorrentNoLimit,
		"max_active_torrents":  qbittorrentNoLimit,
		// No log file, so torrent names don't stay behind on disk.
		"file_log_enabled": false,
	}
}

// vpnInterface is Gluetun's tunnel, its default VPN_INTERFACE in v3.41.3.
const vpnInterface = "tun0"

// giveForwardedPort gives qBittorrent the port that the VPN forwarded, as
// Gluetun's port-forward hook does. That hook runs once, when the port is
// new, and can run before the bypass of the local login above. qBittorrent
// then answers 403 and keeps its default port, which no peer can reach. Seen
// on the first real host on 7 November 2026. Without a port yet, the hook
// sends it later, now that it may.
func giveForwardedPort(ctx context.Context, cfg Config, qbit *qbittorrent) error {
	if cfg.ForwardedPort == nil {
		return nil
	}
	port, err := cfg.ForwardedPort(ctx)
	if err != nil || port < 1 || port > 65535 {
		return nil
	}
	if err := qbit.setPreferences(ctx, map[string]any{
		"listen_port": port, "current_network_interface": vpnInterface, "random_port": false, "upnp": false,
	}); err != nil {
		return err
	}
	cfg.Logf("Gave qBittorrent the forwarded port %d", port)
	return nil
}

// configureServarr sets up Radarr or Sonarr with a root folder for each of
// mediaFolders, which may repeat.
func configureServarr(ctx context.Context, cfg Config, app *servarr, mediaFolders []string, categoryField, category string) error {
	if err := app.setLogin(ctx, cfg.Username, cfg.Password); err != nil {
		return err
	}

	for _, folder := range slices.Compact(mediaFolders) {
		if err := app.ensureRootFolder(ctx, "/data/media/"+folder); err != nil {
			return err
		}
	}

	err := app.ensure(ctx, provider{
		resource:       "downloadclient",
		implementation: "QBittorrent",
		name:           qbittorrentName,
		fields: map[string]any{
			"host":        qbittorrentHost,
			"port":        qbittorrentPort,
			"username":    cfg.Username,
			"password":    cfg.Password,
			categoryField: category,
		},
		settings: map[string]any{"enable": true},
	})
	if err != nil {
		return err
	}

	if cfg.JellyfinURL == "" || cfg.JellyfinAPIKey == "" {
		return nil
	}

	jellyfin, err := jellyfinHostFields(cfg)
	if err != nil {
		return err
	}
	jellyfin["apiKey"] = cfg.JellyfinAPIKey
	jellyfin["updateLibrary"] = true

	return app.ensure(ctx, provider{
		resource:       "notification",
		implementation: "MediaBrowser",
		name:           "Jellyfin",
		fields:         jellyfin,
		settings: map[string]any{
			"onDownload":          true,
			"onUpgrade":           true,
			"onRename":            true,
			"onMovieDelete":       true,
			"onMovieFileDelete":   true,
			"onSeriesDelete":      true,
			"onEpisodeFileDelete": true,
		},
	})
}

func jellyfinHostFields(cfg Config) (map[string]any, error) {
	raw := cfg.JellyfinInternalURL
	if raw == "" {
		raw = cfg.JellyfinURL
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}

	port := 80
	if parsed.Scheme == "https" {
		port = 443
	}
	if parsed.Port() != "" {
		port, err = strconv.Atoi(parsed.Port())
		if err != nil {
			return nil, err
		}
	}

	return map[string]any{
		"host":   parsed.Hostname(),
		"port":   port,
		"useSsl": parsed.Scheme == "https",
	}, nil
}

func configureProwlarr(ctx context.Context, cfg Config, prowlarr *servarr) error {
	if err := prowlarr.setLogin(ctx, cfg.Username, cfg.Password); err != nil {
		return err
	}

	apps := []struct {
		implementation string
		url            string
		apiKey         string
	}{
		{"Radarr", radarrInternalURL, cfg.RadarrAPIKey},
		{"Sonarr", sonarrInternalURL, cfg.SonarrAPIKey},
	}
	for _, app := range apps {
		err := prowlarr.ensure(ctx, provider{
			resource:       "applications",
			implementation: app.implementation,
			name:           app.implementation,
			fields: map[string]any{
				"prowlarrUrl": prowlarrInternalURL,
				"baseUrl":     app.url,
				"apiKey":      app.apiKey,
			},
			settings: map[string]any{"syncLevel": "fullSync"},
		})
		if err != nil {
			return err
		}
	}

	if cfg.AnimeIndexers {
		addAnimeIndexers(ctx, cfg, prowlarr)
	}

	if !cfg.FlareSolverr {
		return nil
	}

	return addFlareSolverr(ctx, prowlarr)
}

// animeIndexers are public anime trackers, by their Cardigann definitions in Prowlarr.
var animeIndexers = []struct{ definition, name string }{
	{"nyaasi", "Nyaa.si"},
	{"animetosho-xyz", "Anime Tosho"},
}

// animeSeasonFields let Sonarr find season packs on the anime trackers. A
// season search sends the title with season=1, which both definitions turn
// into "S01"; batches are named "Season 1" or "S1", or have no season at all,
// so the search found nothing. strip_s01 searches the bare title for season
// 1, and sonarr_compatibility writes the season into the release titles, so
// Sonarr sees a season pack. Both default to false in the definitions
// (Prowlarr/Indexers definitions/v11 nyaasi.yml and animetosho-xyz.yml,
// checked 7 November 2026). On the first real host, a season 1 search for
// Sword Art Online then went from 0 results to 44 on Nyaa and 94 on Anime
// Tosho, and Sonarr took a season pack.
var animeSeasonFields = map[string]any{"sonarr_compatibility": true, "strip_s01": true}

// addAnimeIndexers adds the anime trackers to Prowlarr, which syncs them to
// Sonarr and Radarr. A tracker that fails only gets a warning: the stack
// works without it, and you can add it in Prowlarr later. A tracker that is
// there already gets the season fields too.
func addAnimeIndexers(ctx context.Context, cfg Config, prowlarr *servarr) {
	for _, indexer := range animeIndexers {
		err := prowlarr.ensure(ctx, provider{
			resource:       "indexer",
			implementation: "Cardigann",
			definition:     indexer.definition,
			name:           indexer.name,
			forceSave:      true,
			fields:         animeSeasonFields,
			// 1 is the Standard sync profile of Prowlarr.
			settings: map[string]any{"enable": true, "appProfileId": 1},
		})
		if err != nil {
			cfg.Logf("Could not add %s to Prowlarr, add it there yourself: %v", indexer.name, err)
		}
	}
}

func configureBazarr(ctx context.Context, cfg Config, client *http.Client) error {
	var apiKey string
	err := waitFor(ctx, func(context.Context) error {
		key, err := bazarrAPIKey(cfg.BazarrConfigPath)
		apiKey = key
		return err
	})
	if err != nil {
		return err
	}

	app := &bazarr{baseURL: cfg.Endpoints.Bazarr, apiKey: apiKey, http: client}
	if err := waitFor(ctx, app.ready); err != nil {
		return err
	}

	profiles, err := bazarrLanguageProfile(cfg.SubtitleLanguages)
	if err != nil {
		return err
	}

	return app.saveSettings(ctx, bazarrForm(cfg, profiles))
}

// bazarrForm is the settings form of Bazarr: logins, Radarr and Sonarr,
// languages and subtitle sources.
func bazarrForm(cfg Config, profiles string) url.Values {
	form := url.Values{
		"settings-auth-type":     {"form"},
		"settings-auth-username": {cfg.Username},
		"settings-auth-password": {cfg.Password},

		"settings-general-use_radarr": {"true"},
		"settings-radarr-ip":          {"radarr"},
		"settings-radarr-port":        {"7878"},
		"settings-radarr-apikey":      {cfg.RadarrAPIKey},

		"settings-general-use_sonarr": {"true"},
		"settings-sonarr-ip":          {"sonarr"},
		"settings-sonarr-port":        {"8989"},
		"settings-sonarr-apikey":      {cfg.SonarrAPIKey},

		"languages-enabled":                      cfg.SubtitleLanguages,
		"languages-profiles":                     {profiles},
		"settings-general-movie_default_enabled": {"true"},
		"settings-general-movie_default_profile": {"1"},
		"settings-general-serie_default_enabled": {"true"},
		"settings-general-serie_default_profile": {"1"},
		// Anime brings the official English subtitles in the file. Jellyfin
		// prefers an external subtitle, so one from Bazarr would push them
		// aside. Bazarr leaves anime series and films with the anime tag alone.
		// Checked against Bazarr v1.6.2 on 27 October 2026: both settings
		// apply to its automatic searches, not to a manual search.
		"settings-sonarr-excluded_series_types": {"anime"},
		"settings-radarr-excluded_tags":         {animeTag},
		// Providers that work without an account.
		"settings-general-enabled_providers": {"embeddedsubtitles", "podnapisi"},
	}

	if cfg.OpenSubtitlesUsername != "" {
		form.Add("settings-general-enabled_providers", "opensubtitlescom")
		form.Set("settings-opensubtitlescom-username", cfg.OpenSubtitlesUsername)
		form.Set("settings-opensubtitlescom-password", cfg.OpenSubtitlesPassword)
	}

	return form
}

func configureJellyfin(ctx context.Context, cfg Config, client *http.Client) error {
	jellyfin := newJellyfin(cfg.JellyfinURL, cfg.JellyfinAPIKey, client)

	for _, library := range jellyfinLibraries(cfg) {
		if err := ensureJellyfinLibrary(ctx, jellyfin, library); err != nil {
			return err
		}
	}

	return nil
}

var folderPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9 ._-]{0,62}[A-Za-z0-9_-])?$`)

// ValidFolder allows one folder name, like "movies" or "TV Shows", and no paths.
func ValidFolder(name string) bool {
	return folderPattern.MatchString(name) && !strings.Contains(name, "..")
}

func (c Config) folders() (movies, series string) {
	movies, series = c.MoviesFolder, c.SeriesFolder
	if movies == "" {
		movies = "movies"
	}
	if series == "" {
		series = "tv"
	}

	return movies, series
}

// animeFolders are the folders of anime series and films. Without their own,
// anime goes in the series and movies folders.
func (c Config) animeFolders() (anime, animeMovies string) {
	movies, series := c.folders()
	anime, animeMovies = c.AnimeFolder, c.AnimeMoviesFolder
	if anime == "" {
		anime = series
	}
	if animeMovies == "" {
		animeMovies = movies
	}

	return anime, animeMovies
}

// jellyfinLibraries are one library for movies and one for series. Jellyfin
// sees the media share at the same path as the apps.
func jellyfinLibraries(cfg Config) []jellyfinLibrary {
	movies, series := cfg.folders()
	anime, animeMovies := cfg.animeFolders()

	libraries := []jellyfinLibrary{
		{name: "Movies", collectionType: "movies", path: "/data/media/" + movies},
		{name: "Series", collectionType: "tvshows", path: "/data/media/" + series},
	}
	if anime != series {
		libraries = append(libraries, jellyfinLibrary{name: "Anime", collectionType: "tvshows", path: "/data/media/" + anime})
	}
	if animeMovies != movies {
		libraries = append(libraries, jellyfinLibrary{name: "Anime Movies", collectionType: "movies", path: "/data/media/" + animeMovies})
	}

	return libraries
}

// containerUser is the PUID/PGID the containers run as.
const containerUser = 1000

func makeDataDir(path string) error {
	if err := os.MkdirAll(path, 0o775); err != nil {
		return err
	}

	// A NAS share that maps all users to one account refuses chown, which is fine.
	if os.Geteuid() == 0 {
		if err := os.Chown(path, containerUser, containerUser); err != nil && !errors.Is(err, os.ErrPermission) {
			return err
		}
	}

	return nil
}

// waitFor retries check every 3 seconds for up to 3 minutes.
func waitFor(ctx context.Context, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	for {
		err := check(ctx)
		if err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("gave up waiting: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
}
