package main

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"iglo/internal/agent"
	"iglo/internal/video"
	"iglo/internal/videosvc"
)

type fakeVideo struct {
	mu             sync.Mutex
	server         *http.Server
	port           int
	secret         string
	manager        string
	cert           *tls.Certificate
	pem            []byte
	pairing        *videosvc.Pairing
	viewers        []videosvc.Viewer
	devices        []videosvc.Device
	scan           *videosvc.ActiveScan
	last           *videosvc.ScanResult
	share          string
	approval       *videosvc.Approval
	imports        *mockVideoImports
	catalogueState string

	arrVMID        int
	arrIP          string
	arrArtwork     string
	arrArtworkVMID int
}

func newFakeVideo() (*fakeVideo, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &fakeVideo{port: listener.Addr().(*net.TCPAddr).Port}
	if err := f.reset(); err != nil {
		listener.Close()
		return nil, err
	}
	f.share, _ = mockVideoInstall()
	f.server = &http.Server{
		Handler: http.HandlerFunc(f.control), ReadHeaderTimeout: 4 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.cert == nil || videoSwitch("video-service-down") {
				return nil, errors.New("fake Video is offline")
			}
			return f.cert, nil
		}},
	}
	go func() { _ = f.server.ServeTLS(listener, "", "") }()
	return f, nil
}

func (f *fakeVideo) reset() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var secret [32]byte
	rand.Read(secret[:])
	credential := hex.EncodeToString(secret[:])
	imports, viewer, err := newMockVideoImports(credential)
	if err != nil {
		return err
	}
	if f.imports != nil {
		f.imports.close()
	}
	f.imports = imports
	f.catalogueState = "ok"
	f.secret, f.manager, f.share = credential, "", ""
	f.arrVMID, f.arrIP = 0, ""
	f.cert, f.pem, f.scan, f.last, f.approval = nil, nil, nil, nil, nil
	f.pairing = &videosvc.Pairing{ID: "pg_living_room", Code: "184362", Label: "Living Room TV", SourceIP: "192.168.1.25", AgeSeconds: 30}
	f.viewers = []videosvc.Viewer{viewer}
	f.devices = []videosvc.Device{{
		DeviceGrant: videosvc.DeviceGrant{ID: "dv_kitchen", Label: "Kitchen TV", ViewerID: viewer.ID, LibraryIDs: []string{imports.libraries[0].ID}},
		PairedAt:    time.Now().UTC().Add(-time.Hour),
	}}
	return nil
}

func videoSwitch(name string) bool {
	_, err := os.Stat(statePath(name))
	return err == nil
}

func mockVideoInstall() (string, netip.Prefix) {
	raw, _ := os.ReadFile(statePath("video-installed"))
	share, cidr, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	address, _ := netip.ParsePrefix(cidr)
	return share, address
}

func (f *fakeInstalls) installVideo(answers string, write func(string)) int {
	var binding, cidr string
	for line := range strings.Lines(answers) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "VIDEOS_BINDING":
			binding = value
		case "VIDEO_ADDRESS":
			cidr = value
		}
	}
	address, err := netip.ParsePrefix(cidr)
	if err != nil {
		write("Choose a static Video address")
		return 1
	}
	manifest, err := os.ReadFile(statePath("bindings/" + binding + ".conf"))
	if err != nil || !strings.Contains(string(manifest), "ROLE=videos\n") || videoSwitch("fail-video-install") {
		write("Connect the Videos share in Storage first")
		return 1
	}
	if err := bindVideos(220, answers); err != nil {
		return 1
	}
	if err := f.video.reset(); err != nil {
		write("Could not start the fake Video catalogue")
		return 1
	}
	f.video.mu.Lock()
	f.video.share = binding
	f.video.mu.Unlock()
	_ = os.Remove(statePath("video-stopped"))
	if err := os.WriteFile(statePath("video-installed"), []byte(binding+"\n"+address.String()), 0600); err != nil {
		return 1
	}
	write("==> Waiting for the manager to provision Video HTTPS")
	for range 30 {
		f.video.mu.Lock()
		provisioned := f.video.cert != nil
		f.video.mu.Unlock()
		if provisioned {
			write("IGLO app video 220 " + address.Addr().String())
			return 0
		}
		time.Sleep(time.Second)
	}
	write("The manager did not provision the fake Video certificate")
	_ = os.Remove(statePath("video-installed"))
	_ = os.Remove(statePath("binding-containers/220.conf"))
	return 1
}

