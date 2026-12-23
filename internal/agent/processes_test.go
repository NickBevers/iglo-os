package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// statLine builds a /proc/<pid>/stat line with the fields the agent reads.
func statLine(pid int, name string, utime, stime, start uint64, rss int64) string {
	fields := make([]string, 22)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "S"
	fields[11] = fmt.Sprint(utime)
	fields[12] = fmt.Sprint(stime)
	fields[19] = fmt.Sprint(start)
	fields[21] = fmt.Sprint(rss)
	return fmt.Sprintf("%d (%s) %s\n", pid, name, strings.Join(fields, " "))
}

type fakeProc struct {
	t    *testing.T
	root string
}

func newFakeProc(t *testing.T) *fakeProc {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &fakeProc{t: t, root: root}
}

func (f *fakeProc) write(path, content string) {
	f.t.Helper()
	full := filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeProc) uptime(seconds float64) {
	f.write("proc/uptime", fmt.Sprintf("%.2f 0.00\n", seconds))
}

func (f *fakeProc) process(pid int, name string, ticks, start uint64, rss int64, cgroup string) {
	f.write(fmt.Sprintf("proc/%d/stat", pid), statLine(pid, name, ticks, 0, start, rss))
	f.write(fmt.Sprintf("proc/%d/cgroup", pid), "0::"+cgroup+"\n")
}

func (f *fakeProc) exit(pid int) {
	if err := os.RemoveAll(filepath.Join(f.root, "proc", fmt.Sprint(pid))); err != nil {
		f.t.Fatal(err)
	}
}

// clock is a fake time that Sleep moves on.
type clock struct {
	mu  sync.Mutex
	now time.Time
	// onSleep runs while the agent waits between its two reads.
	onSleep func()
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *clock) Sleep(_ context.Context, d time.Duration) error {
	if c.onSleep != nil {
		c.onSleep()
	}
	c.advance(d)
	return nil
}

func testProcesses(f *fakeProc, c *clock) *Processes {
	p := NewProcesses()
	p.Proc = filepath.Join(f.root, "proc")
	p.Cgroup = filepath.Join(f.root, "cgroup")
	p.PageSize = 4096
	p.Now = c.Now
	p.Sleep = c.Sleep
	return p
}

func byPID(list ProcessList) map[int]Process {
	rows := map[int]Process{}
	for _, row := range list.Processes {
		rows[row.PID] = row
	}
	return rows
}

func TestParseProcessStat(t *testing.T) {
	name, ticks, start, rss, ok := parseProcessStat(statLine(42, "tmux: server) (x", 150, 50, 9000, 300))
	if !ok || name != "tmux: server) (x" || ticks != 200 || start != 9000 || rss != 300 {
		t.Fatalf("got %q %d %d %d %v", name, ticks, start, rss, ok)
	}
	if _, _, _, _, ok := parseProcessStat("42 (short) S 1 2"); ok {
		t.Fatal("a short line was read")
	}
}

func TestCgroupOwner(t *testing.T) {
	docker := strings.Repeat("ab", 32)
	for _, test := range []struct {
		path      string
		guest     int
		guestType string
		docker    string
	}{
		{"/lxc/102/ns/system.slice/docker-" + docker + ".scope", 102, "lxc", docker},
		{"/lxc/102/ns/init.scope", 102, "lxc", ""},
		{"/lxc/1020/ns/init.scope", 1020, "lxc", ""},
		// The monitor runs on the host, outside the container.
		{"/lxc.monitor/102", 0, "", ""},
		{"/lxc/0102/ns", 0, "", ""},
		{"/qemu.slice/109.scope", 109, "qemu", ""},
		{"/qemu.slice/109.scope.bak", 0, "", ""},
		{"/system.slice/pvedaemon.service", 0, "", ""},
		{"/", 0, "", ""},
	} {
		guest, guestType, id := cgroupOwner(test.path)
		if guest != test.guest || guestType != test.guestType || id != test.docker {
			t.Errorf("%s: got %d %q %q", test.path, guest, guestType, id)
		}
	}
}

