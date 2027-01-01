package keep

import (
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// macOS is only for development: the folder of a shell is not followed there.

func peerUID(c net.Conn) (int, error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	uid := -1
	var perr error
	err = raw.Control(func(fd uintptr) {
		var u *unix.Xucred
		if u, perr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); perr == nil {
			uid = int(u.Uid)
		}
	})
	if err == nil {
		err = perr
	}
	return uid, err
}

func loose(f *os.File) *os.File { return f }

func processName(pid int) string {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return ""
	}
	return unix.ByteSliceToString(p.Proc.P_comm[:])
}

func firstChild(int) int { return 0 }

func processFolder(int) string { return "" }

func BootID() string {
	t, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return ""
	}
	return time.Unix(t.Sec, 0).UTC().Format(time.RFC3339)
}

func BootTime() time.Time {
	t, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}
	}
	return time.Unix(t.Sec, 0)
}

// MemoryKills counts how often the system ended a program for lack of memory.
func MemoryKills() int64 { return 0 }
