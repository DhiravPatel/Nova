package svc

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// How long a service must stay alive until it counts as started. One that
// declares itself ready is believed sooner.
var (
	alive    = 30 * time.Second
	declared = 5 * time.Second
)

type controlIn struct {
	Unit string   `json:"unit"`
	Also []string `json:"also,omitempty"` // triggers that are stopped with it
}

func (in controlIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

// Result is the end of a job.
type Result struct {
	Unit  string `json:"unit"`
	State string `json:"state"`
	// Wakes are triggers that will start the stopped service again.
	Wakes  []string `json:"wakes"`
	Tested bool     `json:"tested"` // its settings were tested before
	Reset  bool     `json:"reset"`  // its count of failed starts was cleared
}

var titles = map[string]string{"start": "Starting ", "stop": "Stopping ", "restart": "Restarting ", "reload": "Reloading "}

func (m *Module) control(c *core.Ctx, in controlIn, action string) (core.JobInfo, error) {
	var none core.JobInfo
	u, effects, err := m.find(c, in.Unit, action)
	if err != nil {
		return none, err
	}
	if e := effects[action]; e.Class != "" && (action != "start" || units.Never(e.Class) || e.Class == units.Network || e.By != u.Name) {
		return none, helper.Refused(e.Class, e.By)
	}
	c.Note("unit", u.Name)
	c.Note("action", action)
	spec := core.JobSpec{Kind: "services." + action, Title: titles[action] + short(u.Name), Object: m.object(u), Locks: []string{"service:" + u.Name}}
	return m.k.Jobs.Start(c, spec, func(j *core.Job) (any, error) {
		began := time.Now()
		res, err := m.carry(j, u, in, action)
		d := core.Data{"unit": u.Name, "action": action, "ms": time.Since(began).Milliseconds(), "state": res.State}
		phase := "done"
		if err != nil {
			phase, d["error"] = "failed", fault.From(err).Code
		}
		if err := j.Record(phase, d); err != nil {
			m.k.Log.Error("the result of an action on a service is not in the audit log", "err", err)
		}
		if kind := map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[action]; kind != "" && err == nil {
			m.note(u.Name, kind, "asked", nameOf(c.Person))
		}
		if err != nil {
			return nil, err
		}
		return res, nil
	})
}

func nameOf(p *core.Person) string {
	if p == nil {
		return ""
	}
	return p.Name
}

func (m *Module) carry(j *core.Job, u *units.Unit, in controlIn, action string) (Result, error) {
	out := Result{Unit: u.Name, State: units.Off, Wakes: []string{}}
	defer m.hold()() // others see it at once, and the events are complete
	m.first(j)
	by := ""
	if j.Person != nil {
		by = j.Person.Name
	}
	m.plan(u.Name, by, action)
	ctx, cancel := context.WithTimeout(j, 5*time.Minute) // some need long to stop
	defer cancel()
	j.Step(map[string]string{"start": "Testing its settings, then starting it", "stop": "Waiting until it has finished its work", "restart": "Testing its settings, then restarting it", "reload": "Testing its settings, then handing them over"}[action])
	asked := time.Now()
	done, err := core.Call[helper.Done](j.With(ctx), j.Helper(), "svc.control", helper.Control{Unit: u.Name, Action: action, Also: in.Also})
	if err != nil {
		return out, err
	}
	out.Tested, out.Reset = done.Tested, done.Reset
	b, err := m.open(ctx)
	if err != nil {
		return out, err
	}
	defer b.Close()
	now, err := b.Get(ctx, u.Name, false)
	if errors.Is(err, units.ErrNoUnit) {
		now, err = &units.Unit{Name: u.Name, Active: "inactive", TriggeredBy: u.TriggeredBy}, nil
	}
	if err != nil {
		return out, err
	}
	if action == "stop" {
		if done.Result != "done" {
			return out, fault.New(409, "SVC-NOT-STOPPED", short(u.Name)+" did not stop: "+done.Result+".", "Look at its log.")
		}
		armed, err := readArmed(ctx, b)
		if err != nil {
			return out, err
		}
		out.State = now.State(func(n string) bool { return armed[n] })
		if out.State == units.Failed { // it ended on wish, with whatever code
			out.State = units.Off
		}
		out.Wakes = only(now.TriggeredBy, func(n string) bool { return armed[n] })
		return out, nil
	}
	if done.Result != "done" || now.Active == "failed" {
		return out, m.broken(now, asked, action)
	}
	if action == "reload" {
		out.State = now.State(nil)
		return out, nil
	}
	// Many programs die a moment after their start, so it is watched.
	first := now
	since := time.Now()
	limit := alive
	if now.Type == "notify" || now.Type == "notify-reload" || now.Type == "dbus" {
		limit = declared
	}
	j.Step("Watching whether it keeps running")
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		out.State = now.State(nil)
		if out.State == units.Done || out.State == units.Running && time.Since(since) >= limit {
			return out, nil
		}
		again := now.Restarts > first.Restarts || first.Main != 0 && now.Main != 0 && now.Main != first.Main && now.Type == "simple"
		if out.State == units.Failed || now.Sub == "auto-restart" || again || out.State == units.Off {
			if now.Type == "oneshot" && out.State == units.Off && now.Result == "success" {
				out.State = units.Done
				return out, nil
			}
			return out, m.broken(now, asked, action)
		}
		if time.Since(since) > 4*time.Minute {
			return out, m.broken(now, asked, action)
		}
		j.Progress(int64(min(time.Since(since), limit)/time.Second), int64(limit/time.Second), "seconds")
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-t.C:
		}
		n, err := b.Get(ctx, u.Name, false)
		if errors.Is(err, units.ErrNoUnit) {
			n, err = &units.Unit{Name: u.Name, Active: "inactive", Type: now.Type, Result: "success"}, nil
		}
		if err != nil {
			return out, err
		}
		now = n
	}
}

