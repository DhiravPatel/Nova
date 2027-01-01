package dbs

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/seal"
)

const (
	copyLife = 7 * 24 * time.Hour
	// Changed rows are read again one by one, removed ones only once.
	copyChanged = 5_000
	copyRemoved = 50_000
	copyBytes   = 32 << 20
	partRows    = 500
)

// copyOf holds the old state of rows: the changes that bring it back.
type copyOf struct {
	table dialect.Table
	d     dialect.Dialect
	why   string
	verb  string
	old   []map[string]db.Cell
	back  []dialect.Change
	undo  []string // statements that make room for the rows again
}

// before reads the rows that a typed statement will change. It returns nil if
// that is not possible: the way back is then only the open step, and the
// person is told (OpenView.Copied).
func (m *Module) before(c *core.Ctx, x *Connection, s *db.Session, one judge.Statement, values map[string]db.Cell, expected int64) (*copyOf, error) {
	if one.Verb != "update" && one.Verb != "delete" || len(one.Targets) != 1 {
		return nil, nil
	}
	limit := copyChanged
	if one.Verb == "delete" {
		limit = copyRemoved
	}
	if expected < 0 || expected > int64(limit) {
		return nil, nil
	}
	q, ok := one.Before()
	if !ok {
		return nil, nil
	}
	q, args, err := bind(x, q, values)
	if err != nil {
		return nil, err
	}
	d, err := dialect.For(s.Hello)
	if err != nil {
		return nil, err
	}
	t, err := d.Table(c, s, m.place(x, one.Targets[0]))
	if err != nil || len(t.Unique) == 0 {
		return nil, nil //nolint:nilerr // the statement itself will say what is wrong
	}
	r, err := s.All(c, db.Query{SQL: q, Args: args, Rows: limit + 1, Bytes: copyBytes, Whole: true, TimeoutMs: 60_000})
	if err != nil {
		return nil, err
	}
	if r.Cut || len(r.Rows) > limit || broken(r) {
		return nil, nil
	}
	k := &copyOf{table: t, d: d, why: one.Verb, verb: one.Verb}
	for _, row := range r.Rows {
		k.old = append(k.old, named(r.Columns, row))
	}
	return k, nil
}

// broken tells whether a value was too long to be kept completely.
func broken(r db.Result) bool {
	for _, row := range r.Rows {
		for _, v := range row {
			if v.Size > db.WholeMax || !v.Binary && v.Size > 0 {
				return true
			}
		}
	}
	return false
}

func named(cols []db.Column, row []db.Cell) map[string]db.Cell {
	out := make(map[string]db.Cell, len(cols))
	for i, c := range cols {
		out[c.Name] = row[i]
	}
	return out
}

func only(row map[string]db.Cell, names []string) map[string]db.Cell {
	out := make(map[string]db.Cell, len(names))
	for _, n := range names {
		out[n] = row[n]
	}
	return out
}

// after completes the copy inside the same step: what was changed is read
// again, so that the way back notices later changes by others.
func (k *copyOf) after(ctx context.Context, s *db.Session) error {
	for _, old := range k.old {
		key := only(old, k.table.Unique)
		x := dialect.Change{Kind: "delete", Key: key, Old: old}
		var now map[string]db.Cell
		if k.verb == "update" {
			x = dialect.Change{Kind: "update", Key: key}
			q, err := k.d.Conflict(k.table, x)
			if err != nil {
				return err
			}
			r, err := s.All(ctx, db.Query{SQL: q.SQL, Args: q.Args, Rows: 2, Whole: true, TimeoutMs: 10_000})
			if err != nil {
				return err
			}
			if len(r.Rows) != 1 || broken(r) {
				return fault.New(409, "DBS-KEY-CHANGED", "This statement changes the values by which rows are told apart, so NOVA could not bring the old rows back.", "Change the key columns of single rows in the table instead.")
			}
			now = named(r.Columns, r.Rows[0])
			x.Old, x.New = map[string]db.Cell{}, map[string]db.Cell{}
			for n, v := range now {
				if v != old[n] {
					x.Old[n], x.New[n] = old[n], v
				}
			}
			if len(x.New) == 0 {
				continue
			}
		}
		b, err := k.d.Reverse(k.table, x, old, now)
		if err != nil {
			return err
		}
		k.back = append(k.back, b)
	}
	k.old = nil
	return nil
}

func (m *Module) box() (*seal.Box, error) { return seal.Load(m.k.Dirs.MasterKey(), "dbs.copies") }

