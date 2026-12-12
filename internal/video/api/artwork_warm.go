package api

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	"iglo/internal/video/store"
)

var artworkWidths = [...]string{"160", "320", "640", "1280"}

var errArtworkCacheFull = errors.New("artwork cache has no room for warming")

// prioritizeArtwork gives requests priority over background decoding.
func (s *Server) prioritizeArtwork() func() {
	s.artworkMu.Lock()
	s.artworkForeground++
	if s.cancelArtworkWarm != nil {
		s.cancelArtworkWarm()
	}
	s.artworkMu.Unlock()
	return func() {
		s.artworkMu.Lock()
		defer s.artworkMu.Unlock()
		s.artworkForeground--
	}
}

func (s *Server) tryWarmArtwork(ctx context.Context) (context.Context, func()) {
	s.artworkMu.Lock()
	defer s.artworkMu.Unlock()
	if s.artworkForeground != 0 || s.cancelArtworkWarm != nil {
		return nil, nil
	}
	select {
	case s.artworkSlots <- struct{}{}:
		work, cancel := context.WithCancel(ctx)
		s.cancelArtworkWarm = cancel
		return work, func() {
			s.artworkMu.Lock()
			defer s.artworkMu.Unlock()
			s.cancelArtworkWarm = nil
			cancel()
			<-s.artworkSlots
		}
	default:
		return nil, nil
	}
}

func (s *Server) warmArtwork(ctx context.Context) error {
	decoded := map[string]bool{}
	after := ""
	for ctx.Err() == nil && s.artworkCache.hasRoom() {
		jobs, next, err := s.store.ArtworkJobs(ctx, after)
		if err != nil || next == "" {
			return err
		}
		for _, job := range jobs {
			if ctx.Err() != nil || !s.artworkCache.hasRoom() || !s.warmArtworkSource(ctx, job, decoded) {
				return ctx.Err()
			}
		}
		after = next
	}
	return ctx.Err()
}

func (s *Server) missingArtworkWidths(revision string) []string {
	var widths []string
	for _, width := range artworkWidths {
		if !s.artworkCache.has(artworkKey(revision, width)) {
			widths = append(widths, width)
		}
	}
	return widths
}

func (s *Server) warmArtworkSource(ctx context.Context, job store.ArtworkJob, decoded map[string]bool) bool {
	if decoded[job.Content] || len(s.missingArtworkWidths(job.Content)) == 0 {
		return true
	}
	scope := store.Scope{LibraryIDs: []string{job.LibraryID}}
	file, revisions, err := s.store.OpenArtwork(ctx, scope, job.ItemID, job.Kind)
	if err != nil {
		return true
	}
	defer file.Close()
	widths := s.missingArtworkWidths(revisions.Content)
	if decoded[revisions.Content] || len(widths) == 0 {
		return true
	}
	decoded[revisions.Content] = true
	for _, width := range widths {
		err := s.warmArtworkWidth(ctx, file, revisions.Content, width)
		if ctx.Err() != nil || errors.Is(err, errArtworkCacheFull) {
			return false
		}
		if err != nil {
			break
		}
	}
	return true
}

func (s *Server) warmArtworkWidth(ctx context.Context, file *os.File, revision, width string) error {
	key := artworkKey(revision, width)
	pixels, _ := strconv.Atoi(width)
	for ctx.Err() == nil && !s.artworkCache.has(key) {
		work, release := s.tryWarmArtwork(ctx)
		if work == nil {
			select {
			case <-time.After(100 * time.Millisecond):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if s.artworkCache.has(key) {
			release()
			return nil
		}
		_, err := file.Seek(0, io.SeekStart)
		var data []byte
		if err == nil {
			data, err = encodeArtworkVariant(work, file, pixels)
		}
		interrupted := work.Err() != nil
		release()
		if interrupted {
			continue
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.artworkCache.write(key, data, false) {
			return errArtworkCacheFull
		}
		return nil
	}
	return ctx.Err()
}
