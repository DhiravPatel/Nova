package trm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

func runtimeFolder() string {
	d := "/run/user/" + strconv.Itoa(os.Getuid())
	if own(d) {
		return d
	}
	return ""
}

// loginShell asks the system's own list, which may lie on another server.
func loginShell(name string) string {
	for _, l := range lines("/etc/passwd") {
		if f := strings.Split(l, ":"); len(f) == 7 && f[0] == name {
			return f[6]
		}
	}
	b, err := exec.Command("/usr/bin/getent", "passwd", "--", name).Output()
	if f := strings.Split(strings.TrimSpace(string(b)), ":"); err == nil && len(f) == 7 {
		return f[6]
	}
	return ""
}

// isKeeper compares the command line, because numbers are used again.
func isKeeper(pid int, id string) bool {
	if pid <= 1 {
		return false
	}
	b, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	a := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return a[len(a)-1] == id
}

// A little memory is held back, so that a shell still opens when everything
// else is used up: that is when somebody needs it.
var held struct {
	sync.Mutex
	b []byte
}

const heldBytes = 4 << 20

func reserve() {
	held.Lock()
	defer held.Unlock()
	if held.b != nil {
		return
	}
	b, err := unix.Mmap(-1, 0, heldBytes, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANONYMOUS)
	if err != nil {
		return
	}
	for i := 0; i < len(b); i += os.Getpagesize() {
		b[i] = 1
	}
	held.b = b
}

func release() {
	held.Lock()
	defer held.Unlock()
	if held.b != nil {
		_ = unix.Munmap(held.b)
		held.b = nil
	}
}
