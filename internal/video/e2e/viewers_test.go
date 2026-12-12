package e2e

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

func TestSaveViewer(t *testing.T) {
	h := newHarness(t, "", "")
	libraries, err := h.db.LibraryStatus(t.Context())
	check(t, err)
	ids := []string{libraries[0].ID, libraries[1].ID}
	create := map[string]any{"label": "  Household  ", "library_ids": ids}
	const path = "/api/v1/control/viewers"
	h.send(h.lan, http.MethodPut, path, controlToken, create, nil, 404).code(t, "not_found")
	h.send(h.control, http.MethodPut, path, "", create, nil, 401).code(t, "unauthorized")

	var created struct{ Viewer store.Viewer }
	h.manager(http.MethodPut, "/viewers", create, 200).decode(t, &created)
	slices.Sort(ids)
	viewer := created.Viewer
	if viewer.ID == "" || viewer.Label != "Household" || !slices.Equal(viewer.LibraryIDs, ids) {
		t.Fatalf("unexpected created viewer %+v", viewer)
	}

	device := h.pair(viewer)
	var before store.Page[video.Library]
	res := h.device(http.MethodGet, "/libraries", device.Token, nil, nil, 200)
	res.decode(t, &before)
	if len(before.Items) != 2 || !slices.ContainsFunc(before.Items, func(l video.Library) bool { return l.ID == ids[1] }) {
		t.Fatalf("device libraries before edit %+v", before.Items)
	}

	edit := map[string]any{"id": viewer.ID, "label": "Family", "library_ids": ids[:1]}
	var edited struct{ Viewer store.Viewer }
	h.manager(http.MethodPut, "/viewers", edit, 200).decode(t, &edited)
	if edited.Viewer.ID != viewer.ID || edited.Viewer.Label != "Family" || !slices.Equal(edited.Viewer.LibraryIDs, ids[:1]) {
		t.Fatalf("unexpected edited viewer %+v", edited.Viewer)
	}

	var after store.Page[video.Library]
	headers := map[string]string{"If-None-Match": res.header.Get("ETag")}
	h.device(http.MethodGet, "/libraries", device.Token, nil, headers, 200).decode(t, &after)
	if len(after.Items) != 1 || after.Items[0].ID != ids[0] {
		t.Fatalf("device libraries after edit %+v", after.Items)
	}
	h.device(http.MethodGet, "/libraries/"+ids[1]+"/browse", device.Token, nil, nil, 404).code(t, "not_found")

	edit["library_ids"] = []string{}
	var cleared struct{ Viewer store.Viewer }
	h.manager(http.MethodPut, "/viewers", edit, 200).decode(t, &cleared)
	if cleared.Viewer.LibraryIDs == nil || len(cleared.Viewer.LibraryIDs) != 0 {
		t.Fatalf("expected an empty array after clearing grants, got %+v", cleared.Viewer)
	}
}

func TestSaveViewerRejectsInvalidRequests(t *testing.T) {
	h := newHarness(t, "", "")
	libraries, err := h.db.LibraryStatus(t.Context())
	check(t, err)
	libraryID := libraries[0].ID

	for _, body := range []any{
		map[string]any{"label": " \t ", "library_ids": []string{}},
		map[string]any{"label": strings.Repeat("é", 65), "library_ids": []string{}},
		map[string]any{"label": "Viewer", "library_ids": []string{"lb_unknown"}},
		map[string]any{"label": "Viewer", "library_ids": []string{libraryID, libraryID}},
		map[string]any{"label": "Viewer" + strings.Repeat(" ", 8192), "library_ids": []string{}},
		json.RawMessage(`{"label":"Viewer"}`),
		json.RawMessage(`{"label":"Viewer","library_ids":null}`),
		json.RawMessage(`{"label":"Viewer","library_ids":[],"extra":true}`),
		json.RawMessage(`{"label":"Viewer","label":"Other","library_ids":[]}`),
	} {
		h.manager(http.MethodPut, "/viewers", body, 400).code(t, "invalid_request")
	}
	h.manager(http.MethodPut, "/viewers", map[string]any{
		"id": "vw_unknown", "label": "Viewer", "library_ids": []string{libraryID},
	}, 404).code(t, "not_found")
}
