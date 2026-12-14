package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"iglo/internal/agent"
	"iglo/internal/stacks/arr"
	"iglo/internal/stacks/jellyfinsetup"
)

// failPassword makes a fake install fail, to see the error on the Apps page.
const failPassword = "failfailfail12"

// fakeInstalls plays the installers. The real installer of the agent does
// everything else: checking answers, saving them for a retry, and the status.
type fakeInstalls struct {
	mu      sync.Mutex
	running bool
	video   *fakeVideo
}

func newAppInstaller(video *fakeVideo) (*agent.AppInstaller, error) {
	stacks := statePath("stacks")
	for _, dir := range []string{"arr", "jellyfin", "photos", "music", "inbox", "gaming", "headscale", "video", "fdroid"} {
		if err := os.MkdirAll(filepath.Join(stacks, dir), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(stacks, dir, "install.sh"), nil, 0o600); err != nil {
			return nil, err
		}
	}

	photoBackups = newPhotosBackups()
	fake := &fakeInstalls{video: video}
	return agent.NewAppInstallerWith(statePath("apps"), stacks, fake.start, fake.isRunning, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "pct" && len(args) == 2 && args[0] == "config" && args[1] == "210" {
			host := mockHeadscaleHost()
			return []byte("tags: iglo;headscale\ndescription: Headscale+controller%0Aiglo-headscale-hostname%3A " + host + "\n"), nil
		}
		return nil, errors.New("unsupported simulated host command")
	}), nil
}

func (f *fakeInstalls) isRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func (f *fakeInstalls) start(script string, args []string, cleanup, logPath, exitPath string) error {
	stack := filepath.Base(filepath.Dir(script))
	play := func() { f.playOnContainer(stack, args[0], "", logPath, exitPath) }
	// An update of Jellyfin gets the API key in an answers file.
	if args[0] == "--update" && cleanup != "" {
		answers, err := os.ReadFile(cleanup)
		if err != nil {
			return err
		}
		os.Remove(cleanup)
		play = func() { f.playOnContainer(stack, args[0], string(answers), logPath, exitPath) }
	}
	if args[0] == "--vpn" {
		answers, err := os.ReadFile(cleanup)
		if err != nil {
			return err
		}
		os.Remove(cleanup)
		play = func() { f.playVPN(string(answers), logPath, exitPath) }
	}
	if args[0] == "--flaresolverr" {
		play = func() { f.playFlareSolverr(args[1] == "on", logPath, exitPath) }
	}
	if args[0] == "--media-settings" {
		settings, err := os.ReadFile(cleanup)
		if err != nil {
			return err
		}
		play = func() {
			f.playMediaSettings(settings, cleanup, logPath, exitPath)
		}
	}
	if args[0] == "--answers" {
		answers, err := os.ReadFile(cleanup)
		if err != nil {
			return err
		}
		os.Remove(cleanup)
		// The Jellyfin install gets a file for its API key.
		keyFile := ""
		if len(args) == 4 && args[2] == "--key-file" {
			keyFile = args[3]
		}
		play = func() { f.play(stack, string(answers), logPath, exitPath, keyFile) }
	}

	f.mu.Lock()
	f.running = true
	f.mu.Unlock()

	go play()
	return nil
}

