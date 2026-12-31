package entrance

import (
	"errors"
	"io"
	"io/fs"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// Limits of Read. The files belong to somebody else and may be anything.
const (
	maxFile     = 4 << 20
	maxTogether = 32 << 20
	maxFiles    = 2000
	maxNested   = 12 // files that include files, and blocks inside of blocks
	maxNodes    = 300_000
	maxFound    = 2000
)

// Read finds the sites of a present web server. The root of f is "/"; first and
// all names in it come without the first slash, FoundSite.File comes with it.
//
// FoundSite.As is only there if every line that concerns the site is known here
// and NOVA would do the same. Small differences are accepted, because they do no
// harm to visitors: limits for sizes and times fall away, answers are not
// compressed, folders show neither lists nor names with a dot, the application
// always gets the usual fields about the visitor, and port 80 leads to 443.
func Read(kind, first string, f fs.FS) ([]FoundSite, error) {
	r := &reader{f: f, broken: map[string]bool{}}
	first = strings.TrimPrefix(path.Clean("/"+first), "/")
	if _, ok := r.open(first); !ok {
		return nil, fault.New(404, "DOM-NOT-READ", "The settings of the web server could not be read.", "Look whether the file is still there.").With("file", "/"+first)
	}
	r.files, r.size = 0, 0
	var drafts []*draft
	switch kind {
	case Nginx:
		drafts = r.nginx(first)
	case Apache:
		drafts = r.apache(first)
	case Caddy:
		drafts = r.caddy(first)
	case Traefik:
		// Its settings are YAML, TOML or labels of containers, and there is no
		// reader for them here. Guessing would be worse than saying so.
		return nil, fault.Unsupported("Reading the settings of Traefik")
	default:
		return nil, fault.New(501, "DOM-KIND", "NOVA cannot read the settings of this web server.", "Use Caddy, nginx or Apache.")
	}
	if r.over {
		return nil, fault.New(422, "DOM-TOO-LARGE", "The settings of this web server are too large to be shown here.", "They stay untouched.").With("file", "/"+first)
	}
	out := make([]FoundSite, 0, len(drafts))
	for _, d := range drafts {
		out = append(out, d.done(r))
	}
	return out, nil
}

// reader opens files within the limits.
type reader struct {
	f     fs.FS
	files int
	size  int
	nodes int
	over  bool
	// broken files end in the middle of something; nothing in them is certain.
	broken map[string]bool
}

func (r *reader) open(name string) ([]byte, bool) {
	if r.over || !fs.ValidPath(name) {
		return nil, false
	}
	st, err := fs.Stat(r.f, name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, false
	}
	f, err := r.f.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, false
	}
	r.files++
	r.size += len(b)
	if len(b) > maxFile || r.files > maxFiles || r.size > maxTogether {
		r.over = true
		return nil, false
	}
	return b, true
}

// glob finds the files of an include. base is the folder for relative ones.
func (r *reader) glob(base, pattern string) []string {
	if !strings.HasPrefix(pattern, "/") {
		pattern = "/" + base + "/" + pattern
	}
	pattern = strings.TrimPrefix(path.Clean(pattern), "/")
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}
	}
	if r.over || strings.Count(pattern, "*") > 8 {
		return nil
	}
	l, err := fs.Glob(r.f, pattern)
	if err != nil {
		return nil
	}
	hiddenToo := strings.HasPrefix(path.Base(pattern), ".")
	l = slices.DeleteFunc(l, func(n string) bool { return !hiddenToo && strings.HasPrefix(path.Base(n), ".") })
	if len(l) > maxFiles {
		r.over = true
		return nil
	}
	return l
}

func (r *reader) count() bool {
	if r.nodes++; r.nodes > maxNodes {
		r.over = true
	}
	return !r.over
}

// node is one rule, in the words of any of the languages.
type node struct {
	file  string
	line  int
	name  string // small letters for Apache
	args  []string
	block []*node
	open  bool // has a block
}

func (n *node) arg(i int) string {
	if i >= 0 && i < len(n.args) {
		return n.args[i]
	}
	return ""
}

func (n *node) all() string { return strings.Join(n.args, " ") }

// unread names a rule that is not understood, without secrets.
func (n *node) unread() *Unread {
	return &Unread{File: "/" + n.file, Line: n.line, Text: cover(append([]string{n.name}, n.args...))}
}

var (
	secrets   = redact.New(nil)
	random    = regexp.MustCompile(`^[A-Za-z0-9+/=_.:-]{16,}$`)
	userinfo  = regexp.MustCompile(`//[^/@\s]*@`)
	valued    = regexp.MustCompile(`([A-Za-z0-9_.-]+)(=|:)([^\s&;"']+)`)
	secretive = regexp.MustCompile(`(?i)auth|cookie|passw|secret|token|credential|api-?key|signature|session|bearer|basic`)
)

var leading = words(`proxy_pass fastcgi_pass uwsgi_pass scgi_pass grpc_pass memcached_pass proxypass proxypassmatch proxypassreverse auth_basic auth_request authtype authname`)

const covered = "[hidden]"

