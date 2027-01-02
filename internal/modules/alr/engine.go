package alr

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/sto"
)

// States of an alert (Part 6, life cycle "Alert").
const (
	Pending   = "pending"
	Open      = "open"
	Taken     = "taken"
	Postponed = "postponed"
	Resolved  = "resolved"
	Closed    = "closed"
)

// allowed changes; every other one is refused. Two of them are not in the life
// cycle of Part 6 but follow from ALR-05: whoever took an alert may give it
// back, and a closed one that returns within the hour goes on with its history.
var allowed = map[string][]string{
	Pending: {Open, Resolved}, Open: {Taken, Postponed, Resolved}, Postponed: {Open}, Taken: {Open, Resolved}, Resolved: {Closed, Open}, Closed: {Open},
}

const (
	returns = time.Hour // the same alert opens again
	closes  = 24 * time.Hour
	keep    = 400 * 24 * time.Hour
	clears  = time.Minute // a cause has to stay away this long
	worse   = 5.0         // points above the value at which it was postponed
)

// Alert is a rule that was broken for one object.
type Alert struct {
	ID        string      `json:"id"`
	Rule      string      `json:"rule"`
	Object    core.Object `json:"object"`
	Severity  string      `json:"severity"`
	State     string      `json:"state"`
	Title     string      `json:"title"`
	First     string      `json:"first"`
	Value     float64     `json:"value"`
	Worst     float64     `json:"worst"`
	Threshold float64     `json:"threshold"`
	Unit      string      `json:"unit"`
	Began     string      `json:"began"`
	Opened    string      `json:"opened"`
	Resolved  string      `json:"resolved,omitempty"`
	Closed    string      `json:"closed,omitempty"`
	By        string      `json:"by,omitempty"` // who takes care
	Until     string      `json:"until,omitempty"`
	Note      string      `json:"note,omitempty"`
	Returned  int         `json:"returned"`
	Detail    string      `json:"detail,omitempty"`
	ByID      string      `json:"byId,omitempty"`
	TakenAt   string      `json:"takenAt,omitempty"`
	With      []string    `json:"with,omitempty"` // others who help
	// Count is how often an equal event arrived, Many how many further objects
	// this one alert stands for.
	Count int `json:"count,omitempty"`
	Many  int `json:"many,omitempty"`
	// Cause is the alert that explains this one.
	Cause string `json:"cause,omitempty"`
	// Quiet: nobody was told, because the cause already says it.
	Quiet bool `json:"quiet,omitempty"`
	// CauseLeft: a person closed it with a reason although it goes on.
	CauseLeft bool `json:"causeLeft,omitempty"`
	// Need is a further permission for seeing it, from the event behind it.
	Need string `json:"need,omitempty"`
	// Tried is the last step that somebody took from the alert.
	Tried *Tried `json:"tried,omitempty"`
	// Bundle is the message on the desktop that it shares with others.
	Bundle   string `json:"bundle,omitempty"`
	Reminded string `json:"reminded,omitempty"`
	Held     bool   `json:"held,omitempty"` // a quiet time holds it back

	// Untold is the first and the last thing that the channels have not learned
	// yet. It is stored, so that a restart within these seconds loses nothing.
	Untold []string `json:"untold,omitempty"`

	Told       string `json:"-"`
	postponedA float64
	saved      time.Time
	clearSince time.Time
}

func (a *Alert) key() string { return key(a.Rule, a.Object) }

func key(rule string, o core.Object) string { return rule + "\x00" + o.Kind + "\x00" + o.ID }

func (a *Alert) active() bool { return a.State == Open || a.State == Taken || a.State == Postponed }

// Condition is one broken rule for one object, as another module reports it.
type Condition struct {
	Rule   string // one of the IDs of chapter 7.5, such as service-failed
	Object core.Object
	Value  float64
	Detail string // one sentence, never a line of a log
	Since  time.Time

	count, many int
	need        string
}

