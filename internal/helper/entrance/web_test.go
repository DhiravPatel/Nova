package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// client speaks with the operations as Core does.
type client struct {
	t    *testing.T
	dial rpc.Dialer
	key  *ticket.Issuer
}

func serve(t *testing.T, h *helper) *client {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	dir, err := os.MkdirTemp("/tmp", "ent")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	r := ops.New("helper")
	h.register(r)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "helper", ""), log), Log: log}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return &client{t: t, dial: rpc.Unix(filepath.Join(dir, "s")), key: ticket.NewIssuer(key)}
}

func (c *client) request(op string, in any) rpc.Request {
	p, _ := json.Marshal(in)
	tk, err := c.key.Issue(ticket.Claims{Audience: "helper", Person: "p", Op: op, Audit: "a"}, p)
	if err != nil {
		c.t.Fatal(err)
	}
	return rpc.Request{Op: op, Ticket: tk, Params: p}
}

func do[Out any](c *client, op string, in any) (out Out, err error) {
	c.t.Helper()
	b, err := rpc.Do(c.t.Context(), c.dial, c.request(op, in))
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	return out, err
}

// exchangeWith applies a state; answer decides after the reload.
func (c *client) exchangeWith(in api.ApplyIn, answer func(*rpc.Call)) (a api.Applied, k api.Kept, err error) {
	c.t.Helper()
	call, err := rpc.Open(c.t.Context(), c.dial, c.request(api.OpApply, in))
	if err != nil {
		c.t.Fatal(err)
	}
	defer call.Close()
	m, err := call.Recv()
	if err != nil {
		return a, k, err
	}
	_ = json.Unmarshal(m.Message, &a)
	answer(call)
	if m, err = call.Recv(); err != nil {
		return a, k, err
	}
	return a, k, json.Unmarshal(m.Message, &k)
}

func yes(call *rpc.Call)  { _ = call.Send(api.Keep{Keep: true}) }
func no(call *rpc.Call)   { _ = call.Send(api.Keep{}) }
func gone(call *rpc.Call) { call.Close() }

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

// fake is a web server that reads its files at a reload, as a real one does.
type fake struct {
	mu      sync.Mutex
	h       *helper
	active  bool
	seen    []string // the versions it read
	refuse  bool     // its test fails
	dies    bool     // it ends at the next reload
	removed bool     // somebody removed the package
	reloads int
}

func (f *fake) Unit(_ context.Context, name string) (*units.Unit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "nginx.service" || f.removed {
		return nil, units.ErrNoUnit
	}
	u := &units.Unit{Name: name, Load: "loaded", Active: "inactive"}
	if f.active {
		u.Active = "active"
	}
	return u, nil
}
func (f *fake) Args(context.Context, string) []string { return nil }
func (f *fake) Act(_ context.Context, method, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active = !f.dies; f.dies {
		f.dies = false
		return errors.New("ended")
	}
	f.reloads++
	s, _ := os.Readlink(f.h.at("current"))
	f.seen = append(f.seen, filepath.Base(s))
	return nil
}
func (f *fake) Enable(context.Context, string, bool) error { return nil }
func (f *fake) Run(context.Context, time.Duration, outside.As, ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := os.ReadFile(f.h.at("current", "a.conf"))
	if f.refuse || strings.Contains(string(b), "bad") {
		s := `nginx: [emerg] unknown directive "bad" in /etc/nova-entrance/current/a.conf:3`
		return s, &outside.ExitError{Err: errors.New("nginx exit-code"), Said: s}
	}
	return "", nil
}
func (f *fake) Ask(context.Context, ...string) (string, error) {
	return "nginx version: nginx/1.24.0 --with-http_auth_request_module", nil
}
func (f *fake) Ports() ([]ports.Entry, error) { return []ports.Entry{}, nil }

// set changes the fake while the helper may look at it.
func (f *fake) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *fake) count() (n int) { f.set(func() { n = f.reloads }); return n }
func (f *fake) on() (on bool)  { f.set(func() { on = f.active }); return on }

func (f *fake) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[len(f.seen)-1]
}

const present = "events {}\nhttp {\n  include \"sites/*\"; # sites\n}\n"

// world is a present nginx in a folder of the test.
func world(t *testing.T) (*helper, *fake) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(dir, "nginx")
	for _, d := range []string{filepath.Join(tree, "sites"), filepath.Join(dir, "www/shop")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	program := write(t, filepath.Join(dir, "program"), "x")
	first := write(t, filepath.Join(tree, "nginx.conf"), present)
	write(t, filepath.Join(tree, "sites/shop.conf"), "server shop.example")
	write(t, filepath.Join(tree, "sites/odd.conf"), "server odd.example special")
	srv := server{kind: entrance.Nginx, unit: "nginx.service", programs: []string{program}, first: first, tree: tree, test: []string{program, "-t"}, drops: []string{filepath.Join(tree, "sites/zz-nova-entrance.conf")}}
	h := &helper{layout: entrance.Layout{Root: filepath.Join(dir, "etc"), Proof: filepath.Join(dir, "proof"), HTTP: 80, HTTPS: 443},
		table: map[string]server{entrance.Nginx: srv}, patience: 400 * time.Millisecond, shows: filepath.Join(dir, "shows"), roots: func() []string { return []string{filepath.Join(dir, "www")} }}
	h.lang = language{
		check: func(s *entrance.State, r entrance.Rules) error {
			for _, x := range s.Sites {
				if x.Certificate != "" && !r.Certificates[x.Certificate] {
					return fault.Invalid("certificate", "missing")
				}
			}
			return nil
		},
		render: func(_ string, s *entrance.State, _ entrance.Layout) (map[string][]byte, error) {
			text := "good"
			if s.Oldest == "bad" {
				text = "bad"
			}
			return map[string][]byte{"a.conf": []byte(text)}, nil
		},
		include: func(_ string, l entrance.Layout) []byte { return []byte("include " + l.Root + "/current/*;\n") },
		read: func(_, _ string, f fs.FS) (l []entrance.FoundSite, err error) {
			files, _ := fs.Glob(f, strings.TrimPrefix(tree, "/")+"/sites/*")
			for _, n := range files {
				b, _ := fs.ReadFile(f, n)
				w := strings.Fields(string(b))
				if len(w) < 2 || w[0] != "server" {
					continue
				}
				x := entrance.FoundSite{File: "/" + n, Line: 1, Names: w[1:2], Certificate: filepath.Join(dir, "crt"), Key: filepath.Join(dir, "key")}
				if len(w) == 2 {
					x.As = &entrance.Site{}
				}
				l = append(l, x)
			}
			return l, nil
		},
	}
	f := &fake{h: h, active: true}
	h.sys = f
	return h, f
}

