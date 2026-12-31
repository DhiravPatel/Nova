package dbs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
)

// Comparing a database with an earlier state of it, and bringing rows or
// tables back (BKP-08). In the names here, "then" is the restored state and
// "now" the present one. After an exchange that is the other way round, so
// that rows of today can be brought over as well: then is always the second
// database and now the one that programs use.

type two struct {
	now, then *Connection
	r         *Restored
}

func (m *Module) pair(c *core.Ctx, s *spot, r *Restored) (p two, err error) {
	if s.x == nil || r.Connection == "" {
		return p, fault.New(422, "DBS-KIND", "NOVA cannot look into this kind of database.", "Use its own programs.")
	}
	l, err := m.query(c, `WHERE id=? AND removed_at=''`, r.Connection)
	if err != nil {
		return p, err
	}
	if len(l) == 0 {
		return p, fault.New(409, "DBS-FORGOTTEN", "The connection to the restored database was removed.", "Restore the copy once more.")
	}
	a, b := *s.x, *l[0]
	b.power, b.Level = m.hasPower(c, &b), LevelRead
	return two{&a, &b, r}, nil
}

// there is the name of a table in the second database. In MySQL the name of
// the database is a part of it.
func (p two) there(n dialect.Name) dialect.Name {
	if p.now.Kind != db.Postgres {
		n.Schema = p.then.Database
	}
	return n
}

func (p two) here(n dialect.Name) dialect.Name {
	if p.now.Kind != db.Postgres {
		n.Schema = p.now.Database
	}
	return n
}

type CompareIn struct {
	Restored string `json:"restored"`
}

func (in CompareIn) Object() core.Object { return RestoredIn{Restored: in.Restored}.Object() }

type TableCompared struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	State  string `json:"state"` // both, only-then, only-now
	Then   int64  `json:"then"`  // rows, -1 if not known
	Now    int64  `json:"now"`
	Exact  bool   `json:"exact"`
}

type Compared struct {
	Restored *Restored       `json:"restored"`
	Tables   []TableCompared `json:"tables"`
	// Others are views, functions and so on that are only in one of them.
	OnlyThen []string `json:"onlyThen"`
	OnlyNow  []string `json:"onlyNow"`
}

const (
	countEach = 4 * time.Second
	countAll  = 40 * time.Second
	countAt   = 4 // tables at the same time
)

func (m *Module) compare(c *core.Ctx, in CompareIn) (Compared, error) {
	out := Compared{Tables: []TableCompared{}, OnlyThen: []string{}, OnlyNow: []string{}}
	s, r, err := m.second(c, in.Restored)
	if err != nil {
		return out, err
	}
	p, err := m.pair(c, s, r)
	if err != nil {
		return out, err
	}
	out.Restored = r
	type side struct {
		rows  map[dialect.Name]int64
		other map[string]bool
	}
	read := func(x *Connection) (o side, err error) {
		o = side{map[dialect.Name]int64{}, map[string]bool{}}
		return o, m.look(c, x, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
			l, err := d.Structure(ctx, q, false)
			if err != nil {
				return err
			}
			for _, t := range l.Objects {
				switch {
				case t.Part || t.System:
				case t.Kind == "table" || t.Kind == "partitioned":
					o.rows[p.here(t.Name)] = t.Rows
				default:
					o.other[t.Kind+" "+t.Name.Name] = true
				}
			}
			return nil
		})
	}
	now, err := read(p.now)
	if err != nil {
		return out, err
	}
	then, err := read(p.then)
	if err != nil {
		return out, err
	}
	for n, rows := range then.rows {
		t := TableCompared{Schema: n.Schema, Name: n.Name, State: "only-then", Then: rows, Now: -1}
		if k, ok := now.rows[n]; ok {
			t.State, t.Now = "both", k
		}
		out.Tables = append(out.Tables, t)
	}
	for n, rows := range now.rows {
		if _, ok := then.rows[n]; !ok {
			out.Tables = append(out.Tables, TableCompared{Schema: n.Schema, Name: n.Name, State: "only-now", Then: -1, Now: rows})
		}
	}
	for n := range then.other {
		if !now.other[n] {
			out.OnlyThen = append(out.OnlyThen, n)
		}
	}
	for n := range now.other {
		if !then.other[n] {
			out.OnlyNow = append(out.OnlyNow, n)
		}
	}
	slices.Sort(out.OnlyThen)
	slices.Sort(out.OnlyNow)
	slices.SortFunc(out.Tables, func(a, b TableCompared) int {
		return strings.Compare(a.Schema+"\x00"+a.Name, b.Schema+"\x00"+b.Name)
	})
	// Estimates say nothing about three missing rows, so everything is counted
	// that can be counted soon. The smallest first.
	order := make([]int, len(out.Tables))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		size := func(t TableCompared) int64 { return max(t.Then, 0) + max(t.Now, 0) }
		return int(min(max(size(out.Tables[a])-size(out.Tables[b]), -1), 1))
	})
	ctx, cancel := context.WithTimeout(c, countAll)
	defer cancel()
	sub := c.With(ctx)
	count := func(x *Connection, n dialect.Name) (rows int64, ok bool) {
		err := m.look(sub, x, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
			w, err := d.Count(dialect.Table{Object: dialect.Object{Name: n}}, nil)
			if err == nil {
				rows, err = counted(ctx, q, w, countEach.Milliseconds())
			}
			return err
		})
		return rows, err == nil
	}
	turns := make(chan int)
	done := make(chan struct{})
	for range countAt {
		go func() {
			defer func() { done <- struct{}{} }()
			for i := range turns {
				t := &out.Tables[i] // each has only one reader
				n, a, b := dialect.Name{Schema: t.Schema, Name: t.Name}, true, true
				if t.State != "only-now" {
					if v, ok := count(p.then, p.there(n)); ok {
						t.Then = v
					} else {
						a = false
					}
				}
				if t.State != "only-then" {
					if v, ok := count(p.now, n); ok {
						t.Now = v
					} else {
						b = false
					}
				}
				t.Exact = a && b
			}
		}()
	}
	for _, i := range order {
		if ctx.Err() == nil {
			turns <- i
		}
	}
	close(turns)
	for range countAt {
		<-done
	}
	return out, c.Err()
}

