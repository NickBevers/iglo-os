package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"iglo/internal/requests"
	"iglo/internal/stacks/arr"
)

func requestCommand(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: iglo-arr requests search|add|list")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	var result any
	var err error
	switch args[0] {
	case "search":
		var in requests.Search
		if requests.Decode(io.LimitReader(os.Stdin, requests.BodyLimit+1), &in) != nil || in.Validate() != nil {
			return errors.New("invalid request search")
		}
		app, err := guestRequestApp(ctx, in.Kind, false)
		if err != nil {
			return err
		}
		result, err = app.Search(ctx, in)
		if err != nil {
			return errors.New("could not search the media catalogue")
		}
	case "add":
		var in requests.Add
		if requests.Decode(io.LimitReader(os.Stdin, requests.BodyLimit+1), &in) != nil || in.Validate() != nil {
			return errors.New("invalid media request")
		}
		// Serialize the duplicate check, tag creation and add across pct execs.
		lock, err := os.OpenFile("/run/iglo-arr-requests.lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			result = requests.AddResult{Problem: "A request is already being added. Try again in a moment."}
			break
		}
		app, err := guestRequestApp(ctx, in.Kind, true)
		if err != nil {
			return err
		}
		result, err = app.Add(ctx, in)
		if err != nil {
			return errors.New("could not add the media request")
		}
	case "list":
		result, err = listRequests(ctx)
		if err != nil {
			return errors.New("could not read media requests")
		}
	default:
		return errors.New("usage: iglo-arr requests search|add|list")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

const requestStackSettings = "/opt/arr/.env"

func guestRequestApp(ctx context.Context, kind requests.Kind, needFolders bool) (arr.RequestApp, error) {
	routing, err := guestRequestRouting(kind, requestStackSettings, needFolders)
	if err != nil {
		return arr.RequestApp{}, err
	}
	return connectRequestApp(ctx, kind, routing)
}

func guestRequestRouting(kind requests.Kind, stackPath string, needFolders bool) (arr.RequestRouting, error) {
	var folders arr.Config
	if needFolders {
		env, err := readStackEnv(stackPath)
		if err != nil {
			return arr.RequestRouting{}, errors.New("could not load the media folder settings")
		}
		folders = arr.Config{
			MoviesFolder: env["MOVIES_FOLDER"], SeriesFolder: env["SERIES_FOLDER"],
			AnimeFolder: env["ANIME_FOLDER"], AnimeMoviesFolder: env["ANIME_MOVIES_FOLDER"],
		}
	}
	path, _, _ := arr.MediaSettingsPaths(stackPath)
	routing, err := arr.LoadRequestRouting(kind, path, folders)
	if err != nil {
		return arr.RequestRouting{}, errors.New("could not load the saved media settings")
	}
	return routing, nil
}

func connectRequestApp(ctx context.Context, kind requests.Kind, routing arr.RequestRouting) (arr.RequestApp, error) {
	name, endpoint := "radarr", arr.DefaultEndpoints.Radarr
	if kind == requests.Series {
		name, endpoint = "sonarr", arr.DefaultEndpoints.Sonarr
	}
	// Compose sets this key in the app's environment. Keep the value in
	// guest memory and pass it to the local Arr API in its auth header.
	raw, err := exec.CommandContext(ctx, "docker", "exec", name, "printenv", strings.ToUpper(name)+"__AUTH__APIKEY").Output()
	key := strings.TrimSpace(string(raw))
	if err != nil || key == "" {
		return arr.RequestApp{}, errors.New("could not load the media app API key")
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return arr.NewRequestApp(kind, endpoint, key, client, routing), nil
}

func listRequests(ctx context.Context) ([]requests.Title, error) {
	var results [2][]requests.Title
	var errs [2]error
	var reads sync.WaitGroup
	for i, kind := range []requests.Kind{requests.Film, requests.Series} {
		reads.Go(func() {
			app, err := connectRequestApp(ctx, kind, arr.RequestRouting{})
			if err != nil {
				errs[i] = err
				return
			}
			results[i], errs[i] = app.List(ctx)
		})
	}
	reads.Wait()
	titles := append(results[0], results[1]...)
	slices.SortFunc(titles, func(a, b requests.Title) int { return b.Added.Compare(a.Added) })
	return titles[:min(len(titles), 50)], errors.Join(errs[:]...)
}
