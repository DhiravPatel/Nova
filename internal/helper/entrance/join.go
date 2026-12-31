package web

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
)

// join has a present web server read NOVA's folder. It adds one file, or one
// marked piece at the end of the Caddyfile, and nothing else changes.
func (h *helper) join(c *ops.Call, in api.JoinIn) (out api.Server, err error) {
	srv, ok := h.table[in.Kind]
	if len(h.table) > 0 && (!ok || in.Kind == entrance.Traefik) {
		return out, fault.Invalid("kind", "NOVA cannot add addresses to this web server.")
	}
	free, err := h.settled(c)
	if err != nil {
		return out, err
	}
	defer free()
	n, err := h.note()
	if err != nil {
		return out, err
	}
	again := false
	if gone, err := h.vanished(c, n); err != nil {
		return out, err
	} else if n.Ready && !gone && n.Kind == in.Kind {
		if h.intact(srv, n) {
			return h.answer(c, in.Kind)
		}
		again = true // only NOVA's line is missing: the addresses are still there
	}
	if !again {
		if err := h.vacate(c, n); err != nil {
			return out, err
		}
	}
	u, err := h.sys.Unit(c, srv.unit)
	if units.Missing(err) || err == nil && (u.Load != "loaded" || srv.program() == "") {
		return out, fault.New(404, "DOM-NO-SERVER", "This web server is not on this server any more.", "Look for web servers again.")
	}
	if err != nil {
		return out, err
	}
	if f := h.elsewhere(c, srv); f != "" {
		return out, fault.New(409, "DOM-ELSEWHERE", "This web server uses settings in an unusual place, so NOVA only reads them.", "Add addresses by hand.").With("file", f)
	}
	if b, err := h.test(c, srv, u); err != nil {
		return out, err
	} else if b != nil {
		return out, presentError(b)
	}
	if err := c.Err(); err != nil {
		return out, err
	}
	ctx := context.WithoutCancel(c)
	if again {
		if err := h.enter(ctx, srv, u, &n); err != nil {
			return out, broken(err, h.unread(srv, n))
		}
		return h.answer(c, in.Kind)
	}
	n = note{Kind: in.Kind, Role: api.Add, Certificates: map[string]string{}}
	if err = h.enter(ctx, srv, u, &n); err == nil {
		if n.Certificates, err = h.inForce(); err == nil {
			n.Ready = true
			err = h.write(noteFile, n)
		}
	}
	if err != nil {
		return out, broken(err, h.leave(ctx, srv, n, true))
	}
	return h.answer(c, in.Kind)
}

func (h *helper) answer(ctx context.Context, kind string) (api.Server, error) {
	s, err := h.server(ctx, kind)
	if err == nil && s == nil {
		err = fault.NotFound()
	}
	if err != nil {
		return api.Server{}, err
	}
	return *s, nil
}

// enter does the work. Each step is in the note before it happens, so that
// leave can undo it at any point.
func (h *helper) enter(ctx context.Context, srv server, u *units.Unit, n *note) (err error) {
	if srv.kind == entrance.Caddy {
		var b []byte
		if b, err = small(srv.first, 16<<20); err != nil {
			return err
		}
		l, err := h.layoutOf(ctx, srv, *n)
		if err != nil {
			return err
		}
		if n.Added, err = ending(b, h.lang.include(srv.kind, l)); err != nil {
			return err
		}
		if err := h.write(noteFile, n); err != nil {
			return err
		}
		if err := rewrite(srv.first, append(b, n.Added...)); err != nil {
			return err
		}
	} else {
		if n.Added, err = drop(srv); err != nil {
			return err
		}
		if err := h.write(noteFile, n); err != nil {
			return err
		}
		if err := h.switchModules(ctx, srv, n); err != nil {
			return err
		}
		l, err := h.layoutOf(ctx, srv, *n)
		if err != nil {
			return err
		}
		if err := safety.Place(n.Added, h.lang.include(srv.kind, l), 0o644, -1, -1); err != nil {
			return err
		}
	}
	if err := h.selinux(ctx, n); err != nil {
		return err
	}
	gid, err := h.group(ctx, srv)
	if err != nil {
		return err
	}
	if err := h.regroup(gid); err != nil {
		return err
	}
	if b, err := h.test(ctx, srv, u); err != nil {
		return err
	} else if b != nil {
		return unhealthy(b.Text)
	}
	if srv.kind == entrance.Apache {
		if err := h.included(ctx, srv, n.Added); err != nil {
			return err
		}
	}
	if u.Active == "active" {
		return h.reload(ctx, srv)
	}
	return nil
}

