package dom

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
)

type M = map[string]any

const (
	ownV4   = "198.51.100.4"
	otherV4 = "203.0.113.9"
)

// world is everything outside of Core: the web server as the helper keeps it,
// the name servers, the authority and the programs of this server. It
// outlives a restart of Core.
type world struct {
	patience time.Duration // with a new state; short, unless a test needs the real one
	mu       sync.Mutex
	now      time.Time

	server  *entry.Server
	offers  []string
	state   entrance.State // in force
	states  int            // exchanges that were kept
	tried   int
	keys    map[string]*ecdsa.PrivateKey // requests
	stored  map[string]*x509.Certificate // by id
	parked  []string
	aside   map[string]entrance.FoundSite
	forgot  []string
	files   []entrance.FoundSite
	oldCert *x509.Certificate // of the present web server

	// What goes wrong.
	open    map[string]string // folder -> why a present Caddy cannot show it
	refuse  error             // the helper refuses the exchange
	during  func()            // called once in the middle of an exchange, with mu
	die     string            // "before" or "after" the yes the helper goes away
	breaks  map[int]bool      // ports that answer 502 through the web server only
	blind   bool              // the part for names does not probe
	deaf    bool              // the live mark stays old
	slowGet time.Duration

	listen map[int]bool
	signIn map[int]bool
	wide   string // programs listen here

	records map[string]names.Look
	looks   map[string]int

	ca           *ecdsa.PrivateKey
	root         *x509.Certificate
	life         time.Duration
	serial       int64
	orders       []names.OrderIn
	fail         map[string]error // by main name
	failTest     error            // only the rehearsal
	advice       names.Advice
	accounts     int
	contact, key map[string]string // of the account at each authority
	bound        bool              // the authority wants a binding
	far          map[int]bool      // ports in a network where nobody may look

	projects []dbs.Project
	entries  map[string][]prj.Entry
	hidden   map[string]bool // person/project
	doors    []ctr.Door
	labels   map[string]map[string]string
	inner    map[string]string

	// DEP: nil if this server has none.
	envs map[string][]Environment // by project
	live map[envKey]Served

	dead    map[string]bool // sessions
	guesses int
}

func newWorld(t testing.TB) *world {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := x509.ParseCertificate(der)
	return &world{now: now, ca: key, root: root, life: 90 * 24 * time.Hour, serial: 1,
		server: &entry.Server{Kind: "nginx", Version: "1.24.0", Unit: "nginx.service", Running: true, Config: "/etc/nginx/nginx.conf", Role: entry.Add, Can: []string{"gate", "traffic"}},
		keys:   map[string]*ecdsa.PrivateKey{}, stored: map[string]*x509.Certificate{}, breaks: map[int]bool{}, listen: map[int]bool{3000: true}, signIn: map[int]bool{},
		records: map[string]names.Look{}, looks: map[string]int{}, fail: map[string]error{}, entries: map[string][]prj.Entry{}, hidden: map[string]bool{}, labels: map[string]map[string]string{}, inner: map[string]string{}, dead: map[string]bool{}, aside: map[string]entrance.FoundSite{}, contact: map[string]string{}, key: map[string]string{}}
}

func (w *world) do(fn func()) { w.mu.Lock(); defer w.mu.Unlock(); fn() }
func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}
func (w *world) pass(d time.Duration) { w.do(func() { w.now = w.now.Add(d) }) }

func answer(where string, ttl int, addrs ...string) names.Answer {
	a := names.Answer{Server: "ns", Where: where, TTL: ttl, Missing: len(addrs) == 0}
	for _, s := range addrs {
		if netip.MustParseAddr(s).Is4() {
			a.V4 = append(a.V4, s)
		} else {
			a.V6 = append(a.V6, s)
		}
	}
	return a
}

// leads sets the records of a name, the same everywhere.
func (w *world) leads(name string, addrs ...string) {
	w.do(func() {
		w.records[name] = names.Look{Zone: name, Provider: "Hetzner", Real: []names.Answer{answer("", 3600, addrs...)}, World: []names.Answer{answer("Google", 2400, addrs...)}}
	})
}

// ---- helper --------------------------------------------------------------------------

