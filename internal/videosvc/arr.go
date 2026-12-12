package videosvc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
)

type arrGuests interface {
	VideoArrGuests(context.Context) (apps.VideoArrTargets, error)
}

type arrAgent interface {
	VideoArr(context.Context, int, agent.VideoArrRequest) (agent.VideoArrState, error)
}

type arrResetGuests interface {
	VideoArrVMID(context.Context) (int, error)
}

type arrRemovalGuests interface {
	VideoArrMediaVMID(context.Context) (int, error)
}

type arrRemovalAgent interface {
	RemoveVideoArr(context.Context, int) error
}

type ArrStatus struct {
	State           string `json:"state"`
	ArtworkMetadata string `json:"artworkMetadata"`
}

const (
	arrConnected    = "connected"
	arrDisconnected = "not_connected"
	arrMissing      = "media_stack_missing"
)

func (s *Service) ArrChangedAfterInstall(vmid int) {
	select {
	case s.arrInstalled <- vmid:
	default:
	}
}

func (s *Service) ArrStatus(ctx context.Context) (ArrStatus, error) {
	s.arrMu.Lock()
	defer s.arrMu.Unlock()
	return s.arrStatus(ctx)
}

func (s *Service) arrStatus(ctx context.Context) (ArrStatus, error) {
	return s.arrCache.get(s.generation.Load(), 50*time.Second, 5*time.Second, func() (ArrStatus, error) {
		return s.setArr(ctx, agent.VideoArrSync, 0)
	})
}

func (s *Service) SetArr(ctx context.Context, connect bool) (ArrStatus, error) {
	s.arrMu.Lock()
	defer s.arrMu.Unlock()
	action := agent.VideoArrDisconnect
	if connect {
		action = agent.VideoArrConnect
	}
	result, err := s.setArr(ctx, action, 0)
	s.arrCache.forget()
	if err == nil {
		s.changed()
	}
	return result, err
}

// VideoRemoved cleans up the Arr entries after the Apps removal succeeds.
func (s *Service) VideoRemoved(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Invalidate older status reads without waiting for a notification request
	// to release the Arr lock.
	s.generation.Add(1)
	guests, hasGuests := s.guest.(arrRemovalGuests)
	host, hasAgent := s.agent.(arrRemovalAgent)
	if !hasGuests || !hasAgent {
		return serviceDown()
	}
	vmid, err := guests.VideoArrMediaVMID(ctx)
	if err != nil || vmid == 0 {
		return err
	}
	return arrError(host.RemoveVideoArr(ctx, vmid))
}

// MediaRemoved clears the old source even if Proxmox still returns the
// removed guest from its Resources cache.
func (s *Service) MediaRemoved(ctx context.Context) error {
	s.arrMu.Lock()
	defer s.arrMu.Unlock()
	defer s.arrCache.forget()
	s.arrResetPending = true
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	guests, ok := s.guest.(arrResetGuests)
	if !ok {
		return serviceDown()
	}
	vmid, err := guests.VideoArrVMID(ctx)
	switch {
	case errors.Is(err, apps.ErrNotInstalled):
		s.arrResetPending = false
		return nil
	case errors.Is(err, apps.ErrNotRunning):
		// The next status check after Video starts will clear the source.
		return nil
	case err != nil:
		return err
	}
	err = s.resetArrSource(ctx, vmid)
	if errors.Is(err, agent.ErrVideoNeedsUpdate) {
		s.arrResetPending = false
		return nil
	}
	return arrError(err)
}

type arrObservation struct {
	vmid       int
	sourceVMID int
}

func arrError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agent.ErrVideoNeedsUpdate):
		return &Error{Status: http.StatusConflict, Code: "video_needs_update", Message: "Update Video in Apps, then choose Connect Sonarr and Radarr."}
	case errors.Is(err, agent.ErrMediaNeedsUpdate):
		return &Error{Status: http.StatusConflict, Code: "media_stack_needs_update", Message: "Update Media Stack in Apps, then choose Connect Sonarr and Radarr."}
	default:
		return &Error{Status: http.StatusBadGateway, Code: "arr_connection_failed", Message: "Could not change the Video notifications. Check that Video and the media stack are running."}
	}
}

