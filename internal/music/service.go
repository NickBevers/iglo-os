// Package music provides one durable download worker. It has no network-facing
// listener: the host agent reaches its loopback API through pct exec.
package music

import (
	"context"
	"crypto/rand"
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

	"iglo/internal/worker"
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
}
type View struct {
	StorageReady bool  `json:"storageReady"`
	Paused       bool  `json:"paused"`
	Admitted     bool  `json:"admitted"`
	Jobs         []Job `json:"jobs"`
	Sample       bool  `json:"sample,omitempty"`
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
	for n := range s.state.Jobs {
		if s.state.Jobs[n].State == "running" || (s.state.Jobs[n].State == "queued" && s.state.Jobs[n].WithoutVPN) {
			s.state.Jobs[n].State = "failed"
			s.state.Jobs[n].Error = "Worker restarted before the job finished. Submit it again to retry"
		}
	}
	if err = s.save(); err != nil {
		return nil, err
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

// watch returns a channel that hears when the queue changes, and a function that ends it.
func (s *Service) watch() (<-chan struct{}, func()) {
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
	defer s.mu.Unlock()
	jobs := slices.Clone(s.state.Jobs)
	noVPN := false
	if slices.ContainsFunc(jobs, func(j Job) bool { return j.State == "vpn" }) {
		_, err := s.VPN()
		noVPN = errors.Is(err, ErrNoVPN)
	}
	for i := range jobs {
		jobs[i].VPNTries = 0
		jobs[i].CanRunWithoutVPN = !jobs[i].WithoutVPN &&
			(jobs[i].State == "blocked" || (jobs[i].State == "vpn" && noVPN))
	}
	return View{Paused: s.state.Paused, Admitted: s.admitted(), StorageReady: s.MountOK(), Jobs: jobs}
}
func (s *Service) Pause(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.state.Paused
	s.state.Paused = paused
	if err := s.save(); err != nil {
		s.state.Paused = old
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}
func (s *Service) Submit(in Input) (Job, error) {
	canonical, err := Canonical(in.URL)
	if err != nil {
		return Job{}, err
	}
	in.URL = canonical
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.state.Jobs {
		if j.URL == in.URL && j.Video == in.Video && j.State != "failed" {
			return Job{}, errors.New("this link is already queued or completed")
		}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Job{}, err
	}
	j := Job{ID: hex.EncodeToString(id[:]), Input: in, State: "queued", CreatedAt: time.Now()}
	old := slices.Clone(s.state.Jobs)
	if len(s.state.Jobs) >= 100 {
		n := slices.IndexFunc(s.state.Jobs, func(j Job) bool { return j.State == "succeeded" || j.State == "failed" })
		if n < 0 {
			return Job{}, errors.New("the queue is full")
		}
		s.state.Jobs = slices.Delete(s.state.Jobs, n, n+1)
	}
	s.state.Jobs = append(s.state.Jobs, j)
	if err = s.save(); err != nil {
		s.state.Jobs = old
		return Job{}, err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return j, nil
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
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) Run(ctx context.Context) {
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
	if index < 0 || s.state.Paused || !s.admitted() || !s.MountOK() {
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
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	file, err := s.process(ctx, j, proxy)
	s.mu.Lock()
	defer s.mu.Unlock()
	index = slices.IndexFunc(s.state.Jobs, func(job Job) bool { return job.ID == j.ID })
	if index < 0 {
		return false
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
func (s *Service) process(ctx context.Context, j Job, proxy string) (string, error) {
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
	if IsAlbum(j.URL) {
		folder := "audio"
		if j.Video {
			folder = "videos"
		}
		return publishAlbum(ctx, stage, s.Library, folder, j.ID, j.Video, s.MountOK)
	}
	ext, folder := ".m4a", "audio"
	if j.Video {
		ext, folder = ".mp4", "videos"
	} else {
		// Preserve the best source audio codec. Extraction/remuxing should not
		// introduce an extra lossy conversion just to enforce one extension.
		entries, err := os.ReadDir(stage)
		if err != nil {
			return "", err
		}
		found := false
		for _, entry := range entries {
			candidate := filepath.Ext(entry.Name())
			if strings.TrimSuffix(entry.Name(), candidate) == "clip" && audioExtension(candidate) {
				if found {
					return "", errors.New("download produced multiple audio outputs")
				}
				found = true
				ext = candidate
			}
		}
		if !found {
			return "", errors.New("download produced no supported audio output")
		}
	}
	source := filepath.Join(stage, "clip"+ext)
	if !boundedFile(source) {
		return "", errors.New("download did not produce a valid bounded media file")
	}
	return worker.Publish(ctx, source, s.Library, folder, j.ID+ext, maxFile, s.MountOK)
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
		changed, stop := s.watch()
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