// ---- Rows ------------------------------------------------------------------

type CompareRowsIn struct {
	CompareIn
	Schema string    `json:"schema"`
	Table  string    `json:"table"`
	After  []db.Cell `json:"after,omitempty"`
}

// RowChanged is a row that is in both with other values.
type RowChanged struct {
	Key map[string]db.Cell `json:"key"`
	Old map[string]db.Cell `json:"old"` // then
	Now map[string]db.Cell `json:"now"`
}

type RowsCompared struct {
	Columns []dialect.Column `json:"columns"`
	Key     []string         `json:"key"`
	// Rows are missing now. Each is complete.
	Rows    []map[string]db.Cell `json:"rows"`
	Changed []RowChanged         `json:"changed"`
	Covered []string             `json:"covered"`
	// Looked is how many rows this answer has compared.
	Looked int64     `json:"looked"`
	Next   []db.Cell `json:"next"` // empty at the end
	// Differs: the table has other columns now; only the common ones count.
	Differs bool `json:"differs"`
}

const (
	comparePage = 1000 // keys at once
	compareShow = 200  // differences in one answer
	compareTime = 20 * time.Second
)

func (m *Module) compareRows(c *core.Ctx, in CompareRowsIn) (RowsCompared, error) {
	out := RowsCompared{Columns: []dialect.Column{}, Key: []string{}, Rows: []map[string]db.Cell{}, Changed: []RowChanged{}, Covered: []string{}, Next: []db.Cell{}}
	s, r, err := m.second(c, in.Restored)
	if err != nil {
		return out, err
	}
	p, err := m.pair(c, s, r)
	if err != nil {
		return out, err
	}
	begin := time.Now()
	err = m.differ(c, p, dialect.Name{Schema: in.Schema, Name: in.Table}, in.After, func(t both) error {
		out.Columns, out.Key, out.Differs = t.columns, t.now.Unique, t.differs
		var err error
		out.Covered, err = m.covered(c, p.now, t.now, false)
		return err
	}, func(l []dialect.Change, looked int64, next []db.Cell) (bool, error) {
		out.Looked += looked
		for _, x := range l {
			if x.Kind == "insert" {
				out.Rows = append(out.Rows, shown(x.New, out.Covered))
			} else {
				out.Changed = append(out.Changed, RowChanged{Key: x.Key, Old: shown(x.New, out.Covered), Now: shown(x.Old, out.Covered)})
			}
		}
		out.Next = append([]db.Cell{}, next...)
		return len(out.Rows)+len(out.Changed) < compareShow && time.Since(begin) < compareTime, nil
	})
	return out, err
}

