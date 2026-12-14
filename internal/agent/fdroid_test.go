package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseFDroidRepository(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 29, 29))); err != nil {
		t.Fatal(err)
	}
	good := FDroidRepository{
		URL:         "http://192.168.1.230:8794/repo",
		Fingerprint: strings.Repeat("ab", 32),
		QRPNG:       base64.StdEncoding.EncodeToString(pngData.Bytes()),
	}
	data, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseFDroidRepository(data); err != nil || got != good {
		t.Fatalf("repository = %+v, %v", got, err)
	}
	cases := map[string][]byte{
		"malformed JSON": []byte("{"),
		"oversized JSON": append(bytes.Clone(data), bytes.Repeat([]byte(" "), 8192)...),
		"public address": bytes.ReplaceAll(data, []byte("192.168.1.230"), []byte("203.0.113.230")),
		"wrong port":     bytes.ReplaceAll(data, []byte(":8794/"), []byte(":80/")),
		"wrong path":     bytes.ReplaceAll(data, []byte("/repo"), []byte("/private")),
		"upper hex":      bytes.ReplaceAll(data, []byte(good.Fingerprint), []byte(strings.ToUpper(good.Fingerprint))),
		"short digest":   bytes.ReplaceAll(data, []byte(good.Fingerprint), []byte("abcd")),
		"invalid base64": bytes.ReplaceAll(data, []byte(good.QRPNG), []byte("!")),
		"invalid PNG":    bytes.ReplaceAll(data, []byte(good.QRPNG), []byte("aGVsbG8=")),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseFDroidRepository(input); err == nil {
				t.Fatal("accepted invalid repository")
			}
		})
	}
}

func TestFDroidGuest(t *testing.T) {
	for _, test := range []struct {
		config string
		want   bool
	}{
		{"hostname: fdroid\ntags: iglo;fdroid\n", true},
		{"tags: photos;fdroid;iglo\n", true},
		{"tags: iglo;fdroid2\n", false},
		{"tags: fdroid;other\n", false},
		{"description: iglo;fdroid\n", false},
		{"tags: iglo;photos\n", false},
	} {
		if got := fdroidGuest(test.config); got != test.want {
			t.Errorf("fdroidGuest(%q) = %t, want %t", test.config, got, test.want)
		}
	}
}

func TestFDroidRepositoryCache(t *testing.T) {
	var cache fdroidRepositoryCache
	calls := 0
	want := FDroidRepository{URL: "http://192.168.1.230:8794/repo"}
	read := func() (FDroidRepository, error) {
		calls++
		if calls == 1 {
			return FDroidRepository{}, errors.New("guest is starting")
		}
		return want, nil
	}
	if _, err := cache.get(230, read); err == nil {
		t.Fatal("first read succeeded unexpectedly")
	}
	for range 2 {
		if got, err := cache.get(230, read); got != want || err != nil {
			t.Fatalf("cached read = %+v, %v", got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("got %d reads, want 2", calls)
	}
	cache.entries[230] = fdroidCacheEntry{repository: want, loaded: time.Now().Add(-configTTL)}
	_, _ = cache.get(230, read)
	_, _ = cache.get(231, read)
	cache.forget()
	_, _ = cache.get(230, read)
	if calls != 5 {
		t.Fatalf("got %d reads after expiry and invalidation, want 5", calls)
	}
}

func TestFDroidOperationClearsRepositoryCache(t *testing.T) {
	installer := &AppInstaller{Dir: t.TempDir()}
	reads := 0
	read := func() (FDroidRepository, error) {
		reads++
		return FDroidRepository{}, nil
	}
	_, _ = installer.fdroid.get(230, read)
	for n, action := range []AppAction{ActionInstall, ActionUpdate} {
		status := AppInstallStatus{
			App: FDroidApp, State: UpgradeSucceeded, Action: action,
			StartedAt: time.Unix(int64(n+1), 0),
		}
		data, err := json.Marshal(status)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(installer.statusPath(), data, 0600); err != nil {
			t.Fatal(err)
		}
		installer.Status()
		_, _ = installer.fdroid.get(230, read)
		installer.Status()
		_, _ = installer.fdroid.get(230, read)
	}
	if reads != 3 {
		t.Fatalf("got %d reads, want one initial read and one per completed operation", reads)
	}
}

// An installer that sets umask 077 for its key files must create and start
// its container under 022. Proxmox makes /var/lib/lxc/ID with the caller's
// umask, and an unprivileged guest can't unpack its template into a 0700
// folder. This broke the first real F-Droid install on 2026-12-14.
func TestInstallersCreateContainersWithOpenUmask(t *testing.T) {
	scripts, err := filepath.Glob("../../deploy/stacks/*/install.sh")
	if err != nil || len(scripts) == 0 {
		t.Fatalf("installers = %v, %v", scripts, err)
	}
	for _, script := range scripts {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		strict := false
		for n, line := range strings.Split(string(data), "\n") {
			if line == "umask 077" {
				strict = true
			}
			if !strict {
				continue
			}
			if strings.HasPrefix(line, "pct create ") || strings.HasPrefix(line, `pct start "$CT_ID"`) {
				t.Errorf("%s:%d runs %q under umask 077; wrap it in (umask 022; ...)", script, n+1, strings.Fields(line)[1])
			}
		}
	}
}
