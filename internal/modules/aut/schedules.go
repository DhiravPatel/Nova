package aut

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// View is a schedule as people see it.
type View struct {
	Schedule
	OwnerName   string `json:"ownerName"`
	Account     string `json:"account,omitempty"`
	Mine        bool   `json:"mine"`
	ProjectName string `json:"projectName,omitempty"`
	Words       string `json:"words"`
	// Next is when it will really begin, with the delay of chance.
	Next string `json:"next,omitempty"`
	Held string `json:"held,omitempty"`
	// Says is the sentence about Held.
	Says    string `json:"says,omitempty"`
	Running *Brief `json:"running,omitempty"`
	Waiting int    `json:"waiting"`
	Last    *Brief `json:"last,omitempty"`
	UsualMs int64  `json:"usualMs"`
	Manage  bool   `json:"manage"`
	Run     bool   `json:"run"`
}

// Brief is a run in a list.
type Brief struct {
	ID    string `json:"id"`
	State string `json:"state"`
	At    string `json:"at"`
	Ended string `json:"ended,omitempty"`
	Ms    int64  `json:"ms"`
	Slow  bool   `json:"slow,omitempty"`
	Waits string `json:"waits,omitempty"`
	Until string `json:"until,omitempty"`
	Says  string `json:"says,omitempty"`
}

func brief(r *Run) *Brief {
	if r == nil {
		return nil
	}
	b := &Brief{ID: r.ID, State: r.State, At: r.Began, Ended: r.Ended, Ms: r.Ms, Slow: r.Slow, Waits: r.Waits, Until: r.Until}
	if b.At == "" {
		b.At = r.Planned
	}
	if r.Error != nil {
		b.Says = r.Error.Message
	}
	return b
}

// Detail is one schedule with what its page shows.
type Detail struct {
	View
	// Written is the rule as the form shows it: reading it gives the same rule.
	Written string   `json:"written"`
	Times   []string `json:"times"` // the next five
	Chart   []Point  `json:"chart"` // the last sixty good and failed runs, the oldest first
	// Trend is how many times longer it takes now than at the beginning of the
	// chart; 0 if nothing can be said.
	Trend float64 `json:"trend"`
	// Suggest is a time limit from the usual durations, in seconds.
	Suggest int `json:"suggest"`
	// Differs: its snippet or task has been changed since it was scheduled.
	Differs bool `json:"differs"`
}

type Point struct {
	ID    string `json:"id"`
	At    string `json:"at"`
	Ms    int64  `json:"ms"`
	State string `json:"state"`
	Slow  bool   `json:"slow,omitempty"`
}

type IDIn struct {
	ID string `json:"id"`
}

func (m *Module) names(ctx context.Context, cache map[string]*core.Person, id string) *core.Person {
	p, ok := cache[id]
	if !ok {
		p, _ = m.k.IDs.Person(ctx, id)
		cache[id] = p
	}
	return p
}

func (m *Module) projectName(id string) string {
	if j, ok := core.Use[projects](m.k, "prj.releases"); ok && id != "" {
		if p, ok := j.Get(id); ok {
			return p.Name
		}
	}
	return ""
}

func (m *Module) view(c *core.Ctx, x *item, people map[string]*core.Person) View {
	m.mu.Lock()
	v := View{Schedule: x.s, Held: x.held, Waiting: len(x.queue), Last: brief(x.last), UsualMs: x.usual}
	if x.s.What.Vars == nil {
		v.What.Vars = []Var{}
	}
	if x.live != nil {
		r := x.live.run
		v.Running = brief(&r)
	}
	if x.active() && !x.next.IsZero() {
		v.Next = at(x.next.Add(delay(&x.s, x.next)))
	}
	if x.rule != nil {
		v.Words = x.rule.Words()
	}
	m.mu.Unlock()
	if p := m.names(c, people, v.Owner); p != nil {
		v.OwnerName, v.Account = p.Name, p.Account
	}
	if v.Held != "" {
		v.Says = heldFault(v.Held).Message
	}
	o := v.object()
	v.ProjectName, v.Mine = m.projectName(v.Project), c.Person != nil && c.Person.ID == v.Owner
	v.Manage, v.Run = c.MayAt(manage, o), c.MayAt(run, o)
	return v
}

