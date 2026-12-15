package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorkerAdmissionDirectory(t *testing.T) {
	old := t.TempDir()
	current := filepath.Join(t.TempDir(), "admission")
	write := func(until string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", writeAdmission, "admission", current, old, until)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("write admission: %v: %s", err, output)
		}
	}
	check := func(dir, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "admit-until"))
		if err != nil || string(data) != want+"\n" {
			t.Fatalf("admission in %s = %q, %v, want %s", dir, data, err, want)
		}
	}

	write("0")
	check(old, "0")
	if err := os.Mkdir(current, 0755); err != nil {
		t.Fatal(err)
	}
	write("-1")
	check(current, "-1")
	check(old, "0")
}
