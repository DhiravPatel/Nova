package sec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
)

const (
	// OpScan looks for secrets in files that others can read (SEC-10). It
	// answers with places and kinds and never with a value.
	OpScan = "sec.scan"
	// OpScanRights takes the rights of others from one file, or gives the
	// former ones back.
	OpScanRights = "sec.scan.rights"
)

const (
	mostFiles  = 300_000
	mostBytes  = 2 << 20 // larger files are counted and not read
	mostFinds  = 1000
	mostAsked  = 300
	scanTime   = 4 * time.Minute
	askTimeout = 3 * time.Second
)

// Kinds of places.
const (
	RootProject  = "project"
	RootWeb      = "web"
	RootHome     = "home"
	RootSettings = "settings"
)

// Root is one folder to search.
type Root struct {
	Dir  string `json:"dir"` // empty for the home folder
	Kind string `json:"kind"`
	// Names are the addresses of this server that lead there. They are only
	// used to ask the web server of this machine.
	Names []string `json:"names"`
	// Prints are fingerprints of stored secrets of the project.
	Prints *redact.Prints `json:"prints,omitempty"`
}

type ScanIn struct {
	Roots []Root `json:"roots"`
}

// Exposed is one file with something that should not be read by others.
type Exposed struct {
	Root string `json:"root"`
	Path string `json:"path"`
	// Kinds of secrets, or repository or backup for the file as a whole.
	Kinds []string `json:"kinds"`
	Line  int      `json:"line"` // of the first one; 0 for the whole file
	// Who can read it: internet, accounts or group.
	Who   string `json:"who"`
	Group string `json:"group,omitempty"`
	// URL under which the web server hands it out.
	URL string `json:"url,omitempty"`
	// Asked: the web server was asked and answered. Otherwise nothing is known
	// about the internet.
	Asked bool `json:"asked"`
	// Example: its name says that it is a pattern to fill in.
	Example bool `json:"example"`
	// Quiet: no page needs this file, so it can be closed at once.
	Quiet bool   `json:"quiet"`
	Mine  bool   `json:"mine"` // it belongs to this account
	Mark  string `json:"mark"`
}

type Scan struct {
	Found []Exposed `json:"found"`
	Files int       `json:"files"`
	// Fine are files with secrets that only their owner can read.
	Fine int `json:"fine"`
	// Unread are places that this account may not read, Large files that were
	// too large.
	Unread int      `json:"unread"`
	Large  int      `json:"large"`
	Gone   []string `json:"gone"` // folders that do not exist
	// Cut: the search ended before everything was seen.
	Cut bool `json:"cut"`
}

type RightsIn struct {
	Path string `json:"path"`
	// Mode is empty to take the rights of others away, or the former mode.
	Mode string `json:"mode,omitempty"`
	// URL: afterwards the web server is asked again.
	URL string `json:"url,omitempty"`
}

type RightsOut struct {
	Before string `json:"before"`
	// Still: the web server hands the file out all the same.
	Still bool `json:"still"`
}

// scanner has what tests replace.
type scanner struct {
	home  func() string
	doors []string // where the web server of this machine answers: http, https
}

func newScanner() *scanner {
	return &scanner{doors: []string{"127.0.0.1:80", "127.0.0.1:443"}, home: func() string {
		if u, err := user.Current(); err == nil {
			return u.HomeDir
		}
		return ""
	}}
}

// Folders that hold foreign or generated files.
var skipped = []string{"node_modules", ".cache", "__pycache__", ".venv", "venv", "vendor", ".npm", ".cargo", ".rustup", ".pnpm-store", ".nvm", ".pyenv", ".rbenv", "site-packages", ".next", ".nuxt", "proc", "sys"}

