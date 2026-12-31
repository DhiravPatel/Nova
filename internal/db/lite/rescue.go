package lite

import (
	"context"
	"errors"
	"math"
	"net/url"
	"slices"
	"strings"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

// Rescued tells what could be read of a damaged file.
type Rescued struct {
	Tables []RescuedTable
	// Left are indexes, views, triggers and tables that could not be made again.
	Left []string
}

type RescuedTable struct {
	Name string
	Rows int64
	// Lost is the number of missing rows, -1 if some are missing but nobody
	// can tell how many.
	Lost int64
}

const (
	probesMax = 20_000 // places in one table at which reading begins again
	leftMax   = 1000
)

type object struct {
	kind, name, sql string
	root            uint32
}

type rescuer struct {
	ctx      context.Context
	from, to *conn
	out      Rescued
	size     int64 // of the file
	columns  int   // of the widest table
	missing  bool  // not everything was found
}

// Rescue writes everything that can still be read into the file to, which was
// made with Blank. Rows are read from both ends of a table and around every
// damaged place, and then those that no table leads to any more.
func Rescue(ctx context.Context, from, to string, token int32) (Rescued, error) {
	p, m, err := resolve(from)
	if err != nil {
		return Rescued{}, failed(ctx, err, "")
	}
	src, still, err := open(p, m, true)
	if err != nil {
		// Something in the log can be the reason. The file is then read alone.
		if !db.Is(failed(ctx, err, ""), db.FailDamaged) {
			return Rescued{}, failed(ctx, err, "")
		}
	}
	if err == nil {
		src.free = true
		if _, e := src.one("SELECT count(*) FROM sqlite_schema"); e != nil && !still && m.log > 0 && db.Is(failed(ctx, e, ""), db.FailDamaged) {
			src.close()
			src, err = openFile("file:"+(&url.URL{Path: p}).EscapedPath()+"?mode=ro&immutable=1", sqlite3.SQLITE_OPEN_READONLY)
		}
	}
	if err != nil {
		return Rescued{}, failed(ctx, err, "")
	}
	defer src.close()
	src.free = true
	dst, err := fill(to, token)
	if err != nil {
		return Rescued{}, failed(ctx, err, "")
	}
	defer dst.close()
	r := &rescuer{ctx: ctx, from: src, to: dst, size: m.info.Size()}
	r.out.Tables, r.out.Left = []RescuedTable{}, []string{}
	err = src.guard(ctx, r.run)
	if err == nil && still {
		if now, e := look(p); e != nil || !now.file(m) {
			err = moved()
		}
	}
	return r.out, failed(ctx, err, "")
}

// broken tells whether reading can go on somewhere else after err.
func broken(err error) bool {
	var f *failure
	return errors.As(err, &f) && class(f) == db.FailDamaged || errors.As(err, &f) && f.code&0xff == sqlite3.SQLITE_IOERR
}

func (r *rescuer) run() error {
	// Damaged parts of the structure are passed over instead of refusing
	// the whole file.
	if err := r.from.option(sqlite3.SQLITE_DBCONFIG_DEFENSIVE, 0); err != nil {
		return err
	}
	for _, s := range []string{"writable_schema = ON", "cell_size_check = ON"} {
		if err := r.from.exec("PRAGMA " + s); err != nil {
			return err
		}
	}
	for _, s := range []string{"PRAGMA foreign_keys = OFF", "PRAGMA ignore_check_constraints = ON", "PRAGMA writable_schema = ON", "BEGIN"} {
		if err := r.to.exec(s); err != nil {
			return err
		}
	}
	var l []object
	err := r.from.each("SELECT type, name, sql, rootpage FROM sqlite_schema", func(s *stmt) error {
		l = append(l, object{s.string(0), s.string(1), s.string(2), uint32(s.int64(3))})
		return nil
	})
	if err != nil && !broken(err) {
		return err
	}
	if err != nil && len(l) == 0 {
		return err // nothing is known about the content
	}
	r.missing = err != nil
	sequence := false
	for _, o := range l {
		switch {
		case o.kind != "table" || o.name == "sqlite_sequence" || strings.HasPrefix(o.name, "sqlite_stat"):
			sequence = sequence || o.name == "sqlite_sequence"
			continue
		case strings.HasPrefix(strings.ToUpper(o.sql), "CREATE VIRTUAL"):
			// Its content lies in ordinary tables, which are copied too. The
			// program that belongs to it is not needed for that.
			err = r.to.each("INSERT INTO sqlite_schema(type, name, tbl_name, rootpage, sql) VALUES('table', ?, ?, 0, ?)", nil, o.name, o.name, o.sql)
			if err != nil {
				return err
			}
			continue
		}
		if err := r.to.exec(o.sql); err != nil {
			if err := r.give(o.name, err); err != nil {
				return err
			}
			continue
		}
		if err := r.table(o.name); err != nil {
			return err
		}
	}
	if sequence { // the highest numbers ever given; a missing one is found again
		_ = r.to.exec("DELETE FROM sqlite_sequence")
		if _, _, err := r.rows("sqlite_sequence", []string{"name", "seq"}, "rowid", false); err != nil {
			return err
		}
	}
	if r.missing {
		roots := make([]uint32, len(l))
		for i, o := range l {
			roots[i] = o.root
		}
		if err := r.orphans(roots, r.columns); err != nil {
			return err
		}
	}
	for _, kind := range []string{"index", "view", "trigger"} {
		for _, o := range l {
			if o.kind != kind || o.sql == "" {
				continue // those without a text belong to their table
			}
			if err := r.to.exec(o.sql); err != nil {
				if err := r.give(o.name, err); err != nil {
					return err
				}
			}
		}
	}
	for _, n := range []string{"user_version", "application_id"} {
		v, err := r.from.one("PRAGMA " + n)
		if err != nil {
			v = "0"
		}
		if err := r.to.exec("PRAGMA " + n + " = " + v); err != nil {
			return err
		}
	}
	return r.to.exec("COMMIT")
}

// give notes that something could not be made again. A full disk ends all.
func (r *rescuer) give(name string, err error) error {
	var f *failure
	if r.ctx.Err() != nil || errors.As(err, &f) && (f.code&0xff == sqlite3.SQLITE_FULL || f.code&0xff == sqlite3.SQLITE_IOERR || f.code&0xff == sqlite3.SQLITE_NOMEM) {
		return err
	}
	if len(r.out.Left) < leftMax {
		r.out.Left = append(r.out.Left, name)
	}
	return nil
}

func (r *rescuer) table(name string) error {
	var columns, keys []string
	var alias bool // one column is the number of the row itself
	err := r.to.each("SELECT name, hidden, pk, upper(type) FROM pragma_table_xinfo(?) ORDER BY pk, cid", func(s *stmt) error {
		if s.int64(1) != 0 {
			return nil // calculated by the database
		}
		n := s.string(0)
		columns = append(columns, n)
		if s.int64(2) > 0 {
			keys = append(keys, n)
			alias = s.string(3) == "INTEGER"
		}
		return nil
	}, name)
	if err != nil {
		return err
	}
	bare, err := r.to.one("SELECT wr FROM pragma_table_list(?) WHERE schema = 'main'", name)
	if err != nil {
		return err
	}
	id := ""
	if bare != "1" {
		for _, n := range []string{"rowid", "_rowid_", "oid"} {
			if !slices.ContainsFunc(columns, func(c string) bool { return strings.EqualFold(c, n) }) {
				id = n
				break
			}
		}
	}
	var rows int64
	var whole bool
	if id != "" {
		rows, whole, err = r.rows(name, columns, id, !(alias && len(keys) == 1))
	} else {
		rows, whole, err = r.ends(name, columns, keys)
	}
	if err != nil {
		return err
	}
	r.columns = max(r.columns, len(columns))
	t := RescuedTable{Name: name, Rows: rows}
	if !whole {
		r.missing = true
		t.Lost = -1
		if n, ok := r.count(name); ok && n >= rows {
			t.Lost = n - rows
		}
	}
	r.out.Tables = append(r.out.Tables, t)
	return nil
}

// count asks the indexes, of which one may be undamaged.
func (r *rescuer) count(table string) (n int64, ok bool) {
	var l []string
	_ = r.from.each("SELECT name FROM pragma_index_list(?) WHERE partial = 0", func(s *stmt) error { l = append(l, s.string(0)); return nil }, table)
	for _, i := range l {
		err := r.from.each("SELECT count(*) FROM "+Quote(table)+" INDEXED BY "+Quote(i), func(s *stmt) error { n = s.int64(0); return nil })
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

func list(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = Quote(n)
	}
	return strings.Join(q, ", ")
}

func (r *rescuer) insert(table string, columns []string) (*stmt, error) {
	s, _, err := r.to.prepare("INSERT OR IGNORE INTO " + Quote(table) + " (" + list(columns) + ") VALUES (?" + strings.Repeat(", ?", len(columns)-1) + ")")
	return s, err
}

// pass hands the row of s on, without its first skip values.
func (r *rescuer) pass(s, in *stmt, skip int) (new bool, err error) {
	for i := skip; i < s.columns(); i++ {
		if err := in.check(sqlite3.Xsqlite3_bind_value(in.c.tls, in.p, int32(i-skip+1), sqlite3.Xsqlite3_column_value(s.c.tls, s.p, int32(i)))); err != nil {
			return false, err
		}
	}
	before := r.to.changes()
	_, err = in.step()
	in.reset()
	var f *failure
	if errors.As(err, &f) && (f.code&0xff == sqlite3.SQLITE_CONSTRAINT || f.code&0xff == sqlite3.SQLITE_MISMATCH) {
		return false, nil // damaged values do not fit the table
	}
	return r.to.changes() > before, err
}

// rows copies a table by the numbers of its rows. Every damaged place is
// reached from both sides; between them reading begins again in the middle.
func (r *rescuer) rows(table string, columns []string, id string, number bool) (n int64, whole bool, err error) {
	target := columns
	source := Quote(table) + "." + id
	fields := source
	if number {
		target = append([]string{id}, columns...)
		fields += ", " + source
	}
	in, err := r.insert(table, target)
	if err != nil {
		return 0, false, r.give(table, err)
	}
	defer in.close()
	read := func(order string) (*stmt, error) {
		s, _, err := r.from.prepare("SELECT " + fields + ", " + list(columns) + " FROM " + Quote(table) + " NOT INDEXED WHERE " + source + " BETWEEN ? AND ? ORDER BY " + source + order)
		return s, err
	}
	up, err := read("")
	if err == nil {
		defer up.close()
		var down *stmt
		if down, err = read(" DESC"); err == nil {
			defer down.close()
			return r.around(up, down, in, &n)
		}
	}
	if broken(err) {
		return 0, false, nil
	}
	return 0, false, r.give(table, err)
}

type span struct{ from, to int64 }

// around copies the rows between damaged places.
func (r *rescuer) around(up, down, in *stmt, n *int64) (int64, bool, error) {
	probes := 0
	// begin starts reading at one end of x.
	begin := func(s *stmt, x span) (more bool, err error) {
		probes++
		s.reset()
		if err := errors.Join(s.int(0, x.from), s.int(1, x.to)); err != nil {
			return false, err
		}
		return s.step()
	}
	// walk copies until the end or a damaged place and tells the last number.
	walk := func(s *stmt, x span) (last int64, any, done bool, err error) {
		defer s.reset()
		more, err := begin(s, x)
		for {
			if err != nil {
				if r.ctx.Err() == nil && broken(err) {
					err = nil
				}
				return last, any, false, err
			}
			if !more {
				return last, any, true, nil
			}
			now := s.int64(0)
			if any && (now <= last) == (s == up) {
				return last, any, false, nil // a damaged tree leads in circles
			}
			last, any = now, true
			new, e := r.pass(s, in, 1)
			if e != nil {
				return last, any, false, e
			}
			if new {
				*n++
			}
			more, err = s.step()
		}
	}
	// beyond looks for the edge of the damaged place at one end of x: with
	// longer and longer steps, then by halving the last one. It tells how far
	// the edge is away and whether a row follows it.
	beyond := func(s *stmt, x span) (far uint64, row, found bool, err error) {
		defer s.reset()
		size := uint64(x.to) - uint64(x.from) // also right for all numbers together
		good := func(far uint64) (row, ok bool, err error) {
			y := span{x.from + int64(far), x.to}
			if s == down {
				y = span{x.from, x.to - int64(far)}
			}
			row, err = begin(s, y)
			if err != nil && r.ctx.Err() == nil && broken(err) {
				return false, false, nil
			}
			return row, err == nil, err
		}
		bad := uint64(0)
		for far = 1; ; far *= 2 {
			far = min(far, size)
			var ok bool
			if row, ok, err = good(far); err != nil {
				return 0, false, false, err
			}
			if ok {
				break
			}
			if bad = far; far == size || far > math.MaxUint64/2 {
				return 0, false, false, nil
			}
		}
		for far-bad > 1 {
			middle := bad + (far-bad)/2
			at, ok, err := good(middle)
			if err != nil {
				return 0, false, false, err
			}
			if ok {
				far, row = middle, at
			} else {
				bad = middle
			}
		}
		return far, row, true, nil
	}
	whole := true
	todo := []span{{math.MinInt64, math.MaxInt64}}
	for len(todo) > 0 && probes < probesMax {
		x := todo[0]
		todo = todo[1:]
		last, any, done, err := walk(up, x)
		if err != nil {
			return *n, false, err
		}
		if done {
			continue
		}
		whole = false
		if any {
			if last == x.to {
				continue
			}
			x.from = last + 1
		}
		last, any, done, err = walk(down, x)
		if err != nil {
			return *n, false, err
		}
		if done {
			continue
		}
		if any {
			if last == x.from {
				continue
			}
			x.to = last - 1
		}
		if x.from >= x.to {
			continue
		}
		// Both ends are damaged now.
		far, row, found, err := beyond(down, x)
		if err != nil {
			return *n, false, err
		}
		if found && row {
			edge := x.to - int64(far)
			todo = append(todo, span{x.from, edge}, span{edge + 1, x.to})
			continue
		}
		far, row, found, err = beyond(up, x)
		if err != nil {
			return *n, false, err
		}
		if found && row {
			edge := x.from + int64(far)
			todo = append(todo, span{x.from, edge - 1}, span{edge, x.to})
		}
	}
	return *n, whole, nil
}

// ends copies a table without such numbers from both ends.
func (r *rescuer) ends(table string, columns, keys []string) (n int64, whole bool, err error) {
	in, err := r.insert(table, columns)
	if err != nil {
		return 0, false, r.give(table, err)
	}
	defer in.close()
	orders := []string{""}
	if len(keys) > 0 {
		orders = []string{" ORDER BY " + list(keys), " ORDER BY " + strings.ReplaceAll(list(keys), `", "`, `" DESC, "`) + " DESC"}
	}
	for _, o := range orders {
		err := r.from.each("SELECT "+list(columns)+" FROM "+Quote(table)+o, func(s *stmt) error {
			new, err := r.pass(s, in, 0)
			if new {
				n++
			}
			return err
		})
		if err == nil {
			return n, true, nil
		}
		if r.ctx.Err() != nil || !broken(err) {
			return n, false, err
		}
	}
	return n, false, nil
}
