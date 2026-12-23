// iglo-agent runs on the Proxmox host and does the few things the Proxmox
// API can't, like apt upgrades and running commands inside containers.
// It listens on a Unix socket that is shared with the manager LXC, and on a
// root-only socket for upgrades from the host ("iglo-agent upgrade").
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"iglo/internal/agent"
	"iglo/internal/stacks/arr"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		if err := upgradeCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	socketPath := flag.String("socket", "/var/lib/iglo-agent/socket/agent.sock", "Unix socket to listen on")
	socketGID := flag.Int("socket-gid", -1, "host group ID that may use the socket (the manager's group, shifted by the LXC ID map)")
	adminSocket := flag.String("admin-socket", defaultAdminSocket, "root-only Unix socket for upgrades from the host")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	if err := run(*socketPath, *adminSocket, *socketGID, logger); err != nil {
		logger.Error("agent stopped", "error", err)
		os.Exit(1)
	}
}

func run(socketPath, adminPath string, socketGID int, logger *slog.Logger) error {
	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	defer listener.Close()

	if socketGID >= 0 {
		if err := os.Chown(socketPath, 0, socketGID); err != nil {
			return err
		}
	}
	if err := os.Chmod(socketPath, 0o660); err != nil {
		return err
	}

	runner := agent.NewRunner()

	mux := http.NewServeMux()
	agent.NewBindings().Register(mux)
	agent.RegisterWorkers(mux)
	agent.RegisterGaming(mux)
	gpu := agent.NewGPU()
	gpu.Logger = logger
	agent.RegisterGPU(mux, gpu)
	agent.RegisterProcesses(mux, agent.NewProcesses())
	mux.HandleFunc("GET /v1/health", health)
	mux.HandleFunc("GET /v1/memory", func(w http.ResponseWriter, r *http.Request) {
		memory, err := agent.ReadHostMemory()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, memory)
	})
	hostSnapshots := agent.NewHostSnapshots(logger)
	agent.RegisterHostSnapshots(mux, hostSnapshots)
	mux.HandleFunc("POST /v1/jobs", startJob(runner, logger))
	mux.HandleFunc("GET /v1/jobs/{id}", getJob(runner))
	mux.HandleFunc("GET /v1/mounts", listMounts(agent.NewMounts()))
	mux.HandleFunc("PUT /v1/backup-job", saveBackupJob(logger))
	restorer := agent.NewRestorer()
	mux.HandleFunc("POST /v1/restore", startRestore(restorer, logger))
	mux.HandleFunc("GET /v1/restore", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, restorer.Status())
	})
	mux.Handle("GET /v1/console/{vmid}", agent.NewConsoles(logger))
	logs := agent.NewLogs()
	mux.HandleFunc("GET /v1/logs/journal", journalLogs(logs))
	mux.HandleFunc("GET /v1/logs/docker", dockerLogs(logs))
	// The manager shows the last upgrade, but only root on the host can start
	// one, on the admin socket.
	upgrader := agent.NewUpgrader(version)
	mux.HandleFunc("GET /v1/upgrade", upgradeStatus(upgrader))
	apps := agent.NewAppInstaller()
	agent.RegisterEvents(mux, apps)
	agent.RegisterHeadscale(mux, apps)
	agent.RegisterInbox(mux)
	agent.RegisterMediaLibrary(mux, apps)
	agent.RegisterPhotosBackups(mux, agent.NewPhotosBackups(), logger)
	agent.RegisterHostReboot(mux, agent.NewHostReboot(logger, func() string {
		switch {
		case runner.Busy():
			return "an update is running"
		case upgrader.Status().State == agent.UpgradeRunning:
			return "Iglo-OS is updating"
		case apps.Status().State == agent.UpgradeRunning:
			return "an app is being installed or changed"
		case restorer.Status().Running:
			return "a backup is being restored"
		}
		return ""
	}))
	for _, action := range []agent.AppAction{agent.ActionBackup, agent.ActionVerify} {
		mux.HandleFunc("POST /v1/apps/photos/"+string(action), appOnContainer(func(app string, vmid int) error { return apps.Recover(agent.PhotosApp, vmid, action) }, "photos recovery started", logger))
	}
	mux.HandleFunc("POST /v1/apps/{app}/install", installApp(apps, logger))
	mux.HandleFunc("POST /v1/apps/{app}/retry", retryApp(apps, logger))
	mux.HandleFunc("POST /v1/apps/{app}/update", updateApp(apps, logger))
	mux.HandleFunc("POST /v1/apps/{app}/remove", appOnContainer(apps.Remove, "app removal started", logger))
	mux.HandleFunc("GET /v1/apps/media/vpn", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		view, err := apps.VPN(r.Context(), vmid)
		if err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("PUT /v1/apps/media/vpn", func(w http.ResponseWriter, r *http.Request) {
		var request agent.VPNRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := apps.ChangeVPN(request.VMID, request.VPNSettings); err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		logger.Info("vpn change started", "vmid", request.VMID)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /v1/apps/media/flaresolverr", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		view, err := apps.FlareSolverr(r.Context(), vmid)
		if err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("PUT /v1/apps/media/flaresolverr", func(w http.ResponseWriter, r *http.Request) {
		var request agent.FlareSolverrRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := apps.ChangeFlareSolverr(request.VMID, request.Enabled); err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		logger.Info("flaresolverr change started", "vmid", request.VMID, "enabled", request.Enabled)
		w.WriteHeader(http.StatusAccepted)
	})
	registerMediaSettingsGet(mux, apps.MediaSettings, logger)
	mux.HandleFunc("PUT /v1/apps/media/settings", func(w http.ResponseWriter, r *http.Request) {
		var request agent.MediaSettingsRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := apps.ChangeMediaSettings(request.VMID, request.Settings); err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		logger.Info("media settings change started", "vmid", request.VMID)
		w.WriteHeader(http.StatusAccepted)
	})
	// Music reports its queue and Gaming its library. Photos and Inbox will follow.
	mux.HandleFunc("GET /v1/apps/{app}/stats", func(w http.ResponseWriter, r *http.Request) {
		report := map[string]func(context.Context, int) (agent.AppStats, error){agent.MusicApp: agent.MusicStats, agent.InboxApp: agent.InboxStats, agent.GamingApp: agent.GamingStats}[r.PathValue("app")]
		if report != nil {
			vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
			stats, err := report(r.Context(), vmid)
			if err != nil {
				http.Error(w, err.Error(), 502)
				return
			}
			writeJSON(w, 200, stats)
			return
		}
		http.Error(w, agent.ErrNoStats.Error(), http.StatusNotFound)
	})
	mux.HandleFunc("GET /v1/apps/{app}/answers", func(w http.ResponseWriter, r *http.Request) {
		saved, err := apps.Saved(r.PathValue("app"))
		if err != nil {
			writeAppError(w, logger, r.PathValue("app"), err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	})
	mux.HandleFunc("DELETE /v1/apps/{app}/answers", func(w http.ResponseWriter, r *http.Request) {
		if err := apps.Forget(r.PathValue("app")); err != nil {
			writeAppError(w, logger, r.PathValue("app"), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/apps/install", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, apps.Status())
	})

	admin, err := listenAdmin(adminPath)
	if err != nil {
		return err
	}
	defer admin.Close()

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	adminSrv := &http.Server{Handler: adminHandler(upgrader, logger), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go gpu.Run(ctx)
	go hostSnapshots.Run(ctx)

	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
		adminSrv.Shutdown(context.Background())
	}()

	logger.Info("listening", "socket", socketPath, "admin", adminPath, "version", version)

	errs := make(chan error, 2)
	go func() { errs <- adminSrv.Serve(admin) }()
	go func() { errs <- srv.Serve(listener) }()
	if err := <-errs; !errors.Is(err, http.ErrServerClosed) {
		stop()
		return err
	}

	return nil
}

func health(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()

	writeJSON(w, http.StatusOK, agent.Health{Status: "ok", Hostname: hostname, Version: version})
}

func startJob(runner *agent.Runner, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request agent.JobRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		job, err := runner.Start(request)
		switch {
		case errors.Is(err, agent.ErrInvalidJob):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case errors.Is(err, agent.ErrBusy):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		logger.Info("job started", "id", job.ID, "kind", job.Kind, "vmid", job.VMID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func getJob(runner *agent.Runner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		job, err := runner.Get(r.PathValue("id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}

		writeJSON(w, http.StatusOK, job)
	}
}

func listMounts(mounts *agent.Mounts) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, mounts.List())
	}
}

func startUpgrade(upgrader *agent.Upgrader, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		signature, err := agent.DecodeSignatureHeader(r.Header.Get(agent.SignatureHeader))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		err = upgrader.Start(r.Body, signature)
		switch {
		case errors.Is(err, agent.ErrInvalidBundle):
			logger.Warn("upgrade refused", "version", signature.Version, "error", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case errors.Is(err, agent.ErrUpgradeRunning):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		case err != nil:
			logger.Error("upgrade failed to start", "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		logger.Info("upgrade started", "version", signature.Version)
		writeJSON(w, http.StatusAccepted, upgrader.Status())
	}
}

func upgradeStatus(upgrader *agent.Upgrader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, upgrader.Status())
	}
}

func installApp(apps *agent.AppInstaller, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request agent.InstallRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		app := r.PathValue("app")
		if err := apps.Install(app, request); err != nil {
			writeAppError(w, logger, app, err)
			return
		}

		logger.Info("app install started", "app", app)
		w.WriteHeader(http.StatusAccepted)
	}
}

func retryApp(apps *agent.AppInstaller, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app := r.PathValue("app")
		if err := apps.Retry(app); err != nil {
			writeAppError(w, logger, app, err)
			return
		}

		logger.Info("app install started again", "app", app)
		w.WriteHeader(http.StatusAccepted)
	}
}

// updateApp updates the app in container vmid. The API key of Jellyfin in
// the request is never logged.
func updateApp(apps *agent.AppInstaller, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request agent.AppUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		app := r.PathValue("app")
		if err := apps.Update(app, request); err != nil {
			writeAppError(w, logger, app, err)
			return
		}

		logger.Info("app update started", "app", app, "vmid", request.VMID, "libraries", request.JellyfinAPIKey != "")
		w.WriteHeader(http.StatusAccepted)
	}
}

// appOnContainer runs a removal or a recovery of the app in container vmid.
func appOnContainer(run func(app string, vmid int) error, message string, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request agent.AppContainerRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		app := r.PathValue("app")
		if err := run(app, request.VMID); err != nil {
			writeAppError(w, logger, app, err)
			return
		}

		logger.Info(message, "app", app, "vmid", request.VMID)
		w.WriteHeader(http.StatusAccepted)
	}
}

func writeAppError(w http.ResponseWriter, logger *slog.Logger, app string, err error) {
	switch {
	case errors.Is(err, agent.ErrInvalidAnswers), errors.Is(err, agent.ErrUnknownApp), errors.Is(err, agent.ErrNoSavedAnswers),
		errors.Is(err, agent.ErrInvalidContainer):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, agent.ErrAppInstallRunning):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, agent.ErrAppNotAvailable):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		logger.Error("app install", "app", app, "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func saveBackupJob(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var job agent.BackupJob
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&job); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		err := agent.SaveBackupJob(r.Context(), job)
		switch {
		case errors.Is(err, agent.ErrInvalidBackupJob):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case err != nil:
			logger.Error("save backup job", "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		logger.Info("backup job saved", "schedule", job.Schedule(), "storage", job.Storage, "enabled", job.Enabled)
		w.WriteHeader(http.StatusNoContent)
	}
}

// startRestore restores a container backup as root, in the background.
func startRestore(restorer *agent.Restorer, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request agent.RestoreRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		status, err := restorer.Start(request)
		switch {
		case errors.Is(err, agent.ErrInvalidRestore):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case errors.Is(err, agent.ErrRestoreRunning):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		logger.Info("restore started", "vmid", request.VMID, "volid", request.Volid, "check", request.Check)
		writeJSON(w, http.StatusAccepted, status)
	}
}

func journalLogs(logs *agent.Logs) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		vmid, _ := strconv.Atoi(query.Get("vmid"))
		lines, _ := strconv.Atoi(query.Get("lines"))
		priority, _ := strconv.Atoi(query.Get("priority"))

		entries, err := logs.Journal(r.Context(), agent.JournalQuery{VMID: vmid, Lines: lines, Priority: priority})
		writeLogs(w, entries, err)
	}
}

func dockerLogs(logs *agent.Logs) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))

		result, err := logs.Docker(r.Context(), vmid, lines)
		writeLogs(w, result, err)
	}
}

func writeLogs(w http.ResponseWriter, result any, err error) {
	switch {
	case errors.Is(err, agent.ErrInvalidLogQuery):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func registerMediaSettingsGet(mux *http.ServeMux, read func(context.Context, int) (arr.MediaSettings, error), logger *slog.Logger) {
	mux.HandleFunc("GET /v1/apps/media/settings", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		settings, err := read(r.Context(), vmid)
		if errors.Is(err, agent.ErrMediaSettingsUnavailable) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, agent.ErrMediaSettingsNeedsUpdate) || errors.Is(err, agent.ErrMediaSettingsUnreadable) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			writeAppError(w, logger, agent.MediaStackApp, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
	})
}