// playVPN plays a change of the VPN settings, like install.sh --vpn with
// iglo-arr: an empty secret keeps the sealed one, and a missing one fails
// before anything changes. A PIA password with "wrong" in it does not
// connect, like a refused login, and a dedicated IP token with "US" in it is
// refused, as PIA has no port forwarding there.
func (f *fakeInstalls) playVPN(answers, logPath, exitPath string) {
	defer func() {
		f.mu.Lock()
		f.running = false
		f.mu.Unlock()
	}()

	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer logFile.Close()
	write := func(line string) {
		fmt.Fprintln(logFile, line)
		time.Sleep(time.Second)
	}
	failWith := func(lines ...string) {
		for _, line := range lines {
			write(line)
		}
		os.WriteFile(exitPath, []byte("1\n"), 0o600)
	}

	settings := map[string]string{}
	for line := range strings.Lines(answers) {
		if key, value, found := strings.Cut(strings.TrimSpace(line), "="); found {
			settings[key] = value
		}
	}

	view := loadVPN()
	hasKey := view.HasWireGuardKey || settings["WIREGUARD_PRIVATE_KEY"] != ""
	hasLogin := view.HasPIALogin || (settings["PIA_USERNAME"] != "" && settings["PIA_PASSWORD"] != "")
	hasToken := view.HasDedicatedToken || settings["PIA_DEDICATED_TOKEN"] != ""
	pia, dedicated := settings["VPN_PROVIDER"] == "pia", settings["VPN_LOCATIONS"] == "Dedicated IP"

	write("==> Saving the VPN settings")
	switch {
	case !pia && !hasKey:
		failWith("error: ProtonVPN needs a WireGuard private key", "error: the VPN settings were not saved, read the error above")
		return
	case pia && !hasLogin:
		failWith("error: PIA needs its username and password", "error: the VPN settings were not saved, read the error above")
		return
	case dedicated && !hasToken:
		failWith("error: a PIA dedicated IP needs its token", "error: the VPN settings were not saved, read the error above")
		return
	case dedicated && strings.Contains(settings["PIA_DEDICATED_TOKEN"], "US"):
		failWith("error: PIA has no port forwarding for a dedicated IP in the US, and qBittorrent needs it",
			"error: the VPN settings were not saved, read the error above")
		return
	}
	write("==> Restarting the VPN and the apps behind it")
	write("==> Waiting for the VPN")
	if strings.Contains(settings["PIA_PASSWORD"], "wrong") {
		failWith("Last lines of the VPN log (gluetun):",
			"ERROR [vpn] AUTH: Received control message: AUTH_FAILED",
			"==> The VPN did not connect, going back to the old settings",
			"==> Restarting the VPN and the apps behind it",
			"error: the VPN did not connect with the new settings, so the old settings are back")
		return
	}

	// The host keeps every sealed secret, also the other provider's.
	view.Provider, view.Locations = settings["VPN_PROVIDER"], settings["VPN_LOCATIONS"]
	view.HasWireGuardKey, view.HasPIALogin, view.HasDedicatedToken = hasKey, hasLogin, hasToken
	data, _ := json.Marshal(view)
	os.WriteFile(statePath("vpn.json"), data, 0o600)
	write("==> Done")
	os.WriteFile(exitPath, []byte("0\n"), 0o600)
}

// playFlareSolverr plays install.sh --flaresolverr on or off with iglo-arr.
// With .dev/fail-flaresolverr, Prowlarr does not take FlareSolverr, and the
// switch stays as it was.
func (f *fakeInstalls) playFlareSolverr(on bool, logPath, exitPath string) {
	defer func() {
		f.mu.Lock()
		f.running = false
		f.mu.Unlock()
	}()

	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer logFile.Close()
	write := func(line string) {
		fmt.Fprintln(logFile, line)
		time.Sleep(time.Second)
	}

	_, fail := os.Stat(statePath("fail-flaresolverr"))
	if on {
		write("==> Starting FlareSolverr")
		write("==> Waiting for Prowlarr")
		write("==> Adding FlareSolverr to Prowlarr")
		if fail == nil {
			write("error: prowlarr POST /indexerProxy: HTTP 400: Unable to connect to indexer proxy, because .dev/fail-flaresolverr exists")
			write("error: Prowlarr did not take FlareSolverr, read the error above")
			os.WriteFile(exitPath, []byte("1\n"), 0o600)
			return
		}
	} else {
		write("==> Waiting for Prowlarr")
		write("==> Removing FlareSolverr from Prowlarr")
		if fail == nil {
			write("error: prowlarr: connection refused, because .dev/fail-flaresolverr exists")
			write("error: could not remove FlareSolverr from Prowlarr, so it keeps running. Read the error above")
			os.WriteFile(exitPath, []byte("1\n"), 0o600)
			return
		}
		write("==> Stopping FlareSolverr")
	}

	saveFlareSolverr(on)
	write("==> Done")
	os.WriteFile(exitPath, []byte("0\n"), 0o600)
}

