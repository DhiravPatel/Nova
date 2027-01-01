package ctr

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/rpc"
)

// States as people see them (life cycle "Container" of the specification).
const (
	Created   = "created"
	Starting  = "starting"
	Healthy   = "healthy"
	Running   = "running" // no health check, so its health is unknown
	Unhealthy = "unhealthy"
	Paused    = "paused"
	Stopped   = "stopped"
	Crashed   = "crashed"
	Looping   = "looping"
	Removed   = "removed" // only in the history
)

const (
	loopCrashes = 3
	loopTime    = 10 * time.Minute
	together    = 80 * time.Millisecond // events of one change come in a bunch
	linger      = 30 * time.Second      // the engine is followed so long after the last watcher
	quiet       = time.Minute           // between looks while nobody watches
	quietSmall  = 5 * time.Minute       // on machines with little memory
	useEvery    = 3 * time.Second
)

// Row is a container with what NOVA knows about it.
type Row struct {
	api.Container
	State string `json:"state"`
	// Reason of the last end: asked, forced (did not end in time), finished,
	// error, memory, signal, not-started. Empty while it runs.
	Reason string `json:"reason,omitempty"`
	// Crashes within the last ten minutes.
	Crashes int `json:"crashes,omitempty"`
	// Allowed: an administrator made an exception for exactly these findings.
	Allowed bool `json:"allowed,omitempty"`
	// Application is the name that people gave to what this container runs, if
	// it belongs to a release. Its own name has only identities.
	Application string `json:"application,omitempty"`
	// Adopted: somebody brought it into NOVA (INS-13). It gives no rights.
	Adopted *Adopted `json:"adopted,omitempty"`

	// Kept: it was replaced and waits for the way back, or belongs to a shell.
	Kept bool `json:"kept,omitempty"`

	crashed []time.Time
	rev     int64
	own     string // project for which NOVA made it
}

// Adopted names the project in which an adopted container was placed, if there
// is one and the person may see it.
type Adopted struct {
	Project string `json:"project,omitempty"`
	Name    string `json:"name,omitempty"`
}

type finder interface {
	Placed(kind, location string) (core.Object, bool)
	OnChange(fn func())
}

// adopted marks the rows that one person gets.
func (m *Module) adopted(c *core.Ctx, l []Row) {
	f, ok := core.Use[finder](m.k, "ins.found")
	if !ok {
		return
	}
	for i := range l {
		r := &l[i]
		place := r.Engine + "/" + r.Name
		if r.Project != "" {
			place = r.Engine + "/stack/" + r.Project
		}
		o, is := f.Placed("containers", place)
		if !is {
			continue
		}
		r.Adopted = &Adopted{}
		if o.ID != "" && c.Sees(o) {
			r.Adopted = &Adopted{o.ID, o.Name}
		}
	}
}

// remark sends all rows again after something was adopted or released.
func (m *Module) remark() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		e.rev++
		for _, r := range e.rows {
			r.rev = e.rev
		}
	}
	m.tell()
}

// full tells whether the container has full control of the server.
func (r *Row) full() bool {
	return slices.ContainsFunc(r.Findings, func(f guard.Finding) bool { return f.Critical })
}

// object is the container as events and alerts name it.
func (m *Module) object(r *Row) core.Object {
	return core.Object{Kind: "container", ID: r.ID, Name: r.Name, Project: m.place(r).Project}
}

func (r *Row) ref() api.Ref { return api.Ref{Engine: r.Engine, ID: r.ID, Name: r.Name} }

// plan is a stop that somebody wanted.
type plan struct {
	at time.Time
	by string
}

type engine struct {
	kind, use string
	stop      context.CancelFunc
	again     chan struct{}
	rows      map[string]*Row
	loaded    bool
	fault     *fault.Fault
	answered  time.Time
	rev       int64
}

