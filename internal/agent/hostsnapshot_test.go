package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeLVM plays lvs, lvcreate, lvconvert and lvremove on one volume group,
// with the report of lvm2 2.03.31 on the owner's host, checked 2026-11-30.
type fakeLVM struct {
	free     int64
	snapshot string // lv_attr of the snapshot, empty when there is none
	percent  string
	created  string
	calls    []string
	fail     string
}

func (f *fakeLVM) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)
	if f.fail != "" && strings.HasPrefix(call, f.fail) {
		return nil, errors.New(name + " failed")
	}
	switch name {
	case "lvs":
		volumes := []string{
			`{"lv_name":"data", "vg_name":"pve", "lv_attr":"twi-aotz--", "lv_size":"457732784128", "origin":"", "snap_percent":"12.01", "lv_time":"2026-11-07 13:18:26 +0100", "lv_dm_path":"/dev/mapper/pve-data", "vg_free":"%[1]d", "vg_extent_size":"4194304"}`,
			`{"lv_name":"root", "vg_name":"pve", "lv_attr":"%[2]s", "lv_size":"34359738368", "origin":"", "snap_percent":"", "lv_time":"2026-11-07 13:18:26 +0100", "lv_dm_path":"/dev/mapper/pve-root", "vg_free":"%[1]d", "vg_extent_size":"4194304"}`,
		}
		rootAttr := "-wi-ao----"
		if f.snapshot != "" {
			rootAttr = "owi-aos---"
			if f.snapshot[0] == 'S' {
				rootAttr = "Owi-aos---"
			}
			volumes = append(volumes, `{"lv_name":"iglo-preupdate", "vg_name":"pve", "lv_attr":"`+f.snapshot+`", "lv_size":"4294967296", "origin":"root", "snap_percent":"`+f.percent+`", "lv_time":"`+f.created+`", "lv_dm_path":"/dev/mapper/pve-iglo--preupdate", "vg_free":"%[1]d", "vg_extent_size":"4194304"}`)
		}
		return fmt.Appendf(nil, `{"report":[{"lv":[`+strings.Join(volumes, ",")+`]}],"log":[]}`, f.free, rootAttr), nil
	case "lvcreate":
		f.snapshot, f.percent, f.created = "swi-a-s---", "0.01", "2026-11-30 10:00:00 +0100"
		f.free = 0
	case "lvremove":
		f.snapshot = ""
		f.free = 4299161600
	case "lvconvert":
		f.snapshot = "Swi-a-s---"
	}
	return nil, nil
}

func newTestSnapshots(t *testing.T, root string) (*HostSnapshots, *fakeLVM, *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	efi := filepath.Join(dir, "efi")
	os.MkdirAll(filepath.Join(efi, "EFI", "proxmox"), 0o755)
	os.WriteFile(filepath.Join(efi, "EFI", "proxmox", "grubx64.efi"), []byte("old grub"), 0o644)
	mounts := filepath.Join(dir, "mounts")
	os.WriteFile(mounts, []byte("proc /proc proc rw 0 0\n"+root+" / ext4 rw 0 0\n/dev/nvme0n1p2 "+efi+" vfat rw 0 0\n"), 0o600)
	lvm := &fakeLVM{free: 4299161600}
	reboots := &atomic.Int32{}
	h := &HostSnapshots{
		run: lvm.run, reboot: func() { reboots.Add(1) }, Mounts: mounts, EFI: efi,
		BootTool: filepath.Join(dir, "proxmox-boot-uuids"), Archive: filepath.Join(dir, "state", "efi.tar"),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:    func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) },
	}
	return h, lvm, reboots
}