// find returns a schedule that the person may use in this way.
func (m *Module) find(c *core.Ctx, id, permission string) (*item, Schedule, error) {
	m.mu.Lock()
	x := m.all[id]
	var s Schedule
	if x != nil {
		s = x.s
	}
	m.mu.Unlock()
	if x == nil || !c.MayAt(read, s.object()) {
		return nil, s, fault.NotFound()
	}
	if !c.MayAt(permission, s.object()) {
		return nil, s, fault.Forbidden(permission)
	}
	c.Target = s.object()
	return x, s, nil
}

func (m *Module) present(c *core.Ctx, id, permission string) (*item, Schedule, error) {
	x, s, err := m.find(c, id, permission)
	if err == nil && s.Removed != "" {
		err = fault.NotFound()
	}
	return x, s, err
}

// store writes a schedule and plans it anew. The caller holds the lock.
func (m *Module) store(ctx context.Context, x *item, s Schedule) error {
	rule, zone, err := times(s.When, s.Zone)
	if err != nil {
		return err
	}
	n := item{s: s, rule: rule, zone: zone}
	n.plan(m.now())
	if err := m.k.Tx(ctx, func(tx *sql.Tx) error { return put(tx, &s, n.next) }); err != nil {
		return err
	}
	x.s, x.rule, x.zone, x.next = n.s, n.rule, n.zone, n.next
	m.all[s.ID] = x
	m.change()
	m.poke()
	return nil
}

func (m *Module) announce(c *core.Ctx, s *Schedule, change string) {
	c.Target = s.object()
	c.Note("change", change)
	c.Emit("schedule.changed", core.Data{"schedule": s.ID, "change": change, "project": s.Project})
}

type SaveIn struct {
	Draft
	// Seen is Changed of the version that was edited.
	Seen string `json:"seen,omitempty"`
}

func (i SaveIn) Object() core.Object {
	return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name, Project: i.Project}
}

func stale() *fault.Fault {
	return fault.New(409, "AUT-CHANGED", "Somebody else has changed this schedule in the meantime.", "Open it again and repeat your change.")
}

func (m *Module) save(c *core.Ctx, in SaveIn) (View, error) {
	if in.What.Kind == Nova && in.ID == "" {
		return View{}, elsewhere()
	}
	return m.keepDraft(c, in)
}

func (m *Module) keepDraft(c *core.Ctx, in SaveIn) (View, error) {
	var none View
	d := in.Draft
	if err := d.check(); err != nil {
		return none, err
	}
	if err := m.spreads(&d); err != nil {
		return none, err
	}
	now := at(m.now())
	s := Schedule{Draft: d, Owner: c.Person.ID, Created: now, Changed: now}
	x, change := &item{}, "created"
	if d.ID != "" {
		var old Schedule
		var err error
		if x, old, err = m.present(c, d.ID, manage); err != nil {
			return none, err
		}
		if in.Seen != "" && in.Seen != old.Changed {
			return none, stale()
		}
		if (d.What.Kind == Nova || old.What.Kind == Nova) && !old.same(&d) {
			return none, elsewhere()
		}
		change = "changed"
		s.Created, s.Origin, s.Paused, s.Why = old.Created, old.Origin, old.Paused, old.Why
		if old.same(&d) {
			s.Owner = old.Owner
		}
		if s.Owner != old.Owner {
			change = "taken-over"
		}
		if s.Origin != nil && s.Origin.Where == "taken" && s.Owner != old.Owner {
			return none, fault.New(409, "AUT-ADOPTED", "This job came from the table of another account, so only its owner can change what it does.", "Ask its owner to give it back, or make a new schedule.")
		}
	}
	if err := m.allowed(c, &s); err != nil {
		return none, err
	}
	if s.ID == "" {
		s.ID = core.NewID()
	}
	m.mu.Lock()
	if d.ID == "" && m.number() >= mostSchedules {
		m.mu.Unlock()
		return none, fault.New(409, "AUT-MANY", "This server has as many schedules as NOVA can keep exact.", "Remove some that are not needed.")
	}
	err := m.store(c, x, s)
	if err == nil && s.Owner != "" {
		x.held = ""
	}
	m.mu.Unlock()
	if err != nil {
		return none, err
	}
	c.Note("kind", s.What.Kind)
	c.Note("when", s.When)
	c.Note("zone", s.Zone)
	m.announce(c, &s, change)
	return m.view(c, x, map[string]*core.Person{}), nil
}

