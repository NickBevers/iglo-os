package agent

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The host's own disk can't be snapshotted through Proxmox. When / is a plain
// LVM volume, like on a default ext4 install, a classic LVM snapshot of it
// works. It takes space from the free space of the volume group, not from the
// thin pool of the containers. A rollback merges it back at the next boot.
// Checked against lvm2 2.03.31 on Proxmox VE 9 (Debian 13), 2026-11-30.
const (
	// HostSnapshotName is the one snapshot of the host's root volume.
	HostSnapshotName = "iglo-preupdate"
	// hostSnapshotMinBytes is the least free space worth a snapshot. An apt
	// upgrade with a new kernel writes about 1 to 2 GB.
	hostSnapshotMinBytes = 2 << 30
	// hostSnapshotMaxBytes caps the snapshot, so it leaves other free space be.
	hostSnapshotMaxBytes = 8 << 30
	// HostSnapshotKeep is how long a snapshot stays before the agent removes
	// it. While it exists every write to / is copied once, which costs speed
	// and space, so it only covers the update and the days after.
	HostSnapshotKeep = 48 * time.Hour
	hostSnapshotTTL  = 10 * time.Second
)

var (
	ErrHostSnapshotUnsupported = errors.New("the host can't be snapshotted")
	ErrHostSnapshotMissing     = errors.New("there is no snapshot of the host")
	ErrHostSnapshotMerging     = errors.New("a rollback of the host waits for its reboot")
	ErrHostSnapshotInvalid     = errors.New("the snapshot of the host ran out of space and can't be used")
)

// HostSnapshotView says whether the host can get a snapshot, and the one it has.
type HostSnapshotView struct {
	Supported bool `json:"supported"`
	// Reason says why there can't be a snapshot, when Supported is false.
	Reason   string        `json:"reason,omitempty"`
	Snapshot *HostSnapshot `json:"snapshot,omitempty"`
}

type HostSnapshot struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	SizeBytes int64     `json:"sizeBytes"`
	// UsedPercent is how full the snapshot is. At 100 it becomes invalid.
	UsedPercent float64 `json:"usedPercent"`
	// Invalid means the snapshot overflowed. It can't roll back anything.
	Invalid bool `json:"invalid,omitempty"`
	// Merging means a rollback was asked for and waits for the reboot.
	Merging bool `json:"merging,omitempty"`
}

// HostSnapshots manages the snapshot of the host's root volume.
type HostSnapshots struct {
	// run runs an LVM command and returns its standard output. Tests replace it.
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// reboot restarts the host. Tests replace it.
	reboot func()
	// Mounts is the mount table, normally /proc/self/mounts.
	Mounts string
	// EFI is the EFI system partition, and BootTool the file that says the
	// host boots through proxmox-boot-tool, which keeps its own copies.
	EFI, BootTool string
	// Archive keeps the files of the EFI partition from before the update.
	Archive string
	Logger  *slog.Logger
	now     func() time.Time

	mu     sync.Mutex
	cached *HostSnapshotView
	at     time.Time
}

func NewHostSnapshots(logger *slog.Logger) *HostSnapshots {
	return &HostSnapshots{
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			var stderr strings.Builder
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				return out, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
			}
			return out, nil
		},
		reboot: func() {
			// Give the answer time to reach the manager first.
			time.Sleep(3 * time.Second)
			exec.Command("systemctl", "reboot").Run()
		},
		Mounts:   "/proc/self/mounts",
		EFI:      "/boot/efi",
		BootTool: "/etc/kernel/proxmox-boot-uuids",
		Archive:  "/var/lib/iglo-agent/host-snapshot/efi.tar",
		Logger:   logger,
		now:      time.Now,
	}
}

// lvmName is what LVM allows in a volume group or volume name. It keeps
// anything that looks like an option away from the commands.
var lvmName = regexp.MustCompile(`^[A-Za-z0-9_.+][A-Za-z0-9_.+-]*$`)

