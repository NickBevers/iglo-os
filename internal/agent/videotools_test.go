package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NickBevers/iglo-remote/shrink"
)

func videoToolsFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "deploy", "stacks", "inbox", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVideoToolsUnits(t *testing.T) {
	service := strings.Split(videoToolsFile(t, "iglo-videotools.service"), "\n")
	socket := strings.Split(videoToolsFile(t, "iglo-videotools-remote.socket"), "\n")
	for _, line := range []string{
		"ExecStart=/usr/local/bin/iglo-videotools",
		"User=iglo-videotools",
		"Group=1000",
		"Sockets=iglo-videotools-remote.socket",
	} {
		if !slices.Contains(service, line) {
			t.Errorf("missing service setting %q", line)
		}
	}
	if !slices.Contains(socket, "Service=iglo-videotools.service") {
		t.Error("remote socket must start iglo-videotools.service")
	}
}

func TestUnitKeepsEachKindOnOneWritableMount(t *testing.T) {
	service := videoToolsFile(t, "iglo-videotools.service")
	var paths []string
	for line := range strings.Lines(service) {
		if value, ok := strings.CutPrefix(line, "ReadWritePaths="); ok {
			paths = append(paths, strings.Fields(value)...)
		}
	}
	if !slices.Contains(paths, "/var/lib/iglo-videotools/worker") {
		t.Error("worker state must be writable")
	}
	for _, path := range paths {
		if strings.Contains(path, ".iglo-shrink") {
			t.Errorf("staging must share the library mount, found %q", path)
		}
	}
	for _, kind := range shrink.LibraryFolders {
		if !slices.Contains(paths, "-/data/videos/"+kind) {
			t.Errorf("missing optional writable mount for %s", kind)
		}
	}
	installer := videoToolsFile(t, "install.sh")
	if !strings.Contains(installer, `/data/videos/$folder/.iglo-shrink`) {
		t.Error("installer must create staging inside each library folder")
	}
}
