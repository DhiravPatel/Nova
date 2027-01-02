package prm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// When somebody leaves, the door closes first and everything else follows: the
// records change in one step, then the Linux account is locked, then programs
// are stopped if that was wished. Files are never deleted (PRM-09).

type LeaveLook struct {
	Sessions    int           `json:"sessions"`
	Access      int           `json:"access"`
	Projects    []LeaveThing  `json:"projects"`
	Apps        []Who         `json:"apps"`
	Plans       []Who         `json:"plans"`
	Schedules   []Who         `json:"schedules"`
	Secrets     []LeaveSecret `json:"secrets"`
	Programs    []Program     `json:"programs"`
	Account     string        `json:"account"`
	FullControl []string      `json:"fullControl"`
	Others      []Who         `json:"others"`
}

type LeaveThing struct {
	Who
	Account string `json:"account"`
}

type LeaveSecret struct {
	Who
	Project string `json:"project"`
}

type Program struct {
	ID      string `json:"id"`
	Start   string `json:"start"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
}

type Named struct {
	Kind string `json:"kind,omitempty"`
	Name string `json:"name"`
}

type LeaveIn struct {
	Person   string `json:"person"`
	Name     string `json:"name"`
	Reason   string `json:"reason,omitempty"`
	Programs string `json:"programs,omitempty"`
}

func (i LeaveIn) Object() core.Object { return person(i.Person, i.Name) }

type RemoveIn struct {
	Person   string `json:"person"`
	Name     string `json:"name"`
	To       string `json:"to,omitempty"`
	Programs string `json:"programs"`
}

func (i RemoveIn) Object() core.Object { return person(i.Person, i.Name) }

type BackIn struct {
	Person string `json:"person"`
	Name   string `json:"name"`
}

func (i BackIn) Object() core.Object { return person(i.Person, i.Name) }

type Left struct {
	Ended   int     `json:"ended"`
	Locked  bool    `json:"locked"`
	Stopped int     `json:"stopped"`
	Left    []Named `json:"left"`
}

type Gone struct {
	Left
	HandedOver []Named `json:"handedOver"`
	Secrets    int     `json:"secrets"`
}

func (m *Module) registerLeave() {
	core.Handle(m.k, core.Action{Name: "prm.leave.look", Feature: "PRM-09", Risk: core.View, Fresh: core.No}, m.leaving)
	core.Handle(m.k, core.Action{Name: "prm.person.suspend", Feature: "PRM-09", Timeout: slow}, m.suspend)
	core.Handle(m.k, core.Action{Name: "prm.person.back", Feature: "PRM-09"}, m.back)
	core.Handle(m.k, core.Action{Name: "prm.person.remove", Feature: "PRM-09", Timeout: slow}, m.remove)
}

type work struct {
	core.Work
	list []core.Object
}

func (m *Module) works(ctx context.Context, person string) ([]work, error) {
	var out []work
	for _, w := range m.k.HandsOver() {
		l, err := w.Of(ctx, person)
		if err != nil {
			return nil, err
		}
		out = append(out, work{w, l})
	}
	return out, nil
}

// known lists the secrets whose values the person could read. Whoever leaves
// may have noted them.
func (m *Module) known(ctx context.Context, id string) ([]core.Object, error) {
	p, err := m.iam.Person(ctx, id)
	if err != nil {
		return nil, err
	}
	who := *p
	who.State = "active" // what counts is what they could do before
	return slices.DeleteFunc(m.k.Listed(ctx, "secret"), func(o core.Object) bool {
		return !m.k.MayAt(&who, "secrets.reveal", o) && !m.k.MayAt(&who, "secrets.use", o)
	}), nil
}

func (m *Module) running(account string) ([]mon.Running, error) {
	if account == "" || m.sys != accounts.Here() {
		return nil, nil
	}
	if x, ok := core.Use[*mon.Module](m.k, "mon"); ok {
		return x.Running(account)
	}
	return nil, nil
}

func (m *Module) leaving(c *core.Ctx, in PersonIn) (out LeaveLook, err error) {
	p, err := m.one(c, in.Person)
	if err != nil {
		return out, err
	}
	out = LeaveLook{Access: len(p.Access), Projects: []LeaveThing{}, Apps: []Who{}, Plans: []Who{}, Schedules: []Who{}, Secrets: []LeaveSecret{}, Programs: []Program{}, Account: p.Account, FullControl: p.FullControl, Others: []Who{}}
	if out.Sessions, err = m.iam.Sessions(c, p.ID); err != nil {
		return out, err
	}
	works, err := m.works(c, p.ID)
	if err != nil {
		return out, err
	}
	for _, w := range works {
		for _, o := range w.list {
			switch w.Kind {
			case "project":
				out.Projects = append(out.Projects, LeaveThing{Who{o.ID, o.Name}, p.Account})
			case "app":
				out.Apps = append(out.Apps, Who{o.ID, o.Name})
			case "plan":
				out.Plans = append(out.Plans, Who{o.ID, o.Name})
			case "schedule":
				out.Schedules = append(out.Schedules, Who{o.ID, o.Name})
			}
		}
	}
	secrets, err := m.known(c, p.ID)
	if err != nil {
		return out, err
	}
	for _, o := range secrets {
		out.Secrets = append(out.Secrets, LeaveSecret{Who{o.ID, o.Name}, m.projectName(o.Project)})
	}
	l, err := m.running(p.Account)
	if err != nil {
		m.k.Log.Warn("the programs of an account could not be listed", "account", p.Account, "err", err)
	}
	for _, r := range l {
		out.Programs = append(out.Programs, Program{ID: strconv.Itoa(r.ID), Start: strconv.FormatUint(r.Start, 10), Name: r.Name, Project: r.ProjectName})
	}
	return out, nil
}

// lock closes the Linux account and remembers the end that it had before.
func (m *Module) lock(c *core.Ctx, account, who string) error {
	if account == "" || m.k.Dirs.Dev && m.sys == accounts.Here() {
		return nil
	}
	r, err := core.Call[prmapi.Locked](c, c.Helper(), prmapi.OpLock, prmapi.LockIn{Account: account})
	if err != nil || !r.Locked {
		return err
	}
	// A second lock answers without the earlier end, so the first note stays.
	_, err = m.k.Records.Exec(c, `INSERT INTO prm_lock (account, person, until, at) VALUES (?,?,?,?) ON CONFLICT(account) DO UPDATE SET person = excluded.person`, account, who, r.Until, core.FormatTime(m.now()))
	return err
}

// locked tells whether NOVA has closed an account.
func (m *Module) locked(ctx context.Context, account string) (until int, ok bool, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT until FROM prm_lock WHERE account = ?`, account).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return until, err == nil, err
}

