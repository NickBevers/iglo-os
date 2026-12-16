package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/NickBevers/iglo-remote/encode"
	"github.com/NickBevers/iglo-remote/encoder"
	"github.com/NickBevers/iglo-remote/remoteproto"
	"github.com/NickBevers/iglo-remote/shrink"
)

// mockUHDMarker marks a fake 4K result, so the fake probe sees its size like
// the source's, as a real encode keeps it.
const mockUHDMarker = "iglo-mock-uhd"
const mockUpscaleMarker = "iglo-mock-uhd-upscale"

// fakeEncoder plays the paired home PC: the real iglo-encoder loop against the
// worker's real LAN handler, with a fake FFmpeg. A pairing code is used by it
// after 3 seconds, as if someone ran the command on the PC. Create
// .dev/encoder-busy to play someone using the PC, and .dev/no-fake-encoder to
// pair nothing.
type fakeEncoder struct {
	s   *shrink.Service
	srv *httptest.Server

	mu     sync.Mutex
	cancel context.CancelFunc
}

func newFakeEncoder(s *shrink.Service) *fakeEncoder {
	f := &fakeEncoder{s: s}
	// A pairing from an earlier run has a token this run doesn't know: pair
	// again, so the fake PC keeps working.
	if _, err := s.Encoder(); err == nil {
		if p, err := s.StartPairing(); err == nil {
			f.pair(p.Code)
		}
	}
	return f
}

// server starts the worker's LAN handler on first use. Tests that never pair
// get no listener, which a synctest bubble couldn't wait for.
func (f *fakeEncoder) server() *httptest.Server {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.srv == nil {
		f.srv = httptest.NewUnstartedServer(f.s.RemoteHandler())
		f.srv.StartTLS()
	}
	return f.srv
}

func (f *fakeEncoder) pairSoon(code string) {
	if _, err := os.Stat(statePath("no-fake-encoder")); err == nil {
		return
	}
	time.AfterFunc(3*time.Second, func() { f.pair(code) })
}

func (f *fakeEncoder) pair(code string) {
	srv := f.server()
	sum := sha256.Sum256(srv.Certificate().Raw)
	client := encoder.NewClient(srv.URL, hex.EncodeToString(sum[:]), "")
	token, err := client.Pair(context.Background(), code, "Mock PC")
	if err != nil {
		slog.Warn("fake encoder pairing", "error", err)
		return
	}
	client.Token = token
	ctx, cancel := context.WithCancel(context.Background())
	f.mu.Lock()
	if f.cancel != nil {
		f.cancel()
	}
	f.cancel = cancel
	f.mu.Unlock()
	runner := &encoder.Runner{
		Client: client,
		Idle: func(context.Context) (bool, string) {
			if _, err := os.Stat(statePath("encoder-busy")); err == nil {
				return false, "in use (mock)"
			}
			return true, "idle (mock)"
		},
		GPUBusy: func(context.Context) (bool, string) { return false, "mock" },
		Probe:   func(context.Context, string) (encode.Probe, error) { return encode.Probe{}, nil },
		Encode: func(ctx context.Context, job remoteproto.RemoteJob, _ encode.Probe, in, out string, progress func(float64)) error {
			for i := 1; i <= 8; i++ {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
					progress(float64(i) / 8)
				}
			}
			// The PC also borrows 1080p jobs, so mark the result like its
			// source, as the local fake encoder does.
			head := make([]byte, 32)
			if f, err := os.Open(in); err == nil {
				n, _ := f.Read(head)
				head = head[:n]
				f.Close()
			}
			marker := ""
			switch {
			case job.Profile == encode.Upscale:
				marker = mockUpscaleMarker
			case strings.Contains(job.Name, "hdr.mkv") || strings.Contains(job.Name, "dv81.mkv") || strings.HasPrefix(string(head), mockHDRMarker):
				marker = mockHDRMarker
			case strings.Contains(job.Name, "uhd.mkv") || strings.HasPrefix(string(head), mockUHDMarker):
				marker = mockUHDMarker
			}
			if err := os.WriteFile(out, []byte(marker), 0o600); err != nil {
				return err
			}
			return os.Truncate(out, 40000000)
		},
		Work: statePath("fake-encoder"),
		Logf: func(format string, args ...any) {
			slog.Info("fake encoder", "line", strings.TrimSpace(fmt.Sprintf(format, args...)))
		},
		Poll: 2 * time.Second, Check: time.Second, Report: 2 * time.Second,
		Free: func(string) (uint64, error) { return 1 << 40, nil },
	}
	go runner.Run(ctx)
}

// pairingRoute starts a pairing like the worker, then lets the fake PC use
// the code.
func (f *fakeEncoder) pairingRoute(w http.ResponseWriter, r *http.Request) {
	p, err := f.s.StartPairing()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	f.pairSoon(p.Code)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(p)
}
