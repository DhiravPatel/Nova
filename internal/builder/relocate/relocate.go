// Package relocate corrects what an environment of Python (venv) knows about
// its own place. The Builder makes it at one place, and the worker runs it at
// another. Everything else in a release has no absolute paths.
package relocate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	fileMax    = 4 << 20 // of a script or a list
	shebangMax = 127     // the shortest limit of a kernel
	marker     = "pyvenv.cfg"
)

var usual = regexp.MustCompile(`^/[\p{L}\p{N}._/@+,:=~-]*$`)

// ErrPath: a path has characters that scripts cannot carry.
var ErrPath = errors.New("relocate: a path has unusual characters")

// Relocate replaces the path from by to in all environments of Python below
// dir: in pyvenv.cfg, in the first line of programs, in the scripts for
// activation and in lists of further folders. from and to are absolute. dir is
// where the files lie now; that may be to, but need not.
//
// If from holds the language itself, the links to its program, which an archive
// of the Builder leaves out, are made again. So a worker calls it twice:
//
//	relocate.Relocate(dir, builder.AppDir(plan), dir)
//	relocate.Relocate(dir, builder.RuntimeDir("python"), folderOfPython)
//
// It may be repeated. It never follows a link out of dir, so that dir may
// contain foreign files.
func Relocate(dir, from, to string) error {
	from, to = path.Clean(from), path.Clean(to)
	if !usual.MatchString(from) || !usual.MatchString(to) || from == "/" || to == "/" {
		return ErrPath
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var found []string
	err = fs.WalkDir(root.FS(), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (e.Name() == "node_modules" || e.Name() == ".git") {
			return fs.SkipDir
		}
		if e.Name() == marker && e.Type().IsRegular() {
			found = append(found, path.Dir(p))
		}
		return nil
	})
	if err != nil {
		return err
	}
	m := mover{root: root, from: from, to: to}
	for _, v := range found {
		if err := m.environment(v); err != nil {
			return fmt.Errorf("%s: %w", v, err)
		}
	}
	return nil
}

type mover struct {
	root     *os.Root
	from, to string
}

func (m mover) environment(v string) error {
	cfg, err := m.read(path.Join(v, marker))
	if err != nil {
		return err
	}
	if err := m.change(path.Join(v, marker), m.text); err != nil {
		return err
	}
	bin := path.Join(v, "bin")
	l, err := m.list(bin)
	if err != nil {
		return err
	}
	for _, e := range l {
		p := path.Join(bin, e.Name())
		if e.Type()&fs.ModeSymlink != 0 {
			if err := m.link(p); err != nil {
				return err
			}
			continue
		}
		how := m.shebang
		if n := strings.ToLower(e.Name()); strings.HasPrefix(n, "activate") {
			how = m.text
		}
		if e.Type().IsRegular() {
			if err := m.change(p, how); err != nil {
				return err
			}
		}
	}
	if err := m.program(v, cfg); err != nil {
		return err
	}
	return m.packages(v)
}

