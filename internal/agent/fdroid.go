package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const FDroidApp = "fdroid"

type FDroidRepository struct {
	URL         string `json:"url"`
	Fingerprint string `json:"fingerprint"`
	QRPNG       string `json:"qrPng"`
}

func (c *Client) FDroidRepository(ctx context.Context, vmid int) (FDroidRepository, error) {
	var repository FDroidRepository
	err := c.do(ctx, http.MethodGet, "/v1/fdroid/"+strconv.Itoa(vmid), nil, &repository)
	return repository, err
}

func parseFDroidRepository(data []byte) (FDroidRepository, error) {
	var repository FDroidRepository
	invalid := errors.New("invalid F-Droid repository details")
	if len(data) > 8192 || json.Unmarshal(data, &repository) != nil {
		return FDroidRepository{}, invalid
	}
	host, ok := strings.CutPrefix(repository.URL, "http://")
	host, portOK := strings.CutSuffix(host, ":8794/repo")
	ip, err := netip.ParseAddr(host)
	digest, digestErr := hex.DecodeString(repository.Fingerprint)
	if !ok || !portOK || err != nil || !ip.Is4() || !ip.IsPrivate() || digestErr != nil || len(digest) != 32 || repository.Fingerprint != strings.ToLower(repository.Fingerprint) {
		return FDroidRepository{}, invalid
	}
	raw, err := base64.StdEncoding.DecodeString(repository.QRPNG)
	if err != nil {
		return FDroidRepository{}, invalid
	}
	image, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || image.Width != image.Height || image.Width < 21 || image.Width > 512 {
		return FDroidRepository{}, invalid
	}
	return repository, nil
}

type fdroidRepositoryCache struct {
	mu      sync.Mutex
	entries map[int]fdroidCacheEntry
}

type fdroidCacheEntry struct {
	repository FDroidRepository
	loaded     time.Time
}

func (c *fdroidRepositoryCache) get(vmid int, read func() (FDroidRepository, error)) (FDroidRepository, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[vmid]; ok && time.Since(entry.loaded) < configTTL {
		return entry.repository, nil
	}
	repository, err := read()
	if err == nil {
		if c.entries == nil {
			c.entries = make(map[int]fdroidCacheEntry)
		}
		c.entries[vmid] = fdroidCacheEntry{repository: repository, loaded: time.Now()}
	}
	return repository, err
}

func (c *fdroidRepositoryCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
}

func registerFDroid(mux *http.ServeMux, installer *AppInstaller) {
	mux.HandleFunc("GET /v1/fdroid/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		vmid, err := strconv.Atoi(r.PathValue("vmid"))
		if err != nil || vmid < 100 || vmid > 999999999 {
			http.Error(w, "invalid container ID", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		repository, err := installer.fdroid.get(vmid, func() (FDroidRepository, error) {
			config, err := containerConfig(ctx, vmid)
			if err != nil || !fdroidGuest(config) {
				return FDroidRepository{}, errors.New("this container is not a managed F-Droid guest")
			}
			data, err := installer.output(ctx, "pct", "exec", strconv.Itoa(vmid), "--", "head", "-c", "8193", "/var/lib/iglo-fdroid/current/connection.json")
			if err != nil {
				return FDroidRepository{}, errors.New("F-Droid repository details are unavailable")
			}
			return parseFDroidRepository(data)
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(repository)
	})
}

func fdroidGuest(config string) bool {
	for line := range strings.Lines(config) {
		if tags, ok := strings.CutPrefix(line, "tags: "); ok {
			tags = ";" + strings.TrimSpace(tags) + ";"
			return strings.Contains(tags, ";iglo;") && strings.Contains(tags, ";fdroid;")
		}
	}
	return false
}
