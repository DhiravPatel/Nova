package rt

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/run/unpack"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Keys of the people who release Node.js, from github.com/nodejs/release-keys,
// compared with the list in the readme of nodejs/node.
//
//go:embed node-keys.asc
var nodeKeys []byte

// Reasons why an installation is refused.
var (
	ErrChecksum  = errors.New("the checksum does not match")
	ErrSignature = errors.New("the signature does not match")
	ErrNoBuild   = errors.New("no build for this processor")
	ErrNoSpace   = errors.New("not enough space")
	ErrNetwork   = errors.New("the download failed")
)

// LibraryError: a library of the system is missing.
type LibraryError struct{ Library string }

func (e LibraryError) Error() string { return "missing library " + e.Library }

// Installed is one version on this server.
type Installed struct {
	Lang    string `json:"lang"`
	Version string `json:"version"`
	Path    string `json:"path"`             // folder with the programs
	System  bool   `json:"system,omitempty"` // belongs to the operating system
	Size    int64  `json:"size,omitempty"`   // on the disk
	Source  string `json:"source,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	At      string `json:"at,omitempty"`
}

// Store is the folder with the versions of one account.
type Store struct {
	Root      string
	Catalogue Catalogue
	// Client and Hosts are replaced by tests.
	Client *http.Client
	Hosts  []string
	Keys   []byte

	mu   sync.Mutex
	busy map[string]*sync.Mutex
	sys  []Installed
	sysT time.Time
}

// hosts are the only places that anything is downloaded from.
var hosts = []string{"nodejs.org", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}

func New(root string) *Store {
	s := &Store{Root: root, Catalogue: Built(), Hosts: hosts, Keys: nodeKeys, busy: map[string]*sync.Mutex{}}
	s.Client = &http.Client{Timeout: 30 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 60 * time.Second}}
	// What a refresh has found is kept, but never replaces a checksum that
	// NOVA brought along.
	var extra Catalogue
	if b, err := os.ReadFile(filepath.Join(root, "newer.json")); err == nil && json.Unmarshal(b, &extra) == nil {
		s.merge(extra)
	}
	return s
}

func (s *Store) merge(c Catalogue) {
	for i := range s.Catalogue.Languages {
		l := &s.Catalogue.Languages[i]
		n, _ := c.Language(l.ID)
		for _, r := range n.Versions {
			if _, known := l.Find(r.Version); known {
				continue
			}
			a, _ := ParseVersion(r.Version)
			for j := range l.Versions {
				if b, _ := ParseVersion(l.Versions[j].Version); b[0] == a[0] && b.Compare(a) < 0 {
					l.Versions[j].Recommended = false
				} else if b[0] == a[0] {
					r.Recommended = false
				}
			}
			l.Versions = append(l.Versions, r)
		}
		slices.SortFunc(l.Versions, func(a, b Release) int {
			x, _ := ParseVersion(a.Version)
			y, _ := ParseVersion(b.Version)
			return y.Compare(x)
		})
	}
}

func (s *Store) get(ctx context.Context, address string) (*http.Response, error) {
	check := func(u *url.URL) error {
		if u.Scheme != "https" || !slices.Contains(s.Hosts, u.Host) {
			return fmt.Errorf("%w: %s is not an official source", ErrNetwork, u.Host)
		}
		return nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if err := check(r.URL); err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "nova-desktop")
	c := *s.Client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirections")
		}
		return check(r.URL)
	}
	a, err := c.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	if a.StatusCode != http.StatusOK {
		a.Body.Close()
		return nil, fmt.Errorf("%w: %s answered %s", ErrNetwork, r.URL.Host, a.Status)
	}
	return a, nil
}

func (s *Store) text(ctx context.Context, address string, limit int64) ([]byte, error) {
	a, err := s.get(ctx, address)
	if err != nil {
		return nil, err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: the answer is too long", ErrNetwork)
	}
	return b, nil
}

// signedSums fetches the list of checksums of a Node.js version and returns
// it only if a release key has signed it.
func (s *Store) signedSums(ctx context.Context, version string) (map[string]string, error) {
	b, err := s.text(ctx, "https://nodejs.org/dist/v"+version+"/SHASUMS256.txt.asc", 256<<10)
	if err != nil {
		return nil, err
	}
	return s.checkSums(b)
}

func (s *Store) checkSums(b []byte) (map[string]string, error) {
	var ring openpgp.EntityList
	// The file holds several keys, one after the other.
	for p := range strings.SplitAfterSeq(string(s.Keys), "-----END PGP PUBLIC KEY BLOCK-----") {
		if !strings.Contains(p, "BEGIN") {
			continue
		}
		l, err := openpgp.ReadArmoredKeyRing(strings.NewReader(p))
		if err != nil {
			return nil, err
		}
		ring = append(ring, l...)
	}
	block, _ := clearsign.Decode(b)
	if block == nil {
		return nil, ErrSignature
	}
	if _, err := block.VerifySignature(ring, nil); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSignature, err)
	}
	out := map[string]string{}
	l := bufio.NewScanner(bytes.NewReader(block.Plaintext)) // only what was signed
	for l.Scan() {
		if f := strings.Fields(l.Text()); len(f) == 2 && len(f[0]) == 64 {
			out[f[1]] = strings.ToLower(f[0])
		}
	}
	return out, nil
}

// Refresh looks for newer releases of the known Node.js lines. Each one is
// only taken over with a signed list of checksums.
func (s *Store) Refresh(ctx context.Context) (added int, err error) {
	b, err := s.text(ctx, "https://nodejs.org/dist/index.json", 16<<20)
	if err != nil {
		return 0, err
	}
	var list []struct {
		Version string `json:"version"`
		Date    string `json:"date"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	s.mu.Lock()
	node, _ := s.Catalogue.Language("node")
	s.mu.Unlock()
	newer := Language{ID: "node"}
	done := map[int]bool{}
	for _, x := range list { // the newest first
		v, err := ParseVersion(x.Version)
		if err != nil || done[v[0]] {
			continue
		}
		i := slices.IndexFunc(node.Versions, func(r Release) bool { w, _ := ParseVersion(r.Version); return w[0] == v[0] })
		if i < 0 {
			continue
		}
		done[v[0]] = true
		if w, _ := ParseVersion(node.Versions[i].Version); v.Compare(w) <= 0 {
			continue
		}
		sums, err := s.signedSums(ctx, v.String())
		if err != nil {
			return added, err
		}
		r := node.Versions[i]
		r.Version, r.Released, r.Files = v.String(), x.Date, map[string]File{}
		for arch, short := range map[string]string{"linux/amd64": "x64", "linux/arm64": "arm64"} {
			n := "node-v" + v.String() + "-linux-" + short + ".tar.gz"
			if h := sums[n]; h != "" {
				r.Files[arch] = File{URL: "https://nodejs.org/dist/v" + v.String() + "/" + n, SHA256: h, Size: node.Versions[i].Files[arch].Size}
			}
		}
		newer.Versions = append(newer.Versions, r)
		added++
	}
	if added == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.merge(Catalogue{Languages: []Language{newer}})
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return added, err
	}
	b, _ = json.Marshal(Catalogue{Languages: []Language{newer}})
	return added, os.WriteFile(filepath.Join(s.Root, "newer.json"), b, 0o600)
}