func (w *world) helper(r *ops.Registry) {
	ops.Handle(r, entry.OpLook, func(*ops.Call, struct{}) (entry.Look, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		l := entry.Look{Offers: w.offers}
		if w.server != nil {
			s := *w.server
			s.State, s.Sites = w.state.Version, slices.Clone(w.files)
			l.Servers = []entry.Server{s}
		}
		return l, nil
	})
	ops.Handle(r, entry.OpJoin, func(_ *ops.Call, in entry.JoinIn) (entry.Server, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.server.Role = entry.Add
		return *w.server, nil
	})
	ops.Handle(r, entry.OpPart, func(*ops.Call, struct{}) (struct{}, error) {
		w.do(func() { w.server.Role, w.state = entry.Watch, entrance.State{} })
		return struct{}{}, nil
	})
	ops.Stream(r, entry.OpInstall, func(_ *ops.Call, in entry.InstallIn, s *rpc.Stream) error {
		w.do(func() {
			w.server = &entry.Server{Kind: in.Kind, Version: "2.6", Unit: in.Kind + ".service", Running: true, Role: entry.Replace, Installed: true, Can: []string{"gate", "traffic"}}
		})
		return errors.Join(s.Send(entry.Step{Step: "packages"}), s.Send(entry.Step{Line: "fetched"}), s.Send(entry.Step{Done: true}))
	})
	ops.Handle(r, entry.OpKey, func(_ *ops.Call, in entry.KeyIn) (out entry.KeyOut, err error) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return out, err
		}
		w.do(func() { w.keys[in.ID] = k })
		out.Request, err = x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: in.Names}, k)
		return out, err
	})
	ops.Handle(r, entry.OpStore, func(_ *ops.Call, in entry.StoreIn) (entry.Stored, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		c, err := leafOf(in.Chain)
		if err != nil {
			return entry.Stored{}, err
		}
		if had := w.stored[in.ID]; had == nil || !had.Equal(c) {
			if k := w.keys[in.ID]; k == nil || !k.PublicKey.Equal(c.PublicKey) {
				return entry.Stored{}, fault.New(409, "DOM-CERTIFICATE", "No request waits for this certificate.", "")
			}
		}
		w.stored[in.ID] = c
		return storedOf(in.ID, c), nil
	})
	ops.Handle(r, entry.OpTake, func(_ *ops.Call, in entry.TakeIn) (entry.Stored, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.oldCert == nil {
			return entry.Stored{}, fault.New(404, "DOM-NO-CERTIFICATE", "None.", "")
		}
		w.stored[in.ID] = w.oldCert
		return storedOf(in.ID, w.oldCert), nil
	})
	ops.Handle(r, entry.OpForget, func(_ *ops.Call, in idIn) (struct{}, error) {
		w.do(func() { delete(w.stored, in.ID); w.forgot = append(w.forgot, in.ID) })
		return struct{}{}, nil
	})
	ops.Handle(r, entry.OpProbe, func(_ *ops.Call, in entry.FolderIn) (entry.FolderOut, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return entry.FolderOut{Open: w.open[in.Folder], OpenAt: in.Folder, Readable: in.Folder != "/srv/closed", Blocked: map[bool]string{true: "/srv/closed"}[in.Folder == "/srv/closed"]}, nil
	})
	ops.Handle(r, entry.OpShow, func(*ops.Call, entry.FolderIn) (entry.FolderOut, error) {
		return entry.FolderOut{Readable: true, Index: true}, nil
	})
	ops.Stream(r, entry.OpApply, w.apply)
}

func storedOf(id string, c *x509.Certificate) entry.Stored {
	return entry.Stored{ID: id, Names: c.DNSNames, Issuer: "Test", Start: c.NotBefore.UTC().Format(time.RFC3339), End: c.NotAfter.UTC().Format(time.RFC3339), Leaf: pemOf(c.Raw)}
}

