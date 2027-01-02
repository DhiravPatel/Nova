package prj

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// follow keeps the states of all parts of one account current while anything
// runs there. Without running parts nobody asks and the worker may end.
func (m *Module) follow(person, account string) {
	m.mu.Lock()
	if m.followed[account] {
		m.mu.Unlock()
		return
	}
	m.followed[account] = true
	m.mu.Unlock()
	m.k.Go(func(ctx context.Context) {
		defer func() {
			m.mu.Lock()
			delete(m.followed, account)
			m.mu.Unlock()
			// Something may have started in the last moment.
			if ctx.Err() == nil && len(m.list(func(p *Project) bool { return p.Account == account && p.live() })) > 0 {
				time.AfterFunc(time.Second, func() { m.follow(person, account) })
			}
		}()
		for tries := 0; ctx.Err() == nil && tries < 5; tries++ {
			c, err := m.k.ForPerson(ctx, person, "projects.watch", "PRJ-04")
			if err == nil {
				err = follow.Each(c, c.Worker(), "prj.watch", prj.WatchIn{UntilIdle: true}, func(x prj.WatchMsg) {
					tries = 0
					m.states(ctx, account, x.States)
				})
			}
			if err == nil {
				return
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(tries+1) * 2 * time.Second):
			}
		}
	})
}

// states takes over what the worker sees.
func (m *Module) states(ctx context.Context, account string, all []prj.State) {
	by := map[string][]prj.State{}
	for _, s := range all {
		by[s.Project] = append(by[s.Project], s)
	}
	for _, p := range m.list(func(p *Project) bool { return p.Account == account }) {
		if m.update(ctx, p.ID, by[p.ID]) {
			m.settle(ctx, p.ID)
		}
	}
}

