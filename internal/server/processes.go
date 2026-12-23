package server

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"iglo/internal/agent"
)

// Why a process list is not there. The page keeps the guest totals and
// says what to do instead.
const (
	processesVM      = "vm"
	processesStopped = "stopped"
	processesMissing = "missing"
	// The host agent is older than the process list.
	processesAgentOld = "agent-old"
	// The manager cannot reach the host agent.
	processesAgentOffline = "agent-offline"
)

type processesView struct {
	Available bool `json:"available"`
	// Reason says why Available is false.
	Reason string `json:"reason,omitempty"`
	// Target is "host" or the VMID of a guest.
	Target        string          `json:"target"`
	SampledAt     *time.Time      `json:"sampledAt,omitempty"`
	WindowSeconds float64         `json:"windowSeconds"`
	Count         int             `json:"count"`
	Processes     []agent.Process `json:"processes"`
}

// processes answers GET /api/processes?target=host|<vmid>&sort=cpu|memory
// with the busiest processes. A VM runs its own kernel, so the host only
// knows its total, and the answer says so.
func (s *server) processes(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	sort := r.URL.Query().Get("sort")
	if sort == "" {
		sort = "cpu"
	}
	if sort != "cpu" && sort != "memory" {
		writeError(w, http.StatusBadRequest, "sort is cpu or memory")
		return
	}
	query := agent.ProcessQuery{Sort: sort, Limit: 25}
	view := processesView{Target: "host", Processes: []agent.Process{}}

	if target != "host" {
		vmid, err := strconv.Atoi(target)
		if err != nil || vmid <= 0 || strconv.Itoa(vmid) != target {
			writeError(w, http.StatusBadRequest, "target is host or a guest ID")
			return
		}
		view.Target = target
		resources, err := s.Proxmox.Resources(r.Context())
		if err != nil {
			writeError(w, http.StatusBadGateway, "could not reach Proxmox")
			return
		}
		view.Reason = processesMissing
		for _, resource := range resources {
			if resource.VMID != vmid || (resource.Type != "lxc" && resource.Type != "qemu") {
				continue
			}
			switch {
			case resource.Status != "running":
				view.Reason = processesStopped
			case resource.Type == "qemu":
				view.Reason = processesVM
			default:
				view.Reason = ""
			}
			break
		}
		if view.Reason != "" {
			writeJSON(w, http.StatusOK, view)
			return
		}
		query.Target = vmid
	}

	if s.Processes == nil {
		view.Reason = processesAgentOffline
		writeJSON(w, http.StatusOK, view)
		return
	}
	list, err := s.Processes.Processes(r.Context(), query)
	switch {
	case errors.Is(err, agent.ErrProcessesUnsupported):
		view.Reason = processesAgentOld
	case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist):
		view.Reason = processesAgentOffline
	case err != nil:
		s.Logger.Warn("process list", "target", view.Target, "error", err)
		writeError(w, http.StatusBadGateway, "the host agent could not read the processes")
		return
	default:
		view.Available = true
		view.SampledAt = &list.SampledAt
		view.WindowSeconds = list.WindowSeconds
		view.Count = list.Count
		view.Processes = list.Processes
	}
	writeJSON(w, http.StatusOK, view)
}
