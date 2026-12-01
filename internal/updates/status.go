package updates

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"iglo/internal/agent"
	"iglo/internal/proxmox"
)

var ErrRunNotFound = errors.New("run not found")

type GuestView struct {
	Target
	Status     string `json:"status"`
	AutoUpdate bool   `json:"autoUpdate"`
	Self       bool   `json:"self"`
}

// NtfyView never has the token, only whether there is one.
type NtfyView struct {
	Configured bool   `json:"configured"`
	Server     string `json:"server"`
	Topic      string `json:"topic"`
	HasToken   bool   `json:"hasToken"`
}

type View struct {
	// Busy describes the running operation. Empty means idle.
	Busy     string     `json:"busy"`
	Schedule Schedule   `json:"schedule"`
	NextRun  *time.Time `json:"nextRun"`
	Ntfy     NtfyView   `json:"ntfy"`
	Host     Target     `json:"host"`
	// HostSnapshot is nil when the agent could not say.
	HostSnapshot *agent.HostSnapshotView `json:"hostSnapshot,omitempty"`
	Guests       []GuestView             `json:"guests"`
	// History has no logs, to keep polling light. Use Run for the log.
	History []Run `json:"history"`
}

func (s *Service) Status(ctx context.Context) (View, error) {
	var (
		resources []proxmox.Resource
		err       error
		snapshot  *agent.HostSnapshotView
		group     sync.WaitGroup
	)
	group.Go(func() { resources, err = s.Proxmox.Resources(ctx) })
	if s.HostSnapshots != nil {
		group.Go(func() {
			view, err := s.HostSnapshots.HostSnapshot(ctx)
			if err != nil {
				// The page still works, only without the snapshot.
				s.Logger.Debug("host snapshot status", "error", err)
				return
			}
			snapshot = &view
		})
	}
	group.Wait()
	if err != nil {
		return View{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	settings := s.state.Settings
	view := View{
		Busy:         s.busy,
		Schedule:     settings.Schedule,
		Ntfy:         NtfyView{Configured: settings.Ntfy.Topic != "", Server: settings.Ntfy.Server, Topic: settings.Ntfy.Topic, HasToken: settings.Ntfy.Token != ""},
		Host:         s.state.Host.withLists(),
		HostSnapshot: snapshot,
		Guests:       []GuestView{},
		History:      make([]Run, 0, len(s.state.History)),
	}
	if settings.Schedule.Enabled {
		next := nextSlot(settings.Schedule, s.Now())
		view.NextRun = &next
	}

	for _, resource := range containers(resources) {
		target := s.state.Guests[resource.VMID].withLists()
		target.VMID, target.Name = resource.VMID, resource.Name

		view.Guests = append(view.Guests, GuestView{
			Target:     target,
			Status:     resource.Status,
			AutoUpdate: resource.VMID != s.SelfVMID && !slices.Contains(settings.Excluded, resource.VMID),
			Self:       resource.VMID == s.SelfVMID,
		})
	}

	for _, run := range s.state.History {
		run.Log = ""
		view.History = append(view.History, run)
	}

	return view, nil
}

// Run returns one history entry with its log.
func (s *Service) Run(id string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, run := range s.state.History {
		if run.ID == id {
			return run, nil
		}
	}

	return Run{}, ErrRunNotFound
}
