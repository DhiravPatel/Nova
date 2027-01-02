package prm

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// What this module offers to the members of a project (PRJ-07). The caller
// has checked projects.members for the project; what may be given or taken is
// decided here by the same rules as everywhere else.

// MemberRoles can be given for one project, the strongest first.
var MemberRoles = []string{"Developer", "Operator", "Viewer", "Guest"}

const mostMembers = 200

// Member is a person who holds a right that covers a project.
type Member struct {
	Person  string `json:"person"`
	Name    string `json:"name"`
	Role    string `json:"role,omitempty"`
	Account bool   `json:"account"` // has a Linux account here
	Whole   bool   `json:"whole"`   // the right covers the whole server
	Single  bool   `json:"single"`  // has single rights besides, or only those
	Self    bool   `json:"self"`
	May     bool   `json:"may"` // whoever asks may change it
	Until   string `json:"until,omitempty"`
}

func forProject(a iam.Right, project string) bool {
	return a.Session == "" && a.Scope.Kind == core.ScopeProject && a.Scope.ID == project
}

// Members lists who can work on a project.
func (m *Module) Members(c *core.Ctx, project string) ([]Member, error) {
	all, err := m.iam.People(c)
	if err != nil {
		return nil, err
	}
	rights, err := m.rightsOf(c, "")
	if err != nil {
		return nil, err
	}
	out := []Member{}
	for _, p := range all {
		if p.State != "active" {
			continue
		}
		x := Member{Person: p.ID, Name: p.Name, Account: p.Account != "", Self: p.ID == c.Person.ID}
		held := false
		full, err := m.iam.Person(c, p.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range rights[p.ID] {
			whole := r.Session == "" && r.Scope.Kind == core.ScopeEverything && m.k.Visible(full, core.Object{Kind: "project", ID: project, Project: project})
			if !whole && !forProject(r, project) {
				continue
			}
			held = true
			if r.Permission != "" {
				x.Single = true
				continue
			}
			if x.Role == "" || slices.Index(catalog.Roles, r.Role) < slices.Index(catalog.Roles, x.Role) {
				x.Role, x.Whole, x.Until = r.Role, whole, stamp(r.Until)
			}
		}
		if !held {
			continue
		}
		x.May = !x.Whole && !x.Self && m.mayChange(c, p, rights[p.ID], project)
		out = append(out, x)
	}
	return out, nil
}

// mayChange: whoever takes a right away or replaces it has to be able to give
// it, and never stands below the other person.
func (m *Module) mayChange(c *core.Ctx, p iam.PersonInfo, held []iam.Right, project string) bool {
	if p.ID == c.Person.ID || rankOf(p) < iam.Rank(c.Person) {
		return false
	}
	return !slices.ContainsFunc(held, func(r iam.Right) bool {
		if !forProject(r, project) {
			return false
		}
		_, ok := m.mayGive(c, c.Person, r.Grant)
		return !ok
	})
}

// Candidates are people who could be added. Only who manages people learns
// who else has an identity here.
func (m *Module) Candidates(c *core.Ctx, project string) ([]Member, error) {
	out := []Member{}
	if !c.MayAll(manage) {
		return out, nil
	}
	in, err := m.Members(c, project)
	if err != nil {
		return nil, err
	}
	all, err := m.iam.People(c)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.State == "active" && p.ID != c.Person.ID && rankOf(p) >= iam.Rank(c.Person) && !slices.ContainsFunc(in, func(x Member) bool { return x.Person == p.ID }) {
			out = append(out, Member{Person: p.ID, Name: p.Name, Account: p.Account != "", May: true})
		}
	}
	return out, nil
}

// Givable are the roles that the person may give for a project.
func (m *Module) Givable(c *core.Ctx, project core.Object) []string {
	out := []string{}
	for _, r := range MemberRoles {
		if _, ok := m.mayGive(c, c.Person, core.Grant{Role: r, Scope: core.Scope{Kind: core.ScopeProject, ID: project.ID}}); ok {
			out = append(out, r)
		}
	}
	return out
}

// MemberSet is what SetMember did.
type MemberSet struct {
	Person core.Object
	Before string // the role before, empty for a new member
	Role   string
}

// member finds the person of a change. who is an identity, or the exact user
// name, so that somebody who does not manage people can add a colleague
// without getting a list of everybody.
func (m *Module) member(c *core.Ctx, project, who string) (p iam.PersonInfo, held []iam.Right, err error) {
	all, err := m.iam.People(c)
	if err != nil {
		return p, nil, err
	}
	i := slices.IndexFunc(all, func(p iam.PersonInfo) bool {
		return p.State == "active" && (p.ID == who || p.Login != "" && strings.EqualFold(p.Login, strings.TrimSpace(who)))
	})
	if i < 0 {
		return p, nil, fault.Invalid("person", "Nobody with this user name can sign in here.")
	}
	p = all[i]
	rights, err := m.rightsOf(c, p.ID)
	if err != nil {
		return p, nil, err
	}
	switch {
	case p.ID == c.Person.ID:
		return p, nil, errSelf
	case !m.mayChange(c, p, rights[p.ID], project):
		return p, nil, fault.Spec("PRM-03-E2").WithStatus(403)
	}
	for _, r := range rights[p.ID] {
		if forProject(r, project) {
			held = append(held, r)
		}
	}
	return p, held, nil
}

