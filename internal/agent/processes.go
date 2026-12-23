package agent

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sync/singleflight"
)

// The CPU and Memory pages list the busiest processes of the host or of one
// container. The agent reads them from /proc and the cgroup v2 tree, only
// while a page asks, and shares one sample between all pages.
//
// Checked against proc(5) and the live host on 2026-12-23: Proxmox VE 9.3.1,
// kernel 7.0.14-32-pve. A container's processes are in /lxc/<vmid>/...,
// its monitor in /lxc.monitor/<vmid>, and a VM is /qemu.slice/<vmid>.scope.
// Docker in the containers is 29.10.2 with the systemd cgroup driver, so a
// Docker container is a docker-<id>.scope, and its config.v2.json has Name
// and Config.Labels. With the cgroupfs driver, the names stay empty.

const (
	// processWindow is how long the first sample measures, when there is no
	// recent one to compare with.
	processWindow = time.Second
	// processReuse is how long a sample answers every page. Requests within
	// it share one read of /proc.
	processReuse = 2 * time.Second
	// processBaseline is the oldest sample a new one is compared with. An
	// older one would average over minutes the page was not open.
	processBaseline = 30 * time.Second
	// MaxProcesses caps one answer.
	MaxProcesses = 100
	// serviceNameTTL is how long a Docker container name that could not be
	// read stays unknown before the agent tries again.
	serviceNameTTL  = 5 * time.Minute
	maxServiceNames = 1000
)

// ErrProcessesUnsupported means the host agent is older than the process list.
var ErrProcessesUnsupported = errors.New("the host agent cannot list processes yet")

// Process is one process, with only what the pages show. Command lines and
// environments are never read: they can carry passwords.
type Process struct {
	PID int `json:"pid"`
	// NSPID is the PID inside the container, as ps shows it there. It is
	// left out when it is the same as PID.
	NSPID int    `json:"nsPid,omitempty"`
	Name  string `json:"name"`
	// CPU is how many CPU threads the process kept busy over the sample:
	// 1 is one thread all the time, 2.5 is two and a half.
	CPU float64 `json:"cpu"`
	// RSSBytes is the resident memory. Shared pages count in every process
	// that maps them, so the RSS of several processes can add up to more
	// than the memory in use.
	RSSBytes int64 `json:"rssBytes"`
	// Guest is the container or VM the process belongs to, 0 for the host.
	Guest     int    `json:"guest,omitempty"`
	GuestType string `json:"guestType,omitempty"`
	// Service is the Docker container the process runs in, when known.
	Service string `json:"service,omitempty"`
}

// ProcessList is the answer for one target.
type ProcessList struct {
	// Target is 0 for the host, or the VMID of a container.
	Target    int       `json:"target"`
	SampledAt time.Time `json:"sampledAt"`
	// WindowSeconds is the time the CPU figures are measured over.
	WindowSeconds float64 `json:"windowSeconds"`
	// Count is how many processes the target has, Processes the busiest.
	Count     int       `json:"count"`
	Processes []Process `json:"processes"`
}

// ProcessQuery asks for the busiest processes of a target.
type ProcessQuery struct {
	// Target is 0 for the whole host, or the VMID of a container.
	Target int
	// Sort is "cpu" or "memory".
	Sort  string
	Limit int
}

func (q ProcessQuery) normalize() (ProcessQuery, error) {
	if q.Target < 0 || q.Target > 999_999_999 {
		return q, errors.New("invalid target")
	}
	if q.Sort == "" {
		q.Sort = "cpu"
	}
	if q.Sort != "cpu" && q.Sort != "memory" {
		return q, errors.New("sort is cpu or memory")
	}
	switch {
	case q.Limit <= 0:
		q.Limit = 25
	case q.Limit > MaxProcesses:
		q.Limit = MaxProcesses
	}
	return q, nil
}

type processKey struct {
	pid int
	// start tells a reused PID from the process that had it before.
	start uint64
}

type processStat struct {
	name     string
	ticks    uint64
	rssPages int64
	cgroup   string
}

type processSample struct {
	at time.Time
	// uptime is the seconds since boot when the sample was read, to know if
	// a process started after the sample before.
	uptime float64
	stats  map[processKey]processStat
}

func (s *processSample) atOrZero() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.at
}

// measured is one process with its CPU over the last window.
type measured struct {
	key processKey
	processStat
	cpu float64
}

type processSnapshot struct {
	at     time.Time
	window time.Duration
	all    []measured
}

