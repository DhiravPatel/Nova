package dep

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// view is a release as one environment sees it.
type view struct {
	name string // of the folder
	dir  string // complete path
	note note
}

// see opens a release for an environment and makes its kept folders ready. The
// first environment uses the stored folder itself. If a release with kept
// folders runs in a further one, that gets a second view with hard links: the
// same bytes, but other links to what is kept. The caller holds the lock of
// the release.
func (m *Module) see(ctx context.Context, in release.UnitIn) (view, error) {
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return view{}, gone()
	}
	if err != nil {
		return view{}, err
	}
	defer d.Close()
	n, err := m.note(d, in.Release)
	if err != nil {
		return view{}, gone()
	}
	if st, err := d.Lstat(safefs.Name(in.Release)); err != nil || st.Kind != safefs.Folder {
		return view{}, gone()
	}
	v := view{name: in.Release, note: n}
	if len(n.Kept) > 0 {
		switch n.Env {
		case in.Env:
		case "":
			n.Env = in.Env
			if err := m.setNote(d, n); err != nil {
				return v, safefs.Fault(err, "")
			}
			v.note = n
		default:
			v.name = in.Release + "-" + envCode(in.Env)
			if _, err := d.Lstat(safefs.Name(v.name)); errors.Is(err, fs.ErrNotExist) {
				err = m.twin(ctx, d, n, v.name)
				if err != nil {
					return v, words(err, "")
				}
			} else if err != nil {
				return v, safefs.Fault(err, "")
			}
		}
		if err := m.lead(ctx, d, v, in.Env); err != nil {
			return v, words(err, "")
		}
	}
	p, err := d.Path()
	v.dir = filepath.Join(string(p), v.name)
	return v, err
}

// twin makes a second view of a release.
func (m *Module) twin(ctx context.Context, d *safefs.Dir, n note, name string) error {
	from, err := d.Sub(safefs.Name(n.Release), false)
	if err != nil {
		return err
	}
	defer from.Close()
	tmp := safefs.TempName()
	if err := d.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	defer func() { _ = drop(context.WithoutCancel(ctx), d, tmp) }()
	to, err := d.Sub(tmp, false)
	if err != nil {
		return err
	}
	defer to.Close()
	err = walk(ctx, from, func(d *safefs.Dir, x, rel safefs.Name, st safefs.Info) (bool, error) {
		if n.foreign(rel) {
			return false, nil
		}
		p, last, err := at(to, rel, false)
		if err != nil {
			return false, err
		}
		defer p.Close()
		switch st.Kind {
		case safefs.Folder:
			return true, p.Mkdir(last, 0o755)
		case safefs.Link:
			t, err := d.Readlink(x)
			if err != nil {
				return false, err
			}
			if slices.Contains(n.Kept, string(rel)) {
				t = leadTo(name, string(rel))
			}
			return false, p.Symlink(t, last)
		}
		return false, p.HardLink(d, x, last)
	})
	if err != nil {
		return err
	}
	if err := seal(ctx, to, nil); err != nil {
		return err
	}
	if err := d.Rename(tmp, d, safefs.Name(name)); err != nil {
		return err
	}
	return d.Chmod(safefs.Name(name), topMode(n.Style))
}

// lead makes the kept folders of an environment and the link to them.
func (m *Module) lead(ctx context.Context, d *safefs.Dir, v view, env string) error {
	kept, err := child(d, safefs.Name("kept/"+env), 0o700)
	if err != nil {
		return err
	}
	defer kept.Close()
	top, err := d.Sub(safefs.Name(v.name), false)
	if err != nil {
		return err
	}
	defer top.Close()
	for _, k := range v.note.Kept {
		if err := m.fill(ctx, top, kept, k); err != nil {
			return err
		}
	}
	links, err := child(d, leads, 0o700)
	if err != nil {
		return err
	}
	defer links.Close()
	want := safefs.Name("../kept/" + env)
	if t, err := links.Readlink(safefs.Name(v.name)); err == nil && t == want {
		return nil
	}
	tmp := safefs.TempName()
	if err := links.Symlink(want, tmp); err != nil {
		return err
	}
	return links.Replace(tmp, links, safefs.Name(v.name))
}

// fill makes one kept folder if the environment does not have it yet, with
// what the release has brought for it.
func (m *Module) fill(ctx context.Context, top, kept *safefs.Dir, k string) error {
	d, n, err := at(kept, safefs.Name(k), true)
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := d.Lstat(n); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s, x, err := at(top, seeds+"/"+safefs.Name(k), false)
	if err == nil {
		defer s.Close()
		_, err = s.Lstat(x)
	}
	if errors.Is(err, fs.ErrNotExist) {
		if isDatabase(k) {
			return nil // the program makes the file through the link
		}
		return d.Mkdir(n, 0o755)
	}
	if err != nil {
		return err
	}
	tmp := safefs.TempName()
	var left error
	c := safefs.Copier{Ctx: ctx, Left: func(_ safefs.Name, _ safefs.Info, err error) { left = errors.Join(left, err) }}
	defer func() { _ = drop(context.WithoutCancel(ctx), d, tmp) }()
	if err := errors.Join(c.Copy(s, x, d, tmp), left); err != nil {
		return err
	}
	st, err := d.Lstat(tmp)
	if err != nil {
		return err
	}
	if st.Kind == safefs.Folder {
		if err := d.Chmod(tmp, 0o755); err != nil {
			return err
		}
		t, err := d.Sub(tmp, true)
		if err != nil {
			return err
		}
		err = walk(ctx, t, func(d *safefs.Dir, n, _ safefs.Name, st safefs.Info) (bool, error) {
			if st.Kind == safefs.Link {
				return false, nil
			}
			return true, d.Chmod(n, st.Mode|0o200)
		})
		t.Close()
		if err != nil {
			return err
		}
	} else if err := d.Chmod(tmp, st.Mode|0o200); err != nil {
		return err
	}
	return d.Rename(tmp, d, n)
}

// isDatabase: a single file that a small database writes, instead of a folder.
func isDatabase(k string) bool {
	l := strings.ToLower(filepath.Ext(k))
	return l == ".db" || l == ".sqlite" || l == ".sqlite3" || l == ".db3"
}

func changed() error {
	return fault.New(409, "DEP-CHANGED", "The files of this release are not the ones that were stored.", "Build it again from its commit. Look at who has changed them.")
}

// prove compares the files of a view with the digest that Core has kept. After
// a proof this worker trusts them for an hour: only its own account could
// change them.
func (m *Module) prove(ctx context.Context, v view, want string) error {
	other := changed()
	if want == "" || v.note.Digest != want {
		return other
	}
	m.mu.Lock()
	t, ok := m.proved[v.dir+want]
	m.mu.Unlock()
	if ok && m.Now().Sub(t) < time.Hour {
		return nil
	}
	d, err := safefs.Open(safefs.Name(v.dir))
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer d.Close()
	for _, k := range v.note.Kept {
		x, n, err := at(d, safefs.Name(k), false)
		if err != nil {
			return other
		}
		t, err := x.Readlink(n)
		x.Close()
		if err != nil || t != leadTo(v.name, k) {
			return other
		}
	}
	got, err := digest(ctx, d, v.note.Kept, v.note.foreign)
	if err != nil {
		return words(err, "")
	}
	if got != want {
		return other
	}
	m.mu.Lock()
	if m.proved == nil {
		m.proved = map[string]time.Time{}
	}
	m.proved[v.dir+want] = m.Now()
	m.mu.Unlock()
	return nil
}
