package apps

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"iglo/internal/agent"
	"iglo/internal/events"
	"iglo/internal/music"
)

type musicAgent interface {
	MusicJobs(context.Context, int) (music.View, error)
	SubmitMusic(context.Context, int, music.Input) (music.Job, error)
	PauseMusic(context.Context, int, bool) error
}

// A burst of tabs refreshing the same event shares one pct exec.
type musicStatusCache struct {
	mu             sync.Mutex
	generation     atomic.Uint64
	readGeneration uint64
	view           music.View
	at             time.Time
}

func (s *Service) MusicJobs(ctx context.Context) (music.View, error) {
	cache := &s.musicStatus
	cache.mu.Lock()
	defer cache.mu.Unlock()
	version := cache.generation.Load()
	if cache.readGeneration == version && time.Since(cache.at) < time.Second {
		return cache.view, nil
	}
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return music.View{}, err
	}
	a, ok := s.Agent.(musicAgent)
	if !ok {
		return music.View{}, ErrPlanned
	}
	view, err := a.MusicJobs(ctx, g.VMID)
	if err == nil {
		cache.view, cache.at, cache.readGeneration = view, time.Now(), version
	}
	return view, err
}

func (s *Service) musicChanged() {
	s.musicStatus.generation.Add(1)
	s.Changed(events.Music)
}

func (s *Service) SubmitMusic(ctx context.Context, in music.Input) (music.Job, error) {
	_, g, err := s.runningApp(ctx, "music", "music")
	if err != nil {
		return music.Job{}, err
	}
	if err = s.checkIdle(ctx); err != nil {
		return music.Job{}, err
	}
	a, ok := s.Agent.(musicAgent)
	if !ok {
		return music.Job{}, ErrPlanned
	}
	job, err := a.SubmitMusic(ctx, g.VMID, in)
	if err == nil {
		s.musicChanged()
	}
	return job, err
}
func (s *Service) PauseMusic(ctx context.Context, paused bool) error {
	_, g, err := s.runningApp(ctx, "music", "music")
	if err != nil {
		return err
	}
	a, ok := s.Agent.(musicAgent)
	if !ok {
		return ErrPlanned
	}
	if err := a.PauseMusic(ctx, g.VMID, paused); err != nil {
		return err
	}
	s.musicChanged()
	return nil
}

func (s *Service) ApproveMusic(ctx context.Context, id string) error {
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return err
	}
	a, ok := s.Agent.(interface {
		ApproveMusic(context.Context, int, string) error
	})
	if !ok {
		return ErrPlanned
	}
	if err := a.ApproveMusic(ctx, g.VMID, id); err != nil {
		return err
	}
	s.musicChanged()
	return nil
}

func (s *Service) SubmitMusicBatch(ctx context.Context, batch music.Batch) ([]music.BatchResult, error) {
	_, guest, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return nil, err
	}
	if err := s.checkIdle(ctx); err != nil {
		return nil, err
	}
	a, ok := s.Agent.(interface {
		SubmitMusicBatch(context.Context, int, music.Batch) ([]music.BatchResult, error)
	})
	if !ok {
		return nil, ErrPlanned
	}
	results, err := a.SubmitMusicBatch(ctx, guest.VMID, batch)
	if err == nil {
		s.musicChanged()
	}
	return results, err
}

func (s *Service) ActOnMusic(ctx context.Context, action music.Action) (music.ActionResult, error) {
	_, guest, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return music.ActionResult{}, err
	}
	if action.Kind == "undo" || action.Kind == "retry" {
		if err := s.checkIdle(ctx); err != nil {
			return music.ActionResult{}, err
		}
	}
	a, ok := s.Agent.(interface {
		ActOnMusic(context.Context, int, music.Action) (music.ActionResult, error)
	})
	if !ok {
		return music.ActionResult{}, ErrPlanned
	}
	result, err := a.ActOnMusic(ctx, guest.VMID, action)
	if err == nil && result.Error == "" {
		s.musicChanged()
	}
	return result, err
}

// musicEventsAgent follows the job events of the Music worker.
type musicEventsAgent interface {
	MusicEvents(ctx context.Context, vmid int, onEvent func(topic string)) error
}

// musicLookAgain is how often WatchMusic checks whether the Music container runs.
const musicLookAgain = 30 * time.Second

// WatchMusic follows the job events of the Music worker while its container
// runs, and tells the open pages when the queue changed.
func (s *Service) WatchMusic(ctx context.Context) {
	a, ok := s.Agent.(musicEventsAgent)
	if !ok {
		return
	}
	follow := newFollower(a.MusicEvents)
	defer follow.stop()
	for {
		lookCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, guest, err := s.managedGuest(lookCtx, agent.MusicApp)
		cancel()
		follow.keep(ctx, guest.VMID, err == nil && guest.Status == "running")
		timeout := time.After(musicLookAgain)
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-follow.events:
				s.musicChanged()
			case <-timeout:
				break wait
			}
		}
	}
}
