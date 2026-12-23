package main

import (
	"cmp"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"iglo/internal/agent"
)

// fakeProcess is one process of the fake host. cpu is in busy threads and
// sways a little between samples, like a real host.
type fakeProcess struct {
	pid, nsPid int
	name       string
	cpu        float64
	rss        int64
	guest      int
	guestType  string
	service    string
}

var fakeProcesses = []fakeProcess{
	{pid: 1, name: "systemd", cpu: 0.002, rss: 13 << 20},
	{pid: 1312, name: "pvestatd", cpu: 0.03, rss: 140 << 20},
	{pid: 1320, name: "pvedaemon worke", cpu: 0.01, rss: 160 << 20},
	{pid: 1404, name: "pveproxy worker", cpu: 0.02, rss: 170 << 20},
	{pid: 2020, name: "iglo-agent", cpu: 0.01, rss: 28 << 20},
	{pid: 2101, name: "lxc-start", cpu: 0.001, rss: 4 << 20},
	{pid: 3011, nsPid: 1, name: "systemd", cpu: 0.001, rss: 11 << 20, guest: 100, guestType: "lxc"},
	{pid: 3020, nsPid: 88, name: "iglo", cpu: 0.012, rss: 64 << 20, guest: 100, guestType: "lxc"},
	{pid: 4011, nsPid: 1, name: "systemd", cpu: 0.001, rss: 12 << 20, guest: 101, guestType: "lxc"},
	{pid: 4100, nsPid: 140, name: "jellyfin", cpu: 0.21, rss: 980 << 20, guest: 101, guestType: "lxc"},
	{pid: 4180, nsPid: 201, name: "ffmpeg", cpu: 0.06, rss: 240 << 20, guest: 101, guestType: "lxc"},
	{pid: 5011, nsPid: 1, name: "systemd", cpu: 0.001, rss: 12 << 20, guest: 102, guestType: "lxc"},
	{pid: 5040, nsPid: 61, name: "dockerd", cpu: 0.02, rss: 110 << 20, guest: 102, guestType: "lxc"},
	{pid: 5210, nsPid: 412, name: "qbittorrent-nox", cpu: 0.28, rss: 610 << 20, guest: 102, guestType: "lxc", service: "qbittorrent"},
	{pid: 5260, nsPid: 433, name: "Sonarr", cpu: 0.04, rss: 390 << 20, guest: 102, guestType: "lxc", service: "sonarr"},
	{pid: 5280, nsPid: 455, name: "Radarr", cpu: 0.03, rss: 350 << 20, guest: 102, guestType: "lxc", service: "radarr"},
	{pid: 5300, nsPid: 470, name: "Prowlarr", cpu: 0.01, rss: 220 << 20, guest: 102, guestType: "lxc", service: "prowlarr"},
	{pid: 5320, nsPid: 491, name: "gluetun-entrypo", cpu: 0.005, rss: 42 << 20, guest: 102, guestType: "lxc", service: "gluetun"},
	{pid: 5330, nsPid: 502, name: "openvpn", cpu: 0.04, rss: 9 << 20, guest: 102, guestType: "lxc", service: "gluetun"},
}

// registerProcesses serves the process list. With the file no-processes in
// the state folder it answers 404, like a host agent from before the list.
func registerProcesses(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/processes", func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(statePath("no-processes")); err == nil {
			http.NotFound(w, r)
			return
		}
		target := 0
		if value := r.URL.Query().Get("target"); value != "host" {
			vmid, err := strconv.Atoi(value)
			if err != nil || vmid <= 0 {
				http.Error(w, "target is host or a container ID", http.StatusBadRequest)
				return
			}
			target = vmid
		}
		sort := cmp.Or(r.URL.Query().Get("sort"), "cpu")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > agent.MaxProcesses {
			limit = 25
		}

		now := time.Now()
		sway := func(pid int) float64 {
			return 1 + 0.25*math.Sin(float64(now.Unix())/5+float64(pid))
		}
		processes := fakeProcesses
		// A running VM is one QEMU process on the host.
		if _, err := os.Stat(statePath("vm-running")); err == nil {
			processes = append(slices.Clone(processes), fakeProcess{pid: 7001, name: "kvm", cpu: 1.6, rss: 5_000 << 20, guest: 200, guestType: "qemu"})
		}
		rows := []agent.Process{}
		for _, process := range processes {
			if target != 0 && (process.guest != target || process.guestType != "lxc") {
				continue
			}
			rows = append(rows, agent.Process{
				PID: process.pid, NSPID: process.nsPid, Name: process.name,
				CPU: process.cpu * sway(process.pid), RSSBytes: process.rss,
				Guest: process.guest, GuestType: process.guestType, Service: process.service,
			})
		}
		slices.SortFunc(rows, func(a, b agent.Process) int {
			if sort == "memory" {
				return cmp.Or(cmp.Compare(b.RSSBytes, a.RSSBytes), cmp.Compare(a.PID, b.PID))
			}
			return cmp.Or(cmp.Compare(b.CPU, a.CPU), cmp.Compare(a.PID, b.PID))
		})
		writeJSON(w, agent.ProcessList{
			Target: target, SampledAt: now, WindowSeconds: 2, Count: len(rows),
			Processes: rows[:min(len(rows), limit)],
		})
	})
}