func write(t *testing.T, p, s string) string {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func text(p string) string { b, _ := os.ReadFile(p); return string(b) }

func joined(t *testing.T) (*helper, *fake, *client) {
	t.Helper()
	h, f := world(t)
	c := serve(t, h)
	if _, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx}); err != nil {
		t.Fatal(err)
	}
	return h, f, c
}

func state(v int64) api.ApplyIn { return api.ApplyIn{State: entrance.State{Version: v}} }

// tree is every file below the folders with its content, to compare byte for byte.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, _ error) error {
		if e.Type()&fs.ModeSymlink != 0 {
			s, _ := os.Readlink(p)
			out[p] = "-> " + s
		} else if e.Type().IsRegular() {
			out[p] = text(p)
		}
		return nil
	})
	return out
}

func same(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || v != w {
			return false
		}
	}
	return true
}

func TestDOM10_T01_JoinAndPartLeaveNothing(t *testing.T) {
	h, f := world(t)
	c := serve(t, h)
	tree := h.table[entrance.Nginx].tree
	before := contents(t, tree)
	s, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx})
	if err != nil || s.Role != api.Add || s.Installed || len(s.Sites) != 2 || !slices.Contains(s.Can, "gate") || s.Version != "1.24.0" {
		t.Fatalf("%+v %v", s, err)
	}
	after := contents(t, tree)
	if len(after) != len(before)+1 || after[filepath.Join(tree, "sites/zz-nova-entrance.conf")] != "include "+h.layout.Root+"/current/*;\n" {
		t.Fatal(after)
	}
	// Twice is the same as once.
	if _, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx}); err != nil {
		t.Fatal(err)
	}
	if _, err := do[struct{}](c, api.OpPart, struct{}{}); err != nil {
		t.Fatal(err)
	}
	if !same(before, contents(t, tree)) || f.count() != 2 {
		t.Fatal("something stayed", f.count())
	}
	if n, _ := h.note(); n.Kind != "" {
		t.Fatalf("%+v", n)
	}
	// Reading and testing, but nothing else, when the present settings are broken (DOM-10-E2).
	f.set(func() { f.refuse = true })
	_, err = do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx})
	if x := fault.From(err); x.Code != "DOM-10-E2" || x.Data["line"] != float64(3) || !strings.HasSuffix(x.Data["file"].(string), "a.conf") {
		t.Fatalf("%+v", x)
	}
	if !same(before, contents(t, tree)) || f.count() != 2 {
		t.Fatal("it was changed all the same")
	}
}

func TestDOM02_ApplyKeepAndRefuse(t *testing.T) {
	h, f, c := joined(t)
	a, k, err := c.exchangeWith(state(1), yes)
	if err != nil || a.Version != 1 || k.Version != 1 || h.current() != 1 || exists(h.at(openFile)) {
		t.Fatal(a, k, err)
	}
	for name, answer := range map[string]func(*rpc.Call){"no": no, "silence": func(*rpc.Call) {}, "nonsense": func(c *rpc.Call) { _ = c.Send(map[string]int{"x": 1}) }, "bytes": func(c *rpc.Call) { _, _ = c.Write([]byte("yes")) }} {
		if _, k, err := c.exchangeWith(state(2), answer); err != nil || k.Version != 1 || h.current() != 1 || f.last() != number12(1) || exists(h.at(openFile)) || exists(h.at("versions", number12(2))) {
			t.Fatal(name, k, err, f.last())
		}
	}
	// Core disappears in the middle (DOM-R1).
	_, _, _ = c.exchangeWith(state(2), gone)
	for i := 0; exists(h.at(openFile)) && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if h.current() != 1 || f.last() != number12(1) || exists(h.at(openFile)) {
		t.Fatal("the change stayed without a yes")
	}
	if _, _, err := c.exchangeWith(state(1), yes); code(err) != "DOM-VERSION" {
		t.Fatal(err)
	}
}

func TestDOM02_T_BrokenStateNeverReachesTheServer(t *testing.T) {
	h, f, c := joined(t)
	if _, _, err := c.exchangeWith(state(1), yes); err != nil {
		t.Fatal(err)
	}
	n := f.count()
	bad := state(2)
	bad.State.Oldest = "bad"
	if _, _, err := c.exchangeWith(bad, yes); code(err) != "DOM-UNHEALTHY" || !strings.Contains(fault.From(err).Detail, "a.conf:3") {
		t.Fatal(err)
	}
	if h.current() != 1 || f.count() != n {
		t.Fatal("the server was reloaded", h.current(), f.count(), n)
	}
	// It ends at the reload: the former state starts again.
	f.set(func() { f.dies = true })
	if _, _, err := c.exchangeWith(state(3), yes); code(err) != "DOM-UNHEALTHY" || h.current() != 1 || !f.on() || f.last() != number12(1) {
		t.Fatal(err, h.current(), f.on())
	}
	// Somebody else broke the settings meanwhile.
	f.set(func() { f.refuse = true })
	if _, _, err := c.exchangeWith(state(4), yes); code(err) != "DOM-10-E2" || h.current() != 1 {
		t.Fatal(err)
	}
	f.set(func() { f.refuse, f.active = false, false })
	if _, _, err := c.exchangeWith(state(5), yes); code(err) != "DOM-STOPPED" {
		t.Fatal(err)
	}
}

