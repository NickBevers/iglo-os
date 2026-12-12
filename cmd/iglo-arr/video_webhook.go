package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"iglo/internal/stacks/arr"
)

func videoWebhook(args []string) error {
	var address netip.Addr
	var token string
	switch {
	case len(args) == 2 && args[0] == "connect":
		var err error
		address, err = netip.ParseAddr(args[1])
		if err != nil || !address.Is4() || !address.IsPrivate() {
			return errors.New("invalid Video webhook address")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 129))
		if err != nil || len(raw) > 128 {
			return errors.New("could not read the Video webhook token")
		}
		token = strings.TrimSpace(string(raw))
	case len(args) == 1 && args[0] == "disconnect":
	default:
		return errors.New("choose video-webhook connect VIDEO_IP or disconnect")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	sonarr, err := videoArrAPIKey(ctx, "sonarr")
	if err != nil {
		return err
	}
	radarr, err := videoArrAPIKey(ctx, "radarr")
	if err != nil {
		return err
	}

	cfg := arr.RescanConfig{Endpoints: arr.DefaultEndpoints, SonarrAPIKey: sonarr, RadarrAPIKey: radarr}
	if err := arr.SetVideoWebhook(ctx, cfg, address, token); err != nil {
		return err
	}
	if !address.IsValid() || os.Getenv(arr.VideoArtworkEnv) != "1" {
		return nil
	}
	retry := arr.VideoArtworkRetry{
		Sonarr: os.Getenv(arr.VideoArtworkRetrySonarr) == "1",
		Radarr: os.Getenv(arr.VideoArtworkRetryRadarr) == "1",
	}
	result, warning := arr.SetVideoArtwork(ctx, cfg, retry)
	if warning != nil {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

// The media stack supplies the API key as an environment override. Read it
// from the running container. Older installs can store the key in config.xml.
func videoArrAPIKey(ctx context.Context, app string) (string, error) {
	failure := fmt.Errorf("could not read the %s API key", app)
	raw, err := exec.CommandContext(ctx, "docker", "inspect", "--type", "container", "--format", "{{json .Config.Env}}", app).Output()
	var environment []string
	if err != nil || json.Unmarshal(raw, &environment) != nil {
		return "", failure
	}
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, strings.ToUpper(app)+"__AUTH__APIKEY="); ok && value != "" {
			return value, nil
		}
	}
	file, err := os.Open(filepath.Join("/opt/arr/config", app, "config.xml"))
	if err != nil {
		return "", failure
	}
	defer file.Close()
	var config struct {
		APIKey string `xml:"ApiKey"`
	}
	if xml.NewDecoder(io.LimitReader(file, 64<<10)).Decode(&config) != nil || config.APIKey == "" {
		return "", failure
	}
	return config.APIKey, nil
}
