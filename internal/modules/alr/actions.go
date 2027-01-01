package alr

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/rpc"
)

type overview struct {
	Open     []*Alert `json:"open"`    // open, taken and postponed, the worst first
	Recent   []*Alert `json:"recent"`  // resolved and closed
	Outside  bool     `json:"outside"` // somebody can be reached away from the desktop
	LastTest string   `json:"lastTest,omitempty"`
	// Reminder is shown until a channel is proven (ALR-01-E1).
	Reminder *fault.Fault `json:"reminder,omitempty"`
}

type ruleOut struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Module    string  `json:"module"`
	Severity  string  `json:"severity"`
	First     string  `json:"first"`
	On        bool    `json:"on"`
	Threshold float64 `json:"threshold"`
	Standard  float64 `json:"standard"` // threshold of the chosen set
	Changed   bool    `json:"changed"`
	Unit      string  `json:"unit"`
	Min       float64 `json:"min"`
	Max       float64 `json:"max"`
	AfterMs   int64   `json:"afterMs"`
	Learning  bool    `json:"learning"` // waits for a week of experience
	LastAt    string  `json:"lastAt,omitempty"`
	Open      int     `json:"open"`
}

type rulesOut struct {
	Set       string    `json:"set"`       // the choice: by-label, calm, normal, strict
	Effective string    `json:"effective"` // what it means at the moment
	Rules     []ruleOut `json:"rules"`
	// Missing counts rules of the standard set that need modules which are
	// not part of this version.
	Missing int `json:"missing"`
}

type alertRef struct {
	ID string `json:"id"`
}

