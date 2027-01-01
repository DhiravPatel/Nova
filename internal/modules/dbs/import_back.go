package dbs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
)

// An import into a new table is taken back by removing the table, as long as
// it is exactly as the import has left it. For that its content is summed up.
// In a table that existed, the rows themselves are kept (copies.go).

const (
	printRows  = 2_000_000
	printBytes = 1 << 30
)

var errLarge = errors.New("dbs: too large for a print")

// contentPrint is a sum over all rows. It does not depend on their order.
func contentPrint(ctx context.Context, s *db.Session, d dialect.Dialect, t dialect.Table) (rows int64, print string, err error) {
	table, err := d.Named(t.Name)
	if err != nil {
		return 0, "", err
	}
	cols, err := quoted(d, t, nil)
	if err != nil {
		return 0, "", err
	}
	var sum [4]uint64
	var bytes int64
	h := sha256.New()
	var head [10]byte
	_, err = s.Run(ctx, db.Query{SQL: "SELECT " + strings.Join(cols, ", ") + " FROM " + table, Stream: true, Whole: true, TimeoutMs: (5 * time.Minute).Milliseconds()}, nil, func(l [][]db.Cell) error {
		for _, r := range l {
			h.Reset()
			for _, c := range r {
				head[0], head[1] = 0, 0
				if c.Null {
					head[0] = 1
				}
				if c.Binary {
					head[1] = 1
				}
				binary.BigEndian.PutUint64(head[2:], uint64(len(c.Text)))
				h.Write(head[:])
				h.Write([]byte(c.Text))
				bytes += int64(len(c.Text))
			}
			var one [sha256.Size]byte
			h.Sum(one[:0])
			for i := range sum {
				sum[i] += binary.BigEndian.Uint64(one[i*8:])
			}
		}
		if rows += int64(len(l)); rows > printRows || bytes > printBytes {
			return errLarge
		}
		return nil
	})
	return rows, fmt.Sprintf("%016x", sum), err
}

// quoted are the names of columns for a statement; only may be nil for all.
func quoted(d dialect.Dialect, t dialect.Table, only []string) ([]string, error) {
	if only == nil {
		for _, c := range t.Columns {
			only = append(only, c.Name)
		}
	}
	out := make([]string, len(only))
	for i, n := range only {
		q, err := d.Quote(n)
		if err != nil {
			return nil, err
		}
		out[i] = q
	}
	return out, nil
}

// noteNew writes down how the new table looks, before it becomes final.
func (i *intake) noteNew(ctx context.Context) error {
	if i.out.Rows > printRows {
		return i.forgetNew(ctx)
	}
	rows, print, err := contentPrint(ctx, i.s, i.d, i.t)
	if errors.Is(err, errLarge) {
		return i.forgetNew(ctx)
	}
	if err != nil {
		return err
	}
	if err := i.m.noteImport(ctx, i.j.Ctx, i.record, i.x, i.t.Name, "new", i.t.Mark, rows, print); err != nil {
		return err
	}
	i.out.Copy = i.record
	return nil
}

func (i *intake) forgetNew(ctx context.Context) error {
	return i.m.forgetImport(context.WithoutCancel(ctx), i.record)
}

// importBack takes a whole import back.
func (m *Module) importBack(c *core.Ctx, in CopyIn) (ChangedOut, error) {
	x, err := m.importable(c, in.Connection)
	if err != nil {
		return ChangedOut{}, err
	}
	var n dialect.Name
	var mark, print string
	var rows int64
	err = m.k.DB().QueryRowContext(c, `SELECT schema, name, mark, rows, print FROM dbs_imports WHERE id=? AND connection=? AND state='new' AND until>?`, in.Copy, x.ID, core.FormatTime(m.now())).Scan(&n.Schema, &n.Name, &mark, &rows, &print)
	if errors.Is(err, sql.ErrNoRows) {
		return m.copyBack(c, in)
	}
	if err != nil {
		return ChangedOut{}, err
	}
	if !c.MayAt("databases.structure", x.place()) {
		return ChangedOut{}, fault.Forbidden("databases.structure")
	}
	c.Note("table", n.Name)
	c.Note("rows", rows)
	if err := m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		return removeNew(ctx, s, d, x.Kind, n, mark, print, rows)
	}); err != nil {
		return ChangedOut{}, err
	}
	m.changed(x.ID)
	c.Emit("database.structure-changed", core.Data{"database": x.Name, "object": n.Name, "kind": "drop-table"})
	return ChangedOut{int(rows)}, m.forgetImport(context.WithoutCancel(c), in.Copy)
}

