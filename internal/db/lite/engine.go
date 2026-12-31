// Package lite is the engine for files of SQLite. It runs in the worker of a
// person and has the rights of that account.
//
// It opens only files that exist. Whoever only reads leaves nothing beside
// the file where that can be avoided, and never holds up the application for
// longer than a statement or an open step lasts.
package lite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

const (
	committed = "committed"
	back      = "rolled back"
	loadName  = "nova_load"
)

type engine struct {
	path     string
	readOnly bool
	c        *conn // nil after it was lost
	still    bool  // see open
	seen     mark
	step     struct {
		open  bool
		ended string // by a statement of a person, or by an error
	}
}

// Open opens the file of a.
func Open(ctx context.Context, a db.Address) (db.Engine, error) {
	if a.Kind != db.SQLite || a.File == "" {
		return nil, fail(db.FailDatabase, "no file is given")
	}
	p, m, err := resolve(a.File)
	if err != nil {
		return nil, failed(ctx, err, "")
	}
	e := &engine{path: p, readOnly: a.ReadOnly, seen: m}
	if err := e.connect(ctx); err != nil {
		return nil, err
	}
	return e, nil
}

// Test tells whether the file can be opened. All steps of the way to a server
// are left out.
func Test(ctx context.Context, a db.Address) db.Test {
	t := db.Test{}
	for _, s := range []string{db.StepVia, db.StepName, db.StepPort, db.StepTLS, db.StepAccount} {
		t.Steps = append(t.Steps, db.Step{Name: s, State: "skipped"})
	}
	start := time.Now()
	e, err := Open(ctx, a)
	s := db.Step{Name: db.StepDatabase, State: "ok", TookMs: time.Since(start).Milliseconds()}
	if err != nil {
		t.Failure = db.Failed(err)
		s.State, s.Detail = "failed", t.Failure.Message
	} else {
		h := e.Hello()
		e.Close()
		t.Hello, s.Detail = &h, h.Database
	}
	t.Steps = append(t.Steps, s)
	return t
}

func (e *engine) connect(ctx context.Context) (err error) {
	if e.c, e.still, err = open(e.path, e.seen, e.readOnly); err != nil {
		return failed(ctx, err, "")
	}
	if !e.readOnly && sqlite3.Xsqlite3_db_readonly(e.c.tls, e.c.db, 0) != 0 {
		e.lose()
		return fail(db.FailDenied, "this account may only read the file")
	}
	err = e.c.guard(ctx, func() error {
		settings := "foreign_keys = ON"
		if e.readOnly {
			settings = "query_only = ON"
		}
		if err := e.c.exec("PRAGMA " + settings); err != nil {
			return err
		}
		// The library opens a file only when it is needed.
		_, err := e.c.one("SELECT count(*) FROM sqlite_schema")
		return err
	})
	if err != nil {
		e.lose()
	}
	return failed(ctx, err, "")
}

func (e *engine) lose() {
	if e.c != nil {
		e.c.close()
		e.c = nil
	}
}

func (e *engine) Close() { e.lose() }

func (e *engine) Hello() db.Hello {
	// SQLite knows no zones: its own times are always in UTC.
	return db.Hello{Kind: db.SQLite, Version: sqlite3.SQLITE_VERSION, Number: version(sqlite3.SQLITE_VERSION_NUMBER), Database: filepath.Base(e.path), Zone: "UTC"}
}

// version turns 3054001 into 35401, the form of all kinds.
func version(n int) int { return n/1000000*10000 + n/1000%1000*100 + n%1000 }

func (e *engine) check() error {
	if e.step.open && e.step.ended != "" {
		return fail(db.FailExpired, "the open step has ended ("+e.step.ended+")")
	}
	return nil
}

// fresh looks whether the file is still the one that was opened. A file that
// was opened without locks is opened again as soon as somebody writes.
func (e *engine) fresh(ctx context.Context) error {
	if e.c == nil {
		return fail(db.FailConnection, "the file is not open any more")
	}
	now, err := look(e.path)
	if err != nil || !os.SameFile(now.info, e.seen.info) {
		e.lose()
		return fail(db.FailConnection, "the file was deleted or exchanged for another one")
	}
	if !e.still || now.file(e.seen) && now.log <= 0 {
		return nil
	}
	if !e.c.auto() {
		if now.file(e.seen) {
			return nil // what is new lies in the log; the step sees its moment
		}
		return moved()
	}
	e.lose()
	e.seen = now
	return e.connect(ctx)
}

