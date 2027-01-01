package prm

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const manage = "people.manage"

func person(id, name string) core.Object { return core.Object{Kind: "person", ID: id, Name: name} }

// Access is a grant as people see it.
type Access struct {
	ID         string       `json:"id"`
	Role       string       `json:"role,omitempty"`
	Permission string       `json:"permission,omitempty"`
	Scope      core.Scope   `json:"scope"`
	Except     []core.Scope `json:"except"`
	Since      string       `json:"since"`
	Until      string       `json:"until,omitempty"`
	Remind     string       `json:"remind"`
	By         string       `json:"by"`
	Reason     string       `json:"reason,omitempty"`
	Raised     bool         `json:"raised,omitempty"`
	Empty      bool         `json:"empty,omitempty"`
	// Review tells an Administrator that the update to scopes left this as it
	// was, and why.
	Review   string `json:"review,omitempty"`
	EndedAt  string `json:"endedAt,omitempty"`
	EndedBy  string `json:"endedBy,omitempty"`
	EndedWhy string `json:"endedWhy,omitempty"`
}

type Person struct {
	iam.PersonInfo
	Access    []Access `json:"access"`
	Self      bool     `json:"self"`
	May       bool     `json:"may"`
	OnlyOwner bool     `json:"onlyOwner"`
	EndsAt    string   `json:"endsAt,omitempty"`
}

type PersonIn struct {
	Person string `json:"person,omitempty"`
}

type PersonOut struct {
	Person   Person   `json:"person"`
	History  []Access `json:"history"`
	Sessions int      `json:"sessions"`
}

type Permission struct {
	Name   string `json:"name"`
	Allows string `json:"allows"`
	Risky  bool   `json:"risky"`
}

type RoleOut struct {
	Name        string       `json:"name"`
	People      int          `json:"people"`
	Permissions []Permission `json:"permissions"`
	Whole       bool         `json:"whole"`
	NeedsEnd    bool         `json:"needsEnd"`
	MayGive     bool         `json:"mayGive"`
	Why         string       `json:"why,omitempty"`
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return core.FormatTime(t)
}

func (m *Module) access(ctx context.Context, g iam.Right) Access {
	a := Access{ID: g.ID, Role: g.Role, Permission: g.Permission, Scope: g.Scope, Except: append([]core.Scope{}, g.Except...), Since: stamp(g.Since), Until: stamp(g.Until),
		Remind: g.Remind, By: g.By, Reason: g.Reason, Raised: g.Session != "", EndedAt: g.EndedAt, EndedBy: g.EndedBy, EndedWhy: g.EndedWhy}
	if g.EndedAt == "" {
		a.Scope, a.Empty = m.fresh(ctx, g.Scope)
		for i := range a.Except {
			a.Except[i], _ = m.fresh(ctx, a.Except[i])
		}
	}
	return a
}

// fresh gives a scope its present name and says whether it has become empty.
// Folders are not looked at: only the account of the person could do that.
func (m *Module) fresh(ctx context.Context, s core.Scope) (core.Scope, bool) {
	o, ok := object(s)
	if !ok || s.Kind == core.ScopeFolder {
		return s, false
	}
	l, ok := m.k.Places(ctx, nil, o)
	if !ok || len(l) == 0 {
		return s, true
	}
	if l[0].Name != "" {
		s.Name = l[0].Name
	}
	return s, false
}

// object is what a scope names, as the locators know it.
func object(s core.Scope) (core.Object, bool) {
	switch s.Kind {
	case core.ScopeProject:
		return core.Object{Kind: "project", ID: s.ID}, s.ID != core.AnyProject
	case core.ScopeEnvironment:
		return core.Object{Kind: "app", ID: s.ID, Env: s.Env}, true
	case core.ScopeFolder:
		return core.Object{Kind: "file", ID: safefs.Name(s.ID).Wire()}, true
	case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
		return core.Object{Kind: s.Kind, ID: s.ID}, true
	}
	return core.Object{}, false
}

// rightsOf reads the grants that count, by person.
func (m *Module) rightsOf(ctx context.Context, who string) (map[string][]iam.Right, error) {
	where, args := `WHERE ended_at = '' ORDER BY since, id`, []any{}
	if who != "" {
		where, args = `WHERE ended_at = '' AND person = ? ORDER BY since, id`, []any{who}
	}
	l, err := m.iam.Rights(ctx, m.k.DB(), where, args...)
	if err != nil {
		return nil, err
	}
	out := map[string][]iam.Right{}
	now := m.now()
	for _, g := range l {
		if g.Until.IsZero() || now.Before(g.Until) {
			out[g.Person] = append(out[g.Person], g)
		}
	}
	return out, nil
}

func (m *Module) reviews(ctx context.Context) (map[string]string, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT access, why FROM prm_review WHERE seen_at = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, why string
		if err := rows.Scan(&id, &why); err != nil {
			return nil, err
		}
		out[id] = why
	}
	return out, rows.Err()
}