func TestDOM02_OnlyOneExchange(t *testing.T) {
	h, _, c := joined(t)
	_, k, err := c.exchangeWith(state(1), func(call *rpc.Call) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := h.lock(ctx, time.Minute); code(err) != "BUSY" {
			t.Error(err)
		}
		yes(call)
	})
	if err != nil || k.Version != 1 {
		t.Fatal(k, err)
	}
}

// Every point at which the helper can be killed, and the next start.
func TestDOM02_KilledInTheMiddle(t *testing.T) {
	h, f, c := joined(t)
	srv := h.table[entrance.Nginx]
	if _, _, err := c.exchangeWith(state(1), yes); err != nil {
		t.Fatal(err)
	}
	shop := filepath.Join(srv.tree, "sites/shop.conf")
	before := contents(t, srv.tree)
	n, _ := h.note()
	x := exchange{From: 1, To: 2, Park: []string{shop}, Before: n}
	for _, reload := range []bool{true, false} {
		for step := range 5 {
			if err := h.version(2, map[string][]byte{"a.conf": []byte("good")}, 0); err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(h.at("parked"), 0o700)
			for i, do := range []func() error{
				func() error { return h.write(openFile, x) },
				func() error { return os.Rename(shop, h.parked(shop)) },
				func() error { return h.point(2) },
				func() error { m := n; m.Parked = []string{shop}; return h.write(noteFile, m) },
			} {
				if i < step {
					if err := do(); err != nil {
						t.Fatal(err)
					}
				}
			}
			count := f.count()
			next := &helper{layout: h.layout, shows: h.shows, table: h.table, sys: f, lang: h.lang} // a new process
			if err := next.recover(t.Context(), reload); err != nil {
				t.Fatal(step, err)
			}
			m, _ := h.note()
			if !same(before, contents(t, srv.tree)) || h.current() != 1 || exists(h.at(openFile)) || len(m.Parked) != 0 || exists(h.parked(shop)) {
				t.Fatal("not as before after step", step)
			}
			if got := f.count() - count; step > 0 && reload && got != 1 || !reload && got != 0 {
				t.Fatal("reloads", step, got)
			}
		}
	}
}

func TestDOM10_T03_TakeOverAndGiveBack(t *testing.T) {
	h, _, c := joined(t)
	tree := h.table[entrance.Nginx].tree
	shop, odd := filepath.Join(tree, "sites/shop.conf"), filepath.Join(tree, "sites/odd.conf")
	before := contents(t, tree)
	in := state(1)
	in.Park = []string{shop}
	if _, _, err := c.exchangeWith(in, no); err != nil || !same(before, contents(t, tree)) {
		t.Fatal("not given back", err)
	}
	if _, _, err := c.exchangeWith(in, yes); err != nil || exists(shop) {
		t.Fatal(err)
	}
	if _, err := do[struct{}](c, api.OpPart, struct{}{}); code(err) != "DOM-IN-USE" {
		t.Fatal(err)
	}
	outsideFile := write(t, filepath.Join(filepath.Dir(tree), "passwd"), "server x.example")
	_ = os.Symlink(filepath.Dir(tree), filepath.Join(tree, "out"))
	for _, p := range []string{odd, outsideFile, filepath.Join(tree, "nginx.conf"), filepath.Join(tree, "sites"), filepath.Join(tree, "sites/zz-nova-entrance.conf"),
		filepath.Join(tree, "out/passwd"), tree + "/sites/../../passwd", "sites/shop.conf", shop, ""} {
		bad := state(2)
		bad.Park = []string{p}
		if _, _, err := c.exchangeWith(bad, yes); !strings.HasPrefix(code(err), "DOM-1") && code(err) != "DOM-ADOPT" {
			t.Errorf("%q: %v", p, err)
		}
	}
	_ = os.Remove(filepath.Join(tree, "out"))
	back := state(2)
	back.Return = []string{outsideFile}
	if _, _, err := c.exchangeWith(back, yes); code(err) != "DOM-ADOPT" {
		t.Fatal(err)
	}
	back.Return = []string{shop}
	write(t, shop, "of somebody else")
	if _, _, err := c.exchangeWith(back, yes); code(err) != "DOM-ADOPT" || text(shop) != "of somebody else" {
		t.Fatal(err)
	}
	_ = os.Remove(shop)
	if _, _, err := c.exchangeWith(back, no); err != nil || exists(shop) {
		t.Fatal(err)
	}
	if _, _, err := c.exchangeWith(back, yes); err != nil || !same(before, contents(t, tree)) {
		t.Fatal(err)
	}
}