func (f *fakeVideo) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/video/{vmid}/arr", f.arrConnection)
	mux.HandleFunc("DELETE /v1/apps/media/{vmid}/video-webhook", f.removeArrConnection)
	mux.HandleFunc("GET /v1/video/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("vmid") != "220" || !videoSwitch("video-installed") || videoSwitch("video-stopped") {
			http.Error(w, "the Video guest is unavailable", http.StatusServiceUnavailable)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		_, address := mockVideoInstall()
		writeJSON(w, agent.VideoConnection{Address: address.Addr().String(), DevPort: f.port, Credential: f.secret, ManagerIP: f.manager, Certificate: f.pem})
	})
	mux.HandleFunc("PUT /v1/video/{vmid}/certificate", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("vmid") != "220" || !videoSwitch("video-installed") || videoSwitch("video-stopped") {
			http.Error(w, "the Video guest is unavailable", http.StatusServiceUnavailable)
			return
		}
		var in agent.VideoCertificate
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil || net.ParseIP(in.ManagerIP) == nil {
			http.Error(w, "invalid Video certificate or manager address", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(in.Leaf) != 0 {
			cert, err := tls.X509KeyPair(in.Leaf, in.Key)
			if err != nil {
				http.Error(w, "invalid Video certificate", http.StatusBadRequest)
				return
			}
			f.cert, f.pem = &cert, in.Leaf
		}
		f.manager = in.ManagerIP
		w.WriteHeader(http.StatusNoContent)
	})
}

func (f *fakeVideo) control(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !videoSwitch("video-installed") || videoSwitch("video-stopped") || videoSwitch("video-service-down") {
		mockVideoError(w, 503, "internal_error", "")
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/health" {
		writeJSON(w, map[string]any{"status": "ok", "api_version": 1})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.secret {
		mockVideoError(w, 401, "unauthorized", "")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/control/catalogue/") {
		if videoSwitch("video-catalogue-unsupported") {
			mockVideoError(w, 404, "not_found", "")
			return
		}
		status := f.status()
		if status.State == "unavailable" {
			mockVideoError(w, 503, "library_unavailable", "mount_missing")
			return
		}
		if status.State != f.catalogueState {
			for _, library := range f.imports.libraries {
				if err := f.imports.store.SetLibraryState(r.Context(), library.ID, status.State, ""); err != nil {
					mockVideoError(w, 500, "internal_error", "")
					return
				}
			}
			f.catalogueState = status.State
		}
		f.imports.control.ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/control/import") {
		f.imports.control.ServeHTTP(w, r)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/control/status":
		writeJSON(w, f.status())
	case "GET /api/v1/control/pairing/pending":
		items := []videosvc.Pairing{}
		if f.pairing != nil {
			items = append(items, *f.pairing)
		}
		writeJSON(w, videosvc.Items[videosvc.Pairing]{Items: items})
	case "POST /api/v1/control/pairing/approve":
		f.approve(w, r)
	case "GET /api/v1/control/devices":
		writeJSON(w, videosvc.Items[videosvc.Device]{Items: f.devices})
	case "GET /api/v1/control/viewers":
		writeJSON(w, videosvc.Items[videosvc.Viewer]{Items: f.viewers})
	case "PUT /api/v1/control/viewers":
		f.saveViewer(w, r)
	case "POST /api/v1/control/rescan":
		if videoSwitch("video-share-unavailable") {
			mockVideoError(w, 503, "library_unavailable", "mount_missing")
			return
		}
		f.status()
		if f.scan == nil {
			f.scan = &videosvc.ActiveScan{ID: video.NewID("sc"), Status: "running", StartedAt: time.Now().UTC()}
		}
		writeMockVideo(w, 202, videosvc.QueuedScan{ID: f.scan.ID, Status: "queued"})
	default:
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/control/devices/"); ok && r.Method == http.MethodDelete {
			f.revoke(w, id)
			return
		}
		http.NotFound(w, r)
	}
}

