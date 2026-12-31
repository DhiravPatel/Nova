package bkp

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// low lets other programs go first. The priority belongs to the thread. It is
// never given back, so the thread ends together with the goroutine.
func low() {
	runtime.LockOSThread()
	id := unix.Gettid()
	_ = unix.Setpriority(unix.PRIO_PROCESS, id, 10)
	const (
		whoProcess = 1
		lowest     = 2<<13 | 7 // best effort; the idle class could wait forever
	)
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, uintptr(id), lowest)
}
