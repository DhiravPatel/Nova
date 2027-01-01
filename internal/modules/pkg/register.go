// Package pkg is the module for packages and system updates (PKG). It gives
// the package manager of the system a face and keeps no list of its own: what
// is installed and what is newer is asked every time. It only remembers what
// was done, when the sources were asked, and since when a restart is due.
//
// Changes are made by the Privileged Helper in a service of their own, which
// goes on when Core ends. The job here only watches the record of that run.
package pkg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

const (
	jobKind = "packages.run"
	lock    = "packages"

	factRefreshed = "refreshed" // the last time that all lists came
	factTried     = "tried"
	factSilent    = "silent"
	factDue       = "restart-due" // since when the server needs a restart
	factTold      = "updates-told"
	factAuto      = "auto-run"
)

var steps = []string{`
CREATE TABLE pkg_facts (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE pkg_runs (id TEXT PRIMARY KEY, at TEXT NOT NULL, ended TEXT NOT NULL, do TEXT NOT NULL, person TEXT NOT NULL, result TEXT NOT NULL, record TEXT NOT NULL) STRICT;
CREATE INDEX pkg_runs_at ON pkg_runs (at);
`}

type Module struct {
	k   *core.Kernel
	now func() time.Time
	// unit tells how a service does; tests put their own here.
	unit  func(ctx context.Context, name string) (*units.Unit, error)
	watch time.Duration // how long a restarted service is watched
	step  time.Duration // between two looks at the record of a run

	mu        sync.Mutex
	plans     map[string]*Preview
	updates   []pkgapi.Update
	updatesAt time.Time
	running   *pkgapi.Running

	asking  sync.Mutex // one refresh at a time
	storing sync.Mutex
	offset  time.Duration
	began   time.Time
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, began: time.Now(), unit: unit, watch: 6 * time.Second, step: 500 * time.Millisecond, plans: map[string]*Preview{},
		// Not every server asks at the same moment (PKG-03).
		offset: time.Duration(rand.Int64N(int64(2 * time.Hour)))} //nolint:gosec // no secret
	if err := k.Migrate("PKG", steps); err != nil {
		return nil, err
	}
	k.EventsNeed("PKG", "packages.read")
	k.Jobs.Resumable(jobKind, m.resume)
	m.reading()
	m.changing()
	m.restarting()
	m.origins()
	k.Provide("packages", m)
	k.OnStart(func(context.Context) error {
		if a, ok := core.Use[*alr.Module](k, "alerts"); ok {
			a.AddSource([]string{"urgent-security-update", "restart-is-overdue"}, m.conditions)
		}
		k.Every(time.Minute, m.tick)
		return nil
	})
	return m, nil
}

func unit(ctx context.Context, name string) (*units.Unit, error) {
	b, err := units.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return b.Get(ctx, name, false)
}

