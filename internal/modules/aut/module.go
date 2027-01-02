// Package aut is the AUT module of Core: work that happens at chosen times.
//
// Core decides when something runs and keeps the records. The work itself is
// done by the Session Worker of the account that it belongs to, in a unit of
// its own that outlives Core. Nothing here runs with more rights than the
// person whom the schedule belongs to has at that moment.
package aut

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/scr"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

const (
	setLimit    = "aut.time-limit-of-a-run"
	setKeep     = "aut.keep-runs"
	setParallel = "aut.runs-at-the-same-time"
	setMissed   = "aut.make-up-for-missed-runs"

	read   = "automation.read"
	manage = "automation.manage"
	run    = "automation.run"
	shell  = "terminal.use"

	mostRows = 10_000 // records of one schedule
	trash    = 30 * 24 * time.Hour
	idLength = 24
)

// Module is offered as "aut".
type Module struct {
	k    *core.Kernel
	now  func() time.Time
	boot func() string
	wake chan struct{}

	// starting guards booted: one start of the server counts once.
	starting sync.Mutex

	mu   sync.Mutex
	all  map[string]*item
	busy int
	line []*int // who waits for room
	// dirty are schedules with outputs that nobody has looked through yet.
	dirty map[string]bool
	// trials are test runs of drafts; they are forgotten when Core ends.
	trials     map[string]trial
	life       context.Context // of Core
	changed    chan struct{}
	loadedOnce bool // the schedules are known, see conditions
}

// projects is what the PRJ module offers as "prj.releases".
type projects interface {
	Get(id string) (prj.ReleasePlace, bool)
	Sees(person *core.Person, id string) bool
	Hand(ctx context.Context, project, env string, programs []string, then *prj.Settings) (*unit.Hand, prj.Settings, []string, error)
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, boot: keep.BootID, wake: make(chan struct{}, 1), all: map[string]*item{}, dirty: map[string]bool{}, trials: map[string]trial{}, changed: make(chan struct{})}
	if err := errors.Join(
		k.Migrate("AUT", steps),
		k.Setting(core.SettingDef{Key: setLimit, Kind: core.Int, Default: 3600, Min: 1, Max: weekSeconds, Unit: "seconds"}),
		k.Setting(core.SettingDef{Key: setKeep, Kind: core.Int, Default: 90, Min: 7, Max: 730, Unit: "days"}),
		k.Setting(core.SettingDef{Key: setParallel, Kind: core.Int, Default: min(50, 2*runtime.NumCPU()), Min: 1, Max: 50}),
		k.Setting(core.SettingDef{Key: setMissed, Kind: core.Choice, Default: missedOnce, Options: []string{missedNever, missedOnce, missedAll}}),
	); err != nil {
		return nil, err
	}
	k.EventsNeed("AUT", read)
	k.Locate("schedule", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		s, ok := m.get(o.ID)
		if !ok {
			return nil, false
		}
		return []core.Object{s.object()}, true
	})
	k.Works(core.Work{Kind: "schedule", Of: m.owned, Give: m.give, Read: m.reread})
	m.registerSchedules()
	m.registerRuns()
	m.registerAdopt()
	k.Provide("aut", m)
	k.Provide("aut.programs", programs{m})
	k.Provide("aut.missed", m.missedIn)
	k.On("person.removed", func(ctx context.Context, _ core.Event) { m.sweep(ctx) })
	for _, n := range []string{"project.archived", "project.deleted"} {
		k.On(n, func(ctx context.Context, _ core.Event) { m.sweep(ctx) })
	}
	k.On("access.emergency-started", func(ctx context.Context, _ core.Event) { m.emergency(ctx) })
	k.Jobs.Resumable("automation.run", m.follow)
	k.OnStart(m.start)
	return m, nil
}

func (m *Module) start(ctx context.Context) error {
	if err := m.load(ctx); err != nil {
		return err
	}
	if err := m.lasts(ctx); err != nil {
		return err
	}
	if err := m.resume(ctx); err != nil {
		return err
	}
	if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
		a.AddSource([]string{"schedule-failed-or-did-not-run"}, m.conditions)
	}
	m.mu.Lock()
	m.loadedOnce = true
	m.mu.Unlock()
	m.k.Go(func(ctx context.Context) {
		m.mu.Lock()
		m.life = ctx
		m.mu.Unlock()
		m.sweep(ctx)
		m.finishTaking(ctx)
		m.booted(ctx)
		m.loop(ctx)
	})
	m.k.Every(time.Minute, m.sweep)
	m.k.Every(time.Hour, m.prune)
	return nil
}