// update stores the states of one project in memory and reports a change.
func (m *Module) update(ctx context.Context, id string, l []prj.State) bool {
	changed := false
	real := map[string]int{}
	m.mu.Lock()
	if p := m.all[id]; p != nil {
		for i := range p.Parts {
			x := &p.Parts[i]
			j := slices.IndexFunc(l, func(s prj.State) bool { return s.Part == x.ID })
			var now *prj.State
			if j >= 0 && l[j].Phase != "" {
				now = &l[j]
			}
			if !reflect.DeepEqual(x.Now, now) {
				x.Now, changed = now, true
			}
			// A program that ignores its variable: the real port is written down.
			if now != nil && now.Phase == unit.Ready && x.Port && now.Port > 0 {
				want := now.Port
				if want == x.Number {
					want = 0
				}
				if want != x.Real {
					real[x.ID] = want
				}
			}
		}
	}
	m.mu.Unlock()
	if len(real) > 0 {
		_ = m.change(ctx, func(tx *sql.Tx) error {
			for part, port := range real {
				if _, err := tx.Exec(`UPDATE prj_parts SET real_port=? WHERE project=? AND id=?`, port, id, part); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if changed {
		m.tell()
	}
	return changed
}

// settle brings the state of a project in line with its parts.
func (m *Module) settle(ctx context.Context, id string) {
	p := m.get(id)
	m.mu.RLock()
	busy := m.starting[id] != nil
	m.mu.RUnlock()
	if p == nil || busy || p.State == creating || p.State == incomplete || p.State == archived {
		return
	}
	wanted, good, live, failed := 0, 0, 0, (*prj.State)(nil)
	for _, x := range p.Parts {
		if x.Now != nil && x.Now.Running() {
			live++
			if x.Wanted && x.Now.Phase == unit.Ready {
				good++
			}
		} else if x.Wanted && x.Now != nil {
			failed = x.Now
		}
		if x.Wanted {
			wanted++
		}
	}
	next := p.State
	switch {
	case live == 0:
		next = ready
	case good == wanted:
		next = running
	case failed != nil || p.State == running:
		next = degraded
	}
	if next == p.State {
		return
	}
	if err := m.become(ctx, id, next, p.Missing); err != nil {
		m.k.Log.Warn("a project could not change its state", "project", id, "err", err)
		return
	}
	if next == ready && failed != nil && wanted > 0 {
		// Nobody has stopped it.
		m.want(ctx, id, nil, false)
		o := p.object()
		m.k.EmitTo(p.Person, "project.stopped", o, core.Data{"parts": []string{failed.Part}, "reason": failed.Reason})
		_ = m.k.Audit.System(ctx, "projects.stop", "PRJ-04", o, core.Data{"part": failed.Part, "reason": failed.Reason, "code": failed.Code})
	}
}

// want remembers which parts a person has started. nil means all.
func (m *Module) want(ctx context.Context, id string, parts []string, on bool) {
	err := m.change(ctx, func(tx *sql.Tx) error {
		if parts == nil {
			_, err := tx.Exec(`UPDATE prj_parts SET wanted=? WHERE project=?`, on, id)
			return err
		}
		for _, x := range parts {
			if _, err := tx.Exec(`UPDATE prj_parts SET wanted=? WHERE project=? AND id=?`, on, id, x); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.k.Log.Error("the parts of a project could not be stored", "err", err)
	}
}

// refresh asks the worker once, for example after a start.
func (m *Module) refresh(c *core.Ctx, id string) error {
	l, err := core.Call[[]prj.State](c, c.Worker(), "prj.states", prj.PartIn{Project: id})
	if err != nil {
		return err
	}
	m.update(c, id, l)
	m.settle(c, id)
	return nil
}

// resume looks after a restart of Core or of the server what still runs.
func (m *Module) resume(ctx context.Context) error {
	if err := m.load(ctx); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range m.list(func(*Project) bool { return true }) {
		if p.State == creating {
			// The job that made it is gone.
			_ = m.become(ctx, p.ID, incomplete, "dependencies")
		}
		busy := slices.ContainsFunc(p.Parts, func(x Part) bool { return x.Wanted })
		if !busy || seen[p.Account] {
			continue
		}
		seen[p.Account] = true
		person, account := p.Person, p.Account
		m.k.Go(func(ctx context.Context) { m.awake(ctx, person, account) })
	}
	return nil
}

func (m *Module) awake(ctx context.Context, person, account string) {
	for wait := time.Second; ctx.Err() == nil && wait < 2*time.Minute; wait *= 2 {
		c, err := m.k.ForPerson(ctx, person, "projects.start", "PRJ-04")
		var l []prj.State
		if err == nil {
			l, err = core.Call[[]prj.State](c, c.Worker(), "prj.states", prj.PartIn{})
		}
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			continue
		}
		again := []*Project{}
		for _, p := range m.list(func(p *Project) bool { return p.Account == account }) {
			for _, x := range p.Parts {
				j := slices.IndexFunc(l, func(s prj.State) bool { return s.Project == p.ID && s.Part == x.ID })
				if x.Wanted && (p.AutoStart || m.k.Settings.Bool(setBoot)) && j >= 0 && l[j].Reason == unit.ByLoss {
					again = append(again, p)
					break
				}
			}
		}
		m.states(ctx, account, l)
		// After a restart of the server, only what the person has asked for.
		for _, p := range again {
			o, err := m.k.ForPerson(ctx, p.Person, "projects.start", "PRJ-04")
			if err != nil {
				continue
			}
			if _, err := m.launch(o, p, how{}); err != nil {
				m.k.Log.Warn("a project did not start with the server", "project", p.ID, "err", err)
			}
		}
		if slices.ContainsFunc(l, prj.State.Running) {
			m.follow(person, account)
		}
		return
	}
}

// ---- Watchers --------------------------------------------------------------

func (m *Module) tell() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.ears {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Module) listen() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.ears[ch] = true
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.ears, ch)
		m.mu.Unlock()
	}
}
