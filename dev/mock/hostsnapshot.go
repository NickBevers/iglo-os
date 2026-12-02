package main

import (
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"iglo/internal/agent"
)

// fakeHostSnapshots plays the snapshot of the host's root volume. Create
// .dev/host-snapshot-unsupported to see a host without one. A rollback
// merges and "reboots" after five seconds, which removes the snapshot.
type fakeHostSnapshots struct {
	mu       sync.Mutex
	snapshot *agent.HostSnapshot
}

func (f *fakeHostSnapshots) view() agent.HostSnapshotView {
	if _, err := os.Stat(statePath("host-snapshot-unsupported")); err == nil {
		return agent.HostSnapshotView{Reason: "The volume group pve has 1.1 GB free. A snapshot of the host needs 2 GB."}
	}
	view := agent.HostSnapshotView{Supported: true}
	if f.snapshot != nil {
		snapshot := *f.snapshot
		// The fake fills a little over time, like writes to / do.
		snapshot.UsedPercent = min(99, 0.5+time.Since(snapshot.CreatedAt).Hours())
		view.Snapshot = &snapshot
	}
	return view
}

func (f *fakeHostSnapshots) register(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, view agent.HostSnapshotView) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(view)
	}
	mux.HandleFunc("GET /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		reply(w, f.view())
	})
	mux.HandleFunc("POST /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if view := f.view(); !view.Supported {
			http.Error(w, agent.ErrHostSnapshotUnsupported.Error()+": "+view.Reason, http.StatusBadRequest)
			return
		}
		if f.snapshot != nil && f.snapshot.Merging {
			http.Error(w, agent.ErrHostSnapshotMerging.Error(), http.StatusConflict)
			return
		}
		now := time.Now().Truncate(time.Second)
		f.snapshot = &agent.HostSnapshot{Name: agent.HostSnapshotName, CreatedAt: now, ExpiresAt: now.Add(agent.HostSnapshotKeep), SizeBytes: 4299161600}
		reply(w, f.view())
	})
	mux.HandleFunc("POST /v1/host/snapshot/rollback", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.snapshot == nil {
			http.Error(w, agent.ErrHostSnapshotMissing.Error(), http.StatusNotFound)
			return
		}
		f.snapshot.Merging = true
		go func() {
			time.Sleep(5 * time.Second)
			f.mu.Lock()
			f.snapshot = nil
			f.mu.Unlock()
		}()
		w.WriteHeader(http.StatusAccepted)
	})
	// The fake host "reboots" by doing nothing. Create .dev/host-busy to see
	// the agent refuse, like during an update.
	mux.HandleFunc("POST /v1/host/reboot", func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(statePath("host-busy")); err == nil {
			http.Error(w, agent.ErrHostBusy.Error()+": an update is running", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("DELETE /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case f.snapshot == nil:
			http.Error(w, agent.ErrHostSnapshotMissing.Error(), http.StatusNotFound)
		case f.snapshot.Merging:
			http.Error(w, agent.ErrHostSnapshotMerging.Error(), http.StatusConflict)
		default:
			f.snapshot = nil
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