func shown(row map[string]db.Cell, hide []string) map[string]db.Cell {
	out := map[string]db.Cell{}
	for n, v := range row {
		if slices.Contains(hide, n) && !v.Null {
			v = db.String("•••")
		}
		if !v.Binary && len(v.Text) > db.CellMax {
			v.Size, v.Text = len(v.Text), strings.ToValidUTF8(v.Text[:db.CellMax], "")
		} else if v.Binary && len(v.Text) > db.CellMax {
			v.Text = v.Text[:db.CellMax/4*4]
		}
		out[n] = v
	}
	return out
}

// both is one table in both states.
type both struct {
	now, then dialect.Table
	columns   []dialect.Column // in both of them
	differs   bool
}

func (m *Module) match(ctx context.Context, p two, n dialect.Name, a, b *db.Session, d dialect.Dialect) (t both, err error) {
	if t.now, err = d.Table(ctx, a, p.here(n)); err != nil {
		return t, err
	}
	if t.then, err = d.Table(ctx, b, p.there(n)); err != nil {
		return t, err
	}
	if len(t.now.Unique) == 0 {
		return t, fault.New(422, "DBS-NO-KEY", "This table has no unique key, so its rows cannot be told apart.", "Look at both tables, or bring the whole database back.")
	}
	if !slices.Equal(t.now.Unique, t.then.Unique) {
		return t, fault.New(422, "DBS-OTHER-KEY", "This table had another key at that moment, so its rows cannot be compared.", "Look at both tables side by side.")
	}
	for _, x := range t.then.Columns {
		i := slices.IndexFunc(t.now.Columns, func(y dialect.Column) bool { return y.Name == x.Name })
		if i < 0 || t.now.Columns[i].Class != x.Class {
			t.differs = true
			continue
		}
		t.differs = t.differs || t.now.Columns[i].Type != x.Type
		t.columns = append(t.columns, t.now.Columns[i])
	}
	t.differs = t.differs || len(t.then.Columns) != len(t.now.Columns)
	t.now.CanUpdate, t.then.CanUpdate = false, false // reads do not hold any row
	return t, nil
}

// differ walks through a table of the restored state in the order of its key
// and looks up the same rows in the present one. So it needs little memory,
// however large the table is. each gets the changes that would bring the old
// state back, and says whether to go on.
func (m *Module) differ(c *core.Ctx, p two, n dialect.Name, after []db.Cell, first func(both) error, each func(l []dialect.Change, looked int64, next []db.Cell) (bool, error)) error {
	return m.look(c, p.now, func(ctx context.Context, a *db.Session, d dialect.Dialect) error {
		return m.look(c, p.then, func(ctx context.Context, b *db.Session, _ dialect.Dialect) error {
			t, err := m.match(ctx, p, n, a, b, d)
			if err != nil {
				return err
			}
			if err := first(t); err != nil {
				return err
			}
			for {
				rows, next, err := m.page(ctx, b, d, t.then, after)
				if err != nil {
					return err
				}
				l, err := m.changesOf(ctx, a, d, t, rows)
				if err != nil {
					return err
				}
				on, err := each(l, int64(len(rows)), next)
				if err != nil || !on || len(next) == 0 {
					return err
				}
				after = next
			}
		})
	})
}

// page reads the next rows of a table by its key, all values complete.
func (m *Module) page(ctx context.Context, q *db.Session, d dialect.Dialect, t dialect.Table, after []db.Cell) (out []map[string]db.Cell, next []db.Cell, err error) {
	k, err := d.ReadPage(ctx, q, t, dialect.Page{Only: t.Unique, Rows: comparePage, After: after})
	if err != nil {
		return nil, nil, err
	}
	l := make([]dialect.Change, 0, len(k.Rows))
	for _, r := range k.Rows {
		l = append(l, dialect.Change{Kind: "delete", Key: named(k.Columns, r)})
	}
	found, err := m.whole(ctx, q, d, t, l)
	if err != nil {
		return nil, nil, err
	}
	for _, x := range l {
		if r, ok := found[keyOf(t, x)]; ok {
			out = append(out, r)
		}
	}
	return out, k.Next, nil
}