func TestProcessesMeasureCPUOverTheWindow(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)

	f.uptime(1000)
	f.process(10, "busy", 1000, 100, 2560, "/system.slice/x.service")
	f.process(11, "idle", 500, 100, 256, "/lxc/102/ns/init.scope")
	f.process(12, "exits", 400, 100, 256, "/lxc/102/ns/init.scope")
	f.process(13, "reused", 300, 100, 256, "/lxc/102/ns/init.scope")
	c.onSleep = func() {
		// One second later: busy used 150 ticks, one and a half threads.
		f.uptime(1001)
		f.process(10, "busy", 1150, 100, 2560, "/system.slice/x.service")
		// exits is gone before the second read.
		f.exit(12)
		// PID 13 was reused by a process that started in the window.
		f.process(13, "new", 30, 100_050, 512, "/lxc/102/ns/init.scope")
		// A new process that started in the window used all of its time in it.
		f.process(14, "started", 40, 100_060, 256, "/lxc/102/ns/init.scope")
	}

	list, err := p.List(t.Context(), ProcessQuery{Sort: "cpu"})
	if err != nil {
		t.Fatal(err)
	}
	rows := byPID(list)
	if list.WindowSeconds != 1 || list.Count != 4 {
		t.Fatalf("window %v, count %d", list.WindowSeconds, list.Count)
	}
	if rows[10].CPU != 1.5 || rows[10].RSSBytes != 2560*4096 {
		t.Errorf("busy: %+v", rows[10])
	}
	if rows[11].CPU != 0 {
		t.Errorf("idle: %+v", rows[11])
	}
	if _, ok := rows[12]; ok {
		t.Error("a process that exited is listed")
	}
	// Not 30-300 ticks of the old process: the new one used 30.
	if rows[13].Name != "new" || rows[13].CPU != 0.3 {
		t.Errorf("reused PID: %+v", rows[13])
	}
	if rows[14].CPU != 0.4 {
		t.Errorf("started: %+v", rows[14])
	}
	if list.Processes[0].PID != 10 {
		t.Errorf("the busiest is not first: %+v", list.Processes)
	}
}

func TestProcessesMatchOnlyTheContainer(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)

	f.uptime(1000)
	f.process(20, "in102", 0, 100, 100, "/lxc/102/ns/system.slice/cron.service")
	f.process(21, "in1020", 0, 100, 900, "/lxc/1020/ns/init.scope")
	f.process(22, "monitor", 0, 100, 900, "/lxc.monitor/102")
	f.process(23, "kvm", 0, 100, 5000, "/qemu.slice/109.scope")

	list, err := p.List(t.Context(), ProcessQuery{Target: 102, Sort: "memory"})
	if err != nil {
		t.Fatal(err)
	}
	if list.Count != 1 || list.Processes[0].PID != 20 || list.Processes[0].Guest != 102 {
		t.Fatalf("container 102: %+v", list)
	}

	host, err := p.List(t.Context(), ProcessQuery{Sort: "memory", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if host.Count != 4 || len(host.Processes) != 2 {
		t.Fatalf("host: %+v", host)
	}
	if top := host.Processes[0]; top.PID != 23 || top.Guest != 109 || top.GuestType != "qemu" {
		t.Errorf("the VM is not first by memory: %+v", top)
	}
}

func TestProcessesShareOneSample(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)
	f.uptime(1000)
	f.process(30, "x", 0, 100, 1, "/")

	var sleeps atomic.Int32
	release := make(chan struct{})
	c.onSleep = func() {
		sleeps.Add(1)
		<-release
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := p.List(t.Context(), ProcessQuery{}); err != nil {
				t.Error(err)
			}
		})
	}
	// Let all of them join the one read before it finishes.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := sleeps.Load(); n != 1 {
		t.Fatalf("%d reads for 20 callers at the same moment", n)
	}

	// Within the reuse time, a page gets the same sample without a read.
	c.onSleep = func() { t.Error("a recent sample was read again") }
	c.advance(time.Second)
	if _, err := p.List(t.Context(), ProcessQuery{Target: 5}); err != nil {
		t.Fatal(err)
	}

	// Later, the new sample compares with the last one, without waiting.
	c.advance(5 * time.Second)
	f.uptime(1006)
	f.process(30, "x", 300, 100, 1, "/")
	list, err := p.List(t.Context(), ProcessQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if list.WindowSeconds != 6 || list.Processes[0].CPU != 0.5 {
		t.Fatalf("got %+v", list)
	}

	// After a long pause, it measures a fresh window instead of minutes.
	c.advance(time.Hour)
	waited := false
	c.onSleep = func() { waited = true }
	if _, err := p.List(t.Context(), ProcessQuery{}); err != nil {
		t.Fatal(err)
	}
	if !waited {
		t.Error("an old sample was used as the baseline")
	}
}

