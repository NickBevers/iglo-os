package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iglo/internal/requests"
)

func TestMediaRequestRouteValidation(t *testing.T) {
	mux := http.NewServeMux()
	RegisterMediaRequests(mux, func(_ context.Context, action string, vmid int, body any) (any, error) {
		query, ok := body.(*requests.Search)
		if action != "search" || vmid != 130 || !ok || query.Query != "Matrix" {
			t.Errorf("unexpected command: %s %d %+v", action, vmid, body)
		}
		return []requests.Title{}, nil
	})
	for _, test := range []struct {
		action, body string
		status       int
	}{
		{"search", `{"vmid":130,"search":{"kind":"film","query":" Matrix "}}`, 200},
		{"search", `{"vmid":5,"search":{"kind":"film","query":"Matrix"}}`, 400},
		{"search", `{"vmid":130,"search":{"kind":"film","query":"\"}}`, 400},
		{"search", fmt.Sprintf(`{"vmid":130,"search":{"kind":"film","query":"%s"}}`, strings.Repeat("x", 5000)), 400},
		{"add", `{"vmid":130,"add":{"kind":"series","id":9,"anime":false,"seasons":"second"}}`, 400},
		{"add", `{"vmid":130,"add":{"kind":"film","id":-4,"anime":false}}`, 400},
		{"add", `{"vmid":130,"add":{"kind":"film","id":9}}`, 400},
		{"add", `{"vmid":130,"add":{"kind":"film","id":9,"anime":"true"}}`, 400},
		{"list", `{"vmid":130,"add":{"kind":"film","id":1}}`, 400},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/apps/media/requests/"+test.action, strings.NewReader(test.body)))
		if rec.Code != test.status {
			t.Errorf("%s received status %d, want %d", test.action, rec.Code, test.status)
		}
	}
}

func TestMediaRequestBodyGoesOnStdin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pct")
	script := `#!/bin/sh
[ "$#" -eq 6 ] || exit 1
[ "$1 $2 $3 $4 $5 $6" = "exec 130 -- /usr/local/bin/iglo-arr requests search" ] || exit 1
[ "$(/bin/cat)" = '{"kind":"film","query":"The Matrix"}' ] || exit 1
printf '[{"kind":"film","id":603,"title":"The Matrix","status":"available"}]'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	data, err := guestMediaRequest(t.Context(), "search", 130, &requests.Search{Kind: requests.Film, Query: "The Matrix"})
	if err != nil {
		t.Fatal(err)
	}
	titles, ok := data.(*[]requests.Title)
	if !ok || len(*titles) != 1 || (*titles)[0].Status != requests.Available {
		t.Fatalf("unexpected result: %+v", data)
	}
}
