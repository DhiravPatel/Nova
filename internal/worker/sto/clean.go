package sto

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"regexp"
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
	keepTail = 1 << 20  // of a log that is shortened
	bigLog   = 20 << 20 // from here it is worth it
	oldLog   = 24 * time.Hour
	lookFor  = 6 * time.Second
	offered  = 3
)

// Folders in the home folder whose content is made again when needed.
var caches = []Name{".cache", ".npm/_cacache", ".yarn/cache", ".cargo/registry/cache", ".gradle/caches", ".m2/repository", ".bundle/cache", ".composer/cache"}

var oldLogForm = regexp.MustCompile(`(?i)\.(log|err|out)(\.\d+|[-.]\d{8,}.*)(\.(gz|xz|bz2|zst))?$|\.(log|err|out)\.(gz|xz|bz2|zst|old)$`)

func isLog(n Name) bool    { return strings.HasSuffix(strings.ToLower(string(n)), ".log") }
func isOldLog(n Name) bool { return oldLogForm.MatchString(string(n)) }

// found is a gain with what is needed to carry it out.
type found struct {
	stoapi.Gain
	run func(ctx context.Context, r *safefs.Remover) error
}

func idOf(kind string, p Name, st safefs.Info) string {
	h := sha256.Sum256([]byte(kind + "\x00" + string(p) + "\x00" + st.Ident()))
	return hex.EncodeToString(h[:12])
}

// size counts what becomes free when a folder is emptied: everything on this
// disk that this account may delete.
func (s *Service) size(ctx context.Context, d *safefs.Dir, depth int) (bytes, files int64) {
	if depth > mostDepth {
		return 0, 0
	}
	_ = d.Each(func(e safefs.Entry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		st, err := d.Lstat(e.Name)
		if err != nil {
			return nil //nolint:nilerr // gone in the meantime
		}
		if st.Kind != safefs.Folder {
			if st.Links <= 1 { // otherwise another name keeps the content
				bytes += st.Used
			}
			files++
			return nil
		}
		if sub, err := d.Sub(e.Name, true); err == nil {
			b, f := s.size(ctx, sub, depth+1)
			sub.Close()
			bytes, files = bytes+b+st.Used, files+f
		}
		return nil
	})
	return bytes, files
}

// empty is the gain of deleting the content of folders and keeping them.
func (s *Service) empty(ctx context.Context, kind string, at Name, dev uint64, inside ...Name) *found {
	d, err := safefs.Open(at)
	if err != nil {
		return nil
	}
	defer d.Close()
	st, err := d.Stat()
	if err != nil || st.Dev != dev || st.UID != s.uid {
		return nil
	}
	if kind == "trash" && st.Mode&0o077 != 0 {
		return nil // not a trash of NOVA
	}
	g := &found{Gain: stoapi.Gain{ID: idOf(kind, at, st), Kind: kind, Path: at}}
	open := func() []*safefs.Dir {
		o, err := safefs.Open(at)
		if err != nil {
			return nil
		}
		if now, err := o.Stat(); err != nil || !now.Same(st) {
			o.Close()
			return nil
		}
		if len(inside) == 0 {
			return []*safefs.Dir{o}
		}
		defer o.Close()
		var l []*safefs.Dir
		for _, n := range inside {
			if x, err := o.Sub(n, true); err == nil {
				l = append(l, x)
			}
		}
		return l
	}
	for _, x := range open() {
		b, f := s.size(ctx, x, 0)
		x.Close()
		g.Size, g.Files = g.Size+b, g.Files+f
	}
	g.run = func(ctx context.Context, r *safefs.Remover) error {
		for _, x := range open() {
			var names []Name
			_ = x.Each(func(e safefs.Entry) error { names = append(names, e.Name); return nil })
			for _, n := range names {
				if err := r.Remove(x, n); err != nil {
					x.Close()
					return err
				}
			}
			x.Close()
		}
		return nil
	}
	return g
}

