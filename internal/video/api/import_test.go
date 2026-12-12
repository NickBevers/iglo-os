package api

import (
	"crypto/sha256"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func TestImportControlRoutes(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), store.Options{DatabasePath: filepath.Join(dir, "catalogue.sqlite"), MediaRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	viewer, err := db.SaveViewer(t.Context(), "", "Viewer", nil)
	if err != nil {
		t.Fatal(err)
	}
	const token = "test-manager-token"
	s := &Server{store: db, controlHash: sha256.Sum256([]byte(token)), logger: slog.New(slog.DiscardHandler),
		lan: http.NewServeMux(), control: http.NewServeMux()}
	s.routes()

	check := func(method, path, body, bearer, addr string, handler http.Handler, status int, contains string) {
		t.Helper()
		req := httptest.NewRequest(method, "https://video.local/api/v1/control/"+path, strings.NewReader(body))
		req.RemoteAddr = addr
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
			t.Fatalf("%s %s: got %d %s, want %d %q", method, path, rec.Code, rec.Body.String(), status, contains)
		}
	}
	preview := `{"viewer_id":"` + viewer.ID + `","entries":[{"source_item_id":"jf_one","path":"movies/missing.mkv","played":true}]}`
	apply := `{"import_id":"batch",` + preview[1:]
	for _, route := range []struct{ method, suffix, body string }{
		{"POST", "import/preview", preview},
		{"POST", "import", apply},
		{"GET", "imports", ""},
		{"DELETE", "imports/batch", ""},
	} {
		check(route.method, route.suffix, route.body, "", "192.0.2.1:1234", s.Control(), 401, "unauthorized")
		check(route.method, route.suffix, route.body, "device-token", "192.0.2.2:1234", s.Control(), 401, "unauthorized")
		check(route.method, route.suffix, route.body, token, "192.0.2.3:1234", s.LAN(), 404, "not_found")
	}
	const addr = "192.0.2.4:1234"
	control := s.Control()
	check("POST", "import/preview", preview, token, addr, control, 200, "file_not_indexed")
	check("POST", "import/preview", `{"viewer_id":"missing","entries":[]}`, token, addr, control, 404, "not_found")
	check("POST", "import/preview", `{"unknown":true}`, token, addr, control, 400, "invalid_request")
	check("GET", "imports", "", token, addr, control, 200, `"items":[]`)
	check("POST", "import", apply, token, addr, control, 200, `"applied":0`)
	check("POST", "import", apply, token, addr, control, 200, `"applied":0`)
	check("POST", "import", strings.Replace(apply, "missing.mkv", "other.mkv", 1), token, addr, control, 409, "import_conflict")
	check("GET", "imports", "", token, addr, control, 200, `"import_id":"batch"`)
	check("GET", "imports?before=bad", "", token, addr, control, 400, "invalid_request")
	check("DELETE", "imports/absent", "", token, addr, control, 404, "import_not_found")
	check("DELETE", "imports/batch", "", token, addr, control, 200, `"restored":0,"kept":[]`)
	check("GET", "imports", "", token, addr, control, 200, `"rollback":{"restored":0,"kept":0}`)

	tooMany := video.ImportInput{ViewerID: viewer.ID, Entries: make([]video.ImportEntry, video.ImportMaxEntries+1)}
	if _, err := db.PreviewImport(t.Context(), tooMany); err != video.ErrImportTooLarge {
		t.Fatalf("batch limit error = %v", err)
	}
}
