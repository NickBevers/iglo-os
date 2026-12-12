package server

import (
	"context"
	"io"
	"strings"
	"testing"

	"iglo/internal/videosvc"
)

type fakeVideoRoutes struct {
	unavailable bool
}

func (f fakeVideoRoutes) Status(context.Context) (videosvc.Status, error) {
	if f.unavailable {
		return videosvc.Status{}, &videosvc.Error{Status: 404, Code: "not_installed", Message: "Install Video from Apps."}
	}
	return videosvc.Status{State: "ok", Address: "192.168.1.220", Port: 8791}, nil
}

func (fakeVideoRoutes) Pairings(context.Context) (videosvc.Items[videosvc.Pairing], error) {
	return videosvc.Items[videosvc.Pairing]{Items: []videosvc.Pairing{{ID: "pg_room"}}}, nil
}

func (fakeVideoRoutes) Approve(_ context.Context, in videosvc.ApproveRequest) (videosvc.Approval, error) {
	return videosvc.Approval{Status: "approved", PairingID: in.PairingID, Viewer: videosvc.Viewer{ID: in.ViewerID}}, nil
}

func (fakeVideoRoutes) Devices(context.Context) (videosvc.Items[videosvc.Device], error) {
	return videosvc.Items[videosvc.Device]{Items: []videosvc.Device{{DeviceGrant: videosvc.DeviceGrant{ID: "dv_room"}}}}, nil
}

func (fakeVideoRoutes) Revoke(_ context.Context, id string) (videosvc.Revocation, error) {
	return videosvc.Revocation{Device: videosvc.Device{DeviceGrant: videosvc.DeviceGrant{ID: id}}}, nil
}

func (fakeVideoRoutes) Viewers(context.Context) (videosvc.Items[videosvc.Viewer], error) {
	return videosvc.Items[videosvc.Viewer]{Items: []videosvc.Viewer{{ID: "vw_test"}}}, nil
}

func (fakeVideoRoutes) SaveViewer(_ context.Context, in videosvc.Viewer) (videosvc.ViewerResult, error) {
	return videosvc.ViewerResult{Viewer: in}, nil
}

func (fakeVideoRoutes) Rescan(context.Context) (videosvc.QueuedScan, error) {
	return videosvc.QueuedScan{ID: "sc_example", Status: "queued"}, nil
}

func TestVideoRoutes(t *testing.T) {
	server, _ := newTestServerWithOptions(t, func(o *Options) { o.Video = fakeVideoRoutes{} })
	cookie := login(t, server)
	for _, test := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"GET", "status", "", 200, `"port":8791`},
		{"GET", "pairings", "", 200, `"pairing_id":"pg_room"`},
		{"POST", "approve", `{"pairing_id":"pg_room","code":"123456","viewer_id":"vw_test"}`, 200, `"status":"approved"`},
		{"GET", "devices", "", 200, `"id":"dv_room"`},
		{"DELETE", "devices/dv_kitchen", "", 200, `"id":"dv_kitchen"`},
		{"GET", "viewers", "", 200, `"id":"vw_test"`},
		{"PUT", "viewers", `{"label":"Guest","library_ids":[]}`, 200, `"label":"Guest"`},
		{"PUT", "viewers", `{"id":"vw_test","label":"Edited","library_ids":["lb_test"]}`, 200, `"label":"Edited"`},
		{"PUT", "viewers", `{"unexpected":"field"}`, 400, `"invalid_request"`},
		{"POST", "rescan", "", 202, `"scan_id":"sc_example"`},
	} {
		t.Run(test.method+"/"+test.path+"/"+test.contains, func(t *testing.T) {
			url := server.URL + "/api/video/" + test.path
			if denied := request(t, test.method, url, test.body, nil); denied.StatusCode != 401 {
				t.Fatalf("unauthenticated status %d", denied.StatusCode)
			}
			got := request(t, test.method, url, test.body, cookie)
			body, err := io.ReadAll(got.Body)
			if err != nil || got.StatusCode != test.status || !strings.Contains(string(body), test.contains) {
				t.Fatalf("status %d body %s error %v", got.StatusCode, body, err)
			}
			if got.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("missing no-store for Video response")
			}
		})
	}
}

func TestVideoNotInstalled(t *testing.T) {
	server, _ := newTestServerWithOptions(t, func(o *Options) { o.Video = fakeVideoRoutes{unavailable: true} })
	got := request(t, "GET", server.URL+"/api/video/status", "", login(t, server))
	body, _ := io.ReadAll(got.Body)
	if got.StatusCode != 404 || !strings.Contains(string(body), `"code":"not_installed"`) {
		t.Fatalf("status %d body %s", got.StatusCode, body)
	}
}
