package builder

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	foldersMax   = 20 // that are suggested
	foldersDeep  = 6
	keyFileMax   = 64 << 10
	resultsNames = 1_000_000
)

// packer makes an archive of a folder that nobody changes any more: always
// the same order and no times, so that equal results are equal archives.
type packer struct {
	root string
	// runtimes are places of the languages. A link of an environment of
	// Python into them is left out; relocate.Relocate makes it again.
	runtimes []string
	// places are names of the same folder, for links with absolute paths: what
	// the link says, and where that lies.
	places [][2]string
	// clean leaves secrets and the history of the repository out.
	clean bool

	list  []entry
	left  []string
	files int
	bytes int64
}

type entry struct {
	name string // below root
	info fs.FileInfo
	link string
}

// collect reads all names and decides about each one before anything is sent.
func (k *packer) collect() error {
	return k.walk("", false)
}

// packages reports whether below this folder lie the packages of others, where
// a file that looks like a secret belongs to the package.
func packages(dir, name string) bool {
	if name == "node_modules" {
		return true
	}
	_, err := os.Lstat(filepath.Join(dir, "pyvenv.cfg"))
	return err == nil
}

func (k *packer) walk(rel string, foreign bool) error {
	dir := filepath.Join(k.root, rel)
	l, err := os.ReadDir(dir) // in the order of names
	if errors.Is(err, fs.ErrPermission) {
		if os.Chmod(dir, 0o700) == nil { //nolint:gosec // the folder belongs to this build
			l, err = os.ReadDir(dir)
		}
	}
	if err != nil {
		return err
	}
	for _, e := range l {
		name := path.Join(rel, e.Name())
		full := filepath.Join(k.root, name)
		i, err := e.Info()
		if err != nil {
			return err
		}
		if k.clean && e.Name() == ".git" {
			continue
		}
		if len(k.list) >= resultsNames {
			return fault.New(422, "BUILD-LARGE", "The result has more than a million files.", "Leave folders out that the program does not need.")
		}
		x := entry{name: name, info: i}
		switch {
		case i.IsDir():
			k.list = append(k.list, x)
			if err := k.walk(name, foreign || packages(full, e.Name())); err != nil {
				return err
			}
			continue
		case i.Mode()&fs.ModeSymlink != 0:
			var keep bool
			if x.link, keep, err = k.target(name); err != nil {
				return err
			}
			if !keep {
				continue
			}
		case i.Mode().IsRegular():
			if k.clean && !foreign && secret(full, e.Name(), i.Size()) {
				k.left = append(k.left, name)
				continue
			}
			k.files++
			k.bytes += i.Size()
		default: // a socket or a pipe that a program left behind
			continue
		}
		k.list = append(k.list, x)
	}
	return nil
}

func below(p, dir string) (rest string, ok bool) {
	if p == dir {
		return ".", true
	}
	return strings.CutPrefix(p, dir+"/")
}

// target returns what a link says in the archive: always relative, and always
// to a place inside. The receiver refuses ".." behind a name, so such a target
// is written in its plain form.
func (k *packer) target(name string) (string, bool, error) {
	full := filepath.Join(k.root, name)
	to, err := os.Readlink(full)
	if err != nil {
		return "", false, err
	}
	if !k.clean { // the store: a link that does not fit is not worth an error
		_, ok := below(path.Join(path.Dir(full), to), k.root)
		return to, ok && plainLink(to) && !path.IsAbs(to), nil
	}
	refuse := fault.New(422, "BUILD-LINK", "The result contains a link that leads out of it, so it was not used.", "Remove the link, or choose the folder of the application so that it contains everything.").WithDetail(name + " → " + to)
	root, err := filepath.EvalSymlinks(k.root)
	if err != nil {
		return "", false, err
	}
	at := path.Dir(filepath.Join(root, name))
	// bin/python of an environment
	language := func(p string) bool {
		_, err := os.Lstat(filepath.Join(filepath.Dir(filepath.Dir(full)), "pyvenv.cfg"))
		return err == nil && slices.ContainsFunc(k.runtimes, func(r string) bool { _, ok := below(p, r); return ok })
	}
	if path.IsAbs(to) {
		clean := path.Clean(to)
		if language(clean) {
			return "", false, nil
		}
		moved := false
		for _, p := range k.places {
			if rest, ok := below(clean, p[0]); ok {
				clean, moved = path.Join(p[1], rest), true
				break
			}
		}
		if !moved {
			return "", false, refuse
		}
		to = clean
	} else if plainLink(to) {
		// Links before the last name of the path are none: walk goes only into
		// real folders. So the text says where it leads.
		if _, ok := below(path.Join(at, to), root); ok {
			if real, err := filepath.EvalSymlinks(full); err == nil {
				if _, ok := below(real, root); !ok && !language(real) {
					return "", false, refuse
				}
			}
			return to, true, nil
		}
		return "", false, refuse
	} else {
		to = at + "/" + to
	}
	real, err := filepath.EvalSymlinks(to)
	if err != nil {
		// It leads nowhere. Without the target its way cannot be judged.
		return "", false, nil //nolint:nilerr // a broken link is not needed
	}
	if _, ok := below(real, root); !ok {
		return "", false, refuse
	}
	r, err := filepath.Rel(at, real)
	return r, err == nil, err
}