func pemOf(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// apply does what the real one promises: exchange, wait for the yes, or back.
func (w *world) apply(_ *ops.Call, in entry.ApplyIn, s *rpc.Stream) error {
	w.mu.Lock()
	w.tried++
	if w.during != nil {
		w.during()
		w.during = nil
	}
	have := map[string]bool{}
	for id := range w.stored {
		have[id] = true
	}
	err := w.refuse
	if err == nil {
		err = entrance.Check(&in.State, entrance.Rules{OwnPorts: ownPorts(), Folders: []string{"/srv", "/var/www", "/home"}, Certificates: have})
	}
	if err == nil && in.State.Version == w.state.Version {
		err = fault.New(409, "DOM-VERSION", "This version is in force.", "")
	}
	if err != nil {
		w.mu.Unlock()
		return err
	}
	before, files, parked := w.state, w.files, w.parked
	w.state = in.State
	w.files = slices.DeleteFunc(slices.Clone(files), func(f entrance.FoundSite) bool { return slices.Contains(in.Park, f.File) })
	for _, f := range files {
		if slices.Contains(in.Park, f.File) {
			w.aside[f.File] = f
		}
	}
	w.parked = append(slices.Clone(parked), in.Park...)
	for _, n := range in.Return {
		w.parked = slices.DeleteFunc(w.parked, func(p string) bool { return p == n })
		w.files = append(w.files, w.aside[n])
	}
	die := w.die
	w.mu.Unlock()
	back := func() { w.do(func() { w.state, w.files, w.parked = before, files, parked }) }
	closed := []entry.Closed{}
	w.do(func() {
		for _, x := range in.State.Sites {
			for _, r := range x.Routes {
				if why := w.open[r.Target.Folder]; why != "" {
					closed = append(closed, entry.Closed{Site: x.ID, Route: r.ID, Folder: r.Target.Folder, Where: r.Target.Folder, Why: why})
				}
			}
		}
	})
	if err := s.Send(entry.Applied{Version: in.State.Version, Closed: closed}); err != nil {
		back()
		return err
	}
	var k entry.Keep
	f, err := s.Recv()
	if err != nil || json.Unmarshal(f.Message, &k) != nil || !k.Keep || die == "before" {
		back()
		if die == "before" {
			return errors.New("the helper died")
		}
		return s.Send(entry.Kept{Version: before.Version})
	}
	w.do(func() { w.states++ })
	if die == "after" {
		return errors.New("the helper died after the yes")
	}
	return s.Send(entry.Kept{Version: in.State.Version})
}

// ---- names ------------------------------------------------------------------------------

func (w *world) handle(_ context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
	dec := func(v any) {
		if err := ops.Decode(r.Params, v); err != nil {
			panic(err)
		}
	}
	switch r.Op {
	case names.OpSelf:
		return names.Self{V4: []string{ownV4}}, nil
	case names.OpLook:
		var in names.LookIn
		dec(&in)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.looks[in.Name]++
		l, ok := w.records[in.Name]
		if !ok {
			l = names.Look{Zone: in.Name, Real: []names.Answer{answer("", 300)}, World: []names.Answer{answer("Google", 300)}}
		}
		l.Real, l.World = slices.Clone(l.Real), slices.Clone(l.World)
		return l, nil
	case names.OpAccount:
		var in names.AccountIn
		dec(&in)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.accounts++
		if w.bound && in.KeyID == "" {
			return nil, fault.New(409, names.FaultRefused, "The authority refuses this.", "x").With("type", "externalAccountRequired")
		}
		// As the real part: a contact cannot be taken away from an account.
		if in.Key == "" || in.Contact == "" && w.contact[in.Directory] != "" {
			in.Key = "KEY-" + strconv.Itoa(w.accounts) + "-" + rand.Text()
		}
		w.contact[in.Directory], w.key[in.Directory] = in.Contact, in.Key
		return names.AccountOut{Key: in.Key, Account: "https://ca.example/a/1"}, nil
	case names.OpAdvice:
		w.mu.Lock()
		slow := w.slowGet
		w.mu.Unlock()
		time.Sleep(slow)
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.advice, nil
	case names.OpProbe:
		var in names.ProbeIn
		dec(&in)
		return w.probe(in)
	case names.OpOrder:
		var in names.OrderIn
		dec(&in)
		return struct{}{}, w.order(in, s)
	}
	return nil, fault.NotFound()
}

func (w *world) order(in names.OrderIn, s *rpc.Stream) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.orders = append(w.orders, in)
	if in.Key != w.key[in.Directory] {
		return fault.New(409, names.FaultRefused, "The authority refuses this.", "x").With("type", "accountDoesNotExist")
	}
	if err := s.Send(names.OrderStep{Step: "ready"}); err != nil {
		return err
	}
	if in.Rehearse && w.failTest != nil {
		return w.failTest
	}
	if err := w.fail[in.Names[0]]; err != nil {
		return err
	}
	if in.Rehearse {
		return s.Send(names.OrderStep{Step: "done", Rehearsed: true})
	}
	q, err := x509.ParseCertificateRequest(in.Request)
	if err != nil {
		return err
	}
	c, err := w.issue(q.PublicKey, in.Names)
	if err != nil {
		return err
	}
	return s.Send(names.OrderStep{Step: "done", Chain: pemOf(c.Raw) + pemOf(w.root.Raw)})
}

