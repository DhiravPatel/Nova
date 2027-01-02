package prj

import (
	"context"
	"fmt"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/prj"
)

// What the App store needs (APP-02): a project of its own for an application,
// which holds its address, secrets and backups together.

// ForApp makes a project with a folder that holds only a text about it. The
// name gets a number if it is taken.
func (m *Module) ForApp(c *core.Ctx, name, text string) (core.Object, error) {
	for i := 1; ; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s-%d", name, i)
		}
		folder, err := core.Call[prj.Folder](c, c.Worker(), "prj.create", prj.CreateIn{Parent: m.parent(c), Name: n, Files: []prj.NewFile{{Path: "README.md", Content: text}}})
		if err != nil {
			if fault.From(err).Code == "PRJ-01-E2" && i < 50 {
				continue
			}
			return core.Object{}, err
		}
		p := &Project{ID: core.NewID(), Name: n, Dir: folder.Path, Account: c.Person.Account, Person: c.Person.ID, Source: "template", Origin: "store", State: ready, Trusted: true, CreatedAt: core.Now(), ActiveAt: core.Now()}
		if err := m.add(c, p, nil); err != nil {
			return core.Object{}, err
		}
		follow.Tell(c, "project.created", p.object(), core.Data{"template": "store", "folder": p.Dir})
		return p.object(), nil
	}
}

// EndForApp removes a project that ForApp has made, with its folder in the
// trash. Without the token of a person, which work after a restart does not
// have, the folder stays, and left is its name.
func (m *Module) EndForApp(c *core.Ctx, id, token string) (left string, err error) {
	p := m.get(id)
	if p == nil {
		return "", nil
	}
	c = c.With(context.WithoutCancel(c))
	if c.Person == nil {
		// Work of NOVA itself removes it in the name of whom it belongs to.
		if c, err = m.k.ForPerson(c, p.Person, c.Action.Name, c.Action.Feature); err != nil {
			return p.Dir.Display(), err
		}
	}
	out, err := m.away(c, c, p, token != "", token)
	for _, x := range out.Stayed {
		left = x.Name
	}
	return left, err
}
