// Package helpers runs language servers as guests with a budget (EDT-06).
//
// The worker speaks their protocol itself: the browser only sends texts and
// questions, and a helper can neither open files in the browser nor change
// any. What it proposes is shown to the person or applied by the editor.
package helpers

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
)

// Kind is a helper that NOVA knows.
type Kind struct {
	ID    string
	Title string // for sentences: "The TypeScript helper ..."
	Exts  []string
	// Need is the memory in MB that it usually takes for a small project.
	Need int
	// Package is fetched if the person agrees. Without one the helper must be
	// on the computer already.
	Package  *Package
	Node     bool     // needs Node.js
	Programs []string // names of programs on the computer
	Command  func(dir string) []string
	// Free helpers run tools of the language that write caches, so they are
	// not kept in the sandbox.
	Free bool
	Env  func(mb int) map[string]string
}

// Package is an archive of the npm registry. It is only unpacked; nothing in
// it is run while it is installed.
type Package struct {
	Version string
	Files   map[string]File // by processor, "" for all
}

type File struct {
	URL      string
	SHA512   string // base64, as the registry writes it
	Size     int64  // of the download
	Unpacked int64
}

func goLimit(mb int) map[string]string {
	// The collector of Go works harder before the kernel has to end it.
	return map[string]string{"GOMEMLIMIT": fmt.Sprintf("%dMiB", mb*8/10), "GOMAXPROCS": "2"}
}

const registry = "registry.npmjs.org"

// Kinds is the catalogue. New versions come with a new version of NOVA,
// together with their checksums.
var Kinds = []Kind{
	{ID: "typescript", Title: "TypeScript", Exts: []string{"ts", "tsx", "mts", "cts", "js", "jsx", "mjs", "cjs"}, Need: 150, Env: goLimit,
		Package: &Package{Version: "7.1.2", Files: map[string]File{
			"amd64": {"https://registry.npmjs.org/@typescript/typescript-linux-x64/-/typescript-linux-x64-7.1.2.tgz", "LSv/JtN5OWFCbptROBUlqgGaYF1f7oF8jDCvrZiGIUQJZZEfCWI6QPVzV3L/o8at0PavPSzrjVhfUPdpJvg0cg==", 10_800_000, 30_682_668},
			"arm64": {"https://registry.npmjs.org/@typescript/typescript-linux-arm64/-/typescript-linux-arm64-7.1.2.tgz", "zq0kYEeJC23DfgGqh8muxOJEAhNxbWpsHpjz1iSex7sO7mX5tGZsLPmIGQO7IkJPQYNLxSQRX4FHpvH094uT1w==", 10_239_631, 29_158_964},
		}},
		Command: func(d string) []string { return []string{filepath.Join(d, "lib", "tsc"), "--lsp", "--stdio"} }},
	{ID: "python", Title: "Python", Exts: []string{"py", "pyi"}, Need: 260, Node: true,
		Package: &Package{Version: "1.1.414", Files: map[string]File{
			"": {"https://registry.npmjs.org/pyright/-/pyright-1.1.414.tgz", "FPZZb51jepDX4eP7TEYDeNFtmE3WgwkkEcJpvH3/QmUSsj0EAy3LXu+xB4T/FWDejtsXlCfFr/rbWFjwuwuXww==", 4_226_827, 20_000_000},
		}},
		Command: func(d string) []string { return []string{filepath.Join(d, "langserver.index.js"), "--stdio"} }},
	{ID: "go", Title: "Go", Exts: []string{"go"}, Need: 300, Programs: []string{"gopls"}, Free: true, Env: goLimit, Command: func(string) []string { return nil }},
	{ID: "rust", Title: "Rust", Exts: []string{"rs"}, Need: 700, Programs: []string{"rust-analyzer"}, Free: true, Command: func(string) []string { return nil }},
	{ID: "c", Title: "C and C++", Exts: []string{"c", "h", "cc", "cpp", "cxx", "hpp"}, Need: 200, Programs: []string{"clangd"}, Free: true, Command: func(string) []string { return []string{"--background-index=false"} }},
}

func kindOf(id string) (Kind, error) {
	for _, k := range Kinds {
		if k.ID == id {
			return k, nil
		}
	}
	return Kind{}, fault.Invalid("kind", "This helper is not known.")
}

// languageID is what the protocol calls the language of a file.
func languageID(path string) string {
	e := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	switch e {
	case "ts", "mts", "cts":
		return "typescript"
	case "tsx":
		return "typescriptreact"
	case "js", "mjs", "cjs":
		return "javascript"
	case "jsx":
		return "javascriptreact"
	case "py", "pyi":
		return "python"
	case "rs":
		return "rust"
	case "cc", "cpp", "cxx", "hpp":
		return "cpp"
	case "h":
		return "c"
	}
	return e
}