func (f *fakeInstalls) playMediaSettings(data []byte, cleanup, logPath, exitPath string) {
	defer func() {
		os.Remove(cleanup)
		f.mu.Lock()
		f.running = false
		f.mu.Unlock()
	}()

	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer logFile.Close()
	write := func(line string) {
		fmt.Fprintln(logFile, line)
		time.Sleep(time.Second)
	}
	fail := func(err error) {
		write("error: " + err.Error())
		os.WriteFile(exitPath, []byte("1\n"), 0o600)
	}
	settings, err := arr.DecodeMediaSettings(bytes.NewReader(data))
	if err != nil {
		fail(err)
		return
	}
	if settings.UHDFilms {
		write("==> Applying the 4K when available film profile through Recyclarr, including Dutch films")
	} else {
		write("==> Restoring the previous film profile for new films and keeping any 4K profile still in use")
	}
	write("==> Setting up the dutch tag and the Dutch profile in Sonarr and Radarr")
	if _, err := os.Stat(statePath("fail-media-settings")); err == nil {
		fail(errors.New("could not apply the media settings, because .dev/fail-media-settings exists. Read the log above"))
		return
	}
	write("==> Setting up the subtitle profiles in Bazarr")
	write("==> Setting up the Dutch rule in Seerr")
	write("==> Applying maximum download sizes through Recyclarr")
	if err := saveMediaSettings(settings); err != nil {
		fail(err)
		return
	}
	write("==> Saving the media settings")
	os.WriteFile(exitPath, []byte("0\n"), 0o600)
}

func loadMediaSettings() (arr.MediaSettings, error) {
	data, err := os.ReadFile(statePath("media-settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return arr.DefaultMediaSettings(), nil
	}
	if err != nil {
		return arr.MediaSettings{}, err
	}
	return arr.DecodeMediaSettings(bytes.NewReader(data))
}

func saveMediaSettings(settings arr.MediaSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	path := statePath("media-settings.json")
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
		return nil
	}
	return os.WriteFile(path, data, 0o600)
}

// loadFlareSolverr is the FlareSolverr switch of the fake media stack: what
// the install or the last change chose, and on for a stack from before.
func loadFlareSolverr() agent.FlareSolverrView {
	data, err := os.ReadFile(statePath("flaresolverr"))
	return agent.FlareSolverrView{Enabled: err != nil || strings.TrimSpace(string(data)) != "n"}
}

func saveFlareSolverr(on bool) {
	answer := "n"
	if on {
		answer = "y"
	}
	os.WriteFile(statePath("flaresolverr"), []byte(answer+"\n"), 0o600)
}

