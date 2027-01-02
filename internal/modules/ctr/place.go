package ctr

import (
	"context"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
)

// Who may see and use a container is decided by its place (PRM-05): the
// project whose release it runs, for which it was made, or whose folder has
// its Compose file. The
// name that Compose uses for a project is only a label.

type where interface {
	Of(path string) (core.Object, bool)
	Folder(project string) string
	All() []core.Object
}

type releases interface {
	ProjectOf(app string) string
}

// place is the container as rights know it. Its identity is new after each
// update, so grants use the engine and the name.
func (m *Module) place(r *Row) core.Object {
	o := core.Object{Kind: "container", ID: r.Engine + "/" + r.Name, Name: r.Name}
	if r.Release != nil {
		if d, ok := core.Use[releases](m.k, "dep"); ok {
			o.Project = d.ProjectOf(r.Release.App)
		}
		return o
	}
	if r.own != "" { // made through NOVA for this project
		o.Project = r.own
		return o
	}
	if w, ok := core.Use[where](m.k, "prj.where"); ok && r.Folder != "" {
		if p, ok := w.Of(r.Folder); ok {
			o.Project = p.Project
		}
	}
	return o
}

// locate finds a container by its identity, or by engine and name.
func (m *Module) locate(_ context.Context, _ *core.Person, o core.Object) (out []core.Object, ok bool) {
	kind, name, named := strings.Cut(o.ID, "/")
	var found *Row
	m.every(func(r *Row) {
		if r.ID == o.ID || named && r.Engine == kind && r.Name == name && (found == nil || found.rev < r.rev) {
			x := *r
			found = &x
		}
	})
	if found == nil {
		return nil, false
	}
	return []core.Object{m.place(found)}, true
}

// named are the containers by their names. While one is exchanged, the earlier
// one can still be known under the same name; what was read last counts.
func (m *Module) named() map[string]Row {
	out := map[string]Row{}
	m.every(func(r *Row) {
		k := ruleKey(r.Engine, r.Name)
		if x, ok := out[k]; !ok || x.rev < r.rev {
			out[k] = *r
		}
	})
	return out
}

// may tells whether the person of a wish may do something with a container.
func (m *Module) may(c *core.Ctx, permission string, r *Row) bool {
	return c.MayAt(permission, m.place(r))
}

// only leaves out of a message what the person may not see.
func (m *Module) only(c *core.Ctx, l Live, shown map[string]bool) Live {
	if c.Person != nil {
		m.adopted(c, l.Rows)
	}
	if c.Person == nil || c.MayAll("containers.read") {
		return l
	}
	// What was shown before is asked again: a right can end meanwhile.
	all := map[string]Row{}
	m.every(func(r *Row) { all[r.ID] = *r })
	gone := []string(nil)
	for id := range shown {
		if r, ok := all[id]; !ok || !m.may(c, "containers.read", &r) {
			delete(shown, id)
			gone = append(gone, id)
		}
	}
	rows := []Row{}
	for i := range l.Rows {
		if r := &l.Rows[i]; m.may(c, "containers.read", r) {
			rows, shown[r.ID] = append(rows, *r), true
		}
	}
	l.Rows, l.Gone = rows, gone
	use := map[string]Need{}
	for id, u := range l.Use {
		if shown[id] {
			use[id] = u
		}
	}
	l.Use = use
	return l
}
