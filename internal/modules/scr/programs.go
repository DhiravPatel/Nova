package scr

import (
	"context"
	"database/sql"
	"slices"
)

// OnlyOf lists the secrets of a project that go to one program and nowhere
// else. No value is opened.
func (m *Module) OnlyOf(ctx context.Context, project, program string) ([]*Secret, error) {
	uses, err := m.uses(ctx, `WHERE project=?`, project)
	if err != nil {
		return nil, err
	}
	type key struct{ env, name string }
	mine, others := map[key]bool{}, map[key]bool{}
	for _, u := range uses {
		if u.kind == part && u.target == program {
			mine[key{u.env, u.name}] = true
		} else {
			others[key{u.env, u.name}] = true
		}
	}
	l, err := m.query(ctx, `WHERE s.project=? ORDER BY s.name, s.env`, project)
	return slices.DeleteFunc(l, func(s *Secret) bool {
		k := key{s.Env, s.Name}
		return !mine[k] || others[k]
	}), err
}

// Release takes all secrets away from a program that no longer exists. With
// remove, those that only it had are deleted; their names are returned.
func (m *Module) Release(ctx context.Context, project, program string, remove bool) ([]string, error) {
	names := []string{}
	var only []*Secret
	if remove {
		var err error
		if only, err = m.OnlyOf(ctx, project, program); err != nil {
			return names, err
		}
	}
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, s := range only {
			if err := drop(tx, s.ID); err != nil {
				return err
			}
			names = append(names, s.Name)
		}
		_, err := tx.Exec(`DELETE FROM scr_uses WHERE project=? AND kind=? AND target=?`, project, part, program)
		return err
	})
	slices.Sort(names)
	return slices.Compact(names), err
}
