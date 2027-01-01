package dbs

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
)

// locate finds the project of a database (PRM-05). It goes by many names: its
// connection, a file that somebody has opened, a database that NOVA installed,
// one that a copy was made of or that was restored, and one that was found.
func (m *Module) locate(ctx context.Context, p *core.Person, o core.Object) ([]core.Object, bool) {
	at := func(name, project string) ([]core.Object, bool) {
		return []core.Object{{Kind: "database", ID: o.ID, Name: name, Project: project}}, true
	}
	m.mu.Lock()
	f := m.files[o.ID]
	m.mu.Unlock()
	if f != nil {
		if p == nil || f.owner != p.ID {
			return nil, false
		}
		// The rights on the file are asked again each time.
		return m.k.Places(ctx, p, core.Object{Kind: "file", ID: f.File})
	}
	if l, err := m.query(ctx, `WHERE id=?`, o.ID); err != nil {
		return nil, false
	} else if len(l) == 1 {
		return at(l[0].Name, l[0].Project)
	}
	if l, err := m.installed(ctx, `WHERE id=?`, o.ID); err != nil {
		return nil, false
	} else if len(l) == 1 {
		return at(l[0].Name, l[0].Project)
	}
	spot := o.ID
	if l, err := m.restoredOnes(ctx, `WHERE id=?`, o.ID); err != nil {
		return nil, false
	} else if len(l) == 1 {
		spot = l[0].Database
	}
	c := m.k.System(ctx, "databases.find", "DBS-02")
	if s, err := m.spot(c, spot); err == nil {
		return at(s.name, s.project)
	}
	l, _ := m.server(c, false)
	for _, f := range l {
		if f.ID != o.ID {
			continue
		}
		c.Person = &core.Person{ID: "nova", State: "active", Roles: []string{"Administrator"}} // to be told of all projects
		if l, err := m.dressFound(c, []Found{f}, nil); err == nil && len(l) == 1 {
			return at(l[0].Name, l[0].Project)
		}
	}
	return nil, false
}

func (m *Module) locateQuery(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
	l, err := m.savedQuery(ctx, `WHERE id=?`, o.ID)
	if err != nil || len(l) != 1 {
		return nil, false
	}
	return []core.Object{l[0].place()}, true
}