// removeNew drops a table if nobody has touched it since the import. Nobody can
// touch it between the look and the end either.
func removeNew(ctx context.Context, s *db.Session, d dialect.Dialect, kind string, n dialect.Name, mark, print string, rows int64) error {
	table, err := d.Named(n)
	if err != nil {
		return err
	}
	do := func(ctx context.Context, sql string) error {
		_, err := s.All(ctx, db.Query{SQL: sql, Rows: 1, TimeoutMs: 60_000})
		return err
	}
	my := kind == db.MySQL || kind == db.MariaDB
	if my {
		if err := do(ctx, "LOCK TABLES "+table+" WRITE"); err != nil {
			return err
		}
	} else if err := s.Begin(ctx, db.Begin{HoldMs: holdLong.Milliseconds()}); err != nil {
		return err
	}
	err = func() error {
		if kind == db.Postgres {
			if err := do(ctx, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
		}
		t, err := d.Table(ctx, s, n)
		if err != nil {
			return err
		}
		have, now, err := contentPrint(ctx, s, d, t)
		if err != nil && !errors.Is(err, errLarge) {
			return err
		}
		if t.Mark != mark || have != rows || now != print {
			return fault.New(409, "DBS-CHANGED-SINCE", "The table “"+n.Name+"” was changed after the import, so NOVA does not remove it.", "Look at the table. You can remove it yourself in its structure.")
		}
		return do(ctx, "DROP TABLE "+table)
	}()
	if err == nil && !my {
		return s.Commit(ctx)
	}
	c, end := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer end()
	if my {
		if do(c, "UNLOCK TABLES") != nil {
			s.Close()
		}
	} else if s.Rollback(c) != nil {
		s.Close()
	}
	return err
}

// cleanImports removes the empty tables that interrupted imports have left in
// databases that make a new table final at once.
func (m *Module) cleanImports(ctx context.Context) error {
	type left struct {
		id, connection string
		n              dialect.Name
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, connection, schema, name FROM dbs_imports WHERE state='left' LIMIT 20`)
	if err != nil {
		return err
	}
	defer rows.Close()
	l := []left{}
	for rows.Next() {
		var x left
		if err := rows.Scan(&x.id, &x.connection, &x.n.Schema, &x.n.Name); err != nil {
			return err
		}
		l = append(l, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	c := m.k.System(ctx, "databases.import", "DBS-13")
	for _, x := range l {
		con, err := m.query(ctx, `WHERE id=? AND removed_at=''`, x.connection)
		if err != nil {
			return err
		}
		if len(con) == 1 && con[0].Level != LevelRead {
			if err := m.change(c, con[0], func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
				t, err := d.Table(ctx, s, x.n)
				if fault.From(err) != nil && fault.From(err).Status == 404 {
					return nil
				}
				if err != nil {
					return err
				}
				q, err := d.Count(t, nil)
				if err != nil {
					return err
				}
				if n, err := counted(ctx, s, q, 60_000); err != nil || n > 0 {
					return err // whoever wrote into it wants it
				}
				table, err := d.Named(x.n)
				if err != nil {
					return err
				}
				_, err = s.All(ctx, db.Query{SQL: "DROP TABLE " + table, Rows: 1, TimeoutMs: 60_000})
				return err
			}); err != nil {
				m.k.Log.Info("a table of an interrupted import is still there", "err", err)
				continue // the next round tries again
			}
			m.changed(x.connection)
		}
		if err := m.forgetImport(ctx, x.id); err != nil {
			return err
		}
	}
	return nil
}
