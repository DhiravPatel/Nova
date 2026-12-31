package dbs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
)

const (
	blockRows  = 5_000
	blockBytes = 4 << 20
	// rejectMax ends an import that is wrong from the beginning.
	rejectMax = 100_000
	reasonsIn = 20 // reasons that a fault carries itself
	holdLong  = 10 * time.Minute
)

// intake is one import while it runs. Everything happens in one open step: at
// the end all good lines count, or nothing was changed.
type intake struct {
	m   *Module
	j   *core.Job
	x   *Connection
	in  ImportIn
	src *source
	s   *db.Session
	d   dialect.Dialect
	t   dialect.Table

	out     ImportDone
	reasons []BadLine
	exist   int64 // rows that exist already although none may
	file    *rejects

	cols    []string // of the table
	classes []string
	from    []int // the place of each in a row of the file
	clash   string
	size    int // rows of the next block

	keep   bool // the way back can still be kept
	back   []dialect.Change
	kept   int64
	made   bool
	record string // in dbs_imports
}

// line is one row on its way.
type line struct {
	n     int64
	raw   []db.Cell // as in the file, for the list of rejected lines
	cells []db.Cell
}

func (i *intake) rows() (ImportDone, error) {
	err := i.m.change(i.j.Ctx, i.x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		i.s, i.d, i.made = s, d, len(i.in.Make) > 0
		if err := i.begin(ctx); err != nil {
			return i.undo(ctx, err)
		}
		if err := i.read(ctx); err != nil {
			return i.undo(ctx, err)
		}
		return i.finish(ctx)
	})
	if i.file != nil {
		err = errors.Join(err, i.file.drop()) // nothing happens to one that was kept
	}
	return i.out, err
}

func (i *intake) begin(ctx context.Context) error {
	i.j.Step("Preparing the table")
	var steps []dialect.Step
	if i.made {
		var err error
		if steps, err = makeTable(i.d, i.in); err != nil {
			return err
		}
		i.record = core.NewID()
	}
	outside := slices.ContainsFunc(steps, func(s dialect.Step) bool { return s.Outside })
	if outside {
		// This database makes a new table final at once. The note lets the next
		// start remove it if NOVA is interrupted.
		if err := i.m.noteImport(ctx, i.j.Ctx, i.record, i.x, i.in.table(), "running", "", 0, ""); err != nil {
			return err
		}
		if _, err := dialect.Perform(ctx, i.s, steps, nil); err != nil {
			i.made = false // nothing to remove: the name may belong to another table
			_ = i.m.forgetImport(ctx, i.record)
			return err
		}
	}
	if err := i.s.Begin(ctx, db.Begin{HoldMs: holdLong.Milliseconds()}); err != nil {
		return err
	}
	if !outside {
		for _, q := range steps {
			if err := i.do(ctx, q.SQL); err != nil {
				return err
			}
		}
	}
	if i.x.Kind == db.Postgres {
		// Rules that are only looked at in the end would hide which line is bad.
		if err := i.do(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
			return err
		}
	}
	var err error
	if i.t, err = i.d.Table(ctx, i.s, i.in.table()); err != nil {
		return err
	}
	if err := checkMap(i.in, i.t); err != nil {
		return err
	}
	for _, from := range mapped(i.in) {
		to := i.in.Map[from]
		for _, c := range i.t.Columns {
			if c.Name == to {
				i.cols, i.classes = append(i.cols, to), append(i.classes, c.Class)
			}
		}
	}
	keyed := len(i.t.Unique) > 0
	for _, k := range i.t.Unique {
		keyed = keyed && slices.Contains(i.cols, k)
	}
	// Without the key in the file no row can exist already.
	if i.clash = "stop"; keyed && !i.made {
		i.clash = i.in.Exists
	}
	i.keep, i.size = keyed && !i.made, blockRows
	return nil
}

func (i *intake) do(ctx context.Context, sql string) error {
	_, err := i.s.All(ctx, db.Query{SQL: sql, Rows: 1, TimeoutMs: 60_000})
	return err
}