func (k Kind) file() (File, bool) {
	if k.Package == nil {
		return File{}, false
	}
	f, ok := k.Package.Files[runtime.GOARCH]
	if !ok {
		f, ok = k.Package.Files[""]
	}
	if ok && runtime.GOOS != "linux" && k.Package.Files[""].URL == "" {
		return File{}, false // the packages with programs are for Linux
	}
	return f, ok
}

// store is where installed helpers lie.
type store struct {
	root   string
	client *http.Client
	hosts  []string
}

func newStore() store {
	home, _ := os.UserHomeDir()
	root := filepath.Join(home, ".local", "share", "nova", "helpers")
	if d := os.Getenv("NOVA_DEV_ROOT"); d != "" {
		root = filepath.Join(d, "helpers")
	}
	return store{root, &http.Client{Timeout: 15 * time.Minute}, []string{registry}}
}

func (s store) dir(k Kind) string { return filepath.Join(s.root, k.ID+"-"+k.Package.Version) }

func (s store) has(k Kind) bool {
	if k.Package == nil {
		return false
	}
	_, err := os.Stat(k.Command(s.dir(k))[0])
	return err == nil
}

func notFetched(err error) error {
	return fault.Spec("EDT-06-E2").WithStatus(502).WithDetail(err.Error()).WithWork("Colours and simple completion still work.")
}

// install fetches a helper, compares it with the checksum that NOVA brings,
// and unpacks it. There is never a half one under its name.
func (s store) install(ctx context.Context, k Kind, step func(done, total int64)) error {
	f, ok := k.file()
	if !ok {
		return fault.New(409, "EDT-NO-HELPER", "There is no "+k.Title+" helper that NOVA could install on this computer.", "Install it yourself; NOVA then finds it.")
	}
	if s.has(k) {
		return nil
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.root, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	at := filepath.Join(tmp, "a.tgz")
	if err := s.fetch(ctx, f, at, step); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return notFetched(err)
	}
	dir := filepath.Join(tmp, "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	to, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer to.Close()
	a, err := os.Open(at)
	if err != nil {
		return err
	}
	defer a.Close()
	if err := unpack.TarGz(a, to, 1, unpack.Limits{Bytes: 4 * f.Unpacked, Files: 20_000}); err != nil {
		return notFetched(err)
	}
	if !k.Node {
		if err := os.Chmod(k.Command(dir)[0], 0o755); err != nil {
			return notFetched(err)
		}
	}
	if err := os.Rename(dir, s.dir(k)); err != nil && !s.has(k) {
		return err
	}
	// Older versions are not needed any more.
	if l, err := filepath.Glob(filepath.Join(s.root, k.ID+"-*")); err == nil {
		for _, p := range l {
			if p != s.dir(k) {
				_ = os.RemoveAll(p)
			}
		}
	}
	return nil
}

func (s store) allowed(u *url.URL) error {
	if u.Scheme != "https" || !slices.Contains(s.hosts, u.Host) {
		return fmt.Errorf("%s is not the expected source", u.Host)
	}
	return nil
}

func (s store) fetch(ctx context.Context, f File, to string, step func(done, total int64)) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	if err := s.allowed(r.URL); err != nil {
		return err
	}
	r.Header.Set("User-Agent", "nova-desktop")
	c := *s.client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirections")
		}
		return s.allowed(r.URL)
	}
	a, err := c.Do(r)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", r.URL.Host, a.Status)
	}
	o, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer o.Close()
	sum := sha512.New()
	limit := f.Size + f.Size/4 + 1<<20
	buf := make([]byte, 128<<10)
	for n := int64(0); ; {
		m, err := a.Body.Read(buf)
		if n += int64(m); n > limit {
			return errors.New("the download is larger than it should be")
		}
		sum.Write(buf[:m])
		if _, err := o.Write(buf[:m]); err != nil {
			return err
		}
		step(n, f.Size)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if base64.StdEncoding.EncodeToString(sum.Sum(nil)) != f.SHA512 {
		return errors.New("the download does not have the expected checksum")
	}
	return o.Close()
}

// program finds a helper that is on the computer already.
func program(k Kind, bins []string) string {
	home, _ := os.UserHomeDir()
	dirs := append(slices.Clone(bins), filepath.Join(home, "go", "bin"), filepath.Join(home, ".cargo", "bin"), filepath.Join(home, ".local", "bin"), "/usr/local/bin", "/usr/local/go/bin", "/usr/bin", "/opt/homebrew/bin")
	for _, n := range k.Programs {
		if p := find(n, dirs); p != "" {
			return p
		}
	}
	return ""
}

func find(name string, dirs []string) string {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func node(bins []string) string {
	return find("node", append(slices.Clone(bins), "/usr/local/bin", "/usr/bin", "/opt/homebrew/bin"))
}
