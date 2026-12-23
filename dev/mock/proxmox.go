package main

import (
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"iglo/internal/agent"
)

type backup struct {
	VolID     string `json:"volid"`
	VMID      int    `json:"vmid"`
	CTime     int64  `json:"ctime"`
	Size      int64  `json:"size"`
	Notes     string `json:"notes"`
	Protected int    `json:"protected"`
	Format    string `json:"format"`
}

// mockStart is when the mock started. Its past tasks keep their times.
var mockStart = time.Now()

// fakeProxmox answers the Proxmox API calls of the manager with a small,
// fixed iglo: one node, the manager, Jellyfin, a media stack and a VM.
type fakeProxmox struct {
	mu        sync.Mutex
	backups   map[string][]backup
	snapshots map[string][]map[string]any
	oneOff    map[string]backupTask
}

type backupTask struct {
	finishes time.Time
	failed   bool
}

func newProxmox() http.Handler {
	day := time.Now().Add(-24 * time.Hour).Unix()
	proxmox := &fakeProxmox{
		backups: map[string][]backup{
			"local": {
				{"local:backup/vzdump-lxc-101-old.tar.zst", 101, day - 86400, 1_900_000_000, "jellyfin", 0, "tar.zst"},
				{"local:backup/vzdump-lxc-101-new.tar.zst", 101, day, 1_950_000_000, "jellyfin", 1, "tar.zst"},
				{"local:backup/vzdump-lxc-102-new.tar.zst", 102, day + 40, 3_400_000_000, "media", 0, "tar.zst"},
			},
		},
		snapshots: map[string][]map[string]any{},
		oneOff:    map[string]backupTask{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api2/json/cluster/backup", proxmox.backupJobs)
	mux.HandleFunc("/api2/json/cluster/resources", proxmox.resources)
	mux.HandleFunc("/api2/json/nodes/pve/status", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"pveversion": "pve-manager/9.2.0/dev"})
	})
	mux.HandleFunc("/api2/json/nodes/pve/", proxmox.node)

	return mux
}

func writeData(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"data": value})
}

func (p *fakeProxmox) resources(w http.ResponseWriter, r *http.Request) {
	resources := []map[string]any{
		{"type": "node", "node": "pve", "status": "online", "cpu": 0.18, "maxcpu": 20, "mem": 9_800_000_000, "maxmem": 34_359_738_368, "disk": 21_000_000_000, "maxdisk": 100_000_000_000, "uptime": 1_234_567},
		{"type": "lxc", "node": "pve", "vmid": 100, "name": "iglo", "status": "running", "tags": "iglo", "cpu": 0.01, "maxcpu": 1, "mem": 90_000_000, "maxmem": 536_870_912, "uptime": 3600},
		{"type": "lxc", "node": "pve", "vmid": 101, "name": "jellyfin", "status": "running", "tags": "iglo;jellyfin", "cpu": 0.07, "maxcpu": 4, "mem": 1_300_000_000, "maxmem": 4_294_967_296, "uptime": 345_600},
		{"type": "lxc", "node": "pve", "vmid": 102, "name": "downloads", "status": "running", "cpu": 0.2, "maxcpu": 2, "mem": 2_300_000_000, "maxmem": 4_294_967_296, "uptime": 345_600},
		{"type": "qemu", "node": "pve", "vmid": 200, "name": "windows-test", "status": "stopped", "maxcpu": 4, "maxmem": 8_589_934_592},
		{"type": "storage", "node": "pve", "storage": "local", "status": "available", "disk": 41_000_000_000, "maxdisk": 98_000_000_000},
		{"type": "storage", "node": "pve", "storage": "local-lvm", "status": "available", "disk": 330_000_000_000, "maxdisk": 350_000_000_000},
		{"type": "storage", "node": "pve", "storage": "backups", "status": "unknown"},
	}
	// Without Jellyfin, to try the Jellyfin install.
	if _, err := os.Stat(statePath("no-jellyfin")); err == nil {
		resources = slices.DeleteFunc(resources, func(resource map[string]any) bool { return resource["name"] == "jellyfin" })
	}
	// The fake agent "installs" apps from the Apps page.
	if _, err := os.Stat(statePath("jellyfin-installed")); err == nil {
		resources = append(resources, map[string]any{"type": "lxc", "node": "pve", "vmid": 140, "name": "jellyfin", "status": "running", "tags": "iglo;jellyfin", "maxcpu": 4, "maxmem": 3_221_225_472, "uptime": 60})
	}
	if _, err := os.Stat(statePath("media-installed")); err == nil {
		resources = append(resources, map[string]any{"type": "lxc", "node": "pve", "vmid": 130, "name": "media", "status": "running", "tags": "iglo;media", "maxcpu": 4, "maxmem": 4_294_967_296, "uptime": 60})
	}
	{
		for _, app := range scopedApps {
			if _, err := os.Stat(statePath(app["name"].(string) + "-installed")); err == nil {
				resource := maps.Clone(app)
				if app["name"] == "video" && videoSwitch("video-stopped") {
					resource["status"] = "stopped"
				}
				// Play and Stop on the Gaming page start and stop the fake container.
				if _, err := os.Stat(statePath("gaming-running")); err == nil && app["name"] == "gaming" {
					resource["status"], resource["cpu"], resource["mem"], resource["uptime"] = "running", 0.35, 2_200_000_000, 600
				}
				resources = append(resources, resource)
			}
		}
	}
	// With the file vm-running, the VM runs, to try a VM on the CPU and Memory pages.
	if _, err := os.Stat(statePath("vm-running")); err == nil {
		for _, resource := range resources {
			if resource["vmid"] == 200 {
				resource["status"], resource["cpu"], resource["mem"], resource["uptime"] = "running", 0.4, 5_100_000_000, 7200
			}
		}
	}
	if _, err := os.Stat(statePath("headscale-budget-overflow")); err == nil {
		resources = append(resources, map[string]any{"type": "qemu", "node": "pve", "vmid": 999, "name": "budget-fixture", "status": "stopped", "maxmem": int64(24 << 30)})
	}
	for _, resource := range resources {
		// The disk of a guest, for the Storage page. Like Proxmox, a stopped
		// guest has a size but no use.
		if disk, ok := guestDisks[fmt.Sprint(resource["vmid"])]; ok {
			resource["maxdisk"] = disk[1]
			if resource["status"] == "running" {
				resource["disk"] = disk[0]
			}
		}
		id := resource["type"].(string) + "/" + fmt.Sprint(resource["vmid"])
		switch resource["type"] {
		case "node":
			id = "node/pve"
		case "storage":
			id = "storage/pve/" + resource["storage"].(string)
		}
		resource["id"] = id
	}

	writeData(w, resources)
}

