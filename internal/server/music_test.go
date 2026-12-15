package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NickBevers/iglo-music/downloader"
)

type approvalApps struct {
	Apps
	ids []string
	err error
}

func (a *approvalApps) ApproveMusic(_ context.Context, id string) error {
	a.ids = append(a.ids, id)
	return a.err
}

func TestMusicApprovalRoute(t *testing.T) {
	fake := &approvalApps{}
	server, _ := newTestServerWithOptions(t, func(options *Options) { options.Apps = fake })
	const id = "0123456789abcdef0123456789abcdef"
	path := server.URL + "/api/music/jobs/" + id + "/without-vpn"
	response := request(t, http.MethodPost, path, "", nil)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || len(fake.ids) != 0 {
		t.Fatal("approval without a session", response.Status)
	}
	cookie := login(t, server)
	response = request(t, http.MethodPost, server.URL+"/api/music/jobs/bad/without-vpn", "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || len(fake.ids) != 0 {
		t.Fatal("invalid approval", response.Status)
	}
	response = request(t, http.MethodPost, path, "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent || len(fake.ids) != 1 || fake.ids[0] != id {
		t.Fatal("approval did not reach the requested job", response.Status)
	}
	fake.err = downloader.ErrApproval
	response = request(t, http.MethodPost, path, "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatal("ineligible approval", response.Status)
	}
}

type queueApps struct {
	Apps
	batch  downloader.Batch
	action downloader.Action
}

func (a *queueApps) SubmitMusicBatch(_ context.Context, batch downloader.Batch) ([]downloader.BatchResult, error) {
	a.batch = batch
	return []downloader.BatchResult{{Job: &downloader.Job{Input: downloader.Input{URL: batch.Links[0]}}}}, nil
}

func (a *queueApps) ActOnMusic(_ context.Context, action downloader.Action) (downloader.ActionResult, error) {
	a.action = action
	return downloader.ActionResult{Error: "This job has already finished"}, nil
}

func TestMusicQueueRoutes(t *testing.T) {
	fake := &queueApps{}
	server, _ := newTestServerWithOptions(t, func(options *Options) { options.Apps = fake })
	batchPath := server.URL + "/api/music/jobs/batch"
	actionPath := server.URL + "/api/music/jobs/action"
	batch := `{"links":["https://youtu.be/12345678901"],"video":true}`
	response := request(t, http.MethodPost, batchPath, batch, nil)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || len(fake.batch.Links) != 0 {
		t.Fatal("unauthenticated batch reached the service")
	}
	cookie := login(t, server)
	for _, test := range []struct {
		path, body string
		want       int
	}{
		{batchPath, `{"links":[]}`, http.StatusBadRequest},
		{batchPath, batch, http.StatusAccepted},
		{actionPath, `{"action":"retry","id":"invalid"}`, http.StatusBadRequest},
		{actionPath, `{"action":"cancel","id":"0123456789abcdef0123456789abcdef"}`, http.StatusConflict},
	} {
		response := request(t, http.MethodPost, test.path, test.body, cookie)
		response.Body.Close()
		if response.StatusCode != test.want {
			t.Fatalf("%s: got %d, want %d", test.path, response.StatusCode, test.want)
		}
	}
	if len(fake.batch.Links) != 1 || !fake.batch.Video || fake.action.Kind != "cancel" {
		t.Fatal(fake)
	}
}

type libraryTokenApps struct {
	Apps
	token string
	calls int
	err   error
}

func (a *libraryTokenApps) MusicLibraryToken(context.Context) (string, error) {
	a.calls++
	return a.token, a.err
}

func TestMusicLibraryToken(t *testing.T) {
	fake := &libraryTokenApps{token: strings.Repeat("12ab", 16)}
	var logs bytes.Buffer
	handler := New(Options{Auth: newTestAuth(), Apps: fake, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	fetch := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/music/library-token", nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := fetch(nil); w.Code != http.StatusUnauthorized || fake.calls != 0 {
		t.Fatal("unauthenticated token request")
	}
	cookie := loginHandler(t, handler)
	w := fetch(cookie)
	var result struct {
		Token string `json:"token"`
	}
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Token != fake.token || fake.calls != 1 {
		t.Fatal("expected an uncached token for the admin")
	}
	fake.err = errors.New(fake.token)
	if w = fetch(cookie); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), fake.token) {
		t.Fatal("agent error must stay private")
	}
	if strings.Contains(logs.String(), fake.token) {
		t.Fatal("token reached the log")
	}
}
