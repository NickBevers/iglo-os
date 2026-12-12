package scan

import (
	"context"
	"sync"
	"time"

	"iglo/internal/video/meta"
)

type artworkWorker struct {
	grabber meta.FrameGrabber
	wake    chan struct{}
	quiet   time.Duration

	mu       sync.Mutex
	started  bool
	warm     func(context.Context) error
	streams  int
	idle     chan struct{}
	resumeAt time.Time
	cancel   context.CancelFunc
}

// SetArtworkWarmer registers variant warming after frame generation.
func (s *Scanner) SetArtworkWarmer(warm func(context.Context) error) {
	w := s.artwork
	w.mu.Lock()
	defer w.mu.Unlock()
	w.warm = warm
}

func (s *Scanner) queueArtwork() {
	w := s.artwork
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.grabber == nil && w.warm == nil {
		return
	}
	if !w.started {
		w.started = true
		go s.runArtwork()
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (s *Scanner) runArtwork() {
	lowerArtworkPriority()
	w := s.artwork
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-w.wake:
		}
		for s.ctx.Err() == nil {
			ctx, cancel := w.whenIdle(s.ctx)
			if ctx == nil {
				return
			}
			if w.grabber != nil {
				if err := s.store.GenerateFrames(ctx, w.grabber); err != nil && ctx.Err() == nil {
					s.config.Logger.Warn("Video frame reconciliation failed")
				}
			}
			w.mu.Lock()
			warm := w.warm
			w.mu.Unlock()
			if warm != nil && ctx.Err() == nil {
				if err := warm(ctx); err != nil && ctx.Err() == nil {
					s.config.Logger.Warn("Video artwork warming failed")
				}
			}
			interrupted := ctx.Err() != nil
			w.mu.Lock()
			w.cancel = nil
			w.mu.Unlock()
			cancel()
			if !interrupted {
				break
			}
		}
	}
}

func (f *artworkWorker) whenIdle(ctx context.Context) (context.Context, context.CancelFunc) {
	for {
		f.mu.Lock()
		if f.streams == 0 {
			if wait := time.Until(f.resumeAt); wait > 0 {
				f.mu.Unlock()
				timer := time.NewTimer(wait)
				select {
				case <-timer.C:
					continue
				case <-ctx.Done():
					timer.Stop()
					return nil, nil
				}
			}
			work, cancel := context.WithCancel(ctx)
			f.cancel = cancel
			f.mu.Unlock()
			return work, cancel
		}
		idle := f.idle
		f.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return nil, nil
		}
	}
}

// StreamStarted pauses artwork work until playback has been quiet.
func (s *Scanner) StreamStarted() func() {
	f := s.artwork
	f.mu.Lock()
	if f.streams == 0 {
		f.idle = make(chan struct{})
		if f.cancel != nil {
			f.cancel()
		}
	}
	f.streams++
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.streams--
		if f.streams == 0 {
			f.resumeAt = time.Now().Add(f.quiet)
			close(f.idle)
		}
	}
}