func moved() error {
	return &db.Failure{Class: db.FailLock, Message: "the file was changed while it was read", Hint: hintWriting}
}

// settled tells whether what was read without locks is valid.
func (e *engine) settled() error {
	if !e.still {
		return nil
	}
	if now, err := look(e.path); err != nil || !now.file(e.seen) {
		return moved()
	}
	return nil
}

func (e *engine) Begin(ctx context.Context, b db.Begin) error {
	if e.step.open && e.step.ended == "" {
		return fail(db.FailOther, "a step is already open")
	}
	e.over()
	if err := e.fresh(ctx); err != nil {
		return err
	}
	if !e.c.auto() {
		return &db.Failure{Class: db.FailOpen, Message: "a transaction that was begun by hand is still open", Hint: "End it with COMMIT or ROLLBACK."}
	}
	err := e.c.guard(ctx, func() error {
		if !b.ReadOnly && !e.readOnly {
			// Whoever takes the right to write only later can lose against
			// the application in the middle of the step.
			return e.c.exec("BEGIN IMMEDIATE")
		}
		if err := e.c.exec("PRAGMA query_only = ON"); err != nil {
			return err
		}
		e.c.readOnly = true
		if err := e.c.exec("BEGIN"); err != nil {
			return err
		}
		if b.Snapshot { // the moment is that of the first look
			_, err := e.c.one("SELECT count(*) FROM sqlite_schema")
			return err
		}
		return nil
	})
	if err != nil {
		e.undo()
		e.over()
		return failed(ctx, err, "")
	}
	e.step.open = true
	return nil
}

// over forgets the step and gives the session its own rights again.
func (e *engine) over() {
	e.step.open, e.step.ended = false, ""
	if e.c != nil && e.c.readOnly && !e.readOnly {
		if e.c.exec("PRAGMA query_only = OFF") != nil {
			e.lose()
			return
		}
		e.c.readOnly = false
	}
}

func (e *engine) undo() {
	if e.c != nil && !e.c.auto() && e.c.exec("ROLLBACK") != nil && !e.c.auto() {
		e.lose() // closing takes it back as well
	}
}

func (e *engine) Commit(ctx context.Context) error {
	if !e.step.open {
		return fail(db.FailExpired, "no step is open")
	}
	defer e.over()
	switch err := e.check(); {
	case e.step.ended == committed:
		return nil
	case err != nil:
		return err
	case e.c == nil:
		return fail(db.FailConnection, "the file is not open any more")
	}
	err := e.c.guard(ctx, func() error { return e.c.exec("COMMIT") })
	if err != nil {
		e.undo()
		return failed(ctx, err, "")
	}
	return nil
}

func (e *engine) Rollback(context.Context) error {
	if e.step.open {
		e.undo()
		e.over()
	}
	return nil
}

