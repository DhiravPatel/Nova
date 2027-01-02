package aut

import (
	"context"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Nova is work of NOVA itself that another module offers, such as the clean-up
// of containers (CTR-24). It needs no shell and runs in Core.
const Nova = "nova"

// Own is what a module provides as "aut.own.<name>" for such work. Input is
// what the module has given to Keep.
type Own interface {
	// May tells whether the person may let it happen. It is asked before each
	// run, because the schedule runs with the rights of its owner.
	May(p *core.Person, input string) bool
	// Do does it once as the person of c, and ends early when c ends. says is
	// kept with the run.
	Do(c *core.Ctx, input string) (says []string, err error)
}

func (m *Module) own(w *What) (Own, bool) {
	if w.Kind != Nova {
		return nil, false
	}
	return core.Use[Own](m.k, "aut.own."+w.Source)
}

// Keep stores a new schedule for work of NOVA. The module asks first for its
// own permission, with the confirmation that this work needs: nobody is there
// when it runs. What.Command is a sentence that says what it does.
func (m *Module) Keep(c *core.Ctx, d Draft) (View, error) {
	if _, ok := m.own(&d.What); !ok || d.ID != "" || d.Project != "" {
		return View{}, fault.Invalid("what", "This work cannot be scheduled.")
	}
	return m.keepDraft(c, SaveIn{Draft: d})
}

// elsewhere refuses to make or change such work here: only its module knows
// what it means, and which confirmation it needs.
func elsewhere() *fault.Fault {
	return fault.New(409, "AUT-OWN-WORK", "What this schedule does is decided in the app where it was made.", "Make a new one there. Its times can be changed here.")
}

// does carries such work out. nil means success.
func (m *Module) does(ctx context.Context, l *live, resumed bool) *fault.Fault {
	m.mu.Lock()
	run := l.run
	m.mu.Unlock()
	d := run.draft
	end := func(says []string, f *fault.Fault) *fault.Fault {
		m.edit(l, func(r *Run) {
			if n := len(r.Attempts); n == 0 || r.Attempts[n-1].Ended != "" {
				r.Attempts = append(slices.Clip(r.Attempts), Attempt{Began: at(m.now())})
			}
			a := &r.Attempts[len(r.Attempts)-1]
			a.Ended, a.Code = at(m.now()), 0
			if f != nil {
				a.Code, a.Error = -1, f.Message
			}
			r.Ms = max(0, core.ParseTime(a.Ended).Sub(core.ParseTime(a.Began)).Milliseconds())
			r.Code, r.Last = a.Code, []string{}
			for _, t := range says {
				r.Last = append(r.Last, finder.Text(short(t)))
			}
		})
		return f
	}
	if resumed { // it ended together with Core
		return end(nil, interrupted())
	}
	s := Schedule{Draft: *d, Owner: run.Owner}
	held, _ := m.holds(ctx, s)
	if held == heldUnknown {
		return end(nil, unknownOwner())
	}
	work, ok := m.own(&d.What)
	if held == "" && !ok {
		held = HeldRights
	}
	if held != "" {
		return heldFault(held)
	}
	limit, cancel := context.WithTimeout(l.ctx, time.Duration(d.Limits.Seconds)*time.Second)
	defer cancel()
	c, err := m.k.ForPerson(limit, run.Owner, "automation.run", "AUT-01")
	if err != nil {
		return heldFault(HeldOwner)
	}
	c.Target = s.object()
	r := m.edit(l, func(r *Run) {
		now := at(m.now())
		if r.Began == "" {
			r.Began = now
		}
		r.State, r.Waits, r.Until, r.Error = Running, "", "", nil
		r.Attempts = append(slices.Clip(r.Attempts), Attempt{Began: now})
	})
	m.keepRun(ctx, r)
	says, err := work.Do(c, d.What.Input)
	switch {
	case ctx.Err() != nil:
		return nil // the next start sees a run that was cut off
	case err == nil:
		return end(says, nil)
	case l.ctx.Err() != nil:
		return end(says, interrupted())
	case limit.Err() != nil:
		f := fault.Spec("AUT-07-E1")
		f.Message, f.Next = "The job was ended after "+span(d.Limits.Seconds)+".", "Give it more time if it was only slow."
		return end(says, f)
	}
	return end(says, fault.From(err))
}