func (s *Store) lock(key string) func() {
	s.mu.Lock()
	m := s.busy[key]
	if m == nil {
		m = &sync.Mutex{}
		s.busy[key] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

func (s *Store) dir(lang, version string) string { return filepath.Join(s.Root, lang, version) }

const (
	unpackedMax = 1 << 30
	filesMax    = 60_000
)

func musl() bool {
	m, _ := filepath.Glob("/lib/ld-musl-*.so.1")
	return len(m) > 0
}

// Install downloads a version, checks it, unpacks it and tries it. A second
// call for the same version waits for the first and finds it done.
func (s *Store) Install(ctx context.Context, lang, version string, step func(name string, done, total int64)) (Installed, error) {
	defer s.lock(lang + "/" + version)()
	if i, ok := s.find(lang, version); ok {
		return i, nil
	}
	s.mu.Lock()
	l, _ := s.Catalogue.Language(lang)
	r, ok := l.Find(version)
	s.mu.Unlock()
	if !ok {
		return Installed{}, fs.ErrNotExist
	}
	f, ok := r.Files[machine()]
	if !ok || musl() {
		return Installed{}, ErrNoBuild
	}
	if n := r.Missing(); n != "" {
		return Installed{}, LibraryError{n}
	}
	if err := os.MkdirAll(filepath.Join(s.Root, lang), 0o755); err != nil {
		return Installed{}, err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(s.Root, &st); err == nil && int64(st.Bavail)*int64(st.Bsize) < 8*f.Size {
		return Installed{}, ErrNoSpace
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.Root, lang), safefs.TempPrefix)
	if err != nil {
		return Installed{}, err
	}
	defer func() { unprotect(tmp); os.RemoveAll(tmp) }()
	if lang == "node" {
		step("signature", 0, 0)
		sums, err := s.signedSums(ctx, version)
		if err != nil {
			return Installed{}, err
		}
		if sums[filepath.Base(f.URL)] != f.SHA256 {
			return Installed{}, ErrChecksum
		}
	}
	file := filepath.Join(tmp, "file")
	if err = s.fetch(ctx, f, file, step); errors.Is(err, ErrChecksum) {
		err = s.fetch(ctx, f, file, step) // once more, in case the way was the reason
	}
	if err != nil {
		return Installed{}, err
	}
	step("unpacking", 0, 0)
	to := filepath.Join(tmp, "tree")
	if err := os.Mkdir(to, 0o755); err != nil {
		return Installed{}, err
	}
	root, err := os.OpenRoot(to)
	if err != nil {
		return Installed{}, err
	}
	defer root.Close()
	in, err := os.Open(file)
	if err != nil {
		return Installed{}, err
	}
	err = unpack.TarGz(in, root, 1, unpack.Limits{Bytes: unpackedMax, Files: filesMax})
	in.Close()
	if err != nil {
		return Installed{}, err
	}
	step("testing", 0, 0)
	if err := try(ctx, lang, version, filepath.Join(to, "bin")); err != nil {
		return Installed{}, err
	}
	i := Installed{Lang: lang, Version: version, Source: f.URL, SHA256: f.SHA256, At: time.Now().UTC().Format(time.RFC3339)}
	i.Size = protect(to)
	b, _ := json.Marshal(i)
	_ = os.Chmod(to, 0o755)
	if err := os.WriteFile(filepath.Join(to, ".nova-runtime.json"), b, 0o444); err != nil {
		return Installed{}, err
	}
	if err := os.Rename(to, s.dir(lang, version)); err != nil {
		return Installed{}, err
	}
	_ = os.Chmod(s.dir(lang, version), 0o555)
	i.Path = filepath.Join(s.dir(lang, version), "bin")
	return i, nil
}

func (s *Store) fetch(ctx context.Context, f File, to string, step func(string, int64, int64)) error {
	a, err := s.get(ctx, f.URL)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	limit := max(f.Size+f.Size/4, 1<<20)
	if a.ContentLength > limit {
		return ErrChecksum
	}
	o, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer o.Close()
	sum := sha256.New()
	buf := make([]byte, 256<<10)
	n, at := int64(0), time.Time{}
	for {
		m, err := a.Body.Read(buf)
		if n += int64(m); n > limit {
			return ErrChecksum
		}
		sum.Write(buf[:m])
		if _, err := o.Write(buf[:m]); err != nil {
			return err
		}
		if time.Since(at) > 300*time.Millisecond {
			at = time.Now()
			step("downloading", n, max(a.ContentLength, f.Size))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: %w", ErrNetwork, err)
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		_ = os.Remove(to)
		return ErrChecksum
	}
	return nil
}

var libraryRule = regexp.MustCompile(`([A-Za-z0-9_+.-]+\.so[.0-9]*): cannot open shared object file`)

// bare is the environment for programs that only have to answer a question.
func bare(path string) []string {
	return []string{"PATH=" + path + ":/usr/bin:/bin", "HOME=/nonexistent", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "NO_UPDATE_NOTIFIER=1"}
}

func ask(ctx context.Context, path, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...) //nolint:gosec // the program was chosen here and checked
	c.Dir, c.Env = "/", bare(path)
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	err := c.Run()
	if m := libraryRule.FindStringSubmatch(bad.String()); err != nil && m != nil {
		return "", LibraryError{m[1]}
	}
	if err != nil {
		return "", fmt.Errorf("%w: %.300s", err, bad.String())
	}
	return strings.TrimSpace(out.String()), nil
}

// try runs a tiny program in the new version.
func try(ctx context.Context, lang, version, bin string) error {
	var got string
	var err error
	switch lang {
	case "node":
		if got, err = ask(ctx, bin, filepath.Join(bin, "node"), "-p", "process.versions.node"); err == nil {
			_, err = ask(ctx, bin, filepath.Join(bin, "npm"), "--version")
		}
	case "python":
		got, err = ask(ctx, bin, filepath.Join(bin, "python3"), "-I", "-c", "import ssl, sqlite3, venv, ensurepip, platform; print(platform.python_version())")
	}
	if err != nil {
		return err
	}
	if got != version {
		return fmt.Errorf("the program says that it is version %q", got)
	}
	return nil
}

// protect takes the right to write away from everybody and returns the size.
func protect(dir string) (size int64) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if i, err := d.Info(); err == nil && d.Type().IsRegular() {
			size += i.Size()
			_ = os.Chmod(p, i.Mode().Perm()&^0o222) //nolint:gosec // in a folder of our own, before anything in it runs
		}
		return nil
	})
	for _, p := range slices.Backward(dirs) {
		_ = os.Chmod(p, 0o555)
	}
	return size
}

