package broker

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	maxSource  = 4 << 30
	maxEntries = 300_000
	maxFile    = 1 << 20 // of a build file or an ignore list
)

// parcel is the source of a build: the archive as Core sent it, in a file
// without a name in the broker's own temporary folder. The engine gets a new
// archive with only the application's folder, without what the ignore list
// names, and only with files, folders and links.
type parcel struct {
	f         *os.File
	dir, file string
	build     []byte // content of the build file
	ignore    []ignored
}

func receive(r io.Reader, size int64, dir, file string) (p *parcel, err error) {
	if size <= 0 || size > maxSource {
		return nil, fault.Invalid("size", "The source has to be smaller than 4 GB.")
	}
	f, err := os.CreateTemp("", "nova-source-")
	if err != nil {
		return nil, err
	}
	_ = os.Remove(f.Name())
	p = &parcel{f: f, dir: dir, file: path.Clean(file)}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	if _, err = io.CopyN(f, r, size); errors.Is(err, io.EOF) {
		return nil, fault.New(422, "DEP-SOURCE", "The source did not arrive completely.", "Try again.")
	} else if err != nil {
		return nil, err
	}
	return p, p.look()
}

func (p *parcel) Close() error { return p.f.Close() }

// each walks through the archive. The names are clean, relative to the folder
// of the application, and never lead through a link.
func (p *parcel) each(fn func(h *tar.Header, r io.Reader) error) error {
	bad := func(what, name string) error {
		return fault.New(422, "DEP-SOURCE", "The source has an entry that cannot be used.", "Remove it from the repository.").With("why", what).WithDetail(name)
	}
	if _, err := p.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	seen := map[string]byte{} // kind of each entry
	t := tar.NewReader(p.f)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fault.New(422, "DEP-SOURCE", "The source is not a readable archive.", "Try again.").WithDetail(err.Error())
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // git notes the commit there
			continue
		}
		name := path.Clean(h.Name)
		if h.Name == "" || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.ContainsRune(h.Name, 0) {
			return bad("name", h.Name)
		}
		if name == "." {
			continue
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
		default: // devices, pipes, second names
			return bad("kind", h.Name)
		}
		if old, twice := seen[name]; twice && (old != tar.TypeDir || h.Typeflag != tar.TypeDir) {
			return bad("twice", h.Name)
		}
		for d := path.Dir(name); d != "."; d = path.Dir(d) {
			if k, ok := seen[d]; ok && k != tar.TypeDir {
				return bad("link", h.Name)
			}
		}
		if seen[name] = h.Typeflag; len(seen) > maxEntries {
			return bad("many", h.Name)
		}
		if p.dir != "" {
			var in bool
			if name, in = strings.CutPrefix(name, path.Clean(p.dir)+"/"); !in {
				continue
			}
		}
		n := &tar.Header{Typeflag: h.Typeflag, Name: name, Size: h.Size, Mode: h.Mode & 0o777, ModTime: h.ModTime}
		switch h.Typeflag {
		case tar.TypeDir:
			n.Name += "/"
		case tar.TypeSymlink:
			n.Linkname = h.Linkname
		}
		if err := fn(n, t); err != nil {
			return err
		}
	}
}

func (p *parcel) look() error {
	var general, special []byte
	found, own := false, false
	err := p.each(func(h *tar.Header, r io.Reader) error {
		var to *[]byte
		switch h.Name {
		case p.file:
			to, found = &p.build, true
		case p.file + ".dockerignore": // goes before the general one
			to, own = &special, true
		case ".dockerignore":
			to = &general
		default:
			return nil
		}
		if h.Typeflag != tar.TypeReg || h.Size > maxFile {
			return fault.New(422, "DEP-BUILD-FILE", "The build file and its ignore list have to be ordinary files below 1 MB.", "Change them in the repository.").With("file", h.Name)
		}
		b, err := io.ReadAll(r)
		*to = b
		return err
	})
	if err != nil {
		return err
	}
	if !found {
		return fault.New(422, "DEP-NO-BUILD-FILE", "The build file is not in this version of the project.", "Check its name and the folder of the application.").With("file", p.file).With("dir", p.dir)
	}
	if err := foreignFrontend(p.build); err != nil {
		return err
	}
	if own {
		general = special
	}
	p.ignore, err = ignoreList(general)
	return err
}