func (m *Module) people(c *core.Ctx) ([]Person, error) {
	all, err := m.iam.People(c)
	if err != nil {
		return nil, err
	}
	rights, err := m.rightsOf(c, "")
	if err != nil {
		return nil, err
	}
	reviews := map[string]string{}
	if c.MayAll(manage) {
		if reviews, err = m.reviews(c); err != nil {
			return nil, err
		}
	}
	owners := 0
	for _, p := range all {
		if p.State == "active" && slices.Contains(p.Roles, "Owner") {
			owners++
		}
	}
	out := make([]Person, 0, len(all))
	for _, p := range all {
		x := Person{PersonInfo: p, Access: []Access{}, Self: c.Person != nil && c.Person.ID == p.ID}
		last, open := time.Time{}, false
		for _, g := range rights[p.ID] {
			a := m.access(c, g)
			a.Review = reviews[g.ID]
			x.Access = append(x.Access, a)
			if g.Session == "" {
				open = open || g.Until.IsZero()
				last = later(last, g.Until)
			}
		}
		if !open {
			x.EndsAt = stamp(last)
		}
		x.OnlyOwner = owners == 1 && p.State == "active" && slices.Contains(p.Roles, "Owner")
		x.May = !x.Self && c.Person != nil && c.MayAll(manage) && rankOf(p) >= iam.Rank(c.Person)
		out = append(out, x)
	}
	return out, nil
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func rankOf(p iam.PersonInfo) int {
	return iam.Rank(&core.Person{Roles: p.Roles, FullControl: len(p.FullControl) > 0})
}

func (m *Module) one(c *core.Ctx, id string) (Person, error) {
	l, err := m.people(c)
	if err != nil {
		return Person{}, err
	}
	for _, p := range l {
		if p.ID == id {
			return p, nil
		}
	}
	return Person{}, fault.NotFound()
}

// other finds the person of a change and applies the rules that hold for all
// of them: the name is the one of the question, nobody changes themselves, and
// nobody changes somebody who stands above.
func (m *Module) other(c *core.Ctx, id, name string) (Person, error) {
	p, err := m.one(c, id)
	switch {
	case err != nil:
		return p, err
	case p.Name != name:
		return p, fault.NotFound()
	case p.Self:
		return p, errSelf
	case !p.May:
		return p, fault.Spec("PRM-03-E2").WithStatus(403)
	}
	return p, nil
}

var errSelf = fault.New(403, "PRM-SELF", "Nobody can change their own rights.", "Ask somebody else who manages people.")

func (m *Module) get(c *core.Ctx, in PersonIn) (out PersonOut, err error) {
	if in.Person == "" {
		in.Person = c.Person.ID
	}
	if in.Person != c.Person.ID && !c.MayAll(manage) {
		return out, fault.NotFound()
	}
	if out.Person, err = m.one(c, in.Person); err != nil {
		return out, err
	}
	l, err := m.iam.Rights(c, m.k.DB(), `WHERE person = ? AND ended_at <> '' ORDER BY ended_at DESC, id LIMIT 200`, in.Person)
	if err != nil {
		return out, err
	}
	names := map[string]string{}
	out.History = []Access{}
	for _, g := range l {
		a := m.access(c, g)
		if g.EndedBy != "" {
			if _, ok := names[g.EndedBy]; !ok {
				if p, err := m.iam.Person(c, g.EndedBy); err == nil {
					names[g.EndedBy] = p.Name
				}
			}
			a.EndedBy = names[g.EndedBy]
		}
		out.History = append(out.History, a)
	}
	out.Sessions, err = m.iam.Sessions(c, in.Person)
	return out, err
}

// risky marks permissions that no role below Administrator holds.
func risky(name string) bool {
	return !slices.ContainsFunc(catalog.Permissions[name].Roles, func(r string) bool { return r != "Owner" && r != "Administrator" })
}

func permission(name string) Permission {
	return Permission{Name: name, Allows: catalog.Permissions[name].Allows, Risky: risky(name)}
}

// contents lists the permissions of a role or of a single one, sorted.
func contents(role, single string) (out []Permission) {
	out = []Permission{}
	for name := range catalog.Permissions {
		if name == single || role != "" && catalog.RoleHas(role, name) {
			out = append(out, permission(name))
		}
	}
	slices.SortFunc(out, func(a, b Permission) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (m *Module) roles(c *core.Ctx, _ struct{}) ([]RoleOut, error) {
	out := []RoleOut{}
	count := map[string]int{}
	may := c.MayAll(manage)
	if may {
		l, err := m.iam.People(c)
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			for _, r := range p.Roles {
				count[r]++
			}
		}
	}
	for i, r := range catalog.Roles {
		x := RoleOut{Name: r, People: count[r], Permissions: contents(r, ""), Whole: i < 2, NeedsEnd: r == "Guest", MayGive: may}
		switch {
		case r == "Owner":
			x.MayGive, x.Why = false, "owner"
		case may && i < iam.Rank(c.Person):
			x.MayGive, x.Why = false, "above"
		}
		out = append(out, x)
	}
	return out, nil
}
