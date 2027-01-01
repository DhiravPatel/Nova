package fil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

var errLimit = errors.New("the limit for the size is reached")

// opening unpacks one archive into a hidden folder, which gets its real name
// at the end. Until then nobody works with half of it.
type opening struct {
	in   filapi.ExtractIn
	ctx  context.Context
	root *safefs.Dir
	// The target folder is shared with a group, or hands its group on.
	group, hands bool
	gid          int
	out          *filapi.ExtractOut
	t            *teller
	most         int64
	buf          []byte

	dir  *safefs.Dir // the folder that was used last
	at   Name
	late []later // links
	tops map[Name]bool
}

type later struct {
	name, target Name
	hard         bool
}

func (x *opening) left(p Name, code, why string) {
	if x.out.LeftCount++; len(x.out.Left) < maxLeft {
		x.out.Left = append(x.out.Left, filapi.Left{Path: p, Code: code, Reason: why})
	}
}

func (x *opening) outside(raw string) {
	if x.out.OutsideCount++; len(x.out.Outside) < maxLeft {
		x.out.Outside = append(x.out.Outside, Name(raw))
	}
}

// parent opens the folder for a name and makes what is missing. There are no
// links in the hidden folder yet, and none is followed.
func (x *opening) parent(n Name) (*safefs.Dir, Name, error) {
	up := n.Parent()
	if x.dir == nil || x.at != up {
		if x.dir != nil {
			x.dir.Close()
			x.dir = nil
		}
		d, err := x.root.Walk(up, func(p *safefs.Dir, n Name) error { return x.mkdir(p, n, nil) })
		if err != nil {
			return nil, "", err
		}
		x.dir, x.at = d, up
	}
	return x.dir, n.Base(), nil
}

// mkdir makes a folder, or gives one that exists the rights of the archive.
func (x *opening) mkdir(d *safefs.Dir, n Name, e *entry) error {
	if err := d.Mkdir(n, 0o700); err != nil && (e == nil || !errors.Is(err, fs.ErrExist)) {
		return err
	}
	sub, err := d.Sub(n, true)
	if err != nil {
		return err
	}
	defer sub.Close()
	_ = unix.Fchown(sub.FD(), -1, x.gid) // works only for own groups
	return unix.Fchmod(sub.FD(), x.rights(e, true))
}

// rights drops what is dangerous: the right to act as the owner, and writing
// for everybody. A group may write only where it may in the target folder.
func (x *opening) rights(e *entry, folder bool) uint32 {
	m := uint32(0o644)
	if folder {
		m = 0o755
	}
	if e != nil && e.known {
		m = uint32(e.mode.Perm())
	}
	m &^= 0o002
	if x.group {
		m |= m & 0o600 >> 3 & 0o020
	} else {
		m &^= 0o020
	}
	if !folder {
		return m | 0o600
	}
	if x.hands {
		m |= 0o2000
	}
	return m | 0o700
}

func (x *opening) wanted(n Name) bool {
	return len(x.in.Only) == 0 || slices.ContainsFunc(x.in.Only, func(o Name) bool { return n == o || strings.HasPrefix(string(n), string(o)+"/") })
}

func (x *opening) entry(e *entry) error {
	if e.unsafe() {
		if len(x.in.Only) == 0 {
			x.outside(e.raw)
		}
		return nil
	}
	if !x.wanted(e.name) {
		return nil
	}
	for part := range strings.SplitSeq(string(e.name), "/") {
		if own(Name(part)) || len(part) > safefs.MaxName {
			x.left(e.name, "INVALID", "This name cannot be used here.")
			return nil
		}
	}
	x.t.Now = e.name
	x.t.tell(false)
	if e.kind == safefs.Device {
		x.left(e.name, "FIL-SPECIAL", "This is not an ordinary file but a device or a connection between programs. It was skipped.")
		return nil
	}
	if e.hard {
		t := plainName(e.link)
		if t.CheckRelative() != nil {
			x.outside(e.raw)
			return nil
		}
		x.late = append(x.late, later{e.name, t, true})
		return nil
	}
	if e.kind == safefs.Link {
		to := e.link
		if to == "" {
			r, done, err := e.open(x.in.Password)
			if err != nil {
				return x.trouble(e, err)
			}
			b, err := io.ReadAll(io.LimitReader(r, 5000))
			done()
			if err != nil {
				return x.trouble(e, err)
			}
			to = string(b)
		}
		if leadsOut(e.name, to) {
			x.outside(e.raw)
			return nil
		}
		x.late = append(x.late, later{e.name, Name(to), false})
		return nil
	}
	d, n, err := x.parent(e.name)
	if err != nil {
		return x.trouble(e, err)
	}
	if e.kind == safefs.Folder {
		if st, err := d.Lstat(n); err == nil && st.Kind != safefs.Folder {
			x.left(e.name, "FIL-NAME-TAKEN", "The archive holds a file and a folder of this name.")
			return nil
		}
		if err := x.mkdir(d, n, e); err != nil {
			return x.trouble(e, err)
		}
		x.top(e.name)
		return nil
	}
	if st, err := d.Lstat(n); err == nil {
		if st.Kind == safefs.Folder {
			x.left(e.name, "FIL-NAME-TAKEN", "The archive holds a file and a folder of this name.")
			return nil
		}
		// An archive that was added to holds newer versions further behind.
		if err := d.Unlink(n); err != nil {
			return x.trouble(e, err)
		}
		x.out.Files--
	}
	return x.file(e, d, n)
}

