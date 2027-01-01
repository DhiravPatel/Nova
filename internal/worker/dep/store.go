package dep

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// note is what the worker knows about a stored release.
type note struct {
	App     string   `json:"app"`
	Release string   `json:"release"`
	Style   string   `json:"style"`
	Digest  string   `json:"digest"`
	Assets  []string `json:"assets"`
	Kept    []string `json:"kept"`
	// Env is the environment whose kept folders the first view leads to.
	Env string `json:"env,omitempty"`
	// Borrowed are files of former releases with the end of their stay, and
	// Made the folders that exist only for them.
	Borrowed map[string]time.Time `json:"borrowed,omitempty"`
	Made     []string             `json:"made,omitempty"`
	At       time.Time            `json:"at"`
}

const (
	notes = ".notes"
	leads = ".at"        // links to the kept folders of an environment
	seeds = ".nova-seed" // what the result had in the place of a kept folder
	stay  = 24 * time.Hour

	leftMax = 200
)

var storeLimits = unpack.Limits{Bytes: 8 << 30, Files: 500_000}

func (m *Module) note(d *safefs.Dir, rel string) (n note, err error) {
	s, err := d.Sub(notes, false)
	if err != nil {
		return n, err
	}
	defer s.Close()
	return n, readJSON(s, safefs.Name(rel+".json"), &n)
}

func (m *Module) setNote(d *safefs.Dir, n note) error {
	s, err := child(d, notes, 0o700)
	if err != nil {
		return err
	}
	defer s.Close()
	return writeJSON(s, safefs.Name(n.Release+".json"), n)
}

func gone() error {
	return fault.New(404, "DEP-GONE", "The files of this release are no longer on this server.", "Build it again from its commit.")
}

func unsafeArchive(err error) error {
	return fault.New(409, "DEP-UNSAFE", "The result of the build wants to reach out of its folder.", "Open the details; they name the file.").WithDetail(err.Error())
}

// ---- What never belongs into a release ----------------------------------------

var keyNames = regexp.MustCompile(`^(?:id_(?:rsa|dsa|ecdsa|ed25519)(?:_sk)?|\.netrc|\.pgpass|\.git-credentials|.*\.(?:p12|pfx|jks|ppk))$`)

// secretName judges a name alone. Examples without values stay.
func secretName(base string, static bool) bool {
	l := strings.ToLower(base)
	switch {
	case l == ".env" || l == ".envrc" || strings.HasPrefix(l, ".env.") || strings.HasSuffix(l, ".env"):
		for _, x := range []string{"example", "sample", "template", "dist", "defaults", "schema", "ts"} {
			if strings.HasSuffix(l, "."+x) || strings.HasPrefix(l, x+".") {
				return false
			}
		}
		return true
	case keyNames.MatchString(l):
		return true
	}
	return static && (l == ".npmrc" || l == ".htpasswd" || l == ".pypirc")
}

// leaveFolder names folders that are left out with everything inside.
func leaveFolder(base string) bool {
	return strings.EqualFold(base, ".git") || base == ".ssh" || base == ".aws" || base == ".gnupg"
}

// mayHoldKey: files that usually hold keys. All others are not opened, because
// programs and their tests are full of examples.
func mayHoldKey(base string) bool {
	switch strings.ToLower(path.Ext(base)) {
	case ".pem", ".key", ".pk8", ".der":
		return true
	}
	return false
}

func holdsKey(d *safefs.Dir, n safefs.Name) bool {
	b, err := rt.ReadFile(d, n, 256<<10)
	return err == nil && bytes.Contains(b, []byte("PRIVATE KEY-----"))
}

// ---- Storing ------------------------------------------------------------------

