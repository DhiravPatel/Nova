package bkp

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// writer collects everything in the stage, a hidden folder that only this
// account may enter. Nothing else lies there, so whatever the entries say,
// they meet only each other. place.go moves the result into its place.
type writer struct {
	in  WriteIn
	fil *fil.Service
	out WriteOut

	base  *safefs.Dir // the nearest folder that exists
	at    Name        // its real path
	rest  Name        // from there to the folder that is written into; it is missing
	name  Name        // the stage itself gets this name there; "" = its content goes there
	stage *safefs.Dir
	temp  Name
	begun bool

	folders map[Name]Entry
	files   map[Name]int64 // sizes of files; -1 for links
	dbs     map[Name]bool

	dir *safefs.Dir // the folder of the last entry
	rel Name
	cur *item

	placer
}

// item is the file whose content is on its way.
type item struct {
	e    Entry
	d    *safefs.Dir
	f    *os.File // nil if it has failed; the content is thrown away
	n    int64
	head []byte
}

func write(_ *ops.Call, in WriteIn, s *rpc.Stream, fs *fil.Service) error {
	w := &writer{in: in, fil: fs, folders: map[Name]Entry{}, files: map[Name]int64{}, dbs: map[Name]bool{}}
	w.out.Names, w.out.Failed = []Name{}, []Failed{}
	if err := w.check(); err != nil {
		return err
	}
	k, err := newDesk()
	if err != nil {
		return deskFault(err)
	}
	defer k.Close()
	defer w.close()
	for {
		var m WriteMsg
		data, err := message(s, &m)
		if err != nil {
			return err
		}
		switch {
		case data != nil:
			if w.cur == nil {
				return badStream()
			}
			err = w.data(data)
		case m.Entry != nil && w.cur == nil && !m.End && !m.Last:
			if !w.begun {
				if err := w.begin(k, m.Entry.Path == ""); err != nil {
					return err
				}
			}
			err = w.entry(*m.Entry)
		case m.End && w.cur != nil && m.Entry == nil && !m.Last:
			err = w.end()
		case m.Last && w.cur == nil && m.Entry == nil && !m.End:
			if w.begun {
				if err := w.commit(); err != nil {
					return err
				}
			}
			return s.Send(w.out)
		default:
			return badStream()
		}
		if err != nil {
			return err
		}
	}
}

func (w *writer) check() error {
	if err := w.in.To.CheckPath(); err != nil {
		return err
	}
	switch w.in.How {
	case "beside", "replace":
	case "exchange":
		if w.in.To == "/" {
			return exists(w.in.To)
		}
	case "new":
		if w.in.To == "/" {
			return exists(w.in.To)
		}
		if d, n, err := safefs.Locate(w.in.To); err == nil {
			_, err = d.Lstat(n)
			d.Close()
			if err == nil {
				return exists(w.in.To)
			}
		}
	default:
		return fault.Invalid("how", "Choose beside, replace, new or exchange.")
	}
	if l := w.in.Label; len(l) > 80 || strings.Contains(l, "/") || Name(l).Display() != l {
		return fault.Invalid("label", "This cannot be part of a name.")
	}
	return nil
}

func exists(n Name) error {
	return fault.New(409, "BKP-EXISTS", "There is already something called “"+n.Base().Display()+"”.", "Choose another folder or name.")
}

func (w *writer) fail(p Name, why string) {
	if w.out.FailedN++; len(w.out.Failed) < 100 {
		w.out.Failed = append(w.out.Failed, Failed{p, why})
	}
}

// begin finds the place and makes the stage on the same disk.
func (w *writer) begin(k *desk, whole bool) error {
	w.begun = true
	to := w.in.To
	d, err := safefs.Open(to)
	there := err == nil
	switch {
	case there && w.in.How == "new":
		d.Close()
		return exists(to)
	case w.in.How == "exchange" && !whole:
		d.Close()
		return badStream()
	case there && w.in.How != "exchange" && (!whole || w.in.How == "replace"):
		w.base = d
	case !there && !errors.Is(err, fs.ErrNotExist):
		return safefs.Fault(err, to.Base())
	default:
		// A new folder appears complete under its name.
		if d.Close(); to == "/" {
			return exists(to)
		}
		if whole || w.in.How == "new" {
			w.name = to.Base()
			to = to.Parent()
		}
		if w.base, w.rest, err = nearest(to); err != nil {
			return safefs.Fault(err, to.Base())
		}
	}
	if w.at, err = w.base.Path(); err != nil {
		return safefs.Fault(err, to.Base())
	}
	w.temp = safefs.TempName()
	if err := k.remember(w.at.Join(w.temp)); err != nil {
		return deskFault(err)
	}
	if err := w.base.Mkdir(w.temp, 0o700); err != nil {
		if safefs.Full(err) {
			return noSpace(0, free(w.base.FD()))
		}
		return safefs.Fault(err, w.at.Base())
	}
	w.stage, err = w.base.Sub(w.temp, false)
	return safefs.Fault(err, w.at.Base())
}

