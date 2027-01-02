// Package dom is the DOM module of Core: names that lead visitors to
// applications, with their certificates, redirects, protection and traffic.
//
// Core decides and keeps the records. The Privileged Helper writes the
// settings of the web server and keeps the keys (internal/helper/entrance);
// `nova names` speaks with name servers and authorities (internal/names); the
// Preview Gate asks here whether a visitor may pass (internal/preview/gate).
//
// planner.go is the only place that changes the web server.
package dom

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/preview/gate"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	setAuthority = "dom.certificate-authority"
	setOldest    = "dom.oldest-protocol-version"
	setVisitors  = "dom.addresses-of-visitors-in-statistics"
	setKeep      = "dom.traffic-keeping-time"
	// dom.standard-protection-headers belongs to DOM-07: see headers.

	addressesMax = 500
)

// Module is offered as "dom".
type Module struct {
	k     *core.Kernel
	now   func() time.Time
	names names.Client // the part for names
	// patience with a new state, less than the helper waits for the yes
	patience time.Duration
	table    func() ([]ports.Listener, error)
	// Addresses of the default authority and its rehearsal room.
	standard, rehearsal string

	mu         sync.RWMutex
	all        map[string]*record
	certs      map[string]*cert
	led        map[envKey]Served // what the web server got from Lead
	ports      map[string]int    // project/service -> port chosen by a release
	doors      map[doorKey]backend
	folders    map[string]entry.FolderOut
	shut       map[string]Shut // folders that the web server had to stop showing
	version    int64
	content    string
	trafficKey string
	places     []place
	watching   map[string]time.Time // address -> somebody looks at its records

	qmu   sync.Mutex
	queue []*wish
	turn  sync.Mutex // one exchange at a time

	emu    sync.Mutex
	server entry.Look
	seenAt time.Time

	lmu      sync.Mutex
	looks    map[string]*lookedUp
	self     names.Self
	selfAt   time.Time
	labels   []entrance.FoundSite // of Traefik
	labelsAt time.Time

	ordering   chan struct{} // one certificate at a time
	wake       chan struct{}
	busy       chan struct{} // something is due for the certificates
	watchPause time.Duration

	gmu    sync.Mutex
	passes map[string]pass
	ears   map[chan struct{}]struct{}
	soon   map[string]gate.Site // will be protected when the exchange has succeeded

	tmu    sync.Mutex
	tables map[string]*table // imported, not yet stored
	count  counting
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := New(k, rpc.Unix(names.Socket(k.Dirs)))
	return err
}

