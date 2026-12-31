package lite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
)

func file(t testing.TB, statements ...string) db.Address {
	t.Helper()
	a := dbtest.SQLite(t)
	d := app(t, a.File)
	for _, s := range statements {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	return a
}

// app is a program that uses the file by its own means.
func app(t testing.TB, path string) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	t.Cleanup(func() { d.Close() })
	return d
}

func all(t testing.TB, s *db.Session, sql string, args ...db.Cell) db.Result {
	t.Helper()
	r, err := s.All(context.Background(), db.Query{SQL: sql, Args: args, TimeoutMs: 20_000})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return r
}

func refused(t testing.TB, s *db.Session, class, sql string, args ...db.Cell) *db.Failure {
	t.Helper()
	_, err := s.All(context.Background(), db.Query{SQL: sql, Args: args, TimeoutMs: 20_000})
	if !db.Is(err, class) {
		t.Errorf("%s: %v instead of %s", sql, err, class)
		return &db.Failure{}
	}
	return db.Failed(err)
}

func one(t testing.TB, s *db.Session, sql string, args ...db.Cell) string {
	t.Helper()
	r := all(t, s, sql, args...)
	if len(r.Rows) != 1 || len(r.Rows[0]) != 1 {
		t.Fatalf("%s: %v", sql, r.Rows)
	}
	return r.Rows[0][0].Text
}

func beside(t testing.TB, path string) (l []string) {
	t.Helper()
	d, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range d {
		if e.Name() != filepath.Base(path) {
			l = append(l, e.Name())
		}
	}
	return l
}

func TestDBS21_T01_Values(t *testing.T) {
	a := file(t, `CREATE TABLE v(id INTEGER PRIMARY KEY, big BIGINT, r REAL, t TEXT, b BLOB, d DATETIME, day DATE, yes BOOLEAN, free, j JSON)`)
	s := dbtest.Run(t, Open, a)
	if s.Hello.Kind != db.SQLite || s.Hello.Number < 35000 || s.Hello.Database != "test.sqlite" || s.Hello.Zone != "UTC" {
		t.Errorf("%+v", s.Hello)
	}
	put := func(l ...db.Cell) {
		t.Helper()
		if d := all(t, s, "INSERT INTO v VALUES (?,?,?,?,?,?,?,?,?,?)", l...); d.Affected != 1 {
			t.Fatalf("%+v", d.Done)
		}
	}
	x := db.String
	put(x("1"), x("9223372036854775807"), x("0.1"), x("grüße 🐘\n"), db.Bytes([]byte{0, 255, 1}), x("2024-02-30 25:61"), x("0000-00-00"), x("1"), x("007"), x(`{"a": 1}`))
	put(x("2"), x("-9223372036854775808"), x("0.30000000000000004"), x(""), db.Bytes(nil), x("2024-01-02T03:04:05.123456789Z"), db.Null(), db.Null(), db.Null(), db.Null())
	put(x("3"), db.Null(), x("1e300"), x("a\x00b"), db.Null(), x("1700000000"), db.Null(), db.Null(), db.Bytes([]byte("x")), db.Null())
	r := all(t, s, "SELECT * FROM v ORDER BY id")
	want := [][]db.Cell{
		{x("1"), x("9223372036854775807"), x("0.1"), x("grüße 🐘\n"), db.Bytes([]byte{0, 255, 1}), x("2024-02-30 25:61"), x("0000-00-00"), x("1"), x("007"), x(`{"a": 1}`)},
		{x("2"), x("-9223372036854775808"), x("0.30000000000000004"), x(""), db.Bytes([]byte{}), x("2024-01-02T03:04:05.123456789Z"), db.Null(), db.Null(), db.Null(), db.Null()},
		{x("3"), db.Null(), x("1.0e+300"), x("a\x00b"), db.Null(), x("1700000000"), db.Null(), db.Null(), db.Bytes([]byte("x")), db.Null()},
	}
	for i, row := range want {
		if !slices.Equal(r.Rows[i], row) {
			t.Errorf("row %d:\n%+v\n%+v", i, r.Rows[i], row)
		}
	}
	var classes []string
	for _, c := range r.Columns {
		classes = append(classes, c.Class)
	}
	if got := strings.Join(classes, " "); got != "number number number text binary time date bool text json" {
		t.Error(got) // "free" has no kind and takes that of its first value
	}
	if r := all(t, s, "SELECT 1+1 AS n, 'x' AS t, 2.0 AS r"); r.Columns[0] != (db.Column{Name: "n", Type: "integer", Class: db.Number}) || r.Rows[0][2].Text != "2.0" {
		t.Errorf("%+v", r)
	}
	if r := all(t, s, "SELECT CAST(x'ff61' AS TEXT)"); !r.Rows[0][0].Binary || r.Rows[0][0].Size != 2 {
		t.Errorf("text that is none: %+v", r.Rows)
	}
	for f, want := range map[float64]string{0: "0.0", -2.5: "-2.5", 1e15: "1.0e+15", 999999999999999: "999999999999999.0", 1.5e-7: "1.5e-07", 5e-324: "5.0e-324"} {
		if got := string(real(f)); got != want {
			t.Errorf("%g: %s", f, got)
		}
	}
	// The value that was shown finds its row again.
	if n := one(t, s, "SELECT count(*) FROM v WHERE r = ?", x("0.30000000000000004")); n != "1" {
		t.Error(n)
	}
	// UTF-16 inside the file
	u := file(t)
	os.Remove(u.File)
	d := app(t, u.File)
	for _, q := range []string{"PRAGMA encoding='UTF-16le'", "CREATE TABLE t(a)", "INSERT INTO t VALUES('ü🐘')"} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if got := one(t, dbtest.Run(t, Open, u), "SELECT a FROM t"); got != "ü🐘" {
		t.Errorf("%q", got)
	}
}