func (f *fakeVideo) status() videosvc.Status {
	state := "ok"
	now := time.Now().UTC()
	if f.arrIP != "" && f.scan == nil && os.Remove(statePath("video-arr-import")) == nil {
		f.scan = &videosvc.ActiveScan{ID: video.NewID("sc"), Status: "running", StartedAt: now}
	}
	if f.last == nil {
		f.last = &videosvc.ScanResult{ID: "sc_example", Outcome: "succeeded", StartedAt: now.Add(-time.Minute), FinishedAt: now}
	}
	if f.scan != nil {
		if time.Since(f.scan.StartedAt) < 6*time.Second {
			state = "scanning"
		} else {
			f.last = &videosvc.ScanResult{ID: f.scan.ID, Outcome: "succeeded", StartedAt: f.scan.StartedAt, FinishedAt: f.scan.StartedAt.Add(6 * time.Second)}
			f.scan = nil
		}
	}
	snapshot := "cs_example"
	status := videosvc.Status{State: state, Share: videosvc.Share{ID: f.share, Label: f.share, Access: "read_only"}, Snapshot: &snapshot,
		Libraries: f.imports.libraries, ActiveScan: f.scan, LastScan: f.last}
	if videoSwitch("video-share-unavailable") {
		reason := "mount_missing"
		status.State, status.Reason = "unavailable", &reason
		status.LastScan = &videosvc.ScanResult{ID: "sc_unavailable", Outcome: "failed", Reason: &reason, StartedAt: f.last.FinishedAt, FinishedAt: f.last.FinishedAt}
	}
	return status
}

func (f *fakeVideo) approve(w http.ResponseWriter, r *http.Request) {
	var input videosvc.ApproveRequest
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		mockVideoError(w, 400, "invalid_request", "")
		return
	}
	if f.pairing == nil || input.PairingID != f.pairing.ID || input.Code != f.pairing.Code {
		if f.approval != nil && input.PairingID == f.approval.PairingID && input.ViewerID == f.approval.Viewer.ID && input.Code == "184362" {
			writeJSON(w, f.approval)
			return
		}
		mockVideoError(w, 404, "pairing_not_found", "")
		return
	}
	index := slices.IndexFunc(f.viewers, func(viewer videosvc.Viewer) bool { return viewer.ID == input.ViewerID })
	if index < 0 {
		mockVideoError(w, 404, "not_found", "")
		return
	}
	viewer := f.viewers[index]
	device := videosvc.DeviceGrant{ID: "dv_living_room", Label: f.pairing.Label, ViewerID: viewer.ID, LibraryIDs: viewer.LibraryIDs}
	f.approval = &videosvc.Approval{Status: "approved", PairingID: f.pairing.ID, Device: device, Viewer: viewer}
	f.pairing = nil
	// The dev TV exchanges its challenge as soon as the manager approves it.
	f.devices = append(f.devices, videosvc.Device{DeviceGrant: device, PairedAt: time.Now().UTC()})
	writeJSON(w, f.approval)
}

func (f *fakeVideo) revoke(w http.ResponseWriter, id string) {
	for i := range f.devices {
		if f.devices[i].ID == id {
			if f.devices[i].RevokedAt == nil {
				now := time.Now().UTC()
				f.devices[i].RevokedAt = &now
			}
			writeJSON(w, videosvc.Revocation{Device: f.devices[i]})
			return
		}
	}
	mockVideoError(w, 404, "not_found", "")
}

func (f *fakeVideo) saveViewer(w http.ResponseWriter, r *http.Request) {
	var viewer videosvc.Viewer
	if json.NewDecoder(r.Body).Decode(&viewer) != nil || strings.TrimSpace(viewer.Label) == "" || viewer.LibraryIDs == nil {
		mockVideoError(w, 400, "invalid_request", "")
		return
	}
	for _, id := range viewer.LibraryIDs {
		if !slices.ContainsFunc(f.imports.libraries, func(lib video.Library) bool { return lib.ID == id }) {
			mockVideoError(w, 400, "invalid_request", "")
			return
		}
	}
	saved, err := f.imports.store.SaveViewer(r.Context(), viewer.ID, viewer.Label, viewer.LibraryIDs)
	if err != nil {
		if errors.Is(err, video.ErrNotFound) {
			mockVideoError(w, 404, "not_found", "")
		} else {
			mockVideoError(w, 500, "internal_error", "")
		}
		return
	}
	viewer = videosvc.Viewer{ID: saved.ID, Label: saved.Label, LibraryIDs: saved.LibraryIDs}
	if i := slices.IndexFunc(f.viewers, func(row videosvc.Viewer) bool { return row.ID == viewer.ID }); i >= 0 {
		f.viewers[i] = viewer
	} else {
		f.viewers = append(f.viewers, viewer)
	}
	writeMockVideo(w, 200, videosvc.ViewerResult{Viewer: viewer})
}

func writeMockVideo(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func mockVideoError(w http.ResponseWriter, status int, code, reason string) {
	writeMockVideo(w, status, map[string]any{"error": map[string]string{"code": code, "reason": reason}})
}