func (m *Module) fact(ctx context.Context, key string) string {
	var v string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT value FROM pkg_facts WHERE key=?`, key).Scan(&v)
	return v
}

func (m *Module) setFact(ctx context.Context, key, value string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO pkg_facts VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, value)
		return err
	})
}

func (m *Module) moment(ctx context.Context, key string) time.Time {
	t, _ := time.Parse(time.RFC3339, m.fact(ctx, key))
	return t
}

func (m *Module) silent(ctx context.Context) []pkgapi.Silent {
	l := []pkgapi.Silent{}
	_ = json.Unmarshal([]byte(m.fact(ctx, factSilent)), &l)
	return l
}

func look(c *core.Ctx, in pkgapi.LookIn) (pkgapi.Look, error) {
	return core.Call[pkgapi.Look](c, c.Helper(), pkgapi.OpLook, in)
}

func (m *Module) tick(ctx context.Context) {
	// What a run did while Core was away belongs into the history, too.
	m.settle(ctx)
	now := m.now()
	tried := m.moment(ctx, factTried)
	wait := 24 * time.Hour
	if len(m.silent(ctx)) > 0 {
		wait = 3 * time.Hour
	}
	if tried.IsZero() {
		if now.Sub(m.began) < m.offset/8 { // within a quarter of an hour
			return
		}
	} else if now.Sub(tried) < wait+m.offset {
		return
	}
	if pkgapi.Live(m.k.Dirs) {
		return
	}
	c := m.k.System(ctx, "packages.refresh", "PKG-03")
	if _, err := m.refresh(c); err != nil {
		if fault.From(err).Code == "UNSUPPORTED" {
			return
		}
		m.k.Log.Warn("the package lists were not refreshed", "err", err)
	}
	m.observe(c)
}

// Refreshed is the answer to a refresh.
type Refreshed struct {
	pkgapi.Refreshed
	Problem *fault.Fault `json:"problem,omitempty"`
	Updates int          `json:"updates"`
}

func (m *Module) refresh(c *core.Ctx) (Refreshed, error) {
	m.asking.Lock()
	defer m.asking.Unlock()
	now := core.FormatTime(m.now())
	if err := m.setFact(c, factTried, now); err != nil {
		return Refreshed{}, err
	}
	r, err := core.Call[pkgapi.Refreshed](c, c.Helper(), pkgapi.OpRefresh, struct{}{})
	if err != nil {
		return Refreshed{}, err
	}
	if r.Silent == nil {
		r.Silent = []pkgapi.Silent{}
	}
	b, _ := json.Marshal(r.Silent)
	if err := m.setFact(c, factSilent, string(b)); err != nil {
		return Refreshed{}, err
	}
	if len(r.Silent) == 0 {
		if err := m.setFact(c, factRefreshed, now); err != nil {
			return Refreshed{}, err
		}
	}
	l, err := m.fresh(c)
	if err != nil {
		return Refreshed{}, err
	}
	m.tell(c, l)
	return Refreshed{Refreshed: r, Problem: quietSources(r.Sources, r.Silent), Updates: len(l)}, nil
}

// fresh asks for the updates and keeps the answer for the alerts.
func (m *Module) fresh(c *core.Ctx) ([]pkgapi.Update, error) {
	l, err := look(c, pkgapi.LookIn{What: pkgapi.LookUpdates})
	if err != nil {
		return nil, err
	}
	if l.Updates == nil {
		l.Updates = []pkgapi.Update{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updates, m.updatesAt = l.Updates, m.now()
	return slices.Clone(l.Updates), nil
}

var order = []string{"critical", "important", "moderate", "low", ""}

// tell says once for each new set of security updates that they are there.
func (m *Module) tell(c *core.Ctx, l []pkgapi.Update) {
	sec := slices.DeleteFunc(slices.Clone(l), func(u pkgapi.Update) bool { return u.Kind != pkgapi.Security || u.Waits == "steps" })
	key := ""
	for _, u := range sec {
		key += u.Name + "=" + u.To + " "
	}
	if key == m.fact(c, factTold) {
		return
	}
	if err := m.setFact(c, factTold, key); err != nil || len(sec) == 0 {
		return
	}
	open := m.attacked(c)
	slices.SortStableFunc(sec, func(a, b pkgapi.Update) int {
		if x, y := open[a.Name], open[b.Name]; x != y {
			return map[bool]int{true: -1, false: 1}[x]
		}
		return slices.Index(order, a.Severity) - slices.Index(order, b.Severity)
	})
	m.k.Emit("update.available", core.Object{Kind: "packages", Name: "System updates"}, core.Data{"security": len(sec), "all": len(l), "first": sec[0].Name, "severity": sec[0].Severity})
}

// attacked are the packages with a hole that is being used by attackers. Only
// the Security Center can know; without it nothing is claimed.
func (m *Module) attacked(ctx context.Context) map[string]bool {
	if f, ok := core.Use[func(context.Context) map[string]bool](m.k, "sec.attacked"); ok {
		return f(ctx)
	}
	return map[string]bool{}
}

// observe looks at what may have changed without NOVA: the automatic updates
// of the system, and whether a restart is due.
func (m *Module) observe(c *core.Ctx) {
	if r, err := look(c, pkgapi.LookIn{What: pkgapi.LookRunning}); err == nil && r.Running != nil {
		m.seen(c, r.Running)
	}
	st, err := look(c, pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil || st.State == nil || st.State.Auto.LastAt.IsZero() {
		return
	}
	a := st.State.Auto
	at := core.FormatTime(a.LastAt)
	old := m.fact(c, factAuto)
	if old == at {
		return
	}
	if m.setFact(c, factAuto, at) != nil || old == "" || len(a.Last) == 0 && a.Failed == "" {
		return // the first look, or a run without anything to report
	}
	result := "worked"
	if a.Failed != "" {
		result = "failed"
	}
	d := core.Data{"count": len(a.Last), "packages": some(a.Last), "result": result, "cause": a.Failed, "restart": m.fact(c, factDue) != "", "at": at}
	o := core.Object{Kind: "packages", Name: "Automatic updates"}
	if err := m.k.Audit.System(c, "packages.automatic-run", "PKG-05", o, d); err != nil {
		m.k.Log.Error("a run of the automatic updates is not in the audit log", "err", err)
	}
	m.k.Emit("update.automatic-run", o, d)
}

func some(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l[:min(len(l), 50)]
}

// seen remembers since when a restart of the server is due.
func (m *Module) seen(ctx context.Context, r *pkgapi.Running) {
	m.mu.Lock()
	m.running = r
	m.mu.Unlock()
	due := r.Restart() || r.Marked
	since := m.fact(ctx, factDue)
	switch {
	case due && since == "":
		at := m.now()
		if t, err := time.Parse(time.RFC3339, r.MarkedAt); err == nil && t.Before(at) {
			at = t
		}
		if m.setFact(ctx, factDue, core.FormatTime(at)) != nil {
			return
		}
	case !due && since != "":
		_ = m.setFact(ctx, factDue, "")
		return
	default:
		return
	}
	names := []string{}
	for _, s := range r.Stale {
		if s.Kind == "service" {
			names = append(names, s.Name)
		}
	}
	m.k.Emit("restart.required", core.Object{Kind: "server", Name: "This server"}, core.Data{"server": true, "services": some(names), "installed": r.Installed, "running": r.Kernel})
}

// Overdue is how long a restart may wait before people are reminded (chapter
// 7.5, and PKG-05: two weeks).
const overdue = 14 * 24 * time.Hour

func (m *Module) conditions(ctx context.Context) ([]alr.Condition, error) {
	out := []alr.Condition{}
	if s := m.moment(ctx, factDue); !s.IsZero() && m.now().Sub(s) >= overdue {
		out = append(out, alr.Condition{Rule: "restart-is-overdue", Object: core.Object{Kind: "server", ID: "server", Name: "This server"}, Value: float64(int(m.now().Sub(s).Hours() / 24)), Since: s.Add(overdue), Detail: "Installed updates only work after the server has started again."})
	}
	m.mu.Lock()
	l := slices.Clone(m.updates)
	known := !m.updatesAt.IsZero()
	at := m.updatesAt
	m.mu.Unlock()
	if !known {
		if len(out) > 0 {
			return out, nil
		}
		return nil, errors.New("the updates are not known yet")
	}
	open := m.attacked(ctx)
	for _, u := range l {
		if u.Kind == pkgapi.Security && open[u.Name] {
			out = append(out, alr.Condition{Rule: "urgent-security-update", Object: core.Object{Kind: "package", ID: u.Name, Name: u.Name}, Since: at, Detail: "A hole in " + u.Name + " is being used by attackers. The repair is ready to install."})
		}
	}
	return out, nil
}