type lvmVolume struct {
	Name       string `json:"lv_name"`
	Group      string `json:"vg_name"`
	Attr       string `json:"lv_attr"`
	Size       string `json:"lv_size"`
	Origin     string `json:"origin"`
	Percent    string `json:"snap_percent"`
	Time       string `json:"lv_time"`
	Path       string `json:"lv_dm_path"`
	Free       string `json:"vg_free"`
	ExtentSize string `json:"vg_extent_size"`
}

// hostLayout is what the snapshot needs to know about the disks.
type hostLayout struct {
	root     lvmVolume
	snapshot *lvmVolume
	free     int64
	extent   int64
}

// layout reads the volumes with one lvs call. Its vg_ fields belong to the
// group of each volume.
func (h *HostSnapshots) layout(ctx context.Context) (hostLayout, string, error) {
	source, _, err := h.rootSource()
	if err != nil {
		return hostLayout{}, "", err
	}
	if !strings.HasPrefix(source, "/dev/mapper/") {
		return hostLayout{}, "The system disk of the host is not an LVM volume.", nil
	}
	if _, err := os.Stat(h.BootTool); err == nil {
		return hostLayout{}, "The host boots through proxmox-boot-tool.", nil
	}
	out, err := h.run(ctx, "lvs", "--reportformat", "json", "--units", "b", "--nosuffix",
		"-o", "lv_name,vg_name,lv_attr,lv_size,origin,snap_percent,lv_time,lv_dm_path,vg_free,vg_extent_size")
	if err != nil {
		return hostLayout{}, "", err
	}
	var report struct {
		Report []struct {
			LV []lvmVolume `json:"lv"`
		} `json:"report"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		return hostLayout{}, "", fmt.Errorf("could not read lvs: %w", err)
	}
	var volumes []lvmVolume
	for _, part := range report.Report {
		volumes = append(volumes, part.LV...)
	}
	layout := hostLayout{}
	found := false
	for _, volume := range volumes {
		if volume.Path == source {
			layout.root, found = volume, true
		}
	}
	if !found {
		return hostLayout{}, "The system disk of the host is not an LVM volume.", nil
	}
	if !lvmName.MatchString(layout.root.Name) || !lvmName.MatchString(layout.root.Group) {
		return hostLayout{}, "The system disk of the host has a name this can't handle.", nil
	}
	// A thin root would need a thin snapshot instead, which this doesn't do.
	if attr := layout.root.Attr; len(attr) < 10 || attr[0] == 'V' || attr[0] == 't' {
		return hostLayout{}, "The system disk of the host is a thin volume.", nil
	}
	for _, volume := range volumes {
		if volume.Name == HostSnapshotName && volume.Group == layout.root.Group {
			layout.snapshot = &volume
		}
	}
	layout.free, _ = strconv.ParseInt(layout.root.Free, 10, 64)
	layout.extent, _ = strconv.ParseInt(layout.root.ExtentSize, 10, 64)
	if layout.extent <= 0 {
		return hostLayout{}, "", errors.New("could not read the extent size of the volume group")
	}
	return layout, "", nil
}

// rootSource is the device of / and whether the EFI partition is mounted.
func (h *HostSnapshots) rootSource() (string, bool, error) {
	data, err := os.ReadFile(h.Mounts)
	if err != nil {
		return "", false, err
	}
	source, efi := "", false
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// The last mount of / is the one in use.
		if fields[1] == "/" {
			source = fields[0]
		}
		if fields[1] == h.EFI {
			efi = true
		}
	}
	if source == "" {
		return "", false, errors.New("could not find the root file system")
	}
	return source, efi, nil
}

func (h *HostSnapshots) view(layout hostLayout, reason string) HostSnapshotView {
	if reason != "" {
		return HostSnapshotView{Reason: reason}
	}
	view := HostSnapshotView{Supported: true}
	if snapshot := layout.snapshot; snapshot != nil {
		created, _ := time.Parse("2006-01-02 15:04:05 -0700", snapshot.Time)
		size, _ := strconv.ParseInt(snapshot.Size, 10, 64)
		used, _ := strconv.ParseFloat(snapshot.Percent, 64)
		attr := snapshot.Attr + "          "
		view.Snapshot = &HostSnapshot{
			Name: HostSnapshotName, CreatedAt: created, ExpiresAt: created.Add(HostSnapshotKeep), SizeBytes: size, UsedPercent: used,
			// lvs: state I is an invalid snapshot, S an invalid suspended one.
			Invalid: attr[4] == 'I' || attr[4] == 'S',
			// lvs: type S is a snapshot that merges at the next activation.
			Merging: attr[0] == 'S',
		}
		return view
	}
	if layout.free < hostSnapshotMinBytes {
		view.Supported = false
		view.Reason = fmt.Sprintf("The volume group %s has %.1f GB free. A snapshot of the host needs %d GB.", layout.root.Group, float64(layout.free)/1e9, hostSnapshotMinBytes>>30)
	}
	return view
}

// Status reads the snapshot. It keeps the answer for a few seconds, because
// the Updates page asks on every refresh.
func (h *HostSnapshots) Status(ctx context.Context) (HostSnapshotView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status(ctx)
}

func (h *HostSnapshots) status(ctx context.Context) (HostSnapshotView, error) {
	if h.cached != nil && h.now().Sub(h.at) < hostSnapshotTTL {
		return *h.cached, nil
	}
	layout, reason, err := h.layout(ctx)
	if err != nil {
		return HostSnapshotView{}, err
	}
	view := h.view(layout, reason)
	h.cached, h.at = &view, h.now()
	return view, nil
}

func (h *HostSnapshots) forget() { h.cached = nil }

// Create replaces the snapshot with a new one, after saving the EFI files.
func (h *HostSnapshots) Create(ctx context.Context) (HostSnapshotView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer h.forget()

	layout, reason, err := h.layout(ctx)
	if err != nil {
		return HostSnapshotView{}, err
	}
	if reason != "" {
		return HostSnapshotView{}, fmt.Errorf("%w: %s", ErrHostSnapshotUnsupported, reason)
	}
	if old := layout.snapshot; old != nil {
		if h.view(layout, "").Snapshot.Merging {
			return HostSnapshotView{}, ErrHostSnapshotMerging
		}
		// The update before this one was kept, so its snapshot can go.
		if _, err := h.run(ctx, "lvremove", "-y", layout.root.Group+"/"+HostSnapshotName); err != nil {
			return HostSnapshotView{}, err
		}
		if layout, _, err = h.layout(ctx); err != nil {
			return HostSnapshotView{}, err
		}
	}
	size := min(layout.free, hostSnapshotMaxBytes)
	extents := size / layout.extent
	if size < hostSnapshotMinBytes || extents <= 0 {
		return HostSnapshotView{}, fmt.Errorf("%w: %s", ErrHostSnapshotUnsupported, h.view(layout, "").Reason)
	}

	// Save the EFI files before the snapshot, so the snapshot has them too.
	if _, efi, err := h.rootSource(); err != nil {
		return HostSnapshotView{}, err
	} else if efi {
		if err := archiveDir(h.EFI, h.Archive); err != nil {
			return HostSnapshotView{}, fmt.Errorf("could not save the EFI partition: %w", err)
		}
	} else {
		os.Remove(h.Archive)
	}

	if _, err := h.run(ctx, "lvcreate", "--snapshot", "--name", HostSnapshotName, "--extents", strconv.FormatInt(extents, 10), layout.root.Group+"/"+layout.root.Name); err != nil {
		return HostSnapshotView{}, err
	}
	h.Logger.Info("host snapshot created", "volume", layout.root.Group+"/"+layout.root.Name, "bytes", extents*layout.extent)
	h.forget()
	return h.status(ctx)
}

// Rollback puts the EFI files back, asks LVM to merge the snapshot into the
// root volume, and reboots. The root volume is in use, so LVM merges it when
// it activates the volume during the next boot.
func (h *HostSnapshots) Rollback(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer h.forget()

	layout, reason, err := h.layout(ctx)
	if err != nil {
		return err
	}
	if reason != "" {
		return fmt.Errorf("%w: %s", ErrHostSnapshotUnsupported, reason)
	}
	if layout.snapshot == nil {
		return ErrHostSnapshotMissing
	}
	snapshot := h.view(layout, "").Snapshot
	if snapshot.Invalid {
		return ErrHostSnapshotInvalid
	}
	if !snapshot.Merging {
		// The EFI files and the root volume must go back together: a new
		// GRUB on the EFI partition with the old modules in /boot/grub may
		// not boot. The current files are kept until the merge is set.
		_, efi, err := h.rootSource()
		if err != nil {
			return err
		}
		_, statErr := os.Stat(h.Archive)
		efi = efi && statErr == nil
		current := h.Archive + ".current"
		if efi {
			if err := archiveDir(h.EFI, current); err != nil {
				return fmt.Errorf("could not save the EFI partition, so nothing was rolled back: %w", err)
			}
			defer os.Remove(current)
			if err := restoreDir(h.Archive, h.EFI); err != nil {
				restoreDir(current, h.EFI)
				return fmt.Errorf("could not put the EFI partition back, so nothing was rolled back: %w", err)
			}
		}
		if _, err := h.run(ctx, "lvconvert", "--merge", "-y", layout.root.Group+"/"+HostSnapshotName); err != nil {
			if efi {
				if restoreErr := restoreDir(current, h.EFI); restoreErr != nil {
					return fmt.Errorf("%w, and the EFI partition could not be put back to its current state: %v", err, restoreErr)
				}
			}
			return err
		}
	}
	h.Logger.Warn("host rollback: rebooting to merge the snapshot", "volume", layout.root.Group+"/"+layout.root.Name)
	go h.reboot()
	return nil
}

// Remove keeps the update: it drops the snapshot and the saved EFI files.
func (h *HostSnapshots) Remove(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.remove(ctx, false)
}

func (h *HostSnapshots) remove(ctx context.Context, onlyExpired bool) error {
	defer h.forget()
	layout, reason, err := h.layout(ctx)
	if err != nil {
		return err
	}
	if reason != "" || layout.snapshot == nil {
		if onlyExpired {
			return nil
		}
		return ErrHostSnapshotMissing
	}
	snapshot := h.view(layout, "").Snapshot
	if snapshot.Merging {
		return ErrHostSnapshotMerging
	}
	if onlyExpired && !snapshot.Invalid && h.now().Before(snapshot.ExpiresAt) {
		return nil
	}
	if _, err := h.run(ctx, "lvremove", "-y", layout.root.Group+"/"+HostSnapshotName); err != nil {
		return err
	}
	os.Remove(h.Archive)
	h.Logger.Info("host snapshot removed", "expired", onlyExpired, "invalid", snapshot.Invalid)
	return nil
}

// Run removes a snapshot that expired or overflowed. An overflowed one can't
// roll back anything. It checks every 15 minutes, with one lvs call.
func (h *HostSnapshots) Run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		h.mu.Lock()
		if err := h.remove(ctx, true); err != nil {
			h.Logger.Warn("could not remove the old host snapshot", "error", err)
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// archiveDir writes the directories and regular files under dir to a tar file.
// The EFI partition is FAT, so there is nothing else.
func archiveDir(dir, archive string) error {
	if err := os.MkdirAll(filepath.Dir(archive), 0o700); err != nil {
		return err
	}
	temp := archive + ".tmp"
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	writer := tar.NewWriter(file)
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name, _ = filepath.Rel(dir, path)
		header.Name = filepath.ToSlash(header.Name)
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		source, err := os.Open(path)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(writer, source)
		return err
	})
	err = errors.Join(err, writer.Close(), file.Sync(), file.Close())
	if err != nil {
		return err
	}
	return os.Rename(temp, archive)
}

// restoreDir makes dir hold exactly the files of the archive. It reads the
// whole archive first, so a broken one changes nothing. Each file goes in
// through a temporary name and a rename.
func restoreDir(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := tar.NewReader(file)
	type entry struct {
		dir  bool
		data []byte
		mode fs.FileMode
	}
	entries := map[string]entry{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(header.Name))
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unsafe path %q in the archive", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			entries[name] = entry{dir: true}
		case tar.TypeReg:
			data, err := io.ReadAll(io.LimitReader(reader, 256<<20))
			if err != nil {
				return err
			}
			entries[name] = entry{data: data, mode: header.FileInfo().Mode().Perm()}
		}
	}
	if len(entries) == 0 {
		return errors.New("the archive is empty")
	}
	for name, e := range entries {
		path := filepath.Join(dir, name)
		if e.dir {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		temp := path + ".iglo-restore"
		if err := os.WriteFile(temp, e.data, e.mode); err != nil {
			return err
		}
		if err := os.Rename(temp, path); err != nil {
			os.Remove(temp)
			return err
		}
	}
	// Files that the update added go, deepest first.
	var extra []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return nil
		}
		name, _ := filepath.Rel(dir, path)
		if _, ok := entries[name]; !ok {
			extra = append(extra, path)
		}
		return nil
	})
	for i := len(extra) - 1; i >= 0; i-- {
		os.RemoveAll(extra[i])
	}
	return nil
}

// RegisterHostSnapshots serves the snapshot of the host.
func RegisterHostSnapshots(mux *http.ServeMux, h *HostSnapshots) {
	write := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, ErrHostSnapshotUnsupported), errors.Is(err, ErrHostSnapshotInvalid):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrHostSnapshotMissing):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, ErrHostSnapshotMerging):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			h.Logger.Error("host snapshot", "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
	mux.HandleFunc("GET /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		view, err := h.Status(r.Context())
		if err != nil {
			write(w, err)
			return
		}
		writeHostSnapshot(w, view)
	})
	mux.HandleFunc("POST /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		view, err := h.Create(r.Context())
		if err != nil {
			write(w, err)
			return
		}
		writeHostSnapshot(w, view)
	})
	mux.HandleFunc("POST /v1/host/snapshot/rollback", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Rollback(r.Context()); err != nil {
			write(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("DELETE /v1/host/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Remove(r.Context()); err != nil {
			write(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// HostSnapshot reads the snapshot of the host from the agent.
func (c *Client) HostSnapshot(ctx context.Context) (HostSnapshotView, error) {
	var view HostSnapshotView
	err := c.do(ctx, http.MethodGet, "/v1/host/snapshot", nil, &view)
	return view, err
}

// CreateHostSnapshot replaces the snapshot of the host with a new one.
func (c *Client) CreateHostSnapshot(ctx context.Context) (HostSnapshotView, error) {
	var view HostSnapshotView
	err := c.do(ctx, http.MethodPost, "/v1/host/snapshot", nil, &view)
	return view, err
}

// RollbackHost merges the snapshot back and reboots the host.
func (c *Client) RollbackHost(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/host/snapshot/rollback", nil, nil)
}

// RemoveHostSnapshot keeps the update and drops the snapshot. It returns
// ErrHostSnapshotMissing when there is none, like after a second click.
func (c *Client) RemoveHostSnapshot(ctx context.Context) error {
	err := c.do(ctx, http.MethodDelete, "/v1/host/snapshot", nil, nil)
	if err != nil && strings.Contains(err.Error(), " "+strconv.Itoa(http.StatusNotFound)+" ") {
		return fmt.Errorf("%w: %v", ErrHostSnapshotMissing, err)
	}
	return err
}

func writeHostSnapshot(w http.ResponseWriter, view HostSnapshotView) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(view)
}