// packages corrects the lists of folders and the origin of packages that were
// installed from a folder.
func (m mover) packages(v string) error {
	for _, lib := range []string{"lib", "lib64"} {
		l, err := m.list(path.Join(v, lib))
		if err != nil {
			return err
		}
		for _, py := range l {
			if !py.IsDir() || !strings.HasPrefix(py.Name(), "python") {
				continue
			}
			site := path.Join(v, lib, py.Name(), "site-packages")
			l, err := m.list(site)
			if err != nil {
				return err
			}
			for _, e := range l {
				p := path.Join(site, e.Name())
				switch {
				case e.IsDir() && strings.HasSuffix(e.Name(), ".dist-info"):
					p = path.Join(p, "direct_url.json")
				case e.Type().IsRegular() && (strings.HasSuffix(p, ".pth") || strings.HasSuffix(p, ".egg-link") || strings.HasPrefix(e.Name(), "__editable__")):
				default:
					continue
				}
				if err := m.change(p, m.text); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// list of a real folder; one that is missing or a link is empty.
func (m mover) list(p string) ([]fs.DirEntry, error) {
	if st, err := m.root.Lstat(p); err != nil || !st.IsDir() {
		return nil, nil //nolint:nilerr // see above
	}
	return fs.ReadDir(m.root.FS(), p)
}

func (m mover) read(p string) ([]byte, error) {
	f, err := m.root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, fileMax))
}

// change replaces a file completely or not at all.
func (m mover) change(p string, how func([]byte) []byte) error {
	st, err := m.root.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() >= fileMax {
		return nil //nolint:nilerr // nothing to correct here
	}
	b, err := m.read(p)
	if err != nil {
		return err
	}
	n := how(b)
	if bytes.Equal(n, b) {
		return nil
	}
	tmp := p + ".nova-new"
	_ = m.root.Remove(tmp)
	f, err := m.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = f.Write(n)
	if err = errors.Join(err, f.Close()); err == nil {
		err = m.root.Rename(tmp, p)
	}
	if err != nil {
		_ = m.root.Remove(tmp)
	}
	return err
}

func part(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-/", c) >= 0
}

// text replaces the path where it stands as a whole name.
func (m mover) text(b []byte) []byte {
	if m.from == m.to {
		return b
	}
	var out []byte
	from := []byte(m.from)
	at := 0
	for {
		i := bytes.Index(b[at:], from)
		if i < 0 {
			break
		}
		i += at
		end := i + len(from)
		out = append(out, b[at:i]...)
		// "/a" is neither in "/x/a" nor in "/ab". "file:///a" is meant.
		if i > 0 && part(b[i-1]) && !bytes.HasSuffix(b[:i], []byte("://")) || end < len(b) && b[end] != '/' && part(b[end]) {
			out = append(out, from...)
		} else {
			out = append(out, m.to...)
		}
		at = end
	}
	if out == nil {
		return b
	}
	return append(out, b[at:]...)
}

// shebang corrects the interpreter of a program. A path that is too long for
// the kernel gets the form that pip uses in such a case: a line that is a
// command for the shell and a text for Python.
func (m mover) shebang(b []byte) []byte {
	if !bytes.HasPrefix(b, []byte("#!")) {
		return b
	}
	line, rest, _ := bytes.Cut(b, []byte("\n"))
	if string(line) == "#!/bin/sh" && bytes.HasPrefix(rest, []byte("'''exec' ")) {
		second, rest, _ := bytes.Cut(rest, []byte("\n"))
		return slices.Concat(line, []byte("\n"), m.text(second), []byte("\n"), rest)
	}
	n := m.text(line)
	if len(n) <= shebangMax || bytes.Equal(n, line) {
		return slices.Concat(n, b[len(line):])
	}
	program, arg, _ := strings.Cut(strings.TrimSpace(string(n[2:])), " ")
	if arg != "" {
		arg = " " + arg
	}
	return slices.Concat([]byte("#!/bin/sh\n'''exec' \""+program+"\""+arg+" \"$0\" \"$@\"\n' '''\n"), rest)
}

func (m mover) link(p string) error {
	to, err := m.root.Readlink(p)
	if err != nil {
		return err
	}
	n := string(m.text([]byte(to)))
	if n == to {
		return nil
	}
	if err := m.root.Remove(p); err != nil {
		return err
	}
	return m.root.Symlink(n, p)
}

// program makes the links to Python again.
func (m mover) program(v string, cfg []byte) error {
	home, version := "", ""
	for l := range strings.Lines(string(cfg)) {
		k, x, _ := strings.Cut(l, "=")
		switch strings.TrimSpace(k) {
		case "home":
			home = strings.TrimSpace(x)
		case "version", "version_info":
			if f := strings.SplitN(strings.TrimSpace(x), ".", 3); len(f) > 1 {
				version = f[0] + "." + f[1]
			}
		}
	}
	// cfg is the file as it was. After a repeated call home is new already.
	moved := string(m.text([]byte(home)))
	if home == "" || !strings.HasPrefix(moved+"/", m.to+"/") {
		return nil
	}
	names := []string{"python3", "python"}
	if regexp.MustCompile(`^3\.[0-9]{1,3}$`).MatchString(version) {
		names = append(names, "python"+version)
	}
	for _, n := range names {
		p := path.Join(v, "bin", n)
		if _, err := m.root.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := m.root.MkdirAll(path.Join(v, "bin"), 0o755); err != nil {
			return err
		}
		if err := m.root.Symlink(moved+"/python3", p); err != nil {
			return err
		}
	}
	return nil
}