func nearest(p Name) (*safefs.Dir, Name, error) {
	at := p
	for {
		d, err := safefs.Open(at)
		if err == nil {
			return d, Name(strings.TrimPrefix(strings.TrimPrefix(string(p), string(at)), "/")), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || at == "/" {
			return nil, "", err
		}
		at = at.Parent()
	}
}

func (w *writer) close() {
	if w.cur != nil && w.cur.f != nil {
		w.cur.f.Close()
	}
	w.dir.Close()
	w.stage.Close()
	if w.base != nil {
		if w.temp != "" {
			remove(w.base, w.temp)
		}
		w.base.Close()
	}
	w.placer.close()
}

// folder opens a folder of the stage. It never leaves it: a link on the way is
// refused.
func (w *writer) folder(rel Name) (*safefs.Dir, error) {
	if w.dir != nil && w.rel == rel {
		return w.dir, nil
	}
	d, err := w.stage.Walk(rel, func(d *safefs.Dir, n Name) error { return d.Mkdir(n, 0o700) })
	if err != nil {
		return nil, err
	}
	w.dir.Close()
	w.dir, w.rel = d, rel
	return d, nil
}

func (w *writer) entry(e Entry) error {
	why := func() string {
		if e.Path == "" {
			if _, twice := w.folders[""]; twice || e.Kind != "folder" {
				return "path"
			}
			w.folders[""] = e
			return ""
		}
		if e.Path.CheckRelative() != nil {
			return "path"
		}
		d, err := w.folder(parent(e.Path))
		if err != nil {
			if safefs.Full(err) {
				return "full"
			}
			return word(err)
		}
		n := e.Path.Base()
		switch e.Kind {
		case "folder":
			if err = d.Mkdir(n, 0o700); errors.Is(err, fs.ErrExist) {
				// It may have been made for an entry inside.
				if i, e2 := d.Lstat(n); e2 == nil && i.Kind == safefs.Folder && w.folders[e.Path].Kind == "" {
					err = nil
				}
			}
			if err == nil {
				w.folders[e.Path] = e
			}
		case "link":
			if e.Link == "" || len(e.Link) >= safefs.MaxPath || strings.Contains(string(e.Link), "\x00") {
				return "link"
			}
			if err = d.Symlink(e.Link, n); err == nil {
				setTime(d.FD(), n, e.MTime)
				w.files[e.Path] = -1
			}
		case "file":
			if room := free(d.FD()); e.Size < 0 || room < e.Size+spare {
				return "full"
			}
			w.cur = &item{e: e, d: d}
			if w.cur.f, err = d.Create(n, 0o600); err == nil && e.Size > 1<<20 {
				err = safefs.Reserve(w.cur.f, e.Size)
			}
		default:
			return "kind"
		}
		switch {
		case err == nil:
			return ""
		case safefs.Full(err):
			return "full"
		case errors.Is(err, fs.ErrExist):
			return "duplicate"
		}
		return word(err)
	}()
	if why == "full" {
		return noSpace(e.Size, free(w.base.FD()))
	}
	if why != "" {
		w.fail(e.Path, why)
	}
	// The content of a file comes in any case.
	if e.Kind == "file" && w.cur == nil {
		w.cur = &item{e: e}
	}
	return nil
}

func (w *writer) data(b []byte) error {
	c := w.cur
	if c.n += int64(len(b)); c.f == nil || c.n > c.e.Size {
		return nil
	}
	if len(c.head) < len(magic) {
		c.head = append(c.head, b[:min(len(b), len(magic))]...)
	}
	if _, err := c.f.Write(b); err != nil {
		if safefs.Full(err) {
			return noSpace(c.e.Size, free(w.base.FD()))
		}
		c.f.Close()
		c.f = nil
		_ = c.d.Unlink(c.e.Path.Base())
		w.fail(c.e.Path, word(err))
	}
	return nil
}

func (w *writer) end() error {
	c := w.cur
	w.cur = nil
	if c.f == nil {
		return nil
	}
	n := c.e.Path.Base()
	err := unix.Fchmod(int(c.f.Fd()), c.e.Mode&0o777)
	if e := c.f.Close(); err == nil {
		err = e
	}
	switch {
	case safefs.Full(err):
		return noSpace(c.e.Size, free(w.base.FD()))
	case err != nil:
		w.fail(c.e.Path, word(err))
	case c.n != c.e.Size:
		w.fail(c.e.Path, "incomplete")
	default:
		setTime(c.d.FD(), n, c.e.MTime)
		w.files[c.e.Path] = c.n
		if c.e.Method == "sqlite" || strings.HasPrefix(string(c.head), magic) {
			w.dbs[c.e.Path] = true
		}
		return nil
	}
	_ = c.d.Unlink(n)
	return nil
}

func setTime(dir int, n Name, mtime int64) {
	t := unix.NsecToTimespec(mtime)
	_ = unix.UtimesNanoAt(dir, string(n), []unix.Timespec{t, t}, unix.AT_SYMLINK_NOFOLLOW)
}

// sorted returns the folders that were sent, in the order of Before.
func (w *writer) sorted() []Name {
	l := make([]Name, 0, len(w.folders))
	for p := range w.folders {
		l = append(l, p)
	}
	slices.SortFunc(l, order)
	return l
}

func order(a, b Name) int {
	switch {
	case a == b:
		return 0
	case Before(a, b):
		return -1
	}
	return 1
}
