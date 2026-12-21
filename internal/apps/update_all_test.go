package apps

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"iglo/internal/agent"
	"iglo/internal/proxmox"
)

func outdatedResources() []proxmox.Resource {
	return append(baseResources()[:2],
		proxmox.Resource{Type: "lxc", Node: "pve", VMID: 140, Name: "video", Status: "running", Tags: "iglo;video"},
		proxmox.Resource{Type: "lxc", Node: "pve", VMID: 130, Name: "media", Status: "running", Tags: "iglo;media"},
		proxmox.Resource{Type: "lxc", Node: "pve", VMID: 150, Name: "music", Status: "stopped", Tags: "iglo;music"})
}

// waitFor polls until check is true, or fails the test after five seconds.
func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("waited for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Update all updates the outdated running apps one after the other. A
// failed update doesn't stop the next one, and a stopped app is left out.
func TestUpdateAllRunsOneAfterTheOther(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAgent{}
	pve := &fakeProxmox{resources: outdatedResources(), description: "Iglo-OS app\niglo-version: v0.1.0\n"}
	service := New(Options{Agent: fake, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})

	view, err := service.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := view.Outdated
	if len(ids) != 2 || !slices.Contains(ids, "media") || !slices.Contains(ids, "video") {
		t.Fatalf("outdated = %v", ids)
	}
	if err := service.UpdateAll(ctx, ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.UpdateAll(ctx, ctx); !errors.Is(err, ErrUpdatingAll) && !errors.Is(err, ErrBusy) {
		t.Fatalf("second update all: %v", err)
	}
	actions := func() []string {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return slices.Clone(fake.actions)
	}

	waitFor(t, "the first update", func() bool { return len(actions()) == 1 })
	first := actions()[0]
	if run := service.UpdatingAll(); run == nil || len(run.Pending) != 1 || run.Current == "" {
		t.Fatalf("run = %+v", run)
	}
	// The second app waits while the first one runs.
	time.Sleep(50 * time.Millisecond)
	if len(actions()) != 1 {
		t.Fatalf("actions while the first runs = %v", actions())
	}
	fake.set(agent.AppInstallStatus{App: service.UpdatingAll().Current, Action: agent.ActionUpdate, State: agent.UpgradeFailed, Message: "exit code 1"})

	waitFor(t, "the second update", func() bool { return len(actions()) == 2 })
	if actions()[1] == first {
		t.Fatalf("actions = %v", actions())
	}
	second := service.UpdatingAll().Current
	fake.set(agent.AppInstallStatus{App: second, Action: agent.ActionUpdate, State: agent.UpgradeSucceeded})

	waitFor(t, "the end of the run", func() bool { return service.UpdatingAll() == nil })
	if len(actions()) != 2 {
		t.Fatalf("actions = %v", actions())
	}
}

func TestUpdateAllWithNothingToUpdate(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAgent{}
	pve := &fakeProxmox{resources: outdatedResources(), description: "Iglo-OS app\niglo-version: v0.2.0\n"}
	service := New(Options{Agent: fake, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})
	if err := service.UpdateAll(ctx, ctx); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("update all: %v", err)
	}
	if view, _ := service.Status(ctx); view.UpdatingAll != nil || len(fake.actions) != 0 {
		t.Fatalf("run = %+v, actions = %v", view.UpdatingAll, fake.actions)
	}
}

// The Updated and Failed lists say what happened to each app.
func TestUpdateAllRecordsResults(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAgent{}
	pve := &fakeProxmox{resources: outdatedResources()[:3], description: "Iglo-OS app\niglo-version: v0.1.0\n"}
	service := New(Options{Agent: fake, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})
	if err := service.UpdateAll(ctx, ctx); err != nil {
		t.Fatal(err)
	}
	// The run names video before it takes the snapshot and asks the agent.
	// Wait for the agent, or its running state overwrites the failure below.
	waitFor(t, "the agent", func() bool { s, _ := fake.AppInstallStatus(ctx); return s.App == "video" })
	fake.set(agent.AppInstallStatus{App: "video", Action: agent.ActionUpdate, State: agent.UpgradeFailed, Message: "exit code 1"})
	waitFor(t, "the end", func() bool { return service.UpdatingAll() == nil })
	view, _ := service.Status(ctx)
	if video := appByID(t, view, "video"); video.Rollback == "" {
		t.Fatalf("video = %+v", video)
	}
}

// A run records a failed app as failed, also while the next one already
// waits in the list.
func TestUpdateAllListsTheFailedApp(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAgent{}
	pve := &fakeProxmox{resources: outdatedResources(), description: "Iglo-OS app\niglo-version: v0.1.0\n"}
	service := New(Options{Agent: fake, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})
	if err := service.UpdateAll(ctx, ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first update", func() bool {
		run := service.UpdatingAll()
		return run != nil && run.Current != "" && len(run.Pending) == 1
	})
	first := service.UpdatingAll().Current
	waitFor(t, "the agent", func() bool { s, _ := fake.AppInstallStatus(ctx); return s.App == first })
	fake.set(agent.AppInstallStatus{App: first, Action: agent.ActionUpdate, State: agent.UpgradeFailed, Message: "exit code 1"})
	waitFor(t, "the second update", func() bool { run := service.UpdatingAll(); return run != nil && len(run.Failed) == 1 })
	if run := service.UpdatingAll(); run.Failed[0] != first || len(run.Updated) != 0 {
		t.Fatalf("run = %+v", run)
	}
}

