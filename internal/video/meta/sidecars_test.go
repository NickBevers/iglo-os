package meta

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNFOGenres(t *testing.T) {
	dir := t.TempDir()
	nfo := `<movie><title>Film</title><genre> Drama </genre><genre>Mystery</genre><genre>Drama</genre><genre/></movie>`
	if err := os.WriteFile(filepath.Join(dir, "film.nfo"), []byte(nfo), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	entries, err := ReadNFO(root, "film.nfo")
	if err != nil || len(entries) != 1 || !reflect.DeepEqual(entries[0].Metadata.Genres, []string{"Drama", "Mystery"}) {
		t.Fatalf("entries %+v, error %v", entries, err)
	}
}