// New is Register for tests, which bring their own part for names.
func New(k *core.Kernel, dial rpc.Dialer) (*Module, error) {
	m := &Module{k: k, now: time.Now, names: names.Client{Dial: dial}, table: ports.Table,
		standard: "https://acme-v02.api.letsencrypt.org/directory", rehearsal: "https://acme-staging-v02.api.letsencrypt.org/directory",
		all: map[string]*record{}, led: map[envKey]Served{}, certs: map[string]*cert{}, ports: map[string]int{}, doors: map[doorKey]backend{}, folders: map[string]entry.FolderOut{}, shut: map[string]Shut{}, watching: map[string]time.Time{},
		looks: map[string]*lookedUp{}, wake: make(chan struct{}, 1), busy: make(chan struct{}, 1), passes: map[string]pass{}, ears: map[chan struct{}]struct{}{}, tables: map[string]*table{},
		count: newCounting(), ordering: make(chan struct{}, 1), watchPause: 5 * time.Second, patience: entry.Patience - 4*time.Second}
	again := func(context.Context) { m.stir() }
	err := errors.Join(
		k.Migrate("DOM", schema),
		k.MigrateVolatile("DOM", trafficSchema),
		k.Setting(core.SettingDef{Key: setAuthority, Kind: core.Choice, Default: "default", Options: []string{"default", "own"}, Check: m.authorityFits}),
		k.Setting(core.SettingDef{Key: setOldest, Kind: core.Choice, Default: "1.2", Options: []string{"1.2", "1.3"}, Changed: again}),
		k.Setting(core.SettingDef{Key: setVisitors, Kind: core.Choice, Default: "shortened", Options: []string{"full", "shortened", "none"}, Changed: again}),
		k.Setting(core.SettingDef{Key: setKeep, Kind: core.Int, Default: 90, Min: 1, Max: 400, Unit: "days"}),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("DOM", "domains.read")
	k.EventsSee("DOM", func(p *core.Person, e core.Event) bool { return m.sees(p, e.Object.Project) })
	k.Locate("address", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		r := m.get(o.ID)
		if r == nil {
			return nil, false
		}
		return []core.Object{r.object()}, true
	})
	k.Lists("address", func(context.Context) (out []core.Object) {
		for _, r := range m.list() {
			if r.State != off {
				out = append(out, r.object())
			}
		}
		return out
	})
	k.Provide("dom", m)
	k.Provide("dom.names", namesOf{m})
	k.Provide("dom.paths", Paths{m})
	m.addressActions()
	m.routeActions()
	m.redirectActions()
	m.certificateActions()
	m.entranceActions()
	m.gateActions()
	m.trafficActions()
	k.OnSessionEnd(m.sessionEnded)
	k.On("project.*", m.projectNews)
	// The tokens of a removed person stop with them (PRM-R5). The records know
	// their maker by name only.
	k.On("person.removed", func(ctx context.Context, e core.Event) {
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM dom_token WHERE by = ?`, e.Object.Name); err != nil {
			m.k.Log.Error("tokens of a removed person could not be ended", "err", err)
			return
		}
		m.tellGate()
	})
	k.On("container.*", func(context.Context, core.Event) { m.stir() })
	k.On("deployment.*", m.releaseNews)
	k.OnStart(m.start)
	return m, nil
}

func (m *Module) start(ctx context.Context) error {
	if err := m.load(ctx); err != nil {
		return err
	}
	if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
		a.AddSource([]string{"certificate-ends-soon"}, m.conditions)
	}
	if s, ok := core.Use[*dsk.Search](m.k, "search"); ok {
		s.Add(dsk.Finder{Name: "DOM", Kinds: []string{"address"}, Permission: "domains.read", Find: m.find})
	}
	if x, ok := core.Use[*mon.Module](m.k, "mon"); ok {
		x.AddFindings(m.troubles)
	}
	m.k.Go(m.keep)
	m.k.Go(m.watchNames)
	m.k.Go(m.renewals)
	m.k.Every(time.Minute, m.sweepGate)
	m.k.Every(time.Hour, m.tidyUp)
	return nil
}

// keep holds records and web server equal.
func (m *Module) keep(ctx context.Context) {
	said := ""
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		if err := errors.Join(m.settle(ctx), m.watchFolders(ctx)); err != nil && ctx.Err() == nil {
			if s := err.Error(); s != said {
				m.k.Log.Warn("the web server could not be compared with the records", "err", err)
				said = s
			}
		} else {
			said = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.wake:
			if !wait(ctx, settleTime) {
				return
			}
			select { // what came in meanwhile is part of it
			case <-m.wake:
			default:
			}
		}
	}
}

// ---- other parts ---------------------------------------------------------------

const seenFor = time.Minute

// lookAt asks the helper about the web servers of this machine.
func (m *Module) lookAt(c *core.Ctx, anew bool) (entry.Look, error) {
	m.emu.Lock()
	defer m.emu.Unlock()
	if !anew && !m.seenAt.IsZero() && m.now().Sub(m.seenAt) < seenFor {
		return m.server, nil
	}
	l, err := core.Call[entry.Look](c, c.Helper(), entry.OpLook, struct{}{})
	if err != nil {
		return l, err
	}
	l.Servers = append([]entry.Server{}, l.Servers...)
	for i := range l.Servers {
		s := &l.Servers[i]
		s.Can = append([]string{}, s.Can...)
		s.Open = append([]entry.Closed{}, s.Open...)
		s.Sites = append([]entrance.FoundSite{}, s.Sites...)
		for j := range s.Sites {
			f := &s.Sites[j]
			f.Names, f.Ports, f.Targets = append([]string{}, f.Names...), append([]int{}, f.Ports...), append([]string{}, f.Targets...)
		}
	}
	l.Holders, l.Offers = append([]entry.Holder{}, l.Holders...), append([]string{}, l.Offers...)
	m.server, m.seenAt = l, m.now()
	return l, nil
}

// entrance is the web server that takes NOVA's addresses, or nil.
func (m *Module) entrance(c *core.Ctx, anew bool) (*entry.Server, error) {
	l, err := m.lookAt(c, anew)
	if err != nil {
		return nil, err
	}
	return serving(l), nil
}

func serving(l entry.Look) *entry.Server {
	for i, s := range l.Servers {
		if s.Role == entry.Add || s.Role == entry.Replace {
			return &l.Servers[i]
		}
	}
	return nil
}

func (m *Module) forgetEntrance() {
	m.emu.Lock()
	m.seenAt = time.Time{}
	m.emu.Unlock()
}

// sawState saves the look after an exchange that went well.
func (m *Module) sawState(version int64) {
	m.emu.Lock()
	defer m.emu.Unlock()
	l := slices.Clone(m.server.Servers)
	for i := range l {
		if l[i].Role == entry.Add || l[i].Role == entry.Replace {
			l[i].State = version
		}
	}
	m.server.Servers = l
}

func (m *Module) secrets() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("The store for secrets")
	}
	return s, nil
}

func (m *Module) tell(ctx context.Context, person string, n dsk.Note) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	n.Kind, n.Module = dsk.KindNews, "DOM"
	var err error
	if person != "" {
		n.Need = "domains.read"
		err = d.Tell(ctx, person, n)
	} else {
		n.Need = "domains.manage"
		err = d.TellAll(ctx, n)
	}
	if err != nil && ctx.Err() == nil {
		m.k.Log.Warn("a message about an address was not told", "err", err)
	}
}

// ---- small helpers ---------------------------------------------------------------

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// get returns the present record; nobody changes it.
func (m *Module) get(id string) *record {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.all[id]
}

func (m *Module) list() []*record {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*record, 0, len(m.all))
	for _, r := range m.all {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b *record) int {
		if a.name() != b.name() {
			if a.name() < b.name() {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return out
}

// find returns an address that the person may see. An unknown one and a hidden
// one give the same answer.
func (m *Module) reach(c *core.Ctx, id string) (*record, error) {
	r := m.get(id)
	if r == nil || !m.sees(c.Person, r.Project) {
		return nil, fault.NotFound()
	}
	if r.Own && c.Action.Risk > core.View && !strings.HasPrefix(c.Action.Name, "domains.certificate.") {
		return nil, ofNova()
	}
	if c.Target.ID == id {
		c.Target = r.object()
	}
	return r, nil
}

// named is reach for a wish that a person has confirmed by name.
func (m *Module) named(c *core.Ctx, id, name string) (*record, error) {
	r, err := m.reach(c, id)
	if err != nil {
		return nil, err
	}
	if r.name() != name {
		return nil, fault.New(409, "DOM-RENAMED", "This address has another name now.", "Look at it again.")
	}
	return r, nil
}

func (m *Module) live(c *core.Ctx, id, name string) (*record, error) {
	r, err := m.named(c, id, name)
	if err == nil && r.State == off {
		err = isOff()
	}
	return r, err
}

func isOff() *fault.Fault {
	return fault.New(409, "DOM-OFF", "This address is disconnected.", "Connect it again first.")
}
