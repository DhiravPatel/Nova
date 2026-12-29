//go:build darwin

package safefs

import (
	"errors"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const openPath = 0

func fdPath(fd int) string { p, _ := pathOf(fd); return p }

func pathOf(fd int) (string, error) {
	var b [1024]byte
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETPATH, uintptr(unsafe.Pointer(&b))); e != 0 {
		return "", e
	}
	return unix.ByteSliceToString(b[:]), nil
}

func openSub(dir int, n Name, sameDisk bool) (int, error) { return openSubOld(dir, n, sameDisk) }

func renameNew(from int, old string, to int, n string) error {
	err := unix.RenameatxNp(from, old, to, n, unix.RENAME_EXCL)
	if err != unix.ENOTSUP && err != unix.EINVAL {
		return err
	}
	return renameOld(from, old, to, n)
}

func exchange(from int, a string, to int, b string) error {
	err := unix.RenameatxNp(from, a, to, b, unix.RENAME_SWAP)
	if err == unix.ENOTSUP || err == unix.EINVAL {
		return errors.ErrUnsupported
	}
	return err
}

func cloneFile(dst, src *os.File) error               { return errors.ErrUnsupported }
func copyRange(dst, src *os.File, n int) (int, error) { return 0, errors.ErrUnsupported }
func reserve(*os.File, int64) error                   { return nil }
func mkfifo(dir int, n string, mode uint32) error {
	return errors.ErrUnsupported
}

const (
	seekHole = 3
	seekData = 4
)

var errNoAttr error = syscall.ENOATTR

func forget(*os.File) {}

// SyncDisk writes everything of the file system of d.
func (d *Dir) SyncDisk() error { return unix.Sync() }
