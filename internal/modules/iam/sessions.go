package iam

import (
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

type SessionsIn struct {
	Person string `json:"person,omitempty"` // empty: one's own
}

type SessionOut struct {
	ID        string `json:"id"`
	Device    string `json:"device"`
	Method    string `json:"method"`
	IP        string `json:"ip"`
	Mode      string `json:"mode"`
	StartedAt string `json:"startedAt"`
	SeenAt    string `json:"seenAt"`
	EndsAt    string `json:"endsAt"` // without further activity
	Current   bool   `json:"current"`
	Locked    bool   `json:"locked"`
	Display   bool   `json:"display"` // it only shows things
}

type EndIn struct {
	What   string `json:"what"`             // one, others or all
	ID     string `json:"id,omitempty"`     // for one
	Name   string `json:"name,omitempty"`   // device as the list shows it, for one
	Person string `json:"person,omitempty"` // empty: one's own
	Reason string `json:"reason,omitempty"`
}

// Object is what the question names.
func (i EndIn) Object() core.Object {
	switch i.What {
	case "one":
		return core.Object{Kind: "session", ID: i.ID, Name: i.Name}
	case "others":
		return core.Object{Kind: "session", ID: i.Person, Name: "all other sessions"}
	}
	return core.Object{Kind: "session", ID: i.Person, Name: "all sessions"}
}

type EndOut struct {
	Ended int `json:"ended"`
}

func (m *Module) registerSessions() {
	core.Handle(m.k, core.Action{Name: "iam.sessions.list", Feature: "IAM-06", Permission: core.SignedIn, Risk: core.View}, m.sessions)
	core.Handle(m.k, core.Action{Name: "iam.sessions.end", Feature: "IAM-06", Permission: core.SignedIn}, m.endSessions)
	// Signing out interrupts nothing that somebody else could miss, so it
	// asks no question.
	core.Handle(m.k, core.Action{Name: "iam.signOut", Feature: "IAM-06", Permission: core.SignedIn, Risk: core.Change, WhenLocked: true}, func(c *core.Ctx, _ empty) (empty, error) {
		c.ClearSession()
		_, err := m.end(c, ending{only: c.Session.ID, reason: "sign-out", by: c.Person.ID, byName: c.Person.Name})
		return empty{}, err
	})
}

// whose returns the person whose sessions are meant and checks the right to
// look at them, or to end them.
func (m *Module) whose(c *core.Ctx, id string, change bool) (*core.Person, error) {
	if id == "" || id == c.Person.ID {
		return c.Person, nil
	}
	if !c.Can(manage) {
		return nil, fault.NotFound()
	}
	p, err := m.Person(c, id)
	if err != nil {
		return nil, err
	}
	if change && rank(p) < rank(c.Person) {
		return nil, fault.Spec("IAM-06-E2").WithStatus(403)
	}
	return p, nil
}

func (m *Module) sessions(c *core.Ctx, in SessionsIn) ([]SessionOut, error) {
	p, err := m.whose(c, in.Person, false)
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT id, device, method, ip, mode, stay, created_at, seen_at, state, born, active, display FROM iam_session WHERE person = ? AND state <> 'ended' ORDER BY seen_at DESC, id`, p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionOut{}
	for rows.Next() {
		var s SessionOut
		var r row
		var born, active int64
		if err := rows.Scan(&s.ID, &s.Device, &s.Method, &s.IP, &s.Mode, &r.stay, &s.StartedAt, &s.SeenAt, &r.state, &born, &active, &s.Display); err != nil {
			return nil, err
		}
		r.mode, r.display, r.roles = s.Mode, s.Display, p.Roles
		r.times(born, active, s.StartedAt, s.SeenAt)
		if m.over(&r, m.steady()) != "" {
			continue
		}
		s.EndsAt, s.Current, s.Locked = m.wallOf(m.endOf(&r)), s.ID == c.Session.ID, r.state == "locked"
		out = append(out, s)
	}
	return out, rows.Err()
}

func (m *Module) endSessions(c *core.Ctx, in EndIn) (out EndOut, err error) {
	reason := strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(reason) > 200 || !printable(reason) {
		return out, fault.Invalid("reason", "Enter a reason of at most 200 characters.")
	}
	p, err := m.whose(c, in.Person, true)
	if err != nil {
		return out, err
	}
	e := ending{person: p.ID, reason: "ended", by: c.Person.ID, byName: c.Person.Name}
	switch in.What {
	case "one":
		// The question named the device. It has to be the one that ends.
		var device string
		err := m.k.DB().QueryRowContext(c, `SELECT device FROM iam_session WHERE id = ? AND person = ? AND state <> 'ended'`, in.ID, p.ID).Scan(&device)
		if errNoRows(err) || err == nil && device != in.Name {
			return out, fault.NotFound()
		}
		if err != nil {
			return out, err
		}
		e.only = in.ID
	case "others":
		e.except = c.Session.ID
	case "all":
	default:
		return out, fault.Invalid("what", "Choose one session, all others, or all.")
	}
	if out.Ended, err = m.end(c, e); err != nil {
		return out, err
	}
	c.Note("person", p.Name)
	c.Note("ended", out.Ended)
	if reason != "" {
		c.Note("reason", reason)
	}
	if p.ID == c.Person.ID && (in.What == "all" || in.ID == c.Session.ID) {
		c.ClearSession()
	}
	return out, nil
}
