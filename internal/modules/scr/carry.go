package scr

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
)

// Carried is a secret in a backup copy of its project (BKP-03, BKP-09). It has
// its value, so it may only go into something that is closed with the key of
// the copies, never into an answer, a record or a log.
type Carried struct {
	Env    string       `json:"env"`
	Name   string       `json:"name"`
	Kind   string       `json:"kind"`
	Note   string       `json:"note,omitempty"`
	Ends   string       `json:"ends,omitempty"`
	Hidden bool         `json:"hidden,omitempty"`
	Off    bool         `json:"off,omitempty"`
	Value  string       `json:"value"`
	Uses   []CarriedUse `json:"uses,omitempty"`
}

// CarriedUse is a program that receives it.
type CarriedUse struct {
	Target string `json:"target"`
	Form   string `json:"form"`
	Under  string `json:"under"`
}

// Carry returns the secrets of a project with their present values.
func (m *Module) Carry(ctx context.Context, project string) ([]Carried, error) {
	out := []Carried{}
	if project == "" {
		return out, nil
	}
	l, err := m.query(ctx, `WHERE s.project=? ORDER BY s.env, s.name`, project)
	if err != nil {
		return nil, err
	}
	uses, err := m.uses(ctx, `WHERE project=? AND kind=?`, project, part)
	if err != nil {
		return nil, err
	}
	for _, s := range l {
		x := Carried{Env: s.Env, Name: s.Name, Kind: s.Kind, Note: s.Note, Ends: s.Ends, Hidden: s.Hidden, Off: s.Off}
		if x.Value, err = m.value(ctx, s.ID, s.Version); err != nil {
			return nil, err
		}
		for _, u := range uses {
			if u.env == s.Env && u.name == s.Name {
				x.Uses = append(x.Uses, CarriedUse{u.target, u.form, u.under})
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// Bring stores carried secrets with a project. A name that has a value already
// keeps it unless replace is set; the earlier value then stays as a version.
// The caller has checked that the person may restore.
func (m *Module) Bring(c *core.Ctx, project string, l []Carried, replace bool) (n int, err error) {
	for _, x := range l {
		if !known(x.Env) || !nameRule.MatchString(x.Name) || project == "" {
			continue // written by another version
		}
		old, err := m.named(c, project, x.Env, x.Name)
		if err != nil {
			return n, err
		}
		if old != nil {
			if !replace {
				continue
			}
			v, err := m.value(c, old.ID, old.Version)
			if err != nil {
				return n, err
			}
			if v == x.Value {
				continue
			}
		}
		if !slices.Contains(kinds, x.Kind) {
			x.Kind = ""
		}
		if _, err := m.store(c, StoreIn{ValueIn: ValueIn{Value: x.Value, Anyway: true}, Project: project, Envs: []string{x.Env}, Name: x.Name, Kind: x.Kind, Ends: x.Ends, Note: x.Note, Hidden: x.Hidden, Replace: replace}); err != nil {
			return n, err
		}
		if err := m.k.Tx(c, func(tx *sql.Tx) error {
			for _, u := range x.Uses {
				if u.Form != "file" {
					u.Form = "variable"
				}
				if _, err := tx.Exec(`INSERT INTO scr_uses VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, project, x.Env, x.Name, part, u.Target, u.Form, u.Under, core.Now(), c.Person.ID); err != nil {
					return err
				}
			}
			if !x.Off {
				return nil
			}
			_, err := tx.Exec(`UPDATE scr_secrets SET off=1 WHERE project=? AND env=? AND name=?`, project, x.Env, x.Name)
			return err
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
