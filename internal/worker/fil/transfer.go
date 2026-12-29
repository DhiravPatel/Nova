package fil

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const maxSteps = 20_000

func checkTransfer(in *filapi.TransferIn) error {
	if err := checkPaths(in.Paths); err != nil {
		return err
	}
	switch in.Conflict {
	case "":
		in.Conflict = filapi.Ask
	case filapi.Ask, filapi.Skip, filapi.KeepBoth, filapi.Replace, filapi.Merge:
	default:
		return fault.Invalid("conflict", "Choose skip, keep both, replace or merge.")
	}
	switch in.Inside {
	case "":
		in.Inside = safefs.Skip
	case safefs.Skip, safefs.KeepBoth, safefs.Replace:
	default:
		return fault.Invalid("inside", "Choose skip, keep both or replace.")
	}
	if in.Part != "" && !idForm.MatchString(in.Part) {
		return fault.Invalid("part", "This is not an earlier copy.")
	}
	return in.To.CheckPath()
}

// partName is the hidden name of an unfinished copy in the target folder.
func partName(part string, src Name) Name {
	h := sha256.Sum256([]byte(part + "\x00" + string(src)))
	return Name(safefs.TempPrefix + hex.EncodeToString(h[:10]))
}

// examine finds conflicts and refuses what cannot work, before anything is
// changed.
func (s *Service) examine(ctx context.Context, in filapi.TransferIn, to *safefs.Dir) (*filapi.Plan, error) {
	p := &filapi.Plan{Conflicts: []filapi.Conflict{}, Instant: in.Move}
	ts, err := to.Stat()
	if err != nil {
		return nil, safefs.Fault(err, in.To.Base())
	}
	if !to.Access(".", unix.W_OK|unix.X_OK) {
		return nil, safefs.Fault(fs.ErrPermission, in.To.Base())
	}
	g := s.guard()
	var far []Name
	for _, src := range in.Paths {
		d, n, err := safefs.Locate(src)
		if err != nil {
			return nil, safefs.Fault(err, src.Base())
		}
		err = func() error {
			defer d.Close()
			st, err := d.Lstat(n)
			if err != nil {
				return err
			}
			if in.Move {
				if err := g.Check(d, n); err != nil {
					return err
				}
			}
			if st.Kind == safefs.Folder {
				inside, err := safefs.LiesIn(to, st)
				if err != nil {
					return err
				}
				if inside {
					return fault.New(409, "FIL-INTO-ITSELF", fmt.Sprintf("“%s” cannot be put into itself.", n.Display()), "Choose a folder outside of it.")
				}
			}
			if st.Dev != ts.Dev {
				p.Instant = false
			}
			if !in.Move || st.Dev != ts.Dev {
				far = append(far, src)
			}
			if there, err := to.Lstat(n); err == nil {
				ds, err := d.Stat()
				if err == nil && ds.Same(ts) {
					return nil // the same folder: a second version, or nothing to move
				}
				p.Conflicts = append(p.Conflicts, filapi.Conflict{Name: n, Kind: st.Kind, Exists: there.Kind, Size: st.Size, Was: there.Size, When: there.Modified.UTC()})
			}
			return nil
		}()
		if err != nil {
			return nil, safefs.Fault(err, n)
		}
	}
	sp, err := disks.Of(to.FD())
	if err != nil {
		return nil, safefs.Fault(err, in.To.Base())
	}
	p.Free, p.Network = sp.Free, sp.Network()
	if len(far) > 0 {
		m, err := s.measure(ctx, far)
		if m != nil {
			p.Files, p.Bytes, p.Network = m.Files, m.Used, p.Network || m.Network
		}
		if errors.Is(err, context.DeadlineExceeded) {
			p.Partial = true
		} else if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (s *Service) transferPlan(c *ops.Call, in filapi.TransferIn) (*filapi.Plan, error) {
	if err := checkTransfer(&in); err != nil {
		return nil, err
	}
	to, err := s.openListed(in.To)
	if err != nil {
		return nil, err
	}
	defer to.Close()
	ctx, cancel := context.WithTimeout(c, 8*time.Second)
	defer cancel()
	return s.examine(ctx, in, to)
}

// run is one transfer.
type run struct {
	s   *Service
	ctx context.Context
	in  filapi.TransferIn
	out *filapi.TransferOut
	t   *teller
}

func (s *Service) transfer(c *ops.Call, in filapi.TransferIn, st *rpc.Stream) error {
	if err := checkTransfer(&in); err != nil {
		return err
	}
	if in.Part == "" {
		in.Part = newID()
	}
	ctx, cancel := stoppable(c, st)
	defer cancel()
	to, err := s.openListed(in.To)
	if err != nil {
		return err
	}
	defer to.Close()
	r := &run{s: s, ctx: ctx, in: in, t: &teller{st: st}, out: newTransfer()}
	r.t.Step = "counting"
	r.t.tell(true)
	p, err := s.examine(ctx, in, to)
	if ctx.Err() != nil && c.Err() == nil {
		// Stopped before anything was copied.
		r.out.Rest, r.out.Part, r.out.Stopped = in.Paths, in.Part, true
		return st.Send(filapi.Message{Transfer: r.out})
	}
	if err != nil {
		return err
	}
	if len(p.Conflicts) > 0 && in.Conflict == filapi.Ask {
		return conflictFault(p.Conflicts)
	}
	if !in.Resume && p.Bytes > p.Free {
		return filapi.TooSmall(p.Bytes, p.Free)
	}
	r.t.TotalFiles, r.t.TotalBytes = p.Files, p.Bytes
	r.t.Step = "copying"
	if p.Instant {
		r.t.TotalFiles = int64(len(in.Paths))
	}
	r.t.tell(true)
	for i, src := range in.Paths {
		err := r.top(src, to)
		if err == nil {
			r.out.Items++
			if p.Instant {
				r.t.Files++
				r.t.tell(false)
			}
			continue
		}
		if fatalFor(err) {
			// The rest can be continued.
			r.out.Rest = append(r.out.Rest, in.Paths[i:]...)
			r.out.Part = in.Part
			r.out.Stopped = errors.Is(err, context.Canceled)
			if !r.out.Stopped {
				r.out.Error = fault.From(safefs.Fault(err, src.Base()))
			}
			break
		}
		r.left(src, err)
	}
	_ = to.SyncDisk()
	r.out.Files, r.out.Bytes = r.t.Files, r.t.Bytes
	if len(r.out.Undo) > maxSteps {
		r.out.Undo = nil
	}
	slices.Reverse(r.out.Undo)
	if c.Err() != nil {
		return c.Err()
	}
	return st.Send(filapi.Message{Transfer: r.out})
}

func newTransfer() *filapi.TransferOut {
	return &filapi.TransferOut{Skipped: []Name{}, Left: []filapi.Left{}, New: []Name{}}
}

func fatalFor(err error) bool {
	return safefs.Full(err) || errors.Is(err, unix.EROFS) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (r *run) left(p Name, err error) {
	if r.out.LeftCount++; len(r.out.Left) < maxLeft {
		r.out.Left = append(r.out.Left, left(p, err))
	}
}

// step remembers how to take something back. The list is turned around at the
// end, because the last change is taken back first.
func (r *run) step(s filapi.Step) { r.out.Undo = append(r.out.Undo, s) }

// top handles one chosen item.
func (r *run) top(src Name, to *safefs.Dir) error {
	d, n, err := safefs.Locate(src)
	if err != nil {
		return err
	}
	defer d.Close()
	if r.in.Move {
		if err := r.s.guard().Check(d, n); err != nil {
			return err
		}
	}
	policy := r.in.Conflict
	ds, err1 := d.Stat()
	ts, err2 := to.Stat()
	if err1 == nil && err2 == nil && ds.Same(ts) {
		if r.in.Move {
			r.out.Skipped = append(r.out.Skipped, src)
			return nil
		}
		policy = filapi.KeepBoth
	}
	return r.one(d, n, src, to, n, r.in.To, policy)
}

// one puts n of d as tn into to. src and at are the paths people know.
func (r *run) one(d *safefs.Dir, n, src Name, to *safefs.Dir, tn, at Name, policy string) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	st, err := d.Lstat(n)
	if err != nil {
		return err
	}
	there, err := to.Lstat(tn)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	aside := false
	if err == nil && r.in.Resume && !r.in.Move && st.Kind == safefs.File && there.Kind == st.Kind && there.Size == st.Size && there.Modified.Equal(st.Modified) {
		return nil // copied by the attempt that is continued
	}
	if err == nil {
		if policy == filapi.Merge {
			if st.Kind == safefs.Folder && there.Kind == safefs.Folder {
				return r.merge(d, n, src, to, tn, at)
			}
			policy = string(r.in.Inside)
		}
		switch policy {
		case filapi.KeepBoth:
			if tn, err = to.FreeName(tn); err != nil {
				return err
			}
		case filapi.Replace:
			if there.Same(st) {
				r.out.Skipped = append(r.out.Skipped, src)
				return nil
			}
			if err := r.s.guard().Check(to, tn); err != nil {
				return err
			}
			aside = true
		case filapi.Skip:
			r.out.Skipped = append(r.out.Skipped, src)
			return nil
		default:
			return fs.ErrExist
		}
	}
	put := func(from *safefs.Dir, fn Name) error {
		var e filapi.TrashEntry
		if aside {
			if e, err = r.s.putAway(to, tn); err != nil {
				return err
			}
		}
		if err := from.Rename(fn, to, tn); err != nil {
			if aside { // the old one gets its place back
				_, _ = r.s.restoreOne(e)
			}
			return err
		}
		if aside {
			if !slices.Contains(r.out.Roots, e.Root) {
				r.out.Roots = append(r.out.Roots, e.Root)
			}
			r.step(filapi.Step{Do: "restore", Trash: e.ID, Root: e.Root})
		}
		return nil
	}
	new := at.Join(tn)
	if r.in.Move {
		err := put(d, n)
		if err == nil {
			r.did(to, tn, new, src)
			return nil
		}
		if !errors.Is(err, unix.EXDEV) {
			return err
		}
	}
	keep, start, err := r.copy(d, n, src, to)
	if err != nil {
		return err
	}
	part := partName(r.in.Part, src)
	if _, err := to.Lstat(part); errors.Is(err, fs.ErrNotExist) {
		return nil // nothing could be copied; the reason was reported
	}
	if err := put(to, part); err != nil {
		return err
	}
	if !r.in.Move {
		r.did(to, tn, new, "")
		return nil
	}
	// The original goes only when the copy lies safely on the other disk.
	if err := to.SyncDisk(); err != nil {
		return err
	}
	r.did(to, tn, new, src)
	r.t.Step = "deleting"
	r.t.tell(true)
	rm := safefs.Remover{Ctx: context.WithoutCancel(r.ctx)}
	rm.Keep = func(i safefs.Info) error {
		if err, ok := keep[i.Ident()]; ok {
			return err
		}
		if i.Kind != safefs.Folder && !i.Changed.Before(start) && !rm.Linked(i) {
			return safefs.ErrChanged // newer than the copy
		}
		return nil
	}
	rm.Kept = func(rel Name, err error) {
		if !errors.Is(err, errReported) {
			r.left(src+rel[len(n):], err)
		}
	}
	_ = rm.Remove(d, n)
	r.t.Step = "copying"
	return nil
}

var errReported = errors.New("reported before")

func (r *run) did(to *safefs.Dir, tn, new, old Name) {
	r.out.New = append(r.out.New, new)
	st, err := to.Lstat(tn)
	if err != nil {
		return
	}
	it := filapi.Item{Path: new, Ident: st.Ident()}
	if old != "" {
		r.step(filapi.Step{Do: "move", Item: it, To: old})
	} else {
		r.step(filapi.Step{Do: "trash", Item: it})
	}
}

// copy makes a complete copy under a hidden name. It returns which originals
// must stay when this is a move, and when the copy began.
func (r *run) copy(d *safefs.Dir, n, src Name, to *safefs.Dir) (keep map[string]error, start time.Time, err error) {
	keep = map[string]error{}
	start = time.Now()
	if r.in.Move {
		// The clock of file times moves in steps of up to 10 ms. After this
		// pause, every change during the copy has a later time than start.
		time.Sleep(20 * time.Millisecond)
	}
	part := partName(r.in.Part, src)
	c := safefs.Copier{Ctx: r.ctx, Verify: r.in.Verify, Resume: r.in.Resume,
		Bytes: func(n int64) { r.t.Bytes += n; r.t.tell(false) },
		Done:  func(rel Name) { r.t.Files++; r.t.Now = src + rel[len(n):]; r.t.tell(false) },
		Left: func(rel Name, i safefs.Info, err error) {
			keep[i.Ident()] = errReported
			r.left(src+rel[len(n):], err)
		}}
	if !r.in.Resume {
		if _, err := to.Lstat(part); err == nil {
			return nil, start, fs.ErrExist
		}
	}
	return keep, start, c.Copy(d, n, to, part)
}

// merge puts the content of one folder into another one.
func (r *run) merge(d *safefs.Dir, n, src Name, to *safefs.Dir, tn, at Name) error {
	from, err := d.Sub(n, true)
	if err != nil {
		return err
	}
	defer from.Close()
	into, err := to.Sub(tn, false)
	if err != nil {
		return err
	}
	defer into.Close()
	var names []Name // the folder changes while it is emptied
	if err := from.Each(func(e safefs.Entry) error { names = append(names, e.Name); return nil }); err != nil {
		return err
	}
	for _, c := range names {
		if err := r.one(from, c, src.Join(c), into, c, at.Join(tn), filapi.Merge); err != nil {
			if fatalFor(err) {
				return err
			}
			r.left(src.Join(c), err)
		}
	}
	if r.in.Move {
		_ = d.Rmdir(n) // stays if something was left in it
	}
	return nil
}

// transferDrop removes the unfinished copies of an attempt.
func (s *Service) transferDrop(c *ops.Call, in filapi.TransferIn) (*filapi.DeletedOut, error) {
	if err := checkTransfer(&in); err != nil {
		return nil, err
	}
	out := newDeleted()
	if in.Part == "" {
		return nil, fault.Invalid("part", "This is not an earlier copy.")
	}
	var drop func(to *safefs.Dir, src Name)
	seen := 0
	drop = func(to *safefs.Dir, src Name) {
		part := partName(in.Part, src)
		if _, err := to.Lstat(part); err == nil {
			s.erase(c, to, part, src, out, nil)
			return
		}
		// In merged folders the unfinished part lies deeper.
		if seen++; in.Conflict != filapi.Merge || seen > 100_000 {
			return
		}
		sub, err := to.Sub(src.Base(), true)
		if err != nil {
			return
		}
		defer sub.Close()
		if d, err := safefs.Open(src); err == nil {
			_ = d.Each(func(e safefs.Entry) error { drop(sub, src.Join(e.Name)); return c.Err() })
			d.Close()
		}
	}
	to, err := safefs.Open(in.To)
	if err != nil {
		return out, safefs.Fault(err, in.To.Base())
	}
	defer to.Close()
	for _, p := range in.Paths {
		drop(to, p)
	}
	return out, nil
}

// moveOne is the way back of a move, also between two disks.
func (s *Service) moveOne(ctx context.Context, d *safefs.Dir, n Name, to *safefs.Dir, tn Name) error {
	err := d.Rename(n, to, tn)
	if !errors.Is(err, unix.EXDEV) {
		return err
	}
	at, err := to.Path()
	if err != nil {
		return err
	}
	from, err := d.Path()
	if err != nil {
		return err
	}
	r := &run{s: s, ctx: ctx, in: filapi.TransferIn{Move: true, Part: newID()}, out: newTransfer(), t: &teller{}}
	if err := r.one(d, n, from.Join(n), to, tn, at, filapi.Ask); err != nil {
		return err
	}
	if len(r.out.Left) > 0 {
		return fault.New(409, r.out.Left[0].Code, r.out.Left[0].Reason, "")
	}
	return nil
}

func (s *Service) restoreOne(e filapi.TrashEntry) (Name, error) {
	t, _, err := s.openTrash(e.Root, false)
	if err != nil {
		return "", err
	}
	defer t.Close()
	d, n, err := safefs.Locate(e.Path)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := t.back(e.ID, d, n); err != nil {
		return "", err
	}
	t.forget(e.ID)
	return e.Path, nil
}
