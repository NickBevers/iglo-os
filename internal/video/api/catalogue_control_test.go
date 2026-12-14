package api

import (
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func TestControlCatalogue(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	db, err := store.Open(ctx, store.Options{DatabasePath: filepath.Join(dir, "catalogue.sqlite"), MediaRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	libraries, err := db.ConfigureLibraries(ctx, []video.LibraryConfig{
		{Name: "Films", Folder: "films", Kind: video.Movies},
		{Name: "Private", Folder: "private", Kind: video.Movies},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, names := range [][]string{{"First film", "Second film"}, {"Private film"}} {
		var update store.ScanUpdate
		for _, name := range names {
			update.Files = append(update.Files, store.ScanFile{
				Path: name + ".mkv", Identity: name,
				Items: []store.ScanItem{{Identity: name, Kind: video.FilmItem, Metadata: video.Metadata{Title: name}}},
			})
		}
		if err := db.Publish(ctx, libraries[i].ID, update); err != nil {
			t.Fatal(err)
		}
	}

	viewer, err := db.SaveViewer(ctx, "", "Viewer", []string{libraries[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	emptyViewer, err := db.SaveViewer(ctx, "", "No libraries", nil)
	if err != nil {
		t.Fatal(err)
	}
	const managerToken, deviceToken = "test-manager-token", "test-device-token"
	proof := sha256.Sum256([]byte("test-pairing-proof"))
	pairing, err := db.CreatePairing(ctx, "TV", "192.0.2.1", "123456", proof)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApprovePairing(ctx, pairing.ID, pairing.Code, viewer.ID); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(deviceToken))
	if _, err := db.ExchangePairing(ctx, pairing.ID, proof, hash); err != nil {
		t.Fatal(err)
	}
	scope, err := db.Authenticate(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	page, err := db.Browse(ctx, scope, libraries[0].ID, "", store.PageRequest{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("seed catalogue: %#v, %v", page, err)
	}
	item := page.Items[0].ID
	if _, err := db.MarkWatched(ctx, scope, item, "test-watched", true); err != nil {
		t.Fatal(err)
	}
	other, err := db.Browse(ctx, store.Scope{LibraryIDs: []string{libraries[1].ID}}, libraries[1].ID, "", store.PageRequest{})
	if err != nil || len(other.Items) != 1 {
		t.Fatalf("seed private catalogue: %#v, %v", other, err)
	}
	private := other.Items[0].ID

	s := &Server{store: db, controlHash: sha256.Sum256([]byte(managerToken)), logger: slog.New(slog.DiscardHandler),
		lan: http.NewServeMux(), control: http.NewServeMux()}
	s.routes()

	check := func(handler http.Handler, method, path, token string, status int, contains string) string {
		t.Helper()
		req := httptest.NewRequest(method, "https://video.local/api/v1/"+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != status || !strings.Contains(body, contains) {
			t.Fatalf("%s %s: got %d %s, want %d %q", method, path, rec.Code, body, status, contains)
		}
		return body
	}
	control, lan := s.Control(), s.LAN()
	get := func(path string, status int, contains string) string {
		t.Helper()
		return check(control, "GET", "control/catalogue/"+path, managerToken, status, contains)
	}

	check(control, "GET", "control/catalogue/libraries", "", 401, "unauthorized")
	check(control, "GET", "control/catalogue/libraries", deviceToken, 401, "unauthorized")
	check(lan, "GET", "control/catalogue/libraries", managerToken, 404, "not_found")
	check(lan, "GET", "libraries?viewer_id="+viewer.ID, deviceToken, 400, "invalid_request")

	for _, route := range []struct{ path, match string }{
		{"libraries", "Films"},
		{"libraries/" + libraries[0].ID + "/browse?sort=added_desc", "First film"},
		{"search?q=film", "First film"},
		{"items/" + item, `"watched":true`},
		{"libraries/" + libraries[0].ID + "/recently-added", `"items":`},
	} {
		device := check(lan, "GET", route.path, deviceToken, 200, route.match)
		sep := "?"
		if strings.Contains(route.path, "?") {
			sep = "&"
		}
		manager := get(route.path+sep+"viewer_id="+viewer.ID, 200, route.match)
		if manager != device || strings.Contains(manager, "Private") {
			t.Fatalf("viewer scope differs from device scope on %s", route.path)
		}
	}
	get("libraries?viewer_id=unknown", 404, "not_found")
	get("libraries?viewer_id="+emptyViewer.ID, 200, `"items":[]`)
	get("libraries?viewer_id=bad%2Fid", 400, "invalid_request")
	get("libraries?viewer_id=", 400, "invalid_request")
	get("libraries", 200, "Private")
	get("items/"+item, 200, `"viewer":null`)
	get("items/"+private+"?viewer_id="+viewer.ID, 404, "not_found")
	get("items/"+private+"/artwork/primary?width=160&viewer_id="+viewer.ID, 404, "not_found")
	get("series/"+item+"/seasons", 404, "not_found")
	get("seasons/"+item+"/episodes", 404, "not_found")

	browse := "libraries/" + libraries[0].ID + "/browse?limit=1"
	var first store.Page[video.Item]
	if err := json.Unmarshal([]byte(get(browse, 200, `"viewer":null`)), &first); err != nil || first.NextCursor == nil {
		t.Fatalf("first page has no cursor: %+v, %v", first, err)
	}
	get(browse+"&cursor="+*first.NextCursor, 200, "Second film")
	get(browse+"&cursor="+*first.NextCursor+"&viewer_id="+viewer.ID, 410, "cursor_expired")
	get("search?q=film&limit=101", 400, "invalid_request")

	for _, route := range []struct{ method, path string }{
		{"POST", "items/" + item + "/playback-info"},
		{"GET", "streams/example"},
		{"GET", "subtitles/example"},
		{"POST", "items/" + item + "/progress"},
		{"POST", "items/" + item + "/watched"},
		{"POST", "items/" + item + "/unwatched"},
		{"GET", "continue-watching"},
		{"GET", "next-up"},
	} {
		for _, prefix := range []string{"control/", "control/catalogue/"} {
			check(control, route.method, prefix+route.path, managerToken, 404, "not_found")
		}
	}
}
