package plans

import (
	"context"
	"database/sql"
	"errors"
	"iter"
	"path/filepath"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/vault"
)

// The index of all targets lies in a file of its own: it grows with the amount
// of data, and can be made again from the target, so it belongs neither into
// the records nor into their copies.
func indexPath(d paths.Dirs) string { return filepath.Join(d.Core(), "copies-index.db") }

var indexSchema = []string{`
CREATE TABLE packs (
  n INTEGER PRIMARY KEY, target TEXT NOT NULL, name TEXT NOT NULL, size INTEGER NOT NULL, at TEXT NOT NULL,
  listed INTEGER NOT NULL, idle TEXT NOT NULL DEFAULT '',
  UNIQUE (target, name)
) STRICT;
CREATE TABLE pieces (
  target TEXT NOT NULL, id BLOB NOT NULL, pack INTEGER NOT NULL REFERENCES packs(n), off INTEGER NOT NULL, len INTEGER NOT NULL,
  marked INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (target, id, pack)
) STRICT, WITHOUT ROWID;
CREATE INDEX pieces_pack ON pieces (pack);
`, `
CREATE TABLE complete (target TEXT PRIMARY KEY, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

type index struct {
	s      *core.Store
	target string
}

func (x index) Find(ctx context.Context, id vault.ID) (l vault.Loc, ok bool, err error) {
	var at string
	err = x.s.Read().QueryRowContext(ctx, `SELECT p.name, i.off, i.len, p.at FROM pieces i JOIN packs p ON p.n=i.pack WHERE i.target=? AND i.id=? ORDER BY p.at DESC, p.n DESC LIMIT 1`, x.target, id[:]).Scan(&l.Pack, &l.Off, &l.Len, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	l.At = core.ParseTime(at)
	return l, err == nil, err
}

func (x index) Add(ctx context.Context, p vault.Pack, listed bool) error {
	return x.s.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.Exec(`INSERT INTO packs (target,name,size,at,listed) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`, x.target, p.Name, p.Size, core.FormatTime(p.At), listed)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil // it is known already
		}
		n, err := r.LastInsertId()
		if err != nil {
			return err
		}
		st, err := tx.Prepare(`INSERT INTO pieces (target,id,pack,off,len) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, m := range p.Pieces {
			if _, err := st.Exec(x.target, m.ID[:], n, m.Off, m.Len); err != nil {
				return err
			}
		}
		return nil
	})
}

