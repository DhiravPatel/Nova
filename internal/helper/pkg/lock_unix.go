package pkg

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// holder names the program that holds one of these locks, or "". The package
// managers use the locks of fcntl, which tell who holds them.
func holder(files ...string) string {
	for _, p := range files {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		l := syscall.Flock_t{Type: syscall.F_WRLCK}
		err = syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &l)
		f.Close()
		if err == nil && l.Type != syscall.F_UNLCK {
			return program(int(l.Pid))
		}
	}
	return ""
}

// pidOf reads files with the number of a program, for dnf.
func pidOf(l ...string) string {
	for _, s := range l {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 1 && syscall.Kill(n, 0) == nil {
			return program(n)
		}
	}
	return ""
}

func program(pid int) string {
	dir := "/proc/" + strconv.Itoa(pid)
	// Scripts carry the name of their language, so the first word that is a
	// path tells more.
	b, _ := os.ReadFile(dir + "/cmdline")
	w := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	if len(w) > 1 && (strings.Contains(w[0], "python") || strings.HasSuffix(w[0], "sh")) && strings.HasPrefix(w[1], "/") {
		return filepath.Base(w[1])
	}
	if f := strings.Fields(w[0]); len(f) > 0 {
		return filepath.Base(f[0])
	}
	return "another program"
}