// cover writes a rule for people. What follows a word such as Authorization, or
// looks like chance, is left out: rather too much than too little.
func cover(list []string) string {
	var out []string
	for i, w := range list {
		w = strings.Map(func(c rune) rune {
			if !unicode.IsPrint(c) {
				return ' '
			}
			return c
		}, w)
		digits, letters := strings.ContainsAny(w, "0123456789"), strings.ContainsFunc(w, unicode.IsLetter)
		switch {
		case strings.HasPrefix(w, "$2") || strings.HasPrefix(w, "$apr1$") || strings.HasPrefix(w, "$argon") || strings.HasPrefix(w, "{SHA}"),
			random.MatchString(w) && digits && letters && !strings.HasPrefix(w, "/") && !strings.Contains(w, "://") && nameFits(strings.ToLower(w)) != nil:
			w = covered
		default:
			w = userinfo.ReplaceAllString(w, "//"+covered+"@")
			w = valued.ReplaceAllStringFunc(w, func(s string) string {
				m := valued.FindStringSubmatch(s)
				if redact.SecretName(m[1]) || secretive.MatchString(m[1]) {
					return m[1] + m[2] + covered
				}
				return s
			})
		}
		out = append(out, w)
		if i == 0 && leading[strings.ToLower(w)] {
			continue // "pass" in these is no password
		}
		if i < len(list)-1 && (redact.SecretName(w) || secretive.MatchString(w)) {
			// Files with passwords and switches are no secrets themselves.
			if next := list[i+1]; !strings.HasPrefix(next, "/") && next != "{" && next != "off" && next != "on" {
				out = append(out, covered)
				break
			}
		}
	}
	s := []rune(secrets.Text(strings.Join(out, " ")))
	if len(s) > 200 {
		s = append(s[:199], '…')
	}
	return string(s)
}

// draft is a site while it is being read.
type draft struct {
	FoundSite
	site    Site
	strange *node // the first rule that is not understood
	at      *node
}

func newDraft(n *node) *draft {
	return &draft{at: n, FoundSite: FoundSite{File: "/" + n.file, Line: n.line, Names: []string{}, Ports: []int{}, Targets: []string{}},
		site: Site{Routes: []Route{}, Redirects: []Redirect{}, Names: []string{}, Headers: HeadersOff}}
}

func (d *draft) odd(n *node) {
	if d.strange == nil {
		d.strange = n
	}
}

func (d *draft) name(n *node, s string) {
	s = strings.ToLower(s)
	if s == "" || s == "_" {
		return
	}
	if !slices.Contains(d.Names, s) {
		d.Names = append(d.Names, clip(s, 253))
	}
	if s == "localhost" {
		return // written by packages; no visitor comes with this name
	}
	a, err := ASCII(s)
	if err != nil || len(d.site.Names) >= MaxNames {
		d.odd(n)
		return
	}
	if !slices.Contains(d.site.Names, a) {
		d.site.Names = append(d.site.Names, a)
	}
}

func (d *draft) port(n *node, p int) {
	if !slices.Contains(d.Ports, p) {
		d.Ports = append(d.Ports, p)
	}
	if p != 80 && p != 443 {
		d.odd(n)
	}
}

// listen remembers a line for one address only.
func (d *draft) listen(a netip.Addr, port int) {
	if a.IsUnspecified() || a.Zone() != "" || port < 1 || port > 65535 {
		return
	}
	if s := netip.AddrPortFrom(a, uint16(port)).String(); !slices.Contains(d.Listens, s) {
		d.Listens = append(d.Listens, s)
	}
}

func (d *draft) target(s string) {
	if s = cover([]string{s}); s != "" && !slices.Contains(d.Targets, s) && len(d.Targets) < 100 {
		d.Targets = append(d.Targets, s)
	}
}

// route adds one; a rule that Check would refuse as such is not understood.
func (d *draft) route(n *node, p string, strip bool, t Target) {
	switch t.Kind {
	case Ports:
		for _, b := range t.Ports {
			d.target(b.at())
		}
	case Folder:
		d.target(t.Folder)
	case Leads:
		d.target(t.To)
	}
	// "/api/*" means the beginning "/api" for NOVA.
	if short, ok := strings.CutSuffix(p, "/*"); ok && !strings.Contains(short, "*") {
		p = max(short, "/")
	}
	r := Route{ID: "r" + strconv.Itoa(len(d.site.Routes)+1), Path: p, Strip: strip, Target: t}
	if _, err := lanes([]Route{r}); err != nil || len(d.site.Routes) >= MaxRoutes || strip && strings.Contains(p, "*") {
		d.odd(n)
		return
	}
	d.site.Routes = append(d.site.Routes, r)
}

func (d *draft) done(r *reader) FoundSite {
	f := d.FoundSite
	slices.Sort(f.Ports)
	if d.strange == nil && (r.broken[d.at.file] || len(Same(d.site.Routes)) > 0) {
		d.strange = d.at
	}
	if d.strange != nil {
		f.Special = d.strange.unread()
		return f
	}
	site := d.site
	f.As = &site
	return f
}

// absolute makes the place of a file complete, or empty if it is not certain.
func absolute(base, p string) string {
	if p == "" || strings.ContainsAny(p, "$\x00") || strings.Contains(p, "{") {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + base + "/" + p
	}
	return path.Clean(p)
}

// backend understands "http://127.0.0.1:3000", "localhost:3000" and the like,
// and returns what comes after it as a path.
func backend(s string) (b Backend, rest string, err error) {
	s, ok := strings.CutPrefix(s, "http://")
	if !ok && strings.Contains(s, "://") {
		return b, "", errors.New("not http")
	}
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s, rest = s[:i], s[i:]
	}
	host, port := s, "80"
	if i := strings.LastIndexByte(s, ':'); i >= 0 && !strings.HasSuffix(s, "]") {
		host, port = s[:i], s[i+1:]
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "localhost" {
		host = "127.0.0.1"
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return b, "", err
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return b, "", err
	}
	b = Backend{Address: a.String(), Port: n, Weight: 1}
	return b, rest, checkBackend(b, Rules{})
}

// indexes accepts a list of names for the first page if NOVA shows the same one.
func indexes(names []string) bool {
	return len(names) > 0 && names[0] == "index.html" && !slices.ContainsFunc(names, func(n string) bool {
		return !strings.HasSuffix(n, ".html") && !strings.HasSuffix(n, ".htm")
	})
}
