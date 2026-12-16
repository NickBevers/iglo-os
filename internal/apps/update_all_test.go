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

// waitFor polls until check is true, or fails the test after two seconds.
func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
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
	ids := Outdated(view)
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
	waitFor(t, "the update", func() bool { return service.UpdatingAll().Current == "video" })
	fake.set(agent.AppInstallStatus{App: "video", Action: agent.ActionUpdate, State: agent.UpgradeFailed, Message: "exit code 1"})
	waitFor(t, "the end", func() bool { return service.UpdatingAll() == nil })
	view, _ := service.Status(ctx)
	if video := appByID(t, view, "video"); video.Rollback == "" {
		t.Fatalf("video = %+v", video)
	}
}