// playOnContainer plays an update or a removal. With .dev/fail-update, an
// update fails. answers are those of an update of Jellyfin, or empty.
func (f *fakeInstalls) playOnContainer(stack, action, answers, logPath, exitPath string) {
	defer func() {
		f.mu.Lock()
		f.running = false
		f.mu.Unlock()
	}()

	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer logFile.Close()
	write := func(line string) {
		fmt.Fprintln(logFile, line)
		time.Sleep(time.Second)
	}
	finish := func(code int) { os.WriteFile(exitPath, []byte(fmt.Sprintln(code)), 0o600) }

	installed := map[string]string{"arr": "media-installed", "jellyfin": "jellyfin-installed", "photos": "photos-installed", "music": "music-installed", "inbox": "inbox-installed", "gaming": "gaming-installed", "headscale": "headscale-installed", "video": "video-installed", "fdroid": "fdroid-installed"}[stack]
	if action == "--backup" || action == "--verify" {
		finish(playPhotosRecovery(photoBackups, action, write))
		return
	}
	if action == "--remove" {
		if id := map[string]string{"arr": "130", "jellyfin": "140", "photos": "170", "music": "160", "inbox": "180", "gaming": "190", "headscale": "210", "video": "220", "fdroid": "230"}[stack]; id != "" {
			os.Remove(statePath("binding-containers/" + id + ".conf"))
		}
		write("==> Shutting down the container")
		write("==> Removing the container with its disks and snapshots. Its backups stay")
		os.Remove(statePath(installed))
		if stack == agent.VideoApp && f.video.reset() != nil {
			write("Could not reset the fake Video catalogue")
			finish(1)
			return
		}
		write("==> Done")
		finish(0)
		return
	}

	write("==> Updating the packages in the container")
	switch stack {
	case "headscale":
		write("==> Development simulation: checked SQLite backup, controller refresh and local health")
	case "photos":
		write("==> Backing up Photos before the update")
		if playPhotosRecovery(photoBackups, "--backup", write) != 0 {
			finish(1)
			return
		}
		write("==> Development simulation: scoped app update")
	case "video":
		write("==> Development simulation. Restarting Video and keeping its data and credential")
	case "music", "inbox", "gaming", "fdroid":
		write("==> Development simulation: scoped app update")
	case "arr":
		write("==> Copying the stack of Iglo-OS dev into the container")
		write("==> Downloading the new images")
		write("==> Starting the stack")
		write("==> Waiting for the VPN")
	}
	if _, err := os.Stat(statePath("fail-update")); err == nil {
		write("error: the fake update failed, because .dev/fail-update exists")
		finish(1)
		return
	}
	if stack == "jellyfin" {
		if err := updateJellyfin(answers, write); err != nil {
			write("error: " + err.Error())
			finish(1)
			return
		}
	}
	write("==> Done")
	finish(0)
}

// jellyfinConf is the fake container config of Jellyfin, with its shares.
var jellyfinConf = statePath("binding-containers/140.conf")

// updateJellyfin plays the update of Jellyfin like install.sh --update: it
// gives Jellyfin the Music share when Storage has exactly one and Jellyfin
// has none, and adds the missing libraries with the API key of the answers.
// The fake Jellyfin on 18096 stands in for the one in container 140.
func updateJellyfin(answers string, write func(string)) error {
	conf, _ := os.ReadFile(jellyfinConf)
	if !strings.Contains(string(conf), "mp=/data/music") {
		music := []string{}
		manifests, _ := filepath.Glob(statePath("bindings/*.conf"))
		for _, manifest := range manifests {
			if data, err := os.ReadFile(manifest); err == nil && strings.Contains(string(data), "ROLE=music\n") {
				music = append(music, strings.TrimSuffix(filepath.Base(manifest), ".conf"))
			}
		}
		switch len(music) {
		case 0:
		case 1:
			write("==> Giving Jellyfin the Music share " + music[0] + " at /data/music, read-only")
			if err := addMount(jellyfinConf, music[0], "/data/music"); err != nil {
				return err
			}
			write("==> Restarting Jellyfin, so it sees the Music share")
		default:
			write("==> Storage has more than one Music share, so the update connects none. Reinstall Jellyfin to choose one")
		}
	}
	write("==> Waiting for Jellyfin")

	key := ""
	for line := range strings.Lines(answers) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "JELLYFIN_API_KEY="); ok {
			key = value
		}
	}
	if key == "" {
		write("==> Iglo-OS has no API key of this Jellyfin, so the update adds no libraries. Connect it on the Jellyfin page")
		return nil
	}
	conf, _ = os.ReadFile(jellyfinConf)
	cfg := jellyfinsetup.Config{URL: "http://" + jellyfinAddr, APIKey: key, HomeVideosPath: "/data/media/home-videos"}
	if strings.Contains(string(conf), "mp=/data/music") {
		cfg.MusicPath, cfg.MusicVideosPath = "/data/music/audio", "/data/music/videos"
	}
	return playLibraries(cfg, write)
}