// whole reads complete rows by their keys.
func (m *Module) whole(ctx context.Context, q *db.Session, d dialect.Dialect, t dialect.Table, l []dialect.Change) (map[string]map[string]db.Cell, error) {
	t.CanUpdate = false
	w, err := d.Copy(t, l)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]db.Cell{}
	for _, x := range w {
		r, err := q.All(ctx, db.Query{SQL: x.SQL, Args: x.Args, Whole: true, TimeoutMs: 60_000})
		if err != nil {
			return nil, err
		}
		if r.Cut || broken(r) {
			return nil, fault.New(413, "BKP-LONG-VALUES", "This table holds values that are too large to be compared.", "Look at both tables side by side, or bring the whole database back.")
		}
		for _, row := range r.Rows {
			n := named(r.Columns, row)
			out[keyOf(t, dialect.Change{Key: n})] = n
		}
	}
	return out, nil
}

// changesOf are the changes that would make the given rows of then be now.
func (m *Module) changesOf(ctx context.Context, a *db.Session, d dialect.Dialect, t both, rows []map[string]db.Cell) ([]dialect.Change, error) {
	l := make([]dialect.Change, 0, len(rows))
	for _, r := range rows {
		l = append(l, dialect.Change{Kind: "delete", Key: only(r, t.now.Unique)})
	}
	now, err := m.whole(ctx, a, d, t.now, l)
	if err != nil {
		return nil, err
	}
	out := []dialect.Change{}
	for i, r := range rows {
		have, ok := now[keyOf(t.now, l[i])]
		x := dialect.Change{Kind: "update", Key: l[i].Key, Old: map[string]db.Cell{}, New: map[string]db.Cell{}}
		if !ok {
			x = dialect.Change{Kind: "insert", New: map[string]db.Cell{}}
		}
		for _, col := range t.columns {
			switch {
			case !ok && (!col.Computed || col.Counting):
				x.New[col.Name] = r[col.Name]
			case ok && !col.Computed && r[col.Name] != have[col.Name]:
				x.New[col.Name], x.Old[col.Name] = r[col.Name], have[col.Name]
			}
		}
		if len(x.New) > 0 {
			out = append(out, x)
		}
	}
	return out, nil
}

// ---- Bringing back ---------------------------------------------------------

type BringIn struct {
	Restored string `json:"restored"`
	Name     string `json:"name"` // of the original database
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	// Keys of single rows; empty for all that What says.
	Keys []map[string]db.Cell `json:"keys,omitempty"`
	What string               `json:"what"` // missing, all (also changed ones)
}

func (in BringIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Restored, Name: in.Name}
}

type BringDone struct {
	Schema  string `json:"schema"`
	Table   string `json:"table"`
	Made    bool   `json:"made"`    // the table itself was missing
	Rows    int64  `json:"rows"`    // that were missing
	Changed int64  `json:"changed"` // that have their old values again
	// Copies take it back, the last one first (databases.copies.back).
	Copies []string `json:"copies"`
}

func (m *Module) bring(c *core.Ctx, in BringIn) (core.JobInfo, error) {
	if in.What != "missing" && in.What != "all" {
		return core.JobInfo{}, fault.Invalid("what", "Choose the missing rows, or also the changed ones.")
	}
	if len(in.Keys) > changesMax {
		return core.JobInfo{}, tooMany()
	}
	s, r, err := m.second(c, in.Restored)
	if err != nil {
		return core.JobInfo{}, err
	}
	if s.name != in.Name {
		return core.JobInfo{}, renamedFault()
	}
	if _, err := m.pair(c, s, r); err != nil {
		return core.JobInfo{}, err
	}
	if s.x.Level == LevelRead {
		return core.JobInfo{}, readOnly(s.x)
	}
	if s.x.Stage {
		return core.JobInfo{}, fault.New(409, "DBS-ENDED", "This version of MySQL gets no more repairs, so NOVA only reads and copies it.", "Move to MySQL 8.4 to change data here.")
	}
	c.Note("moment", r.Moment)
	c.Note("way", "tables")
	c.Note("table", in.Table)
	c.Note("rows", len(in.Keys))
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.bring", Title: "Bring back “" + in.Table + "”", Object: s.object(), CanStop: true, StopEffect: "Rows that are back already stay. Each part of them can be taken back.", Locks: []string{"database:" + s.id}},
		func(j *core.Job) (any, error) { return m.bringTable(j, s, r, in) })
}