// Store takes the result of a build and turns it into a release: a read-only
// folder that appears complete or not at all.
func (m *Module) Store(ctx context.Context, in release.StoreIn, r io.Reader) (out release.Stored, err error) {
	out = release.Stored{Packages: map[string]string{}, Left: []string{}}
	if id(in.App) != nil || id(in.Release) != nil || in.Former != "" && id(in.Former) != nil {
		return out, fault.NotFound()
	}
	if err := in.Plan.Check(); err != nil {
		return out, err
	}
	if in.Plan.Style == release.Container {
		return out, fault.Invalid("style", "An image is kept by the container engine.")
	}
	defer m.lock("release " + in.Release)()
	d, err := m.app(in.App, true)
	if err != nil {
		return out, err
	}
	defer d.Close()
	if _, err := d.Lstat(safefs.Name(in.Release)); err == nil {
		return out, fault.New(409, "DEP-STORED", "This release is stored already.", "A stored release never changes. Build a new one.")
	}
	m.sweep(ctx, in.App, d)

	tmp := safefs.TempName()
	if err := d.Mkdir(tmp, 0o700); err != nil {
		return out, safefs.Fault(err, "")
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_ = drop(c, d, tmp)
	}()
	t, err := d.Sub(tmp, true)
	if err != nil {
		return out, err
	}
	defer t.Close()
	s := &storing{m: m, in: in, static: in.Plan.Style == release.Static, out: &out}
	if err := s.unpack(ctx, t, r); err != nil {
		return out, err
	}
	out.Packages = packages(t, in.Plan.Dir)
	top, err := s.result(ctx, t)
	if err != nil {
		return out, err
	}
	defer top.Close()
	if err := s.clean(ctx, top); err != nil {
		return out, err
	}
	final := filepath.Join(m.Root, in.App, in.Release)
	if err := s.python(top, final); err != nil {
		return out, err
	}
	n := note{App: in.App, Release: in.Release, Style: in.Plan.Style, Assets: in.Plan.Assets, Kept: []string{}, Borrowed: map[string]time.Time{}, At: m.Now().UTC()}
	for _, k := range in.Plan.Kept {
		if err := s.keep(ctx, top, k.Path); err != nil {
			return out, err
		}
		n.Kept = append(n.Kept, k.Path)
	}
	if in.Former != "" && in.Former != in.Release {
		if err := m.borrow(ctx, d, top, in.Former, &n); err != nil {
			return out, words(err, "")
		}
	}
	if err := s.finish(ctx, top, &n); err != nil {
		return out, words(err, "")
	}
	out.Digest, out.Single = n.Digest, in.Plan.Single || s.static && single(ctx, top)
	// The note comes first: a release without one would have no digest.
	if err := m.setNote(d, n); err != nil {
		return out, safefs.Fault(err, "")
	}
	from, name := d, tmp
	if s.sub != "" {
		if from, name, err = at(t, safefs.Name(s.sub), false); err != nil {
			return out, err
		}
		defer from.Close()
	}
	// Moving a folder to another parent changes the folder itself, so it is
	// closed for writing only after that.
	if err := from.Rename(name, d, safefs.Name(in.Release)); err != nil {
		return out, safefs.Fault(err, "")
	}
	if err := d.Chmod(safefs.Name(in.Release), topMode(in.Plan.Style)); err != nil {
		return out, safefs.Fault(err, "")
	}
	d.Sync()
	if s.static {
		p, err := d.Path()
		if err != nil {
			return out, err
		}
		out.Folder = p.Join(safefs.Name(in.Release))
	}
	return out, nil
}

// topMode: the entrance works with another account and has to read a static
// release. The code of a program is the business of this account alone.
func topMode(style string) uint32 {
	if style == release.Static {
		return 0o555
	}
	return 0o500
}

// laterLink is a link to a language version of the build.
type laterLink struct{ name, lang, rest string }

type storing struct {
	m      *Module
	in     release.StoreIn
	static bool
	sub    string // of the archive that holds the result
	out    *release.Stored
	later  []laterLink
}

func (s *storing) left(rel safefs.Name) {
	if len(s.out.Left) < leftMax && !slices.Contains(s.out.Left, rel.Display()) {
		s.out.Left = append(s.out.Left, rel.Display())
	}
}

