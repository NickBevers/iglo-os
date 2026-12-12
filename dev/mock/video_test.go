package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
	"iglo/internal/config"
	"iglo/internal/proxmox"
	"iglo/internal/tlsca"
	"iglo/internal/videosvc"
)

func TestVideoInstallThroughManager(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(statePath("bindings"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath("bindings/videos.conf"), []byte("ROLE=videos\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fake, err := newFakeVideo()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = fake.server.Close()
		fake.imports.close()
	}()
	installer, err := newAppInstaller(fake)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	addAppRoutes(mux, installer)
	fake.register(mux)
	mux.HandleFunc("GET /v1/memory", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, agent.HostMemory{Node: "pve", TotalBytes: 32 << 30, AvailableBytes: 20 << 30})
	})
	socket := statePath("agent.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	hostServer := &http.Server{Handler: mux}
	defer hostServer.Close()
	go func() { _ = hostServer.Serve(listener) }()
	host := agent.NewClient(socket)

	var mismatch atomic.Bool
	mockProxmox := newProxmox()
	pveServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mismatch.Load() && r.URL.Path == "/api2/json/nodes/pve/lxc/220/interfaces" {
			writeData(w, []proxmox.Interface{{Name: "eth0", Inet: "192.168.1.221/24"}})
			return
		}
		mockProxmox.ServeHTTP(w, r)
	}))
	defer pveServer.Close()
	pve, err := proxmox.New(config.Proxmox{URL: pveServer.URL})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := tlsca.Load(t.TempDir(), "iglo.local")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	installed := make(chan agent.AppInstallStatus, 1)
	guest := apps.New(apps.Options{
		Agent: host, Proxmox: pve, SelfVMID: 100, Logger: logger, PollInterval: 50 * time.Millisecond,
		OnInstalled: func(_ context.Context, _ string, status agent.AppInstallStatus) error {
			installed <- status
			return nil
		},
	})
	video := videosvc.New(guest, host, ca, "iglo.local", true, func() {}, logger)
	guest.VideoChanged = video.LifecycleChanged
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		video.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	const address = "192.168.1.220"
	request := agent.InstallRequest{Video: agent.VideoAnswers{
		Address: "192.168.1.120/24", Gateway: "192.168.1.1", Storage: "local-lvm",
		VideosBinding: "videos", MoviesFolder: "movies", SeriesFolder: "series",
	}}
	if err := guest.Install(ctx, ctx, agent.VideoApp, request); !errors.Is(err, agent.ErrInvalidAnswers) {
		t.Fatalf("the manager accepted its own address: %v", err)
	}
	request.Video.Address = address + "/24"
	if err := guest.Install(ctx, ctx, agent.VideoApp, request); err != nil {
		t.Fatal(err)
	}
	select {
	case status := <-installed:
		if status.IP != address {
			t.Fatalf("install reported %q, want %s", status.IP, address)
		}
	case <-ctx.Done():
		t.Fatalf("the mock install did not finish: %+v", installer.Status())
	}
	status, err := video.Status(ctx)
	if err != nil || status.Address != address || status.Hostname != "video.iglo.local" {
		t.Fatalf("unexpected Video status %+v, error %v", status, err)
	}

	mismatch.Store(true)
	video.LifecycleChanged()
	_, err = video.Status(ctx)
	var failure *videosvc.Error
	if !errors.As(err, &failure) || failure.Code != "certificate_problem" || !strings.Contains(failure.Message, address) {
		t.Fatalf("expected a certificate problem for the configured address, got %v", err)
	}
}
