package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"iglo/internal/proxmox"
	"iglo/internal/requests"
)

type requestTestProxmox struct{ fakeProxmox }

func (p *requestTestProxmox) Resources(context.Context) ([]proxmox.Resource, error) {
	return []proxmox.Resource{
		{VMID: 130, Type: "lxc", Status: "running", Tags: "media"},
		{VMID: 131, Type: "lxc", Status: "running", Tags: "iglo;media", Template: 1},
		{VMID: 132, Type: "lxc", Status: "running", Tags: "iglo;media"},
	}, nil
}

type requestTestAgent struct {
	offlineAgent
	searches atomic.Int32
	adds     atomic.Int32
}

func (a *requestTestAgent) SearchMediaRequests(_ context.Context, vmid int, in requests.Search) ([]requests.Title, error) {
	a.searches.Add(1)
	if vmid != 132 || in.Kind != requests.Film || in.Query != "Matrix" {
		return nil, context.Canceled
	}
	return []requests.Title{{Kind: in.Kind, ID: 603, Title: "The Matrix", Poster: "https://image.tmdb.org/t/p/original/poster.jpg"}}, nil
}

func (a *requestTestAgent) AddMediaRequest(_ context.Context, vmid int, in requests.Add) (requests.AddResult, error) {
	if vmid != 132 || in.Kind != requests.Film || in.ID != 603 {
		return requests.AddResult{}, context.Canceled
	}
	if a.adds.Add(1) > 1 {
		return requests.AddResult{Duplicate: true}, nil
	}
	return requests.AddResult{Title: requests.Title{Kind: in.Kind, ID: in.ID, Title: "The Matrix"}}, nil
}

func (a *requestTestAgent) ListMediaRequests(context.Context, int) ([]requests.Title, error) {
	return []requests.Title{}, nil
}

func TestManagerRequestRoutes(t *testing.T) {
	fake := &requestTestAgent{}
	server, _ := newTestServerWithOptions(t, func(o *Options) {
		o.Agent = fake
		o.Proxmox = &requestTestProxmox{}
	})
	search := server.URL + "/api/requests/search?kind=film&q=Matrix"
	anon := request(t, "GET", search, "", nil)
	anon.Body.Close()
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous search got %d", anon.StatusCode)
	}
	login := request(t, "POST", server.URL+"/api/auth/login", `{"username":"admin","password":"secret","code":"`+currentCode(t)+`"}`, nil)
	login.Body.Close()
	if login.StatusCode != http.StatusOK || len(login.Cookies()) == 0 {
		t.Fatalf("login got %d", login.StatusCode)
	}
	cookie := login.Cookies()[0]
	for range 2 {
		res := request(t, "GET", search, "", cookie)
		var titles []requests.Title
		err := json.NewDecoder(res.Body).Decode(&titles)
		res.Body.Close()
		if res.StatusCode != 200 || err != nil || len(titles) != 1 ||
			!strings.HasPrefix(titles[0].Poster, "/api/requests/poster?") || !strings.Contains(titles[0].Poster, "w342") {
			t.Fatalf("search got %d %+v %v", res.StatusCode, titles, err)
		}
	}
	if fake.searches.Load() != 1 {
		t.Fatalf("searches: %d", fake.searches.Load())
	}

	const body = `{"kind":"film","id":603,"anime":false}`
	addURL := server.URL + "/api/requests"
	noHeader, err := http.NewRequest("POST", addURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	noHeader.AddCookie(cookie)
	res, err := server.Client().Do(noHeader)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || fake.adds.Load() != 0 {
		t.Fatalf("request without CSRF header got %d", res.StatusCode)
	}
	for _, status := range []int{http.StatusCreated, http.StatusConflict} {
		res := request(t, "POST", addURL, body, cookie)
		res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("add got %d, want %d", res.StatusCode, status)
		}
	}
	res = request(t, "GET", search, "", cookie)
	res.Body.Close()
	if res.StatusCode != 200 || fake.searches.Load() != 2 {
		t.Fatalf("search cache was not invalidated: %d, %d", res.StatusCode, fake.searches.Load())
	}
}