// unpack writes the archive, without what never belongs into a release.
func (s *storing) unpack(ctx context.Context, t *safefs.Dir, r io.Reader) error {
	p, err := t.Path()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(string(p))
	if err != nil {
		return err
	}
	defer root.Close()
	gone := map[string]bool{} // names that were left out, for later links to them
	err = unpack.TarLook(&reading{ctx, r}, root, 0, storeLimits, func(h *tar.Header) (bool, error) {
		n := path.Clean(h.Name)
		parts := strings.Split(n, "/")
		for i, x := range parts {
			if leaveFolder(x) {
				s.left(safefs.Name(path.Join(parts[:i+1]...)))
				return true, nil
			}
		}
		if parts[0] == seeds {
			return false, errors.New("the name " + seeds + " is used by NOVA")
		}
		if h.Typeflag == tar.TypeDir {
			return false, nil
		}
		if secretName(parts[len(parts)-1], s.static) || h.Typeflag == tar.TypeLink && gone[path.Clean(h.Linkname)] {
			gone[n] = true
			s.left(safefs.Name(n))
			return true, nil
		}
		if h.Typeflag == tar.TypeSymlink && path.IsAbs(h.Linkname) {
			return s.absolute(h, n)
		}
		return false, nil
	})
	var perr *fs.PathError
	switch {
	case err == nil:
		// tar pads its end. Everything has to arrive, or the caller was cut off.
		if _, err = io.Copy(io.Discard, io.LimitReader(r, 1<<20)); err == nil {
			return nil
		}
		return damaged(err)
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, unpack.ErrTooLarge):
		return fault.New(413, "DEP-TOO-LARGE", "The result of the build is larger than one release may be.", "Leave out what is only needed for building.")
	case errors.Is(err, unpack.ErrUnsafe):
		return unsafeArchive(err)
	case safefs.Full(err):
		return safefs.Fault(err, "")
	case errors.Is(err, tar.ErrHeader), errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &perr):
		return damaged(err)
	}
	return unsafeArchive(err)
}

func damaged(err error) error {
	return fault.New(409, "DEP-DAMAGED", "The result of the build did not arrive completely.", "Release it again.").WithDetail(err.Error())
}

// reading ends with the call.
type reading struct {
	ctx context.Context
	r   io.Reader
}

func (r *reading) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// result finds the folder that becomes the release. A build hands over the
// application itself; plain files come as the whole repository.
func (s *storing) result(ctx context.Context, t *safefs.Dir) (*safefs.Dir, error) {
	if !s.static {
		return t.Reopen()
	}
	p := s.in.Plan
	places := []string{"", p.Output, path.Join(p.Dir, p.Output)}
	if p.Method == release.Plain {
		places = []string{path.Join(p.Dir, p.Output)}
	}
	for _, c := range places {
		x, err := t.Walk(safefs.Name(c), nil)
		if err != nil {
			continue
		}
		if i, err := x.Lstat("index.html"); err == nil && i.Kind == safefs.File {
			s.sub = c
			return x, nil
		}
		x.Close()
	}
	found := []string{}
	_ = walk(ctx, t, func(_ *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		if n == "index.html" && st.Kind == safefs.File && len(found) < 10 {
			found = append(found, strings.TrimSuffix(strings.TrimSuffix(string(rel), "index.html"), "/"))
		}
		return n != "node_modules" && strings.Count(string(rel), "/") < 4 && len(found) < 10, nil
	})
	return nil, fault.Spec("DEP-18-E1").With("folders", found)
}

// clean looks at what is really there now: keys by their content, and links
// that are only right in the place where they were unpacked.
func (s *storing) clean(ctx context.Context, top *safefs.Dir) error {
	return words(walk(ctx, top, func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		switch st.Kind {
		case safefs.Folder:
			return true, nil
		case safefs.File:
			if mayHoldKey(string(n)) && holdsKey(d, n) {
				s.left(rel)
				return false, d.Unlink(n)
			}
			return false, nil
		case safefs.Link:
			to, err := d.Readlink(n)
			if err != nil {
				return false, err
			}
			if !filepath.IsLocal(path.Join(path.Dir(string(rel)), string(to))) {
				return false, unsafeArchive(errors.New(rel.Display() + " leads to " + to.Display()))
			}
			// A link to something that was left out would only be a riddle.
			if _, err := d.Target(n); errors.Is(err, fs.ErrNotExist) && secretName(string(to.Base()), s.static) {
				return false, d.Unlink(n)
			}
			return false, nil
		}
		return false, safefs.ErrSpecial
	}), "")
}

