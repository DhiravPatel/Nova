package bkp

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const maxDepth = 1000 // so many folders are open at the same time

// walker visits a folder in the order of Before. It keeps only the names of the
// folders on the way down in memory.
type walker struct {
	ctx  context.Context
	all  bool
	skip map[Name]bool
	home Name
	desk safefs.Info // NOVA's own folder for work, never copied
	// see is told about every entry of the copy, left about everything else.
	see  func(Entry) error
	left func(Left)
}

func (in ScanIn) open(ctx context.Context) (*walker, *safefs.Dir, error) {
	w := &walker{ctx: ctx, all: in.All, skip: map[Name]bool{}, home: home()}
	for _, p := range in.Skip {
		if err := p.CheckRelative(); err != nil {
			return nil, nil, fault.Invalid("skip", "What is left out has to lie inside the folder.")
		}
		w.skip[p] = true
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return nil, nil, safefs.Fault(err, in.Dir.Base())
	}
	// Links on the way to it would spoil the comparisons of paths.
	if h, err := filepath.EvalSymlinks(string(w.home)); err == nil {
		w.home = Name(h)
	}
	if k, n, err := safefs.Locate(Name(desks())); err == nil {
		w.desk, _ = k.Lstat(n)
		k.Close()
	}
	return w, d, nil
}

func (w *walker) walk(d *safefs.Dir) error {
	at, err := d.Path()
	if err != nil {
		return safefs.Fault(err, "")
	}
	names, err := list(d)
	if err != nil && len(names) == 0 {
		return safefs.Fault(err, at.Base())
	}
	return w.folder(d, names, err, "", at, 0, at.Base() == ".git")
}