// guestDisks is the use and the size of the disk of each fake guest, by VMID.
// Together they fill most of local-lvm, like a real host after a while.
var guestDisks = map[string][2]int64{
	"100": {2_100_000_000, 8_589_934_592},
	"101": {14_000_000_000, 34_359_738_368},
	"102": {160_000_000_000, 214_748_364_800},
	"130": {9_000_000_000, 17_179_869_184},
	"140": {6_000_000_000, 34_359_738_368},
	"160": {3_200_000_000, 8_589_934_592},
	"170": {38_000_000_000, 68_719_476_736},
	"180": {6_500_000_000, 17_179_869_184},
	"190": {0, 68_719_476_736},
	"200": {0, 85_899_345_920},
	"210": {900_000_000, 4_294_967_296},
	"220": {1_000_000_000, 8_589_934_592},
}

// backupJobs shows the job that the fake agent saved.
func (p *fakeProxmox) backupJobs(w http.ResponseWriter, r *http.Request) {
	data, err := os.ReadFile(statePath("backup-job.json"))
	if err != nil {
		writeData(w, []any{})
		return
	}

	var job struct {
		Enabled                            bool
		Days                               []string
		Hour, Minute                       int
		Storage                            string
		Exclude                            []int
		KeepDaily, KeepWeekly, KeepMonthly int
	}
	json.Unmarshal(data, &job)

	schedule := fmt.Sprintf("%02d:%02d", job.Hour, job.Minute)
	if len(job.Days) > 0 && len(job.Days) < 7 {
		schedule = strings.Join(job.Days, ",") + " " + schedule
	}
	exclude := []string{}
	for _, vmid := range job.Exclude {
		exclude = append(exclude, fmt.Sprint(vmid))
	}
	enabled := 0
	if job.Enabled {
		enabled = 1
	}

	writeData(w, []map[string]any{{
		"id": "iglo-backup", "schedule": schedule, "storage": job.Storage, "all": 1, "enabled": enabled,
		"exclude": strings.Join(exclude, ","), "next-run": time.Now().Add(12 * time.Hour).Unix(),
		"prune-backups": map[string]any{
			"keep-daily": fmt.Sprint(job.KeepDaily), "keep-weekly": fmt.Sprint(job.KeepWeekly), "keep-monthly": fmt.Sprint(job.KeepMonthly),
		},
	}})
}

