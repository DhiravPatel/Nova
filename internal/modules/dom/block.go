package dom

import (
	"net/url"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
)

// A single path that nobody gets any more (SEC-10). It is a route like any
// other that answers with 410: the longest match wins, so it stands before the
// folder or the application. People see it among the routes of the address and
// can remove it there too.

// Paths is offered as "dom.paths".
type Paths struct{ m *Module }

const blockID = "block-" // and the key of whoever asked for it

// Block closes the path of a web address, if its name is one of NOVA's
// addresses. It answers with that name, or with nothing if NOVA has no
// say over it. The caller decides who may do this.
func (p Paths) Block(c *core.Ctx, key, address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || len(u.Path) < 2 || strings.HasSuffix(u.Path, "/") || strings.ContainsAny(u.Path, "*") {
		return "", nil //nolint:nilerr // not an address that NOVA could serve
	}
	i := slices.IndexFunc(p.m.list(), func(r *record) bool { return r.State != off && r.Port == 0 && slices.Contains(r.Names, u.Hostname()) })
	if i < 0 {
		return "", nil
	}
	r := p.m.list()[i]
	if !slices.ContainsFunc(r.Routes, func(q Route) bool { return q.ID == blockID+key && q.Path == u.Path }) {
		l := append(cloneRoutes(r.Routes), Route{ID: blockID + key, Path: u.Path, Target: Target{Kind: closed}, Weight: 1, More: []Way{}})
		if _, err := entrance.Order(forWeb(l)); err != nil || len(l) > entrance.MaxRoutes || len(entrance.Same(forWeb(l))) > 0 {
			return "", nil //nolint:nilerr // a path that a route cannot describe, or that has a rule of its own
		}
		if err := p.m.exchange(c, func(d *draft) error {
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			x.Routes = append(slices.DeleteFunc(cloneRoutes(x.Routes), func(q Route) bool { return q.ID == blockID+key }), l[len(l)-1])
			d.versions[r.ID] = clip("closed "+u.Path, 300)
			return nil
		}); err != nil {
			return "", err
		}
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": u.Path, "target": "Closed (410)"})
	}
	return r.name(), nil
}

// Unblock removes what Block did for a key.
func (p Paths) Unblock(c *core.Ctx, key string) error {
	mine := func(q Route) bool { return q.ID == blockID+key }
	for _, r := range p.m.list() {
		i := slices.IndexFunc(r.Routes, mine)
		if i < 0 || r.State == off || len(r.Routes) < 2 {
			continue
		}
		path := r.Routes[i].Path
		if err := p.m.exchange(c, func(d *draft) error {
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			x.Routes = slices.DeleteFunc(cloneRoutes(x.Routes), mine)
			d.versions[r.ID] = clip("opened "+path, 300)
			return nil
		}); err != nil {
			return err
		}
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": path, "target": mainLabel(p.m, p.m.get(r.ID))})
	}
	return nil
}

// Blocked tells at which address something is closed for each key.
func (p Paths) Blocked() map[string]string {
	out := map[string]string{}
	for _, r := range p.m.list() {
		for _, q := range r.Routes {
			if key, ok := strings.CutPrefix(q.ID, blockID); ok && r.State != off && q.Target.Kind == closed {
				out[key] = shown(r.name())
			}
		}
	}
	return out
}