func (m *Module) follow(kind, use string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.engines[kind]; e != nil {
		e.use = use
		e.rev++
		m.tell()
		return
	}
	e := &engine{kind: kind, use: use, again: make(chan struct{}, 1), rows: map[string]*Row{}, rev: 1}
	m.engines[kind] = e
	ctx, stop := context.WithCancel(context.Background())
	e.stop = stop
	m.k.Go(func(root context.Context) {
		defer context.AfterFunc(root, stop)()
		m.run(ctx, e)
	})
	m.tell()
}

func (m *Module) forget(kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.engines[kind]; e != nil {
		e.stop()
		delete(m.engines, kind)
		m.tell()
	}
}

// run keeps the list of one engine. While somebody watches, one connection
// brings the engine's events, however many browsers there are. Otherwise a
// look now and then is enough for alerts.
func (m *Module) run(ctx context.Context, e *engine) {
	for ctx.Err() == nil {
		watched := m.watched()
		var err error
		if watched {
			err = m.stream(ctx, e)
		} else {
			err = m.readAll(ctx, e)
		}
		if ctx.Err() != nil {
			return
		}
		wait := time.Duration(0)
		if err != nil {
			m.failed(e, err)
			wait = time.Second // back within two seconds
		}
		if !m.watched() {
			if wait = quiet; m.server().LowMemory {
				wait = quietSmall
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-e.again:
			if err != nil { // no hurry against an engine that is down
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
			}
		}
		t.Stop()
	}
}

func (m *Module) stream(ctx context.Context, e *engine) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := m.system(ctx)
	call, err := core.Open(c, c.Broker(), api.OpEvents, api.EventsIn{Engine: e.kind})
	if err != nil {
		return err
	}
	defer call.Close()
	next := func() (x api.Event, err error) {
		f, err := call.Recv()
		if err == nil {
			err = json.Unmarshal(f.Message, &x)
		}
		return x, err
	}
	if _, err := next(); err != nil {
		return err
	}
	// Events are listened to already, so nothing is missed in between.
	if err := m.readAll(ctx, e); err != nil {
		return err
	}
	events, broken := make(chan api.Event, 64), make(chan error, 1)
	go func() {
		for {
			x, err := next()
			if err != nil {
				broken <- err
				return
			}
			select {
			case events <- x:
			case <-ctx.Done():
				return
			}
		}
	}()
	changed := map[string]bool{}
	var due <-chan time.Time
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-broken:
			return err
		case <-e.again:
			if err := m.readAll(ctx, e); err != nil {
				return err
			}
		case <-tick.C:
			if !m.watched() {
				return nil
			}
			m.calm(e)
			m.care(e)
		case x := <-events:
			if x.Action == "stop" {
				m.planned(x.ID, "")
			}
			changed[x.ID] = true
			if due == nil {
				due = time.After(together)
			}
		case <-due:
			due = nil
			ids := slices.Collect(maps.Keys(changed))
			clear(changed)
			if err := m.read(ctx, e, ids); err != nil {
				return err
			}
		}
	}
}

func (m *Module) readAll(ctx context.Context, e *engine) error { return m.read(ctx, e, nil) }

// read asks for all containers, or for some that have changed.
func (m *Module) read(ctx context.Context, e *engine, ids []string) error {
	c := m.system(ctx)
	out, err := core.Call[api.ListOut](c, c.Broker(), api.OpList, api.ListIn{Engine: e.kind, IDs: ids, Rules: m.facts(ctx)})
	if err != nil {
		return err
	}
	m.explain(c, e, out.Containers)
	m.apply(e, out.Containers, ids)
	return nil
}