// undo takes everything back. What it was called for is what counts.
func (i *intake) undo(ctx context.Context, why error) error {
	c, end := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer end()
	if err := i.s.Rollback(c); err != nil {
		i.s.Close()
	}
	i.out.Rows, i.out.Skipped = 0, 0
	if i.made && i.x.Kind != db.Postgres && i.x.Kind != db.SQLite {
		if err := i.dropNew(c); err != nil {
			i.m.k.Log.Warn("an unfinished table was not removed", "err", err)
			_, _ = i.m.k.Records.Exec(c, `UPDATE dbs_imports SET state='left' WHERE id=?`, i.record)
			return fault.From(explain(why, i.x)).WithWork("The new table “" + i.in.Name + "” is still there. NOVA removes it as soon as the database answers again.")
		}
		_ = i.m.forgetImport(c, i.record)
	}
	return why
}

func (i *intake) dropNew(ctx context.Context) error {
	n, err := i.d.Named(i.in.table())
	if err != nil {
		return err
	}
	return i.do(ctx, "DROP TABLE "+n)
}

// read brings the rows of the file block by block.
func (i *intake) read(ctx context.Context) error {
	src, err := tables.Open(i.src.Input, i.in.Format, mapped(i.in))
	if err != nil {
		return err
	}
	defer src.Close()
	names := mapped(i.in)
	for _, n := range names {
		at := slices.Index(src.Columns(), n)
		if at < 0 {
			return fault.Invalid("map", "The file has no column “"+n+"”. Look at it again.")
		}
		i.from = append(i.from, at)
	}
	i.file = &rejects{m: i.m, format: i.in.Format, columns: src.Columns()}
	i.j.Step("Bringing in the rows")
	block, bytes := make([]line, 0, i.size), 0
	flush := func() error {
		if i.keep && i.tooMany(len(block)) {
			i.keep, i.back = false, nil
		}
		if err := i.block(ctx, block); err != nil {
			return err
		}
		i.j.Progress(i.src.read.Load(), i.src.bytes, "bytes")
		block, bytes = block[:0], 0
		return nil
	}
	for {
		r, err := src.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		l := line{n: r.Line, raw: r.Cells}
		reason := r.Bad
		if reason == "" {
			if l.cells, reason, err = i.convert(r); err != nil {
				return err
			}
		}
		if reason != "" {
			if err := i.reject(l, reason); err != nil {
				return err
			}
			continue
		}
		for _, c := range l.cells {
			bytes += len(c.Text) + 8
		}
		if block = append(block, l); len(block) >= i.size || bytes >= blockBytes {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if o, ok := src.(interface{ Others() []string }); ok {
		i.out.Unread = o.Others()
	}
	return flush()
}

// convert makes the values of a row fit their columns.
func (i *intake) convert(r tables.Row) ([]db.Cell, string, error) {
	out := make([]db.Cell, len(i.cols))
	for k, at := range i.from {
		c := r.Cells[at]
		if c.Null && i.classes[k] == db.Text && i.in.Format.Kind == tables.CSV && i.notNull(i.cols[k]) {
			c = db.String("") // in separated text both look the same
		}
		v, reason, err := tables.Value(c, i.classes[k], i.in.Format, r.Native != nil && r.Native[at])
		var u *tables.Unsure
		if errors.As(err, &u) {
			f := fault.New(422, "DBS-UNSURE", fmt.Sprintf("“%s” in line %d can be read in several ways.", u.Example, r.Line), "Say how it is meant, and start again. NOVA does not guess.")
			return nil, "", f.With("line", r.Line).With("ambiguous", u)
		}
		if err != nil {
			return nil, "", err
		}
		if reason != "" {
			return nil, "“" + i.cols[k] + "”: " + reason, nil
		}
		out[k] = v
	}
	return out, "", nil
}

func (i *intake) notNull(name string) bool {
	return slices.ContainsFunc(i.t.Columns, func(c dialect.Column) bool { return c.Name == name && !c.Nullable })
}

// block checks what can be checked here, and writes the rest.
func (i *intake) block(ctx context.Context, l []line) error {
	changes := make([]dialect.Change, len(l))
	for k, x := range l {
		row := make(map[string]db.Cell, len(i.cols))
		for n, c := range i.cols {
			row[c] = x.cells[n]
		}
		changes[k] = dialect.Change{Kind: "insert", New: row}
	}
	bad := map[int]string{}
	for _, p := range i.m.checkChanges(i.t, i.d, changes) {
		if bad[p.Row] == "" {
			bad[p.Row] = strings.TrimPrefix("“"+p.Column+"”: ", "“”: ") + p.Message
		}
	}
	good := l[:0:0]
	for k, x := range l {
		if bad[k] == "" {
			good = append(good, x)
		} else if err := i.reject(x, bad[k]); err != nil {
			return err
		}
	}
	before := i.out.Rejected
	for part := range slices.Chunk(good, i.part()) {
		if err := halve(ctx, i.s, part, i.put, func(x line, f *db.Failure) error {
			if f.Class == db.FailUnique && i.clash == "stop" && !i.made {
				i.exist++
			}
			return i.reject(x, reasonOf(f))
		}); err != nil {
			return err
		}
	}
	// Many bad lines are found quicker in small blocks.
	if i.out.Rejected > before {
		i.size = max(200, i.size/4)
	} else {
		i.size = min(blockRows, i.size*2)
	}
	return nil
}

// part is how many rows go into one statement.
func (i *intake) part() int {
	if i.clash == "stop" {
		return blockRows
	}
	return max(1, min(1_000, 30_000/len(i.cols)))
}

// put writes rows that are thought to be good.
func (i *intake) put(ctx context.Context, l []line) error {
	rows := make([][]db.Cell, len(l))
	for k, x := range l {
		rows[k] = x.cells
	}
	old, err := i.present(ctx, rows)
	if err != nil {
		return err
	}
	var skipped int64
	if i.clash == "stop" {
		given := false
		_, err = i.s.Load(ctx, db.Load{Schema: i.in.Schema, Table: i.in.Name, Columns: i.cols, Classes: i.classes, TimeoutMs: holdLong.Milliseconds()}, func() ([][]db.Cell, error) {
			if given {
				return nil, nil
			}
			given = true
			return rows, nil
		})
	} else {
		var q dialect.Statement
		var d db.Done
		if q, err = i.d.Insert(i.t, i.cols, rows, i.clash); err != nil {
			return err
		}
		var n int64
		if i.clash == "skip" && i.my() {
			if n, err = i.count(ctx); err != nil {
				return err
			}
		}
		d, err = i.s.Run(ctx, db.Query{SQL: q.SQL, Args: q.Args, TimeoutMs: holdLong.Milliseconds()}, nil, nil)
		if err == nil && i.clash == "skip" {
			// MySQL counts rows that it only looked at.
			if i.my() {
				if d.Affected, err = i.count(ctx); err != nil {
					return err
				}
				d.Affected -= n
			}
			skipped = int64(len(l)) - d.Affected
		}
	}
	if err != nil {
		return err
	}
	if err := i.remember(ctx, rows, old); err != nil {
		return err
	}
	i.out.Rows += int64(len(l)) - skipped
	i.out.Skipped += skipped
	return nil
}

func (i *intake) my() bool { return i.x.Kind == db.MySQL || i.x.Kind == db.MariaDB }

func (i *intake) count(ctx context.Context) (int64, error) {
	q, err := i.d.Count(i.t, nil)
	if err != nil {
		return 0, err
	}
	return counted(ctx, i.s, q, holdLong.Milliseconds())
}

// halve writes a block. If a line in it is bad, both halves are tried, until
// the bad ones stand alone; everything else is written. MySQL takes back a
// failed statement by itself, so there put may only write with one.
func halve[T any](ctx context.Context, s *db.Session, l []T, put func(context.Context, []T) error, bad func(T, *db.Failure) error) error {
	if len(l) == 0 {
		return nil
	}
	point := func(sql string) error {
		if s.Hello.Kind == db.MySQL || s.Hello.Kind == db.MariaDB {
			return nil
		}
		_, err := s.All(ctx, db.Query{SQL: sql, Rows: 1, TimeoutMs: 60_000})
		return err
	}
	if err := point("SAVEPOINT nova_block"); err != nil {
		return err
	}
	err := put(ctx, l)
	if err == nil {
		return point("RELEASE SAVEPOINT nova_block")
	}
	f := db.Failed(err)
	if f == nil || ctx.Err() != nil || !faulty(f) {
		return err
	}
	if err := point("ROLLBACK TO SAVEPOINT nova_block"); err != nil {
		return err
	}
	if err := point("RELEASE SAVEPOINT nova_block"); err != nil {
		return err
	}
	if len(l) == 1 {
		return bad(l[0], f)
	}
	if err := halve(ctx, s, l[:len(l)/2], put, bad); err != nil {
		return err
	}
	return halve(ctx, s, l[len(l)/2:], put, bad)
}

// faulty failures are about what was sent, not about the database.
func faulty(f *db.Failure) bool {
	switch f.Class {
	case db.FailUnique, db.FailReference, db.FailEmpty, db.FailCheck, db.FailValue, db.FailSyntax, db.FailColumn, db.FailTable, db.FailOther:
		return true
	}
	return false
}

func reasonOf(f *db.Failure) string {
	s := map[string]string{db.FailUnique: "A row with this value exists already.", db.FailReference: "The row belongs to one that does not exist.", db.FailEmpty: "A value is missing.",
		db.FailCheck: "A rule of the table refuses this.", db.FailValue: "A value does not fit."}[f.Class]
	what := f.Message
	if f.Detail != "" {
		what += " (" + f.Detail + ")"
	}
	return strings.TrimSpace(s + " " + short(strings.Join(strings.Fields(what), " "), 500))
}

// tooMany estimates from what was read whether the file has more rows than can
// be taken back, so that no time is spent on the first of them.
func (i *intake) tooMany(waiting int) bool {
	seen := i.out.Rows + i.out.Skipped + i.out.Rejected + int64(waiting)
	read := i.src.read.Load()
	// Reading is a little ahead, so the estimate is too low rather than too high.
	return seen >= 1000 && read > 1<<20 && float64(seen)/float64(read)*float64(i.src.bytes) > copyRemoved*1.2
}

// ---- the way back ----------------------------------------------------------

// present reads the rows with these keys as they are now.
func (i *intake) present(ctx context.Context, rows [][]db.Cell) ([]map[string]db.Cell, error) {
	if !i.keep {
		return nil, nil
	}
	if len(i.back)+len(rows) > copyRemoved {
		i.keep, i.back = false, nil
		return nil, nil
	}
	l := make([]dialect.Change, 0, len(rows))
	for _, r := range rows {
		key := make(map[string]db.Cell, len(i.t.Unique))
		for _, k := range i.t.Unique {
			key[k] = r[slices.Index(i.cols, k)]
		}
		l = append(l, dialect.Change{Kind: "update", Key: key})
	}
	stm, err := i.d.Copy(i.t, l)
	if err != nil {
		return nil, err
	}
	out := []map[string]db.Cell{}
	for _, q := range stm {
		r, err := i.s.All(ctx, db.Query{SQL: q.SQL, Args: q.Args, Whole: true, Bytes: copyBytes, TimeoutMs: 120_000})
		if err != nil {
			return nil, err
		}
		if r.Cut || broken(r) {
			i.keep, i.back = false, nil
			return nil, nil
		}
		for _, row := range r.Rows {
			for _, c := range row {
				i.kept += int64(len(c.Text)) + 16
			}
			out = append(out, named(r.Columns, row))
		}
	}
	if i.kept > copyBytes {
		i.keep, i.back = false, nil
	}
	return out, nil
}

// remember compares the rows with what was there before.
func (i *intake) remember(ctx context.Context, rows [][]db.Cell, old []map[string]db.Cell) error {
	now, err := i.present(ctx, rows)
	if err != nil || !i.keep {
		return err
	}
	id := func(row map[string]db.Cell) string {
		s := ""
		for _, k := range i.t.Unique {
			s += fmt.Sprintf("%q", row[k].Text)
		}
		return s
	}
	was := make(map[string]map[string]db.Cell, len(old))
	for _, o := range old {
		was[id(o)] = o
	}
	for _, n := range now {
		c := dialect.Change{Kind: "insert"}
		o, existed := was[id(n)]
		if existed {
			if c.Kind = "update"; sameRow(o, n) {
				continue
			}
		}
		b, err := i.d.Reverse(i.t, c, o, n)
		if err != nil {
			i.keep, i.back = false, nil
			return nil //nolint:nilerr // without a way back, as with a large file
		}
		i.back = append(i.back, b)
	}
	return nil
}

func sameRow(a, b map[string]db.Cell) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return len(a) == len(b)
}

// ---- the end ---------------------------------------------------------------

func (i *intake) reject(l line, reason string) error {
	i.out.Rejected++
	if len(i.reasons) < reasonsIn {
		i.reasons = append(i.reasons, BadLine{l.n, reason})
	}
	if err := i.file.add(l, reason); err != nil {
		return err
	}
	if i.out.Rejected >= rejectMax {
		return i.refusal("The first " + thousands(rejectMax) + " rejected lines ended the import.")
	}
	return nil
}

// refusal is DBS-13-E1 with everything that a person needs to correct the file.
func (i *intake) refusal(work string) error {
	id, err := i.file.keep(i.j.Ctx, i.x, i.src.Name)
	if err != nil {
		return err
	}
	of := i.out.Rows + i.out.Skipped + i.out.Rejected
	f := fault.Spec("DBS-13-E1").With("rejected", i.out.Rejected).With("lines", of).With("file", id).With("reasons", i.reasons)
	f.Message = rejectedOf(i.out.Rejected, of)
	if i.exist > 0 {
		f = f.With("exist", i.exist)
	}
	return f.WithWork(strings.TrimSpace("Nothing was changed. " + work))
}

func (i *intake) finish(ctx context.Context) error {
	switch {
	case i.exist > 0:
		return i.undo(ctx, i.refusal(thousands(i.exist)+" of them exist in the table already."))
	case i.out.Rejected > 0 && i.in.BadLines == Refuse:
		return i.undo(ctx, i.refusal(""))
	case i.out.Rejected > 0 && i.out.Rows+i.out.Skipped == 0:
		return i.undo(ctx, i.refusal("No line was good."))
	case i.out.Rows+i.out.Skipped == 0:
		return i.undo(ctx, fault.New(422, "DBS-FILE-EMPTY", "This file has no rows.", "Choose another file."))
	}
	if err := i.advance(ctx); err != nil {
		return i.undo(ctx, err)
	}
	i.j.Step("Keeping the way back")
	var err error
	if i.made {
		err = i.noteNew(ctx)
	} else if i.keep {
		i.out.Copy, err = i.m.saveCopy(i.j.Ctx, i.x, &copyOf{table: i.t, d: i.d, why: "import", back: i.back})
	}
	if err == nil && i.out.Rejected > 0 {
		i.out.File, err = i.file.keep(i.j.Ctx, i.x, i.src.Name)
	}
	if err != nil {
		i.dropBack(ctx)
		return i.undo(ctx, err)
	}
	i.j.Step("Making it final")
	if err := i.s.Commit(ctx); err != nil {
		if db.Is(err, db.FailConnection) {
			return fault.New(502, "DBS-UNKNOWN", "The connection was lost at the last moment, so NOVA does not know whether the rows were brought in.", "Look at the table before you try again.").With("copy", i.out.Copy)
		}
		i.dropBack(ctx)
		return i.undo(ctx, err)
	}
	if i.made {
		i.m.changed(i.x.ID)
		i.j.EmitFor("database.structure-changed", i.x.object(), core.Data{"database": i.x.Name, "object": i.in.Name, "kind": "create-table"})
	}
	return nil
}

func (i *intake) dropBack(ctx context.Context) {
	if i.out.Copy == "" {
		return
	}
	c := context.WithoutCancel(ctx)
	_ = i.m.dropCopy(c, i.out.Copy)
	if !i.my() { // there the note is still needed to remove the table
		_ = i.m.forgetImport(c, i.out.Copy)
	}
	i.out.Copy = ""
}

// advance lets PostgreSQL count on behind the numbers that the file brought.
// Otherwise the next row of the application would get one that is taken.
func (i *intake) advance(ctx context.Context) error {
	if i.x.Kind != db.Postgres {
		return nil
	}
	for _, c := range i.t.Columns {
		if !c.Counting || !slices.Contains(i.cols, c.Name) {
			continue
		}
		table, err := i.d.Named(i.t.Name)
		if err != nil {
			return err
		}
		col, err := i.d.Quote(c.Name)
		if err != nil {
			return err
		}
		if err := halve(ctx, i.s, []string{""}, func(ctx context.Context, _ []string) error {
			_, err := i.s.All(ctx, db.Query{SQL: `SELECT pg_catalog.setval(s::regclass, m) FROM (SELECT pg_catalog.pg_get_serial_sequence($1, $2) AS s, (SELECT max(` + col + `) FROM ` + table + `) AS m) AS x WHERE s IS NOT NULL AND m > coalesce((SELECT last_value FROM pg_catalog.pg_sequences WHERE pg_catalog.format('%I.%I', schemaname, sequencename) = s), 0)`,
				Args: []db.Cell{db.String(table), db.String(c.Name)}, Rows: 1, TimeoutMs: 60_000})
			return err
		}, func(string, *db.Failure) error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

// rejects is the list of rejected lines, for the person to correct.
type rejects struct {
	m       *Module
	format  tables.Format
	columns []string
	id      string
	f       *os.File
	w       *tables.Writer
	kept    bool
}

func (r *rejects) add(l line, reason string) error {
	if r.f == nil {
		cols := make([]db.Column, 0, len(r.columns)+2)
		for _, n := range append(slices.Clone(r.columns), "rejected line", "rejected because") {
			cols = append(cols, db.Column{Name: n, Class: db.Text})
		}
		f := tables.Format{Kind: tables.CSV, Charset: tables.UTF8BOM}
		if r.format.Kind == tables.CSV {
			f.Separator = r.format.Separator
		}
		var err error
		if r.id, r.f, err = r.m.newFile(); err != nil {
			return err
		}
		if r.w, err = tables.Write(r.f, f, cols, tables.Target{}); err != nil {
			return err
		}
	}
	row := make([]db.Cell, len(r.columns)+2)
	for k := range r.columns {
		if row[k] = db.Null(); k < len(l.raw) {
			row[k] = l.raw[k]
		}
	}
	row[len(row)-2], row[len(row)-1] = db.String(fmt.Sprint(l.n)), db.String(reason)
	return r.w.Row(row)
}

// keep makes the list available for a day.
func (r *rejects) keep(c *core.Ctx, x *Connection, name string) (string, error) {
	if r.kept || r.f == nil {
		return r.id, nil
	}
	err := r.w.Close()
	var size int64
	if i, serr := r.f.Stat(); serr == nil {
		size = i.Size()
	}
	if err = errors.Join(err, r.f.Close()); err != nil {
		return "", err
	}
	if k := strings.LastIndexByte(name, '.'); k > 0 {
		name = name[:k]
	}
	if err := r.m.noteFile(context.WithoutCancel(c), c.Person.ID, x.ID, r.id, name+"-rejected.csv", "rejected", size); err != nil {
		return "", err
	}
	r.kept = true
	return r.id, nil
}

func (r *rejects) drop() error {
	if r.kept || r.f == nil {
		return nil
	}
	return errors.Join(r.f.Close(), r.m.removeFile(r.id))
}

// noteImport writes down a table that an import has made.
func (m *Module) noteImport(ctx context.Context, c *core.Ctx, id string, x *Connection, n dialect.Name, state, mark string, rows int64, print string) error {
	return m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO dbs_imports (id, connection, schema, name, person, state, mark, rows, print, at, until) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11)
			ON CONFLICT(id) DO UPDATE SET state=?6, mark=?7, rows=?8, print=?9`, id, x.ID, n.Schema, n.Name, c.Person.ID, state, mark, rows, print, core.Now(), core.FormatTime(m.now().Add(copyLife)))
		return err
	})
}

func (m *Module) forgetImport(ctx context.Context, id string) error {
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_imports WHERE id=?`, id)
	return err
}
