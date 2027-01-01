// Package svc is the SVC module of Core: what runs permanently on the server.
//
// Core reads from systemd itself, over the system's message bus, which needs
// no rights. It changes nothing: every change goes to the Privileged Helper,
// which examines it again.
package svc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

const (
	setMinutes  = "svc.time-to-confirm-vital-changes"
	setPersonal = "svc.personal-services"
	setAttempts = "svc.restarts-allowed"
)

type Module struct {
	k    *core.Kernel
	open func(context.Context) (*units.Bus, error)

	mu       sync.Mutex
	users    int
	stop     context.CancelFunc
	now      *look // while somebody watches
	changed  chan struct{}
	ver      int64
	plans    map[string]plan
	failed   map[string]*units.Unit // nil until the first look
	failedAt time.Time
	quiet    map[string]time.Time
	chosen   []string // the protection that people have added
	changes  []Waiting
	names    map[string]string // for the monitor
	namesAt  time.Time

	entries  map[string]Entry   // services that people have created with NOVA
	seen     map[string]Seen    // failures that somebody has looked at and that do not matter
	counted  map[string]uint32  // restarts by themselves, to notice new ones
	waitsFor context.CancelFunc // of the planned restart
	power    *Plan
	asIs     func() (boot string, up time.Duration)

	failing sync.Mutex // one comparison of failures at a time
	asking  sync.Mutex // one question to the helper about changes at a time
}