func (p *fakeProxmox) node(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api2/json/nodes/pve/")
	parts := strings.Split(path, "/")
	content := r.URL.Query().Get("content")

	p.mu.Lock()
	defer p.mu.Unlock()

	switch {
	case path == "storage" && content == "rootdir":
		writeData(w, []map[string]any{
			// A 512 GB NVMe, like the Mini PC: Proxmox keeps about 100 GB of it.
			{"storage": "local-lvm", "type": "lvmthin", "active": 1, "total": 400_000_000_000, "used": 30_000_000_000, "avail": 370_000_000_000},
			{"storage": "fast-zfs", "type": "zfspool", "active": 1, "total": 900_000_000_000, "used": 100_000_000_000, "avail": 800_000_000_000},
		})
	case path == "storage" && content == "backup":
		if _, err := os.Stat(statePath("no-backup-storage")); err == nil {
			writeData(w, []any{})
			return
		}
		storages := []map[string]any{
			{"storage": "local", "type": "dir", "active": 1, "shared": 0, "total": 98_000_000_000, "used": 41_000_000_000},
			{"storage": "nas-backups", "type": "nfs", "active": 1, "shared": 1, "total": 7_900_000_000_000, "used": 2_100_000_000_000},
		}
		// A Backups share that holds Proxmox backups, from the Storage page.
		if data, err := os.ReadFile(statePath("storage.cfg")); err == nil {
			for line := range strings.Lines(string(data)) {
				if id, ok := strings.CutPrefix(strings.TrimSpace(line), "dir: "); ok {
					storages = append(storages, map[string]any{"storage": id, "type": "dir", "active": 1, "shared": 0, "total": 3_900_000_000_000, "used": 600_000_000_000})
				}
			}
		}
		writeData(w, storages)
	case len(parts) == 3 && parts[0] == "storage" && parts[2] == "content" && r.Method == http.MethodGet:
		writeData(w, p.backups[parts[1]])
	case len(parts) >= 4 && parts[0] == "storage" && parts[2] == "content" && r.Method == http.MethodDelete:
		volid := strings.Join(parts[3:], "/")
		kept := []backup{}
		for _, item := range p.backups[parts[1]] {
			if item.VolID != volid {
				kept = append(kept, item)
			}
		}
		p.backups[parts[1]] = kept
		writeData(w, "UPID:pve:delete")
	case path == "vzdump" && r.Method == http.MethodPost:
		r.ParseForm()
		var vmid int
		fmt.Sscan(r.Form.Get("vmid"), &vmid)
		storage := r.Form.Get("storage")
		now := time.Now()
		upid := fmt.Sprintf("UPID:pve:vzdump:%d", now.UnixNano())
		_, fail := os.Stat(statePath("backup-fails"))
		task := backupTask{finishes: now.Add(4 * time.Second), failed: fail == nil}
		p.oneOff[upid] = task
		if !task.failed {
			volid := fmt.Sprintf("%s:backup/vzdump-lxc-%d-%d.tar.zst", storage, vmid, now.Unix())
			time.AfterFunc(time.Until(task.finishes), func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.backups[storage] = append(p.backups[storage], backup{volid, vmid, now.Unix(), 1_200_000_000, "", 0, "tar.zst"})
			})
		}
		writeData(w, upid)
	case path == "lxc" && r.Method == http.MethodPost:
		r.ParseForm()
		log.Println("restore", r.Form.Get("ostemplate"), "to", r.Form.Get("vmid"))
		writeData(w, "UPID:pve:restore")
	case len(parts) == 3 && parts[0] == "lxc" && parts[2] == "config":
		// The installed apps are from an older release, so the Apps page offers an update.
		description := "Installed by Iglo-OS\niglo-version: v0.7.1\n"
		if parts[1] == "210" {
			description += "iglo-headscale-hostname: " + mockHeadscaleHost() + "\n"
		}
		if parts[1] == "220" {
			_, address := mockVideoInstall()
			if address.IsValid() {
				description += "iglo-video-address: " + address.String() + "\n"
			}
		}
		config := map[string]any{
			"rootfs":      "local-lvm:vm-" + parts[1] + "-disk-0,size=8G",
			"description": description,
		}
		if mount := mockNASMount(parts[1]); mount != "" {
			config["mp0"] = mount
		}
		writeData(w, config)
	case len(parts) == 3 && parts[0] == "lxc" && parts[2] == "interfaces":
		var vmid int
		fmt.Sscan(parts[1], &vmid)
		if vmid == 220 {
			_, address := mockVideoInstall()
			writeData(w, []map[string]any{{"name": "eth0", "inet": address.String()}})
			return
		}
		writeData(w, []map[string]any{{"name": "lo", "inet": "127.0.0.1/8"}, {"name": "eth0", "inet": fmt.Sprintf("192.168.1.%d/24", vmid%200+20)}})
	case len(parts) >= 3 && parts[0] == "lxc" && parts[2] == "feature":
		supported := 1
		if mockNASMount(parts[1]) != "" && r.URL.Query().Get("feature") == "snapshot" {
			supported = 0
		}
		writeData(w, map[string]any{"hasFeature": supported})
	case len(parts) == 3 && parts[2] == "snapshot" && r.Method == http.MethodGet:
		writeData(w, append(p.snapshots[parts[1]], map[string]any{"name": "current"}))
	case len(parts) == 3 && parts[2] == "snapshot" && r.Method == http.MethodPost:
		r.ParseForm()
		p.snapshots[parts[1]] = append(p.snapshots[parts[1]], map[string]any{"name": r.Form.Get("snapname"), "snaptime": time.Now().Unix()})
		writeData(w, "UPID:pve:snapshot")
	case len(parts) >= 4 && parts[2] == "snapshot":
		writeData(w, "UPID:pve:"+parts[len(parts)-1])
	case r.Method == http.MethodPost && strings.Contains(path, "/status/"):
		if strings.HasSuffix(path, "lxc/190/status/start") {
			os.WriteFile(statePath("gaming-running"), nil, 0o600)
			// Every start brings the PC session back.
			os.Remove(statePath("gaming-pc-ended"))
		} else if strings.HasSuffix(path, "lxc/220/status/start") {
			os.Remove(statePath("video-stopped"))
		} else if strings.Contains(path, "lxc/220/status/") && !strings.HasSuffix(path, "/reboot") {
			os.WriteFile(statePath("video-stopped"), nil, 0600)
		} else if strings.Contains(path, "lxc/190/status/") {
			os.Remove(statePath("gaming-running"))
		}
		writeData(w, "UPID:pve:action")
	case path == "rrddata" || strings.HasSuffix(path, "/rrddata"):
		writeData(w, fakeUsage(parts, r.URL.Query().Get("timeframe")))
	case path == "disks/list":
		writeData(w, []map[string]any{
			{"devpath": "/dev/nvme0n1", "model": "SAMSUNG MZVL2512HCJQ-00BH1", "serial": "S6Z1", "size": 512_110_190_592, "type": "nvme", "health": "PASSED", "wearout": 96, "used": "LVM"},
			{"devpath": "/dev/sda", "model": "WDC WD40EFRX", "serial": "WD-1", "size": 4_000_787_030_016, "type": "hdd", "health": "PASSED", "wearout": "N/A", "used": "ZFS"},
			{"devpath": "/dev/sdb", "model": "ST4000VN008", "serial": "ZD1", "size": 4_000_787_030_016, "type": "hdd", "health": "FAILED", "wearout": "N/A", "used": "ZFS"},
		})
	case path == "disks/zfs":
		writeData(w, []map[string]any{{"name": "tank", "health": "DEGRADED", "size": 3_985_729_650_688, "alloc": 1_200_000_000_000, "free": 2_785_729_650_688, "frag": 3, "dedup": 1.0}})
	case path == "network":
		writeData(w, []map[string]any{
			{"iface": "vmbr0", "type": "bridge", "cidr": "192.168.1.10/24", "address": "192.168.1.10", "netmask": "24", "gateway": "192.168.1.1", "active": 1},
		})
	case path == "tasks":
		// Fixed times, so the manager sees each task once, as on Proxmox.
		now := mockStart.Unix()
		tasks := []map[string]any{
			{"upid": "UPID:pve:0001:vzdump::root@pam:", "type": "vzdump", "id": "", "user": "root@pam", "status": "job errors", "starttime": now - 7200, "endtime": now - 6900},
			{"upid": "UPID:pve:0002:vzsnapshot:101:iglo@pve!manager:", "type": "vzsnapshot", "id": "101", "user": "iglo@pve!manager", "status": "OK", "starttime": now - 3600, "endtime": now - 3590},
		}
		if r.URL.Query().Get("typefilter") == "vzdump" {
			tasks = tasks[:1]
		}
		// With .dev/backup-running, the nightly job runs now.
		if r.URL.Query().Get("source") == "active" {
			tasks = []map[string]any{}
			if _, err := os.Stat(statePath("backup-running")); err == nil {
				tasks = append(tasks, map[string]any{"upid": "UPID:pve:0003:vzdump::root@pam:", "type": "vzdump", "id": "", "user": "root@pam", "status": "RUNNING", "starttime": time.Now().Unix() - 600})
			}
		}
		writeData(w, tasks)
	case strings.HasPrefix(path, "tasks/") && strings.HasSuffix(path, "/log"):
		writeData(w, []map[string]any{
			{"n": 1, "t": "INFO: starting new backup job: vzdump --all 1 --storage local --mode snapshot"},
			{"n": 2, "t": "INFO: Starting Backup of VM 101 (lxc)"},
			{"n": 3, "t": "ERROR: Backup of VM 101 failed - no space left on device"},
			{"n": 4, "t": "INFO: Backup job finished with errors"},
		})
	case strings.HasPrefix(path, "tasks/"):
		status, exitStatus := "stopped", "OK"
		if task, ok := p.oneOff[parts[1]]; ok {
			switch {
			case time.Now().Before(task.finishes):
				status, exitStatus = "running", ""
			case task.failed:
				exitStatus = "no space left on device"
			}
		}
		writeData(w, map[string]any{"status": status, "exitstatus": exitStatus})
	default:
		log.Println("fake proxmox: no answer for", r.Method, path)
		http.NotFound(w, r)
	}
}

