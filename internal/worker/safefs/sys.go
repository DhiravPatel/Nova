package safefs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// openSubOld is for systems that cannot refuse mounts while opening.
func openSubOld(dir int, n Name, sameDisk bool) (int, error) {
	fd, err := openFolder(dir, n, unix.O_NOFOLLOW)
	if err != nil || !sameDisk {
		return fd, err
	}
	var a, b unix.Stat_t
	if err := errors.Join(unix.Fstat(dir, &a), unix.Fstat(fd, &b)); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if a.Dev != b.Dev {
		unix.Close(fd)
		return -1, ErrOtherDisk
	}
	return fd, nil
}

// renameOld is for file systems that cannot refuse to replace (some network
// disks). A file gets the new name as a second name first, which fails if it
// is taken. For folders the system itself refuses a target with content, so
// only an empty folder of the same name could be replaced.
func renameOld(from int, old string, to int, n string) error {
	var s unix.Stat_t
	if unix.Fstatat(to, n, &s, unix.AT_SYMLINK_NOFOLLOW) == nil {
		return unix.EEXIST
	}
	if err := unix.Fstatat(from, old, &s, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if uint32(s.Mode)&unix.S_IFMT == unix.S_IFDIR {
		return unix.Renameat(from, old, to, n)
	}
	err := unix.Linkat(from, old, to, n, 0)
	switch err {
	case nil:
		return unix.Unlinkat(from, old, 0)
	case unix.EPERM, unix.EOPNOTSUPP, unix.ENOSYS, unix.EMLINK:
		return unix.Renameat(from, old, to, n)
	}
	return err
}
