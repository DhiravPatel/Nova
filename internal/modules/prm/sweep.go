package prm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Every decision looks at the clock itself, so nothing here is needed for a
// right to end in time. The sweep writes the end down, tells everybody and
// closes what has nothing left.

const (
	sweepEvery = 30 * time.Second
	ahead      = 24 * time.Hour
)

func (m *Module) sweep(ctx context.Context) {
	if err := errors.Join(m.expireRights(ctx), m.remind(ctx), m.expireInvitations(ctx), m.expireOffers(ctx), m.expireRequests(ctx)); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("ends of access could not be written down completely", "err", err)
	}
}

func (m *Module) expireRights(ctx context.Context) error {
	l, err := m.iam.Rights(ctx, m.k.DB(), `WHERE ended_at = '' AND until <> '' AND until <= ? ORDER BY until, id`, core.FormatTime(m.now()))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, g := range l {
		ended := false
		err := m.k.Tx(ctx, func(tx *sql.Tx) (err error) {
			ended, err = m.iam.EndRight(tx, g.ID, "", "expired")
			return err
		})
		if err != nil {
			return err
		}
		if !ended {
			continue
		}
		p, err := m.iam.Person(ctx, g.Person)
		if err != nil {
			return err
		}
		o := person(p.ID, p.Name)
		c := m.k.System(ctx, "prm.access.expire", "PRM-06")
		c.Target = o
		d := core.Data{"access": g.ID, "before": what(g.Grant), "scope": g.Scope, "until": stamp(g.Until)}
		if g.Session != "" {
			c.Action.Name, c.Action.Feature = "prm.raise.expire", "PRM-08"
			d = core.Data{"raised": g.ID, "reason": g.Reason, "since": stamp(g.Since), "until": stamp(g.Until)}
		}
		if err := c.Record("done", d); err != nil {
			m.k.Log.Error("the end of a right could not be recorded", "err", err)
		}
		m.lapsed(o, g.Grant)
		m.k.Recheck(ctx, p.ID)
		if g.Session == "" && p.State == "active" {
			seen[p.ID] = true
			m.tellExpired(ctx, p, g)
		}
	}
	for id := range seen {
		if err := m.nothingLeft(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// tellExpired says that access has ended and what is still running (PRM-06-E2).
func (m *Module) tellExpired(ctx context.Context, p *core.Person, g iam.Right) {
	jobs, err := m.k.Jobs.List(ctx, `ORDER BY rowid DESC LIMIT 500`)
	if err != nil {
		m.k.Log.Warn("running jobs could not be listed", "err", err)
	}
	n := 0
	for _, j := range jobs {
		if j.Person == p.ID && j.EndedAt == "" {
			n++
		}
	}
	name := what(g.Grant)
	if g.Scope.Name != "" {
		name += " (" + g.Scope.Name + ")"
	}
	yours := dsk.Note{Kind: dsk.KindNews, Severity: dsk.Warning, Object: person(p.ID, p.Name), Title: "Your access has ended: " + name}
	theirs := dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: person(p.ID, p.Name), Title: "The access of " + p.Name + " has ended: " + name}
	switch {
	case n == 1:
		yours.Body, theirs.Body = "One of your jobs is still running and will finish.", "One of their jobs is still running and will finish."
	case n > 1:
		yours.Body, theirs.Body = fmt.Sprintf("%d of your jobs are still running and will finish.", n), fmt.Sprintf("%d of their jobs are still running and will finish.", n)
	}
	m.tell(ctx, p.ID, yours)
	m.tellManagers(ctx, p.ID, theirs)
}

// nothingLeft suspends an identity whose last right has ended.
func (m *Module) nothingLeft(ctx context.Context, id string) error {
	l, err := m.rightsOf(ctx, id)
	if err != nil || len(l[id]) > 0 {
		return err
	}
	p, err := m.iam.Person(ctx, id)
	if err != nil || p.State != "active" {
		return err
	}
	n, err := m.iam.Suspend(ctx, id)
	if err != nil {
		return err
	}
	c := m.k.System(ctx, "prm.person.suspend", "PRM-06")
	c.Target = person(p.ID, p.Name)
	d := core.Data{"sessions": n, "reason": "no right is left", "locked": true}
	if err := m.lock(c, p.Account, p.ID); err != nil {
		m.k.Log.Error("the Linux account of a person could not be locked", "account", p.Account, "err", err)
		d["locked"] = false
	}
	if err := c.Record("done", d); err != nil {
		m.k.Log.Error("a suspension could not be recorded", "err", err)
	}
	m.k.Emit("person.role-changed", c.Target, core.Data{"person": p.ID, "before": "active", "after": "suspended", "change": "suspended", "by": ""})
	return nil
}

// remind tells both sides one day before the end. Whoever got a right for
// less than two days still knows it.
func (m *Module) remind(ctx context.Context) error {
	now := m.now()
	l, err := m.iam.Rights(ctx, m.k.DB(), `WHERE ended_at = '' AND session = '' AND reminded = '' AND until > ? AND until <= ? ORDER BY until, id`, core.FormatTime(now), core.FormatTime(now.Add(ahead)))
	if err != nil {
		return err
	}
	for _, g := range l {
		if err := m.iam.Reminded(ctx, g.ID); err != nil {
			return err
		}
		if g.Until.Sub(g.Since) < 2*ahead {
			continue
		}
		p, err := m.iam.Person(ctx, g.Person)
		if err != nil {
			return err
		}
		n := dsk.Note{Cause: "ends:" + g.ID, Kind: dsk.KindNews, Severity: dsk.Warning, Object: person(p.ID, p.Name)}
		mine := n
		mine.Title = "Your access ends within a day: " + what(g.Grant)
		n.Title = "The access of " + p.Name + " ends within a day: " + what(g.Grant)
		if g.Remind == "offer" {
			mine.Body, n.Body = "You can ask for more time in People.", "You can give more time in People."
		}
		m.tell(ctx, p.ID, mine)
		m.tellManagers(ctx, p.ID, n)
	}
	return nil
}

func (m *Module) expireInvitations(ctx context.Context) error {
	l, err := invitations(ctx, m.k.DB(), `WHERE state = 'open' AND until <= ?`, core.FormatTime(m.now()))
	if err != nil {
		return err
	}
	for _, i := range l {
		ended := false
		err := m.k.Tx(ctx, func(tx *sql.Tx) (err error) {
			ended, err = over(tx, i, "expired", m.now())
			return err
		})
		if err != nil {
			return err
		}
		if ended {
			m.k.Emit("person.invited", i.object(), core.Data{"role": i.Role, "scope": i.Scope, "until": i.Until, "change": "expired"})
			m.settle(ctx, "invite:"+i.ID, "")
			m.tell(ctx, i.giver, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: i.object(), Title: "The invitation for " + i.Name + " has expired.", Body: "You can create a new link in People."})
		}
	}
	return nil
}