func (w *world) issue(pub any, l []string) (*x509.Certificate, error) {
	w.serial++
	x := &x509.Certificate{SerialNumber: big.NewInt(w.serial), DNSNames: l, NotBefore: w.now, NotAfter: w.now.Add(w.life)}
	der, err := x509.CreateCertificate(rand.Reader, x, w.root, pub, w.ca)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

func (w *world) probe(in names.ProbeIn) (names.ProbeOut, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.blind {
		return names.ProbeOut{}, fault.Unavailable("The part for names")
	}
	if len(in.Probes) > names.MaxProbes {
		return names.ProbeOut{}, fault.Invalid("probes", "too many")
	}
	out := names.ProbeOut{Results: []names.Probed{}}
	for _, p := range in.Probes {
		out.Results = append(out.Results, w.see(p))
	}
	return out, nil
}

func (w *world) see(p names.Probe) names.Probed {
	if p.Port != 80 && p.Port != 443 && !p.TLS { // the program itself
		if w.far[p.Port] {
			return names.Probed{Failed: names.ProbeForbidden}
		}
		if !w.listen[p.Port] {
			return names.Probed{Failed: names.ProbeClosed}
		}
		return names.Probed{Open: true, Status: 200, SignIn: w.signIn[p.Port]}
	}
	if p.Name == entrance.LiveName {
		if w.deaf {
			return names.Probed{Open: true, Status: 200, Body: "0"}
		}
		return names.Probed{Open: true, Status: 200, Body: strconv.FormatInt(w.state.Version, 10)}
	}
	for _, f := range w.files {
		if slices.Contains(f.Names, p.Name) && slices.Contains(f.Ports, p.Port) {
			return names.Probed{Open: true, Status: 200, Names: f.Names}
		}
	}
	for i := range w.state.Sites {
		x := &w.state.Sites[i]
		if !slices.Contains(x.Names, p.Name) {
			continue
		}
		r := names.Probed{Open: true, Status: 200}
		if p.TLS {
			c := w.stored[x.Certificate]
			if c == nil {
				return names.Probed{Failed: names.ProbeTLS}
			}
			r.Names = c.DNSNames
		}
		if p.Path == "" { // only greeted
			r.Status = 0
			return r
		}
		scheme := map[bool]string{true: "https://", false: "http://"}[p.TLS]
		a, err := entrance.Match(x, scheme+p.Name+p.Path)
		if err != nil {
			return names.Probed{Open: true, Status: 500}
		}
		if a.Asks {
			r.Status = 302
			return r
		}
		if r.Status = 200; a.Status != 0 {
			r.Status = a.Status
		}
		if a.Target != nil && a.Target.Kind == entrance.Ports && a.Status == 0 {
			// The web server goes on to the next one if a program is silent.
			r.Status = 502
			for _, b := range a.Target.Ports {
				if w.listen[b.Port] && !w.breaks[b.Port] {
					r.Status = 200
				}
			}
		}
		return r
	}
	return names.Probed{Failed: names.ProbeTLS}
}

// ---- other modules -------------------------------------------------------------------------

func (w *world) Of(project string) []prj.Entry {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.entries[project]
}
func (w *world) PortOf(n int) (string, string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range w.projects {
		for _, e := range w.entries[p.ID] {
			if e.Port == n || e.Live == n {
				return p.ID, p.Name, true
			}
		}
	}
	return "", "", false
}
func (w *world) ServedBy(app, env string) (Served, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.live[envKey{app, env}]
	return s, ok
}
func (w *world) Environments(project string) []Environment {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.envs[project])
}
func (w *world) MaySee(person *core.Person, project string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.hidden[person.ID+"/"+project]
}
func (w *world) All() []dbs.Project {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.projects)
}
func (w *world) Seen(p *core.Person) []dbs.Project {
	return slices.DeleteFunc(w.All(), func(x dbs.Project) bool { return !w.MaySee(p, x.ID) })
}
func (w *world) Doors() ([]ctr.Door, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.doors), true
}
func (w *world) Inner(_ context.Context, d ctr.Door) (string, map[string]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inner[d.Name], w.labels[d.Name], nil
}
func (w *world) Live(_ context.Context, s string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.dead[s]
}
func (w *world) Digest(_ context.Context, p string) (string, error) { return "slow:" + digest(p), nil }
func (w *world) Guess(_ context.Context, _ string, _ netip.Addr, stored, p string) (bool, int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if stored == "slow:"+digest(p) {
		return true, 0, nil
	}
	if w.guesses++; w.guesses > 5 {
		return false, 0, fault.New(429, "IAM-WAIT", "Wait.", "")
	}
	return false, w.guesses, nil
}
func (w *world) listeners() ([]ports.Listener, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var l []ports.Listener
	for n, on := range w.listen {
		if on {
			l = append(l, ports.Listener{Address: netip.MustParseAddr(cmp.Or(w.wide, "127.0.0.1")), Port: n})
		}
	}
	return l, nil
}

