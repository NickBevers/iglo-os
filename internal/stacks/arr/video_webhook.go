package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"iglo/internal/video"
)

// UnknownCommandMarker identifies an unsupported top-level iglo-arr command.
const UnknownCommandMarker = "iglo-arr: unknown command"

const videoNotificationName = "Iglo Video"

// SetVideoWebhook connects both apps. A zero address and an empty token
// remove the connections. Neither the credentials nor Arr response bodies
// are included in errors returned to the caller.
func SetVideoWebhook(ctx context.Context, cfg RescanConfig, address netip.Addr, token string) error {
	var destination string
	if address.IsValid() || token != "" {
		if !address.Is4() || !address.IsPrivate() || !video.ValidWebhookToken(token) {
			return errors.New("invalid Video address or webhook token")
		}
		destination = fmt.Sprintf("http://%s:%d%s", address, video.WebhookPort, video.WebhookPath)
	}
	if cfg.SonarrAPIKey == "" || cfg.RadarrAPIKey == "" {
		return errors.New("Sonarr and Radarr API keys are required")
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	sonarr := newServarr("Sonarr", cfg.Endpoints.Sonarr, "v3", cfg.SonarrAPIKey, client)
	radarr := newServarr("Radarr", cfg.Endpoints.Radarr, "v3", cfg.RadarrAPIKey, client)
	err := setVideoWebhooks(ctx, sonarr, radarr, destination, token)
	if err != nil && destination != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		err = errors.Join(err, setVideoWebhooks(cleanup, sonarr, radarr, "", ""))
	}
	return err
}

func setVideoWebhooks(ctx context.Context, sonarr, radarr *servarr, destination, token string) error {
	var group sync.WaitGroup
	var sonarrErr, radarrErr error
	group.Go(func() { sonarrErr = sonarr.setVideoWebhook(ctx, destination, token) })
	group.Go(func() { radarrErr = radarr.setVideoWebhook(ctx, destination, token) })
	group.Wait()
	return errors.Join(sonarrErr, radarrErr)
}

// Checked against Sonarr v4.0.20.3014 and Radarr v6.4.4.10685 on 2026-12-12.
// NotificationResource has app specific delete flags. WebhookSettings uses
// method 1 for POST and a list of key and value objects for custom headers.
func (s *servarr) setVideoWebhook(ctx context.Context, destination, token string) error {
	const collection = "/notification"
	var existing []map[string]any
	failure := fmt.Errorf("%s could not save the Iglo Video connection", s.name)
	if destination == "" {
		failure = fmt.Errorf("%s could not remove the Iglo Video connection", s.name)
	}
	if s.do(ctx, http.MethodGet, collection, nil, &existing) != nil {
		return failure
	}
	var matches []map[string]any
	for _, item := range existing {
		if item["name"] != videoNotificationName {
			continue
		}
		if item["implementation"] == "Webhook" {
			matches = append(matches, item)
		} else if destination != "" {
			return fmt.Errorf("%s already has a different connection named Iglo Video", s.name)
		}
	}
	if destination != "" {
		method, target := http.MethodPost, collection
		var item map[string]any
		if len(matches) > 0 {
			item = matches[0]
			matches = matches[1:]
			method, target = http.MethodPut, fmt.Sprintf("%s/%v", collection, item["id"])
		} else {
			var schemas []map[string]any
			if s.do(ctx, http.MethodGet, collection+"/schema", nil, &schemas) != nil {
				return failure
			}
			for _, schema := range schemas {
				if schema["implementation"] == "Webhook" {
					item = schema
					break
				}
			}
			if item == nil {
				return failure
			}
		}

		item["name"] = videoNotificationName
		item["tags"] = []int{}
		apply(item, provider{
			fields: map[string]any{
				"url": destination, "method": 1,
				"headers":  []map[string]string{{"key": video.WebhookHeader, "value": token}},
				"username": "", "password": "",
			},
			settings: map[string]any{
				"onDownload": true, "onUpgrade": true, "onRename": true,
				"onSeriesDelete": true, "onEpisodeFileDelete": true,
				"onMovieDelete": true, "onMovieFileDelete": true,
			},
		})
		if s.do(ctx, method, target, item, nil) != nil {
			return failure
		}
	}
	for _, item := range matches {
		if s.do(ctx, http.MethodDelete, fmt.Sprintf("%s/%v", collection, item["id"]), nil, nil) != nil {
			return failure
		}
	}
	return nil
}