// booted starts what runs after every start of the server.
func (m *Module) booted(ctx context.Context) {
	m.starting.Lock()
	defer m.starting.Unlock()
	now := m.boot()
	before, err := m.known(ctx, "boot")
	if err != nil || now == "" || now == before {
		return
	}
	if err := m.note(ctx, "boot", now); err != nil {
		m.k.Log.Error("the start of the server was not noted", "err", err)
		return
	}
	if before == "" {
		return // NOVA is new here, not the server
	}
	m.mu.Lock()
	var l []*item
	for _, x := range m.all {
		if x.active() && x.rule.Start {
			l = append(l, x)
		}
	}
	m.mu.Unlock()
	for _, x := range l {
		s := m.copyOf(x)
		if held, _ := m.holds(ctx, s); held != "" {
			continue
		}
		if err := m.begin(ctx, x, time.Time{}, nil, []*Run{newRun(&s, m.now())}); err != nil {
			m.k.Log.Error("a schedule could not be started", "schedule", s.ID, "err", err)
		}
	}
}

// lasts finds the last result of every schedule.
func (m *Module) lasts(ctx context.Context) error {
	m.mu.Lock()
	ids := make([]string, 0, len(m.all))
	for id := range m.all {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		old, err := m.numbers(ctx, id, 20)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.all[id].usual, m.all[id].good = usual(old), len(old)
		m.mu.Unlock()
		l, err := m.runs(ctx, `WHERE schedule=? AND state IN ('succeeded','failed','interrupted','missed') ORDER BY planned DESC LIMIT 20`, id)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(l, func(r Run) bool { return r.Counts }); i >= 0 {
			m.mu.Lock()
			m.all[id].last = &l[i]
			m.mu.Unlock()
		}
	}
	return nil
}

func (m *Module) get(id string) (Schedule, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x := m.all[id]; x != nil {
		return x.s, true
	}
	return Schedule{}, false
}

// closing tells whether Core ends. Work that it has begun goes on then.
func (m *Module) closing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.life != nil && m.life.Err() != nil
}

func (m *Module) copyOf(x *item) Schedule { m.mu.Lock(); defer m.mu.Unlock(); return x.s }

// change tells everybody who watches. The caller holds the lock.
func (m *Module) change() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// holds tells why a schedule may not run now although it is not paused, and
// returns the person whom it belongs to.
func (m *Module) holds(ctx context.Context, s Schedule) (string, *core.Person) {
	p, err := m.k.IDs.Person(ctx, s.Owner)
	if f := fault.From(err); err != nil && f.Code != "NOT-FOUND" {
		return heldUnknown, nil
	}
	if err != nil || p.State != "active" || p.Account == "" && s.What.Kind != Nova {
		return HeldOwner, nil
	}
	if s.Project != "" {
		j, ok := core.Use[projects](m.k, "prj.releases")
		if !ok {
			return HeldProject, p
		}
		if x, ok := j.Get(s.Project); !ok || x.ReadOnly {
			return HeldProject, p
		}
		if !j.Sees(p, s.Project) {
			return HeldRights, p
		}
	}
	if !m.may(p, &s) {
		return HeldRights, p
	}
	return "", p
}

// may tells whether a person has the rights that a schedule needs.
func (m *Module) may(p *core.Person, s *Schedule) bool {
	o := s.object()
	if s.What.Kind == Nova {
		own, ok := m.own(&s.What)
		return ok && m.k.MayAt(p, manage, o) && own.May(p, s.What.Input)
	}
	return m.k.MayAt(p, manage, o) && (s.What.Kind == Request || m.k.MayAt(p, shell, o))
}

// hold remembers why a schedule is held and tells whether that is new.
func (m *Module) hold(x *item, why string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x.held == why {
		return false
	}
	x.held, x.since = why, m.now()
	m.change()
	return why != ""
}

// sweep looks whether owners and projects are still there, and ends what runs
// for somebody who has lost the right (AUT-R4).
func (m *Module) sweep(ctx context.Context) {
	m.mu.Lock()
	l := make([]*item, 0, len(m.all))
	for _, x := range m.all {
		if x.s.Removed == "" {
			l = append(l, x)
		}
	}
	m.mu.Unlock()
	for _, x := range l {
		if ctx.Err() != nil {
			return
		}
		held, _ := m.holds(ctx, m.copyOf(x))
		if held == heldUnknown {
			continue
		}
		m.hold(x, held)
		if held == "" {
			continue
		}
		m.mu.Lock()
		if x.live != nil {
			m.halt(x.live, "owner")
		}
		m.mu.Unlock()
	}
}