var steps = []string{`
CREATE TABLE svc_told (change TEXT PRIMARY KEY, at TEXT NOT NULL) STRICT;
`, `
CREATE TABLE svc_entry (unit TEXT PRIMARY KEY, project TEXT NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE svc_past (id INTEGER PRIMARY KEY AUTOINCREMENT, unit TEXT NOT NULL, at TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('started','stopped','restarted','failed','again','changed')),
  reason TEXT NOT NULL, by TEXT NOT NULL) STRICT;
CREATE INDEX svc_past_unit ON svc_past (unit, id);
CREATE TABLE svc_seen (unit TEXT PRIMARY KEY, cause TEXT NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL) STRICT;
-- The one plan for a restart, and after it what has to be there again.
CREATE TABLE svc_power (id INTEGER PRIMARY KEY CHECK (id = 1), plan TEXT NOT NULL) STRICT;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, open: units.Open, changed: make(chan struct{}), plans: map[string]plan{}, quiet: map[string]time.Time{}, entries: map[string]Entry{}, seen: map[string]Seen{}, counted: map[string]uint32{}, asIs: thisStart}
	if err := k.Migrate("SVC", steps); err != nil {
		return nil, err
	}
	if err := k.Setting(core.SettingDef{Key: setMinutes, Kind: core.Int, Default: 2, Min: 1, Max: 10, Unit: "minutes"}); err != nil {
		return nil, err
	}
	if err := k.Setting(core.SettingDef{Key: setPersonal, Kind: core.Bool, Default: true}); err != nil {
		return nil, err
	}
	if err := k.Setting(core.SettingDef{Key: setAttempts, Kind: core.Int, Default: 5, Min: 1, Max: 20}); err != nil {
		return nil, err
	}
	k.EventsNeed("SVC", "services.read")
	m.registerRead()
	m.registerControl()
	m.registerVital()
	m.registerStart()
	m.registerExplain()
	m.registerSettings()
	m.registerCreate()
	m.registerFailures()
	m.registerTimers()
	m.registerPower()
	k.Provide("svc", m)
	k.Provide("svc.labels", m)
	k.OnStart(func(ctx context.Context) error {
		if err := m.load(ctx); err != nil {
			return err
		}
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			return nil //nolint:nilerr // development on another system
		}
		if a, ok := core.Use[*alr.Module](k, "alerts"); ok {
			a.AddSource([]string{"service-failed"}, m.conditions)
		}
		k.Go(func(ctx context.Context) {
			m.glance(ctx)
			m.askChosen(ctx)
			m.askChanges(ctx)
		})
		k.Every(idle, m.glance)
		k.Every(time.Minute, m.count)
		k.Every(24*time.Hour, m.forget)
		k.Go(m.arrived)
		k.Every(5*time.Second, func(ctx context.Context) {
			if m.waiting() {
				m.askChanges(ctx)
			}
		})
		return nil
	})
	return m, nil
}

func short(name string) string { return strings.TrimSuffix(name, ".service") }

type labels interface {
	Label(u procs.Unit) (name, project, projectName string, ok bool)
}

// project asks PRJ to whom a service belongs. Without PRJ, to nobody.
func (m *Module) project(u *units.Unit) (id, name string) {
	m.mu.Lock()
	e, ok := m.entries[u.Name]
	m.mu.Unlock()
	if ok && e.Project != "" {
		if p, ok := core.Use[projects](m.k, "prj.releases"); ok {
			if x, ok := p.Get(e.Project); ok {
				return e.Project, x.Name
			}
		}
		return e.Project, e.Project // the project decides who sees it, also when it cannot be asked
	}
	if l, ok := core.Use[labels](m.k, "prj.labels"); ok {
		if _, id, name, ok := l.Label(procs.Unit{ID: "service:" + u.Name, Kind: "service", Name: u.Name}); ok {
			return id, name
		}
	}
	return "", ""
}

// Label gives the monitor the names that people have written into their own
// services. It answers from memory.
func (m *Module) Label(u procs.Unit) (name, project, projectName string, ok bool) {
	if u.Kind != "service" {
		return "", "", "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.namesAt) > time.Minute {
		m.namesAt = time.Now()
		m.k.Go(m.readNames)
	}
	n := u.Name
	if !strings.HasSuffix(n, ".service") {
		n += ".service"
	}
	name, ok = m.names[n]
	return name, "", "", ok
}

func (m *Module) readNames(ctx context.Context) {
	l, err := m.present(ctx)
	if err != nil {
		return
	}
	names := map[string]string{}
	for n, u := range l.units {
		if u.GroupOf() == units.Mine && u.Description != "" && u.Description != n {
			names[n] = u.Description
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names = names
}

// conditions tells the alerts which services have failed at this moment: ones
// of people and projects, applications and vital ones. Services that a person
// has stopped are not among them.
func (m *Module) conditions(context.Context) ([]alr.Condition, error) {
	m.mu.Lock()
	failed, at := m.failed, m.failedAt
	m.mu.Unlock()
	if failed == nil || time.Since(at) > 3*idle && !m.watched() {
		return nil, fault.Spec("SVC-01-E1")
	}
	out := []alr.Condition{}
	for _, u := range failed {
		if !m.serious(u) || m.marked(u) {
			continue
		}
		o := m.object(u)
		out = append(out, alr.Condition{Rule: "service-failed", Object: o, Value: 1, Detail: ended(u), Since: u.Since})
	}
	slices.SortFunc(out, func(a, b alr.Condition) int { return strings.Compare(a.Object.ID, b.Object.ID) })
	return out, nil
}

func (m *Module) watched() bool {
	l, _ := m.next()
	return l != nil && l.err == nil
}

// ended says how the last run ended, in one sentence.
func ended(u *units.Unit) string {
	switch {
	case u.Result == "oom-kill":
		return "The system stopped it, because memory was used up."
	case u.Limit:
		return "It was started too often in a short time."
	case u.Result == "timeout":
		return "It was not ready in time."
	case u.Result == "watchdog":
		return "It no longer gave a sign of life."
	case u.ExitSignal:
		return "It was ended by signal " + strconv.Itoa(u.ExitCode) + "."
	}
	return "It ended with code " + strconv.Itoa(u.ExitCode) + "."
}

// cause is the likely reason, from the codes that systemd has for its own
// steps before a program begins.
func cause(u *units.Unit) string {
	if !u.ExitSignal {
		switch u.ExitCode {
		case 126, 127:
			return "A program in its start line was not found or may not be run."
		case 200:
			return "Its working folder does not exist or cannot be opened."
		case 203:
			return "Its program was not found or is not executable."
		case 208, 209:
			return "Its output cannot be written to the place in its definition."
		case 216, 217:
			return "The account that it should run as does not exist."
		case 226:
			return "A folder that its definition names does not exist."
		}
	}
	switch {
	case u.Result == "oom-kill":
		return "The server has too little memory for it."
	case u.Result == "timeout":
		return "It takes longer to start than its definition allows, or waits for something."
	case u.ExitSignal && u.ExitCode == 11, u.ExitSignal && u.ExitCode == 6:
		return "The program crashed."
	}
	return "The last lines of its log usually name the cause."
}

func memory(u *units.Unit) uint64 {
	if u.Group == "" || strings.Contains(u.Group, "..") {
		return u.Memory
	}
	b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", u.Group, "memory.current"))
	if err != nil {
		return u.Memory
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return u.Memory
	}
	return n
}

// Waiting is a change that the safety timer takes back, or one that is over.
type Waiting struct {
	ID      string `json:"id"`
	Unit    string `json:"unit"`
	Action  string `json:"action"`
	Began   string `json:"began"`
	Until   string `json:"until"`
	Left    int    `json:"left"` // seconds, by the clock of the server
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"` // timer, start, person, failed
	Proof   string `json:"proof,omitempty"`
	Settled string `json:"settled,omitempty"`
	// Restored names what the return has put back.
	Restored []string `json:"restored"`
	Trouble  []string `json:"trouble,omitempty"`

	until time.Time
}

