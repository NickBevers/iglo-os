package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

const (
	musicVPNActiveInterval  = 40 * time.Second
	musicVPNReadyInterval   = time.Minute
	musicVPNWaitingInterval = 5 * time.Minute
)

type musicVPNRefresh struct {
	mu      sync.Mutex
	active  map[int]*musicVPNWork
	refresh func(context.Context, int) (downloader.View, bool, error)
}

type musicVPNWork struct {
	generation uint64
	stop       chan struct{}
}

func (v *musicVPNRefresh) wake(id int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if job := v.active[id]; job != nil {
		job.generation++
		return
	}
	job := &musicVPNWork{stop: make(chan struct{})}
	v.active[id] = job
	go v.run(id, job)
}

func (v *musicVPNRefresh) idle(id int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if job := v.active[id]; job != nil {
		delete(v.active, id)
		close(job.stop)
	}
}

func (v *musicVPNRefresh) run(id int, job *musicVPNWork) {
	for {
		v.mu.Lock()
		before := job.generation
		v.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		view, ready, err := v.refresh(ctx, id)
		cancel()

		v.mu.Lock()
		if v.active[id] != job {
			v.mu.Unlock()
			return
		}
		if (err != nil || !view.NeedsVPN()) && before == job.generation {
			delete(v.active, id)
			v.mu.Unlock()
			return
		}
		v.mu.Unlock()

		timer := time.NewTimer(musicVPNRefreshInterval(view, ready))
		select {
		case <-job.stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func musicVPNRefreshInterval(view downloader.View, ready bool) time.Duration {
	if !ready {
		return musicVPNWaitingInterval
	}
	for _, j := range view.Jobs {
		if j.State == "queued" || j.State == "running" {
			return musicVPNActiveInterval
		}
	}
	return musicVPNReadyInterval
}

func readMusicJobs(ctx context.Context, id int) (downloader.View, error) {
	var view downloader.View
	err := musicCall(ctx, id, http.MethodGet, "/jobs", nil, &view)
	return view, err
}

// Proxmox VE 9 pmxcfs(8), checked 2026-12-13. /etc/pve/lxc links to the
// local node's configuration under /etc/pve/nodes/<node>/lxc. Reading
// current configs here avoids both pct list and a config cache miss per cycle.
func musicMediaGuest(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".conf")
		if !ok {
			continue
		}
		id, err := strconv.Atoi(name)
		if err != nil || id < 100 || id > 999999999 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return 0, err
		}
		if musicConfigHasTag(string(data), "media") {
			return id, nil
		}
	}
	return 0, nil
}