// search finds all gains on the disk of a mount, the largest first. logs that
// lie in a folder of apart are handed to it instead; nil hands over nothing.
func (s *Service) search(ctx context.Context, mount Name, apart func(at Name, size int64) bool) ([]*found, error) {
	if err := mount.CheckPath(); err != nil {
		return nil, err
	}
	m, err := safefs.Open(mount)
	if err != nil {
		return nil, safefs.Fault(err, mount.Base())
	}
	ms, err := m.Stat()
	m.Close()
	if err != nil {
		return nil, safefs.Fault(err, mount.Base())
	}
	dev := ms.Dev
	ctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	var out []*found
	put := func(g *found) {
		if g != nil && g.Size > 0 {
			out = append(out, g)
		}
	}
	trashes := []Name{s.home.Join(".local/share/nova/trash"), mount.Join(Name(".nova-trash-" + strconv.Itoa(int(s.uid))))}
	for _, t := range trashes {
		put(s.empty(ctx, "trash", t, dev, "files", "info"))
	}
	for _, c := range caches {
		if apart != nil && apart(s.home.Join(c), 0) {
			continue
		}
		put(s.empty(ctx, "cache", s.home.Join(c), dev))
	}
	seen := map[string]bool{}
	for _, r := range append([]Name{s.home}, s.logs...) {
		d, err := safefs.Open(r)
		if err != nil {
			continue
		}
		if st, err := d.Stat(); err == nil && st.Dev == dev {
			old := &found{Gain: stoapi.Gain{Kind: "oldLogs", Path: r}}
			var olds []Name
			s.findLogs(ctx, d, "", 0, func(d *safefs.Dir, n, rel Name, i safefs.Info) {
				if seen[i.Ident()] {
					return
				}
				seen[i.Ident()] = true
				if apart != nil && apart(r.Join(rel), i.Used) {
					return
				}
				if isOldLog(n) {
					if i.Links == 1 && time.Since(i.Modified) > oldLog {
						olds = append(olds, rel)
						old.Size, old.Files = old.Size+i.Used, old.Files+1
					}
					return
				}
				put(s.shortenLog(r, rel, i))
			})
			if len(olds) > 0 {
				old.ID = idOf("oldLogs", r, st)
				old.run = func(ctx context.Context, rm *safefs.Remover) error { return removeLogs(r, olds, rm) }
				put(old)
			}
		}
		d.Close()
	}
	slices.SortStableFunc(out, func(a, b *found) int { return cmp.Compare(b.Size, a.Size) })
	return out, nil
}

// findLogs calls fn for logs that this account may change.
func (s *Service) findLogs(ctx context.Context, d *safefs.Dir, at Name, depth int, fn func(*safefs.Dir, Name, Name, safefs.Info)) {
	if depth > 12 {
		return
	}
	_ = d.Each(func(e safefs.Entry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := e.Name
		if at != "" {
			rel = at.Join(e.Name)
		}
		switch e.Kind {
		case safefs.Folder:
			if n := string(e.Name); n == "node_modules" || n == ".git" || n == ".cache" || strings.HasPrefix(n, ".nova-trash-") || (n == "nova" && at.Base() == "share") {
				return nil
			}
			if sub, err := d.Sub(e.Name, true); err == nil {
				s.findLogs(ctx, sub, rel, depth+1, fn)
				sub.Close()
			}
		case safefs.File:
			if !isLog(e.Name) && !isOldLog(e.Name) {
				return nil
			}
			if st, err := d.Lstat(e.Name); err == nil && st.Kind == safefs.File && (st.UID == s.uid || s.uid == 0) && d.Access(e.Name, unix.W_OK) {
				fn(d, e.Name, rel, st)
			}
		}
		return nil
	})
}

func removeLogs(root Name, list []Name, rm *safefs.Remover) error {
	d, err := safefs.Open(root)
	if err != nil {
		return nil
	}
	defer d.Close()
	for _, rel := range list {
		p, err := d.Walk(rel.Parent(), nil)
		if err != nil {
			continue
		}
		if st, err := p.Lstat(rel.Base()); err == nil && st.Kind == safefs.File && isOldLog(rel.Base()) {
			err = rm.Remove(p, rel.Base())
			if err != nil {
				p.Close()
				return err
			}
		}
		p.Close()
	}
	return nil
}

