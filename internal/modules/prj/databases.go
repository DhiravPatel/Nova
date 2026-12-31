package prj

import (
	"context"
	"maps"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// forDatabases is offered as "dbs.projects".
type forDatabases struct{ m *Module }

func (s forDatabases) Seen(p *core.Person) []dbs.Project {
	return s.these(func(q *Project) bool { return s.m.sees(p, q) })
}

func (s forDatabases) All() []dbs.Project { return s.these(func(*Project) bool { return true }) }

func (s forDatabases) these(ok func(*Project) bool) []dbs.Project {
	out := []dbs.Project{}
	for _, q := range s.m.list(ok) {
		out = append(out, dbs.Project{ID: q.ID, Name: q.Name, Account: q.Account, Person: q.Person, Dir: string(q.Dir)})
	}
	return out
}

// Values are what programs of the project receive, for finding the address of
// its database. They hold secrets and stay in Core.
func (s forDatabases) Values(ctx context.Context, project string) ([]dbs.Value, error) {
	secret := map[string]map[string]string{}
	if x, ok := core.Use[*scr.Module](s.m.k, "scr"); ok {
		l, err := x.Carry(ctx, project)
		if err != nil {
			return nil, err
		}
		for _, v := range l {
			if v.Off {
				continue // withdrawn
			}
			if secret[v.Env] == nil {
				secret[v.Env] = map[string]string{}
			}
			secret[v.Env][v.Name] = v.Value
		}
	}
	out := []dbs.Value{}
	for _, env := range environments {
		plain, _, err := s.m.plain(ctx, project, env)
		if err != nil {
			return nil, err
		}
		all, _, err := resolve(plain, secret[env])
		if err != nil {
			all = plain // variables in a circle: what can be read is enough here
		}
		if all == nil {
			all = map[string]string{}
		}
		maps.Copy(all, secret[env])
		for _, n := range slices.Sorted(maps.Keys(all)) {
			out = append(out, dbs.Value{Env: env, Name: n, Value: all[n]})
		}
	}
	return out, nil
}

func (s forDatabases) Store(c *core.Ctx, project, env, name, value string) error {
	p, err := s.m.find(c, project)
	if err != nil {
		return err
	}
	x, ok := core.Use[*scr.Module](s.m.k, "scr")
	if !ok {
		return fault.Unavailable("The store for secrets")
	}
	// Every program of the project may need its database.
	use := []string{}
	for _, a := range (forSecrets{s.m}).Programs(p.ID) {
		use = append(use, a.ID)
	}
	_, err = x.Store(c, scr.StoreIn{ValueIn: scr.ValueIn{Value: value, Anyway: true}, Project: p.ID, Envs: []string{env}, Name: name, Note: "Address of its database", Use: use, Replace: true})
	return err
}