func (x *opening) file(e *entry, d *safefs.Dir, n Name) error {
	r, done, err := e.open(x.in.Password)
	if err != nil {
		return x.trouble(e, err)
	}
	defer done()
	f, err := d.Create(n, 0o600)
	if err != nil {
		return x.trouble(e, err)
	}
	defer f.Close()
	var size int64
	for {
		if err = x.ctx.Err(); err != nil {
			break
		}
		var k int
		k, err = r.Read(x.buf)
		if k > 0 {
			if x.out.Bytes+size+int64(k) > x.most {
				err = errLimit
				break
			}
			if e.size >= 0 && size+int64(k) > e.size {
				err = errDamaged // more than the list of contents says
				break
			}
			if _, werr := f.Write(x.buf[:k]); werr != nil {
				err = werr
				break
			}
			size += int64(k)
			x.t.Bytes += int64(k)
			x.t.tell(false)
		}
		if err != nil {
			break
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
		if e.size >= 0 && size < e.size {
			err = errDamaged
		}
	}
	if err == nil {
		_ = unix.Fchown(int(f.Fd()), -1, x.gid) // works only for own groups
		err = unix.Fchmod(int(f.Fd()), x.rights(e, false))
	}
	if err != nil {
		_ = d.Unlink(n)
		return x.trouble(e, err)
	}
	if !e.mod.IsZero() && e.mod.Year() >= 1980 && e.mod.Before(time.Now()) {
		_ = unix.Futimes(int(f.Fd()), []unix.Timeval{unix.NsecToTimeval(e.mod.UnixNano()), unix.NsecToTimeval(e.mod.UnixNano())})
	}
	x.top(e.name)
	x.out.Files++
	x.out.Bytes += size
	x.t.Files++
	return nil
}

func (x *opening) top(n Name) {
	first, _, _ := strings.Cut(string(n), "/")
	x.tops[Name(first)] = true
}

// trouble decides whether the work goes on without an entry.
func (x *opening) trouble(e *entry, err error) error {
	switch {
	case x.ctx.Err() != nil, errors.Is(err, errLimit), safefs.Full(err), errors.Is(err, unix.EROFS), errors.Is(err, unix.EIO):
		return err
	case errors.Is(err, errPassword):
		return err
	case errors.Is(err, errMethod):
		x.left(e.name, "FIL-UNKNOWN-PACKING", "This file is packed in a way that is not known here.")
	case errors.Is(err, fs.ErrPermission), errors.Is(err, fs.ErrExist), errors.Is(err, unix.ENAMETOOLONG), errors.Is(err, unix.EILSEQ), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		l := left(e.name, err)
		x.left(l.Path, l.Code, l.Reason)
	default:
		x.out.Damaged = true
		x.left(e.name, "FIL-DAMAGED-ARCHIVE", "This file is damaged in the archive.")
	}
	return nil
}

// links come last, so that no entry can go through one.
func (x *opening) links() error {
	for _, hard := range []bool{true, false} {
		for _, l := range x.late {
			if l.hard != hard {
				continue
			}
			if err := x.ctx.Err(); err != nil {
				return err
			}
			err := func() error {
				d, n, err := x.parent(l.name)
				if err != nil {
					return err
				}
				if !l.hard {
					return d.Symlink(l.target, n)
				}
				from, err := x.root.Walk(l.target.Parent(), nil)
				if err != nil {
					return err
				}
				defer from.Close()
				st, err := from.Lstat(l.target.Base())
				if err != nil {
					return err
				}
				if st.Kind != safefs.File {
					return fs.ErrNotExist
				}
				return d.HardLink(from, l.target.Base(), n)
			}()
			switch {
			case err == nil:
				x.top(l.name)
				x.out.Files++
			case safefs.Full(err):
				return err
			case errors.Is(err, fs.ErrNotExist) && l.hard:
				x.left(l.name, "FIL-GONE", "This is a second name of a file that was not unpacked.")
			default:
				v := left(l.name, err)
				x.left(v.Path, v.Code, v.Reason)
			}
		}
	}
	return nil
}

func suspicious(l *filapi.ArchiveLook) error {
	f := fault.Spec("FIL-12-E1").WithStatus(409).With("bytes", l.Bytes).With("files", l.Files).With("packed", l.Packed)
	f.Message = fmt.Sprintf("This archive would unpack to %s. It may be made to fill disks.", filapi.Size(l.Bytes))
	if l.Files > suspectFiles {
		f.Message = fmt.Sprintf("This archive would unpack to %d files and %s. It may be made to fill disks.", l.Files, filapi.Size(l.Bytes))
	}
	return f
}

func (s *Service) extract(c *ops.Call, in filapi.ExtractIn, st *rpc.Stream) error {
	if err := in.To.CheckPath(); err != nil {
		return err
	}
	if in.Limit < 0 || len(in.Only) > maxPaths || len(in.Password) > 1000 {
		return fault.Invalid("limit", "Choose a size in bytes.")
	}
	for i, n := range in.Only {
		if in.Only[i] = Name(strings.TrimRight(string(n), "/")); in.Only[i].CheckRelative() != nil {
			return fault.Invalid("only", "These entries are not in the archive.")
		}
	}
	a, err := openArchive(in.Path, in.Encoding)
	if err != nil {
		return err
	}
	defer a.close()
	ctx, cancel := stoppable(c, st)
	defer cancel()
	t := &teller{st: st}
	t.Step = "reading"
	t.tell(true)
	look, err := s.lookInto(ctx, a)
	if err != nil {
		return err
	}
	switch {
	case look.Files+look.Folders == 0 && look.Damaged:
		return damagedFault(in.Path.Base(), nil)
	case look.Suspicious && in.Limit == 0:
		return suspicious(look)
	case look.Password && in.Password == "":
		return fault.Spec("FIL-12-E2").WithStatus(409)
	}
	to, err := s.openListed(in.To)
	if err != nil {
		return err
	}
	defer to.Close()
	sp, err := disks.Of(to.FD())
	if err != nil {
		return safefs.Fault(err, in.To.Base())
	}
	// Something is left for everybody else on this disk.
	room := sp.Free - min(sp.Total/100, 1<<30)
	if in.Limit == 0 && len(in.Only) == 0 && look.Bytes > room {
		return filapi.TooSmall(look.Bytes, max(0, room))
	}
	if in.Limit > 0 {
		room = min(room, in.Limit)
	}
	tmp := safefs.TempName()
	if err := to.NewFolder(tmp); err != nil {
		return safefs.Fault(err, in.To.Base())
	}
	root, err := to.Sub(tmp, true)
	if err != nil {
		return safefs.Fault(err, in.To.Base())
	}
	defer root.Close()
	// Nobody else can put a link into the folder while it is filled.
	usual, err := root.Stat()
	if err == nil {
		err = unix.Fchmod(root.FD(), 0o700)
	}
	if err != nil {
		_ = to.Rmdir(tmp)
		return safefs.Fault(err, in.To.Base())
	}
	out := &filapi.ExtractOut{New: []Name{}, Outside: []Name{}, Left: []filapi.Left{}, Target: in.To}
	x := &opening{in: in, ctx: ctx, root: root, out: out, t: t, most: room, buf: make([]byte, 128<<10), tops: map[Name]bool{}}
	if i, err := to.Stat(); err == nil {
		x.group, x.hands, x.gid = i.Mode&0o020 != 0, i.Mode&0o2000 != 0, int(i.GID)
	}
	t.Step, t.TotalFiles, t.TotalBytes = "extracting", look.Files, look.Bytes
	// What is unfinished goes in every case where it does not get its name.
	placed := false
	defer func() {
		if x.dir != nil {
			x.dir.Close()
		}
		if !placed {
			s.erase(context.WithoutCancel(c), to, tmp, in.To.Join(tmp), newDeleted(), nil)
		}
	}()
	err = quietly(func() error {
		err := a.each(ctx, x.entry)
		if err == nil || errors.Is(err, errDamaged) {
			if err != nil {
				out.Damaged = true
			}
			err = x.links()
		}
		return err
	})
	switch {
	case err == nil:
	case ctx.Err() != nil:
		if c.Err() != nil {
			return c.Err()
		}
		out.Stopped = true
		out.Files, out.Bytes = 0, 0
		return st.Send(filapi.ArchiveMessage{Extract: out}) // nothing stays
	case errors.Is(err, errPassword):
		f := fault.Spec("FIL-12-E2").WithStatus(409)
		if in.Password != "" {
			f.Message = "This password does not fit the archive."
			f = f.With("wrong", true)
		}
		return f
	case errors.Is(err, errLimit):
		out.Limited = true
	case safefs.Full(err):
		return filapi.TooSmall(look.Bytes, sp.Free)
	default:
		return safefs.Fault(err, in.Path.Base())
	}
	if len(x.tops) == 0 {
		switch {
		case out.OutsideCount > 0:
			f := fault.Spec("FIL-12-E3").WithStatus(422)
			return f.With("outside", out.Outside).With("count", out.OutsideCount)
		case len(in.Only) > 0 && out.LeftCount == 0:
			return fault.New(404, "FIL-GONE", "These entries are not in the archive any more.", "Look into the archive again.")
		case out.LeftCount > 0:
			return damagedFault(in.Path.Base(), nil).(*fault.Fault).With("left", out.Left) //nolint:errorlint,forcetypeassert // made one line above
		}
	}
	if err := s.settle(x, to, root, tmp, look.Folder, usual.Mode); err != nil {
		return err
	}
	placed = true
	_ = to.SyncDisk()
	slices.Reverse(out.Undo)
	return st.Send(filapi.ArchiveMessage{Extract: out})
}

// settle gives the finished items their real names.
func (s *Service) settle(x *opening, to, root *safefs.Dir, tmp, folder Name, usual uint32) error {
	in, out := x.in, x.out
	put := func(from *safefs.Dir, n, as Name) error {
		for range 20 {
			err := from.Rename(n, to, as)
			if errors.Is(err, fs.ErrExist) {
				if as, err = to.FreeName(as); err == nil {
					continue
				}
			}
			if err != nil {
				return safefs.Fault(err, as)
			}
			p := in.To.Join(as)
			out.New = append(out.New, p)
			if st, err := to.Lstat(as); err == nil {
				out.Undo = append(out.Undo, filapi.Step{Do: "trash", Item: filapi.Item{Path: p, Ident: st.Ident()}})
			}
			return nil
		}
		return safefs.Fault(fs.ErrExist, as)
	}
	if !in.Here && len(in.Only) == 0 {
		// An archive of one folder becomes this folder, not a folder in one.
		if len(x.tops) == 1 {
			for top := range x.tops {
				if st, err := root.Lstat(top); err == nil && st.Kind == safefs.Folder {
					if err := put(root, top, top); err != nil {
						return err
					}
					out.Target = out.New[0]
					return to.Rmdir(tmp)
				}
			}
		}
		if err := unix.Fchmod(root.FD(), usual); err != nil {
			return safefs.Fault(err, folder)
		}
		if err := put(to, tmp, folder); err != nil {
			return err
		}
		out.Target = out.New[0]
		return nil
	}
	if len(in.Only) > 0 {
		// Single entries arrive by their own names, without their folders.
		for _, o := range in.Only {
			d, err := root.Walk(Name(path.Dir(string(o))), nil)
			if err != nil {
				continue
			}
			if _, err = d.Lstat(o.Base()); err == nil {
				err = put(d, o.Base(), o.Base())
				d.Close()
				if err != nil {
					return err
				}
				continue
			}
			d.Close()
		}
		s.erase(context.WithoutCancel(x.ctx), to, tmp, in.To.Join(tmp), newDeleted(), nil)
		return nil
	}
	for _, top := range sorted(x.tops) {
		if err := put(root, top, top); err != nil {
			return err
		}
	}
	return to.Rmdir(tmp)
}

func sorted(m map[Name]bool) []Name {
	l := make([]Name, 0, len(m))
	for n := range m {
		l = append(l, n)
	}
	slices.SortFunc(l, CompareNames)
	return l
}