func mockNASMount(vmid string) string {
	if vmid == "101" {
		return "/mnt/iglo/shares/videos-1,mp=/data/media,backup=0,ro=1"
	}
	return ""
}

// fakeGPUHistory makes GPU load on the times of fakeUsage: a little 3D for
// the desktop, and video work in the evening waves. `.dev/no-gpu` hides it,
// like a host without a GPU.
func fakeGPUHistory(timeframe string) agent.GPUHistory {
	if _, err := os.Stat(statePath("no-gpu")); err == nil {
		return agent.GPUHistory{Points: []agent.GPUPoint{}}
	}
	setup, ok := usageSteps[timeframe]
	if !ok {
		return agent.GPUHistory{Points: []agent.GPUPoint{}}
	}
	start := time.Now().Unix()/setup.step*setup.step - setup.step*setup.count
	points := make([]agent.GPUPoint, 0, setup.count)
	for i := range setup.count {
		wave := 0.5 + 0.5*math.Sin(float64(i)*10*math.Pi/float64(setup.count))
		points = append(points, agent.GPUPoint{
			Time:   start + i*setup.step,
			Render: 0.02 + 0.15*wave*wave*wave + 0.02*rand.Float64(),
			Video:  0.6 * math.Max(0, wave-0.6) / 0.4 * (0.7 + 0.3*rand.Float64()),
		})
	}
	return agent.GPUHistory{Available: true, Points: points}
}