// Processes reads the processes of the host.
type Processes struct {
	Proc   string
	Cgroup string
	// ClockTicks is USER_HZ, 100 on Linux. PageSize is the size of a page.
	ClockTicks float64
	PageSize   int64
	Now        func() time.Time
	Sleep      func(context.Context, time.Duration) error

	mu       sync.Mutex
	last     *processSample
	snapshot *processSnapshot
	flight   singleflight.Group
	names    map[string]serviceName
}

type serviceName struct {
	name string
	at   time.Time
}

func NewProcesses() *Processes {
	return &Processes{
		Proc:       "/proc",
		Cgroup:     "/sys/fs/cgroup",
		ClockTicks: 100,
		PageSize:   int64(os.Getpagesize()),
		Now:        time.Now,
		Sleep:      sleepContext,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// List returns the busiest processes of a target.
func (p *Processes) List(ctx context.Context, query ProcessQuery) (ProcessList, error) {
	query, err := query.normalize()
	if err != nil {
		return ProcessList{}, err
	}
	snapshot, err := p.sample(ctx)
	if err != nil {
		return ProcessList{}, err
	}

	matched := make([]measured, 0, len(snapshot.all))
	for _, process := range snapshot.all {
		guest, guestType, _ := cgroupOwner(process.cgroup)
		if query.Target == 0 || (guestType == "lxc" && guest == query.Target) {
			matched = append(matched, process)
		}
	}
	slices.SortFunc(matched, func(a, b measured) int {
		if query.Sort == "memory" {
			return cmp.Or(cmp.Compare(b.rssPages, a.rssPages), cmp.Compare(b.cpu, a.cpu), cmp.Compare(a.key.pid, b.key.pid))
		}
		return cmp.Or(cmp.Compare(b.cpu, a.cpu), cmp.Compare(b.rssPages, a.rssPages), cmp.Compare(a.key.pid, b.key.pid))
	})

	list := ProcessList{
		Target:        query.Target,
		SampledAt:     snapshot.at,
		WindowSeconds: snapshot.window.Seconds(),
		Count:         len(matched),
		Processes:     []Process{},
	}
	for _, process := range matched[:min(len(matched), query.Limit)] {
		guest, guestType, docker := cgroupOwner(process.cgroup)
		row := Process{
			PID:       process.key.pid,
			Name:      process.name,
			CPU:       process.cpu,
			RSSBytes:  process.rssPages * p.PageSize,
			Guest:     guest,
			GuestType: guestType,
		}
		if guestType == "lxc" {
			row.NSPID = p.namespacePID(process.key.pid)
			if docker != "" {
				row.Service = p.serviceName(guest, docker)
			}
		}
		list.Processes = append(list.Processes, row)
	}
	return list, nil
}

// sample returns a recent snapshot, or reads a new one. Callers at the same
// moment share one read.
func (p *Processes) sample(ctx context.Context) (*processSnapshot, error) {
	p.mu.Lock()
	if p.snapshot != nil && p.Now().Sub(p.snapshot.at) < processReuse {
		snapshot := p.snapshot
		p.mu.Unlock()
		return snapshot, nil
	}
	p.mu.Unlock()

	result := p.flight.DoChan("sample", func() (any, error) {
		// The read goes on when the first caller leaves, for the others.
		return p.read(context.WithoutCancel(ctx))
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case done := <-result:
		if done.Err != nil {
			return nil, done.Err
		}
		return done.Val.(*processSnapshot), nil
	}
}

func (p *Processes) read(ctx context.Context) (*processSnapshot, error) {
	p.mu.Lock()
	if p.snapshot != nil && p.Now().Sub(p.snapshot.at) < processReuse {
		// Another read finished while this one waited to start.
		snapshot := p.snapshot
		p.mu.Unlock()
		return snapshot, nil
	}
	before := p.last
	p.mu.Unlock()

	// A baseline older than processBaseline would average over minutes the
	// page was not open, and one younger than processWindow would make a
	// window too short to measure. Either way, measure a fresh window.
	if age := p.Now().Sub(before.atOrZero()); before == nil || age > processBaseline || age < processWindow {
		baseline, err := p.readSample()
		if err != nil {
			return nil, err
		}
		before = baseline
		if err := p.Sleep(ctx, processWindow); err != nil {
			return nil, err
		}
	}
	now, err := p.readSample()
	if err != nil {
		return nil, err
	}
	snapshot := measure(before, now, p.ClockTicks)

	p.mu.Lock()
	p.last, p.snapshot = now, snapshot
	p.mu.Unlock()
	return snapshot, nil
}

// measure turns two samples into the CPU of each process between them. A
// process that exited is gone from the newer sample, so it is not listed. A
// process that started in between used all of its time in the window. A PID
// that was reused has another start time, so it is a new process.
func measure(before, now *processSample, clockTicks float64) *processSnapshot {
	window := now.at.Sub(before.at)
	snapshot := &processSnapshot{at: now.at, window: window, all: make([]measured, 0, len(now.stats))}
	for key, stat := range now.stats {
		var used uint64
		if old, ok := before.stats[key]; ok {
			if stat.ticks >= old.ticks {
				used = stat.ticks - old.ticks
			}
		} else if float64(key.start)/clockTicks >= before.uptime {
			used = stat.ticks
		}
		// Without the earlier read of a process that is older than it, its
		// use in the window is unknown, and shows as none.
		cpu := 0.0
		if window > 0 {
			cpu = float64(used) / clockTicks / window.Seconds()
		}
		snapshot.all = append(snapshot.all, measured{key: key, processStat: stat, cpu: cpu})
	}
	return snapshot
}

func (p *Processes) readSample() (*processSample, error) {
	uptime, err := os.ReadFile(filepath.Join(p.Proc, "uptime"))
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(uptime))
	if len(fields) == 0 {
		return nil, errors.New("could not read the uptime of the host")
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return nil, fmt.Errorf("could not read the uptime of the host: %w", err)
	}

	entries, err := os.ReadDir(p.Proc)
	if err != nil {
		return nil, err
	}
	sample := &processSample{at: p.Now(), uptime: seconds, stats: make(map[processKey]processStat, len(entries))}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		// A process can exit between the listing and the read. It is left out.
		stat, err := os.ReadFile(filepath.Join(p.Proc, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		name, ticks, start, rss, ok := parseProcessStat(string(stat))
		if !ok {
			continue
		}
		cgroup, err := os.ReadFile(filepath.Join(p.Proc, entry.Name(), "cgroup"))
		if err != nil {
			continue
		}
		sample.stats[processKey{pid: pid, start: start}] = processStat{
			name: name, ticks: ticks, rssPages: rss, cgroup: parseCgroup(string(cgroup)),
		}
	}
	return sample, nil
}

// parseProcessStat reads /proc/<pid>/stat. The name is between the first
// "(" and the last ")", since it can hold spaces and brackets itself. After
// it come the state (field 3), utime (14), stime (15), starttime (22) and
// rss (24), counted from 1 as in proc(5).
func parseProcessStat(stat string) (name string, ticks, start uint64, rssPages int64, ok bool) {
	open := strings.IndexByte(stat, '(')
	end := strings.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return "", 0, 0, 0, false
	}
	name = stat[open+1 : end]
	fields := strings.Fields(stat[end+1:])
	// fields[0] is field 3 of proc(5).
	if len(fields) < 22 {
		return "", 0, 0, 0, false
	}
	user, err1 := strconv.ParseUint(fields[11], 10, 64)
	system, err2 := strconv.ParseUint(fields[12], 10, 64)
	start, err3 := strconv.ParseUint(fields[19], 10, 64)
	rssPages, err4 := strconv.ParseInt(fields[21], 10, 64)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return "", 0, 0, 0, false
	}
	return name, user + system, start, max(rssPages, 0), true
}

// parseCgroup returns the cgroup v2 path, the line that starts with "0::".
func parseCgroup(content string) string {
	for line := range strings.Lines(content) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return path
		}
	}
	return ""
}