// first waits until the state from before is known, so that the change shows.
func (m *Module) first(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		l, wake := m.next()
		if l != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

// broken is SVC-02-E2 with the time, the code and the likely cause. The last
// lines come from the log, which the interface opens beside it.
func (m *Module) broken(u *units.Unit, asked time.Time, action string) *fault.Fault {
	f := fault.Spec("SVC-02-E2")
	if !u.Ended.IsZero() && u.Ended.After(asked) && u.Result != "timeout" {
		f.Message = "The service ended after " + seconds(u.Ended.Sub(asked)) + "."
	} else {
		f.Message = "The service did not become ready."
		if action == "reload" {
			f.Message = "The service did not take over its settings."
		}
	}
	f.Next = cause(u)
	return f.With("unit", u.Name).With("exitCode", u.ExitCode).With("signal", u.ExitSignal).With("since", core.FormatTime(asked)).WithDetail(ended(u))
}

func (m *Module) registerControl() {
	for action, risk := range map[string]core.Risk{"start": core.Change, "reload": core.Change, "stop": core.Disrupt, "restart": core.Disrupt} {
		a := core.Action{Name: "services." + action, Feature: "SVC-02", Risk: risk, Timeout: 30 * time.Second}
		core.Handle(m.k, a, func(c *core.Ctx, in controlIn) (core.JobInfo, error) { return m.control(c, in, action) })
	}
}

type vitalIn struct {
	Unit    string `json:"unit"`
	Action  string `json:"action,omitempty"`  // restart (the start) or reload
	Minutes int    `json:"minutes,omitempty"` // nothing: the setting
}

func (in vitalIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

type protectIn struct {
	Unit string `json:"unit"`
	On   bool   `json:"on"`
}

func (in protectIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

type changeIn struct {
	ID string `json:"id"`
}

func (m *Module) registerVital() {
	core.Handle(m.k, core.Action{Name: "services.restart-vital", Feature: "SVC-11", Timeout: 3 * time.Minute}, func(c *core.Ctx, in vitalIn) (Waiting, error) {
		if in.Action == "" {
			in.Action = "restart"
		}
		if in.Minutes == 0 {
			in.Minutes = m.k.Settings.Int(setMinutes)
		}
		if in.Minutes < 1 || in.Minutes > 10 {
			return Waiting{}, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
		}
		c.Note("action", in.Action)
		c.Note("minutes", in.Minutes)
		m.plan(in.Unit, c.Person.Name, in.Action)
		defer m.hold()()
		m.first(c)
		x, err := core.Call[safety.Change](c, c.Helper(), "svc.restart-vital", helper.Vital{Unit: in.Unit, Action: in.Action, Minutes: in.Minutes})
		m.askChanges(context.WithoutCancel(c))
		if err != nil {
			return Waiting{}, err
		}
		c.Note("change", x.ID)
		w := shown(x)
		w.Left = max(0, int(time.Until(x.Until)/time.Second))
		return w, nil
	})
	settle := func(name, op string) {
		// Neither needs a fresh identity: one keeps what was decided with it,
		// the other gives back the state from before.
		core.Handle(m.k, core.Action{Name: name, Feature: "SVC-11", Risk: core.Change, Fresh: core.No, Timeout: time.Minute}, func(c *core.Ctx, in changeIn) (Waiting, error) {
			c.Note("change", in.ID)
			x, err := core.Call[safety.Change](c, c.Helper(), op, map[string]string{"id": in.ID})
			m.askChanges(context.WithoutCancel(c))
			if err != nil {
				return Waiting{}, err
			}
			c.Note("unit", x.Object)
			c.Note("proof", x.Proof)
			return shown(x), nil
		})
	}
	settle("services.confirm", "safety.confirm")
	settle("services.take-back", "safety.return")
	core.Handle(m.k, core.Action{Name: "services.protect", Feature: "SVC-11"}, func(c *core.Ctx, in protectIn) ([]string, error) {
		c.Note("on", in.On)
		l, err := core.Call[[]string](c, c.Helper(), "svc.protect", helper.Protect{Unit: in.Unit, On: in.On})
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.chosen = slices.Clone(l)
		m.poke()
		return l, nil
	})
}
