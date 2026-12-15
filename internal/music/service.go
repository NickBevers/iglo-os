// Package music provides one durable download worker. It has no network-facing
// listener: the host agent reaches its loopback API through pct exec.
package music

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NickBevers/iglo-remote/worker"
)

const maxFile = 512 << 20

type Input struct {
	URL   string `json:"url"`
	Video bool   `json:"video"`
}
type Job struct {
	ID string `json:"id"`
	Input
	State            string    `json:"state"`
	Error            string    `json:"error,omitempty"`
	CanRunWithoutVPN bool      `json:"canRunWithoutVPN,omitempty"`
	VPNTries         int       `json:"vpnTries,omitempty"`
	WithoutVPN       bool      `json:"withoutVPN,omitempty"`
	File             string    `json:"file,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	FinishedAt       time.Time `json:"finishedAt,omitzero"`
	*Metadata
	Progress   *Progress `json:"progress,omitempty"`
	Committing bool      `json:"committing,omitempty"`
}
type View struct {
	StorageReady bool   `json:"storageReady"`
	Paused       bool   `json:"paused"`
	VPNStatus    string `json:"vpnStatus"`
	Admitted     bool   `json:"admitted"`
	Jobs         []Job  `json:"jobs"`
	Sample       bool   `json:"sample,omitempty"`
}

func (v View) NeedsVPN() bool {
	return slices.ContainsFunc(v.Jobs, func(j Job) bool {
		return j.State == "queued" || j.State == "running" || j.State == "vpn"
	})
}

const maxProxyAttempts = 3

type disk struct {
	Paused bool  `json:"paused"`
	Jobs   []Job `json:"jobs"`
}
type Service struct {
	Dir, Library  string
	Execute       func(context.Context, Input, string, string) error
	VPN           func() (string, error)
	MountOK       func() bool
	mu            sync.Mutex
	state         disk
	wake          chan struct{}
	vpnCheckAfter time.Time
	running       *runningJob
	undo          map[string]undoJob
	// watchers are the open event streams. Each hears when the queue changes.
	watchMu  sync.Mutex
	watchers map[chan struct{}]struct{}
}

func New(dir, library string) (*Service, error) {
	s := &Service{Dir: dir, Library: library, Execute: download, VPN: vpnProxy, wake: make(chan struct{}, 1)}
	s.MountOK = func() bool {
		out, err := exec.Command("findmnt", "--mountpoint", library, "--noheadings", "--output", "FSTYPE").Output()
		return err == nil && strings.TrimSpace(string(out)) == "cifs"
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "queue.json"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(data) > 0 {
		if err = json.Unmarshal(data, &s.state); err != nil {
			return nil, err
		}
	}
	if s.state.Jobs == nil {
		s.state.Jobs = []Job{}
	}
	// Staging is disposable; interrupted jobs require explicit resubmission.
	if err := os.RemoveAll(filepath.Join(dir, "staging")); err != nil {
		return nil, err
	}
	changed := len(data) == 0
	for n := range s.state.Jobs {
		if s.state.Jobs[n].State == "running" || (s.state.Jobs[n].State == "queued" && s.state.Jobs[n].WithoutVPN) {
			s.state.Jobs[n].State = "failed"
			s.state.Jobs[n].Error = "Worker restarted before the job finished"
			s.state.Jobs[n].FinishedAt = time.Now()
			changed = true
		}
	}
	if changed {
		if err = s.save(); err != nil {
			return nil, err
		}
	}
	return s, nil
}
func (s *Service) save() error {
	if err := worker.Save(s.Dir, s.state); err != nil {
		return err
	}
	s.notify()
	return nil
}

// notify tells the open event streams that the queue changed. It never blocks.
func (s *Service) notify() {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	for watcher := range s.watchers {
		select {
		case watcher <- struct{}{}:
		default:
		}
	}
}

// Watch returns a channel that hears when the queue changes, and a function that ends it.
func (s *Service) Watch() (<-chan struct{}, func()) {
	watcher := make(chan struct{}, 1)
	s.watchMu.Lock()
	if s.watchers == nil {
		s.watchers = map[chan struct{}]struct{}{}
	}
	s.watchers[watcher] = struct{}{}
	s.watchMu.Unlock()
	return watcher, func() {
		s.watchMu.Lock()
		delete(s.watchers, watcher)
		s.watchMu.Unlock()
	}
}
func (s *Service) admitted() bool { return worker.Admitted(s.Dir) }

func (s *Service) Status() View {
	s.mu.Lock()
	view := View{Paused: s.state.Paused, Jobs: slices.Clone(s.state.Jobs)}
	if run := s.running; run != nil {
		for i := range view.Jobs {
			if view.Jobs[i].ID == run.id && view.Jobs[i].State == "running" {
				view.Jobs[i].Committing = run.committing || run.committed
				if run.progress.TrackCount > 0 {
					progress := run.progress
					progress.Percent = slices.Clone(progress.Percent)
					view.Jobs[i].Progress = &progress
				}
				if run.metadata != nil {
					meta := *run.metadata
					meta.Tracks = slices.Clone(meta.Tracks)
					view.Jobs[i].Metadata = &meta
				}
				break
			}
		}
	}
	s.mu.Unlock()

	proxy, err := s.VPN()
	view.VPNStatus = "waiting"
	switch {
	case errors.Is(err, ErrNoVPN):
		view.VPNStatus = "off"
	case err == nil && proxy != "":
		view.VPNStatus = "ready"
	}
	for i := range view.Jobs {
		job := &view.Jobs[i]
		job.VPNTries = 0
		job.CanRunWithoutVPN = !job.WithoutVPN &&
			(job.State == "blocked" || (job.State == "vpn" && errors.Is(err, ErrNoVPN)))
	}
	view.Admitted = s.admitted()
	view.StorageReady = s.MountOK()
	return view
}

func (s *Service) wakeQueue() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Pause(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.state.Paused
	if old == paused {
		return nil
	}
	s.state.Paused = paused
	if err := s.save(); err != nil {
		s.state.Paused = old
		return err
	}
	s.wakeQueue()
	return nil
}

func ValidJobID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

var ErrApproval = errors.New("this job cannot run without VPN")

func (s *Service) Approve(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := slices.IndexFunc(s.state.Jobs, func(j Job) bool { return j.ID == id })
	if index < 0 {
		return ErrApproval
	}
	job := s.state.Jobs[index]
	if job.WithoutVPN || (job.State != "blocked" && job.State != "vpn") {
		return ErrApproval
	}
	if job.State == "vpn" {
		if _, err := s.VPN(); !errors.Is(err, ErrNoVPN) {
			return ErrApproval
		}
	}
	s.state.Jobs[index].State = "queued"
	s.state.Jobs[index].WithoutVPN = true
	s.state.Jobs[index].Error = ""
	if err := s.save(); err != nil {
		s.state.Jobs[index] = job
		return err
	}
	slog.Info("music_without_vpn_approved")
	s.wakeQueue()
	return nil
}

func (s *Service) Run(ctx context.Context) {
	if ctx.Err() == nil && s.MountOK() {
		count, err := worker.SweepIncoming(ctx, s.Library, time.Now().Add(-24*time.Hour), "audio", "videos")
		slog.Info("music_incoming_sweep", "removed", count, "error", err)
	}
	// New jobs and pausing wake the loop. The ticker only notices a new
	// admission lease or a share that came back.
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		if ctx.Err() == nil {
			s.resumeVPNJobs()
		}
		for ctx.Err() == nil {
			if !s.step(ctx) {
				break
			}
		}
	}
}

// Allow the host time to refresh the proxy after a connection failure.
func (s *Service) readyVPN() (string, error) {
	proxy, err := s.VPN()
	if err != nil {
		return "", err
	}
	if proxy == "" || time.Now().Before(s.vpnCheckAfter) {
		return "", ErrVPNDown
	}
	return proxy, nil
}

func (s *Service) resumeVPNJobs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.state.Jobs, func(j Job) bool { return j.State == "vpn" }) {
		return
	}
	proxy, err := s.VPN()
	if err == nil && proxy != "" && time.Now().Before(s.vpnCheckAfter) {
		return
	}
	if (err == nil && proxy == "") || errors.Is(err, errVPNRefreshing) {
		err = ErrVPNDown
	}
	var previous []Job
	for i, job := range s.state.Jobs {
		if job.State != "vpn" {
			continue
		}
		if err != nil && job.Error == err.Error() {
			continue
		}
		if previous == nil {
			previous = slices.Clone(s.state.Jobs)
		}
		if err == nil {
			s.state.Jobs[i].State = "queued"
			s.state.Jobs[i].Error = ""
		} else {
			s.state.Jobs[i].Error = err.Error()
		}
	}
	if previous != nil && s.save() != nil {
		s.state.Jobs = previous
	}
}

func (s *Service) step(ctx context.Context) bool {
	s.mu.Lock()
	// Look for a job first. The admission and share checks read a file and
	// start findmnt, which an empty queue does not need.
	index := slices.IndexFunc(s.state.Jobs, func(j Job) bool { return j.State == "queued" })
	if index < 0 || s.running != nil || s.state.Paused || !s.admitted() || !s.MountOK() {
		s.mu.Unlock()
		return false
	}
	j := s.state.Jobs[index]
	proxy := ""
	if !j.WithoutVPN {
		var err error
		proxy, err = s.readyVPN()
		if errors.Is(err, errVPNRefreshing) {
			// A submission wakes the agent. Give it time to replace an
			// expired lease before showing a VPN outage.
			if time.Since(j.CreatedAt) < 30*time.Second {
				s.mu.Unlock()
				return false
			}
			err = ErrVPNDown
		}
		if err != nil {
			s.state.Jobs[index].State = "vpn"
			s.state.Jobs[index].Error = err.Error()
			if s.save() != nil {
				s.state.Jobs[index] = j
				s.mu.Unlock()
				return false
			}
			s.mu.Unlock()
			return true
		}
	}
	s.state.Jobs[index].State = "running"
	if err := s.save(); err != nil {
		s.state.Jobs[index].State = "queued"
		s.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	run := &runningJob{id: j.ID, cancel: cancel, album: IsAlbum(j.URL)}
	s.running = run
	s.mu.Unlock()
	ctx = context.WithValue(ctx, reportKey{}, progressReporter(func(update TrackUpdate) { s.report(run, update) }))
	file, err := s.process(ctx, j, proxy, run)

	s.mu.Lock()
	defer s.mu.Unlock()
	if run.timer != nil {
		run.timer.Stop()
	}
	s.running = nil
	index = slices.IndexFunc(s.state.Jobs, func(job Job) bool { return job.ID == j.ID })
	if index < 0 || s.state.Jobs[index].State != "running" {
		return true
	}
	if run.metadata != nil {
		j.Metadata = run.metadata
	}

	j.State = "succeeded"
	j.File = file
	j.FinishedAt = time.Now()
	if err != nil {
		j.State = "failed"
		j.Error = err.Error()
		var blocked BlockedError
		var retry proxyRetry
		if !j.WithoutVPN && errors.As(err, &blocked) {
			j.State = "blocked"
		} else if !j.WithoutVPN && errors.As(err, &retry) {
			j.VPNTries++
			if j.VPNTries < maxProxyAttempts {
				j.State = "vpn"
				s.vpnCheckAfter = time.Now().Add(time.Minute)
			}
		}
		if j.State != "failed" {
			j.FinishedAt = time.Time{}
		}
	}
	s.state.Jobs[index] = j
	if err = s.save(); err != nil {
		s.state.Paused = true
		return false
	}
	return true
}
func (s *Service) process(ctx context.Context, j Job, proxy string, run *runningJob) (string, error) {
	if !ValidJobID(j.ID) {
		return "", errors.New("invalid job ID")
	}
	canonical, err := Canonical(j.URL)
	if err != nil {
		return "", err
	}
	j.URL = canonical
	stage := filepath.Join(s.Dir, "staging", j.ID)
	if err := os.MkdirAll(stage, 0700); err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := s.Execute(ctx, j.Input, stage, proxy); err != nil {
		return "", err
	}
	s.mu.Lock()
	meta := run.metadata
	s.mu.Unlock()
	return publishDownload(ctx, stage, s.Library, j, meta, s.MountOK, func(publish func() error) error {
		return s.commit(ctx, run, publish)
	})
}

func (s *Service) commit(ctx context.Context, run *runningJob, publish func() error) error {
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	run.committing = true
	if run.timer != nil {
		run.timer.Stop()
		run.timer = nil
	}
	s.notify()
	s.mu.Unlock()

	err := publish()

	s.mu.Lock()
	run.committing = false
	run.committed = err == nil
	s.mu.Unlock()
	return err
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(value)
	}
	mux.HandleFunc("GET /jobs", func(w http.ResponseWriter, r *http.Request) { write(w, 200, s.Status()) })
	// /events says "jobs" when the queue changes, for the manager.
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		changed, stop := s.Watch()
		// Only the host agent asks for this private event. It wakes its VPN
		// refresh after reconnecting to a worker that already has active jobs.
		initialVPN := r.URL.Query().Get("vpn") == "1"
		defer stop()
		w.Header().Set("Content-Type", "text/event-stream")
		controller := http.NewResponseController(w)
		keepAlive := time.NewTicker(25 * time.Second)
		defer keepAlive.Stop()
		fmt.Fprint(w, ": open\n\n")
		active := false
		sendVPNActivity := func(initial bool) {
			if !initialVPN {
				return
			}
			s.mu.Lock()
			needed := (View{Jobs: s.state.Jobs}).NeedsVPN()
			s.mu.Unlock()
			if initial || needed != active {
				if needed {
					fmt.Fprint(w, "event: vpn-active\ndata: \n\n")
				} else if !initial {
					fmt.Fprint(w, "event: vpn-idle\ndata: \n\n")
				}
				active = needed
			}
		}
		sendVPNActivity(true)
		for controller.Flush() == nil {
			select {
			case <-r.Context().Done():
				return
			case <-keepAlive.C:
				fmt.Fprint(w, ": keep-alive\n\n")
			case <-changed:
				sendVPNActivity(false)
				fmt.Fprint(w, "event: jobs\ndata: \n\n")
			}
		}
	})
	mux.HandleFunc("POST /jobs", func(w http.ResponseWriter, r *http.Request) {
		var in Input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		j, err := s.Submit(in)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		write(w, 202, j)
	})
	mux.HandleFunc("POST /jobs/batch", func(w http.ResponseWriter, r *http.Request) {
		var batch Batch
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBatchBytes)).Decode(&batch) != nil || !batch.Valid() {
			http.Error(w, "give 1 to 50 links", http.StatusBadRequest)
			return
		}
		results, err := s.SubmitBatch(batch)
		if err != nil {
			http.Error(w, "could not save the queue", http.StatusInternalServerError)
			return
		}
		write(w, http.StatusAccepted, results)
	})
	mux.HandleFunc("POST /jobs/action", func(w http.ResponseWriter, r *http.Request) {
		var action Action
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&action) != nil || !action.Valid() {
			http.Error(w, "invalid queue action", http.StatusBadRequest)
			return
		}
		result, err := s.Act(action)
		if err != nil {
			http.Error(w, "could not save the queue", http.StatusInternalServerError)
			return
		}
		write(w, http.StatusOK, result)
	})
	mux.HandleFunc("PUT /pause", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Paused *bool `json:"paused"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&in) != nil || in.Paused == nil {
			http.Error(w, "give paused true or false", 400)
			return
		}
		if err := s.Pause(*in.Paused); err != nil {
			http.Error(w, "could not save pause", 500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /jobs/{id}/without-vpn", func(w http.ResponseWriter, r *http.Request) {
		if !ValidJobID(r.PathValue("id")) {
			http.Error(w, "invalid job ID", http.StatusBadRequest)
			return
		}
		if err := s.Approve(r.PathValue("id")); err != nil {
			if errors.Is(err, ErrApproval) {
				http.Error(w, err.Error(), http.StatusConflict)
			} else {
				http.Error(w, "could not save approval", http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}