func (m *Module) number() (n int) {
	for _, x := range m.all {
		if x.s.Removed == "" {
			n++
		}
	}
	return n
}

// spreads refuses a delay that could overtake the next time.
func (m *Module) spreads(d *Draft) error {
	if d.Spread == 0 {
		return nil
	}
	e, z, err := times(d.When, d.Zone)
	if err != nil {
		return err
	}
	if l := e.List(m.now(), z, 6); len(l) > 1 {
		for i := range l[1:] {
			if gap := l[i+1].Sub(l[i]); gap <= time.Duration(d.Spread)*time.Second {
				return fault.Invalid("spread", "The delay has to be shorter than the time between two runs.")
			}
		}
	}
	return nil
}

// allowed checks the rights of the person who saves: for the place, and for
// the work if it will run as them.
func (m *Module) allowed(c *core.Ctx, s *Schedule) error {
	o := s.object()
	if s.Project != "" {
		j, ok := core.Use[projects](m.k, "prj.releases")
		if !ok || !j.Sees(c.Person, s.Project) {
			return fault.Invalid("project", "This project does not exist, or you do not have access to it.")
		}
	}
	if !c.MayAt(manage, o) {
		return fault.Forbidden(manage)
	}
	if s.Owner != c.Person.ID {
		return nil
	}
	if own, ok := m.own(&s.What); ok {
		if !own.May(c.Person, s.What.Input) {
			return fault.New(403, "NO-PERMISSION", "Your role does not allow this.", "Ask an administrator for the right.")
		}
		return nil
	}
	if c.Person.Account == "" {
		return fault.New(409, "NO-ACCOUNT", "Your identity is not linked to a Linux account yet.", "Ask an administrator to link one.")
	}
	if s.What.Kind != Request && !c.MayAt(shell, o) {
		return fault.Forbidden(shell)
	}
	if s.Project != "" && s.ID != "" {
		if _, err := m.order(c, &s.Draft, nil); err != nil && fault.From(err).Code == "AUT-SECRETS" {
			return err
		}
	}
	return nil
}

type PauseIn struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Paused bool   `json:"paused"`
}

func (i PauseIn) Object() core.Object { return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name} }

func (m *Module) pause(c *core.Ctx, in PauseIn) (View, error) {
	x, s, err := m.present(c, in.ID, manage)
	if err != nil {
		return View{}, err
	}
	if !in.Paused && s.Why == WhyTaking {
		return View{}, fault.New(409, "AUT-TAKING", "Its line in the table could not be changed yet, so it would run twice.", "Give it back, then adopt it again.")
	}
	if !in.Paused && s.Why == WhyGiven {
		return View{}, fault.New(409, "AUT-GIVEN", "Its table runs it again, so it would run twice.", "Adopt it again instead.")
	}
	m.mu.Lock()
	s = x.s
	s.Paused, s.Why, s.Changed = in.Paused, "", at(m.now())
	err = m.store(c, x, s)
	m.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	m.announce(c, &s, map[bool]string{true: "paused", false: "resumed"}[in.Paused])
	return m.view(c, x, map[string]*core.Person{}), nil
}

type RemoveIn struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (i RemoveIn) Object() core.Object { return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name} }

