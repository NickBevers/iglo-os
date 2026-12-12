package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"iglo/internal/agent"
)

func TestVideoArrArtworkFollowsMediaGuest(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"video-installed", "media-installed"} {
		if err := os.WriteFile(statePath(name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fake := &fakeVideo{}
	request := func(action string, vmid int, address string, enable bool, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"action":%q,"mediaVmid":%d,"mediaAddress":%q,"enableArtwork":%t}`, action, vmid, address, enable)
		r := httptest.NewRequest(http.MethodPost, "/v1/video/220/arr", strings.NewReader(body))
		r.SetPathValue("vmid", "220")
		fake.arrConnection(w, r)
		var state agent.VideoArrState
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.ArtworkMetadata != want {
			t.Fatalf("%s for %d returned %d %s, expected artwork status %q", action, vmid, w.Code, w.Body, want)
		}
	}
	request(agent.VideoArrConnect, 130, "192.168.1.150", true, agent.VideoArrArtworkOn)
	request(agent.VideoArrDisconnect, 130, "", false, agent.VideoArrArtworkOn)
	request(agent.VideoArrSync, 130, "192.168.1.150", false, agent.VideoArrArtworkOn)
	request(agent.VideoArrSync, 131, "192.168.1.151", false, "")
	request(agent.VideoArrSync, 130, "192.168.1.150", false, "")
}
