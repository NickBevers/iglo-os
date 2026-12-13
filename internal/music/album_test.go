package music

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAlbumPublicationCapsAndIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name      string
		count     int
		symlink   bool
		oversize  bool
		lostMount bool
	}{
		{name: "full album", count: maxTracks},
		{name: "too many tracks", count: maxTracks + 1},
		{name: "symlink track", count: 2, symlink: true},
		{name: "track exceeds size limit", count: 2, oversize: true},
		{name: "share disappears", count: 2, lostMount: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, library := t.TempDir(), t.TempDir()
			library, _ = filepath.EvalSymlinks(library)
			for i := 1; i <= tc.count; i++ {
				path := filepath.Join(stage, fmt.Sprintf("%03d.flac", i))
				var err error
				if i == 2 && tc.symlink {
					err = os.Symlink(filepath.Join(stage, "001.flac"), path)
				} else {
					err = os.WriteFile(path, []byte("track"), 0600)
					if err == nil && i == 2 && tc.oversize {
						err = os.Truncate(path, maxFile+1)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			file, err := publishAlbum(t.Context(), stage, library, "audio", "album", false, func() bool {
				calls++
				if _, err := os.Stat(filepath.Join(library, "audio", "album")); !os.IsNotExist(err) {
					t.Fatal("album was visible before the final rename")
				}
				return calls == 1 || !tc.lostMount
			})
			if tc.count > maxTracks || tc.symlink || tc.oversize || tc.lostMount {
				if err == nil || file != "" {
					t.Fatal("invalid album was published")
				}
				entries, _ := os.ReadDir(filepath.Join(library, "audio"))
				if len(entries) != 0 {
					t.Fatal("partial output remains in the library")
				}
				return
			}
			if err != nil || file != filepath.Join("audio", "album") {
				t.Fatal(file, err)
			}
			entries, err := os.ReadDir(filepath.Join(library, file))
			if err != nil || len(entries) != tc.count {
				t.Fatal("published track count", len(entries), err)
			}
		})
	}
}