// Source tells which conditions are true at this moment. It is asked every
// few seconds and must answer from memory. An error means "not known": then
// alerts neither begin nor end.
type Source func(ctx context.Context) ([]Condition, error)

// AddSource registers a source for some rules: core.Use[*alr.Module](k,
// "alerts"). From then on only this source decides about these rules, and
// events no longer do.
func (m *Module) AddSource(rules []string, fn Source) {
	for _, r := range rules {
		if ruleByID(r) == nil {
			panic("alr: unknown rule " + r)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sources = append(m.sources, source{rules, fn})
}

type source struct {
	rules []string
	fn    Source
}

// Raise starts a condition that has no lasting measurement, Clear ends it.
func (m *Module) Raise(rule string, o core.Object, value float64, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hold(rule, o, value, detail, "")
}

func (m *Module) hold(rule string, o core.Object, value float64, detail, need string) {
	if m.rule(rule) == nil {
		m.k.Log.Error("condition of an unknown rule", "rule", rule)
		return
	}
	k := key(rule, o)
	h := m.held[k]
	if h == nil {
		o = m.room(rule, o)
		k = key(rule, o)
		h = m.held[k]
	}
	if h == nil {
		h = &held{Condition: Condition{Rule: rule, Object: o, Since: m.now(), need: need}}
		m.held[k] = h
	}
	h.Value, h.Detail, h.last = value, detail, m.now()
	h.count++
	m.poke()
}

// mostHeld limits what is kept in memory when something sends events without
// end. Two hundred objects of one rule are more than anybody reads; the rest
// is only counted.
const mostHeld = 200

// room makes sure that one rule cannot fill the memory. The lock is held.
func (m *Module) room(rule string, o core.Object) core.Object {
	n := 0
	for _, h := range m.held {
		if h.Rule == rule {
			n++
		}
	}
	if n < mostHeld {
		return o
	}
	return core.Object{Kind: "server", ID: "more"}
}

func (m *Module) Clear(rule string, o core.Object) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.held[key(rule, o)]; ok {
		delete(m.held, key(rule, o))
		m.quick[key(rule, o)] = true // it is known to be over, not only unseen
		m.poke()
	}
}

type held struct {
	Condition
	last time.Time
}

func (m *Module) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// present collects everything that is true now. unknown holds rules that
// cannot be judged at the moment.
func (m *Module) present(ctx context.Context) (list []Condition, unknown map[string]bool) {
	unknown = map[string]bool{}
	decided := map[string]bool{}
	for _, s := range m.sources {
		l, err := s.fn(ctx)
		for _, r := range s.rules {
			decided[r] = true
			if err != nil {
				unknown[r] = true
			}
		}
		if err == nil {
			list = append(list, l...)
		}
	}
	now := m.now()
	for k, h := range m.held {
		r := m.rule(h.Rule)
		if r == nil || r.Life > 0 && now.Sub(h.last) > r.Life {
			delete(m.held, k)
			continue
		}
		if !decided[h.Rule] || r.Both {
			list = append(list, h.Condition)
		}
	}
	list = append(list, m.measured(ctx, unknown)...)
	list = append(list, m.ownConditions(unknown)...)
	return m.crowd(list), unknown
}

// measured judges the values of the System Monitor.
func (m *Module) measured(ctx context.Context, unknown map[string]bool) (list []Condition) {
	mine := []string{diskFull, diskWill, diskFiles, memPress, cpuBusy}
	x := m.mon
	var r mon.Reading
	ok := x != nil
	if ok {
		r, ok = x.Now()
	}
	if !ok || m.now().Sub(r.Sample.At) > 40*time.Second+r.Interval {
		for _, n := range mine {
			unknown[n] = true
		}
		return nil
	}
	// over answers with a margin once an alert exists.
	over := func(rule string, o core.Object, v float64) bool {
		if math.IsNaN(v) {
			unknown[rule] = true
			return false
		}
		ru := ruleByID(rule)
		limit := m.limits(ru).threshold
		k := key(rule, o)
		if a := m.live[k]; a != nil && a.active() || m.pending[k] != nil {
			limit -= ru.Margin
		}
		return v >= limit
	}
	for _, f := range r.FileSystems {
		if f.ReadOnly || strings.HasPrefix(f.Mount, "/boot/efi") {
			continue
		}
		o := core.Object{Kind: "disk", ID: f.Mount, Name: f.Mount}
		p := f.Percent()
		if over(diskFull, o, p) {
			list = append(list, Condition{Rule: diskFull, Object: o, Value: p})
		}
		day := m.fullOn(ctx, x, f)
		if over(diskWill, o, p) || day > 0 && day < forecastDays[setIndex(m.set())]*24*time.Hour && p >= 50 {
			c := Condition{Rule: diskWill, Object: o, Value: p}
			if day > 0 {
				c.Detail = fmt.Sprintf("If it goes on like this, it will be full in about %d days.", max(1, int(day.Hours()/24)))
			}
			list = append(list, c)
		}
		if q := f.FilesPercent(); over(diskFiles, o, q) {
			list = append(list, Condition{Rule: diskFiles, Object: o, Value: q})
		}
	}
	server := core.Object{Kind: "server", ID: "server"}
	if v := r.Sample.Get(meter.PressMem); r.Machine.Pressure && over(memPress, server, v) {
		c := Condition{Rule: memPress, Object: server, Value: v}
		if u := x.Cause("memory"); u != nil {
			c.Detail = fmt.Sprintf("The most memory is used by %s.", named(core.Object{Name: u.Name}, "a session"))
		}
		list = append(list, c)
	}
	// Load is only judged when a week of experience exists.
	if v := r.Sample.Get(meter.CPU); over(cpuBusy, server, v) {
		if u, ok := x.Usual(meter.CPU); !ok {
			unknown[cpuBusy] = true
		} else if v > u*1.15+5 {
			c := Condition{Rule: cpuBusy, Object: server, Value: v}
			if t := x.Cause("processor"); t != nil {
				c.Detail = fmt.Sprintf("The main cause is %s.", named(core.Object{Name: t.Name}, "a session"))
			}
			list = append(list, c)
		}
	}
	if l, ok := x.(limited); ok {
		r := ruleByID(nearLimit)
		near, known := l.Limited(m.limits(r).threshold - r.Margin)
		if !known {
			unknown[nearLimit] = true
		}
		for _, n := range near {
			if known && over(nearLimit, n.Object, n.Percent) {
				list = append(list, Condition{Rule: nearLimit, Object: n.Object, Value: n.Percent, Detail: fmt.Sprintf("It uses %s of %s. At the limit the system stops a program in it.", size(n.Used), size(n.Limit))})
			}
		}
	}
	if u, ok := x.(interface{ Undecided() []string }); ok {
		for _, r := range u.Undecided() {
			unknown[r] = true
		}
	}
	if t, ok := x.(interface{ Troubles() []mon.Trouble }); ok {
		for _, t := range t.Troubles() {
			list = append(list, Condition{Rule: t.Rule, Object: t.Object, Value: t.Value, Detail: t.Detail, Since: t.Since})
		}
	}
	return list
}

// limited knows how close containers are to their limits.
type limited interface {
	Limited(from float64) ([]mon.Near, bool)
}

func size(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", (n+1<<19)>>20)
}

var forecastDays = [3]time.Duration{7, 14, 30}

type forecast struct {
	at  time.Time
	day time.Duration
}

// fullOn asks for the forecast at most once an hour. The module of the disks
// knows it best; both applications then name the same day.
func (m *Module) fullOn(ctx context.Context, x monitor, f meter.FileSystem) time.Duration {
	if u, ok := core.Use[sto.Usage](m.k, "sto.usage"); ok {
		for _, d := range u.Disks(ctx) {
			if string(d.Mount) == f.Mount && d.Forecast.Days > 0 {
				return time.Duration(d.Forecast.In) * 24 * time.Hour
			}
		}
	}
	c, ok := m.days[f.Mount]
	if !ok || m.now().Sub(c.at) > time.Hour {
		d, _ := x.Day(f.Mount, 30*24*time.Hour)
		c = forecast{m.now(), d}
		m.days[f.Mount] = c
	}
	return c.day
}

// evaluate compares what is true with what is known and moves every alert
// along its life cycle. People are told afterwards, when the lock is free: who
// may know depends on where an alert belongs, and that asks this module.
func (m *Module) evaluate(ctx context.Context) {
	m.mu.Lock()
	m.judge(ctx)
	news := m.news
	m.news = nil
	l := append(m.onDesk(ctx, news), m.after...)
	m.after = nil
	m.mu.Unlock()
	for _, fn := range l {
		fn()
	}
}

func (m *Module) judge(ctx context.Context) {
	now := m.now()
	list, unknown := m.present(ctx)
	seen := map[string]bool{}
	under := map[string]bool{}   // a more serious alert took over
	covered := map[string]bool{} // rule and object of the stronger rule
	for _, c := range list {
		if r := m.rule(c.Rule); r != nil {
			covered[key(c.Rule, c.Object)] = m.limits(r).on
		}
	}
	for _, c := range list {
		r := m.rule(c.Rule)
		if r == nil || seen[key(c.Rule, c.Object)] {
			continue
		}
		k := key(c.Rule, c.Object)
		lim := m.limits(r)
		if !lim.on {
			continue
		}
		if r.Under != "" && covered[key(r.Under, c.Object)] {
			under[k] = true
			continue
		}
		seen[k] = true
		if a := m.live[k]; a != nil && a.active() {
			m.continues(ctx, a, c, r, now)
			continue
		} else if a != nil && a.CauseLeft {
			m.ignored(ctx, a, c, r, now)
			continue
		}
		p := m.pending[k]
		if p == nil {
			p = &Alert{ID: core.NewID(), Rule: r.ID, Object: c.Object, Severity: r.severity(c.Value), State: Pending, First: r.First, Unit: r.Unit, Began: core.FormatTime(now), Need: c.need}
			if !c.Since.IsZero() && c.Since.Before(now) {
				p.Began = core.FormatTime(c.Since)
			}
			m.pending[k] = p
		}
		p.clearSince = time.Time{}
		p.Value, p.Worst, p.Threshold = c.Value, max(p.Worst, c.Value), lim.threshold
		p.describe(c, r)
		if s := r.severity(c.Value); severityRank(s) > severityRank(p.Severity) {
			p.Severity = s
		}
		if now.Sub(core.ParseTime(p.Began)) >= lim.after {
			if m.silenced(p, now) { // a quiet time; it opens at the end if it is still there
				p.Held = true
				continue
			}
			p.Held = false
			delete(m.pending, k)
			m.open(ctx, p, now)
		}
	}
	for k, p := range m.pending {
		if !seen[k] && !unknown[p.Rule] {
			// A short dip does not start the time again.
			if p.clearSince.IsZero() {
				p.clearSince = now
			}
			if r := m.rule(p.Rule); r == nil || now.Sub(p.clearSince) >= min(clears, m.limits(r).after/4) || m.quick[k] {
				delete(m.pending, k) // nobody was told
			}
		}
	}
	for k, a := range m.live {
		r := m.rule(a.Rule)
		if !a.active() {
			if a.CauseLeft {
				m.forget(ctx, k, a, now, seen[k], unknown[a.Rule], r == nil)
			} else if now.Sub(core.ParseTime(a.ended())) > returns {
				delete(m.live, k)
			}
			continue
		}
		if r == nil { // the own rule was removed
			m.resolve(ctx, a, now, false)
			continue
		}
		if o := m.live[key(r.Under, a.Object)]; under[k] {
			// Ends in silence as soon as the more serious one is open.
			if o != nil && o.active() {
				m.resolve(ctx, a, now, false)
			}
			continue
		}
		if a.State == Postponed && now.After(core.ParseTime(a.Until)) {
			m.reopen(ctx, a, "The time is up.")
		}
		if seen[k] || unknown[a.Rule] && !m.quick[k] {
			continue
		}
		if a.clearSince.IsZero() {
			a.clearSince = now
		}
		if m.quick[k] || !m.limits(r).on || now.Sub(a.clearSince) >= clears {
			m.resolve(ctx, a, now, true)
		}
	}
	clear(m.quick)
	m.link(ctx)
	m.windowsTurn(ctx, now)
	m.repeat(ctx, now)
	m.remindTaker(ctx, now)
	m.flush(ctx, now)
}

// ended is the moment at which an alert stopped being one.
func (a *Alert) ended() string {
	if a.Resolved != "" {
		return a.Resolved
	}
	return a.Closed
}

func (a *Alert) describe(c Condition, r *Rule) {
	a.Detail, a.Count, a.Many = c.Detail, c.count, c.many
	if c.many > 0 {
		a.Title = fmt.Sprintf("%s: %d more at the same time.", r.Name, c.many)
		return
	}
	a.Title = r.Title(c.Object, c.Value)
}

// ignored watches an alert that a person closed although its cause was still
// there. It speaks again only when it becomes worse.
func (m *Module) ignored(ctx context.Context, a *Alert, c Condition, r *Rule, now time.Time) {
	a.clearSince = time.Time{}
	if s := r.severity(c.Value); severityRank(s) > severityRank(a.Severity) || r.Unit == "percent" && c.Value >= a.postponedA+worse {
		a.Severity, a.Value, a.Worst, a.CauseLeft, a.Closed, a.Resolved = s, c.Value, max(a.Worst, c.Value), false, "", ""
		a.describe(c, r)
		m.reopen(ctx, a, "It has become worse.")
	}
}

// forget ends the silence about a closed alert once its cause is really gone.
// From then on the hour counts in which it would open again.
func (m *Module) forget(ctx context.Context, k string, a *Alert, now time.Time, seen, unknown, gone bool) {
	if seen || unknown && !gone {
		return
	}
	if a.clearSince.IsZero() {
		a.clearSince = now
	}
	if gone || m.quick[k] || now.Sub(a.clearSince) >= clears {
		a.CauseLeft, a.clearSince, a.Resolved = false, time.Time{}, core.FormatTime(now)
		m.save(ctx, a)
	}
}

func (m *Module) continues(ctx context.Context, a *Alert, c Condition, r *Rule, now time.Time) {
	a.clearSince = time.Time{}
	a.Value, a.Worst = c.Value, max(a.Worst, c.Value)
	a.describe(c, r)
	if s := r.severity(c.Value); severityRank(s) > severityRank(a.Severity) {
		a.Severity = s
		if a.State == Postponed {
			m.reopen(ctx, a, "It has become worse.")
		} else {
			m.tell(ctx, a, "again")
		}
		return
	}
	if a.State == Postponed && r.Unit == "percent" && c.Value >= a.postponedA+worse {
		m.reopen(ctx, a, "It has become worse.")
		return
	}
	if now.Sub(a.saved) > time.Minute {
		m.save(ctx, a)
	}
}

// change moves an alert if the life cycle allows it.
func (m *Module) change(ctx context.Context, a *Alert, to, person, note string) error {
	if !slices.Contains(allowed[a.State], to) {
		return fault.New(409, "ALR-STATE", "This is not possible for an alert in this state.", "Look at its present state.").With("state", a.State)
	}
	from := a.State
	a.State = to
	m.save(ctx, a)
	m.write(ctx, a, from, to, person, note)
	m.changed()
	return nil
}

func (m *Module) open(ctx context.Context, p *Alert, now time.Time) {
	k := p.key()
	if old := m.live[k]; old != nil && !old.active() && now.Sub(core.ParseTime(old.ended())) < returns {
		// The same trouble again: the old alert with its history, instead of
		// a new one that knows nothing.
		old.Value, old.Worst, old.Detail, old.Title, old.Threshold = p.Value, max(old.Worst, p.Worst), p.Detail, p.Title, p.Threshold
		old.Returned++
		old.Count, old.Many, old.Severity = p.Count, p.Many, p.Severity
		old.Resolved, old.Closed, old.Until, old.clearSince = "", "", "", time.Time{}
		old.free()
		if m.change(ctx, old, Open, "", "It has returned.") == nil {
			m.tell(ctx, old, "again")
		}
		return
	}
	p.Opened = core.FormatTime(now)
	m.live[k] = p
	if m.change(ctx, p, Open, "", "") == nil {
		m.tell(ctx, p, "open")
	}
}

func (m *Module) reopen(ctx context.Context, a *Alert, why string) {
	a.Until = ""
	a.free()
	if m.change(ctx, a, Open, "", why) == nil {
		m.tell(ctx, a, "again")
	}
}

// free takes the names off an alert.
func (a *Alert) free() {
	a.By, a.ByID, a.TakenAt, a.Reminded, a.With, a.Tried = "", "", "", "", nil, nil
}

func (m *Module) resolve(ctx context.Context, a *Alert, now time.Time, loud bool) {
	if a.State == Postponed {
		// The life cycle leads through Open; nobody is bothered with that.
		a.Until = ""
		_ = m.change(ctx, a, Open, "", "")
	}
	a.Resolved = core.FormatTime(now)
	a.clearSince = time.Time{}
	why := "The cause is gone."
	if !loud {
		why = "A more serious alert has taken over."
	}
	if m.change(ctx, a, Resolved, "", why) != nil {
		return
	}
	if loud {
		m.tell(ctx, a, "resolved")
	} else {
		m.news = append(m.news, told{*a, "gone"})
	}
}

// repeat reminds of critical alerts that nobody has taken.
func (m *Module) repeat(ctx context.Context, now time.Time) {
	if m.floods.Repeat == repeatNever {
		return
	}
	every := time.Duration(m.k.Settings.Int("alr.repeat-critical-alerts")) * time.Minute
	for _, a := range m.live {
		if a.Quiet || m.silenced(a, now) {
			continue
		}
		if a.State == Open && a.Severity == Critical && a.Told != "" && now.Sub(core.ParseTime(a.Told)) >= every {
			m.tell(ctx, a, "repeat")
		}
	}
}

func deskSeverity(s string) string {
	return map[string]string{Notice: dsk.Info, Warning: dsk.Warning, Critical: dsk.Critical}[s]
}

// tell notes what people have to learn: on the desktop right after this look,
// and a few seconds later on the channels, so that alerts with one cause
// travel in one message.
func (m *Module) tell(ctx context.Context, a *Alert, what string) {
	a.Told = core.FormatTime(m.now())
	a.Untold = []string{what, what}
	if i := slices.IndexFunc(m.group, func(t told) bool { return t.ID == a.ID }); i >= 0 {
		a.Untold[0] = m.group[i].what
	}
	m.save(ctx, a)
	t := told{*a, what}
	if len(m.group) == 0 {
		m.groupAt = m.now()
	}
	m.group = append(m.group, t)
	if what != "taken" { // the desktop shows at once who takes care
		m.news = append(m.news, t)
	}
}

type told struct {
	Alert
	what string
}

// find returns an alert that is known at the moment. The lock is held.
func (m *Module) find(id string) *Alert {
	for _, a := range m.live {
		if a.ID == id {
			return a
		}
	}
	return nil
}