func (m *Module) bringTable(j *core.Job, s *spot, r *Restored, in BringIn) (BringDone, error) {
	out := BringDone{Schema: in.Schema, Table: in.Table, Copies: []string{}}
	p, err := m.pair(j.Ctx, s, r)
	if err != nil {
		return out, err
	}
	j.Step("Comparing “" + in.Table + "”")
	n := dialect.Name{Schema: in.Schema, Name: in.Table}
	gone := false
	err = m.look(j.Ctx, p.now, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
		_, err := d.Table(ctx, q, p.here(n))
		if gone = err != nil && fault.From(err).Code == "DBS-NO-TABLE"; gone {
			return nil
		}
		return err
	})
	if err != nil {
		return out, err
	}
	if gone {
		if len(in.Keys) > 0 {
			return out, fault.New(409, "DBS-NO-TABLE", "The table is missing altogether.", "Bring the whole table back.")
		}
		return m.remake(j, p, n, out)
	}
	var t both
	write := func(l []dialect.Change) error {
		if in.What == "missing" {
			l = slices.DeleteFunc(l, func(x dialect.Change) bool { return x.Kind != "insert" })
		}
		if len(l) == 0 {
			return nil
		}
		copyID := ""
		err := m.change(j.Ctx, p.now, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
			_, _, err := m.apply(ctx, q, d, t.now, l, func(back []dialect.Change) (err error) {
				copyID, err = m.saveCopy(j.Ctx, p.now, &copyOf{table: t.now, why: "restore", back: back})
				return err
			})
			return err
		})
		if err != nil {
			if copyID != "" {
				_ = m.dropCopy(context.WithoutCancel(j), copyID)
			}
			return err
		}
		for _, x := range l {
			if x.Kind == "insert" {
				out.Rows++
			} else {
				out.Changed++
			}
		}
		out.Copies = append(out.Copies, copyID)
		return nil
	}
	defer func() {
		if k := out.Rows + out.Changed; k > 0 {
			j.EmitFor("database.rows-changed", s.object(), core.Data{"database": s.name, "table": in.Table, "count": k})
		}
	}()
	if len(in.Keys) > 0 {
		var l []dialect.Change
		err := m.look(j.Ctx, p.now, func(ctx context.Context, a *db.Session, d dialect.Dialect) error {
			return m.look(j.Ctx, p.then, func(ctx context.Context, b *db.Session, _ dialect.Dialect) (err error) {
				if t, err = m.match(ctx, p, n, a, b, d); err != nil {
					return err
				}
				ask := []dialect.Change{}
				for _, k := range in.Keys {
					ask = append(ask, dialect.Change{Kind: "delete", Key: k})
				}
				found, err := m.whole(ctx, b, d, t.then, ask)
				if err != nil {
					return err
				}
				rows := []map[string]db.Cell{}
				for _, x := range ask {
					r, ok := found[keyOf(t.then, x)]
					if !ok {
						return fault.New(404, "DBS-NO-ROW", "A chosen row is not in the restored database.", "Compare again.")
					}
					rows = append(rows, r)
				}
				l, err = m.changesOf(ctx, a, d, t, rows)
				return err
			})
		})
		if err != nil {
			return out, err
		}
		j.Step("Writing the rows")
		return out, write(l)
	}
	var wait []dialect.Change
	var looked int64
	err = m.differ(j.Ctx, p, n, nil, func(b both) error { t = b; return nil }, func(l []dialect.Change, k int64, next []db.Cell) (bool, error) {
		looked += k
		j.Progress(looked, -1, "rows")
		if wait = append(wait, l...); len(wait) < changesMax-comparePage && len(next) > 0 {
			return true, nil
		}
		err := write(wait)
		wait = nil
		return err == nil, err
	})
	return out, err
}

