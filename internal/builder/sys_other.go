//go:build !linux

package builder

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Without control groups only the group of processes is known, and memory has
// no limit. This is for development.

var (
	readable     []string
	writable     []string
	writableDisk []string
)

func attributes() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

type groups struct{}

type group struct{}

func newGroups() (*groups, error) { return nil, fault.Unsupported("The sandbox for builds") }

func (*groups) add(int, int64) (*group, error) { return &group{}, nil }

func (*groups) end(_ *group, pid int) error {
	if pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	return nil
}

func (*group) path() string { return "" }
func (*group) killed() bool { return false }
func (*group) measure()     {}
func (*group) freeze(bool)  {}
func (*group) peak(s *os.ProcessState) int64 {
	if u, ok := s.SysUsage().(*syscall.Rusage); ok {
		return u.Maxrss
	}
	return 0
}

func spareMemory() int64 { return 1 << 40 }

func free(dir string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return 1 << 40
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

func space(i fs.FileInfo) (size int64, node uint64, names uint64) {
	if s, ok := i.Sys().(*syscall.Stat_t); ok {
		return s.Blocks * 512, s.Ino, uint64(s.Nlink)
	}
	return i.Size(), 0, 1
}

func usedAt(i fs.FileInfo) time.Time { return i.ModTime() }

func harden() error { return nil }

func canNarrow() bool { return false }

func begin(order) error { return errors.New("no sandbox on this system") }