func TestDOM02_VersionsAreLimited(t *testing.T) {
	h, _, c := joined(t)
	for v := range int64(9) {
		if _, _, err := c.exchangeWith(state(v+1), yes); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := os.ReadDir(h.at("versions"))
	if len(l) != keepVersions || l[len(l)-1].Name() != number12(9) {
		t.Fatal(l)
	}
	st, err := os.Stat(h.at("versions", number12(9), "a.conf"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
}

// ---- Certificates --------------------------------------------------------------

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	x := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour * 999), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	b, err := x509.CreateCertificate(rand.Reader, x, x, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(b)
	return authority{c, k}
}

func (a authority) sign(t *testing.T, pub any, from, to time.Time, names ...string) *x509.Certificate {
	t.Helper()
	n, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	b, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: n, NotBefore: from, NotAfter: to, DNSNames: names, KeyUsage: x509.KeyUsageDigitalSignature}, a.cert, pub, a.key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(b)
	return c
}

func (a authority) issue(t *testing.T, c *client, id string, names ...string) *x509.Certificate {
	t.Helper()
	k, err := do[api.KeyOut](c, api.OpKey, api.KeyIn{ID: id, Names: names})
	if err != nil {
		t.Fatal(err)
	}
	r, err := x509.ParseCertificateRequest(k.Request)
	if err != nil || r.CheckSignature() != nil || !slices.Equal(r.DNSNames, names) {
		t.Fatal(r, err)
	}
	return a.sign(t, r.PublicKey, time.Now().Add(-time.Hour), time.Now().Add(48*time.Hour), names...)
}

func TestDOM03_StoreChecksEverything(t *testing.T) {
	h, _, c := joined(t)
	a := newAuthority(t)
	good := a.issue(t, c, "one", "shop.example", "www.shop.example")
	hour := time.Now().Add(time.Hour)
	stranger, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for name, l := range map[string][]*x509.Certificate{
		"another key": {a.sign(t, &stranger.PublicKey, time.Now().Add(-time.Hour), hour, "shop.example", "www.shop.example"), a.cert},
		"a name less": {a.sign(t, good.PublicKey, time.Now().Add(-time.Hour), hour, "shop.example"), a.cert},
		"expired":     {a.sign(t, good.PublicKey, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour), "shop.example", "www.shop.example"), a.cert},
		"not yet":     {a.sign(t, good.PublicKey, hour, hour.Add(time.Hour), "shop.example", "www.shop.example"), a.cert},
		"order":       {a.cert, good}, "foreign chain": {good, newAuthority(t).cert}, "nothing": {},
	} {
		if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM(l))}); code(err) != "DOM-CERTIFICATE" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if l, _ := h.inForce(); len(l) != 0 {
		t.Fatal(l)
	}
	s, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM([]*x509.Certificate{good, a.cert}))})
	if err != nil || s.Issuer != "Test CA" || len(s.Names) != 2 || s.Leaf != string(onePEM(good)) || len(s.Fingerprint) != 64 {
		t.Fatal(s, err)
	}
	for _, p := range []string{h.at(h.vault(), "one/current/key.pem"), h.at(h.vault(), "one/current/chain.pem")} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatal(p, st, err)
		}
	}
	if exists(h.at(h.vault(), "one/request")) {
		t.Fatal("the request stayed")
	}
	for _, id := range []string{"", "..", "a/b", ".x", "a\x00", strings.Repeat("a", 65)} {
		if _, err := do[api.KeyOut](c, api.OpKey, api.KeyIn{ID: id, Names: []string{"a.example"}}); code(err) != "INVALID" {
			t.Errorf("id %q: %v", id, err)
		}
	}
	for _, n := range []string{"", "a", "A.example", "*.example", "a.example\n", "10.0.0.1", "a b.example"} {
		if _, err := do[api.KeyOut](c, api.OpKey, api.KeyIn{ID: "x", Names: []string{n}}); code(err) != "INVALID" {
			t.Errorf("name %q: %v", n, err)
		}
	}
}

func TestDOM03_T_FormerCertificateComesBack(t *testing.T) {
	h, _, c := joined(t)
	a := newAuthority(t)
	put := func(l ...*x509.Certificate) error {
		_, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM(l))})
		return err
	}
	now := func() string { s, _ := os.Readlink(h.at(h.vault(), "one/current")); return s }
	first := a.issue(t, c, "one", "shop.example")
	if err := put(first, a.cert); err != nil {
		t.Fatal(err)
	}
	in := state(1)
	in.State.Sites = []entrance.Site{{ID: "s", Names: []string{"shop.example"}, Certificate: "one"}}
	if _, _, err := c.exchangeWith(in, yes); err != nil {
		t.Fatal(err)
	}
	second := a.issue(t, c, "one", "shop.example")
	if err := put(second, a.cert); err != nil || now() != folderOf(second) {
		t.Fatal(err, now())
	}
	// The exchange with the new one is not confirmed: the one in force returns.
	in.State.Version = 2
	if _, _, err := c.exchangeWith(in, no); err != nil || now() != folderOf(first) {
		t.Fatal(err, now())
	}
	// Both can be chosen again by their own certificate alone.
	if err := put(second); err != nil || now() != folderOf(second) {
		t.Fatal(err)
	}
	if err := put(first); err != nil || now() != folderOf(first) {
		t.Fatal(err)
	}
	for range 5 {
		if err := put(a.issue(t, c, "one", "shop.example"), a.cert); err != nil {
			t.Fatal(err)
		}
	}
	if l, _ := os.ReadDir(h.at(h.vault(), "one")); len(l) > keepCertificates+2 || !exists(h.at(h.vault(), "one", folderOf(first))) {
		t.Fatal(len(l), "or the one in force was removed")
	}
	if _, err := do[struct{}](c, api.OpForget, forgetIn{"one"}); code(err) != "DOM-IN-USE" {
		t.Fatal(err)
	}
	if _, _, err := c.exchangeWith(state(3), yes); err != nil {
		t.Fatal(err)
	}
	if _, err := do[struct{}](c, api.OpForget, forgetIn{"one"}); err != nil || exists(h.at(h.vault(), "one")) {
		t.Fatal(err)
	}
}

