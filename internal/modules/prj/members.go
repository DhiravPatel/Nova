package prj

import (
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
)

// Members of a project (PRJ-07). The rights themselves belong to PRM; here is
// what they mean for the project.

// MembersOut is the page Members of a project.
type MembersOut struct {
	Members []prm.Member `json:"members"`
	May     bool         `json:"may"`   // may add and remove
	Roles   []string     `json:"roles"` // that may be given
	// People who could be added. Empty for somebody who manages this project
	// but not people: they write the user name.
	People  []prm.Member `json:"people"`
	Roster  bool         `json:"roster"`
	Account string       `json:"account,omitempty"` // under which its programs run
}

type MemberIn struct {
	Project string `json:"project"`
	Person  string `json:"person"` // identity or exact user name
	Role    string `json:"role,omitempty"`
	Until   string `json:"until,omitempty"`
	Anyway  bool   `json:"anyway,omitempty"` // without a Linux account
}

func (in MemberIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type MemberOut struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	Before string `json:"before"` // the role before, for the way back
	Role   string `json:"role"`
}

func (m *Module) registerMembers() {
	k := m.k
	core.Handle(k, core.Action{Name: "projects.members", Feature: "PRJ-07", Permission: "projects.read", Risk: core.View}, m.members)
	core.Handle(k, core.Action{Name: "projects.members.set", Feature: "PRJ-07"}, m.setMember)
	core.Handle(k, core.Action{Name: "projects.members.remove", Feature: "PRJ-07"}, m.endMember)
}

func (m *Module) prm() (*prm.Module, error) {
	p, ok := core.Use[*prm.Module](m.k, "prm")
	if !ok {
		return nil, fault.Unavailable("people")
	}
	return p, nil
}

func (m *Module) members(c *core.Ctx, in ProjectIn) (out MembersOut, err error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return out, err
	}
	a, err := m.prm()
	if err != nil {
		return out, err
	}
	out.Roles, out.People = []string{}, []prm.Member{}
	if out.Members, err = a.Members(c, p.ID); err != nil {
		return out, err
	}
	out.May = c.MayIn("projects.members", p.ID)
	if out.May {
		out.Roles, out.Roster, out.Account = a.Givable(c, p.object()), c.MayAll("people.manage"), p.Account
		if out.People, err = a.Candidates(c, p.ID); err != nil {
			return out, err
		}
		return out, nil
	}
	// A guest learns nothing about the others.
	guest := !c.MayIn("collab.comment", p.ID)
	out.Members = slices.DeleteFunc(out.Members, func(x prm.Member) bool { return guest && !x.Self })
	for i := range out.Members {
		out.Members[i].Until, out.Members[i].Account, out.Members[i].Single = "", false, false
	}
	return out, nil
}

func (m *Module) setMember(c *core.Ctx, in MemberIn) (out MemberOut, err error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return out, err
	}
	a, err := m.prm()
	if err != nil {
		return out, err
	}
	until := time.Time{}
	if in.Until != "" {
		if until, err = time.Parse(time.RFC3339, in.Until); err != nil || !until.After(time.Now()) || until.Year() > 2100 {
			return out, fault.Invalid("until", "Choose a time in the future.")
		}
	}
	s, err := a.SetMember(c, p.object(), in.Person, in.Role, until, in.Anyway)
	if err != nil {
		return out, err
	}
	m.changed(c, p, s, "set")
	return MemberOut{s.Person.ID, s.Person.Name, s.Before, s.Role}, nil
}

func (m *Module) endMember(c *core.Ctx, in MemberIn) (out MemberOut, err error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return out, err
	}
	a, err := m.prm()
	if err != nil {
		return out, err
	}
	s, err := a.EndMember(c, p.object(), in.Person)
	if err != nil {
		return out, err
	}
	m.changed(c, p, s, "removed")
	return MemberOut{s.Person.ID, s.Person.Name, s.Before, ""}, nil
}

func (m *Module) changed(c *core.Ctx, p *Project, s prm.MemberSet, change string) {
	c.Note("person", s.Person.Name)
	c.Note("before", s.Before)
	c.Note("after", s.Role)
	follow.Tell(c, "project.member-changed", p.object(), core.Data{"person": s.Person.ID, "name": s.Person.Name, "role": s.Role, "change": change})
	m.tell()
}

// running is own for starting, stopping and reading the output of a project's
// programs. They always run under the account of the project. A member who was
// added to this very project may ask for that from another account, as long as
// the person whose account it is still works here. What the programs are can
// only be changed under that account (own).
func (m *Module) running(c *core.Ctx, id string) (*Project, *core.Ctx, error) {
	p, err := m.find(c, id)
	if err != nil {
		return nil, nil, err
	}
	if p.ReadOnly {
		_, err := m.own(c, id)
		return nil, nil, err
	}
	if c.Person == nil {
		return nil, nil, otherAccount(p)
	}
	if c.Person.Account == p.Account {
		return p, c, nil
	}
	member := slices.ContainsFunc(c.Person.Rights(time.Now()), func(g core.Grant) bool {
		return g.Session == "" && g.Scope.Kind == core.ScopeProject && g.Scope.ID == p.ID && g.Holds("projects.run")
	})
	o, err := m.k.IDs.Person(c, p.Person)
	if !member || err != nil || o.State != "active" || o.Account != p.Account || p.Account == "" {
		return nil, nil, otherAccount(p)
	}
	return p, as(c, p), nil
}

// as is the same person with the same rights, whose wishes reach the worker
// of the project's account.
func as(c *core.Ctx, p *Project) *core.Ctx {
	if c.Person == nil || c.Person.Account == p.Account {
		return c
	}
	x, who := c.With(c.Context), *c.Person
	who.Account = p.Account
	x.Person, x.After = &who, c.After
	return x
}
