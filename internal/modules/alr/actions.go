package alr

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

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
	// Own is the whole rule if a person wrote it.
	Own    *Own `json:"own,omitempty"`
	Change bool `json:"change"`
}

type rulesOut struct {
	Set       string    `json:"set"`       // the choice: by-label, calm, normal, strict
	Effective string    `json:"effective"` // what it means at the moment
	Rules     []ruleOut `json:"rules"`
	// Missing counts rules of the standard set that need modules which are
	// not part of this version.
	Missing int      `json:"missing"`
	Floods  floodsIn `json:"floods"`
}

type alertRef struct {
	ID string `json:"id"`
}

func (m *Module) actions() {
	k := m.k
	k.Locate("alert", m.locate)
	core.Handle(k, core.Action{Name: "alerts.overview", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, m.overview)
	core.Handle(k, core.Action{Name: "alerts.get", Feature: "ALR-04", Permission: "alerts.read", Risk: core.View}, m.get)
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
	m.respondActions()
	m.ownActions()
	m.windowActions()
	m.lifeActions()
	core.Handle(k, core.Action{Name: "alerts.rules", Feature: "ALR-01", Permission: "alerts.read", Risk: core.View}, m.rules)
	core.Handle(k, core.Action{Name: "alerts.rule.set", Feature: "ALR-01"}, m.setRule)
	core.Handle(k, core.Action{Name: "alerts.set.choose", Feature: "ALR-01"}, m.choose)
	core.Handle(k, core.Action{Name: "alerts.floods.set", Feature: "ALR-08", Permission: "alerts.manage", Risk: core.Change}, m.setFloods)
	core.Handle(k, core.Action{Name: "alerts.report", Feature: "ALR-08", Permission: "alerts.manage", Risk: core.View}, func(c *core.Ctx, _ struct{}) (report, error) { return m.report(c) })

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
func seen(c *core.Ctx, a *Alert) bool {
	return c.MayAt("alerts.read", a.Object) && (a.Need == "" || c.MayAt(a.Need, a.Object))
}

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

func (m *Module) respond(c *core.Ctx, id string, fn func(*Alert) error) (*Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.find(id)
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
	if !seen(c, a) {
		return nil, fault.NotFound()
	}
	c.Target = core.Object{Kind: "alert", ID: a.ID, Name: a.Title, Project: a.Object.Project}
	before := *a
	if err := fn(a); err != nil {
		*a = before
		return nil, err
	}
	c.Note("state", a.State)
	if d, ok := deskOf(m.k); ok && (a.State == Taken || a.State == Postponed || a.State == Closed) {
		_ = d.Settle(c, "alert:"+a.ID, c.Person.Name)
		_ = d.Settle(c, "alr.idle:"+a.ID, c.Person.Name)
	}
	m.poke()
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
	out.Effective, out.Floods = m.set(), m.floodsNow()
	whole := c.MayAll("alerts.manage")
	own := []*Rule{}
	for _, r := range m.own {
		if r.Own.Object.Project == "" && c.MayAll("alerts.read") || r.Own.Object.Project != "" && c.MayIn("alerts.read", r.Own.Object.Project) {
			own = append(own, r)
		}
	}
	slices.SortFunc(own, func(a, b *Rule) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range own {
		o := *r.Own
		x := ruleOut{ID: r.ID, Name: r.Name, Module: r.Module, Severity: r.Severity, First: r.First, On: o.On, Threshold: o.Threshold, Standard: o.Threshold, Unit: o.Unit, AfterMs: int64(o.ForSeconds) * 1000, LastAt: last[r.ID], Own: &o, Change: m.mayOwn(c, &o)}
		for _, a := range m.live {
			if a.Rule == r.ID && a.active() && seen(c, a) {
				x.Open++
			}
		}
		out.Rules = append(out.Rules, x)
	}
	for _, r := range rules {
		if !m.possible(r) {
			continue
		}
		o := m.over[r.ID]
		l, std := r.limits(out.Effective, o), r.limits(out.Effective, override{})
		x := ruleOut{ID: r.ID, Name: r.Name, Module: r.Module, Severity: r.Severity, First: r.First, On: l.on, Threshold: l.threshold, Standard: std.threshold, Changed: o != override{},
			Unit: r.Unit, Min: r.Min, Max: r.Max, AfterMs: l.after.Milliseconds(), LastAt: last[r.ID], Learning: r.ID == cpuBusy && !m.learned(), Change: whole}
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
