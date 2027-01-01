package dep

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/release"
)

type EnvSetIn struct {
	App      string  `json:"app"`
	Env      string  `json:"env"`
	New      bool    `json:"new,omitempty"`
	Label    *string `json:"label,omitempty"`
	Colour   *string `json:"colour,omitempty"`
	Strict   *bool   `json:"strict,omitempty"`
	Values   *string `json:"values,omitempty"`
	Strategy *string `json:"strategy,omitempty"`
	Finish   *int    `json:"finishSec,omitempty"`
	Trial    *int    `json:"trial,omitempty"`
	Watch    *Watch  `json:"watch,omitempty"`
	Data     *string `json:"data,omitempty"`
	// Anyway confirms that this environment works with the data of another one.
	Anyway bool `json:"anyway,omitempty"`
}

func (in EnvSetIn) Object() core.Object {
	o := core.Object{Kind: "app", ID: in.App, Env: in.Env}
	if in.New {
		o.Env = "" // nobody can hold a right on what does not exist yet
	}
	return o
}

type CompareEnvIn struct {
	App string `json:"app"`
	A   string `json:"a"`
	B   string `json:"b"`
}

func (in CompareEnvIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type EnvVariable struct {
	Name string `json:"name"`
	A    string `json:"a"` // same, differs, missing, secret
	B    string `json:"b"`
}

type EnvCompared struct {
	Variables []EnvVariable `json:"variables"`
	Plan      []string      `json:"plan"`
	Release   struct {
		A *ReleaseView `json:"a,omitempty"`
		B *ReleaseView `json:"b,omitempty"`
	} `json:"release"`
}

type MaintenanceIn struct {
	App    string `json:"app"`
	Name   string `json:"name"`
	Env    string `json:"env"`
	On     bool   `json:"on"`
	Text   string `json:"text,omitempty"`
	Until  string `json:"until,omitempty"`
	People *bool  `json:"people,omitempty"`
}

func (in MaintenanceIn) Object() core.Object { return EnvIn{in.App, in.Name, in.Env}.Object() }

func (m *Module) envActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "apps.env.set", Feature: "DEP-12", Permission: "apps.manage"}, m.setEnv)
	core.Handle(k, core.Action{Name: "apps.env.compare", Feature: "DEP-12", Permission: "apps.read", Risk: core.View}, m.compareEnvs)
	core.Handle(k, core.Action{Name: "apps.env.remove", Feature: "DEP-12", Permission: "apps.manage", Risk: core.Disrupt, Timeout: 6 * time.Minute}, m.removeEnv)
	core.Handle(k, core.Action{Name: "apps.env.back", Feature: "DEP-12", Permission: "apps.manage"}, func(c *core.Ctx, in EnvIn) (*AppView, error) {
		if _, err := m.mine(c, "apps.manage", in.App, ""); err != nil {
			return nil, err
		}
		a, err := m.edit(c, in.App, func(a *App) error {
			for i := range a.Envs {
				e := &a.Envs[i]
				if e.Name == in.Env && e.Gone != "" && m.now().Before(core.ParseTime(e.Gone).Add(comesBack)) {
					e.Gone = ""
					return nil
				}
			}
			return fault.New(404, "DEP-ENV-GONE", "This environment cannot come back any more.", "Create a new one with the same name.")
		})
		if err != nil {
			return nil, err
		}
		// Its program starts with the next look; the address follows at once.
		if err := m.relead(c, in.App, in.Env); err != nil {
			k.Log.Warn("visitors of a restored environment", "err", err)
		}
		c.EmitFor("environment.changed", m.object(a, in.Env), core.Data{"app": a.Name, "env": in.Env, "change": "back"})
		return m.show(c, a), nil
	})
	core.Handle(k, core.Action{Name: "apps.maintenance", Feature: "DEP-20", Permission: "apps.deploy", Timeout: time.Minute}, m.maintenance)
}

