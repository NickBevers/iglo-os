package music

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"time"
)

const (
	MaxBatchLinks = 50
	// A JSON transport can escape a byte as six characters.
	MaxBatchBytes = 600 << 10
	maxJobs       = 100
	undoWindow    = 15 * time.Second
)

type Batch struct {
	Links []string `json:"links"`
	Video bool     `json:"video"`
}

type BatchResult struct {
	Job   *Job   `json:"job,omitempty"`
	Error string `json:"error,omitempty"`
}

func (b Batch) Valid() bool {
	return len(b.Links) > 0 && len(b.Links) <= MaxBatchLinks
}

func (b Batch) Canonical() (Batch, []BatchResult) {
	clean := Batch{Video: b.Video}
	results := make([]BatchResult, len(b.Links))
	for i, link := range b.Links {
		canonical, err := Canonical(link)
		if err != nil {
			results[i].Error = err.Error()
		} else {
			clean.Links = append(clean.Links, canonical)
		}
	}
	return clean, results
}

func (s *Service) Submit(in Input) (Job, error) {
	results, err := s.SubmitBatch(Batch{Links: []string{in.URL}, Video: in.Video})
	if err != nil {
		return Job{}, err
	}
	if results[0].Job == nil {
		return Job{}, errors.New(results[0].Error)
	}
	return *results[0].Job, nil
}

func (s *Service) SubmitBatch(batch Batch) ([]BatchResult, error) {
	if !batch.Valid() {
		return nil, errors.New("give 1 to 50 links")
	}
	clean, results := batch.Canonical()
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := slices.Clone(s.state.Jobs)
	added := 0
	urls := clean.Links
	for i := range results {
		if results[i].Error != "" {
			continue
		}
		in := Input{URL: urls[0], Video: clean.Video}
		urls = urls[1:]
		result := BatchResult{}
		if duplicate(jobs, in, "") {
			result.Error = duplicateLink
		} else {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return nil, err
			}
			job := Job{ID: hex.EncodeToString(id[:]), Input: in, State: "queued", CreatedAt: time.Now()}
			var ok bool
			jobs, ok = appendJob(jobs, job)
			if ok {
				result.Job = &job
				added++
			} else {
				result.Error = "The queue is full"
			}
		}
		results[i] = result
	}
	if added > 0 {
		if err := s.saveJobs(jobs); err != nil {
			return nil, err
		}
		s.wakeQueue()
	}
	return results, nil
}

const duplicateLink = "This link is already queued or completed"

func duplicate(jobs []Job, in Input, except string) bool {
	return slices.ContainsFunc(jobs, func(j Job) bool {
		return j.ID != except && j.Input == in && j.State != "failed" && j.State != "canceled"
	})
}

func terminal(j Job) bool {
	return j.State == "succeeded" || j.State == "failed" || j.State == "canceled"
}

func appendJob(jobs []Job, job Job) ([]Job, bool) {
	if len(jobs) >= maxJobs {
		n := slices.IndexFunc(jobs, terminal)
		if n < 0 {
			return jobs, false
		}
		jobs = slices.Delete(jobs, n, n+1)
	}
	return append(jobs, job), true
}

func (s *Service) saveJobs(jobs []Job) error {
	old := s.state.Jobs
	s.state.Jobs = jobs
	if err := s.save(); err != nil {
		s.state.Jobs = old
		return err
	}
	return nil
}

type Action struct {
	ID   string `json:"id,omitempty"`
	Kind string `json:"action"`
}

func (a Action) Valid() bool {
	switch a.Kind {
	case "clear":
		return a.ID == ""
	case "cancel", "remove", "retry", "up", "down", "undo":
		return ValidJobID(a.ID)
	default:
		return false
	}
}

type ActionResult struct {
	Error string `json:"error,omitempty"`
}

type undoJob struct {
	job     Job
	index   int
	expires time.Time
}