func TestProcessesNameDockerServices(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)
	id := strings.Repeat("c7", 32)
	other := strings.Repeat("d8", 32)

	f.uptime(1000)
	f.process(40, "qbittorrent-nox", 0, 100, 10, "/lxc/102/ns/system.slice/docker-"+id+".scope")
	f.write("proc/40/status", "Name:\tqbittorrent-nox\nNSpid:\t40\t812\t7\n")
	f.process(41, "secret", 0, 100, 5, "/lxc/102/ns/system.slice/docker-"+other+".scope")
	// The container's init, and its root with the Docker state.
	f.write("cgroup/lxc/102/ns/init.scope/cgroup.procs", "500\n")
	f.write("proc/500/root/var/lib/docker/containers/"+id+"/config.v2.json",
		`{"Name":"/qbittorrent","Config":{"Env":["PASSWORD=hunter2"],"Labels":{"com.docker.compose.service":"qbittorrent"}}}`)
	// A link that leads out of the container's root is not followed.
	if err := os.MkdirAll(filepath.Join(f.root, "proc/500/root/var/lib/docker/containers"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write("outside/config.v2.json", `{"Name":"/host-file"}`)
	if err := os.Symlink(filepath.Join(f.root, "outside"), filepath.Join(f.root, "proc/500/root/var/lib/docker/containers", other)); err != nil {
		t.Fatal(err)
	}

	list, err := p.List(t.Context(), ProcessQuery{Target: 102})
	if err != nil {
		t.Fatal(err)
	}
	rows := byPID(list)
	if rows[40].Service != "qbittorrent" || rows[40].NSPID != 7 {
		t.Errorf("got %+v", rows[40])
	}
	if rows[41].Service != "" {
		t.Errorf("read through a link out of the container: %+v", rows[41])
	}
}

func TestProcessQueryLimits(t *testing.T) {
	for _, test := range []struct {
		in    ProcessQuery
		limit int
		ok    bool
	}{
		{ProcessQuery{}, 25, true},
		{ProcessQuery{Limit: 5000}, MaxProcesses, true},
		{ProcessQuery{Sort: "disk"}, 0, false},
		{ProcessQuery{Target: -1}, 0, false},
	} {
		got, err := test.in.normalize()
		if (err == nil) != test.ok || (test.ok && got.Limit != test.limit) {
			t.Errorf("%+v: got %+v, %v", test.in, got, err)
		}
	}
}

func TestProcessesRefuseAFIFOAsDockerConfig(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)
	id := strings.Repeat("e9", 32)
	f.uptime(1000)
	f.process(50, "x", 0, 100, 1, "/lxc/102/ns/system.slice/docker-"+id+".scope")
	f.write("cgroup/lxc/102/ns/init.scope/cgroup.procs", "500\n")
	dir := filepath.Join(f.root, "proc/500/root/var/lib/docker/containers", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A container could put a FIFO there, to block an open that waits.
	if err := syscall.Mkfifo(filepath.Join(dir, "config.v2.json"), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan ProcessList, 1)
	go func() {
		list, _ := p.List(t.Context(), ProcessQuery{Target: 102})
		done <- list
	}()
	select {
	case list := <-done:
		if list.Processes[0].Service != "" {
			t.Errorf("got %+v", list.Processes[0])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read blocked on a FIFO")
	}
}

func TestProcessesReadUsesASampleThatJustFinished(t *testing.T) {
	f := newFakeProc(t)
	c := &clock{now: time.Unix(1_000_000, 0)}
	p := testProcesses(f, c)
	f.uptime(1000)
	f.process(60, "x", 0, 100, 1, "/")
	first, err := p.List(t.Context(), ProcessQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// A caller that saw an old sample starts its read after another one
	// finished. It gets that sample, not a window of a few milliseconds.
	c.onSleep = func() { t.Error("read again") }
	c.advance(10 * time.Millisecond)
	snapshot, err := p.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.window != time.Duration(first.WindowSeconds*float64(time.Second)) {
		t.Errorf("window %s", snapshot.window)
	}
}
