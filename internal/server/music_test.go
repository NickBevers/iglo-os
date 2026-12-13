package server

import (
	"context"
	"net/http"
	"testing"

	"iglo/internal/music"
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
	fake.err = music.ErrApproval
	response = request(t, http.MethodPost, path, "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatal("ineligible approval", response.Status)
	}
}
