package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrHostBusy means the agent is still changing the host. A reboot in the
	// middle of apt, an install or a restore can leave it broken.
	ErrHostBusy = errors.New("the host is busy")
	// ErrHostRebooting means a reboot was already asked for.
	ErrHostRebooting = errors.New("the host is already restarting")
)

// HostReboot restarts the host when the user asks, like after a host update
// installed a new kernel.
type HostReboot struct {
	Logger *slog.Logger
	// Busy names what still runs on the host, or "" when it may restart.
	Busy func() string
	// reboot restarts the host. Tests replace it.
	reboot func()

	mu      sync.Mutex
	started bool
}

func NewHostReboot(logger *slog.Logger, busy func() string) *HostReboot {
	return &HostReboot{
		Logger: logger,
		Busy:   busy,
		reboot: func() {
			// Give the answer time to reach the manager first.
			time.Sleep(3 * time.Second)
			exec.Command("systemctl", "reboot").Run()
		},
	}
}

// Reboot starts the restart, unless the host is busy or already restarting.
func (h *HostReboot) Reboot() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.started {
		return ErrHostRebooting
	}
	if what := h.Busy(); what != "" {
		return fmt.Errorf("%w: %s", ErrHostBusy, what)
	}
	h.started = true
	h.Logger.Warn("host reboot asked for by the manager")
	go h.reboot()
	return nil
}

func RegisterHostReboot(mux *http.ServeMux, h *HostReboot) {
	mux.HandleFunc("POST /v1/host/reboot", func(w http.ResponseWriter, r *http.Request) {
		switch err := h.Reboot(); {
		case errors.Is(err, ErrHostBusy), errors.Is(err, ErrHostRebooting):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	})
}

// RebootHost restarts the host. It returns ErrHostBusy when the agent is
// still changing it.
func (c *Client) RebootHost(ctx context.Context) error {
	err := c.do(ctx, http.MethodPost, "/v1/host/reboot", nil, nil)
	if err != nil && strings.Contains(err.Error(), " "+strconv.Itoa(http.StatusConflict)+" ") {
		return fmt.Errorf("%w: %v", ErrHostBusy, err)
	}
	return err
}
