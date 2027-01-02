package sto

import (
	"cmp"
	"context"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const (
	largeFile  = 100 << 20
	newFile    = 1 << 30
	forgotten  = 365 * 24 * time.Hour
	fresh      = 14 * 24 * time.Hour
	lookLarge  = 3 * time.Second // together with lookFor below the ten seconds of STO-03
	mostLarge  = 50
	mostChosen = 200
)

// packageStores hold packages that the system can fetch again. They belong to
// root, so they are only shown.
var packageStores = []Name{"/var/cache/apt/archives", "/var/cache/dnf", "/var/cache/libdnf5"}

var levelOf = map[string]string{"cache": stoapi.Harmless, "trash": stoapi.Sensible, "oldLogs": stoapi.Sensible, "bigLog": stoapi.Sensible}

// sweep finds everything of a level on the disk of a mount.
type sweep struct {
	spares []stoapi.Spare
	gains  []*found
	partly bool
}

func (w *sweep) put(g *found, x stoapi.Spare) {
	if g != nil {
		x.Gain = g.Gain
		w.gains = append(w.gains, g)
	}
	w.spares = append(w.spares, x)
}

func (s *Service) sweep(ctx context.Context, in stoapi.TidyIn) (*sweep, error) {
	depth := slices.Index(stoapi.Levels, in.Level)
	if depth < 0 {
		return nil, fault.Invalid("level", "Choose harmless, sensible or thorough.")
	}
	project := func(at Name) (Name, bool) {
		for _, p := range in.Projects {
			if p != "" && at.Within(p) {
				return p, true
			}
		}
		return "", false
	}
	w := &sweep{}
	kept := map[Name]*stoapi.Gain{}
	began := time.Now()
	l, err := s.search(ctx, in.Mount, func(at Name, size int64) bool {
		p, ok := project(at)
		if ok && size > 0 {
			g := kept[p]
			if g == nil {
				g = &stoapi.Gain{ID: "project:" + p.Wire(), Kind: "projectLogs", Path: p}
				kept[p] = g
			}
			g.Size, g.Files = g.Size+size, g.Files+1
		}
		// A project may even lie inside a folder that would be emptied.
		return ok || size == 0 && slices.ContainsFunc(in.Projects, func(p Name) bool { return p.Within(at) })
	})
	if err != nil {
		return nil, err
	}
	w.partly = time.Since(began) >= lookFor
	for _, g := range l {
		if v := levelOf[g.Kind]; slices.Index(stoapi.Levels, v) <= depth {
			w.put(g, stoapi.Spare{Level: v})
		}
	}
	if depth >= 1 {
		for _, g := range kept {
			if g.Size >= bigLog {
				w.put(nil, stoapi.Spare{Gain: *g, Level: stoapi.Sensible, Stays: "project"})
			}
		}
	}
	m, err := safefs.Open(in.Mount)
	if err != nil {
		return nil, safefs.Fault(err, in.Mount.Base())
	}
	defer m.Close()
	ms, err := m.Stat()
	if err != nil {
		return nil, safefs.Fault(err, in.Mount.Base())
	}
	for _, p := range s.stores {
		if d, err := safefs.Open(p); err == nil {
			if st, err := d.Stat(); err == nil && st.Dev == ms.Dev {
				if n, files := s.size(ctx, d, 0); n >= 1<<20 {
					w.put(nil, stoapi.Spare{Gain: stoapi.Gain{ID: "packages:" + string(p), Kind: "packages", Path: p, Size: n, Files: files}, Level: stoapi.Harmless, Stays: "packages"})
				}
			}
			d.Close()
		}
	}
	if depth == 2 {
		s.large(ctx, ms.Dev, !readsNoted(m.FD()), project, w)
	}
	slices.SortStableFunc(w.spares, func(a, b stoapi.Spare) int { return cmp.Compare(b.Size, a.Size) })
	return w, nil
}

// large finds files that take much space: those that nobody touched for a
// year, which may go after a decision, and new ones, which are only named.
func (s *Service) large(ctx context.Context, dev uint64, blind bool, project func(Name) (Name, bool), w *sweep) {
	ctx, cancel := context.WithTimeout(ctx, lookLarge)
	defer cancel()
	now, seen, owners := time.Now(), map[string]bool{}, map[uint32]string{}
	type one struct {
		g *found
		x stoapi.Spare
	}
	var all []one
	var walk func(d *safefs.Dir, at Name, depth int)
	walk = func(d *safefs.Dir, at Name, depth int) {
		if depth > mostDepth {
			return
		}
		_ = d.Each(func(e safefs.Entry) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p := at.Join(e.Name)
			switch e.Kind {
			case safefs.Folder:
				if n := string(e.Name); n == "node_modules" || n == ".git" || n == ".cache" || strings.HasPrefix(n, ".nova-trash-") || p == s.home.Join(".local/share/nova") {
					return nil
				}
				if sub, err := d.Sub(e.Name, true); err == nil {
					walk(sub, p, depth+1)
					sub.Close()
				}
			case safefs.File:
				st, err := d.Lstat(e.Name)
				if err != nil || st.Kind != safefs.File || st.Dev != dev || st.Used < largeFile || st.Links != 1 || seen[st.Ident()] || isLog(e.Name) || isOldLog(e.Name) {
					return nil //nolint:nilerr // gone in the meantime
				}
				seen[st.Ident()] = true
				if _, ok := owners[st.UID]; !ok {
					owners[st.UID] = strconv.Itoa(int(st.UID))
					if u, err := user.LookupId(owners[st.UID]); err == nil {
						owners[st.UID] = u.Username
					}
				}
				x := stoapi.Spare{Gain: stoapi.Gain{ID: idOf("large", p, st), Path: p, Size: st.Used, Files: 1}, Level: stoapi.Thorough, Owner: owners[st.UID], Changed: st.Modified}
				_, inProject := project(p)
				last := st.Modified
				if !blind {
					x.Read = st.Accessed
					if st.Accessed.After(last) {
						last = st.Accessed
					}
				}
				switch {
				case now.Sub(st.Modified) < fresh && st.Used >= newFile:
					x.Kind, x.Stays = "newLarge", "new"
					all = append(all, one{nil, x})
				case now.Sub(last) < forgotten:
				case inProject:
					x.Kind, x.Stays = "forgotten", "project"
					all = append(all, one{nil, x})
				case (st.UID == s.uid || s.uid == 0) && d.Access(".", unix.W_OK|unix.X_OK):
					x.Kind, x.ID = "forgotten", idOf("forgotten\x00"+st.Version(), p, st)
					all = append(all, one{&found{Gain: x.Gain, run: removeExactly(p, st)}, x})
				}
			}
			return nil
		})
	}
	for _, r := range append([]Name{s.home}, s.logs...) {
		if d, err := safefs.Open(r); err == nil {
			walk(d, r, 0)
			d.Close()
		}
	}
	w.partly = w.partly || ctx.Err() != nil
	slices.SortStableFunc(all, func(a, b one) int { return cmp.Compare(b.x.Size, a.x.Size) })
	for _, o := range all[:min(mostLarge, len(all))] {
		if o.g != nil {
			o.g.Kind, o.g.ID = o.x.Kind, o.x.ID
		}
		w.put(o.g, o.x)
	}
}