func (m *Module) setEnv(c *core.Ctx, in EnvSetIn) (*AppView, error) {
	if _, err := m.mine(c, "apps.manage", in.App, ""); in.New && err != nil {
		return nil, err
	}
	if !in.New {
		if _, err := m.mine(c, "apps.manage", in.App, in.Env); err != nil {
			return nil, err
		}
	}
	var before map[string]any
	a, err := m.edit(c, in.App, func(a *App) error {
		if in.New {
			if !release.EnvRule.MatchString(in.Env) || in.Env == trialEnv {
				return fault.Invalid("env", "Use small letters, digits and dashes, at most 20.")
			}
			if slices.ContainsFunc(a.Envs, func(e Env) bool { return e.Name == in.Env }) {
				return fault.New(409, "DEP-ENV-TAKEN", "There is already an environment with this name, or it was removed less than a week ago.", "Choose another name, or bring the removed one back.")
			}
			if len(a.Envs) >= envsMax {
				return fault.New(409, "DEP-ENV-MANY", "An application has at most ten environments.", "Remove one that nobody uses.")
			}
			a.Envs = append(a.Envs, m.newEnv(in.Env, "", ""))
		}
		e := a.env(in.Env)
		if e == nil {
			return fault.NotFound()
		}
		before = map[string]any{"app": a.ID, "env": e.Name, "label": e.Label, "colour": e.Colour, "strict": e.Strict, "values": e.Values, "strategy": e.Strategy, "finishSec": e.Finish, "trial": e.Trial, "watch": e.Watch, "data": e.Data}
		put(&e.Label, in.Label)
		put(&e.Colour, in.Colour)
		put(&e.Strict, in.Strict)
		put(&e.Values, in.Values)
		put(&e.Strategy, in.Strategy)
		put(&e.Finish, in.Finish)
		put(&e.Trial, in.Trial)
		put(&e.Watch, in.Watch)
		if in.Data != nil && *in.Data == "shared" && e.Data != "shared" && !in.Anyway {
			return fault.New(409, "DEP-ENV-SHARED", "What is tried in “"+e.Label+"” would change the data of another environment.", "Give it a database of its own, or confirm that this is wanted.")
		}
		put(&e.Data, in.Data)
		e.Label = strings.TrimSpace(e.Label)
		e.Watch.Signs = some(e.Watch.Signs)
		return nil
	})
	if err != nil {
		return nil, err
	}
	e := a.env(in.Env)
	for n, v := range map[string]any{"strict": e.Strict, "values": e.Values, "strategy": e.Strategy, "trial": e.Trial, "watch": e.Watch, "data": e.Data} {
		if in.New || !reflect.DeepEqual(before[n], v) {
			c.Note(n, v)
		}
	}
	c.EmitFor("environment.changed", m.object(a, in.Env), core.Data{"app": a.Name, "env": in.Env, "label": e.Label, "colour": e.Colour, "change": map[bool]string{true: "new", false: "rules"}[in.New]})
	v := m.show(c, a)
	if !in.New {
		v.Before, err = json.Marshal(before)
	}
	return v, err
}

func put[T any](to *T, from *T) {
	if from != nil {
		*to = *from
	}
}

func (m *Module) compareEnvs(c *core.Ctx, in CompareEnvIn) (out EnvCompared, err error) {
	a, err := m.mine(c, "apps.read", in.App, in.A)
	if err == nil {
		_, err = m.mine(c, "apps.read", in.App, in.B)
	}
	if err != nil {
		return out, err
	}
	ps, err := m.projects()
	if err != nil {
		return out, err
	}
	x, err := ps.Now(c, a.Project, a.env(in.A).Values, a.programs())
	if err != nil {
		return out, err
	}
	y, err := ps.Now(c, a.Project, a.env(in.B).Values, a.programs())
	if err != nil {
		return out, err
	}
	names := map[string]bool{}
	for _, l := range []map[string]string{x.Values, y.Values} {
		for n := range l {
			names[n] = true
		}
	}
	for _, l := range []map[string]int{x.Secrets, y.Secrets} {
		for n := range l {
			names[n] = true
		}
	}
	out.Variables, out.Plan = []EnvVariable{}, []string{}
	for n := range names {
		v := EnvVariable{Name: n}
		va, pa := x.Values[n]
		vb, pb := y.Values[n]
		_, sa := x.Secrets[n]
		_, sb := y.Secrets[n]
		word := func(plain, secret bool) string {
			switch {
			case secret:
				return "secret"
			case !plain:
				return "missing"
			case pa && pb && va == vb:
				return "same"
			}
			return "differs"
		}
		v.A, v.B = word(pa, sa), word(pb, sb)
		out.Variables = append(out.Variables, v)
	}
	slices.SortFunc(out.Variables, func(a, b EnvVariable) int { return strings.Compare(a.Name, b.Name) })
	l := cached{}
	var ra, rb *Release
	if p := m.place(a.ID, in.A, live); p != nil {
		ra = m.from(c, l, p.Release)
	}
	if p := m.place(a.ID, in.B, live); p != nil {
		rb = m.from(c, l, p.Release)
	}
	out.Release.A, out.Release.B = m.showRelease(ra, in.A), m.showRelease(rb, in.B)
	if ra != nil && rb != nil {
		out.Plan = planDiffers(ra.Plan, rb.Plan)
	}
	return out, nil
}

