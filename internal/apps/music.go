package apps

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NickBevers/iglo-music/downloader"

	"github.com/coder/websocket"

	"iglo/internal/agent"
	"iglo/internal/events"
)

type musicAgent interface {
	MusicJobs(context.Context, int) (downloader.View, error)
	SubmitMusic(context.Context, int, downloader.Input) (downloader.Job, error)
	PauseMusic(context.Context, int, bool) error
}

// A burst of tabs refreshing the same event shares one pct exec.
type musicStatusCache struct {
	mu             sync.Mutex
	generation     atomic.Uint64
	readGeneration uint64
	view           downloader.View
	at             time.Time
}

func (s *Service) MusicLibraryToken(ctx context.Context) (string, error) {
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return "", err
	}
	a, ok := s.Agent.(interface {
		MusicLibraryToken(context.Context, int) (string, error)
	})
	if !ok {
		return "", ErrPlanned
	}
	return a.MusicLibraryToken(ctx, g.VMID)
}

func (s *Service) MusicJobs(ctx context.Context) (downloader.View, error) {
	cache := &s.musicStatus
	cache.mu.Lock()
	defer cache.mu.Unlock()
	version := cache.generation.Load()
	if cache.readGeneration == version && time.Since(cache.at) < time.Second {
		return cache.view, nil
	}
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return downloader.View{}, err
	}
	a, ok := s.Agent.(musicAgent)
	if !ok {
		return downloader.View{}, ErrPlanned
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

func (s *Service) SubmitMusic(ctx context.Context, in downloader.Input) (downloader.Job, error) {
	_, g, err := s.runningApp(ctx, "music", "music")
	if err != nil {
		return downloader.Job{}, err
	}
	if err = s.checkIdle(ctx); err != nil {
		return downloader.Job{}, err
	}
	a, ok := s.Agent.(musicAgent)
	if !ok {
		return downloader.Job{}, ErrPlanned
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

func (s *Service) SubmitMusicBatch(ctx context.Context, batch downloader.Batch) ([]downloader.BatchResult, error) {
	_, guest, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return nil, err
	}
	if err := s.checkIdle(ctx); err != nil {
		return nil, err
	}
	a, ok := s.Agent.(interface {
		SubmitMusicBatch(context.Context, int, downloader.Batch) ([]downloader.BatchResult, error)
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

func (s *Service) ActOnMusic(ctx context.Context, action downloader.Action) (downloader.ActionResult, error) {
	_, guest, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return downloader.ActionResult{}, err
	}
	if action.Kind == "undo" || action.Kind == "retry" {
		if err := s.checkIdle(ctx); err != nil {
			return downloader.ActionResult{}, err
		}
	}
	a, ok := s.Agent.(interface {
		ActOnMusic(context.Context, int, downloader.Action) (downloader.ActionResult, error)
	})
	if !ok {
		return downloader.ActionResult{}, ErrPlanned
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

// SaveMusicAccount gives the Music worker a YouTube account: a cookie export.
func (s *Service) SaveMusicAccount(ctx context.Context, cookies []byte) (agent.MusicAccountResult, error) {
	return s.changeMusicAccount(ctx, cookies)
}

// ForgetMusicAccount removes the YouTube account of the Music worker.
func (s *Service) ForgetMusicAccount(ctx context.Context) (agent.MusicAccountResult, error) {
	return s.changeMusicAccount(ctx, nil)
}

func (s *Service) changeMusicAccount(ctx context.Context, cookies []byte) (agent.MusicAccountResult, error) {
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return agent.MusicAccountResult{}, err
	}
	a, ok := s.Agent.(interface {
		SaveMusicAccount(context.Context, int, []byte) (agent.MusicAccountResult, error)
		ForgetMusicAccount(context.Context, int) (agent.MusicAccountResult, error)
	})
	if !ok {
		return agent.MusicAccountResult{}, ErrPlanned
	}
	var result agent.MusicAccountResult
	if cookies == nil {
		result, err = a.ForgetMusicAccount(ctx, g.VMID)
	} else {
		result, err = a.SaveMusicAccount(ctx, g.VMID, cookies)
	}
	if err == nil {
		s.musicChanged()
	}
	return result, err
}

type musicBrowserAgent interface {
	StartMusicBrowser(context.Context, int) error
	StopMusicBrowser(context.Context, int) error
	SaveMusicBrowser(context.Context, int) (agent.MusicAccountResult, error)
	OpenMusicBrowser(context.Context, int) (*websocket.Conn, error)
}

func (s *Service) musicBrowser(ctx context.Context) (musicBrowserAgent, int, error) {
	_, g, err := s.runningApp(ctx, agent.MusicApp, agent.MusicApp)
	if err != nil {
		return nil, 0, err
	}
	a, ok := s.Agent.(musicBrowserAgent)
	if !ok {
		return nil, 0, ErrPlanned
	}
	return a, g.VMID, nil
}

// StartMusicBrowser opens the sign in browser in the Music container.
func (s *Service) StartMusicBrowser(ctx context.Context) error {
	a, vmid, err := s.musicBrowser(ctx)
	if err != nil {
		return err
	}
	return a.StartMusicBrowser(ctx, vmid)
}

// StopMusicBrowser closes the sign in browser and drops its profile.
func (s *Service) StopMusicBrowser(ctx context.Context) error {
	a, vmid, err := s.musicBrowser(ctx)
	if err != nil {
		return err
	}
	return a.StopMusicBrowser(ctx, vmid)
}

// SaveMusicBrowser makes the sign in of the browser the YouTube account.
func (s *Service) SaveMusicBrowser(ctx context.Context) (agent.MusicAccountResult, error) {
	a, vmid, err := s.musicBrowser(ctx)
	if err != nil {
		return agent.MusicAccountResult{}, err
	}
	result, err := a.SaveMusicBrowser(ctx, vmid)
	if err == nil {
		s.musicChanged()
	}
	return result, err
}

// OpenMusicBrowser connects to the screen of the sign in browser.
func (s *Service) OpenMusicBrowser(ctx context.Context) (*websocket.Conn, error) {
	a, vmid, err := s.musicBrowser(ctx)
	if err != nil {
		return nil, err
	}
	return a.OpenMusicBrowser(ctx, vmid)
}
