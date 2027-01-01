package scan

import "golang.org/x/sys/unix"

// gentle lets everything else on the server read first. Only the disk is
// left to others: the processor is shared fairly, so that a search stays quick.
func gentle() {
	const (
		whoProcess = 1
		lowest     = 2<<13 | 7
	)
	id := unix.Gettid()
	_ = unix.Setpriority(unix.PRIO_PROCESS, id, 10)
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, uintptr(id), lowest)
}