// An app that got its update in the meantime, from its own button, is not
// updated a second time.
func TestUpdateAllSkipsAnAppUpdatedInTheMeantime(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAgent{}
	pve := &fakeProxmox{resources: outdatedResources(), description: "Iglo-OS app\niglo-version: v0.1.0\n"}
	service := New(Options{Agent: fake, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})
	if err := service.UpdateAll(ctx, ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first update", func() bool { s, _ := fake.AppInstallStatus(ctx); return s.State == agent.UpgradeRunning })
	// The first update brings every container to the new version, as if
	// the second one was updated by hand meanwhile.
	pve.mu.Lock()
	pve.description = "Iglo-OS app\niglo-version: v0.2.0\n"
	pve.mu.Unlock()
	service.descriptions.forget()
	status, _ := fake.AppInstallStatus(ctx)
	fake.set(agent.AppInstallStatus{App: status.App, Action: agent.ActionUpdate, State: agent.UpgradeSucceeded})
	waitFor(t, "the end of the run", func() bool { return service.UpdatingAll() == nil })
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.actions) != 1 {
		t.Fatalf("actions = %v", fake.actions)
	}
}

func TestOlderComparesReleases(t *testing.T) {
	for _, test := range []struct {
		version, manager string
		want             bool
	}{
		{"v0.1.39", "v0.1.40", true},
		{"v0.1.9", "v0.1.10", true},
		{"v0.2.0", "v0.1.40", false},
		{"v0.1.40", "v0.1.40", false},
		{"v0.7.1", "dev", true},
		{"v0.1.40-3-gabc", "v0.1.40", true},
	} {
		if got := older(test.version, test.manager); got != test.want {
			t.Errorf("older(%q, %q) = %v", test.version, test.manager, got)
		}
	}
}

// After an older manager was deployed, Update all offers nothing, so it never
// moves apps back.
func TestUpdateAllNeverDowngrades(t *testing.T) {
	ctx := context.Background()
	pve := &fakeProxmox{resources: outdatedResources(), description: "Iglo-OS app\niglo-version: v0.3.0\n"}
	service := New(Options{Agent: &fakeAgent{}, Proxmox: pve, SelfVMID: 100, PollInterval: 10 * time.Millisecond, Version: "v0.2.0"})
	if err := service.UpdateAll(ctx, ctx); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("update all: %v", err)
	}
}