var (
	example = regexp.MustCompile(`(?i)(?:^|[._/-])(?:examples?|samples?|templates?|dist|fixtures?|testdata|mock|demo)(?:$|[._/-])`)
	quiet   = regexp.MustCompile(`(?i)^(?:\.env(?:\..*)?|\.htpasswd|\.npmrc|\.netrc|\.pgpass|\.git-credentials|id_(?:rsa|dsa|ecdsa|ed25519)|.*\.(?:bak|old|orig|save|swp|sql|dump|pem|key|p12|pfx|kdbx|env|ini|cfg|conf|toml|ya?ml|log|sh|rdb|sqlite3?|db)|.*~|wp-config\.php\..*|credentials(?:\..*)?|secrets?(?:\..*)?)$`)
	backup  = regexp.MustCompile(`(?i)(?:\.(?:sql|dump|bak)(?:\.(?:gz|xz|zst|bz2|zip))?|(?:backup|dump|site|www|html|db|database|export|copy)[^/]*\.(?:zip|tar|tgz|tar\.(?:gz|xz|zst|bz2)|7z|rar))$`)
	nameWeb = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,252}[a-z0-9])?$`)
	modeIs  = regexp.MustCompile(`^0?[0-7]{3}$`)
)

type walk struct {
	*scanner
	ctx   context.Context
	out   Scan
	asked int
	uid   int
	seen  map[string]bool
}

func (s *scanner) scan(c *ops.Call, in ScanIn) (Scan, error) {
	out := Scan{Found: []Exposed{}, Gone: []string{}}
	if len(in.Roots) == 0 || len(in.Roots) > 200 {
		return out, fault.Invalid("where", "Choose at least one place.")
	}
	for i, r := range in.Roots {
		if !slices.Contains([]string{RootProject, RootWeb, RootHome, RootSettings}, r.Kind) {
			return out, fault.Invalid("where", "Choose projects, web folders, home folders or settings.")
		}
		if r.Kind == RootHome && r.Dir == "" {
			in.Roots[i].Dir = s.home()
			r.Dir = in.Roots[i].Dir
		}
		if !filepath.IsAbs(r.Dir) || filepath.Clean(r.Dir) != r.Dir || r.Dir == "/" {
			return out, fault.Invalid("where", "This is not a folder that can be searched.")
		}
		if len(r.Names) > 50 || slices.ContainsFunc(r.Names, func(n string) bool { return !nameWeb.MatchString(n) }) {
			return out, fault.Invalid("names", "This is not an address of this server.")
		}
	}
	ctx, cancel := context.WithTimeout(c, scanTime)
	defer cancel()
	w := &walk{scanner: s, ctx: ctx, out: out, uid: os.Getuid(), seen: map[string]bool{}}
	for _, r := range in.Roots {
		if st, err := os.Lstat(r.Dir); err != nil || !st.IsDir() {
			w.out.Gone = append(w.out.Gone, r.Dir)
			continue
		}
		var prints []redact.Prints
		if r.Prints != nil {
			prints = append(prints, *r.Prints)
		}
		w.root(r, redact.New(nil, prints...), passes(r.Dir))
		if c.Err() != nil {
			return out, c.Err()
		}
	}
	slices.SortStableFunc(w.out.Found, func(a, b Exposed) int { return rank(a.Who) - rank(b.Who) })
	return w.out, nil
}

func rank(who string) int { return slices.Index([]string{"internet", "accounts", "group"}, who) }

// passes tells whether every account gets through the folders above and into
// this one.
func passes(dir string) bool {
	for d := dir; ; d = filepath.Dir(d) {
		st, err := os.Stat(d)
		if err != nil || st.Mode()&0o001 == 0 {
			return false
		}
		if d == "/" {
			return true
		}
	}
}

func (w *walk) root(r Root, red *redact.Redactor, open bool) {
	device := uint64(0)
	if st, err := os.Stat(r.Dir); err == nil {
		if x, ok := st.Sys().(*syscall.Stat_t); ok {
			device = uint64(x.Dev) //nolint:unconvert // its type is not the same everywhere
		}
	}
	// open: every account gets into this folder.
	type level struct {
		dir  string
		open bool
	}
	stack := []level{{r.Dir, open}}
	for len(stack) > 0 {
		l := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if w.ctx.Err() != nil || w.out.Files >= mostFiles || len(w.out.Found) >= mostFinds {
			w.out.Cut = true
			return
		}
		if w.seen[l.dir] {
			continue
		}
		w.seen[l.dir] = true
		entries, err := os.ReadDir(l.dir)
		if err != nil {
			w.out.Unread++
			continue
		}
		for _, e := range entries {
			p := filepath.Join(l.dir, e.Name())
			if e.IsDir() {
				if e.Name() == ".git" {
					w.repository(r, p)
					continue
				}
				if slices.Contains(skipped, e.Name()) {
					continue
				}
				st, err := e.Info()
				if err != nil {
					continue
				}
				if x, ok := st.Sys().(*syscall.Stat_t); ok && uint64(x.Dev) != device { //nolint:unconvert // see above
					continue
				}
				stack = append(stack, level{p, l.open && st.Mode()&0o001 != 0})
				continue
			}
			if e.Type().IsRegular() {
				w.file(r, red, p, l.open)
				if w.ctx.Err() != nil {
					break
				}
			}
		}
	}
}

// repository: a whole history in a web folder holds everything that was ever
// in it.
func (w *walk) repository(r Root, p string) {
	if len(r.Names) == 0 && r.Kind != RootWeb {
		return
	}
	f := filepath.Join(p, "HEAD")
	st, err := os.Lstat(f)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	b, err := os.ReadFile(f)
	if err != nil {
		w.out.Unread++
		return
	}
	u, asked := w.reaches(r, f, b)
	if u != "" {
		w.add(r, Exposed{Path: f, Kinds: []string{"repository"}, Who: "internet", URL: u, Asked: asked, Quiet: true}, st)
	}
}

func (w *walk) add(r Root, x Exposed, st fs.FileInfo) {
	x.Root = r.Dir
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		x.Mine = int(s.Uid) == w.uid
	}
	h := sha256.Sum256([]byte(x.Path + "\x00" + strings.Join(x.Kinds, ",")))
	x.Mark = base64.RawURLEncoding.EncodeToString(h[:12])
	w.out.Found = append(w.out.Found, x)
}

func (w *walk) file(r Root, red *redact.Redactor, p string, open bool) {
	w.out.Files++
	fd, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		w.out.Unread++
		return
	}
	defer fd.Close()
	st, err := fd.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	name := filepath.Base(p)
	who := ""
	switch m := st.Mode(); {
	case open && m&0o004 != 0:
		who = "accounts"
	case m&0o040 != 0:
		who = "group"
	}
	web := r.Kind == RootWeb || len(r.Names) > 0
	if web && backup.MatchString(name) && (who == "accounts" || r.Kind == RootWeb) {
		head, _ := io.ReadAll(io.LimitReader(fd, 64<<10))
		if u, asked := w.reaches(r, p, head); u != "" {
			w.add(r, Exposed{Path: p, Kinds: []string{"backup"}, Who: "internet", URL: u, Asked: asked, Quiet: true}, st)
			return
		} else if r.Kind == RootWeb && who != "" {
			w.add(r, Exposed{Path: p, Kinds: []string{"backup"}, Who: who, Asked: asked, Quiet: true}, st)
			return
		}
		if _, err := fd.Seek(0, io.SeekStart); err != nil {
			return
		}
	}
	if st.Size() > mostBytes {
		w.out.Large++
		return
	}
	b, err := io.ReadAll(io.LimitReader(fd, mostBytes))
	if err != nil {
		w.out.Unread++
		return
	}
	if bytes.IndexByte(b[:min(len(b), 8<<10)], 0) >= 0 {
		return // no text
	}
	kinds, line, n := []string{}, 0, 0
	s := red.Stream()
	for l := range bytes.Lines(b) {
		n++
		if len(l) > 64<<10 {
			l = l[:64<<10]
		}
		_, k := s.Line(strings.TrimRight(string(l), "\r\n"))
		for _, x := range k {
			if !slices.Contains(kinds, x) {
				kinds = append(kinds, x)
			}
			if line == 0 {
				line = n
			}
		}
	}
	if len(kinds) == 0 {
		return
	}
	slices.Sort(kinds)
	x := Exposed{Path: p, Kinds: kinds, Line: line, Who: who, Example: example.MatchString(strings.TrimPrefix(p, r.Dir)), Quiet: quiet.MatchString(name)}
	if web {
		var u string
		if u, x.Asked = w.reaches(r, p, b); u != "" {
			x.Who, x.URL = "internet", u
		}
	}
	if x.Who == "group" {
		x.Group = shared(st)
		if x.Group == "" {
			x.Who = ""
		}
	}
	if x.Who == "" {
		w.out.Fine++
		return
	}
	w.add(r, x, st)
}

// shared names the group of a file if it is more than the owner's own one.
func shared(st fs.FileInfo) string {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	gid := strconv.Itoa(int(s.Gid))
	g, err := user.LookupGroupId(gid)
	if err != nil {
		return "#" + gid
	}
	if u, err := user.LookupId(strconv.Itoa(int(s.Uid))); err == nil && u.Username == g.Name {
		return ""
	}
	if g.Name == "root" {
		return ""
	}
	return g.Name
}

// reaches asks the web server of this machine for a file and compares what it
// hands out with what is in the file. Nothing leaves this machine.
func (w *walk) reaches(r Root, p string, content []byte) (found string, asked bool) {
	if len(bytes.TrimSpace(content)) == 0 || w.asked >= mostAsked {
		return "", false
	}
	rel, err := filepath.Rel(r.Dir, p)
	if err != nil {
		return "", false
	}
	paths := []string{rel}
	// Programs often show one folder of the project.
	if first, rest, ok := strings.Cut(rel, "/"); ok && r.Kind == RootProject && slices.Contains([]string{"public", "static", "dist", "build", "www", "html", "web", "htdocs"}, first) {
		paths = append(paths, rest)
	}
	names := slices.Clone(r.Names)
	if r.Kind == RootWeb {
		if b := filepath.Base(r.Dir); nameWeb.MatchString(b) && strings.Contains(b, ".") && !slices.Contains(names, b) {
			names = append(names, b) // /var/www/shop.example
		}
		names = append(names, "localhost")
	}
	w.asked++
	for _, n := range names {
		for _, x := range paths {
			u, ok := w.ask(w.ctx, n, x, content)
			asked = asked || ok
			if u != "" {
				return u, true
			}
		}
	}
	return "", asked
}

func (s *scanner) ask(ctx context.Context, name, path string, content []byte) (found string, answered bool) {
	for i, door := range s.doors {
		scheme := []string{"http", "https"}[i]
		u := url.URL{Scheme: scheme, Host: name, Path: "/" + path}
		got, err := s.fetch(ctx, door, u.String(), len(content))
		if err != nil {
			continue
		}
		answered = true
		if len(got) > 0 && (bytes.Equal(got, content) || len(content) >= 64<<10 && len(got) >= 64<<10 && bytes.Equal(got[:64<<10], content[:64<<10])) {
			return u.String(), true
		}
	}
	return "", answered
}

func (s *scanner) fetch(ctx context.Context, door, address string, most int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "NOVA")
	r.Header.Set("Accept-Encoding", "identity")
	t := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", door)
	}, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // it is this machine itself, and only the content is compared
	defer t.CloseIdleConnections()
	a, err := (&http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		return nil, err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, int64(most)+1))
	if err != nil {
		return nil, nil //nolint:nilerr // it answered, and not with this file
	}
	return b, nil
}

// rights changes only who else may read one file of this account.
func (s *scanner) rights(c *ops.Call, in RightsIn) (out RightsOut, err error) {
	if !filepath.IsAbs(in.Path) || filepath.Clean(in.Path) != in.Path || strings.ContainsRune(in.Path, 0) {
		return out, fault.Invalid("path", "This is not the path of a file.")
	}
	if in.Mode != "" && !modeIs.MatchString(in.Mode) {
		return out, fault.Invalid("mode", "These are not rights of a file.")
	}
	f, err := os.OpenFile(in.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, fault.NotFound()
		}
		return out, fault.New(403, "SEC-NOT-YOUR-FILE", "This file cannot be changed with your account.", "Ask its owner, or correct the rights in Files.")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return out, fault.NotFound()
	}
	if x, ok := st.Sys().(*syscall.Stat_t); !ok || int(x.Uid) != os.Getuid() {
		return out, fault.New(403, "SEC-NOT-YOUR-FILE", "This file cannot be changed with your account.", "Ask its owner, or correct the rights in Files.")
	}
	out.Before = "0" + strconv.FormatUint(uint64(st.Mode().Perm()), 8)
	want := st.Mode().Perm() &^ 0o077
	if in.Mode != "" {
		n, _ := strconv.ParseUint(in.Mode, 8, 32)
		want = fs.FileMode(n)
	}
	if err := unix.Fchmod(int(f.Fd()), uint32(want)); err != nil {
		return out, err
	}
	if in.URL != "" && in.Mode == "" {
		u, err := url.Parse(in.URL)
		if err != nil || !nameWeb.MatchString(u.Host) {
			return out, fault.Invalid("url", "This is not an address of this server.")
		}
		b, err := io.ReadAll(io.LimitReader(f, mostBytes))
		if err != nil {
			return out, err
		}
		if strings.HasPrefix(u.Path, "/") {
			again, _ := s.ask(c, u.Host, u.Path[1:], b)
			out.Still = again != ""
		}
	}
	return out, nil
}