// keep makes room for a folder that outlives the releases: a link takes its
// place. What the result has there becomes the first content of the kept
// folder of an environment.
func (s *storing) keep(ctx context.Context, top *safefs.Dir, k string) error {
	bad := fault.Invalid("kept", "The folder “"+safefs.Name(k).Display()+"” cannot be kept, because a link or a file is in its way.")
	if strings.HasPrefix(k+"/", seeds+"/") {
		return bad
	}
	d, n, err := at(top, safefs.Name(k), true)
	if err != nil {
		return bad.WithDetail(err.Error())
	}
	defer d.Close()
	if st, err := d.Lstat(n); err == nil {
		switch {
		case st.Kind != safefs.Folder && st.Kind != safefs.File:
			return bad
		case strings.HasSuffix(strings.ToLower(string(n)), "cache"):
			if err := drop(ctx, d, n); err != nil {
				return err
			}
		default:
			to, x, err := at(top, seeds+"/"+safefs.Name(k), true)
			if err != nil {
				return err
			}
			err = d.Rename(n, to, x)
			to.Close()
			if err != nil {
				return safefs.Fault(err, n)
			}
		}
	}
	return d.Symlink(leadTo(s.in.Release, k), n)
}

// leadTo is the text of the link in the place of a kept folder.
func leadTo(view, k string) safefs.Name {
	return safefs.Name(strings.Repeat("../", strings.Count(k, "/")+1) + leads + "/" + view + "/" + k)
}

// finish takes the right to write away, and counts and proves everything.
func (s *storing) finish(ctx context.Context, top *safefs.Dir, n *note) error {
	own := func(rel string) bool { return !n.foreign(safefs.Name(rel)) }
	if err := seal(ctx, top, func(rel safefs.Name, st safefs.Info) {
		if st.Kind == safefs.File && own(string(rel)) {
			s.out.Files++
			s.out.Bytes += st.Size
		}
	}); err != nil {
		return err
	}
	var err error
	n.Digest, err = digest(ctx, top, n.Kept, n.foreign)
	return err
}

// seal makes everything below a folder read-only, but not the folder itself.
func seal(ctx context.Context, top *safefs.Dir, on func(rel safefs.Name, st safefs.Info)) error {
	return walk(ctx, top, func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		if on != nil {
			on(rel, st)
		}
		switch st.Kind {
		case safefs.Folder:
			// Entered before its rights matter: only writing is taken away.
			return true, d.Chmod(n, 0o555)
		case safefs.File:
			if mode := 0o444 | st.Mode&0o111; mode != st.Mode {
				return false, d.Chmod(n, mode)
			}
		}
		return false, nil
	})
}

// foreign: borrowed from a former release, or a folder that exists for that.
func (n *note) foreign(rel safefs.Name) bool {
	if _, ok := n.Borrowed[string(rel)]; !ok && !slices.Contains(n.Made, string(rel)) {
		return false
	}
	// Only where files with fingerprints lie, whatever the note says.
	return slices.ContainsFunc(n.Assets, func(a string) bool { return rel.Within(safefs.Name(a)) || safefs.Name(a).Within(rel) })
}