func (s *Service) Act(action Action) (ActionResult, error) {
	conflict := func(message string) (ActionResult, error) {
		return ActionResult{Error: message}, nil
	}
	if !action.Valid() {
		return conflict("Invalid queue action")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, entry := range s.undo {
		if !now.Before(entry.expires) {
			delete(s.undo, id)
		}
	}
	jobs := slices.Clone(s.state.Jobs)
	index := slices.IndexFunc(jobs, func(j Job) bool { return j.ID == action.ID })
	if action.Kind != "clear" && action.Kind != "undo" && index < 0 {
		return conflict("This job is no longer in the list")
	}
	var remember undoJob
	var stop bool
	switch action.Kind {
	case "clear":
		jobs = slices.DeleteFunc(jobs, func(j Job) bool { return j.State == "succeeded" })
		if len(jobs) == len(s.state.Jobs) {
			return ActionResult{}, nil
		}
	case "cancel":
		job := jobs[index]
		if terminal(job) || (job.State == "running" && s.running.committed) {
			return conflict("This job has already finished")
		}
		stop = job.State == "running"
		if stop && s.running.committing {
			return conflict("This job is publishing and can no longer be canceled")
		}
		remember = undoJob{job: job, index: index, expires: now.Add(undoWindow)}
		job.State, job.Error, job.FinishedAt = "canceled", "", now
		if stop {
			job.Metadata = s.running.metadata
		}
		jobs[index] = job
	case "remove":
		if !terminal(jobs[index]) {
			return conflict("Only finished jobs can be removed")
		}
		remember = undoJob{job: jobs[index], index: index, expires: now.Add(undoWindow)}
		jobs = slices.Delete(jobs, index, index+1)
	case "retry":
		job := jobs[index]
		if job.State != "failed" && job.State != "canceled" {
			return conflict("Only failed or canceled jobs can be retried")
		}
		if duplicate(jobs, job.Input, job.ID) {
			return conflict(duplicateLink)
		}
		jobs = append(slices.Delete(jobs, index, index+1), requeue(job, now))
	case "up", "down":
		if jobs[index].State != "queued" {
			return conflict("Only queued jobs can be moved")
		}
		direction := 1
		if action.Kind == "up" {
			direction = -1
		}
		for i := index + direction; i >= 0 && i < len(jobs); i += direction {
			if jobs[i].State == "queued" {
				jobs[index], jobs[i] = jobs[i], jobs[index]
				break
			}
		}
		if jobs[index].ID == action.ID {
			return conflict("The job is already at the end of the queue in that direction")
		}
	case "undo":
		entry, ok := s.undo[action.ID]
		if !ok {
			return conflict("Undo is no longer available")
		}
		job := entry.job
		if duplicate(jobs, job.Input, job.ID) && job.State != "failed" && job.State != "canceled" {
			return conflict(duplicateLink)
		}
		if !terminal(job) {
			job = requeue(job, now)
		}
		if index >= 0 {
			jobs = slices.Delete(jobs, index, index+1)
		}
		if len(jobs) >= maxJobs {
			return conflict("The queue is full")
		}
		jobs = slices.Insert(jobs, min(entry.index, len(jobs)), job)
	}
	if err := s.saveJobs(jobs); err != nil {
		return ActionResult{}, err
	}
	if remember.job.ID != "" {
		if s.undo == nil {
			s.undo = make(map[string]undoJob)
		}
		if len(s.undo) >= maxJobs {
			for id := range s.undo {
				delete(s.undo, id)
				break
			}
		}
		s.undo[action.ID] = remember
	} else if action.Kind == "retry" || action.Kind == "undo" {
		delete(s.undo, action.ID)
	}
	if stop {
		s.running.cancel()
	}
	s.wakeQueue()
	return ActionResult{}, nil
}

func requeue(job Job, now time.Time) Job {
	return Job{ID: job.ID, Input: job.Input, State: "queued", CreatedAt: now, Metadata: job.Metadata}
}
