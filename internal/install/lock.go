package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// LockDpkg waits up to ten minutes until no other program installs something
// (INS-02-E2) and then holds the lock of the package manager until this
// process ends. dpkg must be called with DPKG_FRONTEND_LOCKED=1.
func LockDpkg(ctx context.Context, out io.Writer) error { return lockDpkg(ctx, out) }

var held *os.File

func lockDpkg(ctx context.Context, out io.Writer) error {
	if held != nil {
		return nil
	}
	f, err := os.OpenFile("/var/lib/dpkg/lock-frontend", os.O_RDWR|os.O_CREATE, 0o640)
	if err != nil {
		return err
	}
	told := false
	for end := time.Now().Add(10 * time.Minute); ; {
		l := syscall.Flock_t{Type: syscall.F_WRLCK}
		err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &l)
		if err == nil {
			held = f
			return nil
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EACCES) {
			f.Close()
			return err
		}
		if !told {
			told = true
			q := syscall.Flock_t{Type: syscall.F_WRLCK}
			who := ""
			if syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &q) == nil && q.Pid > 0 {
				b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", q.Pid))
				who = fmt.Sprintf(" (%s, process %d)", string(b[:max(0, len(b)-1)]), q.Pid)
			}
			fmt.Fprintln(out, fault.Spec("INS-02-E2").Message+who)
		}
		if time.Now().After(end) {
			f.Close()
			return fault.Spec("INS-02-E2")
		}
		select {
		case <-ctx.Done():
			f.Close()
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