// playLibraries adds the libraries of cfg to the fake Jellyfin. A failure
// only warns, as in the installer.
func playLibraries(cfg jellyfinsetup.Config, write func(string)) error {
	cfg.Logf = func(format string, args ...any) { write("==> " + fmt.Sprintf(format, args...)) }
	cfg.Wait = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := jellyfinsetup.AddLibraries(ctx, cfg); err != nil {
		write("==> Warning: the libraries were not added (" + err.Error() + "). Add them in Jellyfin under Dashboard > Libraries")
	}
	return nil
}

// addMount adds a share to a fake container config at the first free mount point.
func addMount(path, binding, destination string) error {
	conf, _ := os.ReadFile(path)
	index := 0
	for line := range strings.Lines(string(conf)) {
		if strings.HasPrefix(line, "mp") {
			index++
		}
	}
	line := fmt.Sprintf("mp%d: %s,mp=%s,ro=1\n", index, statePath("shares/"+binding), destination)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(conf, line...), 0o600)
}

func (f *fakeInstalls) play(stack, answers, logPath, exitPath, keyFile string) {
	defer func() {
		f.mu.Lock()
		f.running = false
		f.mu.Unlock()
	}()

	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer logFile.Close()
	write := func(line string) {
		fmt.Fprintln(logFile, line)
		time.Sleep(time.Second)
	}
	finish := func(code int) { os.WriteFile(exitPath, []byte(fmt.Sprintln(code)), 0o600) }

	steps := []string{"==> Mounting the media", "==> Downloading Debian 13 template"}
	switch stack {
	case "headscale":
		steps = []string{"==> Development simulation: no host, DNS or router changes", "==> Checking memory budget and static address", "==> Starting native Headscale and Caddy in a 512 MiB guest", "==> Local health simulated; public reachability not verified"}
	case "video":
		steps = []string{"==> Development simulation. Checking the Videos share", "==> Creating the Video guest"}
	case "photos", "music", "inbox", "fdroid":
		steps = []string{"==> Development simulation: no host or NAS changes", "==> Checking scoped storage bindings", "==> Creating isolated app container", "==> Starting the stack"}
	case "gaming":
		steps = []string{"==> Development simulation: no host or NAS changes", "==> Checking the Games share, GPU and input devices",
			"==> Creating the privileged gaming container", "==> Installing Docker", "==> Starting Wolf"}
	case "jellyfin":
		steps = append(steps, "==> Creating container 140 (jellyfin)", "==> Installing Jellyfin from repo.jellyfin.org",
			"==> Passing the GPU (/dev/dri/renderD128) to the container", "==> Setting up Jellyfin", "==> Finishing the setup wizard")
	default:
		steps = append(steps, "==> Creating container 130 (media)", "==> Installing Docker",
			"==> Starting the stack (the first image download takes a few minutes)", "==> Waiting for the VPN",
			"==> Configuring anime", "==> Syncing the quality profiles with Recyclarr")
		if !strings.Contains(answers, "JELLYFIN_ADMIN_USERNAME=\n") {
			steps = append(steps, "==> Configuring Seerr", "==> Anime films use the [Anime] Remux-1080p profile")
		}
	}
	// Like the installer: the backup password is checked and sealed before
	// the container exists.
	if stack == "photos" && !sealBackupPassword(answers, write) {
		write("==> The install failed, nothing was made")
		finish(1)
		return
	}
	for _, step := range steps {
		write(step)
	}

	if strings.Contains(answers, "PASSWORD="+failPassword+"\n") {
		write("error: the fake install failed, because of the password " + failPassword)
		write("==> The install failed, removing the container")
		finish(1)
		return
	}

	if stack == "arr" || stack == "jellyfin" {
		if err := bindVideos(map[string]int{"arr": 130, "jellyfin": 140}[stack], answers); err != nil {
			finish(1)
			return
		}
	}
	if stack == "jellyfin" {
		installJellyfinLibraries(answers, write)
	}
	if stack == "headscale" {
		os.WriteFile(statePath("headscale-answers"), []byte(answers), 0600)
		os.WriteFile(statePath("headscale-installed"), nil, 0600)
		write("==> Development simulation: native controller, SQLite and Caddy; no DNS or router changes")
		write("Local checks simulated. Certificate and internet reachability are not verified.")
		write("IGLO app headscale 210 192.168.1.210")
		finish(0)
		return
	}
	if stack == agent.VideoApp {
		finish(f.installVideo(answers, write))
		return
	}

	switch stack {
	case "photos", "music", "inbox", "gaming", "fdroid":
		id := map[string]int{"music": 160, "photos": 170, "inbox": 180, "gaming": 190, "fdroid": 230}[stack]
		if err := os.MkdirAll(statePath("binding-containers"), 0700); err != nil {
			finish(1)
			return
		}
		conf := ""
		n := 0
		for line := range strings.Lines(answers) {
			key, value, _ := strings.Cut(line, "=")
			if (key == "LIBRARY_BINDING" || key == "OUTPUT_BINDING" || key == "BACKUP_BINDING") && value != "" {
				conf += fmt.Sprintf("mp%d: %s,mp=/data/%s\n", n, statePath("shares/"+value), key)
				n++
			}
		}
		if err := os.WriteFile(statePath(fmt.Sprintf("binding-containers/%d.conf", id)), []byte(conf), 0600); err != nil {
			finish(1)
			return
		}
		ip := fmt.Sprintf("192.168.1.%d", id)
		// The fake Immich runs here, so the setup can create its admin.
		if stack == "photos" {
			ip = "127.0.0.1"
		}
		write(fmt.Sprintf("IGLO app %s %d %s", stack, id, ip))
		os.WriteFile(statePath(stack+"-installed"), nil, 0600)
	case "jellyfin":
		os.WriteFile(keyFile, []byte("0123456789abcdef0123456789abcdef\n"), 0o600)
		write("==> Done")
		write("IGLO app jellyfin 140 192.168.1.160")
		os.WriteFile(statePath("jellyfin-installed"), nil, 0o600)
	default:
		saveFlareSolverr(strings.Contains(answers, "FLARESOLVERR=y\n"))
		write("==> Done")
		write("IGLO app media 130 192.168.1.150")
		os.WriteFile(statePath("media-installed"), nil, 0o600)
	}
	finish(0)
}

