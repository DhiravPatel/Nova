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

// allowed changes; every other one is refused.
var allowed = map[string][]string{
	Pending: {Open, Resolved}, Open: {Taken, Postponed, Resolved}, Postponed: {Open}, Taken: {Resolved}, Resolved: {Closed, Open},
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
	ID         string      `json:"id"`
	Rule       string      `json:"rule"`
	Object     core.Object `json:"object"`
	Severity   string      `json:"severity"`
	State      string      `json:"state"`
	Title      string      `json:"title"`
	First      string      `json:"first"`
	Value      float64     `json:"value"`
	Worst      float64     `json:"worst"`
	Threshold  float64     `json:"threshold"`
	Unit       string      `json:"unit"`
	Began      string      `json:"began"`
	Opened     string      `json:"opened"`
	Resolved   string      `json:"resolved,omitempty"`
	Closed     string      `json:"closed,omitempty"`
	By         string      `json:"by,omitempty"` // who takes care
	Until      string      `json:"until,omitempty"`
	Note       string      `json:"note,omitempty"`
	Returned   int         `json:"returned"`
	Detail     string      `json:"detail,omitempty"`
	Told       string      `json:"-"`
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
	k := key(rule, o)
	h := m.held[k]
	if h == nil {
		h = &held{Condition: Condition{Rule: rule, Object: o, Since: m.now()}}
		m.held[k] = h
	}
	h.Value, h.Detail, h.last = value, detail, m.now()
	m.poke()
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
		if r := ruleByID(h.Rule); r.Life > 0 && now.Sub(h.last) > r.Life {
			delete(m.held, k)
			continue
		}
		if !decided[h.Rule] {
			list = append(list, h.Condition)
		}
	}
	return append(list, m.measured(ctx, unknown)...), unknown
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
	return list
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
// along its life cycle.
func (m *Module) evaluate(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	list, unknown := m.present(ctx)
	seen := map[string]bool{}
	under := map[string]bool{}   // a more serious alert took over
	covered := map[string]bool{} // rule and object of the stronger rule
	for _, c := range list {
		covered[key(c.Rule, c.Object)] = m.limits(ruleByID(c.Rule)).on
	}
	for _, c := range list {
		r := ruleByID(c.Rule)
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
		}
		p := m.pending[k]
		if p == nil {
			p = &Alert{ID: core.NewID(), Rule: r.ID, Object: c.Object, Severity: r.severity(c.Value), State: Pending, First: r.First, Unit: r.Unit, Began: core.FormatTime(now)}
			if !c.Since.IsZero() && c.Since.Before(now) {
				p.Began = core.FormatTime(c.Since)
			}
			m.pending[k] = p
		}
		p.clearSince = time.Time{}
		p.Value, p.Worst, p.Threshold, p.Detail, p.Title = c.Value, max(p.Worst, c.Value), lim.threshold, c.Detail, r.Title(c.Object, c.Value)
		if now.Sub(core.ParseTime(p.Began)) >= lim.after {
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
			if now.Sub(p.clearSince) >= min(clears, m.limits(ruleByID(p.Rule)).after/4) || m.quick[k] {
				delete(m.pending, k) // nobody was told
			}
		}
	}
	for k, a := range m.live {
		if !a.active() {
			if now.Sub(core.ParseTime(a.Resolved)) > returns {
				delete(m.live, k)
			}
			continue
		}
		if o := m.live[key(ruleByID(a.Rule).Under, a.Object)]; under[k] {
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
		lim := m.limits(ruleByID(a.Rule))
		if m.quick[k] || !lim.on || now.Sub(a.clearSince) >= clears {
			m.resolve(ctx, a, now, true)
		}
	}
	clear(m.quick)
	m.repeat(ctx, now)
	m.flush(ctx, now)
}

func (m *Module) continues(ctx context.Context, a *Alert, c Condition, r *Rule, now time.Time) {
	a.clearSince = time.Time{}
	a.Value, a.Worst, a.Detail, a.Title = c.Value, max(a.Worst, c.Value), c.Detail, r.Title(c.Object, c.Value)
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
	if old := m.live[k]; old != nil && old.State == Resolved && now.Sub(core.ParseTime(old.Resolved)) < returns {
		// The same trouble again: the old alert with its history, instead of
		// a new one that knows nothing.
		old.Value, old.Worst, old.Detail, old.Title, old.Threshold = p.Value, max(old.Worst, p.Worst), p.Detail, p.Title, p.Threshold
		old.Returned++
		old.Resolved, old.By, old.Until, old.clearSince = "", "", "", time.Time{}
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
	a.Until, a.By = "", ""
	if m.change(ctx, a, Open, "", why) == nil {
		m.tell(ctx, a, "again")
	}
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
	} else if d, ok := deskOf(m.k); ok {
		_ = d.Settle(ctx, "alert:"+a.ID, "")
	}
}

// repeat reminds of critical alerts that nobody has taken.
func (m *Module) repeat(ctx context.Context, now time.Time) {
	every := time.Duration(m.k.Settings.Int("alr.repeat-critical-alerts")) * time.Minute
	for _, a := range m.live {
		if a.State == Open && a.Severity == Critical && a.Told != "" && now.Sub(core.ParseTime(a.Told)) >= every {
			m.tell(ctx, a, "repeat")
		}
	}
}

func deskSeverity(s string) string {
	return map[string]string{Notice: dsk.Info, Warning: dsk.Warning, Critical: dsk.Critical}[s]
}

// tell informs people: at once on the desktop, and a few seconds later on the
// channels, so that alerts with one cause travel in one message.
func (m *Module) tell(ctx context.Context, a *Alert, what string) {
	a.Told = core.FormatTime(m.now())
	m.save(ctx, a)
	cause := "alert:" + a.ID
	if d, ok := deskOf(m.k); ok {
		var err error
		if what == "resolved" {
			err = d.Settle(ctx, cause, "")
		} else {
			body := strings.TrimSpace(a.Detail + " First step: " + a.First + ".")
			err = d.TellAll(ctx, dsk.Note{Cause: cause, Need: "alerts.read", Severity: deskSeverity(a.Severity), Kind: dsk.KindAlert, Module: "ALR", Title: a.Title, Body: body,
				Object: core.Object{Kind: "alert", ID: a.ID, Name: ruleByID(a.Rule).Name}})
		}
		if err != nil {
			m.k.Log.Error("alert was not told on the desktop", "err", err)
		}
	}
	if len(m.group) == 0 {
		m.groupAt = m.now()
	}
	m.group = append(m.group, told{*a, what})
}

type told struct {
	Alert
	what string
}