func TestDBS21_T01_LooksWithoutATrace(t *testing.T) {
	for _, mode := range []string{"delete", "wal"} {
		a := file(t, "PRAGMA journal_mode="+mode, "CREATE TABLE t(a)", "INSERT INTO t VALUES(1)")
		a.ReadOnly = true
		before, _ := os.ReadFile(a.File)
		s := dbtest.Run(t, Open, a)
		if one(t, s, "SELECT a FROM t") != "1" {
			t.Error(mode)
		}
		if l := beside(t, a.File); len(l) != 0 {
			t.Errorf("%s: %v lies beside the file", mode, l)
		}
		// The application goes on, and what it writes is seen.
		d := app(t, a.File)
		for i := range 3 {
			if _, err := d.Exec("UPDATE t SET a = a + 1"); err != nil {
				t.Fatalf("%s: the application is held up: %v", mode, err)
			}
			if got := one(t, s, "SELECT a FROM t"); got != fmt.Sprint(i+2) {
				t.Errorf("%s: %s after %d changes", mode, got, i+1)
			}
		}
		d.Close()
		s.Close()
		if mode == "delete" {
			if l := beside(t, a.File); len(l) != 0 {
				t.Errorf("%s: %v lies beside the file", mode, l)
			}
		}
		if after, _ := os.ReadFile(a.File); len(after) != len(before) {
			t.Error("the size has changed")
		}
	}
}