func (s *Service) requestArr(ctx context.Context, vmid int, request agent.VideoArrRequest) (agent.VideoArrState, error) {
	host, ok := s.agent.(arrAgent)
	if !ok {
		return agent.VideoArrState{}, serviceDown()
	}
	generation := s.generation.Load()
	request.Refresh = generation != s.arrGeneration
	result, err := host.VideoArr(ctx, vmid, request)
	if err == nil || errors.Is(err, agent.ErrVideoNeedsUpdate) || errors.Is(err, agent.ErrMediaNeedsUpdate) {
		s.arrGeneration = generation
	}
	if err == nil {
		s.arrLast = arrObservation{vmid: vmid, sourceVMID: result.SourceVMID}
	}
	return result, err
}

func (s *Service) resetArrSource(ctx context.Context, vmid int) error {
	result, err := s.requestArr(ctx, vmid, agent.VideoArrRequest{Action: agent.VideoArrSync})
	if err != nil {
		return err
	}
	if result.SourceVMID != 0 {
		return errors.New("the Video agent did not clear the media stack source")
	}
	s.arrResetPending = false
	return nil
}

func (s *Service) setArr(ctx context.Context, action string, installVMID int) (ArrStatus, error) {
	guests, ok := s.guest.(arrGuests)
	if !ok {
		return ArrStatus{}, serviceDown()
	}
	targets, err := guests.VideoArrGuests(ctx)
	if err != nil {
		return ArrStatus{}, err
	}
	if installVMID != 0 && installVMID != targets.VideoVMID {
		return ArrStatus{}, errors.New("the installed Video guest has changed")
	}
	state := ArrStatus{State: arrDisconnected, ArtworkMetadata: "unconfirmed"}
	if targets.MediaVMID == 0 {
		state.State = arrMissing
		if !s.arrResetPending && s.arrLast.vmid == targets.VideoVMID && s.arrLast.sourceVMID == 0 && s.arrGeneration == s.generation.Load() {
			return state, nil
		}
		s.arrResetPending = true
		action = agent.VideoArrSync
	}
	if s.arrResetPending {
		if err := s.resetArrSource(ctx, targets.VideoVMID); err != nil || action == agent.VideoArrSync {
			return state, arrError(err)
		}
	}
	request := agent.VideoArrRequest{
		Action: action, MediaVMID: targets.MediaVMID,
		EnableArtwork: action == agent.VideoArrConnect && installVMID == 0,
	}
	if action != agent.VideoArrDisconnect {
		request.MediaAddress = targets.MediaAddress
	}
	if action == agent.VideoArrConnect && targets.MediaAddress == "" {
		return state, &Error{Status: 409, Code: "media_stack_unavailable", Message: "Start the media stack and check its LAN address."}
	}
	result, err := s.requestArr(ctx, targets.VideoVMID, request)
	if err == nil {
		if result.Connected {
			state.State = arrConnected
		}
		if result.ArtworkMetadata != "" {
			state.ArtworkMetadata = result.ArtworkMetadata
		}
	}
	return state, arrError(err)
}

// Refresh the firewall every minute without an open Video page. Each minute
// costs one shared Proxmox Resources lookup and one interfaces call if the
// media stack is running. Steady state costs zero pct calls. Startup and
// Video lifecycle changes load guest state once. An address change verifies
// it and updates the firewall. Open pages share a 50 second cache.
func (s *Service) watchArr(ctx context.Context) {
	tick := time.NewTimer(0)
	defer tick.Stop()
	var previous ArrStatus
	for {
		var installed int
		select {
		case <-ctx.Done():
			return
		case installed = <-s.arrInstalled:
		case <-tick.C:
		}
		check, cancel := context.WithTimeout(ctx, 42*time.Second)
		s.arrMu.Lock()
		if installed != 0 {
			_, err := s.setArr(check, agent.VideoArrConnect, installed)
			if err != nil {
				s.logger.Warn("Could not connect Sonarr and Radarr after installing Video", "error", err)
			}
			s.arrCache.forget()
		}
		state, err := s.arrStatus(check)
		s.arrMu.Unlock()
		cancel()
		if err == nil && state != previous {
			previous = state
			s.changed()
		}
		tick.Reset(time.Minute)
	}
}
