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
	h, _, _, err := m.HandAt(ctx, project, env, []string{program}, nil)
	return h, err
}

// HandAt is Hand for a release. It counts as each of the given programs, a
// later one before an earlier one. at names the versions of an earlier start
// (nil: today's values); names whose value of that time is not kept any more
// are returned as gone, and then nothing is handed over. used are the versions
// that were handed over.
func (m *Module) HandAt(ctx context.Context, project, env string, programs []string, at map[string]int) (h *unit.Hand, used map[string]int, gone []string, err error) {
	rank := func(target string) int { return slices.Index(programs, target) } // Every is -1
	all, err := m.uses(ctx, `WHERE project=? AND env=? AND kind=?`, project, env, part)
	if err != nil {
		return nil, nil, nil, err
	}
	all = slices.DeleteFunc(all, func(u use) bool { return u.target != Every && rank(u.target) < 0 })
	// What is said for one program comes after what is said for all.
	slices.SortStableFunc(all, func(a, b use) int { return rank(a.target) - rank(b.target) })
	best := map[string]int{}
	for _, u := range all {
		best[u.name] = rank(u.target)
	}
	h, used = &unit.Hand{Env: map[string]string{}, Files: map[string]string{}}, map[string]int{}
	ids := []string{}
	for _, u := range all {
		if rank(u.target) != best[u.name] {
			continue
		}
		n, then := at[u.name]
		if at != nil && !then {
			continue // it did not exist at that time
		}
		s, err := m.named(ctx, project, env, u.name)
		if err != nil {
			return nil, nil, nil, err
		}
		if s == nil {
			if then {
				gone = append(gone, u.name)
				continue
			}
			return nil, nil, nil, missing(u.name, env)
		}
		if s.Off {
			f := missing(u.name, env)
			f.Message = "“" + u.name + "” is switched off in " + env + "."
			f.Next = "Nothing was started. Switch it on again, or take the secret away from this program."
			return nil, nil, nil, f
		}
		if !then {
			n = s.Version
		}
		v, err := m.value(ctx, s.ID, n)
		if f := (*fault.Fault)(nil); then && errors.As(err, &f) && f.Code == "SCR-VERSION-GONE" {
			gone = append(gone, u.name)
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if delete(h.Env, u.under); u.form == "file" {
			h.Files[u.under] = v
		} else {
			h.Env[u.under] = v
		}
		h.Hide = append(h.Hide, v)
		ids = append(ids, s.ID)
		used[u.name] = n
	}
	for n := range at {
		if !slices.ContainsFunc(all, func(u use) bool { return u.name == n }) {
			gone = append(gone, n)
		}
	}
	if len(gone) > 0 {
		slices.Sort(gone)
		return nil, nil, slices.Compact(gone), nil
	}
	if len(ids) == 0 {
		return nil, used, nil, nil
	}
	return h, used, nil, m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE scr_secrets SET used_at=? WHERE id=?`, core.Now(), id); err != nil {
				return err
			}
		}
		return nil
	})
}

// VersionsOf tells which version each secret of an environment has now that
// one of the programs receives. No value is opened.
func (m *Module) VersionsOf(ctx context.Context, project, env string, programs []string) (map[string]int, error) {
	l, err := m.uses(ctx, `WHERE project=? AND env=? AND kind=?`, project, env, part)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, u := range l {
		if u.target != Every && !slices.Contains(programs, u.target) {
			continue
		}
		s, err := m.named(ctx, project, env, u.name)
		if err != nil {
			return nil, err
		}
		if s != nil {
			out[u.name] = s.Version
		}
	}
	return out, nil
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

// PrintsOf are fingerprints of the present values of one project, for finding
// them in its commits (GIT-12). The values of others are never compared, so
// that nobody learns something about them by trying.
func (m *Module) PrintsOf(ctx context.Context, project string) (redact.Prints, error) {
	p := redact.NewPrints()
	if project == "" {
		return *p, nil
	}
	l, err := m.query(ctx, `WHERE s.project=?`, project)
	if err != nil {
		return *p, err
	}
	for _, s := range l {
		v, err := m.value(ctx, s.ID, s.Version)
		if err != nil {
			return *p, err
		}
		p.Add("stored-secret", v)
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

// Shown is a secret whose value somebody could know.
type Shown struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Env  string `json:"env"`
	// Seen: the value was shown to them. Otherwise programs of the project,
	// which they could start, receive it.
	Seen bool `json:"seen"`
}

// ShownTo lists what a person could know of the secrets of a project since a
// moment, for the end of a visit (COL-07). Names only, never values.
func (m *Module) ShownTo(ctx context.Context, project, person, since string, programs bool) ([]Shown, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT s.id, s.name, s.env, EXISTS(SELECT 1 FROM scr_seen v WHERE v.secret=s.id AND v.person=? AND v.at>=?) FROM scr_secrets s WHERE s.project=? ORDER BY s.name, s.env`, person, since, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shown{}
	for rows.Next() {
		var x Shown
		if err := rows.Scan(&x.ID, &x.Name, &x.Env, &x.Seen); err != nil {
			return nil, err
		}
		if x.Seen || programs {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}