// installJellyfinLibraries plays the libraries of a new Jellyfin, with the
// Music share of the answers when there is one. The fake Jellyfin on 18096
// stands in for the one in container 140, which the setup has made already.
func installJellyfinLibraries(answers string, write func(string)) {
	values := map[string]string{}
	for line := range strings.Lines(answers) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = value
		}
	}
	folder := func(key string) string {
		if values[key] == "" {
			return ""
		}
		return "/data/media/" + values[key]
	}
	cfg := jellyfinsetup.Config{
		URL: "http://" + jellyfinAddr, APIKey: "0123456789abcdef0123456789abcdef",
		MoviesPath: folder("MOVIES_FOLDER"), SeriesPath: folder("SERIES_FOLDER"),
		AnimePath: folder("ANIME_FOLDER"), AnimeMoviesPath: folder("ANIME_MOVIES_FOLDER"),
		HomeVideosPath: "/data/media/home-videos",
	}
	if music := values["MUSIC_BINDING"]; music != "" {
		write("==> Giving Jellyfin the Music share " + music + " at /data/music, read-only")
		addMount(jellyfinConf, music, "/data/music")
		cfg.MusicPath, cfg.MusicVideosPath = "/data/music/audio", "/data/music/videos"
	}
	playLibraries(cfg, write)
}

// bindVideos records that a fake Jellyfin or media stack uses the Videos
// share of its answers, so the Storage page lists it as a consumer.
func bindVideos(id int, answers string) error {
	for line := range strings.Lines(answers) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "VIDEOS_BINDING="); ok && value != "" {
			if err := os.MkdirAll(statePath("binding-containers"), 0o700); err != nil {
				return err
			}
			conf := fmt.Sprintf("mp0: %s,mp=/data/media\n", statePath("shares/"+value))
			return os.WriteFile(statePath(fmt.Sprintf("binding-containers/%d.conf", id)), []byte(conf), 0o600)
		}
	}
	return nil
}

