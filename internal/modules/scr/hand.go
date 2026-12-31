package scr

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Hand returns what one program of a project receives at its start (SCR-02):
// only the secrets that were assigned to it (SCR-R3). If one of them has no
// value, nothing is returned and the program must not start. The caller has
// checked that the person may start the program.
func (m *Module) Hand(ctx context.Context, project, env, program string) (*unit.Hand, error) {
	l, err := m.uses(ctx, `WHERE project=? AND env=? AND kind=? AND target IN (?,?)`, project, env, part, program, Every)
	if err != nil {
		return nil, err
	}
	h := &unit.Hand{Env: map[string]string{}, Files: map[string]string{}}
	// What is said for one program comes after what is said for all.
	slices.SortStableFunc(l, func(a, b use) int {
		if a.target == b.target {
			return 0
		}
		if a.target == Every {
			return -1
		}
		return 1
	})
	own := map[string]bool{}
	for _, u := range l {
		own[u.name] = own[u.name] || u.target != Every
	}
	ids := []string{}
	for _, u := range l {
		if u.target == Every && own[u.name] {
			continue
		}
		s, err := m.named(ctx, project, env, u.name)
		if err != nil {
			return nil, err
		}
		if s == nil {
			return nil, missing(u.name, env)
		}
		if s.Off {
			f := missing(u.name, env)
			f.Message = "“" + u.name + "” is switched off in " + env + "."
			f.Next = "Nothing was started. Switch it on again, or take the secret away from this program."
			return nil, f
		}
		v, err := m.value(ctx, s.ID, s.Version)
		if err != nil {
			return nil, err
		}
		if delete(h.Env, u.under); u.form == "file" {
			h.Files[u.under] = v
		} else {
			h.Env[u.under] = v
		}
		h.Hide = append(h.Hide, v)
		ids = append(ids, s.ID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return h, m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE scr_secrets SET used_at=? WHERE id=?`, core.Now(), id); err != nil {
				return err
			}
		}
		return nil
	})
}

// Have tells which names have a value that at least one program of the project
// receives, for the comparison with what the code asks for (PRJ-06).
func (m *Module) Have(ctx context.Context, project, env string) (map[string]*Secret, error) {
	l, err := m.query(ctx, `WHERE s.project=? AND s.env=?`, project, env)
	if err != nil {
		return nil, err
	}
	out := map[string]*Secret{}
	for _, s := range l {
		out[s.Name] = s
	}
	uses, err := m.uses(ctx, `WHERE project=? AND env=?`, project, env)
	for _, u := range uses {
		if s := out[u.name]; s != nil {
			s.Uses = append(s.Uses, Use{Env: u.env, Kind: u.kind, Target: u.target, Form: u.form, Under: u.under})
		}
	}
	return out, err
}

// Prints are fingerprints of all present values, for hiding them in logs of
// every kind (LOG-10). They have a new key each time.
func (m *Module) Prints(ctx context.Context) (redact.Prints, error) {
	p := redact.NewPrints()
	l, err := m.query(ctx, ``)
	if err != nil {
		return *p, err
	}
	for _, s := range l {
		v, err := m.value(ctx, s.ID, s.Version)
		if err != nil {
			return *p, err
		}
		p.Add("secret", v)
	}
	return *p, nil
}

// Keep stores access data of another module, for example of a target for
// backups. It belongs to the whole server and appears in the list, where only
// administrators see it. An empty id creates a new one.
func (m *Module) Keep(ctx context.Context, person, id, name, note, value string) (string, error) {
	k, err := m.open(ctx)
	if err != nil {
		return "", err
	}
	if !nameRule.MatchString(name) || value == "" || len(value) > valueMax {
		return "", errors.New("scr: name or value")
	}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		if id != "" {
			_, err := m.add(tx, k, id, value, person, true)
			return err
		}
		kind, origin, _ := recognise(name, value)
		s := &Secret{Name: name, Kind: kind, Origin: origin, Owner: person, Note: note}
		if err := m.create(tx, k, s, value, person); err != nil {
			return err
		}
		id = s.ID
		_, err := tx.Exec(`INSERT INTO scr_uses VALUES ('','',?,'module',?,'variable',?,?,?)`, name, note, name, core.Now(), person)
		return err
	})
	return id, err
}

// Kept returns what Keep has stored.
func (m *Module) Kept(ctx context.Context, id string) (string, error) {
	l, err := m.query(ctx, `WHERE s.id=? AND s.project=''`, id)
	if err != nil {
		return "", err
	}
	if len(l) == 0 {
		return "", fault.NotFound()
	}
	if l[0].Off {
		return "", missing(l[0].Name, "").With("off", true)
	}
	v, err := m.value(ctx, id, l[0].Version)
	if err == nil {
		_, err = m.k.Records.Exec(ctx, `UPDATE scr_secrets SET used_at=? WHERE id=?`, core.Now(), id)
	}
	return v, err
}

// Drop removes what Keep has stored.
func (m *Module) Drop(ctx context.Context, id string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error { return drop(tx, id) })
}