var dockerScope = regexp.MustCompile(`^docker-([0-9a-f]{64})\.scope$`)

// cgroupOwner says which guest a cgroup belongs to: /lxc/<vmid>/... is a
// container and /qemu.slice/<vmid>.scope a VM. Everything else, the
// container monitors in /lxc.monitor included, is the host. docker is the
// Docker container ID when the process runs in one inside a container.
func cgroupOwner(path string) (guest int, guestType, docker string) {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case len(parts) >= 2 && parts[0] == "lxc":
		vmid, err := strconv.Atoi(parts[1])
		if err != nil || vmid <= 0 || parts[1] != strconv.Itoa(vmid) {
			return 0, "", ""
		}
		for _, part := range parts[2:] {
			if match := dockerScope.FindStringSubmatch(part); match != nil {
				docker = match[1]
			}
		}
		return vmid, "lxc", docker
	case len(parts) >= 2 && parts[0] == "qemu.slice":
		id, ok := strings.CutSuffix(parts[1], ".scope")
		vmid, err := strconv.Atoi(id)
		if !ok || err != nil || vmid <= 0 || id != strconv.Itoa(vmid) {
			return 0, "", ""
		}
		return vmid, "qemu", ""
	}
	return 0, "", ""
}

// namespacePID reads the PID inside the container from the NSpid line of
// /proc/<pid>/status, the last of its values.
func (p *Processes) namespacePID(pid int) int {
	file, err := os.Open(filepath.Join(p.Proc, strconv.Itoa(pid), "status"))
	if err != nil {
		return 0
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if rest, ok := strings.CutPrefix(scanner.Text(), "NSpid:"); ok {
			fields := strings.Fields(rest)
			if len(fields) < 2 {
				return 0
			}
			inner, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil || inner == pid {
				return 0
			}
			return inner
		}
	}
	return 0
}

