package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"iglo/internal/proxmox"
)

func TestRunStopsWithOpenStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	srv := newServer(listener.Addr().String(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "retry: 5000\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		<-r.Context().Done()
	}))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- run(ctx, srv, listener) }()

	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", response.StatusCode)
	}

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not return promptly with an open stream")
	}
	if body, err := io.ReadAll(response.Body); err != nil || string(body) != "retry: 5000\n\n" {
		t.Fatalf("stream ended with body %q and error %v", body, err)
	}
}

func TestAdmissionSenderSkipsUnchangedAnswers(t *testing.T) {
	now := time.Date(2026, 10, 23, 3, 0, 0, 0, time.UTC)
	guests := []proxmox.Resource{
		{Type: "lxc", Status: "running", Node: "pve", VMID: 120, Tags: "iglo;music"},
		{Type: "lxc", Status: "running", Node: "pve", VMID: 121, Tags: "iglo;inbox"},
		{Type: "lxc", Status: "running", Node: "pve", VMID: 122, Tags: "other"},
	}
	calls := 0
	send := admissionSender(
		func(context.Context) ([]proxmox.Resource, error) { return guests, nil },
		func(context.Context, string, int, int64) error { calls++; return nil },
		func() time.Time { return now },
	)
	step := func(until int64, want int) {
		t.Helper()
		calls = 0
		if err := send(context.Background(), until); err != nil {
			t.Fatal(err)
		}
		if calls != want {
			t.Fatalf("until=%d: %d calls, want %d", until, calls, want)
		}
	}

	step(-1, 2)
	step(-1, 0)
	step(0, 2)
	step(0, 0)
	// Leases expire, so they go out again before they run low.
	lease := now.Add(time.Minute).Unix()
	step(lease, 2)
	now = now.Add(15 * time.Second)
	step(now.Add(time.Minute).Unix(), 0)
	now = now.Add(15 * time.Second)
	step(now.Add(time.Minute).Unix(), 2)
	step(0, 2)
	now = now.Add(admissionRefresh)
	step(0, 2)

	// A worker that stops and runs again gets the answer again.
	guests[0].Status = "stopped"
	step(0, 0)
	guests[0].Status = "running"
	step(0, 1)
}

func TestRedirectKeepsOnlyAppNamesAndTailnetHosts(t *testing.T) {
	isAppHost := func(host string) bool { return host == "seerr.iglo.local" || host == "seerr.iglo.local:80" }
	handler := redirectHandler("iglo.local", isAppHost, []byte("ca"))

	for host, want := range map[string]string{
		"seerr.iglo.local:80":     "https://seerr.iglo.local/requests?x=1",
		"iglo.local":              "https://iglo.local/requests?x=1",
		"evil.example.com":        "https://iglo.local/requests?x=1",
		"192.168.1.20":            "https://iglo.local/requests?x=1",
		"8.8.8.8:80":              "https://iglo.local/requests?x=1",
		"100.101.102.103":         "https://100.101.102.103/requests?x=1",
		"100.101.102.103:80":      "https://100.101.102.103/requests?x=1",
		"[fd7a:115c:a1e0::1]:80":  "https://[fd7a:115c:a1e0::1]/requests?x=1",
		"[fd7a:115c:a1e0::1]":     "https://[fd7a:115c:a1e0::1]/requests?x=1",
		"Iglo.Tail1234.ts.net":    "https://iglo.tail1234.ts.net/requests?x=1",
		"iglo.tail1234.ts.net:80": "https://iglo.tail1234.ts.net/requests?x=1",
		"evil.ts.net.example.com": "https://iglo.local/requests?x=1",
		"a_b.ts.net":              "https://iglo.local/requests?x=1",
	} {
		r := httptest.NewRequest(http.MethodGet, "/requests?x=1", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusFound {
			t.Errorf("%s: status = %d, want %d, so browsers don't keep it", host, w.Code, http.StatusFound)
		}
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("%s: Location = %q, want %q", host, got, want)
		}
	}
}