// explain asks the engine for its last stop events when a container was ended
// by force and nobody knows why: "docker stop" that needed force is no crash.
func (m *Module) explain(c *core.Ctx, e *engine, l []api.Container) {
	since := int64(0)
	m.mu.Lock()
	for _, x := range l {
		old := e.rows[x.ID]
		if x.Status != "exited" || x.ExitCode != 137 || x.OOM || old != nil && old.FinishedAt == x.FinishedAt || !m.plans[x.ID].at.Before(core.ParseTime(x.StartedAt)) {
			continue
		}
		if at := core.ParseTime(x.FinishedAt).Add(-time.Second).UnixNano(); since == 0 || at < since {
			since = at
		}
	}
	m.mu.Unlock()
	if since <= 0 {
		return
	}
	call, err := core.Open(c, c.Broker(), api.OpEvents, api.EventsIn{Engine: e.kind, Since: since})
	if err != nil {
		return
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		var x api.Event
		if err != nil || json.Unmarshal(f.Message, &x) != nil {
			return
		}
		m.mu.Lock()
		if at := time.Unix(0, x.At); x.Action == "stop" && m.plans[x.ID].at.Before(at) {
			m.plans[x.ID] = plan{at: at}
		}
		m.mu.Unlock()
	}
}

type change struct {
	row    Row
	before string
	by     string
	quiet  bool // seen for the first time
}

func (m *Module) apply(e *engine, l []api.Container, ids []string) {
	now := time.Now()
	var changes []change
	names := make([]string, len(l)) // asked before the lock: another module answers
	for i := range l {
		names[i] = m.application(l[i].Release)
	}
	projects := m.projectNames()
	m.mu.Lock()
	first := !e.loaded
	if first {
		m.recall()
	}
	seen := map[string]bool{}
	for i, x := range l {
		seen[x.ID] = true
		old := e.rows[x.ID]
		r := &Row{Container: x, Application: names[i], Kept: strings.Contains(x.Name, api.KeptEnd), own: m.own[x.ID]}
		if r.own != "" && r.Project == "" {
			r.Project = projects[r.own]
		}
		if old != nil {
			r.crashed = old.crashed
		}
		p, planned := m.plans[x.ID]
		planned = planned && x.StartedAt != "" && !p.at.Before(core.ParseTime(x.StartedAt))
		r.judge(old, planned, now)
		r.Allowed = m.rules.allows(x.ID, x.Mark)
		if old != nil && same(old, r) {
			continue
		}
		e.rev++
		r.rev = e.rev
		e.rows[x.ID] = r
		if before := stateBefore(old); before != r.State {
			ch := change{row: *r, before: before, quiet: first}
			if p.at.After(now.Add(-15 * time.Minute)) {
				ch.by = p.by
			}
			changes = append(changes, ch)
		}
	}
	for id, r := range e.rows {
		if !seen[id] && (ids == nil || slices.Contains(ids, id)) {
			delete(e.rows, id)
			delete(m.plans, id)
			gone := *r
			gone.State, gone.Reason = Removed, ""
			changes = append(changes, change{row: gone, before: r.State})
		}
	}
	if first || e.fault != nil {
		e.rev++
	}
	e.loaded, e.fault, e.answered = true, nil, now
	m.mu.Unlock()
	for _, c := range changes {
		m.announce(c)
	}
	m.mu.Lock()
	m.tell()
	m.mu.Unlock()
}

func stateBefore(r *Row) string {
	if r == nil {
		return ""
	}
	return r.State
}

func same(a, b *Row) bool {
	x, y := *a, *b
	x.crashed, y.crashed, x.rev, y.rev = nil, nil, 0, 0
	p, _ := json.Marshal(x)
	q, _ := json.Marshal(y)
	return string(p) == string(q)
}