func TestHostSnapshotSupport(t *testing.T) {
	h, lvm, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	view, err := h.Status(t.Context())
	if err != nil || !view.Supported || view.Snapshot != nil {
		t.Fatalf("view = %+v, %v", view, err)
	}
	// A second read within a few seconds runs no lvs.
	h.Status(t.Context())
	if len(lvm.calls) != 1 {
		t.Fatalf("calls = %v", lvm.calls)
	}

	h.forget()
	lvm.free = 1 << 30
	if view, _ := h.Status(t.Context()); view.Supported || !strings.Contains(view.Reason, "1.1 GB free") {
		t.Fatalf("little free space: %+v", view)
	}

	for name, root := range map[string]string{"zfs": "rpool/ROOT/pve-1", "unknown volume": "/dev/mapper/other-root"} {
		h, _, _ := newTestSnapshots(t, root)
		if view, err := h.Status(t.Context()); err != nil || view.Supported || view.Reason == "" {
			t.Fatalf("%s: %+v, %v", name, view, err)
		}
	}

	h, _, _ = newTestSnapshots(t, "/dev/mapper/pve-root")
	os.WriteFile(h.BootTool, []byte("1234-ABCD\n"), 0o600)
	if view, _ := h.Status(t.Context()); view.Supported {
		t.Fatalf("proxmox-boot-tool: %+v", view)
	}
}

func TestHostSnapshotCreateKeepsEFIAndReplacesOld(t *testing.T) {
	h, lvm, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	view, err := h.Create(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// 4299161600 bytes free is 1025 extents of 4 MiB.
	if !slices.Contains(lvm.calls, "lvcreate --snapshot --name iglo-preupdate --extents 1025 pve/root") {
		t.Fatalf("calls = %v", lvm.calls)
	}
	want := time.Date(2026, 11, 30, 10, 0, 0, 0, time.FixedZone("", 3600))
	if s := view.Snapshot; s == nil || !s.CreatedAt.Equal(want) || !s.ExpiresAt.Equal(want.Add(HostSnapshotKeep)) || s.Merging || s.Invalid {
		t.Fatalf("view = %+v", view.Snapshot)
	}
	if _, err := os.Stat(h.Archive); err != nil {
		t.Fatal("no EFI archive", err)
	}

	lvm.calls = nil
	if _, err := h.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(lvm.calls) < 3 || lvm.calls[1] != "lvremove -y pve/iglo-preupdate" || !strings.HasPrefix(lvm.calls[3], "lvcreate") {
		t.Fatalf("old snapshot not replaced: %v", lvm.calls)
	}

	lvm.snapshot = "Swi-a-s---"
	if _, err := h.Create(t.Context()); !errors.Is(err, ErrHostSnapshotMerging) {
		t.Fatalf("create while merging: %v", err)
	}
}

func TestHostSnapshotCreateFailureLeavesNoSnapshot(t *testing.T) {
	h, lvm, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	lvm.free = 1 << 30
	if _, err := h.Create(t.Context()); !errors.Is(err, ErrHostSnapshotUnsupported) {
		t.Fatalf("too little space: %v", err)
	}
	if slices.ContainsFunc(lvm.calls, func(c string) bool { return strings.HasPrefix(c, "lvcreate") }) {
		t.Fatal("created anyway", lvm.calls)
	}
}

func TestHostRollbackRestoresEFIThenMergesAndReboots(t *testing.T) {
	h, lvm, reboots := newTestSnapshots(t, "/dev/mapper/pve-root")
	if _, err := h.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	grub := filepath.Join(h.EFI, "EFI", "proxmox", "grubx64.efi")
	added := filepath.Join(h.EFI, "EFI", "proxmox", "shimx64.efi")
	os.WriteFile(grub, []byte("new grub"), 0o644)
	os.WriteFile(added, []byte("new shim"), 0o644)

	if err := h.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return reboots.Load() == 1 })
	if data, _ := os.ReadFile(grub); string(data) != "old grub" {
		t.Fatalf("grub = %q", data)
	}
	if _, err := os.Stat(added); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("added file kept")
	}
	if !slices.Contains(lvm.calls, "lvconvert --merge -y pve/iglo-preupdate") {
		t.Fatalf("calls = %v", lvm.calls)
	}
	view, _ := h.Status(t.Context())
	if view.Snapshot == nil || !view.Snapshot.Merging {
		t.Fatalf("view = %+v", view.Snapshot)
	}
	if err := h.Remove(t.Context()); !errors.Is(err, ErrHostSnapshotMerging) {
		t.Fatalf("remove while merging: %v", err)
	}
}