func shown(c safety.Change) Waiting {
	w := Waiting{ID: c.ID, Unit: c.Object, Action: strings.TrimPrefix(c.What, "service."), Began: core.FormatTime(c.Began), Until: core.FormatTime(c.Until), State: c.State, Reason: c.Reason,
		Proof: c.Proof, Trouble: c.Outcome, Restored: []string{}, until: c.Until}
	if !c.Settled.IsZero() {
		w.Settled = core.FormatTime(c.Settled)
	}
	for _, s := range c.Steps {
		w.Restored = append(w.Restored, s.Name)
	}
	return w
}

func (m *Module) waiting() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.changes, func(w Waiting) bool { return w.State == safety.Waiting })
}

func (m *Module) askChosen(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	c := m.k.System(ctx, "services.protected", "SVC-11")
	l, err := core.Call[[]string](c, c.Helper(), "svc.protected", struct{}{})
	if err != nil {
		m.k.Log.Debug("the protected services are not known", "err", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chosen = l
}

// askChanges reads the changes that wait or are over, and announces what was
// taken back by itself, once for each.
func (m *Module) askChanges(ctx context.Context) {
	m.asking.Lock()
	defer m.asking.Unlock()
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	c := m.k.System(ctx, "services.changes", "SVC-11")
	l, err := core.Call[[]safety.Change](c, c.Helper(), "safety.list", struct{}{})
	if err != nil {
		m.k.Log.Debug("the waiting changes are not known", "err", err)
		return
	}
	out := []Waiting{}
	for _, x := range l {
		if !strings.HasPrefix(x.What, "service.") {
			continue // another module shows and announces it
		}
		if len(out) < 20 {
			out = append(out, shown(x))
		}
		if (x.State != safety.Returned && x.State != safety.Broken) || x.By != "" || x.Reason == "person" {
			continue
		}
		res, err := m.k.Records.Exec(ctx, `INSERT OR IGNORE INTO svc_told (change,at) VALUES (?,?)`, x.ID, core.Now())
		if err != nil {
			m.k.Log.Error("a return of the safety timer was not noted", "err", err)
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		o := core.Object{Kind: "service", ID: x.Object, Name: short(x.Object)}
		s := m.k.System(ctx, "services.reverted", "SVC-11")
		s.Target = o
		d := core.Data{"change": x.What, "reason": x.Reason, "state": x.State, "began": core.FormatTime(x.Began)}
		if err := s.Record("done", d); err != nil {
			m.k.Log.Error("a return of the safety timer is not in the audit log", "err", err)
		}
		m.k.Emit("protection.reverted", o, d)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes = out
	m.poke()
}

// poke tells the watchers that something besides the services has changed. The
// caller holds the lock.
func (m *Module) poke() {
	m.ver++
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Module) vital(u *units.Unit) string {
	if c := units.Vital(u, units.Inside(u), "/usr/bin/nova"); c != "" {
		return c
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.Contains(m.chosen, u.Name) {
		return units.Chosen
	}
	return ""
}

func seconds(d time.Duration) string {
	n := max(1, int(d.Round(time.Second)/time.Second))
	if n == 1 {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", n)
}