func unprotect(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o755) //nolint:gosec // only folders, and in the person's own store
		}
		return nil
	})
}

// Delete removes a folder that is protected against writing.
func Delete(dir string) error {
	unprotect(dir)
	return os.RemoveAll(dir)
}

func (s *Store) find(lang, version string) (Installed, bool) {
	if _, err := ParseVersion(version); err != nil || simple[lang] == nil {
		return Installed{}, false
	}
	var i Installed
	d := s.dir(lang, version)
	b, err := os.ReadFile(filepath.Join(d, ".nova-runtime.json"))
	if err != nil || json.Unmarshal(b, &i) != nil || i.Version != version || i.Lang != lang {
		return Installed{}, false
	}
	i.Path = filepath.Join(d, "bin")
	return i, true
}

// Own names the versions of one language that NOVA has installed, the newest
// first. Path is the folder with the programs, one level below the version.
func (s *Store) Own(lang string) []Installed {
	out := []Installed{}
	l, _ := os.ReadDir(filepath.Join(s.Root, lang))
	for _, e := range l {
		if i, ok := s.find(lang, e.Name()); ok {
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b Installed) int {
		x, _ := ParseVersion(a.Version)
		y, _ := ParseVersion(b.Version)
		return y.Compare(x)
	})
	return out
}