// serviceName finds the name of a Docker container inside an LXC, from its
// config.v2.json under the container's own root. os.Root keeps the read
// inside that root, whatever links the container holds. Only the name and
// the Compose service label are decoded: the file also holds the
// environment, which can carry passwords.
func (p *Processes) serviceName(vmid int, id string) string {
	p.mu.Lock()
	if cached, ok := p.names[id]; ok && (cached.name != "" || p.Now().Sub(cached.at) < serviceNameTTL) {
		p.mu.Unlock()
		return cached.name
	}
	p.mu.Unlock()

	name := p.readServiceName(vmid, id)

	p.mu.Lock()
	if p.names == nil || len(p.names) >= maxServiceNames {
		p.names = map[string]serviceName{}
	}
	p.names[id] = serviceName{name: name, at: p.Now()}
	p.mu.Unlock()
	return name
}

func (p *Processes) readServiceName(vmid int, id string) string {
	procs, err := os.ReadFile(filepath.Join(p.Cgroup, "lxc", strconv.Itoa(vmid), "ns", "init.scope", "cgroup.procs"))
	if err != nil {
		return ""
	}
	init, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(procs), "\n", 2)[0]))
	if err != nil || init <= 0 {
		return ""
	}
	root, err := os.OpenRoot(filepath.Join(p.Proc, strconv.Itoa(init), "root"))
	if err != nil {
		return ""
	}
	defer root.Close()
	// Without O_NONBLOCK, a FIFO in its place would block the open forever.
	// Anything but a regular file is refused.
	file, err := root.OpenFile(filepath.Join("var/lib/docker/containers", id, "config.v2.json"), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	var config struct {
		Name   string `json:"Name"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.NewDecoder(io.LimitReader(file, 4<<20)).Decode(&config); err != nil {
		return ""
	}
	name := cmp.Or(config.Config.Labels["com.docker.compose.service"], strings.TrimPrefix(config.Name, "/"))
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// RegisterProcesses serves GET /v1/processes?target=host&sort=cpu&limit=25.
// The target is host or the VMID of a container.
func RegisterProcesses(mux *http.ServeMux, processes *Processes) {
	mux.HandleFunc("GET /v1/processes", func(w http.ResponseWriter, r *http.Request) {
		query := ProcessQuery{Sort: r.URL.Query().Get("sort")}
		if target := r.URL.Query().Get("target"); target != "host" && target != "" {
			vmid, err := strconv.Atoi(target)
			if err != nil || vmid <= 0 {
				http.Error(w, "target is host or a container ID", http.StatusBadRequest)
				return
			}
			query.Target = vmid
		}
		if limit := r.URL.Query().Get("limit"); limit != "" {
			query.Limit, _ = strconv.Atoi(limit)
		}
		if _, err := query.normalize(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		list, err := processes.List(r.Context(), query)
		if err != nil {
			http.Error(w, "could not read the processes", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})
}

// Processes reads the busiest processes of the host or of a container.
// It returns ErrProcessesUnsupported when the agent is older than the route.
func (c *Client) Processes(ctx context.Context, query ProcessQuery) (ProcessList, error) {
	values := url.Values{"target": {"host"}, "sort": {cmp.Or(query.Sort, "cpu")}}
	if query.Target > 0 {
		values.Set("target", strconv.Itoa(query.Target))
	}
	if query.Limit > 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	var list ProcessList
	err := c.do(ctx, http.MethodGet, "/v1/processes?"+values.Encode(), nil, &list)
	if err != nil && strings.Contains(err.Error(), " "+strconv.Itoa(http.StatusNotFound)+" ") {
		return ProcessList{}, fmt.Errorf("%w: %v", ErrProcessesUnsupported, err)
	}
	return list, err
}