func TestDBS21_T06_ReadOnly(t *testing.T) {
	a := file(t, "CREATE TABLE t(a UNIQUE)", "INSERT INTO t VALUES(1)", "CREATE VIEW w AS SELECT a FROM t", "CREATE VIRTUAL TABLE f USING fts5(x)", "INSERT INTO f VALUES('hello world')")
	was, err := os.ReadFile(a.File)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(a.File), "other.sqlite")
	changes := []string{
		"INSERT INTO t VALUES(2)", "UPDATE t SET a=3", "DELETE FROM t", "REPLACE INTO t VALUES(1)", "DROP TABLE t", "CREATE TABLE u(a)",
		"CREATE TEMP TABLE u(a)", "ALTER TABLE t RENAME TO u", "CREATE INDEX i ON t(a)", "REINDEX", "ANALYZE", "VACUUM",
		"VACUUM INTO '" + other + "'", "WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x", "INSERT INTO t VALUES(9) RETURNING a",
		"INSERT INTO f(f) VALUES('optimize')", "/* */ -- x\n DELETE FROM t",
		"PRAGMA user_version=5", "PRAGMA foreign_keys=OFF", "PRAGMA wal_checkpoint(TRUNCATE)", "SELECT * FROM pragma_optimize",
	}
	danger := []string{
		"PRAGMA query_only=OFF", "PRAGMA query_only(0)", "PRAGMA journal_mode=WAL", "PRAGMA writable_schema=ON", "PRAGMA locking_mode=EXCLUSIVE",
	}
	check := func(what string, s *db.Session) {
		t.Helper()
		for _, q := range changes {
			refused(t, s, db.FailReadOnly, q)
		}
		for _, q := range danger {
			refused(t, s, db.FailDenied, q)
		}
		if one(t, s, "SELECT a FROM w") != "1" || one(t, s, "SELECT x FROM f WHERE f MATCH 'world'") != "hello world" || one(t, s, "PRAGMA integrity_check") != "ok" {
			t.Errorf("%s: reading does not work", what)
		}
		if now, _ := os.ReadFile(a.File); string(now) != string(was) {
			t.Errorf("%s: the file has changed", what)
		}
		if l := beside(t, a.File); len(l) != 0 {
			t.Errorf("%s: %v lies beside the file", what, l)
		}
	}
	w := dbtest.Run(t, Open, a)
	if err := w.Begin(context.Background(), db.Begin{ReadOnly: true, HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	check("step", w)
	if err := w.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.ReadOnly = true
	r := dbtest.Run(t, Open, a)
	check("session", r)
	if err := r.Begin(context.Background(), db.Begin{HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	check("step of the session", r)
	if err := r.Rollback(context.Background()); err != nil { // it holds up those who write
		t.Fatal(err)
	}
	_, err = r.Load(context.Background(), db.Load{Table: "t", Columns: []string{"a"}}, func() ([][]db.Cell, error) { return nil, nil })
	if !db.Is(err, db.FailReadOnly) {
		t.Error(err)
	}
	// After the step the other session may write again.
	if d := all(t, w, "INSERT INTO t VALUES(2)"); d.Affected != 1 {
		t.Errorf("%+v", d)
	}
}

func TestDBS21_OtherFilesStayOutOfReach(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)")
	dir := filepath.Dir(a.File)
	other := filepath.Join(dir, "other.sqlite")
	s := dbtest.Run(t, Open, a)
	for _, q := range []string{
		"ATTACH '" + other + "' AS o", "ATTACH ('" + other + "') AS o", "ATTACH '' AS o", "ATTACH ':memory:' AS o", "DETACH main",
		"VACUUM INTO '" + other + "'", "VACUUM main INTO ('" + other + "')", "SELECT load_extension('x')",
		"PRAGMA journal_mode=OFF", "PRAGMA journal_mode=WAL", "PRAGMA writable_schema=1", "PRAGMA temp_store_directory='/'", "PRAGMA synchronous=OFF",
		"PRAGMA schema_version=1", "PRAGMA page_size=512", "PRAGMA mmap_size=1000000", "PRAGMA trusted_schema=ON", "PRAGMA whatever",
	} {
		refused(t, s, db.FailDenied, q)
	}
	all(t, s, "VACUUM") // the plain one is allowed
	all(t, s, "PRAGMA user_version=7")
	if one(t, s, "PRAGMA user_version") != "7" || one(t, s, "PRAGMA journal_mode") != "delete" {
		t.Error("settings")
	}
	for _, q := range []string{"UPDATE sqlite_schema SET sql='x'", "INSERT INTO sqlite_dbpage VALUES(1, x'00')"} {
		if _, err := s.All(context.Background(), db.Query{SQL: q}); err == nil {
			t.Errorf("%s was possible", q)
		}
	}
	if l := beside(t, a.File); len(l) != 0 {
		t.Error(l)
	}
}

func TestDBS21_Failures(t *testing.T) {
	a := file(t, "CREATE TABLE p(id INTEGER PRIMARY KEY)", "INSERT INTO p VALUES(1)",
		"CREATE TABLE t(a UNIQUE, b NOT NULL DEFAULT 1, c CONSTRAINT small CHECK(c < 10), p REFERENCES p, x, y, UNIQUE(x, y))", "INSERT INTO t(a, x, y) VALUES(1, 1, 1)",
		"CREATE TABLE strict(n INTEGER) STRICT", "CREATE TRIGGER no BEFORE DELETE ON p BEGIN SELECT RAISE(ABORT, 'not this one'); END")
	s := dbtest.Run(t, Open, a)
	for _, x := range []struct{ class, sql, about string }{
		{db.FailSyntax, "SELECT 'ä', FROM t", ""},
		{db.FailSyntax, "SELEC 1", ""},
		{db.FailSyntax, "SELECT (1", ""},
		{db.FailSyntax, "SELECT 1; SELECT 2", ""},
		{db.FailTable, "SELECT * FROM absent", ""},
		{db.FailColumn, "SELECT absent FROM t", ""},
		{db.FailColumn, `SELECT "absent" FROM t`, ""},
		{db.FailColumn, "INSERT INTO t(absent) VALUES(1)", ""},
		{db.FailUnique, "INSERT INTO t(a) VALUES(1)", "t.a."},
		{db.FailUnique, "INSERT INTO t(a, x, y) VALUES(2, 1, 1)", "t.."},
		{db.FailUnique, "INSERT INTO p VALUES(1)", "p.id."},
		{db.FailEmpty, "INSERT INTO t(b) VALUES(NULL)", "t.b."},
		{db.FailCheck, "INSERT INTO t(c) VALUES(11)", "..small"},
		{db.FailReference, "INSERT INTO t(p) VALUES(2)", ".."},
		{db.FailValue, "INSERT INTO strict VALUES('x')", ".."},
		{db.FailValue, "INSERT INTO p VALUES('x')", ".."},
		{db.FailValue, "SELECT zeroblob(999999999)", ".."},
		{db.FailValue, "SELECT ?", ""},
		{db.FailOther, "DELETE FROM p", ""},
		{db.FailOther, "SELECT absent()", ""},
	} {
		f := refused(t, s, x.class, x.sql)
		if got := f.Table + "." + f.Column + "." + f.Constraint; x.about != "" && got != x.about {
			t.Errorf("%s: %q", x.sql, got)
		}
	}
	if f := refused(t, s, db.FailSyntax, "SELECT 'ä🐘', FROM t"); f.Position != 14 {
		t.Errorf("position %d", f.Position)
	}
	if f := refused(t, s, db.FailOther, "DELETE FROM p"); f.Message != "not this one" {
		t.Errorf("%+v", f)
	}
	for _, q := range []string{"", " ; -- nothing", "SELECT 1; -- end", "SELECT 1 /* x */ ;;"} {
		all(t, s, q)
	}
	refused(t, s, db.FailSyntax, "SELECT 1\x00; DROP TABLE t")
}

func TestDBS21_Opening(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)")
	dir := filepath.Dir(a.File)
	put := func(name, content string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good, err := os.ReadFile(a.File)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "a link?mode=rwc&x=%41#.db")
	if err := os.Symlink(a.File, link); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		path  string
		read  bool
		class string
	}{
		{filepath.Join(dir, "missing"), false, db.FailDatabase},
		{filepath.Join(dir, "missing"), true, db.FailDatabase},
		{"test.sqlite", true, db.FailDatabase},
		{dir, true, db.FailDatabase},
		{put("text", strings.Repeat("no database ", 100), 0o600), true, db.FailDamaged},
		{put("locked", string(good), 0o400), false, db.FailDenied},
		{filepath.Join(dir, "locked"), true, ""},
		{put("empty", "", 0o600), true, ""},
		{link, false, ""},
	} {
		if x.path == filepath.Join(dir, "locked") && os.Geteuid() == 0 {
			continue
		}
		r := Test(context.Background(), db.Address{Kind: db.SQLite, File: x.path, ReadOnly: x.read})
		switch last := r.Steps[len(r.Steps)-1]; {
		case len(r.Steps) != 6 || last.Name != db.StepDatabase:
			t.Errorf("%+v", r.Steps)
		case x.class == "" && (r.Failure != nil || r.Hello == nil || last.State != "ok"):
			t.Errorf("%s: %+v", x.path, r)
		case x.class != "" && (r.Failure == nil || r.Failure.Class != x.class || last.State != "failed"):
			t.Errorf("%s: %+v", x.path, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); err == nil {
		t.Error("a file was made")
	}
}

func TestDBS21_T02_Locked(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)", "INSERT INTO t VALUES(1)")
	d := app(t, a.File)
	c, err := d.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	run := func(q string) {
		t.Helper()
		if _, err := c.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	s := dbtest.Run(t, Open, a)
	run("BEGIN EXCLUSIVE")
	start := time.Now()
	f := refused(t, s, db.FailLock, "SELECT * FROM t")
	if took := time.Since(start); took < lockTime || took > lockTime+3*time.Second || f.Hint != hintWriting {
		t.Errorf("%v, %+v", took, f)
	}
	if err := s.Begin(context.Background(), db.Begin{}); !db.Is(err, db.FailLock) {
		t.Error(err)
	}
	// Waiting can be stopped as well.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start = time.Now()
	if _, err := s.All(ctx, db.Query{SQL: "INSERT INTO t VALUES(2)"}); !db.Is(err, db.FailTimeout) || time.Since(start) > time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
	// A short lock is waited for.
	time.AfterFunc(300*time.Millisecond, func() { _, _ = c.ExecContext(context.Background(), "COMMIT") })
	if one(t, s, "SELECT count(*) FROM t") != "1" {
		t.Error("count")
	}
}

func TestDBS21_T03_Damaged(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) INSERT INTO t SELECT 'row ' || i FROM n")
	b, err := os.ReadFile(a.File)
	if err != nil {
		t.Fatal(err)
	}
	copy(b[4096*5:], strings.Repeat("\xee", 4096*3))
	if err := os.WriteFile(a.File, b, 0o600); err != nil {
		t.Fatal(err)
	}
	a.ReadOnly = true
	s := dbtest.Run(t, Open, a)
	refused(t, s, db.FailDamaged, "SELECT sum(length(a)) FROM t")
	if one(t, s, "SELECT a FROM t LIMIT 1") != "row 1" {
		t.Error("the session is of no more use")
	}
}

func TestDBS07_CancelAndTime(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)", "INSERT INTO t VALUES(1)")
	s := dbtest.Run(t, Open, a)
	const endless = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n) SELECT count(*) FROM n"
	for _, q := range []string{endless, "INSERT INTO t " + endless} {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		_, err := s.All(ctx, db.Query{SQL: q})
		if !db.Is(err, db.FailStopped) || time.Since(start) > 2*time.Second {
			t.Errorf("%v after %v", err, time.Since(start))
		}
		if one(t, s, "SELECT count(*) FROM t") != "1" {
			t.Error("the session is of no more use")
		}
	}
	if _, err := s.All(context.Background(), db.Query{SQL: endless, TimeoutMs: 100}); !db.Is(err, db.FailTimeout) {
		t.Error(err)
	}
	// Stopping a change takes the whole step back, and nothing runs outside of it.
	ctx := context.Background()
	if err := s.Begin(ctx, db.Begin{HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	all(t, s, "INSERT INTO t VALUES(2)")
	if _, err := s.All(ctx, db.Query{SQL: "INSERT INTO t " + endless, TimeoutMs: 100}); !db.Is(err, db.FailTimeout) {
		t.Error(err)
	}
	if _, err := s.All(ctx, db.Query{SQL: "INSERT INTO t VALUES(3)"}); err == nil {
		if err := s.Rollback(ctx); err != nil {
			t.Error(err)
		}
	} else if !db.Is(err, db.FailExpired) {
		t.Error(err)
	} else if err := s.Commit(ctx); !db.Is(err, db.FailExpired) {
		t.Error(err)
	}
	if one(t, s, "SELECT count(*) FROM t") != "1" {
		t.Error("something is left of the step")
	}
}

func TestDBS07_Limits(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 2000) INSERT INTO t SELECT i FROM n")
	s := dbtest.Run(t, Open, a)
	get := func(q db.Query) db.Result {
		t.Helper()
		r, err := s.All(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get(db.Query{SQL: "SELECT * FROM t", Rows: 10}); len(r.Rows) != 10 || !r.Cut {
		t.Errorf("%+v", r.Done)
	}
	if r := get(db.Query{SQL: "SELECT * FROM t", Rows: 2000}); len(r.Rows) != 2000 || r.Cut {
		t.Errorf("%+v", r.Done)
	}
	if r := get(db.Query{SQL: "SELECT printf('%0100d', a) FROM t", Bytes: 10_000}); len(r.Rows) == 0 || len(r.Rows) > 100 || !r.Cut {
		t.Errorf("%+v", r.Done)
	}
	if r := get(db.Query{SQL: "SELECT * FROM t", Stream: true}); len(r.Rows) != 2000 || r.Cut {
		t.Errorf("%+v", r.Done)
	}
	long := db.String(strings.Repeat("ä", 100_000))
	if r := get(db.Query{SQL: "SELECT ?", Args: []db.Cell{long}}); len(r.Rows[0][0].Text) > db.CellMax || r.Rows[0][0].Size != 200_000 {
		t.Errorf("%d", len(r.Rows[0][0].Text))
	}
	if r := get(db.Query{SQL: "SELECT ?", Args: []db.Cell{long}, Whole: true}); r.Rows[0][0] != long {
		t.Error("shortened")
	}
	// All changes are made, also if not all of the answer is wanted.
	if r := get(db.Query{SQL: "DELETE FROM t RETURNING a", Rows: 1}); len(r.Rows) != 1 || r.Affected != 2000 {
		t.Errorf("%+v", r.Done)
	}
	if one(t, s, "SELECT count(*) FROM t") != "0" {
		t.Error("rows are left")
	}
	if r := get(db.Query{SQL: "CREATE TABLE u(a)"}); r.Affected != 0 {
		t.Errorf("%+v", r.Done)
	}
}

func TestDBS08_Steps(t *testing.T) {
	ctx := context.Background()
	a := file(t, "CREATE TABLE t(a UNIQUE)", "CREATE TABLE p(id INTEGER PRIMARY KEY)", "CREATE TABLE k(p REFERENCES p DEFERRABLE INITIALLY DEFERRED)")
	s := dbtest.Run(t, Open, a)
	other := dbtest.Run(t, Open, a)
	count := func(want string) {
		t.Helper()
		if got := one(t, other, "SELECT count(*) FROM t"); got != want {
			t.Errorf("%s rows instead of %s", got, want)
		}
	}
	begin := func(s *db.Session) {
		t.Helper()
		if err := s.Begin(ctx, db.Begin{HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
	}
	begin(s)
	all(t, s, "INSERT INTO t VALUES(1)")
	refused(t, s, db.FailUnique, "INSERT INTO t VALUES(1)") // the step goes on
	count("0")
	if err := s.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	count("1")
	begin(s)
	all(t, s, "INSERT INTO t VALUES(2)")
	s.Close() // nobody has decided
	for range 50 {
		if _, err := other.All(ctx, db.Query{SQL: "UPDATE t SET a = a"}); err == nil {
			break
		}
	}
	count("1")

	s = dbtest.Run(t, Open, a)
	all(t, s, "BEGIN")
	if err := s.Begin(ctx, db.Begin{}); !db.Is(err, db.FailOpen) {
		t.Error(err)
	}
	all(t, s, "ROLLBACK")
	begin(s)
	all(t, s, "INSERT INTO t VALUES(3)")
	all(t, s, "COMMIT")
	refused(t, s, db.FailExpired, "INSERT INTO t VALUES(4)")
	if err := s.Commit(ctx); err != nil {
		t.Error(err)
	}
	count("2")
	begin(s)
	all(t, s, "INSERT INTO t VALUES(5)")
	all(t, s, "ROLLBACK")
	if err := s.Commit(ctx); !db.Is(err, db.FailExpired) {
		t.Error(err)
	}
	count("2")
	begin(s)
	all(t, s, "INSERT INTO k VALUES(77)")
	if err := s.Commit(ctx); !db.Is(err, db.FailReference) {
		t.Error(err)
	}
	if one(t, s, "SELECT count(*) FROM k") != "0" {
		t.Error("the step was not taken back")
	}
	if err := s.Commit(ctx); !db.Is(err, db.FailExpired) {
		t.Error(err)
	}
	if err := s.Rollback(ctx); err != nil {
		t.Error(err)
	}

	// One moment, although the application goes on.
	w := file(t, "PRAGMA journal_mode=WAL", "CREATE TABLE t(a)")
	d := app(t, w.File)
	for _, ro := range []bool{false, true} {
		w.ReadOnly = ro
		s = dbtest.Run(t, Open, w)
		if err := s.Begin(ctx, db.Begin{ReadOnly: true, Snapshot: true}); err != nil {
			t.Fatal(err)
		}
		was := one(t, s, "SELECT count(*) FROM t")
		if _, err := d.Exec("INSERT INTO t VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		if now := one(t, s, "SELECT count(*) FROM t"); now != was {
			t.Errorf("%s, then %s", was, now)
		}
		if err := s.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if now := one(t, s, "SELECT count(*) FROM t"); now == was {
			t.Error("the change is not seen after the step")
		}
	}
}

func TestDBS10_Load(t *testing.T) {
	ctx := context.Background()
	a := file(t, `CREATE TABLE "t ""x"(a INTEGER PRIMARY KEY, b TEXT, c)`)
	s := dbtest.Run(t, Open, a)
	l := db.Load{Table: `t "x`, Columns: []string{"a", "b", "c"}, Classes: []string{db.Number, db.Text, db.Number}}
	rows := func(from, to int) func() ([][]db.Cell, error) {
		return func() (r [][]db.Cell, err error) {
			for ; from < to && len(r) < 1000; from++ {
				c := db.String(fmt.Sprint(from))
				r = append(r, []db.Cell{c, c, c})
			}
			return r, nil
		}
	}
	start := time.Now()
	d, err := s.Load(ctx, l, rows(0, 30_000))
	if err != nil || d.Affected != 30_000 {
		t.Fatalf("%+v, %v", d, err)
	}
	t.Logf("30000 rows in %v", time.Since(start))
	if r := all(t, s, `SELECT typeof(a), typeof(b), typeof(c) FROM "t ""x" LIMIT 1`); r.Rows[0][0].Text+r.Rows[0][1].Text+r.Rows[0][2].Text != "integertextinteger" {
		t.Errorf("%+v", r.Rows)
	}
	if _, err := s.Load(ctx, l, rows(29_999, 35_000)); !db.Is(err, db.FailUnique) {
		t.Error(err)
	}
	if err := s.Begin(ctx, db.Begin{HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ctx, l, rows(200_000, 200_010)); err != nil {
		t.Error(err)
	}
	if _, err := s.Load(ctx, l, rows(200_009, 200_020)); !db.Is(err, db.FailUnique) {
		t.Error(err)
	}
	if err := s.Commit(ctx); err != nil {
		t.Error(err)
	}
	if n := one(t, s, `SELECT count(*) FROM "t ""x"`); n != "30010" {
		t.Error(n)
	}
	if _, err := s.Load(ctx, db.Load{Table: `t "x`, Columns: []string{"absent"}}, rows(0, 1)); !db.Is(err, db.FailColumn) {
		t.Error(err)
	}
}

func TestDBS21_ExchangedFile(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)")
	s := dbtest.Run(t, Open, a)
	b, _ := os.ReadFile(a.File)
	if err := os.WriteFile(a.File+".new", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(a.File+".new", a.File); err != nil {
		t.Fatal(err)
	}
	refused(t, s, db.FailConnection, "INSERT INTO t VALUES(1)")
}

// A change that was interrupted lies beside the file. Reading must neither
// show half of it nor hide the reason.
func TestDBS21_InterruptedChange(t *testing.T) {
	a := file(t, "CREATE TABLE t(a)", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) INSERT INTO t SELECT 'old' FROM n")
	d := app(t, a.File)
	for _, q := range []string{"PRAGMA cache_size=1", "BEGIN", "UPDATE t SET a='new'"} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "crashed.sqlite")
	for _, x := range []string{"", "-journal"} {
		b, err := os.ReadFile(a.File + x)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p+x, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := Test(context.Background(), db.Address{Kind: db.SQLite, File: p, ReadOnly: true})
	if r.Failure == nil || r.Failure.Hint != hintLog {
		t.Errorf("%+v", r.Failure)
	}
	s := dbtest.Run(t, Open, db.Address{Kind: db.SQLite, File: p})
	if n := one(t, s, "SELECT count(*) FROM t WHERE a='old'"); n != "5000" {
		t.Error(n)
	}
}