// borrow gives the files with fingerprints of the former release a second name
// in the new one, for visitors whose page is older than the switch.
func (m *Module) borrow(ctx context.Context, d, top *safefs.Dir, former string, n *note) error {
	old, err := m.note(d, former)
	if err != nil {
		return nil //nolint:nilerr // it was removed: nothing to borrow
	}
	from, err := d.Sub(safefs.Name(former), false)
	if err != nil {
		return nil //nolint:nilerr // as above
	}
	defer from.Close()
	now := m.Now()
	for _, a := range n.Assets {
		x, err := from.Walk(safefs.Name(a), nil)
		if err != nil {
			continue
		}
		err = walkAt(ctx, x, safefs.Name(a), 0, func(d *safefs.Dir, name, rel safefs.Name, st safefs.Info) (bool, error) {
			if st.Kind != safefs.File {
				return st.Kind == safefs.Folder, nil
			}
			end := now.Add(stay)
			if t, ok := old.Borrowed[string(rel)]; ok { // older still, with its own end
				if end = t; !end.After(now) {
					return false, nil
				}
			}
			to, last, err := borrowTo(top, rel, n)
			if err != nil {
				return false, nil //nolint:nilerr // the new release has something else in this place
			}
			defer to.Close()
			switch err := to.HardLink(d, name, last); {
			case errors.Is(err, fs.ErrExist):
			case err != nil:
				return false, err
			default:
				n.Borrowed[string(rel)] = end
			}
			return false, nil
		})
		x.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// borrowTo opens the place for a borrowed file and remembers the folders that
// had to be made for it.
func borrowTo(top *safefs.Dir, rel safefs.Name, n *note) (*safefs.Dir, safefs.Name, error) {
	cur, err := top.Reopen()
	if err != nil {
		return nil, "", err
	}
	parts, at := strings.Split(string(rel), "/"), ""
	for _, x := range parts[:len(parts)-1] {
		at = path.Join(at, x)
		if _, err = cur.Lstat(safefs.Name(x)); errors.Is(err, fs.ErrNotExist) {
			if err = cur.Mkdir(safefs.Name(x), 0o755); err == nil {
				n.Made = append(n.Made, at)
			}
		}
		var next *safefs.Dir
		if err == nil {
			next, err = cur.Sub(safefs.Name(x), true)
		}
		cur.Close()
		if err != nil {
			return nil, "", err
		}
		cur = next
	}
	return cur, safefs.Name(parts[len(parts)-1]), nil
}

// sweep removes borrowed files after their time, and what an interrupted
// attempt has left behind.
func (m *Module) sweep(ctx context.Context, app string, d *safefs.Dir) {
	now := m.Now()
	old := []safefs.Name{}
	_ = d.Each(func(e safefs.Entry) error {
		if strings.HasPrefix(string(e.Name), safefs.TempPrefix) {
			// Nothing works for so long: the Builder has a limit of its own.
			if st, err := d.Lstat(e.Name); err == nil && now.Sub(st.Changed) > 12*time.Hour {
				old = append(old, e.Name)
			}
		}
		return nil
	})
	for _, n := range old {
		_ = drop(ctx, d, n)
	}
	s, err := d.Sub(notes, false)
	if err != nil {
		return
	}
	names := []string{}
	_ = s.Each(func(e safefs.Entry) error {
		if r, ok := strings.CutSuffix(string(e.Name), ".json"); ok && id(r) == nil {
			names = append(names, r)
		}
		return nil
	})
	s.Close()
	for _, r := range names {
		// While a release is being proved or removed, its files stay as they
		// are; the next round comes soon.
		if !m.try("release " + r) {
			continue
		}
		if n, err := m.note(d, r); err == nil && len(n.Borrowed) > 0 {
			m.giveBack(d, n, now)
		}
		m.leave("release " + r)
	}
}

func (m *Module) giveBack(d *safefs.Dir, n note, now time.Time) {
	top, err := d.Sub(safefs.Name(n.Release), false)
	if err != nil {
		return
	}
	defer top.Close()
	n.Assets = append([]string{}, n.Assets...)
	changed := false
	open := func(rel safefs.Name, fn func(p *safefs.Dir, last safefs.Name) error) error {
		p, last, err := at(top, rel, false)
		if err != nil {
			return err
		}
		defer p.Close()
		_ = unix.Fchmod(p.FD(), 0o755)
		defer func() { _ = unix.Fchmod(p.FD(), 0o555) }()
		return fn(p, last)
	}
	for rel, end := range n.Borrowed {
		if end.After(now) {
			continue
		}
		err := errors.New("not borrowed")
		if n.foreign(safefs.Name(rel)) {
			err = open(safefs.Name(rel), func(p *safefs.Dir, last safefs.Name) error { return p.Unlink(last) })
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			delete(n.Borrowed, rel)
			changed = true
		}
	}
	for i := len(n.Made) - 1; i >= 0; i-- { // the deepest first
		rel := safefs.Name(n.Made[i])
		if err := open(rel, func(p *safefs.Dir, last safefs.Name) error { return p.Rmdir(last) }); err == nil || errors.Is(err, fs.ErrNotExist) {
			n.Made = slices.Delete(n.Made, i, i+1)
			changed = true
		}
	}
	// The top folder has the rights of its style, not those of a folder inside.
	_ = d.Chmod(safefs.Name(n.Release), topMode(n.Style))
	if changed {
		_ = m.setNote(d, n)
	}
}

// single: a site with one page and with scripts handles its addresses in the
// browser.
func single(ctx context.Context, top *safefs.Dir) bool {
	pages, scripts := 0, 0
	_ = walk(ctx, top, func(_ *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		switch strings.ToLower(path.Ext(string(n))) {
		case ".html", ".htm":
			if rel != "404.html" {
				pages++
			}
		case ".js", ".mjs":
			scripts++
		}
		return pages < 2, nil
	})
	return pages == 1 && scripts > 0
}