// planDiffers names the fields in which two plans are not the same.
func planDiffers(a, b release.Plan) []string {
	out := []string{}
	va, vb := reflect.ValueOf(filled(a)), reflect.ValueOf(filled(b))
	for i := range va.NumField() {
		if !reflect.DeepEqual(va.Field(i).Interface(), vb.Field(i).Interface()) {
			n, _, _ := strings.Cut(va.Type().Field(i).Tag.Get("json"), ",")
			out = append(out, n)
		}
	}
	return out
}

func (m *Module) free(app, env string) error {
	if r := m.running(app, env); r != nil {
		return busy(r)
	}
	return nil
}

func (m *Module) removeEnv(c *core.Ctx, in EnvIn) (*AppView, error) {
	a, err := m.mine(c, "apps.manage", in.App, in.Env)
	if err != nil {
		return nil, err
	}
	if err := named(a, in.Name); err != nil {
		return nil, err
	}
	if err := m.free(a.ID, in.Env); err != nil {
		return nil, err
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return nil, err
	}
	m.lead(a.ID, in.Env, &dom.Served{}) // visitors leave before the program ends
	defer m.lead(a.ID, in.Env, nil)
	if err := m.relead(c, a.ID, in.Env); err != nil {
		return nil, err
	}
	e := *a.env(in.Env)
	c = c.With(context.WithoutCancel(c))
	if w := m.watchingRun(a.ID, in.Env); w != nil {
		m.watched(c, w, runDone, nil)
	}
	if err := m.dropHook(c, a, &e); err != nil {
		m.k.Log.Warn("the message address stayed at the code host", "err", err)
	}
	a, err = m.edit(c, a.ID, func(a *App) error {
		x := a.env(in.Env)
		if x == nil {
			return fault.NotFound()
		}
		x.Gone, x.Trigger = core.Now(), nil // triggers do not come back by themselves
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, p := range m.placesOf(a.ID, in.Env) {
		if err := m.halt(c, a, at.Account, p, time.Duration(e.Finish)*time.Second); err != nil {
			return nil, err
		}
		if p.State != live {
			if err := m.unplace(c, a.ID, in.Env, p.Release); err != nil {
				return nil, err
			}
		}
	}
	c.EmitFor("environment.changed", m.object(a, in.Env), core.Data{"app": a.Name, "env": in.Env, "label": e.Label, "change": "removed"})
	return m.show(c, a), nil
}

func (m *Module) maintenance(c *core.Ctx, in MaintenanceIn) (*AppView, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return nil, err
	}
	if err := named(a, in.Name); err != nil {
		return nil, err
	}
	d, ok := m.entrance()
	if !ok || len(d.AddressesOf(a.ID, in.Env)) == 0 {
		return nil, fault.Spec("DEP-20-E1")
	}
	var n *Notice
	if in.On {
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" {
			in.Text = "We are working on this site and will be back soon."
		}
		if len(in.Text) > 1000 {
			return nil, fault.Invalid("text", "Write at most 1000 letters.")
		}
		if t := core.ParseTime(in.Until); in.Until != "" && (t.IsZero() || t.Before(m.now()) || t.After(m.now().AddDate(0, 1, 0))) {
			return nil, fault.Invalid("until", "Choose a time within the next month.")
		}
		n = &Notice{Since: core.Now(), Text: in.Text, Until: in.Until, People: in.People == nil || *in.People, By: c.Person.ID}
	}
	old := a.env(in.Env).Notice
	set := func(n *Notice) error {
		var err error
		a, err = m.editEnv(c, in.App, in.Env, func(e *Env) error { e.Notice = n; return nil })
		return err
	}
	if err := set(n); err != nil {
		return nil, err
	}
	if err := m.relead(c, in.App, in.Env); err != nil {
		if back := set(old); back != nil {
			m.k.Log.Error("the notice was not taken back", "err", back)
		}
		return nil, err
	}
	c.Note("on", in.On)
	c.Note("text", in.Text)
	c.Note("until", in.Until)
	c.EmitFor("app.maintenance", m.object(a, in.Env), core.Data{"app": a.Name, "env": in.Env, "label": a.env(in.Env).Label, "on": in.On, "until": in.Until})
	return m.show(c, a), nil
}