func (m *Module) remove(c *core.Ctx, in RemoveIn) (struct{}, error) {
	var none struct{}
	x, _, err := m.present(c, in.ID, manage)
	if err != nil {
		return none, err
	}
	m.mu.Lock()
	s := x.s
	s.Removed = at(m.now())
	if err = m.store(c, x, s); err == nil {
		for _, r := range x.queue {
			m.keepRun(c, *closed(r, Stopped, m.now(), nil))
		}
		if x.queue = nil; x.live != nil {
			m.halt(x.live, "schedule")
		}
	}
	m.mu.Unlock()
	if err != nil {
		return none, err
	}
	m.announce(c, &s, "removed")
	return none, nil
}

// restore brings a removed schedule back within thirty days, with its runs.
func (m *Module) restore(c *core.Ctx, in RemoveIn) (View, error) {
	x, s, err := m.find(c, in.ID, manage)
	if err != nil {
		return View{}, err
	}
	if s.Removed == "" {
		return m.view(c, x, map[string]*core.Person{}), nil
	}
	m.mu.Lock()
	s = x.s
	s.Removed, s.Changed = "", at(m.now())
	err = m.store(c, x, s)
	m.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	m.announce(c, &s, "restored")
	return m.view(c, x, map[string]*core.Person{}), nil
}

type ListIn struct {
	Project string `json:"project,omitempty"`
}

type ListOut struct {
	Schedules []View `json:"schedules"`
	// Zone is the one of the server.
	Zone string `json:"zone"`
	// New tells where the person could make one: everywhere or in projects.
	New      bool   `json:"new"`
	Commands bool   `json:"commands"`
	Missed   string `json:"missed"`
	Seconds  int    `json:"seconds"`
	KeepDays int    `json:"keepDays"`
}

func (m *Module) items(c *core.Ctx, project string) []*item {
	m.mu.Lock()
	l := []*item{}
	for _, x := range m.all {
		if x.s.Removed == "" && (project == "" || x.s.Project == project) {
			l = append(l, x)
		}
	}
	slices.SortFunc(l, func(a, b *item) int {
		if n := strings.Compare(strings.ToLower(a.s.Name), strings.ToLower(b.s.Name)); n != 0 {
			return n
		}
		return strings.Compare(a.s.ID, b.s.ID)
	})
	objects := make([]core.Object, len(l))
	for i, x := range l {
		objects[i] = x.s.object()
	}
	m.mu.Unlock()
	out := l[:0]
	for i, x := range l {
		if c.MayAt(read, objects[i]) {
			out = append(out, x)
		}
	}
	return out
}

func (m *Module) list(c *core.Ctx, in ListIn) (ListOut, error) {
	out := ListOut{Schedules: []View{}, Zone: serverZone(), New: c.Can(manage), Commands: c.Can(shell), Missed: m.k.Settings.String(setMissed), Seconds: m.k.Settings.Int(setLimit), KeepDays: m.k.Settings.Int(setKeep)}
	people := map[string]*core.Person{}
	for _, x := range m.items(c, in.Project) {
		out.Schedules = append(out.Schedules, m.view(c, x, people))
	}
	return out, nil
}

func (m *Module) detail(c *core.Ctx, in IDIn) (out Detail, err error) {
	x, s, err := m.present(c, in.ID, read)
	if err != nil {
		return out, err
	}
	out = Detail{View: m.view(c, x, map[string]*core.Person{}), Times: []string{}, Chart: []Point{}}
	if rule, zone, err := times(s.When, s.Zone); err == nil {
		out.Written = rule.Written()
		for _, t := range rule.List(m.now(), zone, 5) {
			out.Times = append(out.Times, at(t))
		}
	}
	l, err := m.runs(c, `WHERE schedule=? AND state IN ('succeeded','failed') ORDER BY planned DESC LIMIT 60`, s.ID)
	if err != nil {
		return out, err
	}
	for _, r := range slices.Backward(l) {
		out.Chart = append(out.Chart, Point{r.ID, r.Planned, r.Ms, r.State, r.Slow})
	}
	if out.Trend, err = m.trend(c, s.ID); err != nil {
		return out, err
	}
	m.mu.Lock()
	if x.good >= 5 {
		out.Suggest = suggest(x.usual)
	}
	m.mu.Unlock()
	if src, ok := m.source(s.What.Kind); ok {
		if o, err := src.Get(c, s.What.Source); err == nil {
			out.Differs = o.Command != s.What.Command
		}
	}
	return out, nil
}