var usageSteps = map[string]struct{ step, count int64 }{
	"hour": {60, 60}, "day": {60, 1440}, "week": {1800, 336}, "month": {1800, 1440}, "year": {21600, 1440},
}

// fakeUsage makes smooth, slightly noisy RRD rows like Proxmox VE 9 returns them.
func fakeUsage(parts []string, timeframe string) []map[string]any {
	setup, ok := usageSteps[timeframe]
	step, count := setup.step, setup.count
	if !ok {
		return []map[string]any{}
	}

	isNode := parts[0] == "rrddata"
	vmid := int64(0)
	if !isNode {
		fmt.Sscan(parts[1], &vmid)
	}
	maxMem := 34_359_738_368.0
	if !isNode {
		maxMem = 4_294_967_296
	}

	start := time.Now().Unix()/step*step - step*count
	rows := make([]map[string]any, 0, count)
	for i := range count {
		at := start + i*step
		row := map[string]any{"time": at}
		// The stopped VM has no data, and the newest row is still empty, like in Proxmox.
		if vmid != 200 && i < count-1 {
			// Seven waves in every timeframe, so a long timeframe looks as smooth as a short one.
			wave := 0.5 + 0.5*math.Sin(float64(i)*14*math.Pi/float64(count)+float64(vmid))
			noise := rand.Float64()
			row["cpu"] = 0.03 + 0.25*wave*wave + 0.05*noise
			row["netin"] = 40_000 + 2_500_000*wave*noise
			row["netout"] = 15_000 + 600_000*wave*rand.Float64()
			if isNode {
				row["memused"], row["memtotal"] = maxMem*(0.28+0.06*wave), maxMem
			} else {
				row["mem"], row["maxmem"] = maxMem*(0.3+0.1*wave), maxMem
			}
		}
		rows = append(rows, row)
	}

	return rows
}
