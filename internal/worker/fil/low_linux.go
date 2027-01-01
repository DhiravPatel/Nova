package fil

import "golang.org/x/sys/unix"

// gentle lets everything else on the server go first. The thread must belong
// to the calling goroutine alone.
func gentle() {
	id := unix.Gettid()
	_ = unix.Setpriority(unix.PRIO_PROCESS, id, 19)
	const (
		whoProcess = 1
		classIdle  = 3 << 13
	)
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, uintptr(id), classIdle)
}
