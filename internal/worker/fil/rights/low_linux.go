package rights

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// handle is one object that was looked at. Whatever happens to its name, all
// changes reach this object and no other.
type handle struct {
	fd int
	st safefs.Info
}

func hold(d *safefs.Dir, n Name) (*handle, error) {
	fd, err := unix.Openat(d.FD(), string(n), unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: n.Display(), Err: err}
	}
	h := &handle{fd: fd}
	if h.st, err = h.stat(); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return h, nil
}

func (h *handle) close() { unix.Close(h.fd) }

func (h *handle) path() string { return "/proc/self/fd/" + strconv.Itoa(h.fd) }

func (h *handle) stat() (safefs.Info, error) { return safefs.StatFD(h.fd) }

func (h *handle) own(uid, gid int) error {
	return unix.Fchownat(h.fd, "", uid, gid, unix.AT_EMPTY_PATH)
}

// chmod goes through the descriptor: the path in /proc leads to the object
// itself and not to its name.
func (h *handle) chmod(mode uint32) error { return unix.Chmod(h.path(), mode) }

func (h *handle) head() []byte {
	if h.st.Kind != safefs.File {
		return nil
	}
	f, err := os.OpenFile(h.path(), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	b := make([]byte, 4096)
	k, _ := f.Read(b)
	return b[:k]
}

func attributePath(d *safefs.Dir, n Name) string {
	return "/proc/self/fd/" + strconv.Itoa(d.FD()) + "/" + string(n)
}
