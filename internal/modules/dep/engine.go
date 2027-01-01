package dep

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
)

// asked says how a run came to be.
type asked struct {
	kind, origin string
	want         wanted
	skipped      []release.CommitInfo
	reason       string
}

// course is one run while it is carried out.
type course struct {
	*core.Ctx // of the person who started it, or of NOVA

	m    *Module
	j    *core.Job // nil when NOVA goes back by itself
	a    *App      // as it was at the beginning
	e    Env
	at   prj.ReleasePlace
	run  *Run
	rel  *Release
	book *book

	fresh   bool // the release was made by this run
	inspect bool // the new version did worse and stays for a look
	halted  bool // the old version was stopped to make room
}

func lockOf(app, env string) string { return "app:" + app + ":" + env }

// begin creates a run and returns at once. There is never more than one for an
// environment (DEP-R3).
func (m *Module) begin(c *core.Ctx, a *App, env string, q asked) (*Run, error) {
	e := a.env(env)
	if e == nil {
		return nil, fault.NotFound()
	}
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if r := m.running(a.ID, env); r != nil && q.kind != kindTrial {
		return nil, busy(r)
	}
	if q.kind == kindTrial && m.trialOf(a.ID) != nil {
		return nil, busy(m.trialOf(a.ID))
	}
	if w := m.watchingRun(a.ID, env); w != nil && q.kind != kindTrial && q.kind != kindAutomatic {
		// Who releases again has decided; the comparison would mix both.
		w.State, w.EndedAt = runDone, core.Now()
		if err := m.saveRun(c, w); err != nil {
			return nil, err
		}
	}
	r := &Run{ID: core.NewID(), App: a.ID, Env: env, EnvLabel: e.Label, Kind: q.kind, Origin: q.origin, State: runWaiting, StartedAt: core.Now(), Reason: q.reason,
		AsksReason: q.reason == "" && (q.kind == kindBack || q.kind == kindRelease && e.Strict && q.origin == "person"), Skipped: q.skipped, Want: q.want,
		Changes: []release.CommitInfo{}, Checks: []release.Checked{}, Steps: m.plannedSteps(a, e, q)}
	if c.Person != nil {
		r.Person, r.PersonID = c.Person.Name, c.Person.ID
	}
	if l := m.place(a.ID, env, live); l != nil && q.kind != kindTrial {
		r.Former = l.Release
	}
	if err := m.saveRun(c, r); err != nil {
		return nil, err
	}
	names := map[string]string{kindRelease: "Release “%s” to %s", kindPromote: "Release “%s” to %s", kindBack: "Take “%s” back in %s", kindAutomatic: "Take “%s” back in %s", kindTrial: "Try building “%s” for %s", kindRestart: "Restart “%s” in %s"}
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: jobKind, Title: fmt.Sprintf(names[q.kind], a.Name, e.Label), Object: core.Object{Kind: "app", ID: a.ID, Name: a.Name, Project: a.Project, Env: env},
		CanStop: true, StopEffect: "The present version keeps running. What was built so far is thrown away.", Params: map[string]string{"run": r.ID}},
		func(j *core.Job) (any, error) { return map[string]string{"run": r.ID}, m.carry(j, r.ID) })
	if err != nil {
		r.State, r.EndedAt, r.Error = runFailed, core.Now(), fault.From(err)
		return nil, errors.Join(err, m.saveRun(c, r))
	}
	// The job may already have changed its own copy.
	m.mu.Lock()
	if x := m.runs[r.ID]; x != nil {
		x.Job = info.ID
	}
	m.mu.Unlock()
	r.Job = info.ID
	c.EmitFor("deployment.started", m.object(a, env), core.Data{"app": a.Name, "env": env, "label": e.Label, "version": q.want.Version.Value, "person": r.Person, "run": r.ID, "kind": q.kind})
	return r, nil
}

func (m *Module) object(a *App, env string) core.Object {
	o := a.object()
	o.Env = env
	return o
}

func (m *Module) trialOf(app string) *Run {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.runs {
		if r.App == app && r.Kind == kindTrial && !r.over() {
			return r.clone()
		}
	}
	return nil
}

