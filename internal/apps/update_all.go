package apps

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"iglo/internal/agent"
	"iglo/internal/events"
)

// ErrUpToDate is the answer to Update all when no running app is behind.
var ErrUpToDate = errors.New("every running app is up to date")

// ErrUpdatingAll means an Update all run is going already.
var ErrUpdatingAll = errors.New("the apps are being updated already")

// updateAllWait is how long Update all waits for another operation, like a
// backup or an install, to let an app start. updateAllLimit is how long it
// waits for one app's update and rollback to end. After either, it moves on.
const (
	updateAllWait  = time.Hour
	updateAllLimit = 2 * time.Hour
)

// UpdateAllView is a run of Update all: the app it updates now, the ones that
// wait, and the ones that are done. Waiting is set while the current app waits
// for another operation or a backup to end.
type UpdateAllView struct {
	Current string   `json:"current,omitempty"`
	Waiting bool     `json:"waiting,omitempty"`
	Pending []string `json:"pending"`
	Updated []string `json:"updated"`
	Failed  []string `json:"failed"`
}

type updateResult struct {
	ok bool
	at time.Time
}

var releasePattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// older reports whether version is an older release than manager. A version
// that isn't a plain release, like a development build, counts as older when
// it differs, the same as the Update button.
func older(version, manager string) bool {
	a, b := releasePattern.FindStringSubmatch(version), releasePattern.FindStringSubmatch(manager)
	if a == nil || b == nil {
		return version != manager
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// outdated lists the running apps with an older version than the manager's,
// in the order of the catalog. A stopped app is left out: an update needs it
// running. An app with a newer version is left out too, so Update all never
// moves apps back after an older manager was deployed.
func (s *Service) outdated(view View) []string {
	ids := []string{}
	for _, app := range view.Apps {
		running := app.Operation != nil && app.Operation.State == agent.UpgradeRunning
		if app.Installed && app.UpdateAvailable && app.Status == "running" && !running && older(app.Version, s.Version) {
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
	if len(view.Outdated) == 0 {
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
	s.updateAll = &UpdateAllView{Pending: view.Outdated, Updated: []string{}, Failed: []string{}}
	s.mu.Unlock()
	s.Logger.Info("update all started", "apps", view.Outdated)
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

// updateFinished records the outcome of an app's update, after its rollback.
func (s *Service) updateFinished(id string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateResults == nil {
		s.updateResults = map[string]updateResult{}
	}
	s.updateResults[id] = updateResult{ok: ok, at: time.Now()}
}

func (s *Service) runUpdateAll(ctx context.Context) {
	s.mu.Lock()
	run := s.updateAll
	s.mu.Unlock()
	for {
		s.mu.Lock()
		if len(run.Pending) == 0 || ctx.Err() != nil {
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

		// The next turn ends the run in the same lock, so no view shows a
		// finished run without its end.
		s.mu.Lock()
		run.Current, run.Waiting = "", false
		if ok {
			run.Updated = append(run.Updated, id)
		} else {
			run.Failed = append(run.Failed, id)
		}
		s.mu.Unlock()
	}
}

// updateOne updates one app and waits for its outcome, rollback included. An
// app that was updated in the meantime counts as updated and runs nothing.
func (s *Service) updateOne(ctx context.Context, id string) bool {
	name := id
	if index := slices.IndexFunc(Catalog, func(app App) bool { return app.ID == id }); index >= 0 {
		name = Catalog[index].Name
	}
	skip := func(err error) bool {
		s.Logger.Warn("update all skipped an app", "app", id, "error", err)
		s.Notify(ctx, fmt.Sprintf("⚠️ Update all skipped %s: %v.", name, err))
		return false
	}

	deadline := time.Now().Add(updateAllWait)
	for {
		view, err := s.Status(ctx)
		if err == nil && !slices.Contains(view.Outdated, id) {
			if running := slices.ContainsFunc(view.Apps, func(app AppView) bool {
				return app.ID == id && app.Operation != nil && app.Operation.State == agent.UpgradeRunning
			}); !running {
				return true
			}
		}
		started := time.Now()
		err = s.Update(ctx, ctx, id)
		if err == nil {
			return s.awaitUpdate(ctx, id, started, skip)
		}
		if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrBackupRunning) {
			return skip(err)
		}
		if time.Now().After(deadline) {
			return skip(errors.New("another operation ran for over an hour"))
		}
		s.setWaiting(true)
		if !s.sleep(ctx, s.PollInterval) {
			return false
		}
	}
}

func (s *Service) awaitUpdate(ctx context.Context, id string, started time.Time, skip func(error) bool) bool {
	s.setWaiting(false)
	deadline := time.Now().Add(updateAllLimit)
	for {
		s.mu.Lock()
		result, ok := s.updateResults[id]
		s.mu.Unlock()
		if ok && !result.at.Before(started) {
			return result.ok
		}
		if time.Now().After(deadline) {
			return skip(errors.New("its update did not end within two hours"))
		}
		if !s.sleep(ctx, min(s.PollInterval, time.Second)) {
			return false
		}
	}
}

func (s *Service) setWaiting(waiting bool) {
	s.mu.Lock()
	changed := s.updateAll != nil && s.updateAll.Waiting != waiting
	if changed {
		s.updateAll.Waiting = waiting
	}
	s.mu.Unlock()
	if changed {
		s.Changed(events.Apps)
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