func (e *engine) Run(ctx context.Context, q db.Query, out db.Sink) (d db.Done, err error) {
	if err := e.check(); err != nil {
		return d, err
	}
	if err := e.fresh(ctx); err != nil {
		return d, err
	}
	if q.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(q.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	w := word(q.SQL)
	err = e.c.guard(ctx, func() error { return e.run(q, w, out, &d) })
	if e.step.open && e.c.auto() {
		// Also some errors end a transaction, for example a full disk.
		e.step.ended = back
		if err == nil && w != "ROLLBACK" {
			e.step.ended = committed
		}
	}
	if err == nil {
		err = e.settled()
	}
	return d, failed(ctx, err, q.SQL)
}

func word(sql string) string {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n\f;")
		var ok bool
		switch {
		case strings.HasPrefix(sql, "--"):
			_, sql, ok = strings.Cut(sql, "\n")
		case strings.HasPrefix(sql, "/*"):
			_, sql, ok = strings.Cut(sql[2:], "*/")
		default:
			n := strings.IndexFunc(sql, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
			if n < 0 {
				n = len(sql)
			}
			return strings.ToUpper(sql[:n])
		}
		if !ok {
			return ""
		}
	}
}

func (e *engine) run(q db.Query, w string, out db.Sink, d *db.Done) error {
	if strings.IndexByte(q.SQL, 0) >= 0 {
		return fail(db.FailSyntax, "a statement cannot contain the character 0")
	}
	c := e.c
	if c.readOnly && w == "VACUUM" { // it is refused too late, or for another reason
		return fail(db.FailReadOnly, "this statement is not possible where only reading is allowed")
	}
	c.vacuum = w == "VACUUM"
	defer func() { c.vacuum = false }()
	s, rest, err := c.prepare(q.SQL)
	if err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	defer s.close()
	if !blank(rest) {
		return fail(db.FailSyntax, "only one statement can run at a time")
	}
	if n := int(sqlite3.Xsqlite3_bind_parameter_count(c.tls, s.p)); n != len(q.Args) {
		return fail(db.FailValue, fmt.Sprintf("the statement needs %d values and got %d", n, len(q.Args)))
	}
	for i, a := range q.Args {
		if err := s.bind(i, a, ""); err != nil {
			return err
		}
	}
	before := c.changes()
	more, err := s.step()
	if err != nil {
		return err
	}
	columns := s.columns()
	if columns == 0 {
		d.Affected = c.changed(before)
		return nil
	}
	if err := out.Columns(s.describe(more)); err != nil {
		return err
	}
	k := db.NewCollector(q, out)
	for more {
		row := make([]db.Cell, columns)
		for i := range row {
			b, binary := s.value(i)
			row[i] = k.Cell(b, binary)
		}
		wanted, err := k.Add(row)
		if err != nil {
			return err
		}
		if !wanted {
			// A statement with RETURNING has made all changes by now, but counts
			// them only at its end.
			for more && err == nil && sqlite3.Xsqlite3_stmt_readonly(c.tls, s.p) == 0 {
				more, err = s.step()
			}
			if err != nil {
				return err
			}
			break
		}
		if more, err = s.step(); err != nil {
			return err
		}
	}
	if *d, err = k.End(); err != nil {
		return err
	}
	d.Affected = c.changed(before)
	return nil
}

func (c *conn) changes() int64 { return sqlite3.Xsqlite3_total_changes64(c.tls, c.db) }

func (c *conn) changed(before int64) int64 {
	if c.changes() == before {
		return 0
	}
	return sqlite3.Xsqlite3_changes64(c.tls, c.db)
}

// bind hands a value over. A text becomes a number where the column wants
// numbers. With the class number it becomes one everywhere, if it can be
// written back without a difference.
func (s *stmt) bind(i int, v db.Cell, class string) error {
	switch {
	case v.Null:
		return s.null(i)
	case v.Binary:
		b, err := v.Raw()
		if err != nil {
			return fail(db.FailValue, "a binary value cannot be read")
		}
		return s.blob(i, b)
	case class == db.Number || class == db.Bool:
		if n, err := strconv.ParseInt(v.Text, 10, 64); err == nil && strconv.FormatInt(n, 10) == v.Text {
			return s.int(i, n)
		}
		if f, err := strconv.ParseFloat(v.Text, 64); err == nil && string(real(f)) == v.Text {
			return s.real(i, f)
		}
	}
	return s.text(i, v.Text)
}

// value is what the row holds, in the form in which SQLite writes it. Each
// value has its own kind, whatever the column says.
func (s *stmt) value(i int) (b []byte, binary bool) {
	switch s.kind(i) {
	case sqlite3.SQLITE_NULL:
		return nil, false
	case sqlite3.SQLITE_INTEGER:
		return strconv.AppendInt(nil, s.int64(i), 10), false
	case sqlite3.SQLITE_FLOAT:
		return real(s.float(i)), false
	case sqlite3.SQLITE_BLOB:
		return s.bytes(i), true
	}
	b = s.bytes(i)
	return b, !utf8.Valid(b)
}

// real writes a number with as many digits as it needs to come back equal.
// SQLite itself shows only 15.
func real(f float64) []byte {
	form := byte('f')
	if a := max(f, -f); a != 0 && (a < 1e-4 || a >= 1e15) {
		form = 'e'
	}
	s := strconv.FormatFloat(f, form, -1, 64)
	if m, x, _ := strings.Cut(s, "e"); !strings.ContainsAny(m, ".nN") { // not Inf
		s = m + ".0"
		if x != "" {
			s += "e" + x
		}
	}
	return []byte(strings.TrimPrefix(s, "+"))
}

var words = map[int32]struct{ name, class string }{
	sqlite3.SQLITE_INTEGER: {"integer", db.Number}, sqlite3.SQLITE_FLOAT: {"real", db.Number},
	sqlite3.SQLITE_TEXT: {"text", db.Text}, sqlite3.SQLITE_BLOB: {"blob", db.Binary},
}

// describe names the columns. What is calculated has no kind of its own; the
// first value then tells it.
func (s *stmt) describe(row bool) []db.Column {
	out := make([]db.Column, s.columns())
	for i := range out {
		out[i] = db.Column{Name: cstring(sqlite3.Xsqlite3_column_name(s.c.tls, s.p, int32(i))), Type: cstring(sqlite3.Xsqlite3_column_decltype(s.c.tls, s.p, int32(i))), Class: db.Other}
		if out[i].Type != "" {
			out[i].Class = Class(out[i].Type)
		} else if row {
			if w, ok := words[s.kind(i)]; ok {
				out[i].Type, out[i].Class = w.name, w.class
			}
		}
	}
	return out
}

// Class belongs to a declared kind, by the rules that SQLite itself uses.
func Class(t string) string {
	t = strings.ToUpper(t)
	has := func(l ...string) bool {
		for _, s := range l {
			if strings.Contains(t, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("BOOL"):
		return db.Bool
	case has("DATETIME", "TIMESTAMP"):
		return db.Time
	case t == "DATE":
		return db.Date
	case has("JSON"):
		return db.JSON
	case has("INT"):
		return db.Number
	case has("CHAR", "CLOB", "TEXT"):
		return db.Text
	case has("BLOB"):
		return db.Binary
	case has("REAL", "FLOA", "DOUB", "NUM", "DEC"):
		return db.Number
	}
	return db.Other
}

// Quote makes a name safe inside a statement.
func Quote(n string) string { return `"` + strings.ReplaceAll(n, `"`, `""`) + `"` }

// Load inserts the rows one by one with a prepared statement, which is the
// fast way of SQLite. All of them count or none.
func (e *engine) Load(ctx context.Context, l db.Load, next func() ([][]db.Cell, error)) (d db.Done, err error) {
	if err := e.check(); err != nil {
		return d, err
	}
	if err := e.fresh(ctx); err != nil {
		return d, err
	}
	if e.c.readOnly {
		return d, fail(db.FailReadOnly, "this session can only read")
	}
	if len(l.Columns) == 0 {
		return d, fail(db.FailValue, "no columns are given")
	}
	begin, end := "BEGIN IMMEDIATE", "COMMIT"
	inside := !e.c.auto()
	if inside {
		begin, end = "SAVEPOINT "+loadName, "RELEASE "+loadName
	}
	err = e.c.guard(ctx, func() error {
		if err := e.c.exec(begin); err != nil {
			return err
		}
		err := e.load(ctx, l, next, &d)
		if err == nil {
			err = e.c.exec(end)
		}
		return err
	})
	if err == nil {
		return d, nil
	}
	d.Affected = 0
	switch {
	case !inside:
		e.undo()
	case e.c.auto(): // the error has taken back everything
		if e.step.open {
			e.step.ended = back
		}
	default:
		_ = e.c.exec("ROLLBACK TO " + loadName)
		_ = e.c.exec("RELEASE " + loadName)
	}
	return d, failed(ctx, err, "")
}

func (e *engine) load(ctx context.Context, l db.Load, next func() ([][]db.Cell, error), d *db.Done) error {
	names := make([]string, len(l.Columns))
	for i, n := range l.Columns {
		names[i] = Quote(n)
	}
	table := Quote(l.Table)
	if l.Schema != "" {
		table = Quote(l.Schema) + "." + table
	}
	s, _, err := e.c.prepare("INSERT INTO " + table + " (" + strings.Join(names, ", ") + ") VALUES (?" + strings.Repeat(", ?", len(names)-1) + ")")
	if err != nil {
		return err
	}
	defer s.close()
	for {
		portion, err := next()
		if err != nil || len(portion) == 0 {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, row := range portion {
			if len(row) != len(names) {
				return fail(db.FailValue, fmt.Sprintf("a row has %d values instead of %d", len(row), len(names)))
			}
			for i, v := range row {
				class := ""
				if i < len(l.Classes) {
					class = l.Classes[i]
				}
				if err := s.bind(i, v, class); err != nil {
					return err
				}
			}
			if _, err := s.step(); err != nil {
				return err
			}
			s.reset()
			d.Affected++
		}
	}
}