func busy(r *Run) error {
	who := r.Person
	if who == "" {
		who = "NOVA"
	}
	f := fault.Spec("DEP-04-E1").With("person", who).With("run", r.ID)
	f.Message = who + " is releasing this application right now."
	return f
}

// plannedSteps shows the whole way from the beginning.
func (m *Module) plannedSteps(a *App, e *Env, q asked) []Step {
	out := []Step{}
	add := func(id, title, kind string) {
		out = append(out, Step{ID: id, Title: title, Kind: kind, State: stepWaiting})
	}
	program := a.Plan.Style != release.Static
	if q.kind == kindRelease || q.kind == kindTrial {
		if a.Plan.Method != release.Image {
			add("fetch", "Fetch the commit", "fetch")
		}
		switch {
		case a.Plan.Method == release.Plain:
		case a.Plan.Style == release.Container || len(a.Plan.Steps) == 0:
			add("build", map[bool]string{true: "Get the image", false: "Build"}[a.Plan.Method == release.Image], "build")
		default:
			for _, s := range a.Plan.Steps {
				add("build-"+s.ID, or(s.Title, s.ID), "build")
			}
		}
		add("store", "Store the release", "store")
	}
	database := q.kind == kindRelease || q.kind == kindPromote
	if database && a.Database != nil && a.Database.When == "before" {
		add("database", or(a.Database.Step.Title, "Change the database"), "database")
	}
	if program {
		add("start", "Start the new version", "start")
		add("check", "Check its health", "check")
		if a.Test != nil && (database || q.kind == kindTrial) {
			add("test", or(a.Test.Title, "Run own tests"), "test")
		}
	}
	if q.kind == kindTrial {
		return out
	}
	add("switch", "Lead visitors over", "switch")
	if program {
		add("finish", "Let the old version finish", "finish")
	}
	if database && a.Database != nil && a.Database.When == "after" {
		add("database", or(a.Database.Step.Title, "Change the database"), "database")
	}
	if database {
		add("watch", "Watch the new version", "watch")
	}
	return out
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// carry carries a run out from its beginning to the switch and what follows.
func (m *Module) carry(j *core.Job, id string) error {
	r, err := m.run(j, id)
	if err != nil {
		return err
	}
	return m.course(j.Ctx, j, r)
}

// course is the whole way of a run. Only its own error decides how it ends.
func (m *Module) course(c *core.Ctx, j *core.Job, r *Run) (err error) {
	x := &course{Ctx: c, m: m, j: j, run: r}
	defer func() {
		if v := recover(); v != nil {
			m.k.Log.Error("a release failed unexpectedly", "run", r.ID, "panic", v)
			err = x.end(errors.New("unexpected failure in a release"))
		}
	}()
	if x.a = m.get(r.App); x.a == nil || x.a.env(r.Env) == nil {
		return x.end(fault.NotFound())
	}
	x.e = *x.a.env(r.Env)
	if x.at, err = m.placeFor(x.a.Project); err != nil {
		return x.end(err)
	}
	if x.book, err = m.openBook(r.ID); err != nil {
		return x.end(err)
	}
	r.State = runRunning
	if err := m.saveRun(c, r); err != nil {
		return x.end(err)
	}
	return x.end(x.steps())
}

func (x *course) steps() error {
	if err := x.result(); err != nil {
		return err
	}
	trial := x.run.Kind == kindTrial
	if !trial {
		if err := x.compare(); err != nil {
			return err
		}
	}
	if x.has("database") && x.a.Database.When == "before" {
		if err := x.database(); err != nil {
			return err
		}
	}
	if err := x.live(); err != nil {
		return err
	}
	if trial {
		return nil
	}
	if err := x.lead(); err != nil {
		return err
	}
	// From here on the new version is the live one. A stop or a slow old
	// version cannot change that any more.
	return x.after()
}

func (x *course) has(step string) bool { return x.run.step(step) != nil }

func (x *course) former() string { return x.run.Former }

func (x *course) unit(rel string) release.UnitIn {
	return release.UnitIn{App: x.a.ID, Release: rel, Env: x.env()}
}

// env is the name under which the program runs. A trial must not meet the
// version that visitors use.
func (x *course) env() string {
	if x.run.Kind == kindTrial {
		return trialEnv
	}
	return x.e.Name
}

const trialEnv = "try"

// ---- steps ---------------------------------------------------------------------------

func (x *course) save() {
	if err := x.m.saveRun(x, x.run); err != nil {
		x.m.k.Log.Error("a release could not be recorded", "run", x.run.ID, "err", err)
	}
}

func (x *course) enter(id string) {
	s := x.run.step(id)
	if s == nil {
		return
	}
	s.State, s.StartedAt = stepRunning, core.Now()
	x.run.Step = id
	x.book.begin(id)
	x.save()
	if x.j != nil {
		x.j.Step(s.Title)
		n := slices.IndexFunc(x.run.Steps, func(q Step) bool { return q.ID == id })
		x.j.Progress(int64(n), int64(len(x.run.Steps)), "steps")
	}
}

func (x *course) leave(id string, err error) {
	s := x.run.step(id)
	if s == nil {
		return
	}
	var cause *Cause
	s.Lines, s.Cut, cause = x.book.end()
	s.State = stepDone
	if err != nil {
		s.State, s.Cause = stepFailed, cause
	}
	if t := core.ParseTime(s.StartedAt); !t.IsZero() {
		s.Ms = time.Since(t).Milliseconds()
	}
	x.save()
}

// step runs fn as a step of the run. Steps that are not planned just run.
func (x *course) step(id string, fn func() error) error {
	if err := x.Err(); err != nil {
		return err
	}
	x.enter(id)
	err := fn()
	x.leave(id, err)
	return err
}

func (x *course) skip(ids ...string) {
	for _, id := range ids {
		if s := x.run.step(id); s != nil {
			s.State = stepSkipped
		}
	}
	x.save()
}

// news takes the messages of a part that builds or runs something once. begin
// maps the names of its steps to those of the run; "" keeps the present one.
func (x *course) news(n release.News, build bool) error {
	switch {
	case n.Begin != "":
		if id := "build-" + n.Begin; build && x.has(id) {
			if x.run.Step != id {
				x.leave(x.run.Step, nil)
				x.enter(id)
			}
		} else {
			x.book.say("▸ %s", n.Begin)
		}
	case len(n.Lines) > 0:
		return x.book.write(n.Lines)
	case len(n.Tools) > 0 && x.rel != nil:
		x.rel.Tools = n.Tools
	}
	return nil
}

// ---- the end -------------------------------------------------------------------------------

func (x *course) end(err error) error {
	m, r := x.m, x.run
	if x.Err() != nil && m.closing() {
		return err // Core is ending; the next start decides about this run.
	}
	c := x.Ctx.With(context.WithoutCancel(x.Ctx))
	if err != nil && r.SwitchedAt == "" && x.a != nil {
		x.undo(c)
	}
	if x.a != nil && r.Kind == kindTrial && x.rel != nil && err == nil {
		_, _ = m.stopUnit(c, x.a, x.at.Account, trialEnv, x.rel.ID, 0)
	}
	stopped := err != nil && r.SwitchedAt == "" && errors.Is(x.Err(), context.Canceled)
	switch {
	case stopped:
		r.State, err = runStopped, fault.New(409, "STOPPED", "This release was stopped.", "The present version keeps running.")
	case err != nil:
		r.State, r.Error = runFailed, failure(err)
		if r.Kind == kindAutomatic && r.SwitchedAt == "" {
			r.Error = fault.Spec("DEP-09-E2").WithDetail(r.Error.Message)
		}
		err = r.Error
	case x.watches():
		r.State = runWatching
	default:
		r.State = runDone
	}
	for i := range r.Steps {
		if s := &r.Steps[i]; s.State == stepWaiting && s.Kind != "watch" || s.State == stepWaiting && r.State != runWatching {
			s.State = stepSkipped
		} else if s.State == stepRunning && r.State != runWatching {
			s.State = map[bool]string{true: stepFailed, false: stepDone}[err != nil]
		}
	}
	if r.State != runWatching {
		r.EndedAt = core.Now()
	}
	x.save()
	m.closeBook(r.ID)
	if x.a != nil {
		x.announce(c, err, stopped)
		if err == nil && r.Kind != kindTrial {
			m.k.Go(func(ctx context.Context) { m.cleanUp(m.k.System(ctx, "releases.clean", "DEP-22"), x.a.ID) })
		}
		m.k.Go(func(ctx context.Context) {
			if err == nil && len(r.Want.Next) > 0 {
				m.follow(ctx, r)
			}
			m.askSoon(r.App, r.Env) // what was pushed meanwhile
		})
	}
	return err
}

func (x *course) watches() bool {
	return x.has("watch") && x.run.SwitchedAt != "" && x.e.Watch.Minutes > 0
}

// failure keeps errors for people as they are and hides all others.
func failure(err error) *fault.Fault {
	if errors.Is(err, context.DeadlineExceeded) {
		return fault.New(504, "TOO-SLOW", "A part of this release took too long.", "Look at the step at which it stood still.")
	}
	return fault.From(err)
}

// undo puts everything back as it was before the run: the old version is live,
// the new one is not left behind.
func (x *course) undo(c *core.Ctx) {
	m := x.m
	m.lead(x.a.ID, x.e.Name, nil)
	if x.rel != nil && x.run.Kind != kindRestart {
		keep := false
		if p := m.placed(x.a.ID, x.e.Name, x.rel.ID); p != nil && p.State != checking {
			keep = true // it was standby before and stays it
		}
		if !keep && !x.inspect { // otherwise it is stopped after a while, see lookAfter
			_, _ = m.stopUnit(c, x.a, x.at.Account, x.env(), x.rel.ID, 0)
			_ = m.unplace(c, x.a.ID, x.e.Name, x.rel.ID)
		}
		if x.fresh {
			x.rel.State = rejected
			if x.run.Kind == kindTrial && x.rel.Digest+x.rel.Image != "" {
				x.rel.State = stored
			}
			if err := m.saveRelease(c, x.rel); err != nil {
				m.k.Log.Error("a release could not be recorded", "err", err)
			}
		}
	}
	if x.halted {
		if p := m.place(x.a.ID, x.e.Name, live); p != nil {
			if err := m.wake(c, x.a, *p); err != nil {
				m.k.Log.Error("the former version did not start again", "app", x.a.Name, "err", err)
			}
		}
		if err := m.relead(c, x.a.ID, x.e.Name); err != nil {
			m.k.Log.Error("visitors could not be led back", "app", x.a.Name, "err", err)
		}
	}
}

func (x *course) announce(c *core.Ctx, err error, stopped bool) {
	m, r, o := x.m, x.run, x.m.object(x.a, x.e.Name)
	alerts, ok := m.alerts()
	if r.Kind != kindTrial && r.Commit() != "" {
		state, text := "success", "Released to "+x.e.Label
		if err != nil {
			state, text = "failure", "Not released to "+x.e.Label
		}
		m.k.Go(func(ctx context.Context) { m.report(ctx, r, state, text) })
	}
	if stopped || r.Kind == kindTrial {
		return
	}
	if err != nil {
		if ok && x.e.Strict {
			alerts.Raise(alertRule, o, 0, r.Error.Message)
		}
		return
	}
	if ok && r.Kind == kindAutomatic && x.e.Strict {
		alerts.Raise(alertRule, o, 0, "Taken back by NOVA: "+r.Reason)
	} else if ok {
		alerts.Clear(alertRule, o)
	}
}

// Commit is what the run releases, or "".
func (r *Run) Commit() string { return r.Want.Commit }

// ---- places: which release is where -----------------------------------------------------------

func (m *Module) placed(app, env, rel string) *Place {
	for _, p := range m.placesOf(app, env) {
		if p.Release == rel {
			return &p
		}
	}
	return nil
}

func (m *Module) putPlace(ctx context.Context, p Place) error {
	return m.change(ctx, func(tx *sql.Tx) error { return insertPlace(tx, p) })
}

func insertPlace(tx *sql.Tx, p Place) error {
	b, err := json.Marshal(p.Settings)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO dep_places VALUES (?,?,?,?,?,?,?) ON CONFLICT (app, env, release) DO UPDATE SET state=excluded.state, port=excluded.port, settings=excluded.settings, since=excluded.since`,
		p.App, p.Env, p.Release, p.State, p.Port, string(b), p.Since)
	return err
}

func (m *Module) unplace(ctx context.Context, app, env, rel string) error {
	m.mu.Lock()
	delete(m.states, stateKey(app, env, rel))
	m.mu.Unlock()
	return m.change(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM dep_places WHERE app=? AND env=? AND release=? AND state<>'live'`, app, env, rel)
		return err
	})
}

