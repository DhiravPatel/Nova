package fil

import (
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// One file can have many names: by links, by hard links, by folders that are
// mounted twice. The lists of this package name places, so a file is judged by
// all names under which it is one of them, and the strictest answer counts.

// place finds out where the opened folder really is now, and whether this file
// may be handed over. It is asked before the file is opened, with the opened
// file, and again immediately before it is written.
func (h *helper) place(o *opened) error {
	at, err := o.d.Path()
	if err != nil {
		return err
	}
	// The kernel says "(unreachable)" for a folder that left the file tree.
	if !path.IsAbs(string(at)) {
		return refusal("It lies outside of the files that are managed here.")
	}
	p, in := h.shown(string(at.Join(o.n)))
	if !in {
		return refusal("It lies outside of the files that are managed here.")
	}
	o.path, o.as = p, p
	if why := refused(p); why != "" {
		return refusal(why)
	}
	if in, err := inRefusedTree(o.d, h.root); err != nil {
		return err
	} else if in {
		return refusal("This place belongs to the system and is not edited by hand.")
	}
	// Folders that are mounted at several places.
	l, err := otherNames(o.d, string(at.Join(o.n)))
	if err != nil {
		return err
	}
	for _, a := range l {
		a, in := h.shown(a)
		if !in {
			continue
		}
		if why := refused(a); why != "" {
			return refusal(why)
		}
		if special(a) {
			return elsewhere(a)
		}
	}
	if o.f == nil {
		return nil
	}
	// The file itself, whatever it is called.
	for _, f := range refusedFiles {
		if h.is(o.st, f) {
			return refusal("Linux keeps its accounts or its identity in this file. Use People or the tools of the system for it.")
		}
	}
	for _, f := range h.specials() {
		if f == p || !h.is(o.st, f) {
			continue
		}
		// A link of the system that leads here is how the program finds the
		// file, so its test works. With any other name the program would be
		// shown the old content, and the test would prove nothing.
		if h.real(f) != p {
			return elsewhere(f)
		}
		o.as = f
	}
	return nil
}

func elsewhere(p string) error {
	return refusal("This is another name of “" + p + "”, which decides who gets in. Open it there.")
}

func (h *helper) is(st safefs.Info, p string) bool {
	now, err := os.Stat(h.at(p))
	if err != nil {
		return false
	}
	i, ok := identity(now)
	return ok && i.Same(st)
}

// identity names an object on the disk.
func identity(i fs.FileInfo) (safefs.Info, bool) {
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return safefs.Info{}, false
	}
	return safefs.Info{Dev: uint64(s.Dev), Ino: uint64(s.Ino)}, true //nolint:unconvert,gosec // the sizes differ between systems
}

// real is the place to which the links of a path lead.
func (h *helper) real(p string) string {
	d, n, err := safefs.Resolve(Name(h.at(p)))
	if err != nil {
		return ""
	}
	defer d.Close()
	at, err := d.Path()
	if err != nil {
		return ""
	}
	s, _ := h.shown(string(at.Join(n)))
	return s
}

// special: a mistake in this file could lock everybody out.
func special(p string) bool {
	for _, c := range checkers {
		if c.special == "" {
			continue
		}
		for _, f := range c.files {
			if p == f {
				return true
			}
		}
		for _, t := range c.trees {
			if within(p, t) {
				return true
			}
		}
	}
	return false
}

// specials are those files that exist now.
func (h *helper) specials() (out []string) {
	for _, c := range checkers {
		if c.special == "" {
			continue
		}
		out = append(out, c.files...)
		for _, t := range c.trees {
			l, _ := os.ReadDir(h.at(t))
			for _, e := range l {
				out = append(out, t+"/"+e.Name())
			}
		}
	}
	return out
}

// inRefusedTree compares the folder and all above it with the refused trees,
// which may be links to another disk, such as /var/lib/docker.
func inRefusedTree(d *safefs.Dir, root string) (bool, error) {
	dirs := paths.FromEnv()
	for _, t := range append([]string{dirs.State, dirs.Config, dirs.Lib, dirs.Run, "/var/lib/nova", "/etc/nova", "/usr/lib/nova"}, refusedTrees...) {
		if t == "" {
			continue
		}
		st, err := os.Stat(path.Join("/", root, t))
		if err != nil || !st.IsDir() {
			continue
		}
		i, ok := identity(st)
		if !ok {
			continue
		}
		if in, err := safefs.LiesIn(d, i); err != nil || in {
			return in, err
		}
	}
	return false, nil
}

// aboutOpened is about a file under the name whose rules count.
func (h *helper) aboutOpened(o *opened) protapi.About {
	a := h.about(o.path)
	if o.as != o.path {
		b := h.about(o.as)
		a.Checker, a.Special, a.Service = b.Checker, b.Special, b.Service
	}
	return a
}

// aliases calculates the other names of a path out of the list of mounts in
// the form of /proc/self/mountinfo. id is the mount in which the path lies.
func aliases(list, id, p string) ([]string, bool) {
	type mount struct{ id, dev, root, at string }
	var all []mount
	mine := -1
	for l := range strings.Lines(list) {
		w := strings.Fields(l)
		if len(w) < 6 {
			continue
		}
		m := mount{w[0], w[2], unescape(w[3]), unescape(w[4])}
		if m.id == id {
			mine = len(all)
		}
		all = append(all, m)
	}
	if mine < 0 || !within(p, strings.TrimSuffix(all[mine].at, "/")) {
		return nil, false
	}
	inside := path.Join(all[mine].root, strings.TrimPrefix(p, strings.TrimSuffix(all[mine].at, "/")))
	var out []string
	for _, m := range all {
		if m.dev != all[mine].dev || !within(inside, strings.TrimSuffix(m.root, "/")) {
			continue
		}
		if a := path.Join(m.at, strings.TrimPrefix(inside, strings.TrimSuffix(m.root, "/"))); a != p {
			out = append(out, a)
		}
	}
	return out, true
}

// unescape turns \040 and the like back into characters.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if c := s[i+1 : i+4]; strings.Trim(c, "01234567") == "" {
				b.WriteByte((c[0]-'0')<<6 | (c[1]-'0')<<3 | (c[2] - '0'))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
