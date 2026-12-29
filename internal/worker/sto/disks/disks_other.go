//go:build darwin

package disks

import (
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func blockSize(s unix.Statfs_t) int64 { return int64(s.Bsize) }

func typeOf(s unix.Statfs_t) string { return unix.ByteSliceToString(s.Fstypename[:]) }

func readOnly(s unix.Statfs_t) bool { return s.Flags&unix.MNT_RDONLY != 0 }

func table() ([]mount, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	l := make([]unix.Statfs_t, n+4)
	if n, err = unix.Getfsstat(l, unix.MNT_NOWAIT); err != nil {
		return nil, err
	}
	var out []mount
	for _, s := range l[:n] {
		if s.Flags&unix.MNT_DONTBROWSE != 0 && s.Flags&unix.MNT_ROOTFS == 0 {
			continue
		}
		out = append(out, mount{id: strconv.Itoa(int(s.Fsid.Val[0])), root: "/", source: unix.ByteSliceToString(s.Mntfromname[:]),
			kind: typeOf(s), at: safefs.Name(unix.ByteSliceToString(s.Mntonname[:])), ro: readOnly(s) && s.Flags&unix.MNT_ROOTFS == 0})
	}
	return out, nil
}

func Mounts() ([]safefs.Name, error) {
	l, err := table()
	var out []safefs.Name
	for _, m := range l {
		out = append(out, m.at)
	}
	return out, err
}

// List reads all disks that are mounted.
func List() ([]Disk, error) {
	l, err := table()
	if err != nil {
		return nil, err
	}
	ds := list(l, statfs)
	for i := range ds {
		ds[i].Kind, ds[i].Health.State = "ssd", "unknown"
	}
	return ds, nil
}

func Unmounted() []Part { return []Part{} }

type OpenDeleted struct {
	Program string      `json:"program"`
	PID     int         `json:"pid"`
	Path    safefs.Name `json:"path"`
	Size    int64       `json:"size"`
	Dev     string      `json:"disk"`
}

func Deleted() []OpenDeleted { return []OpenDeleted{} }
