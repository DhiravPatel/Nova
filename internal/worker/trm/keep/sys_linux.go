package keep

import (
	"bufio"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func peerUID(c net.Conn) (int, error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	uid := -1
	var perr error
	err = raw.Control(func(fd uintptr) {
		var u *unix.Ucred
		if u, perr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); perr == nil {
			uid = int(u.Uid)
		}
	})
	if err == nil {
		err = perr
	}
	return uid, err
}

// loose returns the same terminal as a file that can be closed while somebody
// reads from it. The way pty opens it, closing waits for the next output, and
// the line would never be hung up.
func loose(f *os.File) *os.File {
	raw, err := f.SyscallConn()
	if err != nil {
		return f
	}
	n := -1
	_ = raw.Control(func(fd uintptr) {
		if d, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3); err == nil {
			if unix.SetNonblock(d, true) == nil {
				n = d
			} else {
				_ = unix.Close(d)
			}
		}
	})
	if n < 0 {
		return f
	}
	_ = f.Close()
	return os.NewFile(uintptr(n), f.Name())
}

func processName(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	return strings.TrimSpace(string(b))
}

func firstChild(pid int) int {
	p := strconv.Itoa(pid)
	b, _ := os.ReadFile("/proc/" + p + "/task/" + p + "/children")
	first, _, _ := strings.Cut(string(b), " ")
	n, _ := strconv.Atoi(first)
	return n
}

func processFolder(pid int) string {
	d, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	return strings.TrimSuffix(d, " (deleted)")
}

// BootID changes with every start of the system.
func BootID() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}

// BootTime is the start of the system.
func BootTime() time.Time {
	return time.Unix(field("/proc/stat", "btime"), 0)
}

// MemoryKills counts how often the system ended a program for lack of memory.
func MemoryKills() int64 { return field("/proc/vmstat", "oom_kill") }

func field(file, name string) int64 {
	f, err := os.Open(file)
	if err != nil {
		return 0
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 0, 4<<10), 1<<20)
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), name+" "); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}
