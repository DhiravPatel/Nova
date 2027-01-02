package aut

import (
	"context"
	"hash/fnv"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Order is work that another module lets a person do once, such as a step of a
// runbook. Use core.Use[*aut.Module](k, "aut") and RunAs.
type Order struct {
	// ID is new for every execution. The same one finds a running execution
	// again, so a job can go on after a restart of Core.
	ID string
	Draft
	// Lines receives the output while it is written, with secrets hidden. It
	// may be nil.
	Lines func([]unit.Line)
	// Secrets reach the work as variables. They are in no record, and hidden in
	// the output.
	Secrets map[string]string
	// Released: an administrator has approved exactly this work, so the person
	// needs no right to use a shell. Only the caller can know that.
	Released bool
}

// name keeps the trials of a person together, so that old ones can be removed.
func (o *Order) name(person string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(person))
	return "aut-" + group(h.Sum64()) + "-" + o.ID
}

func group(n uint64) string { return "once" + strconv.FormatUint(n, 36) }

// RunAs runs work as the person of c, in the same surroundings as a schedule
// and with the same limits, and returns when it is over. Only the fields What,
// Project, Name and Limits of the draft matter. The caller has asked for its
// own permission; the right to use a shell is checked here. When c ends, the
// work is stopped, except when Core itself ends.
func (m *Module) RunAs(c *core.Ctx, o Order) (worker.State, error) {
	var none worker.State
	if c.Person == nil || c.Person.Account == "" {
		return none, fault.New(409, "NO-ACCOUNT", "Your identity is not linked to a Linux account yet.", "Ask an administrator to link one.")
	}
	if o.What.Kind == Nova {
		return none, elsewhere()
	}
	if o.When == "" {
		o.When, o.Zone, o.Missed = "@daily", "UTC", missedNever
	}
	// A place for a secret looks like one. Only what stands beside it counts.
	whole := o.What.Command
	for n := range o.Secrets {
		if !unit.EnvName(n) {
			return none, fault.Invalid("vars", "This variable cannot be set here: "+n+".")
		}
		o.What.Command = regexp.MustCompile(`(?:--?[\w-]+\s+)?\S*\$`+n+`\b\S*`).ReplaceAllString(o.What.Command, "x")
	}
	if err := o.check(); err != nil {
		return none, err
	}
	o.What.Command = whole
	if o.What.Kind != Request && !o.Released && !m.k.MayAt(c.Person, shell, (&Schedule{Draft: o.Draft}).object()) {
		return none, fault.Forbidden(shell)
	}
	w, err := m.order(c, &o.Draft, nil)
	if err != nil {
		return none, err
	}
	w.Run = o.name(c.Person.ID)
	if len(o.Secrets) > 0 {
		h := unit.Hand{Env: map[string]string{}}
		if w.Hand != nil {
			h.Files, h.Hide = w.Hand.Files, slices.Clone(w.Hand.Hide)
			maps.Copy(h.Env, w.Hand.Env)
		}
		for n, v := range o.Secrets {
			h.Env[n], h.Hide = v, append(h.Hide, v)
		}
		w.Hand = &h
	}
	part := c.Worker()
	if _, err := core.Call[worker.State](c, part, "aut.start", w); err != nil {
		return none, err
	}
	free := c.With(context.WithoutCancel(c))
	if o.Lines != nil {
		reader, stop := context.WithCancel(c)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = follow.Each(c.With(reader), part, "aut.log", worker.LogIn{Run: w.Run, After: -1, Limit: 20_000}, func(x worker.LogOut) { o.Lines(x.Lines) })
		}()
		defer func() {
			select { // the last lines
			case <-done:
			case <-time.After(3 * time.Second):
			}
			stop()
			<-done
		}()
	}
	heard := time.Now()
	for {
		s, err := core.Call[worker.State](c, part, "aut.wait", worker.RunIn{Run: w.Run})
		switch {
		case m.closing():
			return none, context.Canceled
		case c.Err() != nil:
			x, cancel := context.WithTimeout(free, 30*time.Second)
			defer cancel()
			if s, err = core.Call[worker.State](free.With(x), part, "aut.stop", worker.RunIn{Run: w.Run}); err != nil {
				return none, err
			}
			return s, c.Err()
		case err != nil && time.Since(heard) < silence:
			time.Sleep(again / 4)
			continue
		case err != nil:
			return none, err
		case s.Running:
			heard = time.Now()
			continue
		}
		_, _ = core.Call[worker.KeepOut](free, part, "aut.keep", worker.KeepIn{Schedule: w.Run[4 : len(w.Run)-len(o.ID)-1], Days: 2, Bytes: 50 << 20})
		if f := judge(&o.Draft, s); f != nil {
			return s, f
		}
		return s, nil
	}
}