// unlock opens an account that NOVA has locked, and no other.
func (m *Module) unlock(c *core.Ctx, account string) error {
	until, ok, err := m.locked(c, account)
	if err != nil || !ok {
		return err
	}
	if _, err := core.Call[prmapi.Locked](c, c.Helper(), prmapi.OpUnlock, prmapi.UnlockIn{Account: account, Until: until}); err != nil {
		return err
	}
	_, err = m.k.Records.Exec(c, `DELETE FROM prm_lock WHERE account = ?`, account)
	return err
}

// shut locks the account and stops its programs. The person is out already, so
// what fails here is told and not taken back.
func (m *Module) shut(c *core.Ctx, account, who, programs string) (out Left) {
	out.Left = []Named{}
	if err := m.lock(c, account, who); err != nil {
		m.k.Log.Error("the Linux account of a person could not be locked", "account", account, "err", err)
		c.Note("lock", fault.From(err).Code)
	} else {
		_, out.Locked, _ = m.locked(c, account)
	}
	c.Note("locked", out.Locked)
	x, _ := core.Use[*mon.Module](m.k, "mon")
	// What ends can start something else, so the list is read again, but not
	// for ever.
	for pass := range 3 {
		l, err := m.running(account)
		if err != nil {
			m.k.Log.Warn("the programs of an account could not be listed", "account", account, "err", err)
		}
		out.Left = []Named{}
		stopped := 0
		for _, r := range l {
			// What belongs to a project goes on: the project has not left.
			if programs == "stop" && r.Project == "" && x != nil && pass < 2 {
				if ok, err := x.Stop(c, r); ok {
					stopped++
					continue
				} else if err != nil {
					m.k.Log.Warn("a program could not be stopped", "program", r.Name, "err", err)
				}
			}
			out.Left = append(out.Left, Named{Name: r.Name})
		}
		if out.Stopped += stopped; stopped == 0 {
			break
		}
	}
	c.Note("stopped", out.Stopped)
	c.Note("programsLeft", len(out.Left))
	return out
}

func ways(s string) error {
	if s != "" && s != "leave" && s != "stop" {
		return fault.Invalid("programs", "Leave the programs running, or stop them.")
	}
	return nil
}

func (m *Module) suspend(c *core.Ctx, in LeaveIn) (out Left, err error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return out, err
	}
	reason, err := text("reason", in.Reason, 0, 500)
	if err != nil {
		return out, err
	}
	if err := ways(in.Programs); err != nil {
		return out, err
	}
	if p.State != "active" {
		return out, fault.New(409, "PRM-IS-SUSPENDED", "This person is suspended already.", "Look at the list again.")
	}
	ended, err := m.iam.Suspend(c, p.ID)
	if err != nil {
		return out, err
	}
	if reason != "" {
		c.Note("reason", reason)
	}
	out = m.shut(c, p.Account, p.ID, in.Programs)
	out.Ended = ended
	c.Note("sessions", ended)
	m.told(c, person(p.ID, p.Name), "suspended", "active", "suspended", core.Scope{Kind: core.ScopeEverything})
	return out, nil
}