// plainLink: ".." stands only at the beginning.
func plainLink(to string) bool {
	down := false
	for p := range strings.SplitSeq(to, "/") {
		if p == ".." && down {
			return false
		}
		down = down || p != ".." && p != "." && p != ""
	}
	return to != ""
}

// secret recognises files that do not belong into a release (DEP-18).
func secret(full, name string, size int64) bool {
	n := strings.ToLower(name)
	if n == ".env" || strings.HasPrefix(n, ".env.") || strings.HasPrefix(n, ".env-") || n == ".envrc" {
		switch filepath.Ext(n) {
		case ".example", ".sample", ".template", ".dist", ".defaults":
			return false
		}
		return true
	}
	switch n {
	case ".netrc", "_netrc", ".pypirc", ".git-credentials", ".pgpass", ".htpasswd", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519":
		return true
	case ".npmrc", ".yarnrc", ".yarnrc.yml":
		b := beginning(full)
		return bytes.Contains(b, []byte("_auth")) || bytes.Contains(b, []byte("_password")) || bytes.Contains(b, []byte("AuthToken"))
	}
	switch filepath.Ext(n) {
	case ".p12", ".pfx", ".jks", ".keystore", ".ppk", ".kdbx":
		return true
	case ".pem", ".key", ".crt", ".cer", "":
		return size <= keyFileMax && bytes.Contains(beginning(full), []byte("PRIVATE KEY-----"))
	}
	return false
}

func beginning(full string) []byte {
	f, err := openFile(full)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, keyFileMax))
	return b
}

// openFile also opens a file that the build has closed for itself.
func openFile(full string) (*os.File, error) {
	f, err := os.Open(full)
	if errors.Is(err, fs.ErrPermission) && os.Chmod(full, 0o600) == nil { //nolint:gosec // the file belongs to this build
		return os.Open(full)
	}
	return f, err
}

// shrink keeps only what this build has used, if the store is too large, and
// nothing if that is still too much.
func (k *packer) shrink(limit int64, began time.Time) {
	if k.bytes <= limit {
		return
	}
	k.list = slices.DeleteFunc(k.list, func(e entry) bool {
		if !e.info.Mode().IsRegular() || !usedAt(e.info).Before(began) {
			return false
		}
		k.files--
		k.bytes -= e.info.Size()
		return true
	})
	if k.bytes > limit {
		k.list, k.files, k.bytes = nil, 0, 0
	}
}

func (k *packer) write(w io.Writer) error {
	t := tar.NewWriter(w)
	for _, e := range k.list {
		h := &tar.Header{Name: e.name, Mode: 0o644, Format: tar.FormatPAX}
		switch {
		case e.info.IsDir():
			h.Typeflag, h.Name, h.Mode = tar.TypeDir, e.name+"/", 0o755
		case e.link != "":
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, e.link, 0o777
		default:
			h.Typeflag, h.Size = tar.TypeReg, e.info.Size()
			if e.info.Mode()&0o111 != 0 {
				h.Mode = 0o755
			}
		}
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		f, err := openFile(filepath.Join(k.root, e.name))
		if err != nil {
			return err
		}
		_, err = io.Copy(t, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return t.Close()
}

// pages finds the folder of a static site and proves that it has a start page.
func pages(app, output string) (string, error) {
	dir, err := inside(app, output)
	if err == nil {
		if st, serr := os.Stat(filepath.Join(dir, "index.html")); serr == nil && st.Mode().IsRegular() {
			return dir, nil
		}
	}
	return "", fault.Spec("DEP-18-E1").With("folder", output).With("folders", folders(app))
}

// folders lists where a start page lies, the shortest way first.
func folders(app string) []string {
	out := []string{}
	_ = filepath.WalkDir(app, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a folder that cannot be read is no candidate
		}
		rel, _ := filepath.Rel(app, p)
		if e.IsDir() {
			if n := e.Name(); p != app && (n == "node_modules" || n == ".git" || n == ".venv") || strings.Count(rel, "/") >= foldersDeep {
				return fs.SkipDir
			}
			return nil
		}
		if e.Name() == "index.html" && e.Type().IsRegular() {
			out = append(out, filepath.ToSlash(filepath.Dir(rel)))
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b string) int {
		if d := strings.Count(a, "/") - strings.Count(b, "/"); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	for i := range out {
		if out[i] == "." {
			out[i] = "" // the folder of the application itself, as in Plan.Output
		}
	}
	return out[:min(len(out), foldersMax)]
}
