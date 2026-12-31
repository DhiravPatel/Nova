package bkp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

type Name = safefs.Name

const (
	scanTime = 20 * time.Second
	// spare stays free on every disk that this package writes to.
	spare = 64 << 20
)

// Register adds the operations and removes what a crash has left behind.
func Register(r *ops.Registry) {
	go sweep()
	register(r, fil.New())
}

// RegisterFor is for tests that give the worker a home folder of its own.
func RegisterFor(r *ops.Registry, f *fil.Service) { register(r, f) }

func register(r *ops.Registry, f *fil.Service) {
	ops.Handle(r, OpScan, func(c *ops.Call, in ScanIn) (ScanOut, error) { return scan(c, in, scanTime) })
	ops.Stream(r, OpRead, read)
	ops.Stream(r, OpWrite, func(c *ops.Call, in WriteIn, s *rpc.Stream) error { return write(c, in, s, f) })
	ops.Stream(r, OpCount, count)
}

func home() Name {
	h, _ := os.UserHomeDir()
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		h = u.HomeDir
	}
	return Name(h)
}

func join(dir, n Name) Name {
	if dir == "" {
		return n
	}
	return dir + "/" + n
}

func parent(rel Name) Name {
	if p := rel.Parent(); p != "." {
		return p
	}
	return ""
}

func badStream() error {
	return fault.New(422, "BKP-STREAM", "The parts of NOVA did not understand each other.", "Restart NOVA so that all parts have the same version.")
}

func noSpace(need, free int64) error {
	return fault.New(507, "BKP-NO-SPACE", "There is not enough space on this disk.", "Free some space or choose another disk. Nothing was changed.").With("need", need).With("free", free)
}

// message reads the next frame, which is a message or bytes.
func message(s *rpc.Stream, v any) (data []byte, err error) {
	f, err := s.Recv()
	if err != nil {
		return nil, err
	}
	if f.Message == nil {
		return f.Data, nil
	}
	d := json.NewDecoder(bytes.NewReader(f.Message))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return nil, badStream()
	}
	return nil, nil
}

// free is the space on the disk of an opened folder or file.
func free(fd int) int64 {
	if s, err := disks.Of(fd); err == nil {
		return s.Free
	}
	return 1 << 62 // unknown; the writing itself will tell
}

// word is the short reason of a failure, see End and Failed.
func word(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EROFS), errors.Is(err, safefs.ErrProtected):
		return "denied"
	case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		return "path"
	case errors.Is(err, fs.ErrExist), errors.Is(err, unix.ENOTEMPTY):
		return "taken"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.EISDIR), errors.Is(err, safefs.ErrSpecial):
		return "gone"
	case errors.Is(err, unix.ENAMETOOLONG), errors.Is(err, unix.EILSEQ), errors.Is(err, unix.EINVAL):
		return "name"
	}
	return "unreadable"
}

// tick is longer than the step in which Linux moves the clock of file times.
const tick = 30 * time.Millisecond

// recent reports whether a further change could still get the same times as the
// last one and stay unseen.
func recent(i safefs.Info, now time.Time) (yes, coarse bool) {
	last := i.Changed
	if i.Modified.After(last) && i.Modified.Before(now.Add(time.Minute)) {
		last = i.Modified
	}
	coarse = i.Changed.Nanosecond() == 0 && i.Modified.Nanosecond() == 0
	if coarse {
		return now.Sub(last) < 2*time.Second, true
	}
	return now.Sub(last) < tick, false
}

func version(i safefs.Info) string {
	return i.Version() + "-" + strconv.FormatInt(i.Changed.UnixNano(), 36)
}

// once makes a version that no other look will give again, so that the file is
// read in the next copy in any case.
func once(v string, now time.Time) string { return v + "~" + strconv.FormatInt(now.UnixNano(), 36) }

func marked(i safefs.Info, now time.Time) string {
	if yes, _ := recent(i, now); yes {
		return once(version(i), now)
	}
	return version(i)
}

func remove(d *safefs.Dir, n Name) {
	_ = (&safefs.Remover{Ctx: context.Background()}).Remove(d, n)
}
