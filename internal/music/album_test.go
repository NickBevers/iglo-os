package music

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
			job := Job{Input: Input{URL: "https://archive.org/details/album"}}
			file, err := publishDownload(t.Context(), stage, library, job, nil, func() bool {
				calls++
				if _, err := os.Stat(filepath.Join(library, "audio", "Unknown Artist", "album")); !os.IsNotExist(err) {
					t.Fatal("album was visible before the final rename")
				}
				return calls == 1 || !tc.lostMount
			}, func(commit func() error) error { return commit() })
			if tc.count > maxTracks || tc.symlink || tc.oversize || tc.lostMount {
				if err == nil || file != "" {
					t.Fatal("invalid album was published")
				}
				entries, _ := os.ReadDir(filepath.Join(library, "audio", "Unknown Artist"))
				if len(entries) != 0 {
					t.Fatal("partial output remains in the library")
				}
				return
			}
			if err != nil || file != filepath.Join("audio", "Unknown Artist", "album") {
				t.Fatal(file, err)
			}
			entries, err := os.ReadDir(filepath.Join(library, file))
			if err != nil || len(entries) != tc.count {
				t.Fatal("published track count", len(entries), err)
			}
		})
	}
}

func TestNamedPublicationPreservesExistingFiles(t *testing.T) {
	stage, library := t.TempDir(), t.TempDir()
	library, _ = filepath.EvalSymlinks(library)
	commit := func(f func() error) error { return f() }
	mount := func() bool { return true }
	metadata := &Metadata{Artist: "Ártist: Name.", Album: "Sessions/Live", Title: "Qué?", Tracks: []string{`First: "Take"`}}
	for _, source := range []string{"001.flac", "clip.flac"} {
		if err := os.WriteFile(filepath.Join(stage, source), []byte("first bytes, with tags"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		url, source, first, second, track string
	}{
		{
			"https://archive.org/details/album", "001.flac",
			"Sessions_Live", "Sessions_Live (2)", `01 First_ _Take_.flac`,
		},
		{
			"https://archive.org/details/album/song.flac", "clip.flac",
			"Qué_.flac", "Qué_ (2).flac", "",
		},
	} {
		job := Job{Input: Input{URL: test.url}}
		names := []string{test.first, test.second}
		for _, name := range names {
			want := filepath.Join("audio", "Ártist_ Name", name)
			got, err := publishDownload(t.Context(), stage, library, job, metadata, mount, commit)
			if err != nil || got != want {
				t.Fatalf("published %q, want %q: %v", got, want, err)
			}
			if err := os.WriteFile(filepath.Join(stage, test.source), []byte("second bytes"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		file := filepath.Join(library, "audio", "Ártist_ Name", test.first, test.track)
		if data, err := os.ReadFile(file); err != nil || string(data) != "first bytes, with tags" {
			t.Fatal("existing output changed", err)
		}
	}
}

func TestSafeName(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{` a/\:*?"<>|.  `, "a_________"},
		{"CON.txt", "_CON.txt"},
		{"LPT¹", "_LPT¹"},
		{".. ", "Unknown"},
		{"  Étoile 月. ", "Étoile 月"},
		{strings.Repeat("月", 80), strings.Repeat("月", 40)},
	} {
		if got := safeName(test.raw, "Unknown"); got != test.want {
			t.Errorf("%q sanitized to %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestNamedPublicationNormalizesArtist(t *testing.T) {
	stage, library := t.TempDir(), t.TempDir()
	library, _ = filepath.EvalSymlinks(library)
	if err := os.WriteFile(filepath.Join(stage, "clip.flac"), []byte("track"), 0600); err != nil {
		t.Fatal(err)
	}
	job := Job{Input: Input{URL: "https://youtu.be/12345678901"}}
	for i, artist := range []string{"Bjo\u0308rk", "Bj\u00f6rk"} {
		title := fmt.Sprintf("Song %d", i+1)
		path, err := publishDownload(t.Context(), stage, library, job, &Metadata{Artist: artist, Title: title},
			func() bool { return true }, func(commit func() error) error { return commit() })
		if want := filepath.Join("audio", "Björk", title+".flac"); path != want || err != nil {
			t.Fatalf("published %q, want %q: %v", path, want, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(library, "audio"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "Björk" {
		t.Fatal(entries, err)
	}
}