// emergency pauses everything after somebody has signed everyone out: whoever
// got in may have planted a schedule (IAM-17).
func (m *Module) emergency(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.all {
		if x.s.Paused || x.s.Removed != "" {
			continue
		}
		s := x.s
		s.Paused, s.Why = true, WhyEmergency
		if err := m.store(ctx, x, s); err != nil {
			m.k.Log.Error("a schedule could not be paused", "schedule", s.ID, "err", err)
		}
		if x.live != nil {
			m.halt(x.live, "owner")
		}
	}
}

// loaded tells whether more wants to run than the server can do.
func (m *Module) loaded() bool {
	x, ok := core.Use[interface{ Now() (mon.Reading, bool) }](m.k, "mon")
	if !ok {
		return false
	}
	r, ok := x.Now()
	i := slices.Index(meter.Fixed, meter.Load)
	return ok && i < len(r.Sample.Values) && r.Machine.Cores > 0 && time.Since(r.Sample.At) < 5*time.Minute && r.Sample.Values[i] > heavy*float64(r.Machine.Cores)
}

// ready is the last gate before something runs: the owner is active and has
// the rights, and the values of the project are read.
func (m *Module) ready(ctx context.Context, r *Run) (c *core.Ctx, w *worker.Work, held string, err error) {
	s := Schedule{Draft: *r.draft, Owner: r.Owner}
	held, _ = m.holds(ctx, s)
	if held == heldUnknown {
		return nil, nil, "", unknownOwner()
	}
	if held != "" {
		return nil, nil, held, nil
	}
	if c, err = m.k.ForPerson(ctx, r.Owner, "automation.run", "AUT-01"); err != nil {
		return nil, nil, HeldOwner, nil //nolint:nilerr // the reason is held
	}
	c.Target = s.object()
	w, err = m.order(c, &s.Draft, r.Inputs)
	return c, w, "", err
}

// order is the complete work for the worker, in exactly the surroundings that
// every other run has.
func (m *Module) order(c *core.Ctx, d *Draft, inputs map[string]string) (*worker.Work, error) {
	w := d.What.work(inputs)
	w.Title, w.LimitMs, w.Priority = d.Name, int64(d.Limits.Seconds)*1000, d.Limits.Priority
	for _, x := range []string{d.Limits.Must, d.Limits.MustNot} {
		if x != "" && !slices.Contains(w.Watch, x) {
			w.Watch = append(w.Watch, x)
		}
	}
	if d.Project == "" {
		return w, nil
	}
	j, ok := core.Use[projects](m.k, "prj.releases")
	if !ok {
		return nil, fault.NotFound()
	}
	p, ok := j.Get(d.Project)
	if !ok || !j.Sees(c.Person, d.Project) {
		return nil, fault.NotFound()
	}
	if w.Dir == "" && d.What.Kind != Request {
		w.Dir = string(p.Dir)
	}
	h, now, _, err := j.Hand(c, d.Project, d.What.Env, []string{d.ID}, nil)
	if err != nil {
		return nil, err
	}
	// A schedule could show what it receives, so its owner has to be somebody
	// who could give a secret to a program.
	if len(now.Secrets) > 0 && !m.k.MayAt(c.Person, "secrets.use", core.Object{Kind: "secret", Project: d.Project, Env: d.What.Env}) {
		return nil, fault.New(403, "AUT-SECRETS", "It uses secrets for "+d.What.Env+", and the person whom it belongs to may not use these.", "Ask for the right, or choose the values of another environment.")
	}
	for n := range w.Env { // what the schedule says comes before the project
		delete(h.Env, n)
		delete(h.Files, n)
	}
	w.Hand = h
	if _, own := w.Env["PATH"]; !own && p.Account == c.Person.Account && d.What.Env == scr.Development {
		if x, ok := core.Use[interface {
			ShellOf(c *core.Ctx, project string) (string, map[string]string, error)
		}](m.k, "prj.shell"); ok {
			if _, env, err := x.ShellOf(c, d.Project); err == nil && env["PATH"] != "" {
				w.Env["PATH"] = env["PATH"]
			}
		}
	}
	return w, nil
}

// programs lets secrets be given to schedules, as to other programs of a
// project (SCR-02).
type programs struct{ m *Module }