// suggest is five times the usual duration, rounded to something that people
// would choose, and never less than a minute.
func suggest(ms int64) int {
	n := int(ms / 200)
	for _, s := range []int{60, 300, 600, 900, 1800, 3600, 2 * 3600, 4 * 3600, 8 * 3600, 24 * 3600} {
		if n <= s {
			return s
		}
	}
	return weekSeconds
}

// trend compares the good runs of the last two weeks with those of two weeks
// that are at least two months ago, so that slow growth is noticed.
func (m *Module) trend(ctx context.Context, id string) (float64, error) {
	med := func(from, to time.Time) (int64, error) {
		rows, err := m.k.DB().QueryContext(ctx, `SELECT ms FROM aut_runs WHERE schedule=? AND state='succeeded' AND planned>=? AND planned<? ORDER BY planned LIMIT 1000`, id, at(from), at(to))
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		var l []int64
		for rows.Next() {
			var n int64
			if err := rows.Scan(&n); err != nil {
				return 0, err
			}
			l = append(l, n)
		}
		if len(l) < 3 {
			return 0, rows.Err()
		}
		return usual(l), rows.Err()
	}
	now, day := m.now(), 24*time.Hour
	late, err := med(now.Add(-14*day), now.Add(time.Minute))
	if err != nil || late == 0 {
		return 0, err
	}
	early, err := med(now.Add(-90*day), now.Add(-60*day))
	if err != nil || early == 0 || late-early < 1000 {
		return 0, err
	}
	if r := float64(late) / float64(early); r >= 1.5 {
		return r, nil
	}
	return 0, nil
}

type PreviewIn struct {
	ID   string `json:"id,omitempty"`
	When string `json:"when"`
	Zone string `json:"zone"`
}

type PreviewOut struct {
	When  string   `json:"when"`
	Words string   `json:"words"`
	Times []string `json:"times"`
	// Start: at every start of the server instead of times.
	Start bool `json:"start"`
	// Close are long schedules that begin at nearly the same time.
	Close []Close `json:"close"`
}

type Close struct {
	Name    string `json:"name"`
	At      string `json:"at"`
	UsualMs int64  `json:"usualMs"`
}

func (m *Module) preview(c *core.Ctx, in PreviewIn) (PreviewOut, error) {
	e, z, err := times(in.When, in.Zone)
	if err != nil {
		return PreviewOut{}, err
	}
	out := PreviewOut{When: e.String(), Words: e.Words(), Times: []string{}, Start: e.Start, Close: []Close{}}
	l := e.List(m.now(), z, 5)
	for _, t := range l {
		out.Times = append(out.Times, at(t))
	}
	if !e.Start && len(l) == 0 {
		return out, fault.New(422, "AUT-TIME", "This time never comes.", "Choose another day or month.").With("field", "when")
	}
	for _, x := range m.items(c, "") {
		m.mu.Lock()
		if x.s.ID != in.ID && x.active() && !x.rule.Start && x.usual >= time.Minute.Milliseconds() && len(out.Close) < 5 {
			for _, t := range l {
				// The run that begins before t may still work at t.
				n := x.rule.Next(t.Add(-5*time.Minute-time.Second), x.zone)
				if !n.IsZero() && n.Sub(t) <= 5*time.Minute {
					out.Close = append(out.Close, Close{x.s.Name, at(n), x.usual})
					break
				}
			}
		}
		m.mu.Unlock()
	}
	return out, nil
}

// Offer is a snippet or a task that can be scheduled.
type Offer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Dir     string `json:"dir,omitempty"`
	Project string `json:"project,omitempty"`
}

// Source is what the modules RBK and EDT offer as "aut.source.snippet" and
// "aut.source.task". Both show only what the person of c may see and use.
type Source interface {
	List(c *core.Ctx, project string) ([]Offer, error)
	Get(c *core.Ctx, id string) (Offer, error)
}

