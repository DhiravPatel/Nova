package safefs

import (
	"errors"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const openPath = unix.O_PATH

func fdPath(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }

func pathOf(fd int) (string, error) { return os.Readlink(fdPath(fd)) }

// openSub lets the kernel refuse links and mounts, also bind mounts, which
// carry the same device number.
func openSub(dir int, n Name, sameDisk bool) (fd int, err error) {
	how := unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS}
	if sameDisk {
		how.Resolve |= unix.RESOLVE_NO_XDEV
	}
	err = again(func() error { fd, err = unix.Openat2(dir, string(n), &how); return err })
	switch {
	case err == unix.EXDEV:
		return -1, ErrOtherDisk
	case err == unix.EACCES && !sameDisk:
		return openFolder(dir, n, unix.O_NOFOLLOW)
	case err == unix.ENOSYS || err == unix.EPERM || err == unix.EAGAIN:
		return openSubOld(dir, n, sameDisk)
	}
	return fd, fail("open", n, err)
}

func renameNew(from int, old string, to int, n string) error {
	err := unix.Renameat2(from, old, to, n, unix.RENAME_NOREPLACE)
	if err != unix.EINVAL && err != unix.ENOSYS {
		return err
	}
	return renameOld(from, old, to, n)
}

func exchange(from int, a string, to int, b string) error {
	err := unix.Renameat2(from, a, to, b, unix.RENAME_EXCHANGE)
	if err == unix.EINVAL || err == unix.ENOSYS {
		return errors.ErrUnsupported
	}
	return err
}

func cloneFile(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}

// copyRange lets the kernel copy, which some file systems do without moving
// any data.
func copyRange(dst, src *os.File, n int) (int, error) {
	return unix.CopyFileRange(int(src.Fd()), nil, int(dst.Fd()), nil, n, 0)
}

// reserve makes room for a file, so that a full disk is noticed at once.
func reserve(f *os.File, size int64) error {
	err := again(func() error { return unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_KEEP_SIZE, 0, size) })
	if err == unix.ENOSPC || err == unix.EDQUOT || err == unix.EFBIG {
		return err
	}
	return nil // not offered here
}

const (
	seekData = unix.SEEK_DATA
	seekHole = unix.SEEK_HOLE
)

var errNoAttr error = syscall.ENODATA

func mkfifo(dir int, n string, mode uint32) error { return unix.Mkfifoat(dir, n, mode) }

// forget drops the pages of a file from memory.
func forget(f *os.File) { _ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED) }

// SyncDisk writes everything of the file system of d.
func (d *Dir) SyncDisk() error { return unix.Syncfs(d.fd) }