// List names all versions: those of NOVA and those of the system.
func (s *Store) List(ctx context.Context) []Installed {
	out := []Installed{}
	for _, lang := range []string{"node", "python"} {
		l, _ := os.ReadDir(filepath.Join(s.Root, lang))
		for _, e := range l {
			if i, ok := s.find(lang, e.Name()); ok {
				out = append(out, i)
			}
		}
	}
	out = append(out, s.system(ctx)...)
	slices.SortStableFunc(out, func(a, b Installed) int {
		x, _ := ParseVersion(a.Version)
		y, _ := ParseVersion(b.Version)
		if a.Lang != b.Lang {
			return strings.Compare(a.Lang, b.Lang)
		}
		return y.Compare(x)
	})
	return out
}

// system asks the programs of the operating system for their version. A
// Python without its own environments does not help a project.
func (s *Store) system(ctx context.Context) []Installed {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.sysT) < time.Minute {
		return s.sys
	}
	s.sys, s.sysT = nil, time.Now()
	for _, x := range []struct{ lang, program string }{{"node", "node"}, {"python", "python3"}} {
		for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/opt/homebrew/bin"} {
			p := filepath.Join(dir, x.program)
			if _, err := os.Stat(p); err != nil {
				continue
			}
			args := []string{"-p", "process.versions.node"}
			if x.lang == "python" {
				args = []string{"-I", "-c", "import venv, ensurepip, platform; print(platform.python_version())"}
			}
			v, err := ask(ctx, dir, p, args...)
			if err != nil {
				continue
			}
			if x.lang == "node" {
				if _, err := os.Stat(filepath.Join(dir, "npm")); err != nil {
					continue // some distributions pack npm apart
				}
			}
			if _, err := ParseVersion(v); err == nil && !slices.ContainsFunc(s.sys, func(i Installed) bool { return i.Lang == x.lang && i.Version == v }) {
				s.sys = append(s.sys, Installed{Lang: x.lang, Version: v, Path: dir, System: true})
			}
		}
	}
	return s.sys
}

// Remove deletes a version that NOVA has installed.
func (s *Store) Remove(lang, version string) (int64, error) {
	defer s.lock(lang + "/" + version)()
	i, ok := s.find(lang, version)
	if !ok {
		return 0, fs.ErrNotExist
	}
	d := s.dir(lang, version)
	unprotect(d)
	return i.Size, os.RemoveAll(d)
}

// Resolve finds the version for a wish: the newest installed one that fits,
// or the one to install. NOVA's own come before those of the system.
func (s *Store) Resolve(ctx context.Context, lang string, r Range) (have *Installed, get *Release) {
	s.mu.Lock()
	l, ok := s.Catalogue.Language(lang)
	s.mu.Unlock()
	if !ok {
		return nil, nil
	}
	best, found := l.Best(r)
	var sys *Installed
	for _, i := range s.List(ctx) {
		if i.Lang != lang || !l.Fits(r, i.Version) {
			continue
		}
		if i.System {
			if sys == nil {
				sys = &i
			}
			continue
		}
		if have == nil || found && i.Version == best.Version {
			have = &i
		}
	}
	if have == nil {
		have = sys
	}
	if have != nil {
		return have, nil
	}
	if found {
		return nil, &best
	}
	return nil, nil
}