// addAppRoutes serves the app routes of the agent with the real installer.
func addAppRoutes(mux *http.ServeMux, installer *agent.AppInstaller) {
	agent.RegisterEvents(mux, installer)
	agent.RegisterHeadscale(mux, installer)
	addPhotosBackupRoutes(mux)
	for _, action := range []agent.AppAction{agent.ActionBackup, agent.ActionVerify} {
		mux.HandleFunc("POST /v1/apps/photos/"+string(action), func(w http.ResponseWriter, r *http.Request) {
			var in agent.AppContainerRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			if err := installer.Recover(agent.PhotosApp, in.VMID, action); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			w.WriteHeader(202)
		})
	}
	fail := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, agent.ErrInvalidAnswers), errors.Is(err, agent.ErrUnknownApp), errors.Is(err, agent.ErrNoSavedAnswers), errors.Is(err, agent.ErrInvalidContainer):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, agent.ErrAppInstallRunning):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}

	mux.HandleFunc("GET /v1/apps/install", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, installer.Status())
	})
	mux.HandleFunc("POST /v1/apps/{app}/install", func(w http.ResponseWriter, r *http.Request) {
		var request agent.InstallRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.Install(r.PathValue("app"), request); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /v1/apps/{app}/retry", func(w http.ResponseWriter, r *http.Request) {
		if err := installer.Retry(r.PathValue("app")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /v1/apps/{app}/update", func(w http.ResponseWriter, r *http.Request) {
		var request agent.AppUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.Update(r.PathValue("app"), request); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /v1/apps/{app}/remove", func(w http.ResponseWriter, r *http.Request) {
		var request agent.AppContainerRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.Remove(r.PathValue("app"), request.VMID); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /v1/apps/media/vpn", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, loadVPN())
	})
	mux.HandleFunc("PUT /v1/apps/media/vpn", func(w http.ResponseWriter, r *http.Request) {
		var request agent.VPNRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.ChangeVPN(request.VMID, request.VPNSettings); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /v1/apps/media/flaresolverr", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, loadFlareSolverr())
	})
	mux.HandleFunc("PUT /v1/apps/media/flaresolverr", func(w http.ResponseWriter, r *http.Request) {
		var request agent.FlareSolverrRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.ChangeFlareSolverr(request.VMID, request.Enabled); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /v1/apps/media/settings", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		if vmid < 100 || vmid > 999999999 {
			fail(w, agent.ErrInvalidContainer)
			return
		}
		if _, err := os.Stat(statePath("media-settings-unavailable")); err == nil {
			http.Error(w, agent.ErrMediaSettingsUnavailable.Error(), http.StatusServiceUnavailable)
			return
		}
		settings, err := loadMediaSettings()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, settings)
	})
	mux.HandleFunc("PUT /v1/apps/media/settings", func(w http.ResponseWriter, r *http.Request) {
		var request agent.MediaSettingsRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := installer.ChangeMediaSettings(request.VMID, request.Settings); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /v1/apps/{app}/stats", serveStats)
	mux.HandleFunc("GET /v1/apps/{app}/answers", func(w http.ResponseWriter, r *http.Request) {
		saved, err := installer.Saved(r.PathValue("app"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, saved)
	})
	mux.HandleFunc("DELETE /v1/apps/{app}/answers", func(w http.ResponseWriter, r *http.Request) {
		if err := installer.Forget(r.PathValue("app")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// loadVPN is the VPN of the fake media stack: ProtonVPN in the Netherlands,
// until a change.
func loadVPN() agent.VPNView {
	view := agent.VPNView{Provider: "protonvpn", Locations: "Netherlands", HasWireGuardKey: true}
	if data, err := os.ReadFile(statePath("vpn.json")); err == nil {
		json.Unmarshal(data, &view)
	}
	return view
}
