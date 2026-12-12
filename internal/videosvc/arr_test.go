package videosvc

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
)

type fakeArrGuest struct {
	targets apps.VideoArrTargets
	err     error
}

func (g *fakeArrGuest) VideoArrGuests(context.Context) (apps.VideoArrTargets, error) {
	return g.targets, g.err
}

func (g *fakeArrGuest) VideoArrVMID(context.Context) (int, error) {
	return g.targets.VideoVMID, g.err
}

func (g *fakeArrGuest) VideoArrMediaVMID(context.Context) (int, error) {
	return g.targets.MediaVMID, g.err
}

type fakeArrAgent struct {
	requests   []agent.VideoArrRequest
	removals   []int
	response   agent.VideoArrState
	err        error
	syncSource bool
	remove     func(context.Context) error
}

func (a *fakeArrAgent) VideoArr(_ context.Context, _ int, request agent.VideoArrRequest) (agent.VideoArrState, error) {
	a.requests = append(a.requests, request)
	if a.syncSource && a.err == nil && request.Action == agent.VideoArrSync {
		if request.MediaVMID != a.response.SourceVMID {
			a.response.SourceVMID = 0
		}
		a.response.Connected = a.response.SourceVMID != 0 && request.MediaAddress != ""
	}
	return a.response, a.err
}

func (a *fakeArrAgent) RemoveVideoArr(ctx context.Context, vmid int) error {
	a.removals = append(a.removals, vmid)
	if a.remove != nil {
		return a.remove(ctx)
	}
	return a.err
}

type arrTestGuest struct {
	Guest
	*fakeArrGuest
}

type arrTestAgent struct {
	Agent
	*fakeArrAgent
}

func TestArrSyncPreservesStateOnLookupFailure(t *testing.T) {
	guest := &fakeArrGuest{targets: apps.VideoArrTargets{VideoVMID: 220, MediaVMID: 130, MediaAddress: "192.168.1.150"}}
	host := &fakeArrAgent{response: agent.VideoArrState{Connected: true, SourceVMID: 130}}
	s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}
	sync := func() (ArrStatus, error) {
		s.arrCache.forget()
		return s.ArrStatus(t.Context())
	}
	if state, err := sync(); err != nil || state.State != arrConnected {
		t.Fatalf("initial status: %+v, %v", state, err)
	}
	failure := errors.New("Proxmox lookup failed")
	for _, partial := range []apps.VideoArrTargets{{VideoVMID: 220}, {VideoVMID: 220, MediaVMID: 130}, {}} {
		guest.targets, guest.err = partial, failure
		if _, err := sync(); !errors.Is(err, failure) || len(host.requests) != 1 || s.arrLast.sourceVMID != 130 {
			t.Fatalf("lookup failure changed the connection: err %v, calls %d, last %+v", err, len(host.requests), s.arrLast)
		}
	}
	guest.targets, guest.err = apps.VideoArrTargets{VideoVMID: 220}, nil
	host.response = agent.VideoArrState{}
	for range 3 {
		if state, err := sync(); err != nil || state.State != arrMissing {
			t.Fatalf("missing media stack status: %+v, %v", state, err)
		}
	}
	if len(host.requests) != 2 || host.requests[1].MediaVMID != 0 {
		t.Fatalf("expected just one firewall close after the media stack disappeared: %+v", host.requests)
	}
}

func TestArrUpgradeMessages(t *testing.T) {
	guest := &fakeArrGuest{targets: apps.VideoArrTargets{VideoVMID: 220, MediaVMID: 130, MediaAddress: "192.168.1.150"}}
	host := &fakeArrAgent{}
	s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}
	for _, example := range []struct {
		cause error
		code  string
	}{
		{agent.ErrVideoNeedsUpdate, "video_needs_update"},
		{agent.ErrMediaNeedsUpdate, "media_stack_needs_update"},
	} {
		host.err = example.cause
		_, err := s.SetArr(t.Context(), true)
		var failure *Error
		if !errors.As(err, &failure) || failure.Status != http.StatusConflict || failure.Code != example.code {
			t.Fatalf("missing upgrade message for %s: %v", example.code, err)
		}
	}
}