// judge puts the engine's words into states with a reason.
func (r *Row) judge(old *Row, planned bool, now time.Time) {
	state, reason := "", ""
	switch r.Status {
	case "created":
		state = Created
		if r.Error != "" {
			state, reason = Crashed, "not-started"
		}
	case "paused":
		state = Paused
	case "running":
		switch r.Health {
		case "starting":
			state = Starting
		case "healthy":
			state = Healthy
		case "unhealthy":
			state = Unhealthy
		default:
			state = Running
		}
	default: // exited, dead, restarting, removing
		state = Stopped
		switch {
		case r.OOM:
			state, reason = Crashed, "memory"
		case planned && r.ExitCode == 137:
			reason = "forced"
		case planned:
			reason = "asked"
		case r.ExitCode == 0 && r.Status != "restarting":
			reason = "finished"
		case r.ExitCode == 143:
			reason = "asked"
		case r.Error != "":
			state, reason = Crashed, "not-started"
		case r.ExitCode == 137:
			state, reason = Crashed, "signal"
		default:
			state, reason = Crashed, "error"
		}
	}
	// A crash is counted when it is seen, or when the engine counted it.
	n := 0
	if old != nil {
		n = max(0, r.Restarts-old.Restarts)
		if n == 0 && state == Crashed && r.FinishedAt != old.FinishedAt {
			n = 1
		}
	}
	for range min(n, loopCrashes) {
		r.crashed = append(r.crashed, now)
	}
	r.crashed = slices.DeleteFunc(slices.Clone(r.crashed), func(t time.Time) bool { return now.Sub(t) > loopTime })
	if state == Stopped || state == Paused {
		r.crashed = nil
	}
	r.Crashes = len(r.crashed)
	if r.Crashes >= loopCrashes || r.Status == "restarting" && r.Restarts >= loopCrashes {
		state = Looping
	}
	r.State, r.Reason = state, reason
}

// calm ends the mark of a loop when ten minutes have passed.
func (m *Module) calm(e *engine) {
	m.mu.Lock()
	var l []api.Container
	for _, r := range e.rows {
		if len(r.crashed) > 0 && time.Since(r.crashed[0]) > loopTime {
			l = append(l, r.Container)
		}
	}
	m.mu.Unlock()
	if len(l) > 0 {
		ids := make([]string, len(l))
		for i := range l {
			ids[i] = l[i].ID
		}
		m.apply(e, l, ids)
	}
}

