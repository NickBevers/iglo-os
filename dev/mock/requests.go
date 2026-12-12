package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"iglo/internal/requests"
	"iglo/internal/stacks/arr"
)

type fakeRequests struct {
	mu    sync.Mutex
	items []requests.Title
	added []requests.Title
}

func newFakeRequests() *fakeRequests {
	progress := 48
	return &fakeRequests{items: []requests.Title{
		{Kind: requests.Film, ID: 603, Title: "The Matrix", Year: 1999, Language: "English", Status: requests.Available,
			Overview: "A hacker learns the truth about the world he lives in.", Poster: "https://image.tmdb.org/t/p/w342/f89U3ADr1oiB1s9GkdPOEpXUk5H.jpg", Profile: "HD Bluray + WEB"},
		{Kind: requests.Film, ID: 157336, Title: "Interstellar", Year: 2014, Language: "English", Status: requests.Absent,
			Overview: "A team travels through a wormhole in search of a home for humanity.", Poster: "https://image.tmdb.org/t/p/w342/gEU2QniE6E77NI6lCU6MxlNBvIx.jpg", Profile: "HD Bluray + WEB"},
		{Kind: requests.Film, ID: 129, Title: "Spirited Away", Year: 2001, Language: "Japanese", Anime: true, Status: requests.Absent,
			Overview: "A young girl enters a world of spirits and works to free her parents.", Poster: "https://image.tmdb.org/t/p/w342/39wmItIWsg5sZMyRUHLkWBcuVCM.jpg", Profile: "[Anime] Remux-1080p"},
		{Kind: requests.Film, ID: 2841, Title: "A Dutch Film", Year: 2020, Language: "Dutch", Status: requests.Absent,
			Profile: "Dutch (Iglo-OS)"},
		{Kind: requests.Series, ID: 76885, Title: "Cowboy Bebop", Year: 1998, Language: "Japanese", Anime: true, Status: requests.Absent,
			Overview: "A crew of bounty hunters travels the solar system.", Poster: "https://artworks.thetvdb.com/banners/posters/76885-3.jpg", Profile: "[Anime] Remux-1080p"},
		{Kind: requests.Series, ID: 121361, Title: "Game of Thrones", Year: 2011, Language: "English", Status: requests.Downloading,
			Progress: &progress, Profile: "WEB-1080p"},
		{Kind: requests.Series, ID: 356784, Title: "A Dutch Series", Year: 2021, Language: "Dutch", Status: requests.Absent, Profile: "Dutch (Iglo-OS)"},
	}}
}

func (f *fakeRequests) run(_ context.Context, action string, vmid int, body any) (any, error) {
	if vmid != 130 {
		return nil, errors.New("media stack is unavailable")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var media arr.MediaSettings
	if action != "list" {
		var err error
		media, err = loadMediaSettings()
		if err != nil {
			return nil, err
		}
	}
	switch action {
	case "search":
		in := body.(*requests.Search)
		out := []requests.Title{}
		for _, t := range f.items {
			if t.Kind == in.Kind && strings.Contains(strings.ToLower(t.Title), strings.ToLower(in.Query)) {
				if t.Status == requests.Absent {
					routing := fakeRequestRouting(t, media.UHDFilms)
					t.Routing = &routing
				}
				out = append(out, t)
			}
		}
		return out, nil
	case "add":
		in := body.(*requests.Add)
		for index, t := range f.items {
			if t.Kind != in.Kind || t.ID != in.ID {
				continue
			}
			if t.Status != requests.Absent {
				return requests.AddResult{Title: t, Duplicate: true}, nil
			}
			routing := fakeRequestRouting(t, media.UHDFilms)
			t.Anime = *in.Anime
			t.Profile = routing.NormalProfile
			if t.Anime {
				t.Profile = routing.AnimeProfile
			} else if in.FourK && routing.FourKProfile != "" {
				t.Profile = routing.FourKProfile
			}
			progress := 12
			t.Status, t.Progress, t.Added = requests.Downloading, &progress, time.Now()
			f.items[index] = t
			t.Poster, t.Overview = "", ""
			f.added = append(f.added, t)
			return requests.AddResult{Title: t}, nil
		}
		return requests.AddResult{Problem: "This title is no longer in the catalogue."}, nil
	case "list":
		out := append([]requests.Title{}, f.added...)
		slices.Reverse(out)
		return out, nil
	default:
		return nil, errors.New("unknown media request")
	}
}

func fakeRequestRouting(t requests.Title, uhd bool) requests.RoutingOptions {
	routing := requests.RoutingOptions{AnimeProfile: "[Anime] Remux-1080p", AnimeRoot: true}
	if t.Kind == requests.Series {
		routing.NormalProfile = "WEB-1080p"
		if t.Language == "Dutch" {
			routing.NormalProfile = "Dutch (Iglo-OS)"
		}
		return routing
	}
	routing.NormalProfile = "HD Bluray + WEB"
	routing.FourKProfile = "4K when available (Iglo-OS)"
	if t.Language == "Dutch" {
		routing.NormalProfile = "Dutch (Iglo-OS)"
		routing.FourKProfile = "Dutch 4K (Iglo-OS)"
	}
	if uhd {
		routing.FourKDefault = true
		routing.NormalProfile = routing.FourKProfile
		routing.FourKProfile = ""
	}
	return routing
}