func TestVideoRemovedCleansUpArr(t *testing.T) {
	guest := &fakeArrGuest{targets: apps.VideoArrTargets{MediaVMID: 130}}
	host := &fakeArrAgent{}
	s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}
	if err := s.VideoRemoved(t.Context()); err != nil || len(host.removals) != 1 || host.removals[0] != 130 {
		t.Fatalf("Video removal did not disconnect Arr: %v, %v", host.removals, err)
	}
	guest.targets.MediaVMID = 0
	if err := s.VideoRemoved(t.Context()); err != nil || len(host.removals) != 1 {
		t.Fatalf("Video removal called an absent media stack: %v, %v", host.removals, err)
	}
}

func TestArrReinstallWithSameVMID(t *testing.T) {
	for _, path := range []string{"status polling", "media removal hook", "Video stopped at removal"} {
		t.Run(path, func(t *testing.T) {
			running := apps.VideoArrTargets{VideoVMID: 220, MediaVMID: 130, MediaAddress: "192.168.1.150"}
			guest := &fakeArrGuest{targets: running}
			host := &fakeArrAgent{response: agent.VideoArrState{Connected: true, SourceVMID: 130}, syncSource: true}
			s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}
			check := func(want string) {
				t.Helper()
				s.arrCache.forget()
				state, err := s.ArrStatus(t.Context())
				if err != nil || state.State != want {
					t.Fatalf("status: %+v, %v, want %s", state, err, want)
				}
			}
			check(arrConnected)
			guest.targets.MediaAddress = ""
			check(arrDisconnected)
			if host.response.SourceVMID != 130 {
				t.Fatal("stopping the guest unexpectedly cleared its source")
			}
			switch path {
			case "status polling":
				guest.targets.MediaVMID = 0
				check(arrMissing)
				calls := len(host.requests)
				check(arrMissing)
				if len(host.requests) != calls {
					t.Fatal("status polled the agent after it had cleared the source")
				}
			case "media removal hook":
				// Proxmox can still return the removed media guest from cache.
				if err := s.MediaRemoved(t.Context()); err != nil || host.response.SourceVMID != 0 {
					t.Fatalf("the removal hook kept the old source: %v", err)
				}
			case "Video stopped at removal":
				guest.err = apps.ErrNotRunning
				if err := s.MediaRemoved(t.Context()); err != nil || host.response.SourceVMID != 130 {
					t.Fatalf("unexpected reset while Video was stopped: %v", err)
				}
				guest.err = nil
			}
			guest.targets = running
			check(arrDisconnected)
			if host.response.SourceVMID != 0 {
				t.Fatal("the reinstalled media guest inherited the old source")
			}
		})
	}
}

func TestVideoRemovedHasDeadlineAndDoesNotWaitForArrLock(t *testing.T) {
	guest := &fakeArrGuest{targets: apps.VideoArrTargets{MediaVMID: 130}}
	host := &fakeArrAgent{remove: func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 20*time.Second {
			return errors.New("removal cleanup needs a deadline of at most 20 seconds")
		}
		return nil
	}}
	s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}
	s.arrMu.Lock()
	defer s.arrMu.Unlock()
	done := make(chan error, 1)
	go func() { done <- s.VideoRemoved(t.Context()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Video removal waited for the Arr lock")
	}
}

func TestArrArtworkRequiresExplicitConnect(t *testing.T) {
	guest := &fakeArrGuest{targets: apps.VideoArrTargets{VideoVMID: 220, MediaVMID: 130, MediaAddress: "192.168.1.150"}}
	host := &fakeArrAgent{response: agent.VideoArrState{Connected: true, SourceVMID: 130}}
	s := &Service{guest: arrTestGuest{fakeArrGuest: guest}, agent: arrTestAgent{fakeArrAgent: host}}

	state, err := s.setArr(t.Context(), agent.VideoArrConnect, 220)
	if err != nil || state.State != arrConnected || state.ArtworkMetadata != "unconfirmed" || host.requests[0].EnableArtwork {
		t.Fatalf("automatic connection requested artwork: %+v, %v, %+v", state, err, host.requests)
	}
	host.response.ArtworkMetadata = agent.VideoArrArtworkOn
	state, err = s.setArr(t.Context(), agent.VideoArrConnect, 0)
	if err != nil || state.State != arrConnected || state.ArtworkMetadata != agent.VideoArrArtworkOn || !host.requests[1].EnableArtwork {
		t.Fatalf("explicit connection did not request artwork: %+v, %v, %+v", state, err, host.requests)
	}
}