// removeExactly deletes a file only while it is the one that was shown, with
// the same content.
func removeExactly(p Name, was safefs.Info) func(context.Context, *safefs.Remover) error {
	return func(_ context.Context, r *safefs.Remover) error {
		d, err := safefs.Open(p.Parent())
		if err != nil {
			return nil //nolint:nilerr // gone in the meantime
		}
		defer d.Close()
		if st, err := d.Lstat(p.Base()); err != nil || st.Version() != was.Version() {
			r.Kept(p.Base(), safefs.ErrChanged)
			return nil
		}
		return r.Remove(d, p.Base())
	}
}

func (s *Service) tidy(c *ops.Call, in stoapi.TidyIn) (*stoapi.Tidy, error) {
	w, err := s.sweep(c, in)
	if err != nil {
		return nil, err
	}
	out := &stoapi.Tidy{Items: w.spares, Partly: w.partly}
	if out.Items == nil {
		out.Items = []stoapi.Spare{}
	}
	return out, nil
}

// tidyRun looks again and removes only what was chosen and is still the same.
// What only stays for information has no way to be removed.
func (s *Service) tidyRun(c *ops.Call, in stoapi.TidyRunIn) (*stoapi.Cleaned, error) {
	if len(in.IDs) == 0 || len(in.IDs) > mostChosen {
		return nil, fault.Invalid("ids", "Choose at least one thing.")
	}
	w, err := s.sweep(c, in.TidyIn)
	if err != nil {
		return nil, err
	}
	return s.carry(c, w.gains, in.IDs)
}
