// Package ctr is the CTR module of Core: containers as things with names,
// states and history. It never speaks with the engine; that is the work of the
// Engine Broker (internal/broker), which also has the last word about every
// start (internal/broker/guard).
//
// watch.go follows the engine, act.go changes states, read.go shows one
// container and its logs, rules.go holds the choices for the guard.
package ctr

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/aud"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Module follows the engines that a person has connected.
type Module struct {
	k       *core.Kernel
	readers accounts.Reader
	cloud   func() bool
	use     func() map[string]Need // by identity; of running ones

	mu      sync.Mutex
	engines map[string]*engine
	subs    map[chan struct{}]struct{}
	idle    time.Time         // since when nobody watches
	acts    map[string]string // what is being done now -> job
	plans   map[string]plan   // container -> wanted stop
	rules   stored
	own     map[string]string      // container -> project, if NOVA made it
	health  map[string]Rule        // engine/name -> what happens without health
	again   map[string][]time.Time // engine/name -> restarts because of it
	curing  map[string]bool        // engine/name that is being restarted now
	fate    map[string]core.Data   // container -> what its removal decided
	doors   map[string]door        // shells that may be opened once

	looking  sync.Mutex           // one look at the registries at a time
	counting map[string]bool      // engines whose volumes are being measured
	counted  map[string]time.Time // when that began last
	// volumesSeen is the last look at the volumes, by engine.
	volumesSeen map[string]volumesLook
}

const (
	useFull = "full"
	useView = "view"
)

var steps = []string{`
CREATE TABLE ctr_engine (kind TEXT PRIMARY KEY, use TEXT NOT NULL CHECK (use IN ('full','view')), at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE TABLE ctr_policy (one INTEGER PRIMARY KEY CHECK (one = 1), policy TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE TABLE ctr_exception (container TEXT PRIMARY KEY, name TEXT NOT NULL, mark TEXT NOT NULL, reason TEXT NOT NULL, findings TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
`, `
CREATE TABLE ctr_own (container TEXT PRIMARY KEY, project TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE ctr_kept (id TEXT PRIMARY KEY, state TEXT NOT NULL CHECK (state IN ('trying','kept')), engine TEXT NOT NULL, name TEXT NOT NULL, now_id TEXT NOT NULL, old_id TEXT NOT NULL, old_name TEXT NOT NULL,
  policy TEXT NOT NULL, mark TEXT NOT NULL, runs INTEGER NOT NULL, diffs TEXT NOT NULL, until TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE INDEX ctr_kept_now ON ctr_kept(now_id);
CREATE TABLE ctr_removed (id TEXT PRIMARY KEY, engine TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, plan TEXT NOT NULL, removed TEXT NOT NULL, kept TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE TABLE ctr_rule (engine TEXT NOT NULL, name TEXT NOT NULL, action TEXT NOT NULL CHECK (action IN ('tell','restart','limited')), times INTEGER NOT NULL, minutes INTEGER NOT NULL, pending TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (engine, name)) STRICT;
CREATE TABLE ctr_limit (container TEXT PRIMARY KEY, engine TEXT NOT NULL, before TEXT NOT NULL, after TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
`, stackSteps + registrySteps + imageSteps, `
ALTER TABLE ctr_newer ADD COLUMN notes TEXT NOT NULL DEFAULT '';
`, `
-- Copies of volumes for a backup, which are removed afterwards (CTR-18).
CREATE TABLE ctr_snap (volume TEXT PRIMARY KEY, engine TEXT NOT NULL) STRICT;
`}