// SetMember gives a person one role on a project, in place of the one that
// they had there. Single rights stay. If the person has no Linux account and
// the role is for changing files, that is said first (PRJ-07-E1); knowing
// goes on.
func (m *Module) SetMember(c *core.Ctx, project core.Object, who, role string, until time.Time, knowing bool) (out MemberSet, err error) {
	if !slices.Contains(MemberRoles, role) {
		return out, fault.Invalid("role", "Choose Developer, Operator, Viewer or Guest.")
	}
	p, held, err := m.member(c, project.ID, who)
	if err != nil {
		return out, err
	}
	out = MemberSet{Person: person(p.ID, p.Name), Role: role}
	g, err := m.wish(c, role, "", core.Scope{Kind: core.ScopeProject, ID: project.ID}, nil, until)
	if err != nil {
		return out, err
	}
	if g, err = m.given(c, g); err != nil {
		return out, err
	}
	if p.Account == "" && role == "Developer" && !knowing {
		f := fault.Spec("PRJ-07-E1").WithStatus(409).With("name", p.Name).With("manage", c.MayAll(manage))
		f.Message = p.Name + " has no account on this server, so files cannot be edited."
		return out, f
	}
	r := iam.Right{Grant: g, Person: p.ID, GivenBy: c.Person.ID, Remind: "offer"}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		for _, h := range held {
			if h.Role == "" {
				continue
			}
			out.Before = h.Role
			if ok, err := m.iam.EndRight(tx, h.ID, c.Person.ID, "replaced"); err != nil || !ok {
				if err == nil {
					err = fault.NotFound()
				}
				return err
			}
		}
		if out.Before == "" {
			n := 0
			if err := tx.QueryRow(`SELECT count(DISTINCT person) FROM iam_right WHERE ended_at = '' AND session = '' AND scope = 'project' AND target = ?`, project.ID).Scan(&n); err != nil {
				return err
			}
			if n >= mostMembers {
				return fault.New(409, "PRJ-MEMBERS-FULL", "A project can have up to 200 members.", "Remove somebody who no longer needs it.")
			}
		}
		_, err := m.iam.Give(tx, p.ID, r)
		return err
	})
	if err != nil {
		return out, err
	}
	m.told(c, out.Person, "given", out.Before, role, g.Scope)
	title := c.Person.Name + " shared “" + project.Name + "” with you"
	if out.Before != "" {
		title = "Your role in “" + project.Name + "” has changed"
	}
	m.tell(c, p.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: project, Project: dsk.Project{ID: project.ID, Name: project.Name}, Title: title, Body: "You are " + role + " there."})
	return out, nil
}

// EndMember takes all rights away that a person holds for this project.
func (m *Module) EndMember(c *core.Ctx, project core.Object, who string) (out MemberSet, err error) {
	p, held, err := m.member(c, project.ID, who)
	if err != nil {
		return out, err
	}
	out.Person = person(p.ID, p.Name)
	if len(held) == 0 {
		return out, fault.NotFound()
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		for _, h := range held {
			if h.Role != "" {
				out.Before = h.Role
			}
			if _, err := m.iam.EndRight(tx, h.ID, c.Person.ID, "removed"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	m.told(c, out.Person, "ended", out.Before, "", core.Scope{Kind: core.ScopeProject, ID: project.ID, Name: project.Name})
	// Without the project as its object: the person may no longer see it.
	m.tell(c, p.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Title: "You are no longer a member of “" + project.Name + "”", Body: "Open windows of this project have closed."})
	return out, nil
}

// Outside helpers (COL-07). An invitation is the same as every other one; the
// caller has checked collab.guest for the project.

// InviteHelper makes the invitation of a helper for one project.
func (m *Module) InviteHelper(c *core.Ctx, project core.Object, name, role string, until time.Time, a AccountIn) (Invited, error) {
	hours := min(336, int(until.Sub(m.now()).Hours())+1)
	return m.invite(c, InviteIn{Name: name, Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: project.ID}, AccessUntil: until.UTC().Format(time.RFC3339), Account: a, Hours: hours})
}

// Invited tells how an invitation stands: open, accepted and by whom, or over.
func (m *Module) Invited(ctx context.Context, id string) (state, person string, err error) {
	l, err := invitations(ctx, m.k.DB(), `WHERE id = ?`, id)
	if err != nil || len(l) != 1 {
		return "", "", err
	}
	return l[0].State, l[0].Person, nil
}

// EndHelper withdraws the invitation if it is still open, and otherwise ends
// what the helper holds for the project, at once. An identity that has nothing
// left is suspended and its Linux account locked.
func (m *Module) EndHelper(c *core.Ctx, project core.Object, invitation, who string) error {
	l, err := invitations(c, m.k.DB(), `WHERE id = ? AND state = 'open'`, invitation)
	if err != nil {
		return err
	}
	if len(l) == 1 {
		if _, err := m.inviteWithdraw(c, InvitationIn{ID: l[0].ID, Name: l[0].Name}); err != nil {
			return err
		}
	}
	if who == "" {
		return nil
	}
	if _, err := m.EndMember(c, project, who); err != nil && fault.From(err).Status != 404 && fault.From(err).Code != "INVALID" {
		return err // somebody who is not here any more has nothing left
	}
	return m.nothingLeft(c, who)
}
