package apps

import (
	"context"
	"errors"
	"slices"
	"time"

	"iglo/internal/agent"
	"iglo/internal/events"
)

// ErrUpToDate is the answer to Update all when no running app is behind.
var ErrUpToDate = errors.New("every running app is up to date")

// ErrUpdatingAll means an Update all run is going already.
var ErrUpdatingAll = errors.New("the apps are being updated already")

// updateAllWait is how long Update all waits for another operation, like a
// backup or an install, before it gives up on an app.
const updateAllWait = time.Hour

// UpdateAllView is a run of Update all: the app it updates now, the ones that
// wait, and the ones that are done.
type UpdateAllView struct {
	Current string   `json:"current,omitempty"`
	Pending []string `json:"pending"`
	Updated []string `json:"updated"`
	Failed  []string `json:"failed"`
}

// Outdated lists the running apps whose version is not the manager's, in the
// order of the catalog. A stopped app is left out: an update needs it running.
func Outdated(view View) []string {
	ids := []string{}
	for _, app := range view.Apps {
		running := app.Operation != nil && app.Operation.State == agent.UpgradeRunning
		if app.Installed && app.UpdateAvailable && app.Status == "running" && !running {
			ids = append(ids, app.ID)
		}
	}
	return ids
}

// UpdateAll updates every outdated running app, one after the other, in the
// background. Each app gets the same update, snapshot and rollback as its own
// Update button. A failed app doesn't stop the others.
func (s *Service) UpdateAll(ctx context.Context, background context.Context) error {
	view, err := s.Status(ctx)
	if err != nil {
		return err
	}
	ids := Outdated(view)
	if len(ids) == 0 {
		return ErrUpToDate
	}
	if err := s.checkIdle(ctx); err != nil {
		return err
	}

	s.mu.Lock()
	if s.updateAll != nil {
		s.mu.Unlock()
		return ErrUpdatingAll
	}
	s.updateAll = &UpdateAllView{Pending: ids, Updated: []string{}, Failed: []string{}}
	s.mu.Unlock()
	s.Logger.Info("update all started", "apps", ids)
	s.Changed(events.Apps)
	go s.runUpdateAll(background)

	return nil
}

// UpdatingAll is a copy of the running Update all, or nil.
func (s *Service) UpdatingAll() *UpdateAllView {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateAll == nil {
		return nil
	}
	run := *s.updateAll
	run.Pending = slices.Clone(run.Pending)
	run.Updated = slices.Clone(run.Updated)
	run.Failed = slices.Clone(run.Failed)
	return &run
}

func (s *Service) runUpdateAll(ctx context.Context) {
	for {
		s.mu.Lock()
		run := s.updateAll
		if len(run.Pending) == 0 {
			s.updateAll = nil
			s.mu.Unlock()
			s.Logger.Info("update all finished", "updated", run.Updated, "failed", run.Failed)
			s.Changed(events.Apps)
			return
		}
		id := run.Pending[0]
		run.Pending = run.Pending[1:]
		run.Current = id
		s.mu.Unlock()
		s.Changed(events.Apps)

		ok := s.updateOne(ctx, id)

		s.mu.Lock()
		run.Current = ""
		if ok {
			run.Updated = append(run.Updated, id)
		} else {
			run.Failed = append(run.Failed, id)
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			s.mu.Lock()
			s.updateAll = nil
			s.mu.Unlock()
			return
		}
	}
}

// updateOne starts the update of one app and waits until its monitor is done.
// It waits for another operation or a backup to finish first.
func (s *Service) updateOne(ctx context.Context, id string) bool {
	deadline := time.Now().Add(updateAllWait)
	for {
		err := s.Update(ctx, ctx, id)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrBackupRunning) || time.Now().After(deadline) {
			s.Logger.Warn("update all skipped an app", "app", id, "error", err)
			return false
		}
		if !s.sleep(ctx, s.PollInterval) {
			return false
		}
	}

	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	for {
		s.mu.Lock()
		done := s.generation != generation || s.active != id
		failed := s.rollbacks[id] != ""
		s.mu.Unlock()
		if done {
			return !failed
		}
		if !s.sleep(ctx, time.Second) {
			return false
		}
	}
}

func (s *Service) sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