func (x index) pieces(ctx context.Context, n int64) ([]vault.Member, error) {
	rows, err := x.s.Read().QueryContext(ctx, `SELECT id, off, len FROM pieces WHERE pack=? ORDER BY off`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []vault.Member
	for rows.Next() {
		var m vault.Member
		var id []byte
		if err := rows.Scan(&id, &m.Off, &m.Len); err != nil {
			return nil, err
		}
		if len(id) != len(m.ID) {
			return nil, vault.ErrDamaged
		}
		copy(m.ID[:], id)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (x index) packs(ctx context.Context, where string, args ...any) ([]vault.Pack, []int64, error) {
	rows, err := x.s.Read().QueryContext(ctx, `SELECT n, name, size, at FROM packs WHERE target=? `+where, append([]any{x.target}, args...)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []vault.Pack
	var ns []int64
	for rows.Next() {
		var p vault.Pack
		var n int64
		var at string
		if err := rows.Scan(&n, &p.Name, &p.Size, &at); err != nil {
			return nil, nil, err
		}
		p.At = core.ParseTime(at)
		out, ns = append(out, p), append(ns, n)
	}
	return out, ns, rows.Err()
}

func (x index) Unlisted(ctx context.Context) ([]vault.Pack, error) {
	l, ns, err := x.packs(ctx, `AND listed=0 ORDER BY n`)
	for i := range l {
		if err == nil {
			l[i].Pieces, err = x.pieces(ctx, ns[i])
		}
	}
	return l, err
}

func (x index) Listed(ctx context.Context) error {
	_, err := x.s.Exec(ctx, `UPDATE packs SET listed=1 WHERE target=? AND listed=0`, x.target)
	return err
}

func (x index) Forget(ctx context.Context) error {
	_, err := x.s.Exec(ctx, `UPDATE pieces SET marked=0 WHERE target=? AND marked=1`, x.target)
	return err
}

// Mark marks the newest place of each piece; older places are waste.
func (x index) Mark(ctx context.Context, ids []vault.ID) error {
	return x.s.Tx(ctx, func(tx *sql.Tx) error {
		st, err := tx.Prepare(`UPDATE pieces SET marked=1 WHERE target=?1 AND id=?2 AND pack=(SELECT i.pack FROM pieces i JOIN packs p ON p.n=i.pack WHERE i.target=?1 AND i.id=?2 ORDER BY p.at DESC, p.n DESC LIMIT 1)`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, id := range ids {
			if _, err := st.Exec(x.target, id[:]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (x index) Marked(ctx context.Context, id vault.ID) (yes bool, err error) {
	err = x.s.Read().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pieces WHERE target=? AND id=? AND marked=1)`, x.target, id[:]).Scan(&yes)
	return yes, err
}

func (x index) Usage(ctx context.Context, now time.Time) ([]vault.Usage, error) {
	if err := x.s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE packs SET idle='' WHERE target=? AND idle<>'' AND EXISTS (SELECT 1 FROM pieces WHERE pack=n AND marked=1)`, x.target); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE packs SET idle=? WHERE target=? AND idle='' AND NOT EXISTS (SELECT 1 FROM pieces WHERE pack=n AND marked=1)`, core.FormatTime(now), x.target)
		return err
	}); err != nil {
		return nil, err
	}
	rows, err := x.s.Read().QueryContext(ctx, `SELECT p.name, p.size, p.idle, coalesce(sum(i.len*i.marked),0), coalesce(min(i.marked),0) FROM packs p LEFT JOIN pieces i ON i.pack=p.n WHERE p.target=? GROUP BY p.n ORDER BY p.n`, x.target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []vault.Usage
	for rows.Next() {
		var u vault.Usage
		var idle string
		if err := rows.Scan(&u.Name, &u.Size, &idle, &u.Used, &u.Whole); err != nil {
			return nil, err
		}
		if idle != "" {
			u.Idle = core.ParseTime(idle)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (x index) Pack(ctx context.Context, name string) (vault.Pack, error) {
	l, ns, err := x.packs(ctx, `AND name=?`, name)
	if err != nil {
		return vault.Pack{}, err
	}
	if len(l) == 0 {
		return vault.Pack{}, vault.ErrAbsent
	}
	l[0].Pieces, err = x.pieces(ctx, ns[0])
	return l[0], err
}

func (x index) Remove(ctx context.Context, packs []string) error {
	for len(packs) > 0 {
		n := min(len(packs), 500)
		args := []any{x.target}
		for _, p := range packs[:n] {
			args = append(args, p)
		}
		which := `(SELECT n FROM packs WHERE target=? AND name IN (?` + strings.Repeat(",?", n-1) + `))`
		if err := x.s.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`DELETE FROM pieces WHERE pack IN `+which, args...); err != nil { //nolint:gosec // the names stand in this file
				return err
			}
			_, err := tx.Exec(`DELETE FROM packs WHERE n IN `+which, args...) //nolint:gosec // the names stand in this file
			return err
		}); err != nil {
			return err
		}
		packs = packs[n:]
	}
	return nil
}

func (x index) All(ctx context.Context) iter.Seq2[vault.Pack, error] {
	return func(yield func(vault.Pack, error) bool) {
		l, ns, err := x.packs(ctx, `ORDER BY n`)
		if err != nil {
			yield(vault.Pack{}, err)
			return
		}
		for i := range l {
			if l[i].Pieces, err = x.pieces(ctx, ns[i]); !yield(l[i], err) || err != nil {
				return
			}
		}
	}
}

// drop forgets a whole target.
func (x index) drop(ctx context.Context) error {
	err := x.s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM pieces WHERE target=?`, x.target); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM packs WHERE target=?`, x.target)
		return err
	})
	return errors.Join(err, x.doubt(ctx))
}

// doubt: the target may hold more than this index knows, for example because
// the server was set back to an earlier state. It is read again before its next use.
func (x index) doubt(ctx context.Context) error {
	_, err := x.s.Exec(ctx, `DELETE FROM complete WHERE target=?`, x.target)
	return err
}

// learned returns the index of a target for a key. If the file with it was
// lost, it is made again from what lies at the target.
func (m *Module) learned(ctx context.Context, t *Target, key string, st vault.Store) (index, error) {
	x := m.index(t, key)
	known := func() (yes bool, err error) {
		err = x.s.Read().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM complete WHERE target=?)`, x.target).Scan(&yes)
		return yes, err
	}
	if yes, err := known(); yes || err != nil {
		return x, err
	}
	m.learning.Lock()
	defer m.learning.Unlock()
	if yes, err := known(); yes || err != nil {
		return x, err
	}
	k, _, err := m.open(ctx, key)
	if err != nil {
		return x, err
	}
	src := vault.Source{Store: st, Index: x}
	r, err := k.Read(src)
	if err != nil {
		return x, err
	}
	defer r.Close()
	missing, err := r.Learn(ctx, src)
	if err != nil {
		return x, err
	}
	if len(missing) > 0 { // of another key, or damaged; the packs know it, too
		n, err := r.Repair(ctx, src)
		if err != nil {
			return x, err
		}
		m.k.Log.Info("some index objects at a target belong to another key or are damaged", "target", t.ID, "objects", len(missing), "found", n)
	}
	_, err = x.s.Exec(ctx, `INSERT INTO complete VALUES (?,?) ON CONFLICT DO NOTHING`, x.target, core.FormatTime(m.now()))
	return x, err
}

// loseIn forgets places in one pack.
func (x index) loseIn(ctx context.Context, pack string, ids []vault.ID) error {
	return x.s.Tx(ctx, func(tx *sql.Tx) error {
		st, err := tx.Prepare(`DELETE FROM pieces WHERE target=?1 AND id=?2 AND pack=(SELECT n FROM packs WHERE target=?1 AND name=?3)`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, id := range ids {
			if _, err := st.Exec(x.target, id[:], pack); err != nil {
				return err
			}
		}
		return nil
	})
}

// lose forgets the newest place of a piece that turned out to be damaged.
func (x index) lose(ctx context.Context, id vault.ID) error {
	_, err := x.s.Exec(ctx, `DELETE FROM pieces WHERE target=?1 AND id=?2 AND pack=(SELECT i.pack FROM pieces i JOIN packs p ON p.n=i.pack WHERE i.target=?1 AND i.id=?2 ORDER BY p.at DESC, p.n DESC LIMIT 1)`, x.target, id[:])
	return err
}
