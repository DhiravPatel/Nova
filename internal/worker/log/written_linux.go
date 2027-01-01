package logs

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// written asks the kernel which ordinary files the programs of this account
// hold open for writing.
func written() (out []held) {
	l, _ := os.ReadDir("/proc")
	for _, e := range l {
		if _, err := strconv.Atoi(e.Name()); err != nil || e.Name() == strconv.Itoa(os.Getpid()) {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		fds, err := os.ReadDir(filepath.Join(dir, "fd"))
		if err != nil {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(dir, "comm"))
		for _, f := range fds {
			p, err := os.Readlink(filepath.Join(dir, "fd", f.Name()))
			if err != nil || !strings.HasPrefix(p, "/") || strings.HasSuffix(p, " (deleted)") || strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/tmp/") || strings.Contains(p, "/.") {
				continue
			}
			info, _ := os.ReadFile(filepath.Join(dir, "fdinfo", f.Name()))
			_, flags, _ := strings.Cut(string(info), "flags:")
			flags, _, _ = strings.Cut(strings.TrimSpace(flags), "\n")
			n, err := strconv.ParseUint(flags, 8, 64)
			if err != nil || n&unix.O_ACCMODE == unix.O_RDONLY {
				continue
			}
			st, err := os.Stat(p)
			// A program that writes at the end writes a log, or something like
			// it; a database does not.
			if err != nil || !st.Mode().IsRegular() || n&unix.O_APPEND == 0 && !likeLog.MatchString(p) {
				continue
			}
			if out = append(out, held{p, strings.TrimSpace(string(name)), st.Size()}); len(out) >= 500 {
				return out
			}
		}
	}
	return out
}
