package fil

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const maxLeft = 200

func newDeleted() *filapi.DeletedOut {
	return &filapi.DeletedOut{Gone: []Name{}, Left: []filapi.Left{}, Mounts: []Name{}}
}

// stoppable returns a context that also ends when the caller sends a message.
// The work can then still report what was done.
func stoppable(c *ops.Call, st *rpc.Stream) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(c)
	go func() {
		if _, err := st.Recv(); err == nil {
			cancel()
		}
	}()
	return ctx, cancel
}

// teller sends progress a few times a second.
type teller struct {
	st   *rpc.Stream
	last time.Time
	filapi.Progress
}

func (t *teller) tell(now bool) {
	if t.st != nil && (now || time.Since(t.last) > 250*time.Millisecond) {
		t.last = time.Now()
		p := t.Progress
		_ = t.st.Send(filapi.Message{Progress: &p})
	}
}

// erase deletes one tree. at is the path that the person knows.
func (s *Service) erase(ctx context.Context, d *safefs.Dir, n, at Name, out *filapi.DeletedOut, t *teller) bool {
	clean := true
	g := s.guard()
	r := safefs.Remover{Ctx: ctx,
		Keep: func(i safefs.Info) error {
			if g.Is(i) {
				return safefs.ErrProtected
			}
			return nil
		},
		Gone: func(rel Name, i safefs.Info, freed int64) {
			if i.Kind != safefs.Folder {
				out.Files++
			}
			out.Freed += freed
			if t != nil {
				t.Files, t.Bytes, t.Now = out.Files, out.Freed, rel
				t.tell(false)
			}
		},
		Kept: func(rel Name, err error) {
			clean = false
			p := at + rel[len(n):]
			if errors.Is(err, safefs.ErrOtherDisk) {
				out.Mounts = append(out.Mounts, p)
				return
			}
			if out.LeftCount++; len(out.Left) < maxLeft {
				out.Left = append(out.Left, left(p, err))
			}
		}}
	return r.Remove(d, n) == nil && clean
}

func examineAll(g *safefs.Guard, paths []Name) error {
	for _, p := range paths {
		d, n, err := safefs.Locate(p)
		if err == nil {
			err = g.Check(d, n)
			d.Close()
		}
		if err != nil {
			return safefs.Fault(err, p.Base())
		}
	}
	return nil
}

// deleteCheck gives the refusals of delete before a job begins.
func (s *Service) deleteCheck(_ *ops.Call, in filapi.PathsIn) (struct{}, error) {
	if err := checkPaths(in.Paths); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, examineAll(s.guard(), in.Paths)
}

// delete removes for good. There is no way back, so everything that Linux or
// NOVA need is refused here, whoever asks.
func (s *Service) delete(c *ops.Call, in filapi.DeleteIn, st *rpc.Stream) error {
	if len(in.Trash) == 0 || len(in.Paths) > 0 {
		if err := checkPaths(in.Paths); err != nil {
			return err
		}
	}
	ctx, cancel := stoppable(c, st)
	defer cancel()
	out := newDeleted()
	t := &teller{st: st}
	g := s.guard()
	// All are examined before the first is touched.
	if err := examineAll(g, in.Paths); err != nil {
		return err
	}
	if len(in.Paths) > 0 {
		t.Step = "counting"
		t.tell(true)
		count, stop := context.WithTimeout(ctx, 10*time.Second)
		m, err := s.measure(count, in.Paths)
		stop()
		if err == nil {
			t.TotalFiles, t.TotalBytes = m.Files, m.Used
		}
	}
	t.Step = "deleting"
	for _, p := range in.Paths {
		if ctx.Err() != nil {
			break
		}
		d, n, err := safefs.Locate(p)
		if err == nil {
			if err = g.Check(d, n); err == nil && s.erase(ctx, d, n, p, out, t) {
				out.Gone = append(out.Gone, p)
			}
			d.Sync()
			d.Close()
		}
		if err != nil {
			out.LeftCount++
			out.Left = append(out.Left, left(p, err))
		}
	}
	if err := s.eraseTrash(ctx, in.Trash, out, t); err != nil {
		return err
	}
	out.Stopped = ctx.Err() != nil
	if len(out.Mounts) > 0 {
		slices.Sort(out.Mounts)
	}
	return st.Send(filapi.Message{Deleted: out})
}

func (s *Service) eraseTrash(ctx context.Context, list []filapi.TrashRef, out *filapi.DeletedOut, t *teller) error {
	open := map[Name]*trashDir{}
	defer func() {
		for _, t := range open {
			t.Close()
		}
	}()
	for _, e := range list {
		if ctx.Err() != nil {
			return nil
		}
		if !idForm.MatchString(e.ID) {
			return fault.Invalid("id", "This is not an entry of the trash.")
		}
		td := open[e.Root]
		if td == nil {
			var err error
			if td, _, err = s.openTrash(e.Root, false); err != nil {
				return safefs.Fault(err, e.Root.Base())
			}
			open[e.Root] = td
		}
		in, err := td.read(e.ID)
		if err != nil {
			continue // gone already
		}
		if s.erase(ctx, td.files, Name(e.ID), in.Path, out, t) {
			td.forget(e.ID)
			out.Gone = append(out.Gone, in.Path)
		}
	}
	return nil
}

// undo carries out the steps of a way back. Each step looks whether the item
// is still the same object; what was changed by others stays as it is.
func (s *Service) undo(c *ops.Call, in filapi.UndoIn) (*filapi.Undone, error) {
	out := &filapi.Undone{Left: []filapi.Left{}}
	for _, st := range in.Steps {
		at := st.Item.Path
		err := func() error {
			switch st.Do {
			case "restore":
				r, err := s.restore(c, filapi.RestoreIn{Entries: []filapi.TrashRef{{ID: st.Trash, Root: st.Root}}, CreateFolder: true})
				if err == nil && len(r.Left) > 0 {
					out.Left = append(out.Left, r.Left...)
					out.Done--
				}
				return err
			case "rename":
				if st.Rename == nil {
					return fault.Invalid("steps", "This way back is incomplete.")
				}
				r, err := s.rename(c, *st.Rename)
				if err == nil {
					out.Done += r.Count - 1
				}
				return err
			}
			if err := at.CheckPath(); err != nil {
				return err
			}
			d, n, err := safefs.Locate(at)
			if err != nil {
				return err
			}
			defer d.Close()
			if now, err := d.Lstat(n); err != nil {
				return err
			} else if now.Ident() != st.Item.Ident {
				return safefs.ErrChanged
			}
			if err := s.guard().Check(d, n); err != nil {
				return err
			}
			switch st.Do {
			case "trash":
				e, err := s.putAway(d, n)
				if err == nil && !slices.Contains(out.Roots, e.Root) {
					out.Roots = append(out.Roots, e.Root)
				}
				return err
			case "move":
				if err := st.To.CheckPath(); err != nil {
					return err
				}
				to, tn, err := safefs.Locate(st.To)
				if err != nil {
					return err
				}
				defer to.Close()
				return s.moveOne(c, d, n, to, tn)
			}
			return fault.Invalid("steps", "This way back is not known.")
		}()
		if err != nil {
			if at == "" {
				at = "/"
			}
			out.Left = append(out.Left, left(at, err))
			continue
		}
		out.Done++
	}
	return out, nil
}