func (m *Module) source(kind string) (Source, bool) {
	if kind != Snippet && kind != Task {
		return nil, false
	}
	return core.Use[Source](m.k, "aut.source."+kind)
}

type SourcesOut struct {
	Snippets []Offer `json:"snippets"`
	Tasks    []Offer `json:"tasks"`
}

func (m *Module) sources(c *core.Ctx, in ListIn) (SourcesOut, error) {
	out := SourcesOut{[]Offer{}, []Offer{}}
	for kind, to := range map[string]*[]Offer{Snippet: &out.Snippets, Task: &out.Tasks} {
		if src, ok := m.source(kind); ok {
			l, err := src.List(c, in.Project)
			if err != nil {
				return out, err
			}
			*to = append(*to, l...)
		}
	}
	return out, nil
}

// watch tells that something has changed, at most twice in a second.
func (m *Module) watch(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
	for n := 1; ; n++ {
		m.mu.Lock()
		ch := m.changed
		m.mu.Unlock()
		if err := s.Send(map[string]int{"n": n}); err != nil {
			return nil //nolint:nilerr // the browser has left
		}
		select {
		case <-c.Done():
			return nil
		case <-ch:
		}
		select {
		case <-c.Done():
			return nil
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (m *Module) registerSchedules() {
	k := m.k
	core.Handle(k, core.Action{Name: "automation.list", Feature: "AUT-03"}, m.list)
	core.Handle(k, core.Action{Name: "automation.get", Feature: "AUT-03"}, m.detail)
	core.Stream(k, core.Action{Name: "automation.watch", Feature: "AUT-03"}, m.watch)
	core.Handle(k, core.Action{Name: "automation.preview", Feature: "AUT-01", Risk: core.View}, m.preview)
	core.Handle(k, core.Action{Name: "automation.sources", Feature: "AUT-01", Risk: core.View}, m.sources)
	core.Handle(k, core.Action{Name: "automation.save", Feature: "AUT-01"}, m.save)
	core.Handle(k, core.Action{Name: "automation.pause", Feature: "AUT-01"}, m.pause)
	core.Handle(k, core.Action{Name: "automation.remove", Feature: "AUT-01"}, m.remove)
	core.Handle(k, core.Action{Name: "automation.restore", Feature: "AUT-01"}, m.restore)
}

// owned lists what somebody answers for, for the day on which they leave.
func (m *Module) owned(_ context.Context, person string) ([]core.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []core.Object{}
	for _, x := range m.all {
		if x.s.Owner == person && x.s.Removed == "" {
			out = append(out, x.s.object())
		}
	}
	slices.SortFunc(out, func(a, b core.Object) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// give hands schedules over. They rest until the new owner has looked at them,
// because from then on they run with the account of that person.
func (m *Module) give(tx *sql.Tx, from, to string) error {
	rows, err := tx.Query(`SELECT data FROM aut_schedules WHERE owner=?`, from)
	if err != nil {
		return err
	}
	var l []stored
	for rows.Next() {
		var b string
		var s stored
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(b), &s); err != nil {
			rows.Close()
			return err
		}
		l = append(l, s)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range l {
		if s.Origin != nil {
			s.Origin.Text = s.Line
		}
		s.Owner, s.Paused, s.Why = to, true, WhyHanded
		if err := put(tx, &s.Schedule, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// reread reads the owners again after give, without touching what runs.
func (m *Module) reread(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT data FROM aut_schedules`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	for rows.Next() {
		var b string
		var s stored
		if err := rows.Scan(&b); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(b), &s); err != nil {
			return err
		}
		x := m.all[s.ID]
		if x == nil || x.s.Owner == s.Owner {
			continue
		}
		x.s.Owner, x.s.Paused, x.s.Why, x.next, x.held = s.Owner, s.Paused, s.Why, time.Time{}, ""
		if x.live != nil {
			m.halt(x.live, "owner")
		}
	}
	m.change()
	return rows.Err()
}
