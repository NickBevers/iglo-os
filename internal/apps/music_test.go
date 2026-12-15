package apps

import (
	"context"
	"errors"
	"testing"

	"github.com/NickBevers/iglo-music/downloader"

	"iglo/internal/agent"
	"iglo/internal/proxmox"
)

type fakeMusicAgent struct {
	fakeAgent
	vmid  int
	batch downloader.Batch
	last  downloader.Action
	reads int
}

func (f *fakeMusicAgent) MusicLibraryToken(_ context.Context, vmid int) (string, error) {
	f.vmid = vmid
	return "test library token", nil
}

func (f *fakeMusicAgent) MusicJobs(context.Context, int) (downloader.View, error) {
	f.reads++
	return downloader.View{}, nil
}

func (f *fakeMusicAgent) SubmitMusic(context.Context, int, downloader.Input) (downloader.Job, error) {
	return downloader.Job{}, nil
}

func (f *fakeMusicAgent) PauseMusic(context.Context, int, bool) error {
	return nil
}

func (f *fakeMusicAgent) SubmitMusicBatch(_ context.Context, vmid int, batch downloader.Batch) ([]downloader.BatchResult, error) {
	f.vmid, f.batch = vmid, batch
	return nil, nil
}

func (f *fakeMusicAgent) ActOnMusic(_ context.Context, vmid int, action downloader.Action) (downloader.ActionResult, error) {
	f.vmid, f.last = vmid, action
	return downloader.ActionResult{}, nil
}

func TestMusicOperationsUseManagedRunningGuest(t *testing.T) {
	fake := &fakeMusicAgent{}
	resources := append(baseResources(),
		proxmox.Resource{Type: "lxc", VMID: 150, Name: "music", Status: "running"},
		proxmox.Resource{Type: "lxc", VMID: 160, Name: "renamed", Tags: "iglo;music", Status: "running"},
	)
	service := New(Options{Agent: fake, Proxmox: &fakeProxmox{resources: resources}})
	ctx := t.Context()
	batch := downloader.Batch{Links: []string{"https://youtu.be/12345678901"}, Video: true}
	for range 2 {
		if _, err := service.MusicJobs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if fake.reads != 1 {
		t.Fatalf("consecutive views read the worker %d times", fake.reads)
	}

	fake.status.State = agent.UpgradeRunning
	if _, err := service.SubmitMusicBatch(ctx, batch); !errors.Is(err, ErrBusy) || fake.vmid != 0 {
		t.Fatal("batch bypassed the upgrade check", err)
	}
	fake.status.State = agent.UpgradeIdle
	if _, err := service.SubmitMusicBatch(ctx, batch); err != nil || fake.vmid != 160 || !fake.batch.Video {
		t.Fatal("batch did not reach the tagged Music guest", err)
	}
	if _, err := service.MusicJobs(ctx); err != nil || fake.reads != 2 {
		t.Fatal("batch did not invalidate the cached queue", err)
	}
	action := downloader.Action{Kind: "clear"}
	if _, err := service.ActOnMusic(ctx, action); err != nil || fake.last != action {
		t.Fatal("action did not reach the tagged Music guest", err)
	}
	fake.vmid = 0
	if token, err := service.MusicLibraryToken(ctx); err != nil || token != "test library token" || fake.vmid != 160 {
		t.Fatal("token request missed the tagged Music guest", err)
	}
	resources[len(resources)-1].Status = "stopped"
	fake.vmid = 0
	if token, err := service.MusicLibraryToken(ctx); !errors.Is(err, ErrNotRunning) || token != "" || fake.vmid != 0 {
		t.Fatal("token request used a stopped guest or a cached token", err)
	}
	if _, err := service.ActOnMusic(ctx, action); !errors.Is(err, ErrNotRunning) {
		t.Fatal("action reached a stopped guest", err)
	}
}