var volatileSteps = []string{`
CREATE TABLE ctr_history (n INTEGER PRIMARY KEY, engine TEXT NOT NULL, container TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, service TEXT NOT NULL, at TEXT NOT NULL, before TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL, code INTEGER NOT NULL, person TEXT NOT NULL) STRICT;
CREATE INDEX ctr_history_container ON ctr_history(container, n);
CREATE INDEX ctr_history_at ON ctr_history(at);
`, `
CREATE TABLE ctr_need (container TEXT NOT NULL, at INTEGER NOT NULL, cpu REAL NOT NULL, top REAL NOT NULL, memory INTEGER NOT NULL, PRIMARY KEY (container, at)) STRICT, WITHOUT ROWID;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error { return fresh(k).register() }

func fresh(k *core.Kernel) *Module {
	m := &Module{k: k, readers: accounts.Here(), cloud: sync.OnceValue(rented), engines: map[string]*engine{}, subs: map[chan struct{}]struct{}{}, acts: map[string]string{}, plans: map[string]plan{},
		own: map[string]string{}, health: map[string]Rule{}, again: map[string][]time.Time{}, curing: map[string]bool{}, fate: map[string]core.Data{}, doors: map[string]door{}, counting: map[string]bool{}, counted: map[string]time.Time{}, volumesSeen: map[string]volumesLook{}}
	m.use = m.measured
	return m
}

func (m *Module) register() error {
	k := m.k
	if err := k.Migrate("CTR", steps); err != nil {
		return err
	}
	if err := k.MigrateVolatile("CTR", volatileSteps); err != nil {
		return err
	}
	k.EventsNeed("CTR", "containers.read")
	k.Provide("ctr", m)
	k.Provide("logs.containers", logs.Origin(forLogs{m}))
	k.Provide("history.container", aud.Knower(m.forHistory))
	k.Locate("container", m.locate)
	k.Lists("container", func(context.Context) (out []core.Object) {
		m.every(func(r *Row) { out = append(out, m.place(r)) })
		return out
	})
	k.Provide("ctr.labels", mon.Labeller(m))
	k.OnStart(m.start)
	if f, ok := core.Use[finder](k, "ins.found"); ok {
		f.OnChange(m.remark)
	}

	read := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "containers.read", Risk: core.View, Fresh: core.No}
	}
	core.Handle(k, read("containers.engines", "CTR-01"), m.look)
	core.Handle(k, core.Action{Name: "containers.connect", Feature: "CTR-01"}, m.connect)
	core.Handle(k, core.Action{Name: "containers.disconnect", Feature: "CTR-01"}, m.disconnect)
	core.Handle(k, read("containers.list", "CTR-03"), m.list)
	core.Stream(k, read("containers.live", "CTR-03"), m.live)

	act := func(verb string, r core.Risk) {
		core.Handle(k, core.Action{Name: "containers." + verb, Feature: "CTR-04", Risk: r}, func(c *core.Ctx, in ActIn) (core.JobInfo, error) { return m.act(c, verb, in) })
	}
	// Starting interrupts nothing.
	act("start", core.Change)
	act("unpause", core.Change)
	act("stop", core.Disrupt)
	act("restart", core.Disrupt)
	act("pause", core.Disrupt)

	core.Handle(k, read("containers.inspect", "CTR-06"), m.inspect)
	core.Handle(k, read("containers.changes", "CTR-06"), m.changes)
	core.Handle(k, read("containers.history", "CTR-06"), m.history)
	core.Handle(k, core.Action{Name: "containers.reveal", Feature: "CTR-06", Permission: "secrets.reveal", Risk: core.View, Fresh: core.Yes, Sensitive: true}, m.reveal)
	core.Stream(k, core.Action{Name: "containers.logs", Feature: "CTR-07"}, m.logs)

	m.registerMaking(read)
	m.registerStacks(read)
	m.registerRegistries()
	m.registerImages(read)
	m.registerVolumes(read)
	m.registerNetworks(read)
	m.registerClean()

	core.Handle(k, read("containers.guard", "CTR-27"), m.guard)
	core.Handle(k, core.Action{Name: "containers.guard.set", Feature: "CTR-27"}, m.setGuard)
	core.Handle(k, core.Action{Name: "containers.guard.allow", Feature: "CTR-27"}, m.allow)
	// Taking an exception back only makes the border tighter.
	core.Handle(k, core.Action{Name: "containers.guard.withdraw", Feature: "CTR-27", Risk: core.Change, Fresh: core.No}, m.withdraw)
	return nil
}

func (m *Module) start(ctx context.Context) error {
	if err := m.loadRules(ctx); err != nil {
		return err
	}
	if err := m.loadMade(ctx); err != nil {
		return err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT kind,use FROM ctr_engine`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, use string
		if err := rows.Scan(&kind, &use); err != nil {
			return err
		}
		m.follow(kind, use)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
		a.AddSource([]string{"container-unhealthy", "container-restarts-in-a-loop"}, m.conditions)
	}
	if s, ok := core.Use[*dsk.Search](m.k, "search"); ok {
		s.Add(dsk.Finder{Name: "CTR", Kinds: []string{"container"}, Permission: "containers.read", Find: m.find})
	}
	if x, ok := core.Use[*mon.Module](m.k, "mon"); ok {
		x.AddFindings(m.troubles)
	}
	m.startMaking()
	m.startImages()
	m.k.Every(24*time.Hour, func(ctx context.Context) {
		_, _ = m.k.Volatile.Exec(ctx, `DELETE FROM ctr_history WHERE at < ?`, core.FormatTime(time.Now().Add(-90*24*time.Hour)))
	})
	return nil
}

func (m *Module) system(ctx context.Context) *core.Ctx {
	return m.k.System(ctx, "containers.watch", "CTR-03")
}

func (m *Module) server() iam.Server {
	if i, ok := core.Use[*iam.Module](m.k, "iam"); ok {
		return i.Server(core.Meta{})
	}
	return iam.Server{}
}

func (m *Module) logCenter() (*logs.Module, error) {
	l, ok := core.Use[*logs.Module](m.k, "log")
	if !ok {
		return nil, fault.Unavailable("The Log Center")
	}
	return l, nil
}

// ---- Engines (CTR-01) ------------------------------------------------------

type EngineView struct {
	api.Engine
	Use       string `json:"use,omitempty"` // full, view; empty if not connected
	LastError string `json:"lastError,omitempty"`
}

type enginesOut struct {
	Engines []EngineView `json:"engines"`
	// Accounts can control the engine without NOVA, which is the same as full
	// control of the server. Only shown with engine.manage.
	Accounts []string `json:"accounts"`
	// Risky counts running containers with full control of the server.
	Risky int `json:"risky"`
}