// lead changes in memory where visitors go; nil leaves it to the records.
func (m *Module) lead(app, env string, s *dom.Served) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s == nil {
		delete(m.over, placeKey(app, env))
	} else {
		m.over[placeKey(app, env)] = *s
	}
}

// relead brings the entrance to what counts now: the records, or what lead
// has set above them.
func (m *Module) relead(c *core.Ctx, app, env string) error {
	d, ok := m.entrance()
	if !ok || len(d.AddressesOf(app, env)) == 0 {
		return nil // an application without an address needs nobody to lead
	}
	// One source for both, so that a notice of a person outlives a release.
	s, ok := m.ServedBy(app, env)
	if !ok {
		return nil
	}
	return d.Lead(c, app, env, s)
}

// ---- after a restart of Core ------------------------------------------------------------------

func (m *Module) closing() bool { return m.life != nil && m.life.Err() != nil }

// resumed waits for a run that this module continues or closes by itself, so
// that the job in the list ends as the run did.
func (m *Module) resumed(j *core.Job) (any, error) {
	var p struct{ Run string }
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return nil, err
	}
	for {
		r, err := m.run(j, p.Run)
		if err != nil {
			return nil, err
		}
		if r.over() || r.State == runWatching {
			if r.Error != nil {
				return map[string]string{"run": r.ID}, r.Error
			}
			return map[string]string{"run": r.ID}, nil
		}
		select {
		case <-j.Done():
			return nil, j.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// recover decides about a run that a restart has cut off. The records say on
// which side of the switch it was; nothing is guessed.
func (m *Module) recover(ctx context.Context, r *Run) {
	c := m.k.System(ctx, "releases.recover", "DEP-04")
	a := m.get(r.App)
	if a == nil || a.env(r.Env) == nil {
		r.State, r.EndedAt = runFailed, core.Now()
		_ = m.saveRun(ctx, r)
		return
	}
	x := &course{Ctx: c, m: m, a: a, e: *a.env(r.Env), run: r}
	x.at, _ = m.placeFor(a.Project)
	if r.Release != "" {
		x.rel, _ = m.release(ctx, r.Release)
	}
	var err error
	if x.book, err = m.openBook(r.ID); err != nil {
		m.k.Log.Error("the log of a release cannot be opened", "err", err)
		x.book = &book{dir: m.logDir(r.ID), pos: map[string]int{}, news: make(chan struct{})}
	}
	if p := m.place(r.App, r.Env, live); p != nil && p.Release == r.Release && r.Kind != kindRestart && r.SwitchedAt != "" && x.rel != nil {
		_ = x.end(x.after())
		return
	}
	x.fresh = r.Kind == kindRelease || r.Kind == kindTrial
	if x.fresh && x.rel != nil && x.rel.Worked {
		x.fresh = false // it was only used again
	}
	// Whatever the old version was stopped for, it is wanted now.
	x.halted = r.Kind != kindTrial
	if t := a.env(r.Env).Trigger; t != nil && r.Origin != "person" && t.Last == r.Commit() {
		_, _ = m.editEnv(ctx, a.ID, r.Env, func(e *Env) error { e.Trigger.Last = again; return nil })
	}
	_ = x.end(fault.New(409, "DEP-INTERRUPTED", "NOVA was restarted while this release was being prepared.", "The former version is live. Start the release again."))
}
