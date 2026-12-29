package install

import "syscall"

func freeSpace(path string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * s.Bsize, nil
}

// clockSynced asks the kernel whether something keeps the clock right.
func clockSynced() (synced, known bool) {
	var t syscall.Timex
	st, err := syscall.Adjtimex(&t)
	const timeError, staUnsync = 5, 0x40
	return st != timeError && t.Status&staUnsync == 0, err == nil
}