func (m *Module) look(c *core.Ctx, _ struct{}) (out enginesOut, err error) {
	l, err := core.Call[[]api.Engine](c, c.Broker(), api.OpLook, struct{}{})
	if err != nil {
		return out, err
	}
	out.Accounts = []string{}
	for _, e := range l {
		v := EngineView{Engine: e}
		m.mu.Lock()
		if x := m.engines[e.Kind]; x != nil {
			v.Use = x.use
		}
		m.mu.Unlock()
		if e.State == api.Stopped && c.MayAll("logs.read") {
			v.LastError = m.lastWords(c, e.Kind)
		}
		out.Engines = append(out.Engines, v)
	}
	if c.MayAll("engine.manage") {
		out.Accounts = m.direct()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		for _, r := range e.rows {
			if r.full() && r.Status == "running" && m.may(c, "containers.read", r) {
				out.Risky++
			}
		}
	}
	return out, nil
}

// lastWords reads why the engine is not running.
func (m *Module) lastWords(c *core.Ctx, kind string) string {
	l, err := m.logCenter()
	if err != nil {
		return ""
	}
	lines, err := l.Tail(c, logs.Source{Open: func(p logapi.Place) (*rpc.Call, error) {
		return core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Service, Name: kind + ".service", Place: p})
	}}, logapi.Place{Lines: 50, Limit: 50})
	if err != nil {
		return ""
	}
	for _, e := range slices.Backward(lines) {
		if e.Level == "error" {
			return e.Text
		}
	}
	return ""
}

// direct lists the accounts that may open the engine's socket.
func (m *Module) direct() []string {
	out := []string{}
	all, err := m.readers.All()
	if err != nil {
		return out
	}
	for _, a := range all {
		if a.Name == "nova-engine" || a.UID == 0 {
			continue // the broker's own account, and root who may do everything
		}
		if g, err := m.readers.Groups(a); err == nil && slices.Contains(g, "docker") {
			out = append(out, a.Name)
		}
	}
	slices.Sort(out)
	return out
}

type ConnectIn struct {
	Engine string `json:"engine"`
	Use    string `json:"use"`
}

func (i ConnectIn) Object() core.Object {
	return core.Object{Kind: "engine", ID: i.Engine, Name: engineName(i.Engine)}
}

func engineName(kind string) string {
	if kind == "" {
		return "engine"
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

func (m *Module) connect(c *core.Ctx, in ConnectIn) (EngineView, error) {
	if in.Engine != api.Docker && in.Engine != api.Podman {
		return EngineView{}, fault.Invalid("engine", "Choose one of the engines that were found.")
	}
	if in.Use == "" {
		in.Use = useFull
	}
	if in.Use != useFull && in.Use != useView {
		return EngineView{}, fault.Invalid("use", "Choose full use or view only.")
	}
	// An empty list opens the engine and says exactly why it does not work.
	if _, err := core.Call[api.ListOut](c, c.Broker(), api.OpList, api.ListIn{Engine: in.Engine, IDs: []string{}, Rules: m.facts(c)}); err != nil {
		return EngineView{}, err
	}
	l, err := core.Call[[]api.Engine](c, c.Broker(), api.OpLook, struct{}{})
	if err != nil {
		return EngineView{}, err
	}
	i := slices.IndexFunc(l, func(e api.Engine) bool { return e.Kind == in.Engine })
	if i < 0 || l[i].State != api.Works && l[i].State != api.Old {
		return EngineView{}, fault.New(409, "CTR-SAME-ENGINE", "This is the same engine under a second name.", "Connect it under its first name.")
	}
	e := l[i]
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_engine VALUES (?,?,?,?) ON CONFLICT(kind) DO UPDATE SET use=excluded.use, at=excluded.at, person=excluded.person`, in.Engine, in.Use, core.Now(), c.Person.Name)
		return err
	})
	if err != nil {
		return EngineView{}, err
	}
	c.Note("engine", e.Name)
	c.Note("version", e.Version)
	c.Note("mode", in.Use)
	c.Note("rootless", e.Rootless)
	c.Note("weak", e.Weak)
	c.Note("accounts", m.direct())
	m.follow(in.Engine, in.Use)
	c.Emit("engine.connected", core.Data{"engine": e.Name, "version": e.Version, "use": in.Use, "rootless": e.Rootless, "missing": e.Missing, "weak": e.Weak})
	return EngineView{Engine: e, Use: in.Use}, nil
}

func (m *Module) disconnect(c *core.Ctx, in ConnectIn) (struct{}, error) {
	m.mu.Lock()
	e := m.engines[in.Engine]
	m.mu.Unlock()
	if e == nil {
		return struct{}{}, fault.NotFound()
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM ctr_engine WHERE kind=?`, in.Engine)
		return err
	})
	if err != nil {
		return struct{}{}, err
	}
	c.Note("engine", in.Engine)
	m.forget(in.Engine)
	return struct{}{}, nil
}