// saveCopy stores the way back. Rows are content of others, so they are sealed.
func (m *Module) saveCopy(c *core.Ctx, x *Connection, k *copyOf) (string, error) {
	if len(k.back) == 0 && len(k.undo) == 0 {
		return "", nil
	}
	b, err := m.box()
	if err != nil {
		return "", err
	}
	id := core.NewID()
	return id, m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO dbs_copies (id, connection, schema, name, why, rows, person, at, until, undo) VALUES (?,?,?,?,?,?,?,?,?,?)`, id, x.ID, k.table.Schema, k.table.Name.Name, k.why, len(k.back), c.Person.ID, core.Now(), core.FormatTime(m.now().Add(copyLife)), string(raw(append([]string{}, k.undo...)))); err != nil {
			return err
		}
		for n := 0; n*partRows < len(k.back); n++ {
			var z bytes.Buffer
			w := gzip.NewWriter(&z)
			if err := errors.Join(json.NewEncoder(w).Encode(k.back[n*partRows:min(len(k.back), (n+1)*partRows)]), w.Close()); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO dbs_copy_parts VALUES (?,?,?)`, id, n, b.Seal(z.Bytes(), id, strconv.Itoa(n))); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Module) dropCopy(ctx context.Context, id string) error {
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_copies WHERE id=?`, id)
	return err
}

func (m *Module) copyParts(ctx context.Context, id string) (out []dialect.Change, err error) {
	b, err := m.box()
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT n, body FROM dbs_copy_parts WHERE copy=? ORDER BY n`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var body []byte
		if err := rows.Scan(&n, &body); err != nil {
			return nil, err
		}
		if body, err = b.Open(body, id, strconv.Itoa(n)); err != nil {
			return nil, err
		}
		z, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		var l []dialect.Change
		if err := json.NewDecoder(io.LimitReader(z, 1<<30)).Decode(&l); err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, rows.Err()
}

type CopyView struct {
	ID     string `json:"id"`
	Schema string `json:"schema"`
	Name   string `json:"name"`
	At     string `json:"at"`
	By     string `json:"by"`
	Rows   int64  `json:"rows"`
	Until  string `json:"until"`
	Why    string `json:"why"` // update, delete, grid, import
	Undone bool   `json:"undone"`
}

type CopiesOut struct {
	Copies []CopyView `json:"copies"`
}

func (m *Module) copies(c *core.Ctx, in OneIn) (CopiesOut, error) {
	out := CopiesOut{Copies: []CopyView{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT id, schema, name, at, person, rows, until, why, undone_at<>'' FROM dbs_copies WHERE connection=? AND until>? ORDER BY at DESC, id LIMIT 200`, x.ID, core.FormatTime(m.now()))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v CopyView
		if err := rows.Scan(&v.ID, &v.Schema, &v.Name, &v.At, &v.By, &v.Rows, &v.Until, &v.Why, &v.Undone); err != nil {
			return out, err
		}
		out.Copies = append(out.Copies, v)
	}
	for i := range out.Copies {
		if p, err := m.k.IDs.Person(c, out.Copies[i].By); err == nil {
			out.Copies[i].By = p.Name
		} else {
			out.Copies[i].By = ""
		}
	}
	return out, rows.Err()
}

type CopyIn struct {
	Connection string `json:"connection"`
	Copy       string `json:"copy"`
}

func (in CopyIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type ChangedOut struct {
	Changed int `json:"changed"`
}

// copyBack writes the old rows again, all of them or none. A row that somebody
// has changed since then stops it, because its new state would be lost.
func (m *Module) copyBack(c *core.Ctx, in CopyIn) (ChangedOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return ChangedOut{}, err
	}
	var n dialect.Name
	var undone, undo string
	err = m.k.DB().QueryRowContext(c, `SELECT schema, name, undone_at, undo FROM dbs_copies WHERE id=? AND connection=? AND until>?`, in.Copy, x.ID, core.FormatTime(m.now())).Scan(&n.Schema, &n.Name, &undone, &undo)
	if errors.Is(err, sql.ErrNoRows) {
		return ChangedOut{}, fault.NotFound()
	}
	if err != nil {
		return ChangedOut{}, err
	}
	if undone != "" {
		return ChangedOut{}, fault.New(409, "DBS-UNDONE", "These rows were brought back already.", "Look at the table.")
	}
	l, err := m.copyParts(c, in.Copy)
	if err != nil {
		return ChangedOut{}, err
	}
	c.Note("table", n.Name)
	c.Note("rows", len(l))
	if len(undoList(undo)) > 0 && !c.MayAt("databases.structure", x.place()) {
		return ChangedOut{}, fault.Forbidden("databases.structure")
	}
	err = m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		steps := []dialect.Step{}
		for i, q := range undoList(undo) {
			steps = append(steps, dialect.Step{Statement: dialect.Statement{SQL: q, Shown: q}, Outside: true, Part: i})
		}
		if _, err := dialect.Perform(ctx, s, steps, nil); err != nil {
			return err
		}
		if len(steps) > 0 {
			m.changed(x.ID)
		}
		if len(l) == 0 {
			return nil
		}
		t, err := d.Table(ctx, s, n)
		if err != nil {
			return err
		}
		// In reverse order, so that rows that refer to each other fit.
		_, _, err = m.apply(ctx, s, d, t, reversed(l), nil)
		return err
	})
	if err != nil {
		return ChangedOut{}, err
	}
	c.Emit("database.rows-changed", core.Data{"database": x.Name, "table": n.Name, "count": len(l)})
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `UPDATE dbs_copies SET undone_at=? WHERE id=?`, core.Now(), in.Copy)
	return ChangedOut{len(l)}, err
}

func reversed(l []dialect.Change) []dialect.Change {
	out := make([]dialect.Change, len(l))
	for i, x := range l {
		out[len(l)-1-i] = x
	}
	return out
}