func TestHostRollbackFailurePutsCurrentEFIBack(t *testing.T) {
	h, lvm, reboots := newTestSnapshots(t, "/dev/mapper/pve-root")
	if _, err := h.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	grub := filepath.Join(h.EFI, "EFI", "proxmox", "grubx64.efi")
	os.WriteFile(grub, []byte("new grub"), 0o644)
	lvm.fail = "lvconvert"
	if err := h.Rollback(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if data, _ := os.ReadFile(grub); string(data) != "new grub" {
		t.Fatalf("grub = %q, want the current one back", data)
	}
	time.Sleep(10 * time.Millisecond)
	if reboots.Load() != 0 {
		t.Fatal("rebooted")
	}
}

func TestHostRollbackRefusesInvalidOrMissing(t *testing.T) {
	h, lvm, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	if err := h.Rollback(t.Context()); !errors.Is(err, ErrHostSnapshotMissing) {
		t.Fatalf("missing: %v", err)
	}
	h.Create(t.Context())
	lvm.snapshot = "swi-I-s---"
	if err := h.Rollback(t.Context()); !errors.Is(err, ErrHostSnapshotInvalid) {
		t.Fatalf("invalid: %v", err)
	}
}

func TestHostSnapshotExpiry(t *testing.T) {
	h, lvm, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	h.Create(t.Context())
	lvm.calls = nil
	if err := h.remove(t.Context(), true); err != nil || lvm.snapshot == "" {
		t.Fatalf("young snapshot removed: %v", err)
	}
	h.now = func() time.Time { return time.Date(2026, 12, 2, 10, 0, 1, 0, time.FixedZone("", 3600)) }
	if err := h.remove(t.Context(), true); err != nil || lvm.snapshot != "" {
		t.Fatalf("expired snapshot kept: %v", err)
	}
	if _, err := os.Stat(h.Archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("archive kept")
	}

	// An overflowed snapshot goes at once.
	h, lvm, _ = newTestSnapshots(t, "/dev/mapper/pve-root")
	h.Create(t.Context())
	lvm.snapshot = "swi-I-s---"
	if err := h.remove(t.Context(), true); err != nil || lvm.snapshot != "" {
		t.Fatalf("invalid snapshot kept: %v", err)
	}
	// Nothing to do is no error for the cleanup.
	if err := h.remove(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreDirRefusesUnsafeArchive(t *testing.T) {
	if err := restoreDir(filepath.Join(t.TempDir(), "missing.tar"), t.TempDir()); err == nil {
		t.Fatal("missing archive")
	}
	empty := filepath.Join(t.TempDir(), "empty")
	os.MkdirAll(empty, 0o755)
	archive := filepath.Join(t.TempDir(), "a.tar")
	if err := archiveDir(empty, archive); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o644)
	if err := restoreDir(archive, target); err == nil {
		t.Fatal("empty archive emptied the target")
	}
	if _, err := os.Stat(filepath.Join(target, "keep")); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestClientRemoveWithoutSnapshot(t *testing.T) {
	h, _, _ := newTestSnapshots(t, "/dev/mapper/pve-root")
	mux := http.NewServeMux()
	RegisterHostSnapshots(mux, h)
	// macOS allows about 100 bytes for a socket path, which t.TempDir passes.
	dir, err := os.MkdirTemp("", "iglo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux}
	go server.Serve(listener)
	defer server.Close()

	if err := NewClient(socket).RemoveHostSnapshot(t.Context()); !errors.Is(err, ErrHostSnapshotMissing) {
		t.Fatalf("err = %v", err)
	}
}
