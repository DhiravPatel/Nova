package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
)

// server is one kind of web server on one family of systems.
type server struct {
	kind     string
	unit     string
	programs []string // the first that exists
	first    string   // its first file of settings
	tree     string   // folder with all of them
	test     []string // how it tests its settings
	account  string   // that reads files of sites, if none runs that could be asked
	packages []string
	// drops are files that NOVA may add, the best first: in the last folder that
	// is read, so that a present site stays the one for unknown names.
	drops []string
	// start is a file of a fresh installation with the welcome page.
	start string
}

var kinds = []string{entrance.Caddy, entrance.Nginx, entrance.Apache, entrance.Traefik}

func table() map[string]server {
	caddy := server{kind: entrance.Caddy, unit: "caddy.service", programs: []string{"/usr/bin/caddy"}, first: "/etc/caddy/Caddyfile", tree: "/etc/caddy",
		test: []string{"/usr/bin/caddy", "validate", "--adapter", "caddyfile", "--config", "/etc/caddy/Caddyfile"}, account: "caddy", packages: []string{"caddy"}, start: "/etc/caddy/Caddyfile"}
	nginx := server{kind: entrance.Nginx, unit: "nginx.service", programs: []string{"/usr/sbin/nginx", "/usr/bin/nginx"}, first: "/etc/nginx/nginx.conf", tree: "/etc/nginx",
		test: []string{"/usr/sbin/nginx", "-t", "-q"}, account: "www-data", packages: []string{"nginx"}, start: "/etc/nginx/sites-enabled/default",
		drops: []string{"/etc/nginx/sites-enabled/zz-nova-entrance.conf", "/etc/nginx/conf.d/zz-nova-entrance.conf"}}
	apache := server{kind: entrance.Apache, unit: "apache2.service", programs: []string{"/usr/sbin/apache2"}, first: "/etc/apache2/apache2.conf", tree: "/etc/apache2",
		test: []string{"/usr/sbin/apache2ctl", "configtest"}, account: "www-data", drops: []string{"/etc/apache2/sites-enabled/zz-nova-entrance.conf"}}
	traefik := server{kind: entrance.Traefik, unit: "traefik.service", programs: []string{"/usr/bin/traefik", "/usr/local/bin/traefik"}, first: "/etc/traefik/traefik.yml", tree: "/etc/traefik"}
	switch {
	case outside.Apt():
	case exists("/usr/bin/dnf"):
		nginx.account, nginx.start = "nginx", nginx.first
		nginx.drops = nginx.drops[1:]
		apache = server{kind: entrance.Apache, unit: "httpd.service", programs: []string{"/usr/sbin/httpd"}, first: "/etc/httpd/conf/httpd.conf", tree: "/etc/httpd",
			test: []string{"/usr/sbin/httpd", "-t"}, account: "apache", drops: []string{"/etc/httpd/conf.d/zz-nova-entrance.conf"}}
	default:
		return nil
	}
	return map[string]server{entrance.Caddy: caddy, entrance.Nginx: nginx, entrance.Apache: apache, entrance.Traefik: traefik}
}

func (s server) program() string {
	for _, p := range s.programs {
		if exists(p) {
			return p
		}
	}
	return ""
}

// system is what the actions need from systemd and the kernel; tests have one
// of their own.
type system interface {
	Unit(ctx context.Context, name string) (*units.Unit, error)
	Args(ctx context.Context, name string) []string
	// Act starts, stops, restarts or reloads a unit and waits for it.
	Act(ctx context.Context, method, name string) error
	// Enable reads the files of units anew and sets whether one starts with the machine.
	Enable(ctx context.Context, name string, on bool) error
	Run(ctx context.Context, limit time.Duration, as outside.As, argv ...string) (string, error)
	Ask(ctx context.Context, argv ...string) (string, error)
	Ports() ([]ports.Entry, error)
}

type linux struct{}