// ---- bench ------------------------------------------------------------------------------------

type bed struct {
	*coretest.Kit
	w   *world
	m   *Module
	own coretest.Caller
}

func dirWithKey(t testing.TB) string {
	dir := t.TempDir()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	k := paths.Dev(dir).MasterKey()
	if err := errors.Join(os.MkdirAll(filepath.Dir(k), 0o700), os.WriteFile(k, key, 0o600)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func start(t testing.TB) *bed { return startIn(t, dirWithKey(t), newWorld(t)) }

func startIn(t testing.TB, dir string, w *world) *bed {
	t.Helper()
	b := &bed{w: w}
	sock, err := os.MkdirTemp("/tmp", "nd")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sock, "names")
	l, err := rpc.Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: w.handle}
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(sock) })
	b.Kit = coretest.NewIn(t, dir, dsk.Register, scr.Register, func(k *core.Kernel) (err error) {
		k.Provide("prj.ports", w)
		k.Provide("dbs.projects", w)
		k.Provide("ctr", w)
		k.Provide("iam", w)
		if w.envs != nil {
			k.Provide("dep", w)
		}
		if b.m, err = New(k, rpc.Unix(p)); err != nil {
			return err
		}
		b.m.now, b.m.table, b.m.watchPause = w.clock, w.listeners, 5*time.Millisecond
		if b.m.patience = 1500 * time.Millisecond; w.patience > 0 {
			b.m.patience = w.patience
		}
		return nil
	})
	w.helper(b.Helper)
	b.m.stir()
	b.own = b.As("Owner")
	return b
}

func (b *bed) until(what string, fn func() bool) {
	b.T.Helper()
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		if fn() {
			return
		}
	}
	for _, r := range b.m.list() {
		b.T.Logf("%s %s %v %+v", r.name(), r.State, r.Problem, b.m.certOf(r))
	}
	b.T.Fatal("never: " + what)
}

func (b *bed) state(id string) string { return b.m.get(id).State }

// connected is an address that works, with its certificate.
func (b *bed) connected(name string) Address {
	b.T.Helper()
	b.w.leads(name, ownV4)
	var out addressOut
	b.own.Do("domains.connect", M{"name": name, "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	b.until(name+" works", func() bool { return b.state(out.Address.ID) == works })
	return b.address(out.Address.ID)
}

func (b *bed) address(id string) Address {
	b.T.Helper()
	var d details
	b.own.Do("domains.get", M{"id": id}, "", &d)
	return d.Address
}

func (b *bed) site(id string) *entrance.Site {
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	for i := range b.w.state.Sites {
		if b.w.state.Sites[i].ID == id {
			x := b.w.state.Sites[i]
			return &x
		}
	}
	return nil
}
