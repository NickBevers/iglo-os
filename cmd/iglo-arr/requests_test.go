package main

import (
	"os"
	"path/filepath"
	"testing"

	"iglo/internal/requests"
)

func TestGuestRequestRoutingUsesStackFolders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stack-settings")
	data := []byte("MOVIES_FOLDER=films\nSERIES_FOLDER=television\nANIME_FOLDER=anime-tv\nANIME_MOVIES_FOLDER=anime-films\n")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		kind        requests.Kind
		root, anime string
	}{
		{requests.Film, "films", "anime-films"},
		{requests.Series, "television", "anime-tv"},
	} {
		got, err := guestRequestRouting(test.kind, path, true)
		if err != nil || got.RegularFolder != test.root || got.AnimeFolder != test.anime {
			t.Fatalf("%s: %+v, %v", test.kind, got, err)
		}
	}
}
