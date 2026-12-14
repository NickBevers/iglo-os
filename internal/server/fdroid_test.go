package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"iglo/internal/agent"
	"iglo/internal/apps"
)

type fakeFDroidApps struct {
	Apps
	repository agent.FDroidRepository
	err        error
}

func (f fakeFDroidApps) FDroidRepository(context.Context) (agent.FDroidRepository, error) {
	return f.repository, f.err
}

func TestFDroidRepositoryRoute(t *testing.T) {
	want := agent.FDroidRepository{URL: "http://192.168.1.230:8794/repo", Fingerprint: strings.Repeat("12", 32), QRPNG: "public QR"}
	for _, test := range []struct {
		name       string
		service    Apps
		wantStatus int
	}{
		{"success", fakeFDroidApps{repository: want}, http.StatusOK},
		{"not installed", fakeFDroidApps{err: apps.ErrNotInstalled}, http.StatusConflict},
		{"unavailable", &fakeApps{}, http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := newTestServerWithOptions(t, func(options *Options) { options.Apps = test.service })
			url := server.URL + "/api/apps/fdroid/repository"
			response := request(t, http.MethodGet, url, "", nil)
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("without session: %s", response.Status)
			}
			response = request(t, http.MethodGet, url, "", login(t, server))
			defer response.Body.Close()
			if response.StatusCode != test.wantStatus {
				t.Fatalf("status = %s, want %d", response.Status, test.wantStatus)
			}
			if test.wantStatus == http.StatusOK {
				var got agent.FDroidRepository
				if err := json.NewDecoder(response.Body).Decode(&got); err != nil || got != want {
					t.Fatalf("repository = %+v, %v, want %+v", got, err, want)
				}
			}
		})
	}
}