// shortenLog keeps the end of a log that a program may still be writing. The
// file stays the same, so the program goes on.
func (s *Service) shortenLog(root, rel Name, st safefs.Info) *found {
	if st.Used < bigLog || st.Links != 1 {
		return nil
	}
	p := root.Join(rel)
	g := &found{Gain: stoapi.Gain{ID: idOf("bigLog", p, st), Kind: "bigLog", Path: p, Size: st.Used - keepTail, Files: 1, Keeps: keepTail}}
	g.run = func(_ context.Context, r *safefs.Remover) error {
		d, err := safefs.Open(root)
		if err != nil {
			return nil
		}
		defer d.Close()
		in, err := d.Walk(rel.Parent(), nil)
		if err != nil {
			return nil
		}
		defer in.Close()
		f, now, err := in.OpenFlags(rel.Base(), os.O_RDWR, 0)
		if err != nil || !now.Same(st) {
			if err == nil {
				f.Close()
				err = safefs.ErrChanged
			}
			r.Kept(rel.Base(), err)
			return nil
		}
		defer f.Close()
		tail, err := io.ReadAll(io.NewSectionReader(f, max(0, now.Size-keepTail), keepTail))
		if err != nil {
			r.Kept(rel.Base(), err)
			return nil
		}
		if i := bytes.IndexByte(tail, '\n'); i >= 0 && now.Size > keepTail {
			tail = tail[i+1:] // begin with a whole line
		}
		if err := f.Truncate(0); err != nil {
			r.Kept(rel.Base(), err)
			return nil
		}
		// Written at the front. A program that writes without O_APPEND leaves a
		// hole, which takes no space.
		_, _ = f.WriteAt(tail, 0)
		after, err := safefs.StatFile(f)
		if err == nil {
			r.Gone(rel.Base(), now, max(0, now.Used-after.Used))
		}
		return nil
	}
	return g
}

func (s *Service) gains(c *ops.Call, in stoapi.GainsIn) ([]stoapi.Gain, error) {
	l, err := s.search(c, in.Mount, nil)
	if err != nil {
		return nil, err
	}
	out := []stoapi.Gain{}
	for _, g := range l[:min(offered, len(l))] {
		out = append(out, g.Gain)
	}
	return out, nil
}

// clean searches again and carries out only what is still the same.
func (s *Service) clean(c *ops.Call, in stoapi.CleanIn) (*stoapi.Cleaned, error) {
	if len(in.IDs) == 0 || len(in.IDs) > offered {
		return nil, fault.Invalid("ids", "Choose at least one of the offered steps.")
	}
	l, err := s.search(c, in.Mount, nil)
	if err != nil {
		return nil, err
	}
	return s.carry(c, l, in.IDs)
}

// carry does what was chosen from a list that was made just now.
func (s *Service) carry(c context.Context, l []*found, ids []string) (*stoapi.Cleaned, error) {
	out := &stoapi.Cleaned{Done: []stoapi.Gain{}}
	guard := safefs.NewGuard(s.home)
	for _, g := range l {
		if !slices.Contains(ids, g.ID) {
			continue
		}
		before := out.Freed
		r := &safefs.Remover{Ctx: c,
			Keep: func(i safefs.Info) error {
				if guard.Is(i) {
					return safefs.ErrProtected
				}
				return nil
			},
			Gone: func(_ Name, i safefs.Info, freed int64) {
				out.Freed += freed
				if i.Kind != safefs.Folder {
					out.Files++
				}
			},
			Kept: func(Name, error) { out.Left++ }}
		if err := g.run(c, r); err != nil {
			return out, err
		}
		g.Size = out.Freed - before
		out.Done = append(out.Done, g.Gain)
	}
	if len(out.Done) == 0 {
		return nil, fault.New(409, "STO-NO-GAIN", "These steps are not possible any more.", "Look at the page again; it shows what can be freed now.")
	}
	return out, nil
}
