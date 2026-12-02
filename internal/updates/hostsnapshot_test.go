package updates

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"iglo/internal/agent"
)

type fakeHostSnapshots struct {
	mu        sync.Mutex
	agent     *fakeAgent
	view      agent.HostSnapshotView
	createErr error
	calls     []string
	// jobsAtCreate is how many agent jobs ran before the snapshot.
	jobsAtCreate int
}

func (f *fakeHostSnapshots) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeHostSnapshots) HostSnapshot(context.Context) (agent.HostSnapshotView, error) {
	f.record("status")
	return f.view, nil
}

func (f *fakeHostSnapshots) CreateHostSnapshot(context.Context) (agent.HostSnapshotView, error) {
	f.record("create")
	f.agent.mu.Lock()
	f.jobsAtCreate = len(f.agent.jobs)
	f.agent.mu.Unlock()
	return f.view, f.createErr
}

func (f *fakeHostSnapshots) RollbackHost(context.Context) error {
	f.record("rollback")
	return nil
}

func (f *fakeHostSnapshots) RemoveHostSnapshot(context.Context) error {
	f.record("remove")
	return nil
}

func withHostSnapshots(t *testing.T, supported bool) (*Service, *fakeAgent, *fakeHostSnapshots) {
	t.Helper()
	service, _, fakeAgent, _ := newTestService(t)
	snapshots := &fakeHostSnapshots{agent: fakeAgent, view: agent.HostSnapshotView{Supported: supported}, jobsAtCreate: -1}
	if !supported {
		snapshots.view.Reason = "The system disk of the host is not an LVM volume."
	}
	service.HostSnapshots = snapshots
	return service, fakeAgent, snapshots
}

func TestHostUpdateSnapshotsFirst(t *testing.T) {
	service, fakeAgent, snapshots := withHostSnapshots(t, true)
	run := service.updateHost(context.Background())
	if run.Status != RunSucceeded || run.Snapshot != agent.HostSnapshotName || !strings.Contains(run.Message, "roll back") {
		t.Fatalf("run = %+v", run)
	}
	if snapshots.jobsAtCreate != 0 || len(fakeAgent.jobs) != 1 || fakeAgent.jobs[0].Kind != agent.HostUpgrade {
		t.Fatalf("snapshot after %d jobs, jobs = %v", snapshots.jobsAtCreate, fakeAgent.jobs)
	}
}

func TestHostUpdateWithoutSupportKeepsOldBehaviour(t *testing.T) {
	service, fakeAgent, snapshots := withHostSnapshots(t, false)
	run := service.updateHost(context.Background())
	if run.Status != RunSucceeded || run.Snapshot != "" || len(fakeAgent.jobs) != 1 {
		t.Fatalf("run = %+v, jobs = %v", run, fakeAgent.jobs)
	}
	for _, call := range snapshots.calls {
		if call == "create" {
			t.Fatal("created a snapshot on a host without support")
		}
	}
}

func TestHostUpdateStopsWhenTheSnapshotFails(t *testing.T) {
	service, fakeAgent, snapshots := withHostSnapshots(t, true)
	snapshots.createErr = errors.New("lvcreate: insufficient free space")
	run := service.updateHost(context.Background())
	if run.Status != RunFailed || !strings.Contains(run.Message, "nothing was updated") {
		t.Fatalf("run = %+v", run)
	}
	if len(fakeAgent.jobs) != 0 {
		t.Fatalf("updated without a snapshot: %v", fakeAgent.jobs)
	}
}

// A failed update keeps the snapshot and never rolls back by itself, because
// a rollback restarts the host.
func TestFailedHostUpdateLeavesRollbackToTheUser(t *testing.T) {
	service, fakeAgent, snapshots := withHostSnapshots(t, true)
	fakeAgent.failHost = true
	run := service.updateHost(context.Background())
	if run.Status != RunFailed || !strings.Contains(run.Message, "roll back on the Updates page") {
		t.Fatalf("run = %+v", run)
	}
	for _, call := range snapshots.calls {
		if call == "rollback" || call == "remove" {
			t.Fatalf("calls = %v", snapshots.calls)
		}
	}
}

func TestHostRollbackAndKeep(t *testing.T) {
	service, _, snapshots := withHostSnapshots(t, true)
	if err := service.StartHostRollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, service)
	run := service.state.History[0]
	if run.Kind != RunHostRollback || run.Status != RunRolledBack || !strings.Contains(run.Message, "restarts") {
		t.Fatalf("run = %+v", run)
	}

	release := make(chan struct{})
	service.start(context.Background(), "slow", func(context.Context) { <-release })
	if err := service.KeepHostUpdate(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("keep while busy: %v", err)
	}
	close(release)
	waitIdle(t, service)
	if err := service.KeepHostUpdate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots.calls[len(snapshots.calls)-1] != "remove" {
		t.Fatalf("calls = %v", snapshots.calls)
	}

	service.HostSnapshots = nil
	if err := service.StartHostRollback(context.Background()); !errors.Is(err, ErrNoHostSnapshots) {
		t.Fatalf("rollback without support: %v", err)
	}
}

func TestStatusShowsHostSnapshot(t *testing.T) {
	service, _, snapshots := withHostSnapshots(t, true)
	snapshots.view.Snapshot = &agent.HostSnapshot{Name: agent.HostSnapshotName, UsedPercent: 12}
	view, err := service.Status(context.Background())
	if err != nil || view.HostSnapshot == nil || view.HostSnapshot.Snapshot.UsedPercent != 12 {
		t.Fatalf("view = %+v, %v", view.HostSnapshot, err)
	}
}

func waitIdle(t *testing.T, service *Service) {
	t.Helper()
	for range 400 {
		if !service.Running() {
			return
		}
		waitABit()
	}
	t.Fatal("still busy")
}

type fakeHostReboot struct{ calls int }

func (f *fakeHostReboot) RebootHost(context.Context) error {
	f.calls++
	return nil
}

func TestRebootHost(t *testing.T) {
	service, _, _, _ := newTestService(t)
	if err := service.RebootHost(context.Background()); !errors.Is(err, ErrNoHostReboot) {
		t.Fatalf("without agent: %v", err)
	}
	reboot := &fakeHostReboot{}
	service.HostReboot = reboot
	service.busy = "host"
	if err := service.RebootHost(context.Background()); !errors.Is(err, ErrBusy) || reboot.calls != 0 {
		t.Fatalf("during an update: %v, %d calls", err, reboot.calls)
	}
	service.busy = ""
	if err := service.RebootHost(context.Background()); err != nil || reboot.calls != 1 {
		t.Fatalf("idle: %v, %d calls", err, reboot.calls)
	}
}