func on[T any](ctx context.Context, fn func(b *units.Bus) (T, error)) (out T, err error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return out, err
	}
	defer b.Close()
	return fn(b)
}

func (linux) Unit(ctx context.Context, name string) (*units.Unit, error) {
	return on(ctx, func(b *units.Bus) (*units.Unit, error) { return b.Get(ctx, name, true) })
}

func (linux) Args(ctx context.Context, name string) []string {
	l, _ := on(ctx, func(b *units.Bus) ([]string, error) { return b.Args(ctx, name) })
	return l
}

func (linux) Act(ctx context.Context, method, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := on(ctx, func(b *units.Bus) (string, error) {
		if method != "ReloadUnit" {
			_ = b.ResetFailed(ctx, name)
		}
		r, err := b.Act(ctx, method, name)
		if err == nil && r != "done" {
			err = errors.New(name + ": " + r)
		}
		return r, err
	})
	return err
}

func (linux) Enable(ctx context.Context, name string, start bool) error {
	_, err := on(ctx, func(b *units.Bus) (struct{}, error) {
		call := func(m string, args ...any) error {
			return b.Conn().Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1").CallWithContext(ctx, "org.freedesktop.systemd1.Manager."+m, 0, args...).Err
		}
		if err := call("Reload"); err != nil || !start {
			return struct{}{}, err
		}
		return struct{}{}, call("EnableUnitFiles", []string{name}, false, false)
	})
	return err
}

func (linux) Run(ctx context.Context, limit time.Duration, as outside.As, argv ...string) (string, error) {
	return outside.Run(ctx, limit, as, argv...)
}

// Ask runs a program that only looks, without any rights.
func (linux) Ask(ctx context.Context, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cred, err := outside.Credential("nobody")
	if err != nil {
		return "", err
	}
	out := &outside.Tail{Most: 64 << 10}
	err = outside.Child(ctx, cred, outside.Command{Path: argv[0], Args: argv[1:], Both: true}, nil, out)
	return string(out.B), err
}

func (linux) Ports() ([]ports.Entry, error) { return ports.Scan() }

// ---- What is found ---------------------------------------------------------

func (h *helper) look(c *ops.Call, _ struct{}) (out api.Look, err error) {
	out = api.Look{Servers: []api.Server{}, Holders: []api.Holder{}, Offers: []string{}}
	if len(h.table) == 0 {
		return out, nil
	}
	if out.Holders, err = h.holders(); err != nil {
		return out, err
	}
	for _, k := range kinds {
		s, err := h.server(c, k)
		if err != nil {
			return out, err
		}
		if s != nil {
			out.Servers = append(out.Servers, *s)
		}
	}
	out.Offers, err = h.offers(c, out)
	return out, err
}

// server describes one web server, or is nil if there is none of this kind.
func (h *helper) server(ctx context.Context, kind string) (*api.Server, error) {
	srv := h.table[kind]
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil && !units.Missing(err) {
		return nil, err
	}
	if srv.program() == "" || u == nil || u.Load != "loaded" {
		return nil, nil
	}
	n, err := h.note()
	if err != nil {
		return nil, err
	}
	b := h.build(ctx, srv)
	s := &api.Server{Kind: kind, Version: b.version, Unit: srv.unit, Running: u.Active == "active", Config: srv.first, Role: api.Watch, Sites: []entrance.FoundSite{}, Open: []api.Closed{}, Can: b.can}
	ours := n.Kind == kind && n.Ready && h.intact(srv, n)
	if ours {
		s.Role, s.Installed, s.State = n.Role, n.Installed, h.current()
	}
	if f := h.elsewhere(ctx, srv); f != "" {
		s.Config = f
	} else if kind != entrance.Traefik {
		if s.Broken, err = h.broken(ctx, srv, u); err != nil {
			return nil, err
		}
	}
	read := h.foreign
	if !ours { // then NOVA's folder, if something still reads it, is like any other
		read = func(kind, first string) ([]entrance.FoundSite, error) {
			return h.lang.read(kind, first, calm{os.DirFS("/")})
		}
	}
	found, err := read(kind, s.Config)
	if err != nil && fault.From(err).Code == "UNSUPPORTED" { // Traefik: found, but its addresses cannot be listed
		return s, ctx.Err()
	}
	if err != nil && s.Broken == nil {
		// A file that nobody can read is the same for people as one with an error.
		s.Broken = &api.Broken{File: s.Config, Text: fault.From(err).Message}
	}
	s.Sites = append(s.Sites, found...)
	if kind == entrance.Caddy && !s.Installed {
		s.Open = h.exposes(s.Sites)
	}
	return s, ctx.Err()
}

