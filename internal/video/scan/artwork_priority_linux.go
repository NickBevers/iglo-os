package scan

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func lowerArtworkPriority() {
	// Linux nice values apply to each thread. Keep this thread out of the
	// runtime pool after lowering its priority. Checked with x/sys v0.49.0
	// and Linux setpriority(2) on 2026-12-12.
	runtime.LockOSThread()
	if err := unix.Setpriority(unix.PRIO_PROCESS, unix.Gettid(), 15); err != nil {
		runtime.UnlockOSThread()
	}
}
