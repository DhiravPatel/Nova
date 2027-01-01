//go:build !linux

package rights

import (
	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// handle works by name where the system has no descriptors without rights.
// Only development computers use it, never with full rights.
type handle struct {
	d  *safefs.Dir
	n  Name
	st safefs.Info
}

func hold(d *safefs.Dir, n Name) (*handle, error) {
	st, err := d.Lstat(n)
	return &handle{d, n, st}, err
}

func (h *handle) close() {}

func (h *handle) stat() (safefs.Info, error) { return h.d.Lstat(h.n) }

func (h *handle) own(uid, gid int) error {
	return unix.Fchownat(h.d.FD(), string(h.n), uid, gid, unix.AT_SYMLINK_NOFOLLOW)
}

func (h *handle) chmod(mode uint32) error {
	return unix.Fchmodat(h.d.FD(), string(h.n), mode, unix.AT_SYMLINK_NOFOLLOW)
}

func (h *handle) head() []byte {
	f, _, err := h.d.OpenFile(h.n)
	if err != nil {
		return nil
	}
	defer f.Close()
	b := make([]byte, 4096)
	k, _ := f.Read(b)
	return b[:k]
}

func attributePath(*safefs.Dir, Name) string { return "" }