func musicMediaInCluster(root string) (int, error) {
	id, err := musicMediaGuest(filepath.Join(root, "lxc"))
	if err != nil || id != 0 {
		return id, err
	}
	nodes := filepath.Join(root, "nodes")
	entries, err := os.ReadDir(nodes)
	if err != nil {
		return 0, err
	}
	for _, node := range entries {
		if !node.IsDir() {
			continue
		}
		id, err := musicMediaGuest(filepath.Join(nodes, node.Name(), "lxc"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || id != 0 {
			return id, err
		}
	}
	return 0, nil
}

const refreshMediaPeer = `test -x /opt/arr/music-proxy.sh
test "$(docker inspect -f '{{.State.Health.Status}}' gluetun)" = healthy
if ! /opt/arr/music-proxy.sh peer "$1" "$2"; then
    /opt/arr/music-proxy.sh firewall
    /opt/arr/music-proxy.sh peer "$1" "$2"
fi
test "$(docker inspect -f '{{.State.Running}}' iglo-music-proxy)" = true
ip -o -4 addr show dev eth0 scope global | awk 'NR==1 {sub(/\/.*/, "", $4); print $4}'`

const writeMusicConnection = `jobs=$(curl --fail --silent --max-time 8 http://127.0.0.1:8788/jobs)
printf '%s\n' "$jobs"
if ! printf '%s\n' "$jobs" | grep -Eq '"state":"(queued|running|vpn)"'; then
    exit 0
fi
umask 077
dir=/run/iglo-music-vpn
install -d -o root -g iglo-music -m 0750 "$dir"
temp=$(mktemp "$dir/.connection.XXXXXX")
trap 'rm -f -- "$temp"' EXIT
cat > "$temp"
chgrp iglo-music "$temp"
chmod 0640 "$temp"
if cmp -s "$temp" "$dir/connection"; then
    touch "$dir/connection"
else
    mv -fT "$temp" "$dir/connection"
fi`

func musicGuestCommand(ctx context.Context, id int, script string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "pct", append([]string{"exec", strconv.Itoa(id), "--", "bash", "-euc", script, "music-vpn"}, args...)...)
}

var musicProxyPassword = regexp.MustCompile(`^[a-f0-9]{64}$`)

func refreshMusicVPN(ctx context.Context, id int) (downloader.View, bool, error) {
	config, err := os.ReadFile(filepath.Join("/etc/pve/lxc", strconv.Itoa(id)+".conf"))
	if err != nil || !musicConfigHasTag(string(config), "music") {
		return downloader.View{}, false, ErrInvalidContainer
	}
	settings, ready := musicConnection(ctx, id, string(config))
	cmd := musicGuestCommand(ctx, id, writeMusicConnection)
	cmd.Stdin = bytes.NewReader(settings)
	raw, err := cmd.Output()
	var view downloader.View
	if err != nil || json.Unmarshal(raw, &view) != nil {
		return downloader.View{}, false, errors.New("could not refresh the Music proxy connection")
	}
	return view, ready, nil
}

func musicConnection(ctx context.Context, id int, config string) ([]byte, bool) {
	media, err := musicMediaInCluster("/etc/pve")
	if err == nil && media == 0 {
		return []byte("off\n"), false
	}
	if err != nil {
		return []byte("down\n"), false
	}
	mediaConfig, err := os.ReadFile(filepath.Join("/etc/pve/lxc", strconv.Itoa(media)+".conf"))
	if err != nil || !musicConfigHasTag(string(mediaConfig), "media") {
		return []byte("down\n"), false
	}
	// secrets_unlock keeps this copy in host RAM. The Compose service
	// reads the same credential through its read only bind mount.
	password, err := os.ReadFile(filepath.Join("/run/iglo/secrets", strconv.Itoa(media), "music_proxy_password"))
	if err != nil || !musicProxyPassword.Match(password) {
		return []byte("down\n"), false
	}
	peer, mac, err := hostMusicPeer(ctx, id, config)
	if err != nil {
		return []byte("down\n"), false
	}
	address, err := musicAddress(ctx, media, refreshMediaPeer, peer, mac)
	if err != nil {
		return []byte("down\n"), false
	}
	return append([]byte(address+"\n"), password...), true
}

func musicConfigHasTag(config, app string) bool {
	for line := range strings.Lines(config) {
		if strings.HasPrefix(line, "[") {
			break
		}
		if tags, ok := strings.CutPrefix(line, "tags:"); ok {
			hasIglo, hasApp := false, false
			for _, tag := range strings.Split(tags, ";") {
				hasIglo = hasIglo || strings.TrimSpace(tag) == "iglo"
				hasApp = hasApp || strings.TrimSpace(tag) == app
			}
			return hasIglo && hasApp
		}
	}
	return false
}

func hostMusicPeer(ctx context.Context, id int, config string) (string, string, error) {
	pidRaw, err := exec.CommandContext(ctx, "/usr/bin/lxc-info", "-n", strconv.Itoa(id), "-pH").Output()
	if err != nil {
		return "", "", err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	if err != nil || pid <= 1 {
		return "", "", errors.New("could not identify the Music network namespace")
	}
	// Enter only the network namespace. The ip binary and its output come
	// from the host. Pair the address with the MAC assigned by Proxmox.
	namespace := filepath.Join("/proc", strconv.Itoa(pid), "ns/net")
	raw, err := exec.CommandContext(ctx, "/usr/bin/nsenter", "--net="+namespace, "--",
		"/usr/sbin/ip", "-j", "address", "show", "dev", "eth0").Output()
	if err != nil {
		return "", "", err
	}
	return verifiedMusicPeer(config, raw)
}

func verifiedMusicPeer(config string, raw []byte) (string, string, error) {
	var interfaces []struct {
		Address   string `json:"address"`
		Addresses []struct {
			Local  string `json:"local"`
			Family string `json:"family"`
			Scope  string `json:"scope"`
		} `json:"addr_info"`
	}
	var mac, configuredIP string
	for line := range strings.Lines(config) {
		if strings.HasPrefix(line, "[") {
			break
		}
		if options, ok := strings.CutPrefix(strings.TrimSpace(line), "net0: "); ok {
			for option := range strings.SplitSeq(options, ",") {
				key, value, _ := strings.Cut(option, "=")
				switch key {
				case "hwaddr":
					if parsed, err := net.ParseMAC(value); err == nil && len(parsed) == 6 {
						mac = parsed.String()
					}
				case "ip":
					configuredIP = value
				}
			}
			break
		}
	}
	invalid := errors.New("could not verify the Music VPN peer")
	if mac == "" || json.Unmarshal(raw, &interfaces) != nil || len(interfaces) != 1 ||
		!strings.EqualFold(interfaces[0].Address, mac) {
		return "", "", invalid
	}
	var addr netip.Addr
	for _, candidate := range interfaces[0].Addresses {
		if candidate.Family != "inet" || candidate.Scope != "global" {
			continue
		}
		ip, err := netip.ParseAddr(candidate.Local)
		if addr.IsValid() || err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
			return "", "", invalid
		}
		addr = ip
	}
	if !addr.IsValid() {
		return "", "", invalid
	}
	if prefix, err := netip.ParsePrefix(configuredIP); configuredIP != "dhcp" && (err != nil || prefix.Addr() != addr) {
		return "", "", invalid
	}
	return addr.String(), mac, nil
}

func musicAddress(ctx context.Context, id int, script string, args ...string) (string, error) {
	data, err := musicGuestCommand(ctx, id, script, args...).Output()
	if err != nil {
		return "", err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(string(data)))
	if err != nil || !address.Is4() || !address.IsGlobalUnicast() {
		return "", errors.New("invalid Music VPN peer address")
	}
	return address.String(), nil
}
