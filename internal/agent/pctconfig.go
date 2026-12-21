package agent

import (
	"context"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// configTTL is how long the agent keeps the config of a container for its
// checks. Each pct call starts a Perl program on the host, and the pages and
// loops check the same containers every few seconds. Only an install, which
// takes minutes, changes the tags and shares that the checks read.
const configTTL = 30 * time.Second

var configs struct {
	sync.Mutex
	entries map[int]cachedConfig
	// flight runs one pct config per container at a time. A page of game
	// covers asks for the same container dozens of times at once, and dozens
	// of Perl programs in parallel took longer than the callers waited.
	flight singleflight.Group
	// generation counts the clears. A run that started before a clear keeps
	// its old answer out of the cache, and callers after it don't join it.
	generation int
}

// forgetConfigs drops every kept config, after an install changed tags or shares.
func forgetConfigs() {
	configs.Lock()
	configs.entries = nil
	configs.generation++
	configs.Unlock()
}

// pctConfigTimeout bounds the one pct config that the callers share.
const pctConfigTimeout = 30 * time.Second

// runPctConfig runs pct config. Tests replace it.
var runPctConfig = func(ctx context.Context, vmid int) ([]byte, error) {
	return exec.CommandContext(ctx, "pct", "config", strconv.Itoa(vmid)).Output()
}

type cachedConfig struct {
	text string
	at   time.Time
}

// containerConfig is the output of pct config for a container, at most
// configTTL old. Errors are never kept.
func containerConfig(ctx context.Context, vmid int) (string, error) {
	configs.Lock()
	if entry, ok := configs.entries[vmid]; ok && time.Since(entry.at) < configTTL {
		configs.Unlock()
		return entry.text, nil
	}
	generation := configs.generation
	configs.Unlock()

	// The shared run doesn't stop when the first caller goes away, so the
	// others still get its result. Each caller waits only as long as its ctx.
	key := strconv.Itoa(vmid) + "/" + strconv.Itoa(generation)
	result := configs.flight.DoChan(key, func() (any, error) {
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pctConfigTimeout)
		defer cancel()
		data, err := runPctConfig(runCtx, vmid)
		if err != nil {
			return "", err
		}
		configs.Lock()
		if configs.generation == generation {
			if configs.entries == nil {
				configs.entries = map[int]cachedConfig{}
			}
			configs.entries[vmid] = cachedConfig{text: string(data), at: time.Now()}
		}
		configs.Unlock()
		return string(data), nil
	})
	select {
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