// remake brings a table back that does not exist any more, with its indexes,
// relations and rights.
func (m *Module) remake(j *core.Job, p two, n dialect.Name, out BringDone) (BringDone, error) {
	j.Step("Creating the table “" + n.Name + "” again")
	hard := fault.New(422, "BKP-TABLE-ALONE", "This table cannot be made again by itself, because it is tied to other parts of the database.", "Exchange the whole database, or create the table by hand and bring its rows back.")
	err := m.change(j.Ctx, p.now, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
		return m.look(j.Ctx, p.then, func(ctx context.Context, b *db.Session, _ dialect.Dialect) (err error) {
			t, err := d.Table(ctx, b, p.there(n))
			if err != nil {
				return err
			}
			// What would bring the table back after a removal is all of it.
			steps, err := d.Edits(&t, t.Name, []dialect.Edit{{Do: "drop-table"}})
			if err != nil {
				return err
			}
			i := slices.IndexFunc(steps, func(s dialect.Step) bool { return s.Undo != "" })
			if i < 0 {
				return hard
			}
			last := steps[i]
			there, err := d.Named(p.there(n))
			if err != nil {
				return err
			}
			here, err := d.Named(p.here(n))
			if err != nil {
				return err
			}
			run := func(sql string) error {
				_, err := q.All(ctx, db.Query{SQL: sql, Rows: 1, TimeoutMs: holdLong.Milliseconds()})
				return err
			}
			pg := p.now.Kind == db.Postgres
			begin := func() error { return q.Begin(ctx, db.Begin{HoldMs: holdLong.Milliseconds()}) }
			made, open := false, pg
			if pg {
				if err := begin(); err != nil {
					return err
				}
			}
			defer func() {
				if err == nil {
					return
				}
				back, end := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
				defer end()
				if open {
					_ = q.Rollback(back)
				}
				if made && !pg {
					_, e := q.All(back, db.Query{SQL: "DROP TABLE " + here, Rows: 1, TimeoutMs: 30_000})
					if e != nil {
						m.k.Log.Warn("a table that was half brought back is left", "table", n.Name, "err", e)
					}
				}
			}()
			if err := run(strings.Replace(last.Undo, "CREATE TABLE "+there+" ", "CREATE TABLE "+here+" ", 1)); err != nil {
				return err
			}
			made = true
			if !pg {
				// Here a new table is final at once, so the step begins after it.
				if err := begin(); err != nil {
					return err
				}
				open = true
			}
			if out.Rows, err = m.refill(ctx, j, q, b, d, p.here(n), t); err != nil {
				return err
			}
			for _, sql := range last.UndoLast {
				if err := run(strings.ReplaceAll(sql, there, here)); err != nil {
					return err
				}
			}
			return q.Commit(ctx)
		})
	})
	if err != nil {
		out.Rows = 0
		return out, err
	}
	m.changed(p.now.ID)
	out.Made = true
	j.EmitFor("database.structure-changed", core.Object{Kind: "database", ID: p.now.ID, Name: p.now.Name, Project: p.now.Project}, core.Data{"database": p.now.Name, "table": n.Name, "change": "restored"})
	return out, nil
}

// refill copies all rows of a table into a new one.
func (m *Module) refill(ctx context.Context, j *core.Job, q, b *db.Session, d dialect.Dialect, to dialect.Name, t dialect.Table) (int64, error) {
	l := db.Load{Schema: to.Schema, Table: to.Name, TimeoutMs: holdLong.Milliseconds()}
	for _, c := range t.Columns {
		if !c.Computed || c.Counting {
			l.Columns, l.Classes = append(l.Columns, c.Name), append(l.Classes, c.Class)
		}
	}
	var done int64
	told := func(n int) { done += int64(n); j.Progress(done, max(t.Rows, done), "rows") }
	if len(t.Unique) > 0 {
		var after []db.Cell
		over := false
		_, err := q.Load(ctx, l, func() ([][]db.Cell, error) {
			if over {
				return nil, nil
			}
			rows, next, err := m.page(ctx, b, d, t, after)
			if err != nil {
				return nil, err
			}
			after, over = next, len(next) == 0
			out := make([][]db.Cell, len(rows))
			for i, r := range rows {
				for _, c := range l.Columns {
					out[i] = append(out[i], r[c])
				}
			}
			told(len(out))
			if len(out) == 0 {
				return nil, nil
			}
			return out, nil
		})
		return done, err
	}
	from, err := d.Named(t.Name)
	if err != nil {
		return 0, err
	}
	cols, err := quoted(d, t, l.Columns)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	blocks, end := make(chan [][]db.Cell), make(chan error, 1)
	go func() {
		_, err := b.Run(ctx, db.Query{SQL: "SELECT " + strings.Join(cols, ", ") + " FROM " + from, Stream: true, Whole: true, TimeoutMs: holdLong.Milliseconds()}, nil, func(l [][]db.Cell) error {
			select {
			case blocks <- l:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		end <- err
		close(blocks)
	}()
	_, err = q.Load(ctx, l, func() ([][]db.Cell, error) {
		for {
			x, ok := <-blocks
			if !ok {
				return nil, <-end
			}
			if len(x) > 0 {
				if broken(db.Result{Rows: x}) {
					return nil, errors.New("dbs: a value is too large to be brought back")
				}
				told(len(x))
				return x, nil
			}
		}
	})
	return done, err
}