func (m *Module) failed(e *engine, err error) {
	f := fault.From(err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.fault == nil || e.fault.Code != f.Code {
		e.fault = f
		e.rev++
		m.tell()
	}
}

// recall brings back wanted stops from the history after a restart of NOVA, so
// that they do not turn into crashes. m.mu is held.
func (m *Module) recall() {
	l, err := m.k.Volatile.Read().Query(`SELECT container, at FROM ctr_history WHERE n IN (SELECT max(n) FROM ctr_history GROUP BY container) AND state=? AND reason IN ('asked','forced')`, Stopped)
	if err != nil {
		m.k.Log.Warn("wanted stops could not be read", "err", err)
		return
	}
	defer l.Close()
	for l.Next() {
		var id, at string
		if l.Scan(&id, &at) == nil {
			if _, known := m.plans[id]; !known {
				m.plans[id] = plan{at: core.ParseTime(at)}
			}
		}
	}
}

func (m *Module) planned(id, by string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.plans[id]; by == "" && time.Since(p.at) < time.Minute {
		by = p.by // the engine's echo of our own wish
	}
	m.plans[id] = plan{time.Now(), by}
}

// announce stores a change in the history and tells the other modules.
func (m *Module) announce(c change) {
	r := &c.row
	if c.quiet {
		var last string
		_ = m.k.Volatile.Read().QueryRow(`SELECT state FROM ctr_history WHERE container=? ORDER BY n DESC LIMIT 1`, r.ID).Scan(&last)
		if last == r.State {
			return
		}
	}
	code := 0
	if r.State == Stopped || r.State == Crashed || r.State == Looping {
		code = r.ExitCode
	}
	_, err := m.k.Volatile.Exec(context.Background(), `INSERT INTO ctr_history (engine,container,name,project,service,at,before,state,reason,code,person) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		r.Engine, r.ID, r.Name, r.Project, r.Service, core.Now(), c.before, r.State, r.Reason, code, c.by)
	if err != nil {
		m.k.Log.Warn("history of a container was not stored", "err", err)
	}
	if c.quiet {
		return
	}
	d := core.Data{"image": r.Image}
	m.reacts(c)
	if r.Kept {
		return // people see its successor
	}
	switch {
	case r.State == Removed:
		m.mu.Lock()
		for k, v := range m.fate[r.ID] {
			d[k] = v
		}
		delete(m.fate, r.ID)
		m.mu.Unlock()
		m.k.Emit("container.removed", m.object(r), d)
		return
	case c.before == "":
		m.k.Emit("container.created", m.object(r), d)
	}
	d = core.Data{"from": c.before, "to": r.State, "reason": r.Reason, "exitCode": code}
	if c.by != "" {
		d["by"] = c.by
	}
	m.k.Emit("container.state-changed", m.object(r), d)
	if r.State == Unhealthy {
		m.k.Emit("container.unhealthy", m.object(r), core.Data{"image": r.Image, "check": r.CheckKind, "failures": r.Failing})
	}
}

// ---- Watchers --------------------------------------------------------------

func (m *Module) watched() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.subs) > 0 || time.Since(m.idle) < linger || len(m.health) > 0
}

// tell wakes all watchers. m.mu is held.
func (m *Module) tell() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// refresh reads the list again, for example after other rules were chosen.
func (m *Module) refresh() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		select {
		case e.again <- struct{}{}:
		default:
		}
	}
}

func (m *Module) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	first := len(m.subs) == 1 && time.Since(m.idle) >= linger
	m.mu.Unlock()
	if first {
		m.refresh()
	}
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if delete(m.subs, ch); len(m.subs) == 0 {
			m.idle = time.Now()
		}
	}
}

type Need struct {
	CPU    float64 `json:"cpu"` // percent of one core
	Memory uint64  `json:"memory"`
}

type EngineState struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Use  string `json:"use"`
	// Loaded is false until the first answer.
	Loaded     bool         `json:"loaded"`
	Fault      *fault.Fault `json:"fault,omitempty"` // rows are the last known state
	AnsweredAt string       `json:"answeredAt,omitempty"`
}

// Live is one message of containers.live. The first one has everything;
// later ones only what is different.
type Live struct {
	First   bool            `json:"first,omitempty"`
	Engines []EngineState   `json:"engines,omitempty"`
	Rows    []Row           `json:"rows"`
	Gone    []string        `json:"gone,omitempty"`
	Use     map[string]Need `json:"use,omitempty"`
}

func (e *engine) state() EngineState {
	s := EngineState{Kind: e.kind, Name: engineName(e.kind), Use: e.use, Loaded: e.loaded, Fault: e.fault}
	if !e.answered.IsZero() {
		s.AnsweredAt = core.FormatTime(e.answered)
	}
	return s
}

// news compares with what one browser has.
func (m *Module) news(have map[string]int64, engines string) (Live, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Live{Rows: []Row{}}
	now := map[string]bool{}
	states := []EngineState{}
	mark := ""
	for _, k := range slices.Sorted(maps.Keys(m.engines)) {
		e := m.engines[k]
		s := e.state()
		states = append(states, s)
		code := ""
		if s.Fault != nil {
			code = s.Fault.Code
		}
		mark += strings.Join([]string{k, s.Use, code, map[bool]string{true: "loaded"}[s.Loaded]}, " ") + "\n"
		for id, r := range e.rows {
			key := k + "/" + id
			now[key] = true
			if have[key] != r.rev {
				have[key] = r.rev
				out.Rows = append(out.Rows, *r)
			}
		}
	}
	for key := range have {
		if !now[key] {
			delete(have, key)
			_, id, _ := strings.Cut(key, "/")
			out.Gone = append(out.Gone, id)
		}
	}
	if mark != engines {
		out.Engines = states
	}
	slices.SortFunc(out.Rows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
	return out, mark, mark != engines || len(out.Rows)+len(out.Gone) > 0
}

func (m *Module) list(c *core.Ctx, _ struct{}) (Live, error) {
	out, _, _ := m.news(map[string]int64{}, "-")
	out.First = true
	return m.only(c, out, map[string]bool{}), nil
}

func (m *Module) live(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
	ch, end := m.subscribe()
	defer end()
	have, shown := map[string]int64{}, map[string]bool{}
	first, mark, _ := m.news(have, "-")
	first.First = true
	first = m.only(c, first, shown)
	if first.Engines == nil {
		first.Engines = []EngineState{}
	}
	if err := s.Send(first); err != nil {
		return err
	}
	t := time.NewTicker(useEvery)
	defer t.Stop()
	needs := time.After(0)
	for {
		var out Live
		send := false
		select {
		case <-c.Done():
			return c.Err()
		case <-needs:
			out = Live{Rows: []Row{}, Use: m.use()}
			send = len(out.Use) > 0
		case <-t.C:
			out = Live{Rows: []Row{}, Use: m.use()}
			send = len(out.Use) > 0
		case <-ch:
			out, mark, send = m.news(have, mark)
		}
		if send {
			if out = m.only(c, out, shown); out.Engines == nil && len(out.Rows)+len(out.Gone)+len(out.Use) == 0 {
				continue
			}
			if err := s.Send(out); err != nil {
				return err
			}
		}
	}
}

// measured comes from the System Monitor, which measures all control groups
// anyway.
func (m *Module) measured() map[string]Need {
	x, ok := core.Use[*mon.Module](m.k, "mon")
	if !ok {
		return nil
	}
	out := map[string]Need{}
	for _, u := range x.Top(2000, func(mon.Use, mon.Use) int { return 0 }) {
		if id, ok := strings.CutPrefix(u.ID, "container:"); ok {
			out[id] = Need{u.CPU, u.Memory}
		}
	}
	return out
}

// ---- For other modules -----------------------------------------------------

// row returns a copy.
func (m *Module) row(kind, id string) (Row, *engine, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.engines[kind]
	if e == nil || e.rows[id] == nil {
		return Row{}, e, false
	}
	return *e.rows[id], e, true
}

func (m *Module) every(fn func(*Row)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		for _, r := range e.rows {
			fn(r)
		}
	}
}

// Label gives the System Monitor the names of containers.
func (m *Module) Label(u procs.Unit) (name, project, title string, ok bool) {
	id, is := strings.CutPrefix(u.ID, "container:")
	if !is {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		if r := e.rows[id]; r != nil {
			if p := m.place(r); p.Project != "" {
				return r.Name, p.Project, r.Project, true
			}
			return r.Name, r.Project, r.Project, true
		}
	}
	return
}

func (m *Module) find(c *core.Ctx, q dsk.Query) (out []dsk.Found, err error) {
	m.every(func(r *Row) {
		if len(out) < 500 && m.may(c, "containers.read", r) && (strings.Contains(strings.ToLower(r.Name+" "+r.Image+" "+r.Project), q.Text) || q.Text == "") {
			out = append(out, dsk.Found{Kind: "container", ID: r.ID, Name: r.Name, Place: r.Image, State: r.State, Project: r.Project})
		}
	})
	return out, nil
}

// conditions feeds the alerts. Without an answer of the engine nothing is
// known, so alerts neither begin nor end.
func (m *Module) conditions(context.Context) (out []alr.Condition, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.engines {
		if e.fault != nil || !e.loaded {
			return nil, errors.New("the engine does not answer")
		}
		for _, r := range e.rows {
			switch r.State {
			case Unhealthy:
				out = append(out, alr.Condition{Rule: "container-unhealthy", Object: m.object(r)})
			case Looping:
				out = append(out, alr.Condition{Rule: "container-restarts-in-a-loop", Object: m.object(r), Value: float64(max(r.Crashes, loopCrashes))})
			}
		}
	}
	return out, nil
}

func (m *Module) troubles(context.Context) (out []mon.Finding) {
	m.every(func(r *Row) {
		if why := map[string]string{Unhealthy: "container-unhealthy", Looping: "container-restarts"}[r.State]; why != "" {
			out = append(out, mon.Finding{State: mon.Warning, Reason: why, Object: m.object(r)})
		}
	})
	return out
}
