package ins

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// hold keeps the search on one thread, whose time is measured.
const isThread = true

func hold() func() {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}

func worked() time.Duration {
	var u unix.Rusage
	if unix.Getrusage(unix.RUSAGE_THREAD, &u) != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// ownTable asks cron for the table of this account. Its file is not readable.
func ownTable(ctx context.Context) []byte {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/usr/bin/crontab", "-l")
	c.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	b, err := c.Output()
	if err != nil || len(b) > fileMax {
		return nil
	}
	return b
}