// list reads the names of a folder in their order. With an error it holds what
// could be read.
func list(d *safefs.Dir) ([]safefs.Entry, error) {
	var l []safefs.Entry
	err := d.Each(func(e safefs.Entry) error { l = append(l, e); return nil })
	slices.SortFunc(l, func(a, b safefs.Entry) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return l, err
}

func (w *walker) leave(p Name, why string, bytes int64, files int) {
	w.left(Left{Path: p, Why: why, Bytes: bytes, Files: files})
}

func (w *walker) folder(d *safefs.Dir, names []safefs.Entry, broken error, rel, abs Name, depth int, git bool) error {
	st, err := d.Stat()
	if err != nil {
		w.leave(rel, "denied", 0, 0)
		return nil //nolint:nilerr // told in the list of what is left out
	}
	if err := w.see(Entry{Path: rel, Kind: "folder", Mode: st.Mode & 0o777, MTime: st.Modified.UnixNano()}); err != nil {
		return err
	}
	if broken != nil {
		w.leave(rel, "denied", 0, 0)
	}
	sides := map[Name]bool{} // files that belong to a database
	for _, e := range names {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		n, p := e.Name, join(rel, e.Name)
		if len(p) >= safefs.MaxPath {
			w.leave(rel, "deep", 0, 1)
			continue
		}
		st, err := d.Lstat(n)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			w.leave(p, "denied", 0, 1)
			continue
		case w.skip[p] || unfinished(n) || (st.Kind == safefs.Folder && st.Same(w.desk)):
			why := "cache"
			if w.skip[p] {
				why = "chosen"
			}
			if err := w.measure(d, n, st, p, why); err != nil {
				return err
			}
			continue
		}
		en := Entry{Path: p, Kind: string(st.Kind), Mode: st.Mode & 0o777, MTime: st.Modified.UnixNano()}
		switch st.Kind {
		case safefs.Folder:
			if err := w.sub(d, names, st, n, rel, abs, depth, git); err != nil {
				return err
			}
			continue
		case safefs.Link:
			if en.Link, err = d.Readlink(n); err != nil {
				w.leave(p, "denied", 0, 1)
				continue
			}
			en.Version = version(st)
		case safefs.File:
			if sides[n] {
				continue
			}
			if !d.Access(n, 4) {
				w.leave(p, "denied", st.Size, 1)
				continue
			}
			en.Size, en.Version = st.Size, marked(st, time.Now())
			if isDatabase(d, n, st) {
				for _, s := range sideNames {
					sides[n+s] = true
				}
				en.Method, en.Version = "sqlite", databaseVersion(d, n, st, time.Now())
			}
		default:
			w.leave(p, "special", 0, 1)
			continue
		}
		if err := w.see(en); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) sub(d *safefs.Dir, beside []safefs.Entry, st safefs.Info, n, rel, abs Name, depth int, git bool) error {
	p := join(rel, n)
	if depth >= maxDepth {
		w.leave(p, "deep", 0, 0)
		return nil
	}
	sub, err := d.Sub(n, true)
	if err != nil {
		switch {
		case errors.Is(err, safefs.ErrOtherDisk):
			w.leave(p, "disk", 0, 0)
		case !errors.Is(err, fs.ErrNotExist):
			w.leave(p, "denied", 0, 0)
		}
		return nil
	}
	defer sub.Close()
	if !w.all && !git && n != ".git" {
		if why := w.again(d, sub, beside, n, abs); why != "" {
			return w.measure(d, n, st, p, why)
		}
	}
	names, err := list(sub)
	if err != nil && len(names) == 0 {
		w.leave(p, "denied", 0, 0)
		return nil
	}
	return w.folder(sub, names, err, p, abs.Join(n), depth+1, git || n == ".git")
}

// measure adds up what is left out.
func (w *walker) measure(d *safefs.Dir, n Name, st safefs.Info, p Name, why string) error {
	bytes, files, err := measure(w.ctx, d, n, st, 0)
	w.leave(p, why, bytes, files)
	return err
}

func measure(ctx context.Context, d *safefs.Dir, n Name, st safefs.Info, depth int) (bytes int64, files int, err error) {
	if st.Kind != safefs.Folder {
		if st.Kind == safefs.File {
			bytes = st.Size
		}
		return bytes, 1, nil
	}
	sub, err := d.Sub(n, true)
	if err != nil || depth > maxDepth {
		sub.Close()
		return 0, 0, nil //nolint:nilerr // only a sum of what can be seen
	}
	defer sub.Close()
	_ = sub.Each(func(e safefs.Entry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		i, err := sub.Lstat(e.Name)
		if err != nil {
			return nil //nolint:nilerr // it has just gone
		}
		b, f, err := measure(ctx, sub, e.Name, i, depth+1)
		bytes, files = bytes+b, files+f
		return err
	})
	return bytes, files, ctx.Err()
}

// lefts is a limited list, see ScanOut.
type lefts struct {
	list []Left
	rest map[string]*Left
	size int
}

const (
	mostLeft  = 2000
	mostBytes = 512 << 10 // of paths, so that a list fits into one frame
)

func (l *lefts) add(x Left) {
	if l.size += len(x.Path); len(l.list) < mostLeft && l.size < mostBytes {
		l.list = append(l.list, x)
		return
	}
	if l.rest == nil {
		l.rest = map[string]*Left{}
	}
	r := l.rest[x.Why]
	if r == nil {
		r = &Left{Why: x.Why}
		l.rest[x.Why] = r
	}
	r.Bytes, r.Files = r.Bytes+x.Bytes, r.Files+x.Files
}

func (l *lefts) all() []Left {
	out := append([]Left{}, l.list...)
	for _, r := range l.rest {
		out = append(out, *r)
	}
	slices.SortStableFunc(out[len(l.list):], func(a, b Left) int { return strings.Compare(a.Why, b.Why) })
	return out
}

func scan(c context.Context, in ScanIn, most time.Duration) (ScanOut, error) {
	out := ScanOut{Databases: []Name{}}
	ctx, cancel := context.WithTimeout(c, most)
	defer cancel()
	w, d, err := in.open(ctx)
	if err != nil {
		return out, err
	}
	defer d.Close()
	var l lefts
	size := 0
	w.left = l.add
	w.see = func(e Entry) error {
		if e.Kind != "folder" {
			out.Files++
			out.Bytes += e.Size
		}
		if e.Method != "" {
			if size += len(e.Path); len(out.Databases) < mostLeft && size < mostBytes {
				out.Databases = append(out.Databases, e.Path)
			}
		}
		return nil
	}
	err = w.walk(d)
	if errors.Is(err, context.DeadlineExceeded) && c.Err() == nil {
		out.Partial, err = true, nil
	}
	out.Left = l.all()
	return out, err
}
