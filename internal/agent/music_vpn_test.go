package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/NickBevers/iglo-music/downloader"
)

func TestMusicVPNRefreshOnlyWhileWorkIsActive(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		ready       bool
		interval    time.Duration
	}{
		{"running with VPN", "running", true, 40 * time.Second},
		{"queued with VPN", "queued", true, 40 * time.Second},
		{"waiting with a ready proxy", "vpn", true, time.Minute},
		{"waiting with VPN down or off", "vpn", false, 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var refreshes atomic.Int32
				vpn := &musicVPNRefresh{
					active: make(map[int]*musicVPNWork),
					refresh: func(context.Context, int) (downloader.View, bool, error) {
						state := tc.state
						if refreshes.Add(1) > 1 {
							state = "succeeded"
						}
						return downloader.View{Jobs: []downloader.Job{{State: state}}}, tc.ready, nil
					},
				}
				time.Sleep(6 * time.Minute)
				if refreshes.Load() != 0 {
					t.Fatal("idle agent refreshed the proxy")
				}
				vpn.wake(110)
				vpn.wake(110)
				synctest.Wait()
				if refreshes.Load() != 1 {
					t.Fatal("first job did not refresh once")
				}
				time.Sleep(tc.interval - time.Second)
				vpn.wake(110)
				synctest.Wait()
				if refreshes.Load() != 1 {
					t.Fatal("a view bypassed the refresh interval")
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				time.Sleep(6 * time.Minute)
				if refreshes.Load() != 2 {
					t.Fatal("refresh did not stop when the job finished")
				}
			})
		})
	}
}

func TestMusicPeerUsesAddressAndMACFromHost(t *testing.T) {
	config := "net0: name=eth0,hwaddr=BC:24:11:01:02:03,ip=dhcp\n"
	reply := []byte(`[{"address":"bc:24:11:01:02:03","addr_info":[{"family":"inet","scope":"global","local":"192.168.1.30"},{"family":"inet6","scope":"link","local":"fe80::a"}]}]`)
	if ip, mac, err := verifiedMusicPeer(config, reply); ip != "192.168.1.30" || mac != "bc:24:11:01:02:03" || err != nil {
		t.Fatal("failed to verify the configured guest interface", err)
	}
	for _, cfg := range []string{
		"net0: name=eth0,hwaddr=BC:24:11:01:02:FF,ip=dhcp\n",
		"net0: name=eth0,hwaddr=BC:24:11:01:02:03,ip=192.168.1.99/24\n",
	} {
		if _, _, err := verifiedMusicPeer(cfg, reply); err == nil {
			t.Fatal("accepted an address outside the host identity")
		}
	}
}

func TestMusicMediaGuestDiscovery(t *testing.T) {
	dir := t.TempDir()
	if id, err := musicMediaGuest(dir); id != 0 || err != nil {
		t.Fatal("empty inventory", id, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "110.conf"), []byte("tags: music;iglo\n[old]\ntags: media;iglo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if id, err := musicMediaGuest(dir); id != 0 || err != nil {
		t.Fatal("snapshot tags counted as current", id, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "130.conf"), []byte("hostname: renamed\ntags: iglo; media\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if id, err := musicMediaGuest(dir); id != 130 || err != nil {
		t.Fatal("renamed media guest was not found", id, err)
	}
	if _, err := musicMediaGuest(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unavailable inventory was treated as no media guest", err)
	}
}

func TestMusicFindsRemoteMediaBeforeReportingNoVPN(t *testing.T) {
	root := t.TempDir()
	remote := filepath.Join(root, "nodes", "second", "lxc")
	for _, dir := range []string{filepath.Join(root, "lxc"), filepath.Join(root, "nodes", "empty"), remote} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(remote, "130.conf"), []byte("tags: iglo;media\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if id, err := musicMediaInCluster(root); id != 130 || err != nil {
		t.Fatal("remote media was treated as absent", id, err)
	}
}
