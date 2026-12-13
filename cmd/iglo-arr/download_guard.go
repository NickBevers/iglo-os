package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"iglo/internal/stacks/arr"
)

func downloadGuard(args []string) error {
	if len(args) != 1 || (args[0] != "apply" && args[0] != "check") {
		return errors.New("usage: iglo-arr download-guard apply|check")
	}
	endpoints := arr.DefaultEndpoints
	endpoints.QBittorrent = "http://127.0.0.1:8080"
	qbit := &http.Client{Transport: gluetunLoopback{}, Timeout: 10 * time.Second}
	if args[0] == "apply" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		return arr.EnableTorrentExclusions(ctx, endpoints.QBittorrent, qbit)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var sonarrKey, radarrKey string
	var sonarrErr, radarrErr error
	var keys sync.WaitGroup
	keys.Go(func() { sonarrKey, sonarrErr = runningArrKey(ctx, "sonarr", "SONARR__AUTH__APIKEY") })
	keys.Go(func() { radarrKey, radarrErr = runningArrKey(ctx, "radarr", "RADARR__AUTH__APIKEY") })
	keys.Wait()
	return errors.Join(sonarrErr, radarrErr, arr.CheckTorrentDownloads(ctx, arr.Config{
		Endpoints:    endpoints,
		SonarrAPIKey: sonarrKey,
		RadarrAPIKey: radarrKey,
		Logf:         func(format string, args ...any) { fmt.Printf(format+"\n", args...) },
	}, qbit))
}

func runningArrKey(ctx context.Context, container, variable string) (string, error) {
	output, err := exec.CommandContext(ctx, "docker", "exec", container, "printenv", variable).Output()
	key := strings.TrimSpace(string(output))
	if err != nil || key == "" {
		return "", fmt.Errorf("cannot read the API key from the running %s container", container)
	}
	return key, nil
}

// qBittorrent shares Gluetun's network and already allows its loopback
// requests for the port forwarding hook. Gluetun v3.41.3 uses Alpine 3.22.
// Its BusyBox wget reads POST forms from a pipe through /dev/stdin.
// Checked 2026-12-12.
type gluetunLoopback struct{}

func (gluetunLoopback) RoundTrip(request *http.Request) (*http.Response, error) {
	args := []string{"exec", "-i", "gluetun", "busybox", "wget", "-Y", "off", "-qO-"}
	if request.Method == http.MethodPost {
		args = append(args, "--post-file=/dev/stdin")
	}
	command := exec.CommandContext(request.Context(), "docker", append(args, request.URL.String())...)
	if request.Body != nil {
		defer request.Body.Close()
		command.Stdin = request.Body
	}
	output, err := command.Output()
	if err != nil {
		return nil, errors.New("qBittorrent request through Gluetun failed")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(output)),
	}, nil
}