// elsewhere is the first file of settings if the service names another one
// than usual. NOVA reads such a server and leaves it alone.
func (h *helper) elsewhere(ctx context.Context, srv server) string {
	l := h.sys.Args(ctx, srv.unit)
	for i, a := range l {
		name, v, joined := strings.Cut(a, "=")
		if !joined && i+1 < len(l) {
			v = l[i+1]
		}
		flag := map[string]string{entrance.Caddy: "--config", entrance.Nginx: "-c", entrance.Apache: "-f", entrance.Traefik: "--configFile"}[srv.kind]
		if (name == flag || srv.kind == entrance.Traefik && strings.EqualFold(name, flag)) && filepath.IsAbs(v) && filepath.Clean(v) != srv.first {
			return filepath.Clean(v)
		}
	}
	return ""
}

// calm keeps reading from waiting for a pipe or swallowing a huge file.
type calm struct{ fs.FS }

func (c calm) Open(name string) (fs.File, error) {
	st, err := fs.Stat(c.FS, name)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() && (!st.Mode().IsRegular() || st.Size() > 64<<20) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return c.FS.Open(name)
}

type build struct {
	version string
	can     []string
	at      time.Time
}

var number = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)+`)

// build asks the program for its version, with the rights of nobody, once for
// each program file.
func (h *helper) build(ctx context.Context, srv server) build {
	p := srv.program()
	st, err := os.Stat(p)
	if err != nil {
		return build{can: []string{}}
	}
	h.mu.Lock()
	b, ok := h.builds[p]
	h.mu.Unlock()
	if ok && b.at.Equal(st.ModTime()) {
		return b
	}
	arg := map[string]string{entrance.Caddy: "version", entrance.Nginx: "-V", entrance.Apache: "-v", entrance.Traefik: "version"}[srv.kind]
	out, err := h.sys.Ask(ctx, p, arg)
	b = build{version: number.FindString(out), can: []string{}, at: st.ModTime()}
	switch srv.kind {
	case entrance.Caddy:
		b.can = []string{"gate", "traffic"}
	case entrance.Nginx:
		if strings.Contains(out, "http_auth_request_module") {
			b.can = append(b.can, "gate")
		}
		b.can = append(b.can, "traffic")
	}
	if err == nil {
		h.mu.Lock()
		if h.builds == nil {
			h.builds = map[string]build{}
		}
		h.builds[p] = b
		h.mu.Unlock()
	}
	return b
}

type tested struct {
	of     uint64
	at     time.Time
	broken *api.Broken
}

// broken lets the web server test the settings that are on the disk. The
// answer is kept as long as no file changes, at most ten minutes, because
// certificates lie elsewhere.
func (h *helper) broken(ctx context.Context, srv server, u *units.Unit) (*api.Broken, error) {
	of := fingerprint(srv.tree, h.layout.Root)
	h.mu.Lock()
	t, ok := h.tests[srv.kind]
	h.mu.Unlock()
	if ok && t.of == of && time.Since(t.at) < 10*time.Minute {
		return t.broken, nil
	}
	b, err := h.test(ctx, srv, u)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tests == nil {
		h.tests = map[string]tested{}
	}
	h.tests[srv.kind] = tested{of, time.Now(), b}
	return b, nil
}

// fingerprint changes when a file below the folders does.
func fingerprint(dirs ...string) uint64 {
	f := fnv.New64a()
	left := 20_000
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if left--; left < 0 {
				return fs.SkipAll
			}
			if err != nil {
				return nil //nolint:nilerr // what cannot be read is left out
			}
			if i, err := e.Info(); err == nil {
				f.Write([]byte(p))
				_ = binary.Write(f, binary.LittleEndian, []int64{i.Size(), i.ModTime().UnixNano(), int64(i.Mode())})
			}
			return nil
		})
	}
	return f.Sum64()
}

// test asks the web server itself. Caddy does it with its own account, because
// it would otherwise create logs that it cannot write to later.
func (h *helper) test(ctx context.Context, srv server, u *units.Unit) (*api.Broken, error) {
	as := outside.As{Like: srv.unit}
	if srv.kind == entrance.Caddy {
		as.Account = u.Account
	}
	argv := slices.Clone(srv.test)
	if srv.kind == entrance.Nginx {
		argv[0] = srv.program()
	}
	said, err := h.sys.Run(ctx, 30*time.Second, as, argv...)
	if x := new(outside.ExitError); err == nil || !errors.As(err, &x) {
		return nil, err
	}
	var words strings.Builder // without Caddy's own log
	for l := range strings.Lines(said) {
		if !strings.HasPrefix(l, "{") {
			words.WriteString(l)
		}
	}
	file, line, text := svc.Where(words.String())
	// These words go to people and into logs, where secret names do not belong.
	b := &api.Broken{File: secretPart.ReplaceAllString(file, ""), Text: secretPart.ReplaceAllString(text, "")}
	b.Line, _ = strconv.Atoi(line)
	return b, nil
}

// presentError is DOM-10-E2.
func presentError(b *api.Broken) error {
	return fault.Spec("DOM-10-E2").With("file", b.File).With("line", b.Line).WithDetail(b.Text)
}

// holders are the programs on the two ports of the web.
func (h *helper) holders() ([]api.Holder, error) {
	out := []api.Holder{}
	l, err := h.sys.Ports()
	if err != nil {
		return nil, err
	}
	for _, e := range l {
		if e.Port != h.layout.HTTP && e.Port != h.layout.HTTPS {
			continue
		}
		x := api.Holder{Port: e.Port, Program: e.Program, Address: strings.Join(e.Addresses, ", ")}
		switch {
		case e.Unit.Kind == "container":
			x.Container = strings.TrimPrefix(e.Unit.ID, "container:")
		case e.Program == "docker-proxy":
			x.Container = published(e.Port)
		case e.Unit.Kind != "":
			x.Unit = e.Unit.Name
		}
		out = append(out, x)
	}
	return out, nil
}

var containerFolder = regexp.MustCompile(`^[0-9a-f]{64}$`)

// published finds the container behind a forwarder of the engine in the
// engine's own records. If they lie elsewhere, the id stays "unknown".
func published(port int) string {
	const dir = "/var/lib/docker/containers"
	l, _ := os.ReadDir(dir)
	for _, e := range l {
		if !containerFolder.MatchString(e.Name()) {
			continue
		}
		var c struct {
			State           struct{ Running bool }
			NetworkSettings struct {
				Ports map[string][]struct{ HostPort string }
			}
		}
		b, err := small(filepath.Join(dir, e.Name(), "config.v2.json"), 4<<20)
		if err != nil || json.Unmarshal(b, &c) != nil || !c.State.Running {
			continue
		}
		for _, p := range c.NetworkSettings.Ports {
			for _, x := range p {
				if x.HostPort == strconv.Itoa(port) {
					return e.Name()
				}
			}
		}
	}
	return "unknown"
}

// offers is Caddy, or nginx where the system has no Caddy. Nothing is offered
// beside a present web server: NOVA adds its addresses there.
func (h *helper) offers(ctx context.Context, l api.Look) ([]string, error) {
	if len(l.Servers) > 0 || len(l.Holders) > 0 {
		return []string{}, nil
	}
	if outside.Apt() {
		for _, k := range []string{entrance.Caddy, entrance.Nginx} {
			if s, err := h.sys.Ask(ctx, "/usr/bin/apt-cache", "show", "--no-all-versions", h.table[k].packages[0]); err == nil && strings.Contains(s, "Package: ") {
				return []string{k}, nil
			}
		}
		return []string{}, ctx.Err()
	}
	// dnf needs seconds for the same question. Caddy comes from EPEL there.
	files, _ := filepath.Glob("/etc/yum.repos.d/epel*.repo")
	for _, f := range files {
		if b, err := small(f, 1<<20); err == nil && epel(b) {
			return []string{entrance.Caddy}, nil
		}
	}
	return []string{entrance.Nginx}, nil
}

// epel tells whether the section [epel] is switched on.
func epel(b []byte) bool {
	in, on := false, false
	for l := range bytes.Lines(b) {
		s := strings.ReplaceAll(strings.TrimSpace(string(l)), " ", "")
		if strings.HasPrefix(s, "[") {
			in = s == "[epel]"
			on = on || in // the start value is on
		} else if in && strings.HasPrefix(s, "enabled=") {
			return s == "enabled=1" || strings.EqualFold(s, "enabled=true")
		}
	}
	return on
}

// layoutOf fills what depends on the web server and on its other sites.
func (h *helper) layoutOf(ctx context.Context, srv server, n note) (entrance.Layout, error) {
	l := h.layout
	l.Version, l.NoIPv6 = h.build(ctx, srv).version, !exists("/proc/net/if_inet6")
	if n.Installed && srv.kind == entrance.Caddy {
		l.AdminSocket, l.Global = adminSocket, h.at("global", "*.caddy")
	}
	l.Vault = h.vault()
	found, err := h.foreign(srv.kind, srv.first)
	if err != nil {
		return l, err
	}
	l.Alone = len(found) == 0
	for _, f := range found {
		for _, a := range f.Listens {
			if !slices.Contains(l.Addresses, a) {
				l.Addresses = append(l.Addresses, a)
			}
		}
	}
	if srv.kind == entrance.Apache {
		said, err := h.dump(ctx, srv)
		if err != nil {
			return l, err
		}
		l.Modules = loaded(said)
		l.Listen = h.unheard(said, l.Modules)
	}
	return l, nil
}

// foreign are the present sites that are not in NOVA's folder.
func (h *helper) foreign(kind, first string) ([]entrance.FoundSite, error) {
	found, err := h.lang.read(kind, first, calm{os.DirFS("/")})
	return slices.DeleteFunc(found, func(f entrance.FoundSite) bool { return strings.HasPrefix(f.File, h.layout.Root+"/") }), err
}

// group is the one that may read NOVA's files besides root: that of Caddy,
// which never has more rights than its account. The others read as root.
func (h *helper) group(ctx context.Context, srv server) (int, error) {
	if srv.kind != entrance.Caddy {
		return 0, nil
	}
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil || u.Account == "" || u.Account == "root" {
		return 0, err
	}
	a, err := user.Lookup(u.Account)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(a.Gid)
}

// ownPorts are those of NOVA and, for Caddy, its door for new settings: a
// target there would let visitors change the web server.
func (h *helper) ownPorts(kind string) ([]int, error) {
	out := []int{8443, 8444} // also while they do not run
	if kind == entrance.Caddy {
		out = append(out, 2019)
	}
	l, err := h.sys.Ports()
	if err != nil {
		return nil, err
	}
	for _, e := range l {
		if e.Unit.Kind == "nova" {
			out = append(out, e.Port)
		}
	}
	return out, nil
}