// intact tells whether the web server still reads NOVA's folder. Whoever
// installs it anew, or tidies its settings, takes the line for that away.
func (h *helper) intact(srv server, n note) bool {
	if srv.kind != entrance.Caddy {
		b, err := small(n.Added, 1<<20)
		return err == nil && strings.Contains(string(b), h.layout.Root)
	}
	b, err := small(srv.first, 16<<20)
	if n.Installed {
		return err == nil && strings.Contains(string(b), h.layout.Root)
	}
	_, there := without(b, n.Added)
	return err == nil && n.Added != "" && there
}

// unread takes the line away that lets the web server read NOVA's folder.
func (h *helper) unread(srv server, n note) error {
	if n.Added == "" {
		return nil
	}
	if srv.kind != entrance.Caddy {
		if !slices.Contains(srv.drops, n.Added) {
			return errors.New("the note about the added file is damaged")
		}
		if err := os.Remove(n.Added); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := small(srv.first, 16<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if rest, there := without(b, n.Added); there {
		return rewrite(srv.first, rest)
	}
	return nil
}

// leave undoes enter, as far as it came. The packages stay.
func (h *helper) leave(ctx context.Context, srv server, n note, reload bool) error {
	if err := h.unread(srv, n); err != nil {
		return err
	}
	if len(n.Modules) > 0 {
		if _, err := h.sys.Run(ctx, time.Minute, outside.As{}, append([]string{"/usr/sbin/a2dismod", "--quiet", "--force"}, n.Modules...)...); err != nil {
			return err
		}
	}
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return err
	}
	if len(n.Modules) > 0 {
		// Somebody may use them by now. Then they stay on.
		if b, err := h.test(ctx, srv, u); err == nil && b != nil {
			if _, err := h.sys.Run(ctx, time.Minute, outside.As{}, append([]string{"/usr/sbin/a2enmod", "--quiet"}, n.Modules...)...); err != nil {
				return err
			}
		}
	}
	if err := h.selinuxBack(ctx, n); err != nil {
		return err
	}
	if err := link(h.at("current"), ""); err != nil {
		return err
	}
	if err := errors.Join(os.RemoveAll(h.at("versions")), os.Remove(h.at(noteFile))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if reload && u.Active == "active" {
		return h.reload(ctx, srv)
	}
	return nil
}

func (h *helper) part(c *ops.Call, _ struct{}) (out struct{}, err error) {
	free, err := h.settled(c)
	if err != nil {
		return out, err
	}
	defer free()
	n, srv, err := h.ready()
	if err != nil {
		return out, err
	}
	if n.Installed || len(n.Parked) > 0 {
		return out, fault.New(409, "DOM-IN-USE", "NOVA is responsible for this web server, so it cannot only watch it.", "Give the addresses that were taken over back first.").With("files", n.Parked)
	}
	return out, h.leave(context.WithoutCancel(c), srv, n, true)
}

// vanished says that somebody removed the web server NOVA works with, or
// put another installation in the place of the one that NOVA had made.
func (h *helper) vanished(ctx context.Context, n note) (bool, error) {
	srv, ok := h.table[n.Kind]
	if !n.Ready || !ok {
		return false, nil
	}
	u, err := h.sys.Unit(ctx, srv.unit)
	if units.Missing(err) || err == nil && u.Load == "not-found" {
		return true, nil
	}
	return err == nil && n.Installed && !h.intact(srv, n), err
}

// vacate makes room for a web server: NOVA works with one at a time. One that
// somebody removed is forgotten; Core sends its addresses to the next one.
func (h *helper) vacate(ctx context.Context, n note) error {
	if !n.Ready {
		return h.unready(ctx, n)
	}
	gone, err := h.vanished(ctx, n)
	switch {
	case err != nil:
		return err
	case !gone:
		return fault.New(409, "DOM-JOINED", "NOVA already works with a web server.", "Use the present one, or take NOVA out of it first.").With("kind", n.Kind)
	case len(n.Parked) > 0:
		// These files belong to somebody, and only that web server reads them.
		return fault.New(409, "DOM-GONE", "The web server whose addresses NOVA took over was removed from this server.", "Install it again. Its former files are kept in "+h.at("parked")+".").With("kind", n.Kind).With("files", n.Parked)
	}
	ctx, srv := context.WithoutCancel(ctx), h.table[n.Kind]
	if err := h.unread(srv, n); err != nil {
		return err
	}
	if n.Start != "" && (!exists(filepath.Dir(n.Start)) || exists(n.Start) && !h.intact(srv, n)) {
		// The file of the package went with the package, or a new one is there.
		if err := os.Remove(h.parked(n.Start)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := errors.Join(link(h.at("current"), ""), os.RemoveAll(h.at("versions"))); err != nil {
		return err
	}
	return h.uninstall(ctx, srv, n, false)
}

// unready clears away what an interrupted attempt left.
func (h *helper) unready(ctx context.Context, n note) error {
	srv, ok := h.table[n.Kind]
	if n.Ready || !ok {
		return nil
	}
	if n.Installed {
		return h.uninstall(context.WithoutCancel(ctx), srv, n, false)
	}
	return h.leave(context.WithoutCancel(ctx), srv, n, false)
}

// recover puts everything in order that a killed process or a power cut left.
func (h *helper) recover(ctx context.Context, reload bool) error {
	n, err := h.note()
	if err != nil {
		return err
	}
	if !exists(h.at(openFile)) && (n.Kind == "" || n.Ready) {
		return nil
	}
	free, err := h.lock(ctx, 0)
	if err != nil {
		return nil // somebody is at work right now
	}
	defer free()
	if err := h.back(ctx, reload); err != nil {
		return err
	}
	if n, err = h.note(); err != nil {
		return err
	}
	return h.unready(ctx, n)
}

// ---- Caddy: one marked piece -------------------------------------------------

const (
	markOpen  = "# NOVA: addresses that were set up in NOVA. This part is taken out together with it."
	markClose = "# NOVA: end"
)

// ending is the text that is put behind a Caddyfile.
func ending(b, include []byte) (string, error) {
	if strings.Contains(string(b), markOpen) {
		return "", fault.New(409, "DOM-JOINED", "The settings of this web server already hold a part of NOVA.", "Remove the part between the two marks by hand, and try again.")
	}
	if single(string(b)) {
		return "", fault.New(409, "DOM-SINGLE", "The present settings of Caddy hold one address without braces, so nothing can be added after it.", "Put braces around the rules of this address, and try again.")
	}
	s := markOpen + "\n" + strings.TrimSpace(string(include)) + "\n" + markClose + "\n"
	if len(b) > 0 && b[len(b)-1] != '\n' {
		s = "\n" + s
	}
	return s, nil
}

// single recognises the short form of a Caddyfile, in which the first line is
// the address and all others belong to it.
func single(s string) bool {
	depth := 0
	for l := range strings.Lines(s) {
		w := strings.Fields(l)
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		if i := slices.IndexFunc(w, func(x string) bool { return strings.HasPrefix(x, "#") }); i > 0 {
			w = w[:i]
		}
		last := w[len(w)-1]
		switch {
		case depth > 0 && last == "{":
			depth++
		case depth > 0 && w[0] == "}":
			depth--
		case depth == 0 && last == "{":
			if len(w) > 1 {
				return false // an address or a snippet with braces
			}
			depth++ // global settings
		case depth == 0 && w[0] == "import":
		case depth == 0 && strings.HasSuffix(last, ","): // more addresses follow
		case depth == 0:
			return true
		}
	}
	return false
}

// without cuts the marked piece out, also if somebody wrote behind it.
func without(b []byte, added string) ([]byte, bool) {
	before, after, there := strings.Cut(string(b), added)
	return []byte(before + after), there
}

// rewrite replaces a file of the web server and leaves its rights as they are.
func rewrite(p string, b []byte) error {
	st, err := os.Lstat(p)
	if err != nil {
		return err
	}
	x, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || !ok {
		return fault.New(409, "DOM-FILE", p+" is not an ordinary file, so NOVA does not change it.", "Put an ordinary file in its place.").With("path", p)
	}
	return safety.Place(p, b, st.Mode().Perm(), int(x.Uid), int(x.Gid))
}

// ---- nginx and Apache: one file ------------------------------------------------

// drop chooses the place for NOVA's file: in the last folder that the web
// server reads.
func drop(srv server) (string, error) {
	inside := srv.drops
	if srv.kind == entrance.Nginx {
		b, err := small(srv.first, 16<<20)
		if err != nil {
			return "", err
		}
		inside = nil
		for _, g := range slices.Backward(httpIncludes(string(b))) {
			if !filepath.IsAbs(g) {
				g = filepath.Join(srv.tree, g)
			}
			for _, d := range srv.drops {
				if ok, _ := filepath.Match(g, d); ok {
					inside = append(inside, d)
				}
			}
		}
	}
	for _, d := range inside {
		if st, err := os.Stat(filepath.Dir(d)); err != nil || !st.IsDir() {
			continue
		}
		if exists(d) {
			return "", fault.New(409, "DOM-FILE", "The file "+d+" is already there.", "Move it away and try again.").With("path", d)
		}
		return d, nil
	}
	return "", fault.New(409, "DOM-NO-FOLDER", "The web server reads no folder in which NOVA could add a file.", "Add this line to its settings for websites: include "+srv.tree+"/conf.d/*.conf;").With("file", srv.first)
}

var nginxWord = regexp.MustCompile(`#[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[{};]|[^\s{};"']+`)

// httpIncludes lists what the block http of nginx.conf includes, in this order.
func httpIncludes(s string) (l []string) {
	var words, blocks []string
	for _, w := range nginxWord.FindAllString(s, -1) {
		switch {
		case strings.HasPrefix(w, "#"):
		case w == "{":
			blocks, words = append(blocks, strings.Join(words, " ")), nil
		case w == "}":
			blocks, words = blocks[:max(0, len(blocks)-1)], nil
		case w == ";":
			if len(words) == 2 && words[0] == "include" && len(blocks) == 1 && blocks[0] == "http" {
				l = append(l, strings.Trim(words[1], `"'`))
			}
			words = nil
		default:
			words = append(words, w)
		}
	}
	return l
}

// needed are the modules of Apache for what NOVA writes. It uses HTTP/2 only if
// that is there.
var needed = append(slices.Clone(entrance.ApacheModules), "http2")

var moduleLine = regexp.MustCompile(`(?m)^\s*([a-z0-9_]+)_module \((?:static|shared)\)`)

func (h *helper) modules(ctx context.Context, srv server) (l []string, err error) {
	said, err := h.dump(ctx, srv)
	return loaded(said), err
}

// dump has Apache list its modules and the files that it reads, in one go,
// because each start of it takes a small server a quarter of a second.
func (h *helper) dump(ctx context.Context, srv server) (string, error) {
	said, err := h.sys.Run(ctx, 30*time.Second, outside.As{Like: srv.unit}, srv.test[0], "-t", "-D", "DUMP_MODULES", "-D", "DUMP_INCLUDES")
	if err != nil {
		return "", fmt.Errorf("the modules and files of Apache could not be listed: %w", err)
	}
	return said, nil
}

func loaded(said string) (l []string) {
	for _, m := range moduleLine.FindAllStringSubmatch(said, -1) {
		l = append(l, m[1])
	}
	return l
}

// switchModules switches missing modules on, by the means of Debian. Elsewhere
// it says which ones are missing.
func (h *helper) switchModules(ctx context.Context, srv server, n *note) error {
	if srv.kind != entrance.Apache {
		return nil
	}
	have, err := h.modules(ctx, srv)
	if err != nil {
		return err
	}
	var missing []string
	for _, m := range needed {
		// The oldest way of working cannot speak HTTP/2.
		if !slices.Contains(have, m) && (m != "http2" || !slices.Contains(have, "mpm_prefork") && exists("/etc/apache2/mods-available/http2.load")) {
			missing = append(missing, m)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	for _, m := range missing {
		if !exists("/usr/sbin/a2enmod") || !exists("/etc/apache2/mods-available/"+m+".load") {
			return fault.New(409, "DOM-MODULES", "Apache lacks modules that NOVA needs: "+strings.Join(missing, ", ")+".", "Install or switch on these modules, and try again.").With("modules", missing)
		}
	}
	n.Modules = withNeeds("/etc/apache2", missing)
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	_, err = h.sys.Run(ctx, time.Minute, outside.As{}, append([]string{"/usr/sbin/a2enmod", "--quiet"}, n.Modules...)...)
	return err
}

// withNeeds adds the modules that others need and that are off: a2enmod
// switches them on by itself, and part has to know them.
func withNeeds(dir string, l []string) []string {
	l = slices.Clone(l)
	for i := 0; i < len(l); i++ {
		b, _ := small(filepath.Join(dir, "mods-available", l[i]+".load"), 64<<10)
		for s := range strings.Lines(string(b)) {
			if s, ok := strings.CutPrefix(s, "# Depends:"); ok {
				for _, m := range strings.Fields(s) {
					if moduleName.MatchString(m) && !slices.Contains(l, m) && !exists(filepath.Join(dir, "mods-enabled", m+".load")) {
						l = append(l, m)
					}
				}
			}
		}
	}
	return l
}

var moduleName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,60}$`)

// included asks Apache whether it really reads the file.
func (h *helper) included(ctx context.Context, srv server, p string) error {
	said, err := h.dump(ctx, srv)
	if err != nil {
		return err
	}
	if !strings.Contains(said, p) {
		return fault.New(409, "DOM-NO-FOLDER", "Apache does not read the folder "+filepath.Dir(p)+".", "Add this line to its settings: IncludeOptional "+filepath.Dir(p)+"/*.conf").With("file", srv.first)
	}
	return nil
}

var (
	includedFile = regexp.MustCompile(`(?m)^\s*\([0-9*]+\)\s+(/\S.*)$`)
	apacheLine   = regexp.MustCompile(`(?i)^\s*(listen|<ifmodule|</ifmodule)\s*([^\s>]*)`)
)

// unheard are the two ports of the web for which no file but NOVA's own has a
// Listen line.
func (h *helper) unheard(said string, modules []string) (out []int) {
	heard := []string{}
	for _, m := range includedFile.FindAllStringSubmatch(said, -1) {
		if p := strings.TrimSpace(m[1]); !strings.HasPrefix(p, h.layout.Root+"/") {
			if b, err := small(p, 16<<20); err == nil {
				heard = append(heard, listens(string(b), modules)...)
			}
		}
	}
	for _, p := range []int{h.layout.HTTP, h.layout.HTTPS} {
		if !slices.Contains(heard, strconv.Itoa(p)) {
			out = append(out, p)
		}
	}
	return out
}

// listens reads the ports of Listen lines that count with these modules.
func listens(s string, modules []string) (l []string) {
	var on []bool
	for line := range strings.Lines(s) {
		m := apacheLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		switch strings.ToLower(m[1]) {
		case "<ifmodule":
			name, not := strings.CutPrefix(m[2], "!")
			name = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(name, "mod_"), ".c"), "_module")
			on = append(on, slices.Contains(modules, name) != not)
		case "</ifmodule":
			on = on[:max(0, len(on)-1)]
		case "listen":
			if !slices.Contains(on, false) {
				l = append(l, m[2][strings.LastIndex(m[2], ":")+1:])
			}
		}
	}
	return l
}
