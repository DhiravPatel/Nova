package dep

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// eye remembers what was seen of one live release: failed checks while it is
// watched, and attempts to start it again.
type eye struct {
	busy   bool
	fails  int
	tries  int
	next   time.Time // of the next attempt
	steady time.Time
}

func (m *Module) eyeOf(p Place) *eye {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := stateKey(p.App, p.Env, p.Release)
	if m.eyes[k] == nil {
		m.eyes[k] = &eye{}
	}
	return m.eyes[k]
}

// ---- states of all releases ---------------------------------------------------------------

// watchStates holds a stream to the worker of each account that has releases
// with a program of their own.
func (m *Module) watchStates(ctx context.Context) {
	held := map[string]context.CancelFunc{}
	news, end := m.subscribe()
	defer end()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		want := map[string]bool{}
		for _, a := range m.list(func(a *App) bool { return a.Plan.Style == release.Folder }) {
			if slices.ContainsFunc(a.Envs, func(e Env) bool { return len(m.placesOf(a.ID, e.Name)) > 0 }) {
				if p, err := m.placeFor(a.Project); err == nil {
					want[p.Account] = true
				}
			}
		}
		for account := range want {
			if held[account] == nil {
				c, stop := context.WithCancel(ctx)
				held[account] = stop
				m.k.Go(func(context.Context) { m.watchAccount(c, account) })
			}
		}
		for account, stop := range held {
			if !want[account] {
				stop()
				delete(held, account)
			}
		}
		select {
		case <-ctx.Done():
			for _, stop := range held {
				stop()
			}
			return
		case <-news:
		case <-t.C:
		}
	}
}

