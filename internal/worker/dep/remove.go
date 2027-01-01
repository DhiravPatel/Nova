package dep

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// runs reports whether anything of an application still runs that fits.
func (m *Module) runs(app string, fits func(release.UnitIn) bool) (env string, yes bool) {
	for _, n := range m.Units.List(app + "-") {
		if _, in, ok := ParseUnit(n); ok && fits(in) && m.Units.State(n).Running() {
			return in.Env, true
		}
	}
	return "", false
}

// Remove deletes the files of a release and what is known about its programs.
// The environment does not matter: the files are shared by all of them.
func (m *Module) Remove(ctx context.Context, in release.UnitIn) error {
	if id(in.App) != nil || id(in.Release) != nil {
		return fault.NotFound()
	}
	defer m.lock("release " + in.Release)()
	mine := func(x release.UnitIn) bool { return x.Release == in.Release }
	if env, yes := m.runs(in.App, mine); yes {
		return fault.New(409, "DEP-RUNS", "This release still runs in “"+env+"”.", "Stop it there first.").With("env", env)
	}
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	views, err := m.views(d, in.Release)
	if err != nil {
		return safefs.Fault(err, "")
	}
	for _, v := range views {
		if err := drop(ctx, d, v); err != nil {
			return safefs.Fault(err, "")
		}
		if l, err := d.Sub(leads, false); err == nil {
			_ = l.Unlink(v)
			l.Close()
		}
	}
	if s, err := d.Sub(notes, false); err == nil {
		_ = s.Unlink(safefs.Name(in.Release + ".json"))
		s.Close()
	}
	for _, n := range m.Units.List(in.App + "-") {
		if _, x, ok := ParseUnit(n); ok && mine(x) {
			err = errors.Join(err, m.Units.Forget(n))
		}
	}
	return err
}

// views names the folders of a release.
func (m *Module) views(d *safefs.Dir, rel string) ([]safefs.Name, error) {
	out := []safefs.Name{}
	err := d.Each(func(e safefs.Entry) error {
		if a, _, _ := strings.Cut(string(e.Name), "-"); a == rel && e.Kind == safefs.Folder {
			out = append(out, e.Name)
		}
		return nil
	})
	return out, err
}

type inode struct{ dev, ino uint64 }

// Usage counts the space of all releases. Files that several of them share
// are free only when the last one is gone.
func (m *Module) Usage(ctx context.Context, in release.AppIn) (release.Usage, error) {
	out := release.Usage{Releases: map[string]int64{}, Kept: map[string]int64{}, Free: -1}
	all := []string{in.App}
	if in.App == "" {
		all = m.apps()
	} else if err := id(in.App); err != nil {
		return out, err
	}
	for _, a := range all {
		if err := m.usage(ctx, a, &out); err != nil {
			return out, words(err, "")
		}
	}
	for p := m.Root; ; p = filepath.Dir(p) {
		var st unix.Statfs_t
		if unix.Statfs(p, &st) == nil {
			out.Free = int64(st.Bavail) * int64(st.Bsize)
			break
		}
		if p == "/" || p == "." {
			break
		}
	}
	return out, nil
}

func (m *Module) usage(ctx context.Context, app string, out *release.Usage) error {
	d, err := m.app(app, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	m.sweep(ctx, app, d)
	names := []safefs.Name{}
	if err := d.Each(func(e safefs.Entry) error {
		if e.Kind == safefs.Folder {
			names = append(names, e.Name)
		}
		return nil
	}); err != nil {
		return err
	}
	type part struct {
		links uint64
		here  map[string]uint64
		used  int64
	}
	shared := map[inode]*part{}
	for _, n := range names {
		rel, _, _ := strings.Cut(string(n), "-")
		switch {
		case id(rel) == nil:
			if _, ok := out.Releases[rel]; !ok {
				out.Releases[rel] = 0
			}
		case n == storeDir:
			size, err := m.size(ctx, d, n)
			if err != nil {
				return err
			}
			out.Store += size
			continue
		case n == "kept":
			k, err := d.Sub(n, false)
			if err != nil {
				return err
			}
			err = k.Each(func(e safefs.Entry) error {
				if e.Kind != safefs.Folder || !release.EnvRule.MatchString(string(e.Name)) {
					return nil
				}
				size, err := m.size(ctx, k, e.Name)
				out.Kept[string(e.Name)] += size
				return err
			})
			k.Close()
			if err != nil {
				return err
			}
			continue
		default:
			continue
		}
		s, err := d.Sub(n, false)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed in the meantime
		}
		if err != nil {
			return err
		}
		err = walk(ctx, s, func(_ *safefs.Dir, _, _ safefs.Name, st safefs.Info) (bool, error) {
			if st.Kind == safefs.Folder || st.Links < 2 {
				out.Releases[rel] += st.Used
				out.Total += st.Used
				return true, nil
			}
			i := inode{st.Dev, st.Ino}
			if shared[i] == nil {
				shared[i] = &part{st.Links, map[string]uint64{}, st.Used}
				out.Total += st.Used
			}
			shared[i].here[rel]++
			return false, nil
		})
		s.Close()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, p := range shared {
		for rel, n := range p.here {
			if n == p.links {
				out.Releases[rel] += p.used
			}
		}
	}
	return nil
}

// size is the space of a folder that shares nothing. What another program
// removes at the same moment does not count.
func (m *Module) size(ctx context.Context, d *safefs.Dir, n safefs.Name) (total int64, err error) {
	s, err := d.Sub(n, false)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	err = walk(ctx, s, func(_ *safefs.Dir, _, _ safefs.Name, st safefs.Info) (bool, error) {
		total += st.Used
		return true, nil
	})
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		err = nil
	}
	return total, err
}

// Kept removes the kept folders of an environment, for ever.
func (m *Module) Kept(ctx context.Context, in release.KeptIn) error {
	if id(in.App) != nil || !release.EnvRule.MatchString(in.Env) {
		return fault.NotFound()
	}
	if _, yes := m.runs(in.App, func(x release.UnitIn) bool { return x.Env == in.Env }); yes {
		return fault.New(409, "DEP-RUNS", "A release still runs in “"+in.Env+"” and uses these folders.", "Stop it first.").With("env", in.Env)
	}
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	k, err := d.Sub("kept", false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer k.Close()
	return safefs.Fault(drop(ctx, k, safefs.Name(in.Env)), "")
}