func (p programs) Programs(project string) []scr.Program {
	out := []scr.Program{}
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	for _, x := range p.m.all {
		if x.s.Project == project && project != "" && x.s.Removed == "" {
			out = append(out, scr.Program{ID: x.s.ID, Name: x.s.Name})
		}
	}
	slices.SortFunc(out, func(a, b scr.Program) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// conditions are the schedules whose last planned run was not good.
func (m *Module) conditions(context.Context) ([]alr.Condition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.loadedOnce {
		return nil, fault.New(503, "AUT-NOT-READY", "The schedules are not known yet.", "")
	}
	out := []alr.Condition{}
	for _, x := range m.all {
		if !x.active() {
			continue
		}
		c := alr.Condition{Rule: "schedule-failed-or-did-not-run", Object: x.s.object(), Value: 1}
		switch l := x.last; {
		case x.held != "":
			c.Detail, c.Since = heldFault(x.held).Message, x.since
		case l != nil && (l.State == Failed || l.State == Interrupted || l.State == Missed) && l.Error != nil:
			c.Detail, c.Since = l.Error.Message, core.ParseTime(l.Ended)
		default:
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b alr.Condition) int { return strings.Compare(a.Object.ID, b.Object.ID) })
	return out, nil
}

// slow tells the owner that a run took much longer than it usually does.
func (m *Module) slow(ctx context.Context, x *item, r *Run) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	s := m.copyOf(x)
	if err := d.Tell(context.WithoutCancel(ctx), s.Owner, dsk.Note{Cause: "schedule-slow:" + s.ID, Need: read, Severity: "warning", Kind: "schedule.slow", Module: "AUT",
		Title: "“" + s.Name + "” took unusually long", Body: "It took " + span(int(r.Ms/1000)) + ", more than twice as long as usual.", Object: s.object()}); err != nil {
		m.k.Log.Warn("a slow run was not told", "err", err)
	}
}

// prune removes old outputs; the numbers stay (AUT-03).
func (m *Module) prune(ctx context.Context) {
	old := core.FormatTime(m.now().Add(-trash))
	m.mu.Lock()
	var gone, l []Schedule
	for id, x := range m.all {
		if x.s.Removed != "" && x.s.Removed < old && x.live == nil {
			gone = append(gone, x.s)
		} else if m.dirty[id] || m.now().Hour() == 4 { // age alone matters once a day
			l = append(l, x.s)
		}
	}
	m.mu.Unlock()
	for _, s := range gone {
		if m.keep(ctx, &s, 0) {
			if _, err := m.k.Records.Exec(ctx, `DELETE FROM aut_schedules WHERE id=?`, s.ID); err != nil {
				m.k.Log.Error("a removed schedule could not be deleted", "err", err)
				continue
			}
			m.mu.Lock()
			delete(m.all, s.ID)
			m.mu.Unlock()
		}
	}
	for _, s := range l {
		if m.keep(ctx, &s, s.Limits.KeepDays) {
			m.mu.Lock()
			delete(m.dirty, s.ID)
			m.mu.Unlock()
		}
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM aut_runs WHERE schedule=? AND ended<>'' AND id NOT IN (SELECT id FROM aut_runs WHERE schedule=? ORDER BY planned DESC LIMIT ?)`, s.ID, s.ID, mostRows); err != nil {
			m.k.Log.Error("old runs could not be removed", "err", err)
		}
	}
}

// keep asks every account that has run a schedule to remove old outputs.
func (m *Module) keep(ctx context.Context, s *Schedule, days int) bool {
	rows, err := m.runs(ctx, `WHERE schedule=? AND began<>'' AND coalesce(json_extract(data,'$.gone'),0)=0 ORDER BY planned DESC`, s.ID)
	if err != nil {
		m.k.Log.Error("the runs of a schedule could not be read", "err", err)
		return false
	}
	accounts := map[string]bool{}
	for _, r := range rows {
		if r.Account != "" {
			accounts[r.Account] = true
		}
	}
	ok := true
	for a := range accounts {
		c, cancel := context.WithTimeout(ctx, time.Minute)
		sys := m.k.System(c, "automation.keep", "AUT-03")
		out, err := core.Call[worker.KeepOut](sys, sys.WorkerOf(a), "aut.keep", worker.KeepIn{Schedule: s.ID, Days: days, Bytes: int64(s.Limits.KeepMB) << 20})
		cancel()
		if err != nil {
			m.k.Log.Warn("old outputs could not be removed", "account", a, "err", err)
			ok = false
			continue
		}
		for _, n := range out.Removed {
			id := n[:min(len(n), idLength)] // behind it is the attempt
			if _, err := m.k.Records.Exec(ctx, `UPDATE aut_runs SET data=json_set(data,'$.gone',json('true')) WHERE id=?`, id); err != nil {
				ok = false
			}
		}
	}
	return ok
}