// pack writes the archive for the engine.
func (p *parcel) pack(w io.Writer) error {
	t := tar.NewWriter(w)
	err := p.each(func(h *tar.Header, r io.Reader) error {
		if n := strings.TrimSuffix(h.Name, "/"); n != p.file && isIgnored(p.ignore, n) {
			return nil
		}
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		_, err := io.Copy(t, r)
		return err
	})
	return errors.Join(err, t.Close())
}

// BuildKit lets a build file name another program that reads it ("syntax").
// That program could go around the separation of the stores, so only the
// usual one is accepted. This looks a little wider than BuildKit does: every
// comment before the first instruction counts.
var (
	syntaxLine = regexp.MustCompile(`(?i)^\s*(?:#|//)\s*syntax\s*=\s*(\S*)`)
	usual      = regexp.MustCompile(`^(?:docker\.io/)?docker/dockerfile(?::[A-Za-z0-9._-]+)?(?:@sha256:[0-9a-f]{64})?$`)
)

func foreignFrontend(b []byte) error {
	refuse := func(name string) error {
		return fault.New(422, "DEP-BUILD-SYNTAX", "This build file wants to be read by another program.", "Use docker/dockerfile, or remove the line with syntax.").With("syntax", name)
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '{' {
		return refuse("json")
	}
	for l := range strings.Lines(string(b)) {
		t := strings.TrimSpace(l)
		if m := syntaxLine.FindStringSubmatch(l); m != nil {
			if !usual.MatchString(m[1]) {
				return refuse(m[1])
			}
			continue
		}
		if t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "//") {
			break
		}
	}
	return nil
}

// ---- .dockerignore ---------------------------------------------------------

// The engine applies the ignore list only for its own command line, so NOVA
// does it, by the documented rules: the last line that fits decides, "!" takes
// back, and what fits a folder fits everything in it.
type ignored struct {
	back bool
	expr *regexp.Regexp
}

func ignoreList(b []byte) (out []ignored, err error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	for l := range strings.Lines(string(b)) {
		if strings.HasPrefix(l, "#") {
			continue
		}
		l = strings.TrimSpace(l)
		var x ignored
		if l, x.back = strings.CutPrefix(l, "!"); x.back {
			l = strings.TrimSpace(l)
		}
		if l == "" {
			continue
		}
		if l = path.Clean(l); len(l) > 1 {
			l = strings.TrimPrefix(l, "/")
		}
		if x.expr, err = ignoreExpr(l); err != nil || len(out) >= 10_000 {
			return nil, fault.New(422, "DEP-IGNORE-LIST", "The ignore list has a line that cannot be read.", "Correct it in the repository.").WithDetail(l)
		}
		out = append(out, x)
	}
	return out, nil
}

func ignoreExpr(p string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString(`(?s)^`)
	for i := 0; i < len(p); i++ {
		switch c := p[i]; c {
		case '*':
			if i+1 >= len(p) || p[i+1] != '*' {
				b.WriteString(`[^/]*`)
				continue
			}
			if i++; i+1 < len(p) && p[i+1] == '/' {
				i++
			}
			if i+1 >= len(p) {
				b.WriteString(`.*`)
			} else {
				b.WriteString(`(?:.*/)?`)
			}
		case '?':
			b.WriteString(`[^/]`)
		case '[':
			n := strings.IndexByte(p[i:], ']')
			if n < 0 {
				return nil, errors.New("a bracket is not closed")
			}
			b.WriteString(p[i : i+n+1])
			i += n
		case '\\':
			if i++; i >= len(p) {
				return nil, errors.New("nothing behind the last sign")
			}
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
		default:
			if c < 0x80 {
				b.WriteString(regexp.QuoteMeta(p[i : i+1]))
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteString(`$`)
	return regexp.Compile(b.String())
}

func isIgnored(l []ignored, name string) (out bool) {
	for _, x := range l {
		if x.back != out {
			continue // it would change nothing
		}
		for n := name; n != "."; n = path.Dir(n) {
			if x.expr.MatchString(n) {
				out = !x.back
				break
			}
		}
	}
	return out
}
