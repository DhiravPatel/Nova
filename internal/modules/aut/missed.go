package aut

import (
	"context"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// missedIn names the schedules that did not run at a time between two moments,
// although it was planned, and only later or not at all. Updates asks for those
// of the last time in safe mode (UPD-06), as "aut.missed". One that is paused or
// removed has missed nothing.
func (m *Module) missedIn(ctx context.Context, from, until time.Time) ([]string, error) {
	type one struct {
		name string
		s    Schedule
		next time.Time // the first planned time after from, as far as is known today
	}
	m.mu.Lock()
	all := map[string]one{}
	for id, x := range m.all {
		if x.active() && !x.rule.Start {
			all[id] = one{x.s.Name, x.s, x.rule.Next(from.Add(-time.Second), x.zone)}
		}
	}
	m.mu.Unlock()
	out := []string{}
	for id, x := range all {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := m.firstAfter(ctx, id, from, time.Duration(x.s.Spread)*time.Second)
		if err != nil {
			return nil, err
		}
		// One record stands for several times and carries the last of them, so
		// the first one is looked up in the plan.
		if r == nil || r.State != Missed && !r.Late {
			continue
		}
		if t := core.ParseTime(r.Planned); !t.After(until) || !x.next.IsZero() && !x.next.Add(delay(&x.s, x.next)).After(until) {
			out = append(out, x.name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// firstAfter is the first record of a planned time that was due after t.
func (m *Module) firstAfter(ctx context.Context, schedule string, t time.Time, spread time.Duration) (*Run, error) {
	l, err := m.runs(ctx, `WHERE schedule=? AND planned >= ? AND state <> 'skipped' AND (began = '' OR began >= ?) ORDER BY planned LIMIT 50`, schedule, at(t.Add(-spread)), at(t))
	if i := slices.IndexFunc(l, func(r Run) bool { return r.Counts }); i >= 0 { // not one that a person started
		return &l[i], err
	}
	return nil, err
}