func TestDOM10_TakeReadsThePlacesItself(t *testing.T) {
	h, _, c := joined(t)
	tree := h.table[entrance.Nginx].tree
	a := newAuthority(t)
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := a.sign(t, &k.PublicKey, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "shop.example")
	kp, _ := keyPEM(k)
	write(t, filepath.Join(filepath.Dir(tree), "crt"), string(chainPEM([]*x509.Certificate{leaf, a.cert})))
	keyFile := write(t, filepath.Join(filepath.Dir(tree), "key"), string(kp))
	in := api.TakeIn{ID: "t", Kind: entrance.Nginx, File: filepath.Join(tree, "sites/shop.conf"), Name: "shop.example"}
	if s, err := do[api.Stored](c, api.OpTake, in); err != nil || s.Leaf != string(onePEM(leaf)) || !exists(h.at(h.vault(), "t/current/key.pem")) {
		t.Fatal(s, err)
	}
	for _, bad := range []api.TakeIn{{ID: "t", Kind: in.Kind, File: "/etc/shadow", Name: in.Name}, {ID: "t", Kind: in.Kind, File: in.File, Name: "other.example"}, {ID: "t", Kind: "x", File: in.File, Name: in.Name}} {
		if _, err := do[api.Stored](c, api.OpTake, bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	// What is in the file never comes back in an answer.
	write(t, keyFile, "secret words of somebody")
	if _, err := do[api.Stored](c, api.OpTake, in); code(err) != "DOM-CERTIFICATE" || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

// ---- Folders and small parts -----------------------------------------------------

func TestDOM02_FoldersOfSites(t *testing.T) {
	h, _ := world(t)
	www := h.roots()[0]
	away := t.TempDir()
	_ = os.MkdirAll(filepath.Join(www, "shop/.git"), 0o755)
	_ = os.Symlink(away, filepath.Join(www, "link"))
	_ = os.Symlink("shop", filepath.Join(www, "current"))
	_ = os.Symlink("shop/.git", filepath.Join(www, "sly"))
	for p, ok := range map[string]bool{www + "/shop": true, www + "/current": true, www: false, www + "/link": false, www + "/sly": false, www + "/shop/.git": false, www + "/shop/../..": false, "/etc": false, "shop": false, "": false, www + "x": false} {
		d, err := h.open(p)
		if (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
		if err == nil {
			d.Close()
		}
	}
	in := entrance.State{Version: 1, Sites: []entrance.Site{{ID: "s", Routes: []entrance.Route{{Target: entrance.Target{Kind: entrance.Folder, Folder: www + "/link"}}}}}}
	if _, _, err := h.render(t.Context(), h.table[entrance.Nginx], &in, h.layout); code(err) != "DOM-FOLDER" {
		t.Fatal(err)
	}
}

func TestDEP18_FolderOfARelease(t *testing.T) {
	h, _ := world(t)
	home := filepath.Dir(h.roots()[0]) + "/anna"
	h.roots = func() []string { return []string{"/srv", "/var/www", home} }
	good := home + "/.local/share/nova/releases/shop12345678/release12345"
	_ = os.MkdirAll(good+"/sub", 0o755)
	_ = os.MkdirAll(home+"/.ssh", 0o755)
	_ = os.MkdirAll(home+"/public", 0o755)
	to := func(name, target string) string {
		p := filepath.Dir(good) + "/" + name
		_ = os.Symlink(target, p)
		return p
	}
	for p, ok := range map[string]bool{
		good: true, to("another12345", good): true, home + "/public": true,
		good + "/sub": false, filepath.Dir(good): false, filepath.Dir(filepath.Dir(good)): false, home + "/.local": false, home + "/.ssh": false, home: false,
		to("sly123456789", home+"/.ssh"): false, to("open12345678", home+"/public"): false, to("etc123456789", "/etc"): false,
		"/srv/.local/share/nova/releases/shop12345678/release12345": false, home + "x/.local/share/nova/releases/shop12345678/release12345": false,
	} {
		d, err := h.open(p)
		if (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
		if err == nil {
			d.Close()
		}
	}
	if l := h.homes(); !slices.Equal(l, []string{home}) {
		t.Error(l)
	}
	// The rules reach the check, and never as "not checked".
	h.roots = func() []string { return []string{"/srv"} }
	h.lang.check = func(_ *entrance.State, r entrance.Rules) error {
		if r.Homes == nil {
			t.Error("releases of every home are allowed")
		}
		return nil
	}
	if _, _, err := h.render(t.Context(), h.table[entrance.Nginx], &entrance.State{Version: 1}, h.layout); err != nil {
		t.Fatal(err)
	}
}

func TestDOM10_CaddyfilePiece(t *testing.T) {
	inc := []byte("import /etc/nova-entrance/current/*.caddy\n")
	for _, s := range []string{"", "a.example {\n respond hi\n}\n", "a.example {\n respond hi\n}", "{\n admin off\n}\n(snip) {\n}\na.example, b.example {\n}\n", "a.example,\nb.example {\n}\n", "import sites/*\n", "# only words\n"} {
		add, err := ending([]byte(s), inc)
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if _, err := ending([]byte(s+add), inc); code(err) != "DOM-JOINED" {
			t.Error(err)
		}
		if b, ok := without([]byte(s+add), add); !ok || string(b) != s {
			t.Errorf("%q became %q", s, b)
		}
		if b, ok := without([]byte(s+add+"later.example {\n}\n"), add); !ok || string(b) != s+"later.example {\n}\n" {
			t.Errorf("%q became %q", s, b)
		}
	}
	for _, s := range []string{"a.example\nrespond hi\n", ":80 # words {\nroot * /x\n", "{\n admin off\n}\na.example\nfile_server\n"} {
		if _, err := ending([]byte(s), inc); code(err) != "DOM-SINGLE" {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestDOM10_WhereNginxIncludes(t *testing.T) {
	s := "include /etc/nginx/modules/*.conf;\nevents { include e/*; }\nhttp {\n # include no/*;\n log_format x '{ include no2/*; }';\n include /etc/nginx/conf.d/*.conf;\n server { include no3/*; }\n include \"sites-enabled/*\";\n}\nstream { include no4/*; }"
	if l := httpIncludes(s); !slices.Equal(l, []string{"/etc/nginx/conf.d/*.conf", "sites-enabled/*"}) {
		t.Fatal(l)
	}
	for _, s := range []string{"}}}", "http {", "\"", "http { include"} {
		httpIncludes(s)
	}
}

func TestDOM10_ListenLinesOfApache(t *testing.T) {
	s := "Listen 80\n# Listen 81\n<IfModule ssl_module>\n\tListen 443\n</IfModule>\n<IfModule mod_gnutls.c>\n Listen 444\n</IfModule>\n<IfModule !ssl_module>\n listen [::1]:82\n</IfModule>\nListen 10.0.0.1:83 https\n"
	if l := listens(s, []string{"ssl"}); !slices.Equal(l, []string{"80", "443", "83"}) {
		t.Fatal(l)
	}
	if l := listens(s, nil); !slices.Equal(l, []string{"80", "82", "83"}) {
		t.Fatal(l)
	}
}

func TestDOM02_AnswerOfSELinux(t *testing.T) {
	if n, err := granted("120001 ffffffff 0 0 12 0"); err != nil || n != 0x120001 {
		t.Fatal(n, err)
	}
	for _, s := range []string{"", "x 1 2 3 4", "1 2"} {
		if _, err := granted(s); err == nil {
			t.Errorf("%q", s)
		}
	}
	if l := parts("/srv/a/b"); !slices.Equal(l, []string{"/srv", "/srv/a", "/srv/a/b"}) {
		t.Fatal(l)
	}
}

// A Caddy that was here before follows links to its own keys.
func TestDOM10_FoldersOfAPresentCaddy(t *testing.T) {
	h, _ := world(t)
	bad := map[string]string{}
	h.sealed = func(p string) (string, string, error) { return p, bad[filepath.Base(p)], nil }
	in := func(names ...string) *entrance.State {
		s := &entrance.State{Version: 2}
		for _, n := range names {
			s.Sites = append(s.Sites, entrance.Site{ID: n, Routes: []entrance.Route{{ID: "r", Target: entrance.Target{Kind: entrance.Folder, Folder: "/srv/" + n}}}})
		}
		return s
	}
	bad["b"] = "writable"
	if _, _, err := h.close(in("a", "b")); code(err) != "DOM-FOLDER-OPEN" || !strings.Contains(err.Error(), "/srv/b") {
		t.Fatal(err)
	}
	if err := errors.Join(os.MkdirAll(h.at("current"), 0o755), func() error {
		b, _ := json.Marshal(in("a", "b"))
		return os.WriteFile(h.at("current", stateFile), b, 0o600)
	}()); err != nil {
		t.Fatal(err)
	}
	wish := in("a", "b", "c")
	out, closed, err := h.close(wish)
	if err != nil || len(closed) != 1 || closed[0].Site != "b" || closed[0].Why != "writable" {
		t.Fatal(closed, err)
	}
	if out.Sites[0].Routes[0].Target.Folder != "/srv/a" || out.Sites[1].Routes[0].Target.Folder != h.at("closed") || out.Sites[2].Routes[0].Target.Folder != "/srv/c" {
		t.Fatal(out)
	}
	if wish.Sites[1].Routes[0].Target.Folder != "/srv/b" {
		t.Fatal("the wish itself was changed, so the folder would never come back")
	}
	bad["c"] = "large"
	if _, _, err := h.close(wish); code(err) != "DOM-FOLDER-OPEN" {
		t.Fatal("a new folder was not refused beside a closed one", err)
	}
}

func TestDOM10_OwnFoldersOfAPresentCaddy(t *testing.T) {
	h, _ := world(t)
	asked := 0
	h.sealed = func(p string) (string, string, error) {
		asked++
		return p, map[string]string{"/srv/open": "writable"}[p], nil
	}
	sites := []entrance.FoundSite{{Targets: []string{"/srv/open", "127.0.0.1:3000"}}, {Targets: []string{"/srv/shut", "/srv/open"}}}
	for range 2 {
		if l := h.exposes(sites); len(l) != 1 || l[0].Folder != "/srv/open" || l[0].Why != "writable" || asked != 2 {
			t.Fatal(l, asked)
		}
	}
	if l := h.exposes(nil); l == nil || len(l) != 0 {
		t.Fatal(l)
	}
}

func TestDOM10_Offers(t *testing.T) {
	for s, want := range map[string]bool{"[epel]\nname=x\nenabled=1\n": true, "[epel]\nenabled = 0\n[epel-testing]\nenabled=1\n": false, "[epel]\nname=x\n": true, "[other]\nenabled=1\n": false, "": false} {
		if epel([]byte(s)) != want {
			t.Errorf("%q", s)
		}
	}
}

// Somebody removes the web server with the tools of the system. NOVA must not
// insist on it for ever, and must not lose what belongs to somebody else.
func TestDOM10_WebServerRemovedByHand(t *testing.T) {
	h, f, c := joined(t)
	a := newAuthority(t)
	leaf := a.issue(t, c, "one", "shop.example")
	if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM([]*x509.Certificate{leaf, a.cert}))}); err != nil {
		t.Fatal(err)
	}
	in := state(1)
	in.State.Sites = []entrance.Site{{ID: "s", Names: []string{"shop.example"}, Certificate: "one"}}
	if _, _, err := c.exchangeWith(in, yes); err != nil {
		t.Fatal(err)
	}
	n, err := h.note()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.vacate(t.Context(), n); code(err) != "DOM-JOINED" {
		t.Fatal(err)
	}
	f.set(func() { f.removed = true })
	n.Parked = []string{"/etc/nginx/sites-enabled/mine"}
	if err := h.vacate(t.Context(), n); code(err) != "DOM-GONE" || h.current() != 1 {
		t.Fatal(err, h.current())
	}
	n.Parked = nil
	var out strings.Builder
	if err := h.farewell(t.Context(), true, &out); err != nil || !strings.Contains(out.String(), "nobody shows them") {
		t.Fatal(err, out.String())
	}
	if err := h.vacate(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	if exists(n.Added) || exists(h.at(noteFile)) || h.current() != 0 || !exists(h.at(h.vault(), "one")) {
		t.Fatal(contents(t, h.layout.Root))
	}
	f.set(func() { f.removed = false })
	if _, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.exchangeWith(in, yes); err != nil {
		t.Fatal(err)
	}
}

// Whoever installs nginx anew, or tidies its folders, takes NOVA's line away.
func TestDOM10_LineLost(t *testing.T) {
	h, f, c := joined(t)
	in := state(1)
	in.State.Sites = []entrance.Site{{ID: "s", Names: []string{"shop.example"}}}
	if _, _, err := c.exchangeWith(in, yes); err != nil {
		t.Fatal(err)
	}
	n, _ := h.note()
	line := text(n.Added)
	if err := os.Remove(n.Added); err != nil {
		t.Fatal(err)
	}
	role := func() string {
		l, err := do[api.Look](c, api.OpLook, struct{}{})
		if err != nil || len(l.Servers) != 1 {
			t.Fatal(l, err)
		}
		return l.Servers[0].Role
	}
	if r := role(); r != api.Watch {
		t.Fatal(r)
	}
	// Joining again brings the line and with it all addresses.
	f.set(func() { f.refuse = true })
	if _, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx}); err == nil || exists(n.Added) || h.current() != 1 {
		t.Fatal(err)
	}
	f.set(func() { f.refuse = false })
	s, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx})
	if err != nil || s.Role != api.Add || s.State != 1 || text(n.Added) != line || role() != api.Add {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestINS16_FarewellWithoutAddresses(t *testing.T) {
	h, f := world(t)
	c := serve(t, h)
	was := contents(t, filepath.Dir(h.table[entrance.Nginx].first))
	if _, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: entrance.Nginx}); err != nil {
		t.Fatal(err)
	}
	reloads := f.reloads
	if err := h.farewell(t.Context(), true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if now := contents(t, filepath.Dir(h.table[entrance.Nginx].first)); !maps.Equal(was, now) || exists(h.at(noteFile)) || f.reloads != reloads+1 {
		t.Fatal(now, f.reloads)
	}
	// Somebody's own file is never removed with the folder.
	if err := os.MkdirAll(h.at("parked"), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := write(t, h.at("parked", "mine"), "x")
	if err := h.nothing(); err != nil || !exists(mine) {
		t.Fatal(err)
	}
	_ = os.Remove(mine)
	if err := h.nothing(); err != nil || exists(h.layout.Root) {
		t.Fatal(err, contents(t, h.layout.Root))
	}
}

// Caddy finds the present certificates as its own, and a link of its account
// leads nowhere.
func TestINS16_LendToCaddy(t *testing.T) {
	h, _, c := joined(t)
	a := newAuthority(t)
	leaf := a.issue(t, c, "one", "shop.example", "www.shop.example")
	if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM([]*x509.Certificate{leaf, a.cert}))}); err != nil {
		t.Fatal(err)
	}
	s := entrance.State{Sites: []entrance.Site{{ID: "s", Names: []string{"shop.example", "www.shop.example", "other.example"}, Certificate: "one"}, {ID: "w", Names: []string{"waits.example"}}}}
	home := t.TempDir()
	at := filepath.Join(home, "store", "certificates")
	if err := os.MkdirAll(filepath.Join(at, "own", "www.shop.example"), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := write(t, filepath.Join(at, "own", "www.shop.example", "www.shop.example.crt"), "mine")
	if err := h.lendTo(home, filepath.Join(home, "store"), os.Getuid(), os.Getgid(), s); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(at, issuerKey, "shop.example", "shop.example")
	if _, err := tls.LoadX509KeyPair(p+".crt", p+".key"); err != nil || !strings.Contains(text(p+".json"), `"sans":["shop.example","www.shop.example"]`) {
		t.Fatal(err, text(p+".json"))
	}
	if st, _ := os.Stat(p + ".key"); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if text(mine) != "mine" || exists(filepath.Join(at, issuerKey, "www.shop.example")) || exists(filepath.Join(at, issuerKey, "other.example")) {
		t.Fatal(contents(t, home))
	}
	away := t.TempDir()
	trap := t.TempDir()
	if err := os.Symlink(away, filepath.Join(trap, "store")); err != nil {
		t.Fatal(err)
	}
	if err := h.lendTo(trap, filepath.Join(trap, "store"), os.Getuid(), os.Getgid(), s); err == nil || len(contents(t, away)) != 0 {
		t.Fatal("a link was followed", contents(t, away))
	}
	if err := h.lendTo(home, "/etc/keys", 0, 0, s); err == nil {
		t.Fatal("a place outside of the home of the account")
	}
	for text, want := range map[string]string{"storage file_system /x/y\n": "/x/y", "{\n\tstorage file_system {\n\t\troot \"/z\"\n\t}\n}": "/z", "# storage /no\n": "", "storage redis {\n}\n": "error", "storage file_system {$DIR}\n": "error"} {
		got, err := storageIn([]byte(text))
		if err != nil {
			got = "error"
		}
		if got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestINS16_FarewellToNginx(t *testing.T) {
	h, _, c := joined(t)
	a := newAuthority(t)
	leaf := a.issue(t, c, "one", "shop.example")
	if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "one", Chain: string(chainPEM([]*x509.Certificate{leaf, a.cert}))}); err != nil {
		t.Fatal(err)
	}
	in := state(1)
	in.State.Sites = []entrance.Site{{ID: "s", Names: []string{"shop.example"}, Certificate: "one", Gate: &entrance.Gate{}, Record: true}}
	in.State.Traffic = &entrance.Traffic{Port: 8445, Key: "k3y-k3y-k3y-k3y-k3y", Visitors: entrance.Shortened}
	if _, _, err := c.exchangeWith(in, yes); err != nil {
		t.Fatal(err)
	}
	away := write(t, filepath.Join(t.TempDir(), "mine"), "x")
	_ = os.MkdirAll(h.layout.Proof, 0o755)
	_ = os.Symlink(filepath.Dir(away), filepath.Join(h.layout.Proof, "link"))
	var out strings.Builder
	if err := h.farewell(t.Context(), true, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "shop.example ("+leaf.NotAfter.Format("2 January 2006")+")") || !strings.Contains(s, "stay closed") || h.current() != 2 || !exists(away) || exists(filepath.Join(h.layout.Proof, "link")) {
		t.Fatal(s, h.current())
	}
	// Nobody takes the reports any more, so nginx must not send them.
	if now, err := h.state(); err != nil || now.Traffic != nil || now.Sites[0].Record || now.Sites[0].Gate == nil || now.Sites[0].Certificate != "one" {
		t.Fatal(now, err)
	}
}

// Homes are closed to the web server, so it shows a copy with only what
// visitors may see.
func TestDEP18_CopyOfARelease(t *testing.T) {
	h, _ := world(t)
	home := filepath.Dir(h.roots()[0]) + "/anna"
	h.roots = func() []string { return []string{home} }
	h.lang.check = func(*entrance.State, entrance.Rules) error { return nil }
	var seen string
	h.lang.render = func(_ string, s *entrance.State, _ entrance.Layout) (map[string][]byte, error) {
		seen = s.Sites[0].Routes[0].Target.Folder
		return map[string][]byte{}, nil
	}
	release := func(id string) (folder string, s *entrance.State) {
		folder = home + "/.local/share/nova/releases/shop12345678/" + id
		if err := os.MkdirAll(folder+"/a/b", 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.MkdirAll(folder+"/.well-known", 0o700)
		for n, b := range map[string]string{"index.html": "start of " + id, "a/b/c.txt": "deep", ".env": "SECRET", "a/.git": "SECRET", ".well-known/security.txt": "mail"} {
			write(t, folder+"/"+n, b)
		}
		_ = os.Symlink("/etc/passwd", folder+"/link")
		_ = os.Symlink("/etc", folder+"/links")
		_ = syscall.Mkfifo(folder+"/pipe", 0o600)
		return folder, &entrance.State{Version: 1, Sites: []entrance.Site{{ID: "x", Routes: []entrance.Route{{ID: "r", Path: "/", Target: entrance.Target{Kind: entrance.Folder, Folder: folder, Release: true}}}}}}
	}
	folder, state := release("release12345")
	files, _, err := h.render(t.Context(), h.table[entrance.Nginx], state, h.layout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(seen, h.shows+"/") || state.Sites[0].Routes[0].Target.Folder != folder || !strings.Contains(string(files[stateFile]), folder) {
		t.Fatalf("%s, %s", seen, files[stateFile])
	}
	var l []string
	_ = filepath.WalkDir(seen, func(p string, e fs.DirEntry, _ error) error {
		i, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		l = append(l, strings.TrimPrefix(p, seen)+" "+i.Mode().String())
		return nil
	})
	want := []string{" drwxr-xr-x", "/.well-known drwxr-xr-x", "/.well-known/security.txt -rw-r--r--", "/a drwxr-xr-x", "/a/b drwxr-xr-x", "/a/b/c.txt -rw-r--r--", "/index.html -rw-r--r--"}
	if !slices.Equal(l, want) {
		t.Fatalf("%q", l)
	}
	if text(seen+"/index.html") != "start of release12345" {
		t.Fatal("another content")
	}

	// It is shown also when its own folder is gone, and one that never was is no error.
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err := h.publish(t.Context(), folder); err != nil {
		t.Fatal(err)
	}
	state.Sites[0].Routes[0].Target.Folder += "x"
	if _, _, err := h.render(t.Context(), h.table[entrance.Nginx], state, h.layout); err != nil || exists(seen) {
		t.Fatal(err, seen)
	}

	// What a kept state names stays, and also what is new.
	other, _ := release("release67890")
	if err := h.publish(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(h.at("versions", number12(1)), 0o700)
	write(t, h.at("versions", number12(1), stateFile), string(files[stateFile]))
	_ = os.MkdirAll(filepath.Join(h.shows, halfShown+"123"), 0o700)
	if err := h.sweep(time.Hour); err != nil || !exists(h.shown(folder)) || !exists(h.shown(other)) || exists(filepath.Join(h.shows, halfShown+"123")) {
		t.Fatal(err)
	}
	if err := h.sweep(0); err != nil || !exists(h.shown(folder)) || exists(h.shown(other)) {
		t.Fatal(err)
	}
	c, stop := context.WithCancel(t.Context())
	stop()
	if err := h.publish(c, other); !errors.Is(err, context.Canceled) || exists(h.shown(other)) {
		t.Fatal(err)
	}
}

// Bare addresses come into the request as numbers, and only public ones in
// their one form (INS-09).
func TestINS09_KeyForAnAddress(t *testing.T) {
	_, _, c := joined(t)
	k, err := do[api.KeyOut](c, api.OpKey, api.KeyIn{ID: "0190a7c0-0000-7000-8000-000000000001", Names: []string{"93.184.216.34", "2606:2800:220:1::1"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := x509.ParseCertificateRequest(k.Request)
	if err != nil || len(r.IPAddresses) != 2 || len(r.DNSNames) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, n := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "0.0.0.0", "093.184.216.34", "0x7f.1", "1.2.3.4.5", "::ffff:93.184.216.34", "2606:2800:220:1:0:0:0:1", "fe80::1%eth0", "93.184.216.34:443", "93.184.216.34\nx", "224.0.0.1", "::1"} {
		if _, err := do[api.KeyOut](c, api.OpKey, api.KeyIn{ID: "0190a7c0-0000-7000-8000-000000000001", Names: []string{n}}); code(err) != "INVALID" {
			t.Errorf("%q: %v", n, err)
		}
	}
}

// Removing NOVA takes its own address out of the web server; websites stay.
func TestINS08_RemovalDropsTheDoor(t *testing.T) {
	h, _, c := joined(t)
	s := state(1)
	s.State.Sites = append(s.State.Sites, entrance.Site{ID: "novaitself", Names: []string{"nova.example.com"}, Routes: []entrance.Route{{ID: "door", Path: "/", Target: entrance.Target{Kind: entrance.Door}}}})
	if _, _, err := c.exchangeWith(s, yes); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	if err := h.farewell(t.Context(), false, &said); err != nil {
		t.Fatal(err, said.String())
	}
	left, err := h.state()
	if err != nil || len(left.Sites) != len(s.State.Sites)-1 || slices.ContainsFunc(left.Sites, entrance.IsDoor) {
		t.Fatalf("%+v %v\n%s", left.Sites, err, said.String())
	}
	b, _ := os.ReadFile(h.at("current", "nova.conf"))
	if strings.Contains(string(b), "nova-door") {
		t.Error("the web server still leads to NOVA")
	}
}
