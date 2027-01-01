package prm

import (
	"database/sql"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Raised rights are a grant of the role Administrator that is bound to one
// session (PRM-08). Every decision asks for its end, so it stops to the second.

const elevate = "access.elevate"

type RaiseIn struct {
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason"`
}

// Object is what has to be confirmed.
func (RaiseIn) Object() core.Object {
	return core.Object{Kind: "rights", ID: "administrator", Name: "administrator rights"}
}

type Raised struct {
	ID     string `json:"id"`
	Since  string `json:"since"`
	Until  string `json:"until"`
	Reason string `json:"reason"`
}

type RaiseOut struct {
	Entitled     bool    `json:"entitled"`
	Strong       bool    `json:"strong"`
	Longest      int     `json:"longest"`
	ReasonNeeded bool    `json:"reasonNeeded"`
	Raised       *Raised `json:"raised,omitempty"`
}

func (m *Module) registerRaise() {
	core.Handle(m.k, core.Action{Name: "prm.raise.get", Feature: "PRM-08", Permission: core.SignedIn, Risk: core.View, Fresh: core.No}, m.raiseGet)
	core.Handle(m.k, core.Action{Name: "prm.raise.start", Feature: "PRM-08"}, m.raise)
	core.Handle(m.k, core.Action{Name: "prm.raise.end", Feature: "PRM-08", Permission: core.SignedIn, Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (struct{}, error) {
		return struct{}{}, m.lower(c)
	})
}

func (m *Module) reasonNeeded(c *core.Ctx) bool {
	switch m.k.Settings.String(setWhy) {
	case "always":
		return true
	case "never":
		return false
	}
	return m.iam.Server(c.Meta).Production
}

func (m *Module) raiseGet(c *core.Ctx, _ struct{}) (out RaiseOut, err error) {
	out = RaiseOut{Entitled: c.MayAll(elevate), Longest: m.k.Settings.Int(setLong), ReasonNeeded: m.reasonNeeded(c)}
	if g := c.Person.Raised(m.now()); g != nil {
		out.Raised = &Raised{g.ID, stamp(g.Since), stamp(g.Until), g.Reason}
	}
	out.Strong, err = m.iam.Strong(c, m.k.DB(), c.Person.ID)
	return out, err
}

func (m *Module) raise(c *core.Ctx, in RaiseIn) (out Raised, err error) {
	longest := m.k.Settings.Int(setLong)
	if in.Minutes < 5 || in.Minutes > longest {
		return out, fault.Invalid("minutes", "Choose at least 5 minutes and not more than the longest time of this server.").With("most", longest)
	}
	least := 0
	if m.reasonNeeded(c) {
		least = 3
	}
	reason, err := text("reason", in.Reason, least, 500)
	if err != nil {
		return out, err
	}
	strong, err := m.iam.Strong(c, m.k.DB(), c.Person.ID)
	if err != nil {
		return out, err
	}
	if !strong {
		return out, fault.New(403, "PRM-RAISE-WEAK", "Raised rights need a passkey, or a password with an authenticator app.", "Set one up on the page of your account.")
	}
	g := core.Grant{Role: "Administrator", Scope: core.Scope{Kind: core.ScopeEverything}, Since: m.now(), Until: m.now().Add(time.Duration(in.Minutes) * time.Minute), Session: c.Session.ID, By: c.Person.Name, Reason: reason}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if old := c.Person.Raised(m.now()); old != nil {
			if _, err := m.iam.EndRight(tx, old.ID, c.Person.ID, "replaced"); err != nil {
				return err
			}
		}
		g.ID, err = m.iam.Give(tx, c.Person.ID, iam.Right{Grant: g, GivenBy: c.Person.ID, Remind: "remind"})
		return err
	})
	if err != nil {
		return out, err
	}
	c.Note("minutes", in.Minutes)
	c.Note("reason", reason)
	c.Note("raised", g.ID)
	p := person(c.Person.ID, c.Person.Name)
	c.EmitFor("access.elevated", p, core.Data{"person": p.ID, "minutes": in.Minutes, "reason": reason})
	m.tellManagers(c, p.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: p, Title: p.Name + " works with raised rights until " + g.Until.Format("15:04") + " UTC.", Body: reason})
	m.k.Recheck(c, p.ID)
	return Raised{g.ID, stamp(g.Since), stamp(g.Until), reason}, nil
}

func (m *Module) lower(c *core.Ctx) error {
	g := c.Person.Raised(m.now())
	if g == nil {
		return nil // it ended by itself a moment ago
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := m.iam.EndRight(tx, g.ID, c.Person.ID, "removed")
		return err
	})
	if err != nil {
		return err
	}
	c.Note("raised", g.ID)
	m.lapsed(person(c.Person.ID, c.Person.Name), *g)
	m.k.Recheck(c, c.Person.ID)
	return nil
}

// lapsed announces the end of a grant to those who manage people and to the
// person.
func (m *Module) lapsed(p core.Object, g core.Grant) {
	d := func() core.Data { return core.Data{"person": p.ID, "role": what(g), "scope": g.Scope} }
	m.k.Emit("grant.expired", p, d())
	m.k.EmitTo(p.ID, "grant.expired", p, d())
}