func (m *Module) back(c *core.Ctx, in BackIn) (Person, error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return p, err
	}
	if len(p.Access) == 0 {
		return p, fault.New(409, "PRM-NO-ACCESS-LEFT", "All rights of this person have ended meanwhile.", "Give a role first, then let the person return.")
	}
	// The account first: a person without it would meet closed doors.
	if err := m.unlock(c, p.Account); err != nil {
		return p, err
	}
	if err := m.iam.Reactivate(c, p.ID); err != nil {
		return p, err
	}
	m.told(c, person(p.ID, p.Name), "back", "suspended", "active", core.Scope{Kind: core.ScopeEverything})
	return m.one(c, p.ID)
}

func (m *Module) remove(c *core.Ctx, in RemoveIn) (out Gone, err error) {
	out.HandedOver, out.Left.Left = []Named{}, []Named{}
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return out, err
	}
	if err := ways(in.Programs); err != nil {
		return out, err
	}
	works, err := m.works(c, p.ID)
	if err != nil {
		return out, err
	}
	total, counts := 0, core.Data{}
	for _, w := range works {
		if len(w.list) > 0 {
			total += len(w.list)
			counts[w.Kind] = len(w.list)
		}
	}
	var to *core.Person
	var gives []core.Grant
	if total > 0 {
		if in.To == "" {
			return out, handOver(total).With("counts", counts)
		}
		if in.To == p.ID {
			return out, fault.Invalid("to", "Choose somebody else.")
		}
		if to, err = m.iam.Person(c, in.To); err != nil {
			return out, err
		}
		if to.State != "active" {
			return out, fault.Invalid("to", "This person cannot sign in.")
		}
		if gives, err = m.follow(c, works, to); err != nil {
			return out, err
		}
	}
	secrets, err := m.known(c, p.ID)
	if err != nil {
		return out, err
	}
	out.Ended, err = m.iam.Remove(c, p.ID, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE prm_request SET state = 'withdrawn', answered_at = ? WHERE person = ? AND state = 'open'`, core.FormatTime(m.now()), p.ID); err != nil {
			return err
		}
		if to == nil {
			return nil
		}
		for _, w := range works {
			if len(w.list) > 0 {
				if err := w.Give(tx, p.ID, to.ID); err != nil {
					return err
				}
			}
		}
		for _, g := range gives {
			if _, err := m.iam.Give(tx, to.ID, iam.Right{Grant: g, GivenBy: c.Person.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	for _, w := range works {
		if len(w.list) == 0 {
			continue
		}
		if err := w.Read(context.WithoutCancel(c)); err != nil {
			m.k.Log.Error("handed over work could not be read again", "kind", w.Kind, "err", err)
		}
		for _, o := range w.list {
			out.HandedOver = append(out.HandedOver, Named{w.Kind, o.Name})
		}
	}
	ended := out.Ended
	out.Left = m.shut(c, p.Account, p.ID, in.Programs)
	out.Ended, out.Secrets = ended, len(secrets)
	c.Note("sessions", ended)
	c.Note("access", len(p.Access))
	c.Note("handedOver", out.HandedOver)
	c.Note("secrets", len(secrets))
	if to != nil {
		c.Note("to", to.Name)
		m.told(c, person(to.ID, to.Name), "given", "", "Developer", core.Scope{Kind: core.ScopeProject})
	}
	c.EmitFor("person.removed", person(p.ID, p.Name), core.Data{"person": p.ID, "handedOver": out.HandedOver, "ended": ended})
	return out, nil
}

func handOver(n int) *fault.Fault {
	f := fault.New(409, "PRM-09-E1", fmt.Sprintf("%d things on this server belong to this person.", n), "Choose who takes them over.")
	if n == 1 {
		f.Message = "One thing on this server belongs to this person."
	}
	return f.With("field", "to")
}

// follow finds the rights that somebody needs for the projects that they take
// over. Whoever hands them over has to be able to give them.
func (m *Module) follow(c *core.Ctx, works []work, to *core.Person) ([]core.Grant, error) {
	var out []core.Grant
	seen := map[string]bool{}
	for _, w := range works {
		for _, o := range w.list {
			if o.Project == "" || seen[o.Project] || m.k.MayIn(to, "projects.edit", o.Project) {
				continue
			}
			seen[o.Project] = true
			g, err := m.given(c, core.Grant{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: o.Project, Name: m.projectName(o.Project)}})
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
	}
	return out, nil
}

// HoldsLock tells whether an account is closed because its person was
// suspended or removed. The Security Center does not open it then (SEC-12).
func (m *Module) HoldsLock(ctx context.Context, account string) (held bool, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM prm_lock WHERE account = ?)`, account).Scan(&held)
	return held, err
}