func (m *Module) actions() {
	k := m.k
	k.Locate("alert", m.locate)
	core.Handle(k, core.Action{Name: "alerts.overview", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, m.overview)
	core.Handle(k, core.Action{Name: "alerts.get", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, m.get)
	core.Stream(k, core.Action{Name: "alerts", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
		ch := make(chan struct{}, 1)
		m.wmu.Lock()
		m.watchers[ch] = struct{}{}
		m.wmu.Unlock()
		defer func() { m.wmu.Lock(); delete(m.watchers, ch); m.wmu.Unlock() }()
		for {
			if err := s.Send(m.counts(c)); err != nil {
				return err
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-ch:
			}
			select { // many changes at once are one message
			case <-c.Done():
				return c.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	respond := func(name string) core.Action {
		return core.Action{Name: name, Feature: "ALR-05", Permission: "alerts.respond", Risk: core.Change}
	}
	core.Handle(k, respond("alerts.take"), func(c *core.Ctx, in alertRef) (*Alert, error) {
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.State == Taken {
				h := fault.Spec("ALR-05-E1").WithStatus(409).With("by", a.By)
				h.Message = a.By + " has already taken this."
				return h
			}
			a.By = c.Person.Name
			return m.change(c, a, Taken, c.Person.Name, "")
		})
	})
	core.Handle(k, respond("alerts.postpone"), func(c *core.Ctx, in struct {
		ID      string `json:"id"`
		Minutes int    `json:"minutes"`
	}) (*Alert, error) {
		if in.Minutes < 15 || in.Minutes > 7*24*60 {
			return nil, fault.Invalid("minutes", "Choose a time between 15 minutes and 7 days.")
		}
		return m.respond(c, in.ID, func(a *Alert) error {
			a.Until, a.postponedA = core.FormatTime(m.now().Add(time.Duration(in.Minutes)*time.Minute)), a.Value
			c.Note("minutes", in.Minutes)
			return m.change(c, a, Postponed, c.Person.Name, "")
		})
	})
	core.Handle(k, respond("alerts.close"), func(c *core.Ctx, in struct {
		ID   string `json:"id"`
		Note string `json:"note"`
	}) (*Alert, error) {
		in.Note = strings.TrimSpace(in.Note)
		if utf8.RuneCountInString(in.Note) > 2000 {
			return nil, fault.Invalid("note", "Write at most 2,000 characters.")
		}
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.active() {
				return fault.New(409, "ALR-STATE", "The cause of this alert is still there, so it cannot be closed.", "Take it or postpone it. It ends by itself when the cause is gone.")
			}
			a.Note, a.Closed = in.Note, core.FormatTime(m.now())
			return m.change(c, a, Closed, c.Person.Name, in.Note)
		})
	})
	core.Handle(k, core.Action{Name: "alerts.rules", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, m.rules)
	core.Handle(k, core.Action{Name: "alerts.rule.set", Feature: "ALR-01"}, m.setRule)
	core.Handle(k, core.Action{Name: "alerts.set.choose", Feature: "ALR-01"}, m.choose)

	// The specification asks for a fresh proof of identity here, although the
	// class is only Change: a channel is a way for data to leave the server.
	ch := func(name string, fresh core.Tri) core.Action {
		return core.Action{Name: name, Feature: "ALR-03", Fresh: fresh, Timeout: 40 * time.Second}
	}
	core.Handle(k, core.Action{Name: "alerts.channels", Feature: "ALR-03", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]*Channel, error) {
		l, err := m.channels(c, `WHERE removed_at='' ORDER BY created_at`)
		for _, x := range l {
			m.shown(c, x)
		}
		return l, err
	})
	core.Handle(k, core.Action{Name: "alerts.deliveries", Feature: "ALR-03", Risk: core.View}, func(c *core.Ctx, in struct {
		Channel string `json:"channel"`
	}) ([]delivery, error) {
		return m.deliveries(c, `WHERE channel=? ORDER BY at DESC LIMIT 100`, in.Channel)
	})
	core.Handle(k, ch("alerts.channel.save", core.Yes), m.saveChannel)
	core.Handle(k, ch("alerts.channel.test", core.No), m.test)
	core.Handle(k, ch("alerts.channel.confirm", core.No), m.confirm)
	core.Handle(k, ch("alerts.channel.remove", core.Yes), m.remove)
	core.Handle(k, ch("alerts.channel.restore", core.No), m.restore)
	m.search()
}

// seen tells whether an alert is about something that the person may know of.
func seen(c *core.Ctx, a *Alert) bool { return c.MayAt("alerts.read", a.Object) }

// locate gives an alert the place of what it is about.
func (m *Module) locate(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
	at := core.Object{Kind: "alert", ID: o.ID}
	m.mu.Lock()
	for _, a := range m.live {
		if a.ID == o.ID {
			at.Name, at.Project = a.Title, a.Object.Project
		}
	}
	m.mu.Unlock()
	if at.Name == "" {
		l, err := m.alerts(ctx, `WHERE id=?`, o.ID)
		if err != nil || len(l) != 1 {
			return nil, false
		}
		at.Name, at.Project = l[0].Title, l[0].Object.Project
	}
	return []core.Object{at}, true
}

func (m *Module) counts(c *core.Ctx) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	open, critical := 0, 0
	for _, a := range m.live {
		if a.State == Open && seen(c, a) {
			open++
			if a.Severity == Critical {
				critical++
			}
		}
	}
	return map[string]any{"open": open, "critical": critical}
}

func (m *Module) overview(c *core.Ctx, _ struct{}) (overview, error) {
	o := overview{Open: []*Alert{}}
	m.mu.Lock()
	for _, a := range m.live {
		if a.active() && seen(c, a) {
			x := *a
			o.Open = append(o.Open, &x)
		}
	}
	m.mu.Unlock()
	order := map[string]int{Open: 0, Taken: 1, Postponed: 2}
	slices.SortFunc(o.Open, func(a, b *Alert) int {
		if a.State != b.State {
			return order[a.State] - order[b.State]
		}
		if a.Severity != b.Severity {
			return severityRank(b.Severity) - severityRank(a.Severity)
		}
		return strings.Compare(b.Opened, a.Opened)
	})
	var err error
	if o.Recent, err = m.alerts(c, `WHERE state IN ('resolved','closed') ORDER BY resolved_at DESC LIMIT 100`); err != nil {
		return o, err
	}
	o.Recent = slices.DeleteFunc(o.Recent, func(a *Alert) bool { return !seen(c, a) })
	if o.Outside = m.reachable(c); !o.Outside {
		o.Reminder = fault.Spec("ALR-01-E1")
	}
	_ = m.k.DB().QueryRowContext(c, `SELECT coalesce(max(tested_at),'') FROM alr_channel WHERE removed_at='' AND proven_at<>''`).Scan(&o.LastTest)
	return o, nil
}

type step struct {
	At     string `json:"at"`
	Before string `json:"before"`
	After  string `json:"after"`
	Person string `json:"person,omitempty"`
	Note   string `json:"note,omitempty"`
}

type detail struct {
	*Alert
	History []step   `json:"history"`
	Earlier []*Alert `json:"earlier"` // of the same rule and object, with their notes
}

func (m *Module) get(c *core.Ctx, in alertRef) (detail, error) {
	d := detail{History: []step{}}
	m.mu.Lock()
	for _, a := range m.live {
		if a.ID == in.ID {
			x := *a
			d.Alert = &x
		}
	}
	m.mu.Unlock()
	if d.Alert == nil {
		l, err := m.alerts(c, `WHERE id=?`, in.ID)
		if err != nil {
			return d, err
		}
		if len(l) == 0 {
			return d, fault.NotFound()
		}
		d.Alert = l[0]
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT at,before,after,person,note FROM alr_history WHERE alert=? ORDER BY id`, in.ID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var s step
		if err := rows.Scan(&s.At, &s.Before, &s.After, &s.Person, &s.Note); err != nil {
			return d, err
		}
		d.History = append(d.History, s)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	l, err := m.alerts(c, `WHERE rule=? AND id<>? ORDER BY opened_at DESC LIMIT 200`, d.Rule, in.ID)
	d.Earlier = []*Alert{}
	for _, a := range l {
		if a.Object.ID == d.Object.ID && seen(c, a) && len(d.Earlier) < 10 {
			d.Earlier = append(d.Earlier, a)
		}
	}
	return d, err
}

func (m *Module) respond(c *core.Ctx, id string, fn func(*Alert) error) (*Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var a *Alert
	for _, x := range m.live {
		if x.ID == id {
			a = x
		}
	}
	if a == nil {
		l, err := m.alerts(c, `WHERE id=?`, id)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, fault.NotFound()
		}
		a = l[0]
	}
	c.Target = core.Object{Kind: "alert", ID: a.ID, Name: a.Title}
	before := *a
	if err := fn(a); err != nil {
		*a = before
		return nil, err
	}
	c.Note("state", a.State)
	if a.State == Taken || a.State == Postponed {
		if a.State == Taken {
			c.Emit("alert.acknowledged", core.Data{"note": a.Note})
		}
		if d, ok := deskOf(m.k); ok {
			_ = d.Settle(c, "alert:"+a.ID, c.Person.Name)
		}
	}
	x := *a
	return &x, nil
}

func (m *Module) rules(c *core.Ctx, _ struct{}) (rulesOut, error) {
	out := rulesOut{Set: m.k.Settings.String("alr.rule-set"), Rules: []ruleOut{}}
	last := map[string]string{}
	rows, err := m.k.DB().QueryContext(c, `SELECT rule, max(opened_at) FROM alr_alert GROUP BY rule`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r, at string
		if err := rows.Scan(&r, &at); err != nil {
			return out, err
		}
		last[r] = at
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out.Effective = m.set()
	for _, r := range rules {
		if !m.possible(r) {
			continue
		}
		o := m.over[r.ID]
		l, std := r.limits(out.Effective, o), r.limits(out.Effective, override{})
		x := ruleOut{ID: r.ID, Name: r.Name, Module: r.Module, Severity: r.Severity, First: r.First, On: l.on, Threshold: l.threshold, Standard: std.threshold, Changed: o != override{},
			Unit: r.Unit, Min: r.Min, Max: r.Max, AfterMs: l.after.Milliseconds(), LastAt: last[r.ID], Learning: r.ID == cpuBusy && !m.learned()}
		for _, a := range m.live {
			if a.Rule == r.ID && a.active() && seen(c, a) {
				x.Open++
			}
		}
		out.Rules = append(out.Rules, x)
	}
	for _, r := range catalogIDs() {
		if !slices.ContainsFunc(out.Rules, func(x ruleOut) bool { return x.ID == r }) {
			out.Missing++
		}
	}
	return out, rows.Err()
}

type ruleIn struct {
	ID string `json:"id"`
	On bool   `json:"on"`
	// Threshold 0 means the value of the set.
	Threshold float64 `json:"threshold"`
}

func (i ruleIn) Object() core.Object {
	o := core.Object{Kind: "alert-rule", ID: i.ID, Name: i.ID}
	if r := ruleByID(i.ID); r != nil {
		o.Name = r.Name
	}
	return o
}

// setRule returns what was there before, so that it can be taken back.
func (m *Module) setRule(c *core.Ctx, in ruleIn) (map[string]ruleIn, error) {
	r := ruleByID(in.ID)
	if r == nil {
		return nil, fault.NotFound()
	}
	if in.Threshold != 0 && (r.Max == 0 || math.IsNaN(in.Threshold) || in.Threshold < r.Min || in.Threshold > r.Max) {
		return nil, fault.Invalid("threshold", fmt.Sprintf("Enter a number from %g to %g.", r.Min, max(r.Max, r.Min)))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.over[r.ID]
	before := ruleIn{ID: r.ID, On: !o.off, Threshold: o.threshold}
	n := override{off: !in.On, threshold: in.Threshold}
	var err error
	if n == (override{}) {
		_, err = m.k.Records.Exec(c, `DELETE FROM alr_rule WHERE id=?`, r.ID)
	} else {
		_, err = m.k.Records.Exec(c, `INSERT INTO alr_rule VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET off=excluded.off, threshold=excluded.threshold, changed_at=excluded.changed_at, changed_by=excluded.changed_by`,
			r.ID, n.off, n.threshold, core.FormatTime(m.now()), c.Person.ID)
	}
	if err != nil {
		return nil, err
	}
	m.over[r.ID] = n
	c.Note("before", before)
	c.Note("after", in)
	c.Emit("alert.rule-changed", core.Data{"on": in.On, "threshold": in.Threshold})
	m.poke()
	m.changed()
	return map[string]ruleIn{"before": before}, nil
}

func (m *Module) choose(c *core.Ctx, in struct {
	Set string `json:"set"`
}) (map[string]string, error) {
	c.Target = core.Object{Kind: "alert-rule", ID: "set", Name: "Standard rules"}
	old, err := m.k.Settings.Set(c, c.Person.ID, "", "alr.rule-set", in.Set)
	if err != nil {
		return nil, fault.Invalid("set", "Choose calm, normal or strict.")
	}
	c.Note("before", old)
	c.Note("after", in.Set)
	c.Emit("alert.rule-changed", core.Data{"set": in.Set})
	m.changed()
	return map[string]string{"before": old.(string)}, nil
}

func deskOf(k *core.Kernel) (*dsk.Desk, bool) { return core.Use[*dsk.Desk](k, "desk") }

func catalogIDs() []string {
	out := make([]string, len(catalog.AlertRules))
	for i, r := range catalog.AlertRules {
		out[i] = r.ID
	}
	return out
}

// learned tells whether a week of experience with the load exists.
func (m *Module) learned() bool {
	if m.mon == nil {
		return false
	}
	_, ok := m.mon.Usual(meter.CPU)
	return ok
}
