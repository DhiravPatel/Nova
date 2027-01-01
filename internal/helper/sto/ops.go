// Package sto holds two actions of the closed list of the Privileged Helper
// (chapter 3.5 of the specification): "Read partitions, mounts and health" and
// "Release or build up the emergency reserve". None of them takes a parameter.
package sto

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const (
	file    = safefs.Name("emergency-reserve")
	making  = safefs.Name(".emergency-reserve-new")
	most    = 200_000_000
	percent = 2
)

type helper struct {
	dir  safefs.Name
	root bool
	mu   sync.Mutex // one change of disks at a time
	log  *slog.Logger
	// run calls a program of the system with root rights; in is its input.
	run    func(ctx context.Context, limit time.Duration, in string, argv ...string) (string, error)
	reload func(context.Context) error // systemd reads the table of mounts again
	tune   func(eager string) error    // vm.swappiness
	loops  bool                        // tests use loop devices, which are never offered otherwise
}

var devicesOps = []string{stoapi.OpDevices, stoapi.OpFormat, stoapi.OpMount, stoapi.OpUnmount, stoapi.OpGrow, stoapi.OpSwap}

// Register adds the operations.
func Register(r *ops.Registry) {
	h := &helper{dir: safefs.Name(paths.FromEnv().State), root: os.Getuid() == 0, log: slog.Default(),
		run: func(ctx context.Context, limit time.Duration, in string, argv ...string) (string, error) {
			return outside.Run(ctx, limit, outside.As{In: in}, argv...)
		},
		reload: func(ctx context.Context) error {
			b, err := units.OpenRoot(ctx)
			if err != nil {
				return err
			}
			defer b.Close()
			return b.Reload(ctx)
		},
		tune: func(v string) error { return os.WriteFile("/proc/sys/vm/swappiness", []byte(v), 0o644) },
	}
	h.register(r)
}

func (h *helper) register(r *ops.Registry) {
	ops.Handle(r, "sto.disks", h.disks)
	ops.Handle(r, "sto.reserve-release", h.release)
	ops.Handle(r, "sto.reserve-build", h.build)
	h.registerDevices(r)
}

func (h *helper) disks(*ops.Call, struct{}) (*stoapi.Facts, error) {
	l, err := disks.List()
	if err != nil {
		return nil, err
	}
	r, _ := h.state()
	return &stoapi.Facts{Disks: l, Unmounted: disks.Unmounted(), Deleted: disks.Deleted(), Reserve: r}, nil
}

func (h *helper) open() (*safefs.Dir, error) { return safefs.Open(h.dir) }

func (h *helper) state() (r stoapi.Reserve, err error) {
	d, err := h.open()
	if err != nil {
		return r, err
	}
	defer d.Close()
	s, err := disks.Of(d.FD())
	if err != nil {
		return r, err
	}
	r.Possible = h.root
	r.Want = min(most, s.Total/100*percent)
	if i, err := d.Lstat(file); err == nil && i.Kind == safefs.File {
		r.Size = i.Used
	}
	return r, nil
}

// release deletes the reserve. This works on a full disk, too.
func (h *helper) release(*ops.Call, struct{}) (r stoapi.Reserve, err error) {
	d, err := h.open()
	if err != nil {
		return r, err
	}
	defer d.Close()
	for _, n := range []safefs.Name{file, making} {
		if err := d.Unlink(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return r, err
		}
	}
	d.Sync()
	return h.state()
}

// build makes the reserve, but only when there is plenty of room.
func (h *helper) build(c *ops.Call, _ struct{}) (r stoapi.Reserve, err error) {
	if !h.root {
		return r, fault.Unsupported("The emergency reserve")
	}
	d, err := h.open()
	if err != nil {
		return r, err
	}
	defer d.Close()
	if r, err = h.state(); err != nil || r.Size >= r.Want {
		return r, err
	}
	s, err := disks.Of(d.FD())
	if err != nil {
		return r, err
	}
	if s.Free < 3*r.Want || s.Percent() >= 95 {
		return r, fault.New(409, "STO-NO-ROOM", "There is not enough free space for the reserve yet.", "It is built up by itself later.")
	}
	_ = d.Unlink(making)
	f, err := d.Create(making, 0o600)
	if err != nil {
		return r, err
	}
	defer f.Close()
	err = unix.Fchown(int(f.Fd()), 0, 0)
	if err == nil {
		err = fill(c, f, r.Want)
	}
	if err == nil {
		err = d.Replace(making, d, file)
	}
	if err != nil {
		_ = d.Unlink(making)
		return r, err
	}
	d.Sync()
	return h.state()
}

// fill really takes the space. Where the file system cannot promise it, the
// content is written, with bytes that are not compressed to nothing.
func fill(c context.Context, f *os.File, size int64) error {
	if err := safefs.Reserve(f, size); err != nil {
		return err
	}
	if i, err := safefs.StatFile(f); err == nil && i.Used >= size {
		return f.Sync()
	}
	b := make([]byte, 1<<20)
	x := uint64(0x9e3779b97f4a7c15)
	for done := int64(0); done < size; done += int64(len(b)) {
		if c.Err() != nil {
			return c.Err()
		}
		for i := range b {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			b[i] = byte(x)
		}
		if _, err := f.WriteAt(b[:min(int64(len(b)), size-done)], done); err != nil {
			return err
		}
	}
	return f.Sync()
}
