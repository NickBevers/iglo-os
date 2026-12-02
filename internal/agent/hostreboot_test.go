package agent

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostRebootRefusesWhileBusy(t *testing.T) {
	busy := "an update runs"
	reboots := make(chan struct{}, 2)
	h := NewHostReboot(slog.New(slog.NewTextHandler(io.Discard, nil)), func() string { return busy })
	h.reboot = func() { reboots <- struct{}{} }
	mux := http.NewServeMux()
	RegisterHostReboot(mux, h)
	post := func() int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/host/reboot", nil))
		return w.Code
	}
	if code := post(); code != http.StatusConflict || len(reboots) != 0 {
		t.Fatalf("busy host: %d, %d reboots", code, len(reboots))
	}
	busy = ""
	if code := post(); code != http.StatusAccepted {
		t.Fatalf("idle host: %d", code)
	}
	<-reboots
	// A second click does not reboot twice.
	if code := post(); code != http.StatusConflict || len(reboots) != 0 {
		t.Fatalf("second click: %d, %d reboots", code, len(reboots))
	}
}

func TestRunnerBusy(t *testing.T) {
	r := NewRunner()
	if r.Busy() {
		t.Fatal("new runner is busy")
	}
	r.busy["host"] = true
	if !r.Busy() {
		t.Fatal("runner with a job is not busy")
	}
}