func (m *Module) watchAccount(ctx context.Context, account string) {
	for wait := time.Second; ctx.Err() == nil; wait = min(2*wait, time.Minute) {
		c := m.k.System(ctx, "releases.states", "DEP-07")
		call, err := core.Open(c, c.WorkerOf(account), release.OpWatch, struct{}{})
		if err == nil {
			for {
				var f rpc.Frame
				if f, err = call.Recv(); err != nil {
					break
				}
				var l []release.State
				if f.Message != nil && json.Unmarshal(f.Message, &l) == nil {
					wait = time.Second
					m.snapshot(release.Folder, account, l)
				}
			}
			call.Close()
		}
		if ctx.Err() == nil {
			m.k.Log.Info("the states of releases stopped coming", "account", account, "err", err)
		}
		// While the worker is away nothing is known, and nothing is done.
		m.mu.Lock()
		delete(m.known, account)
		m.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

const engine = "\x00engine"

// snapshot takes all states of an account, or of the engine.
func (m *Module) snapshot(style, account string, l []release.State) {
	seen := map[string]bool{}
	for _, s := range l {
		seen[stateKey(s.App, s.Env, s.Release)] = true
		m.setState(s)
	}
	m.mu.Lock()
	gone := false
	for k, s := range m.states {
		a := m.apps[s.App]
		if !seen[k] && a != nil && a.Plan.Style == style && (style == release.Container || a.Account == account) {
			delete(m.states, k)
			gone = true
		}
	}
	m.known[account] = true
	m.mu.Unlock()
	if gone {
		m.tell()
	}
}

func (m *Module) pollEngine(ctx context.Context) {
	if len(m.list(func(a *App) bool {
		return a.Plan.Style == release.Container && slices.ContainsFunc(a.Envs, func(e Env) bool { return len(m.placesOf(a.ID, e.Name)) > 0 })
	})) == 0 {
		return
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	l, err := m.statesOf(m.k.System(ctx, "releases.states", "DEP-07"), release.Container, "", "")
	if err != nil {
		m.mu.Lock()
		delete(m.known, engine)
		m.mu.Unlock()
		return
	}
	m.snapshot(release.Container, engine, l)
}

// ---- looking after what is live ----------------------------------------------------------------

func (m *Module) lookAfter(ctx context.Context) {
	m.pollEngine(ctx)
	now := m.now()
	for _, a := range m.list(nil) {
		for _, e := range a.Envs {
			if e.Notice != nil && !e.Notice.Asked && e.Notice.Until != "" && now.After(core.ParseTime(e.Notice.Until)) {
				m.noticeOver(ctx, a, e)
			}
			if m.running(a.ID, e.Name) != nil {
				continue // the run decides now
			}
			for _, p := range m.placesOf(a.ID, e.Name) {
				old := now.Sub(core.ParseTime(p.Since)) > m.standby
				switch {
				case p.State != live && old:
					m.apart(ctx, p, func(ctx context.Context) { m.retire(ctx, a, e, p) })
				case p.State == live && e.Stopped == "" && e.Gone == "" && a.Plan.Style != release.Static:
					m.keepAlive(ctx, a, p)
				}
			}
		}
	}
	m.mu.RLock()
	var watching []*Run
	for _, r := range m.runs {
		if r.State == runWatching {
			watching = append(watching, r.clone())
		}
	}
	m.mu.RUnlock()
	for _, r := range watching {
		m.apart(ctx, Place{App: r.App, Env: r.Env, Release: r.Release}, func(ctx context.Context) { m.examine(ctx, r) })
	}
}

// apart runs slow work about one release beside everything else, but never
// twice at the same time.
func (m *Module) apart(_ context.Context, p Place, fn func(context.Context)) {
	y := m.eyeOf(p)
	m.mu.Lock()
	taken := y.busy
	y.busy = true
	m.mu.Unlock()
	if taken {
		return
	}
	m.k.Go(func(ctx context.Context) {
		defer func() { m.mu.Lock(); y.busy = false; m.mu.Unlock() }()
		ctx, stop := context.WithTimeout(ctx, 6*time.Minute)
		defer stop()
		fn(ctx)
	})
}

// hold keeps the watcher away from a release while somebody else stops it. It
// waits for a start that has begun, so that the stop comes after it.
func (m *Module) hold(ctx context.Context, p Place) (free func(), err error) {
	y := m.eyeOf(p)
	for {
		m.mu.Lock()
		taken := y.busy
		y.busy = true
		m.mu.Unlock()
		if !taken {
			return func() { m.mu.Lock(); y.busy = false; m.mu.Unlock() }, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// wanted tells from the present records whether a release has to run and no run
// decides about it now. What the watcher saw before may be over by now.
func (m *Module) wanted(p Place) bool {
	q := m.placed(p.App, p.Env, p.Release)
	if q == nil || q.State != live || m.running(p.App, p.Env) != nil {
		return false
	}
	l := m.list(func(a *App) bool { return a.ID == p.App })
	if len(l) == 0 {
		return false
	}
	e := l[0].env(p.Env)
	return e != nil && e.Gone == "" && e.Stopped == ""
}

// retire ends a former version that has waited long enough.
func (m *Module) retire(ctx context.Context, a *App, e Env, p Place) {
	c := m.k.System(ctx, "releases.retire", "DEP-07")
	at, err := m.placeFor(a.Project)
	if err != nil {
		return
	}
	if _, err := m.stopUnit(c, a, at.Account, e.Name, p.Release, time.Duration(e.Finish)*time.Second); err != nil {
		return // the next look tries again
	}
	if err := m.unplace(ctx, a.ID, e.Name, p.Release); err != nil {
		m.k.Log.Error("a former release was not put away", "app", a.Name, "err", err)
	}
}

// keepAlive starts a live release again that does not run, for example after
// the machine was restarted.
func (m *Module) keepAlive(ctx context.Context, a *App, p Place) {
	at, err := m.placeFor(a.Project)
	if err != nil {
		return
	}
	who := at.Account
	if a.Plan.Style == release.Container {
		who = engine
	}
	y := m.eyeOf(p)
	now := m.now()
	m.mu.Lock()
	s, ok := m.states[stateKey(p.App, p.Env, p.Release)]
	runs := ok && s.Running()
	if runs && y.tries > 0 && now.Sub(y.steady) > 10*time.Minute {
		y.tries = 0
	}
	due := m.known[who] && !runs && !y.busy && !now.Before(y.next)
	if due {
		y.tries++
		y.next, y.steady = now.Add(min(10*time.Minute, time.Duration(1<<min(y.tries, 8))*5*time.Second)), now
	}
	m.mu.Unlock()
	if !due {
		return
	}
	m.apart(ctx, p, func(ctx context.Context) {
		if !m.wanted(p) {
			return
		}
		if err := m.wake(m.k.System(ctx, "releases.keep-alive", "DEP-07"), a, p); err != nil {
			m.k.Log.Error("a live release did not start", "app", a.Name, "env", p.Env, "err", err)
		}
	})
}

// wake starts a release of the records with the settings of its last start, on
// its own port, so that nothing changes for the entrance.
func (m *Module) wake(c *core.Ctx, a *App, p Place) error {
	r, err := m.release(c, p.Release)
	if err != nil || r.Plan.Style == release.Static {
		return err
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return err
	}
	ps, err := m.projects()
	if err != nil {
		return err
	}
	e := a.env(p.Env)
	if e == nil {
		return fault.NotFound()
	}
	h, _, gone, err := ps.Hand(c, a.Project, e.Values, a.programs(), &p.Settings)
	if err == nil && len(gone) > 0 {
		// Running with today's value is better than not running at all.
		h, _, _, err = ps.Hand(c, a.Project, e.Values, a.programs(), nil)
	}
	if err != nil {
		return err
	}
	s, err := m.launch(c, a, at, p.Env, r, p.Port, h)
	if err == nil {
		m.setState(s)
	}
	return err
}

// ---- watching a new release (DEP-09) ----------------------------------------------------------------

func signsOf(n dom.Numbers) Signs {
	s := Signs{Requests: int(n.Requests), SlowMs: float64(n.SlowMs)}
	if n.Requests > 0 {
		s.Errors = 100 * float64(n.Errors) / float64(n.Requests)
	}
	return s
}

// few visitors make a single error look dramatic.
const enough = 50

func worse(before, now Signs) bool {
	return now.Requests >= enough && now.Errors >= max(2*before.Errors, before.Errors+1)
}

func slower(before, now Signs) bool {
	return now.Requests >= enough && before.Requests >= enough && now.SlowMs > 2*before.SlowMs && now.SlowMs > before.SlowMs+200
}

func (x *course) signsBefore() {
	d, ok := x.m.entrance()
	if !ok || !x.has("watch") {
		return
	}
	now := x.m.now()
	n, err := d.Numbers(x, x.a.ID, x.e.Name, 0, now.Add(-time.Hour), now)
	if err != nil {
		return
	}
	s := signsOf(n)
	if x.run.Before != nil {
		s.CheckMs = x.run.Before.CheckMs
	}
	x.run.Before = &s
}

func (m *Module) examine(ctx context.Context, r *Run) {
	c := m.k.System(ctx, "releases.watch", "DEP-09")
	a := m.get(r.App)
	p := m.place(r.App, r.Env, live)
	if a == nil || a.env(r.Env) == nil || p == nil || p.Release != r.Release {
		m.watched(ctx, r, runDone, nil)
		return
	}
	e := a.env(r.Env)
	if e.Stopped != "" || m.running(r.App, r.Env) != nil {
		return
	}
	sign, evidence := m.sign(c, a, *e, *p, r)
	switch {
	case sign != "":
		m.takeBack(c, a, *e, r, sign, evidence)
	case m.now().After(core.ParseTime(r.WatchUntil)):
		m.watched(ctx, r, runDone, nil)
	default:
		if r.After != nil {
			_ = m.saveRun(ctx, r)
		}
	}
}

// sign returns the first of the chosen signs that crossed its limit.
func (m *Module) sign(c *core.Ctx, a *App, e Env, p Place, r *Run) (sign, evidence string) {
	since := core.ParseTime(r.SwitchedAt)
	if a.Plan.Style != release.Static {
		if s, ok := m.stateOf(a.ID, e.Name, p.Release); ok && contains(e.Watch.Signs, "restarts") && s.Restarts >= 2 {
			return "restarts", fmt.Sprintf("The program ended and was started again %d times.", s.Restarts)
		}
		if contains(e.Watch.Signs, "checks") && (a.Paused == nil || !a.Paused.On) {
			if why, bad := m.lookOnce(c, a, e, p); bad {
				return "checks", "The health check failed three times in a row: " + why + "."
			}
		}
	}
	d, ok := m.entrance()
	if !ok || !contains(e.Watch.Signs, "errors") && !contains(e.Watch.Signs, "slow") {
		return "", ""
	}
	n, err := d.Numbers(c, a.ID, e.Name, 0, since, m.now())
	if err != nil {
		return "", ""
	}
	after, before := signsOf(n), Signs{}
	if r.Before != nil {
		before = *r.Before
	}
	if r.After != nil {
		after.CheckMs = r.After.CheckMs
	}
	r.After = &after
	switch {
	case contains(e.Watch.Signs, "errors") && worse(before, after):
		return "errors", fmt.Sprintf("Errors rose from %.1f to %.1f percent.", before.Errors, after.Errors)
	case contains(e.Watch.Signs, "slow") && slower(before, after):
		return "slow", fmt.Sprintf("Answers became slower, from %.0f to %.0f ms.", before.SlowMs, after.SlowMs)
	}
	return "", ""
}

func (m *Module) lookOnce(c *core.Ctx, a *App, e Env, p Place) (why string, bad bool) {
	rel, err := m.release(c, p.Release)
	if err != nil {
		return "", false
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return "", false
	}
	checks := a.Checks
	if len(checks) == 0 {
		checks = []release.Check{{Kind: "port", Seconds: 5}}
	}
	y := m.eyeOf(p)
	ps, err := m.projects()
	if err != nil {
		return "", false
	}
	h, _, gone, err := ps.Hand(c, a.Project, e.Values, a.programs(), &p.Settings)
	if err != nil || len(gone) > 0 {
		return "", false
	}
	l, err := m.check(c, a, at, e.Name, rel, p.Port, checks, h)
	if err != nil {
		return "", false // the server's own trouble says nothing about the release
	}
	i := slices.IndexFunc(l, func(k release.Checked) bool { return !k.OK })
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 {
		y.fails = 0
		return "", false
	}
	y.fails++
	return said(l[i]), y.fails >= 3
}

// watched ends the time of watching.
func (m *Module) watched(ctx context.Context, r *Run, state string, f *fault.Fault) {
	if s := r.step("watch"); s != nil {
		s.State = stepDone
		if state == runReversed || f != nil {
			s.State = stepFailed
		}
		if t := core.ParseTime(s.StartedAt); !t.IsZero() {
			s.Ms = time.Since(t).Milliseconds()
		}
	}
	r.State, r.EndedAt = state, core.Now()
	if f != nil {
		r.Error = f
	}
	if err := m.saveRun(ctx, r); err != nil {
		m.k.Log.Error("a release could not be recorded", "err", err)
	}
	m.mu.Lock()
	delete(m.eyes, stateKey(r.App, r.Env, r.Release))
	m.mu.Unlock()
}

// takeBack goes back by itself, or calls a person if that is not safe or not
// wanted.
func (m *Module) takeBack(c *core.Ctx, a *App, e Env, r *Run, sign, evidence string) {
	o := m.object(a, e.Name)
	call := func(f *fault.Fault, text string) {
		m.watched(c, r, runDone, f)
		if x, ok := m.alerts(); ok {
			x.Raise(alertRule, o, 0, text)
		}
		_ = m.k.Audit.System(c, "releases.watch", "DEP-09", o, core.Data{"sign": sign, "evidence": evidence, "decision": "told", "run": r.ID})
	}
	r.Reason = evidence
	if e.Watch.Then != "back" {
		r.Warnings = append(r.Warnings, "worse")
		call(nil, evidence+" Nothing was changed, as you chose.")
		return
	}
	var old *Release
	if r.Former != "" {
		old, _ = m.release(c, r.Former)
	}
	switch {
	case old == nil || old.State != stored || r.Former == r.Release:
		call(fault.New(409, "DEP-NOTHING-BEFORE", evidence+" There is no former release to go back to.", "Look at the log and release a repaired version."), evidence+" There is no former release.")
		return
	case slices.ContainsFunc(r.Changed, func(q release.Change) bool { return len(q.Dangers) > 0 || q.Unread }):
		call(fault.Spec("DEP-09-E1").With("steps", r.Changed).With("copy", r.Copy).WithDetail(evidence), evidence+" Going back is not safe, because the database was changed.")
		return
	}
	m.watched(c, r, runReversed, nil)
	if _, err := m.begin(c, a, e.Name, asked{kind: kindAutomatic, origin: "watch", reason: evidence, want: wanted{Version: Version{"release", old.ID}, Commit: old.Commit}}); err != nil {
		call(fault.From(err), evidence+" Going back could not begin.")
		return
	}
	_ = m.k.Audit.System(c, "releases.watch", "DEP-09", o, core.Data{"sign": sign, "evidence": evidence, "decision": "back", "run": r.ID, "to": old.ID})
}

// noticeOver asks the person when the time of a notice is over. The page stays
// (DEP-20).
func (m *Module) noticeOver(ctx context.Context, a *App, e Env) {
	who := e.Notice.By
	if _, err := m.editEnv(ctx, a.ID, e.Name, func(e *Env) error {
		if e.Notice != nil {
			e.Notice.Asked = true
		}
		return nil
	}); err != nil {
		return
	}
	if who != "" {
		m.k.EmitTo(who, "app.maintenance", m.object(a, e.Name), core.Data{"app": a.Name, "env": e.Name, "label": e.Label, "on": true, "over": true, "until": e.Notice.Until})
	}
}
