package prm

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Before rights had a scope, everybody except Owners and Administrators saw
// only the projects that they had made and those of their Linux account. The
// records of that time say "the whole server", which now means all projects.
// The update must not widen what anybody sees, so once, before the first wish
// is answered, the rights are written anew:
//
//   - one grant for each project that the person saw,
//   - one for the server without any project, for what belongs to none,
//   - one for the measurements, which are not divided by project yet.
//
// Whoever saw no project keeps the grant, because an empty list says nothing
// about what was meant. It is marked for the Administrators and recorded.
// A Guest sees one project at most (specification 7.1), so a Guest without
// one gets no project at all and is marked too.
const scopesDone = "scopes"

type mine interface {
	Mine(ctx context.Context, tx *sql.Tx, person, account string) ([]core.Object, error)
}

type upgraded struct {
	person   iam.PersonInfo
	projects []string
	why      string
}

func (m *Module) upgrade(ctx context.Context) error {
	w, ok := core.Use[mine](m.k, "prj.where")
	if !ok {
		return nil // only in tests of single modules
	}
	var n int
	if err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM prm_done WHERE what = ?`, scopesDone).Scan(&n); err != nil || n > 0 {
		return err
	}
	people, err := m.iam.People(ctx)
	if err != nil {
		return err
	}
	var done []upgraded
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		done = nil
		for _, p := range people {
			l, err := m.iam.Rights(ctx, tx, `WHERE person = ? AND ended_at = '' ORDER BY since, id`, p.ID)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(l, func(g iam.Right) bool { return g.Role == "Owner" || g.Role == "Administrator" }) {
				continue
			}
			for _, g := range l {
				if g.Role == "" || g.Scope.Kind != core.ScopeEverything || len(g.Except) > 0 || g.Session != "" {
					continue
				}
				own, err := w.Mine(ctx, tx, p.ID, p.Account)
				if err != nil {
					return err
				}
				u, err := m.narrow(tx, g, own)
				if err != nil {
					return err
				}
				u.person = p
				done = append(done, u)
			}
		}
		_, err := tx.Exec(`INSERT INTO prm_done VALUES (?, ?)`, scopesDone, core.FormatTime(m.now()))
		return err
	})
	if err != nil {
		return err
	}
	for _, u := range done {
		c := m.k.System(ctx, "prm.upgrade", "PRM-05")
		c.Target = person(u.person.ID, u.person.Name)
		d := core.Data{"roles": u.person.Roles, "before": core.ScopeEverything, "projects": u.projects}
		if u.why != "" {
			d["review"] = u.why
		}
		if err := c.Record("done", d); err != nil {
			return err
		}
	}
	return nil
}

// narrow replaces one grant from before. The first one is closed, because what
// was given is never rewritten.
func (m *Module) narrow(tx *sql.Tx, g iam.Right, own []core.Object) (u upgraded, err error) {
	u.projects = []string{}
	mark := func(id, why string) error {
		u.why = why
		_, err := tx.Exec(`INSERT INTO prm_review (access, why, at) VALUES (?, ?, ?)`, id, why, core.FormatTime(m.now()))
		return err
	}
	if len(own) == 0 && g.Role != "Guest" {
		return u, mark(g.ID, "no-projects")
	}
	if _, err := m.iam.EndRight(tx, g.ID, "", "replaced"); err != nil {
		return u, err
	}
	give := func(x core.Grant) (string, error) {
		n := g
		n.Grant, n.ID = x, ""
		n.Until, n.By = g.Until, g.By
		return m.iam.Give(tx, g.Person, n)
	}
	for _, p := range own {
		u.projects = append(u.projects, p.Name)
		if _, err := give(core.Grant{Role: g.Role, Scope: core.Scope{Kind: core.ScopeProject, ID: p.ID, Name: p.Name}}); err != nil {
			return u, err
		}
	}
	id, err := give(core.Grant{Role: g.Role, Scope: core.Scope{Kind: core.ScopeEverything}, Except: []core.Scope{{Kind: core.ScopeProject, ID: core.AnyProject}}})
	if err != nil {
		return u, err
	}
	if len(own) != 1 && g.Role == "Guest" {
		if err := mark(id, "guest"); err != nil {
			return u, err
		}
	}
	if g.Grant.Holds("metrics.read") {
		_, err = give(core.Grant{Permission: "metrics.read", Scope: core.Scope{Kind: core.ScopeEverything}})
	}
	return u, err
}

// Made gives whoever has made a project the right to work on it, unless they
// have it already. The projects module calls it in the step that stores the
// project.
func (m *Module) Made(c *core.Ctx, tx *sql.Tx, p core.Object) error {
	if c.Person == nil || c.MayIn("projects.edit", p.ID) {
		return nil
	}
	g := core.Grant{ID: core.NewID(), Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: p.ID, Name: p.Name}, Since: m.now(), By: c.Person.Name}
	// Whoever makes a project for a limited time works on it for that time.
	for _, x := range c.Person.Rights(m.now()) {
		if x.Holds("projects.create") {
			g.Until = x.Until
			if x.Until.IsZero() {
				break
			}
		}
	}
	if _, err := m.iam.Give(tx, c.Person.ID, iam.Right{Grant: g, GivenBy: c.Person.ID}); err != nil {
		return err
	}
	c.Gain(g)
	return nil
}
