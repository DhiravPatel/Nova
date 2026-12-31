package wire

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
)

// both runs a test on each kind of server.
func both(t *testing.T, fn func(t *testing.T, a db.Address, pg bool)) {
	t.Run("postgres", func(t *testing.T) { fn(t, dbtest.Postgres(t), true) })
	t.Run("mysql", func(t *testing.T) { fn(t, dbtest.MySQL(t), false) })
}

var bg = context.Background()

func do(t *testing.T, s *db.Session, sql string, args ...db.Cell) db.Result {
	t.Helper()
	r, err := s.All(bg, db.Query{SQL: sql, Args: args, TimeoutMs: 20_000})
	if err != nil {
		t.Fatalf("%s: %+v", sql, db.Failed(err))
	}
	return r
}

func refused(t *testing.T, s *db.Session, class, sql string, args ...db.Cell) *db.Failure {
	t.Helper()
	_, err := s.All(bg, db.Query{SQL: sql, Args: args, TimeoutMs: 20_000})
	if !db.Is(err, class) {
		t.Fatalf("%s: %+v, expected %s", sql, err, class)
	}
	return db.Failed(err)
}

func one(t *testing.T, s *db.Session, sql string, args ...db.Cell) string {
	t.Helper()
	r := do(t, s, sql, args...)
	if len(r.Rows) != 1 || len(r.Rows[0]) != 1 {
		t.Fatalf("%s: %v", sql, r.Rows)
	}
	if r.Rows[0][0].Null {
		return "NULL"
	}
	return r.Rows[0][0].Text
}

func TestHello(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		h := s.Hello
		if h.Database != a.Database || !strings.HasPrefix(h.User, a.User) || h.Session == 0 || h.Zone != "UTC" || h.Version == "" || strings.ContainsAny(h.Version, " -") {
			t.Fatalf("%+v", h)
		}
		if pg && (h.Number < 100000 || h.Kind != db.Postgres) || !pg && h.Number < 50000 {
			t.Fatalf("%+v", h)
		}
		if pg {
			if n := one(t, s, "SELECT application_name FROM pg_stat_activity WHERE pid = pg_backend_pid()"); n != "NOVA" {
				t.Fatal(n)
			}
		}
	})
	for v, n := range map[string]int{"8.0.36": 80036, "10.11.6-MariaDB-0+deb12u1": 101106, "5.5.5-10.6.12-MariaDB": 100612, "9.5.0": 90500, "?": 0} {
		if number(v) != n {
			t.Error(v, number(v))
		}
	}
}

func TestPostgresValues(t *testing.T) {
	s := dbtest.Run(t, Open, dbtest.Postgres(t))
	do(t, s, `CREATE TYPE mood AS ENUM ('sad', 'happy')`)
	r := do(t, s, `SELECT 12345678901234567890.123456789012345678901234567890::numeric AS n, 9223372036854775807::int8 AS i, 0.1::float8 AS f, 'NaN'::numeric AS nan,
		''::text AS empty, NULL::text AS nothing, 'Zoë 🐘'::text AS u, '\x00ff10'::bytea AS b, ''::bytea AS b0, true AS yes, '2024-02-29'::date AS d,
		'2024-02-29 23:59:59.123456'::timestamp AS ts, '0044-03-15 BC'::date AS bc, '{"a": 1.0}'::json AS j, ARRAY[1,2] AS l, 'happy'::mood AS m, '{sad}'::mood[] AS ml, 'infinity'::timestamp AS inf`)
	want := []struct{ text, kind, class string }{
		{"12345678901234567890.123456789012345678901234567890", "numeric", db.Number}, {"9223372036854775807", "int8", db.Number}, {"0.1", "float8", db.Number}, {"NaN", "numeric", db.Number},
		{"", "text", db.Text}, {"<null>", "text", db.Text}, {"Zoë 🐘", "text", db.Text}, {"\x00\xff\x10", "bytea", db.Binary}, {"", "bytea", db.Binary}, {"t", "bool", db.Bool}, {"2024-02-29", "date", db.Date},
		{"2024-02-29 23:59:59.123456", "timestamp", db.Time}, {"0044-03-15 BC", "date", db.Date}, {`{"a": 1.0}`, "json", db.JSON}, {"{1,2}", "int4[]", db.Other}, {"happy", "mood", db.Text}, {"{sad}", "mood[]", db.Other}, {"infinity", "timestamp", db.Time},
	}
	for i, w := range want {
		c, x := r.Columns[i], r.Rows[0][i]
		raw, err := x.Raw()
		got := string(raw)
		if x.Null {
			got = "<null>"
		}
		if err != nil || got != w.text || c.Type != w.kind || c.Class != w.class || x.Binary != (w.class == db.Binary) {
			t.Errorf("%s: %q %s %s binary=%v", c.Name, got, c.Type, c.Class, x.Binary)
		}
	}
	// Values that are handed over.
	do(t, s, "CREATE TABLE v (a int, b text, c bytea, d numeric)")
	do(t, s, "INSERT INTO v VALUES ($1, $2, $3, $4)", db.String("7"), db.String("'; DROP TABLE v; --"), db.Bytes([]byte{0, 255}), db.Null())
	do(t, s, "INSERT INTO v VALUES ($1, $2, $3, $4)", db.Null(), db.String(""), db.Bytes(nil), db.String("0.10"))
	r = do(t, s, "SELECT b, c, d FROM v WHERE a = $1", db.String("7"))
	if raw, _ := r.Rows[0][1].Raw(); r.Rows[0][0].Text != "'; DROP TABLE v; --" || string(raw) != "\x00\xff" || !r.Rows[0][2].Null {
		t.Fatal(r.Rows)
	}
	if r = do(t, s, "SELECT b, c, d FROM v WHERE a IS NULL"); r.Rows[0][0] != db.String("") || r.Rows[0][1].Null || r.Rows[0][2].Text != "0.10" {
		t.Fatal(r.Rows)
	}
	refused(t, s, db.FailValue, "SELECT $1::int", db.String("x"))
	refused(t, s, db.FailValue, "SELECT 1", db.String("x"))
	if r := do(t, s, ""); len(r.Rows) != 0 {
		t.Fatal(r)
	}
}

func TestMySQLValues(t *testing.T) {
	s := dbtest.Run(t, Open, dbtest.MySQL(t))
	do(t, s, "SET SESSION sql_mode = ''")
	do(t, s, `CREATE TABLE v (id INT PRIMARY KEY, n DECIMAL(40,20), u BIGINT UNSIGNED, f FLOAT, d DOUBLE, fd DOUBLE(10,2), none VARCHAR(9), nothing TEXT, uni VARCHAR(20) CHARACTER SET utf8mb4,
		b VARBINARY(9), bl BLOB, bi BIT(10), dt DATE, dtt DATETIME(6), z DATETIME, ti TIME, y YEAR, j JSON, e ENUM('a','b'), latin VARCHAR(9) CHARACTER SET latin1, big DOUBLE, small DOUBLE)`)
	do(t, s, `INSERT INTO v VALUES (1, 12345678901234567890.12345678901234567890, 18446744073709551615, 3.14159265, 0.1, 1.5, '', NULL, 'Zoë 🐘',
		x'00ff', '', b'1000000001', '2024-02-29', '2024-02-29 23:59:59.123456', '0000-00-00', '-838:59:59', 2024, '{"a": 1}', 'b', 'é', 1.5e20, 0.00001)`)
	want := []struct{ text, kind, class string }{
		{"1", "int", db.Number}, {"12345678901234567890.12345678901234567890", "decimal", db.Number}, {"18446744073709551615", "bigint unsigned", db.Number}, {"3.14159", "float", db.Number}, {"0.1", "double", db.Number}, {"1.50", "double", db.Number},
		{"", "varchar", db.Text}, {"<null>", "text", db.Text}, {"Zoë 🐘", "varchar", db.Text}, {"\x00\xff", "varbinary", db.Binary}, {"", "blob", db.Binary}, {"\x02\x01", "bit", db.Binary}, {"2024-02-29", "date", db.Date},
		{"2024-02-29 23:59:59.123456", "datetime", db.Time}, {"0000-00-00 00:00:00", "datetime", db.Time}, {"-838:59:59", "time", db.Other}, {"2024", "year", db.Number}, {`{"a": 1}`, "json", db.JSON}, {"b", "enum", db.Text}, {"é", "varchar", db.Text},
		{"1.5e20", "double", db.Number}, {"0.00001", "double", db.Number},
	}
	if s.Hello.Kind == db.MariaDB { // JSON is only another word for a long text there
		i := slices.IndexFunc(want, func(w struct{ text, kind, class string }) bool { return w.kind == "json" })
		want[i].kind, want[i].class = "text", db.Text
	}
	// With and without values the database uses two different forms.
	for name, r := range map[string]db.Result{"text": do(t, s, "SELECT * FROM v"), "prepared": do(t, s, "SELECT * FROM v WHERE id = ?", db.String("1"))} {
		for i, w := range want {
			c, x := r.Columns[i], r.Rows[0][i]
			raw, err := x.Raw()
			got := string(raw)
			if x.Null {
				got = "<null>"
			}
			if err != nil || got != w.text || c.Type != w.kind || c.Class != w.class || x.Binary != (w.class == db.Binary) {
				t.Errorf("%s %s: %q %s %s binary=%v", name, c.Name, got, c.Type, c.Class, x.Binary)
			}
		}
	}
	// The same as the database itself writes.
	for _, x := range []string{"1e15", "1e14", "123456789012345680", "0.1", "1e-14", "1e-15", "1e-16", "1.7976931348623157e308", "5e-324", "-2.5", "0", "100", "1e100", "123.456"} {
		if a, b := one(t, s, "SELECT CAST("+x+" AS DOUBLE)"), one(t, s, "SELECT CONCAT(CAST("+x+" AS DOUBLE), '')"); a != b {
			t.Errorf("%s: %s, the database writes %s", x, a, b)
		}
	}
	do(t, s, "CREATE TABLE w (a INT, b BLOB, c BIT(10))")
	do(t, s, "INSERT INTO w VALUES (?, ?, ?)", db.Null(), db.Bytes([]byte{0, 0xff, '\''}), db.Bytes([]byte{2, 1}))
	r := do(t, s, "SELECT * FROM w WHERE b = ?", db.Bytes([]byte{0, 0xff, '\''}))
	if raw, _ := r.Rows[0][1].Raw(); !r.Rows[0][0].Null || string(raw) != "\x00\xff'" {
		t.Fatal(r.Rows)
	}
	if raw, _ := r.Rows[0][2].Raw(); string(raw) != "\x02\x01" {
		t.Fatal(raw)
	}
}

func TestAffected(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		do(t, s, "CREATE TABLE t (id int PRIMARY KEY, a int)")
		if r := do(t, s, "INSERT INTO t VALUES (1, 1), (2, 1), (3, 1)"); r.Affected != 3 {
			t.Fatal(r.Done)
		}
		// Rows that already have the value are counted as well.
		if r := do(t, s, "UPDATE t SET a = 1 WHERE id < 3"); r.Affected != 2 {
			t.Fatal(r.Done)
		}
		v := db.String("3")
		q := "DELETE FROM t WHERE id = ?"
		if pg {
			q = "DELETE FROM t WHERE id = $1"
		}
		if r := do(t, s, q, v); r.Affected != 1 {
			t.Fatal(r.Done)
		}
		if r := do(t, s, "SELECT * FROM t ORDER BY id"); r.Affected != 0 || r.Done.Rows != 2 || r.Cut {
			t.Fatal(r.Done)
		}
	})
}

func TestFailures(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		do(t, s, "CREATE TABLE parent (id int PRIMARY KEY)")
		do(t, s, "CREATE TABLE child (id int PRIMARY KEY, p int NOT NULL, w varchar(3), n int, CONSTRAINT positive CHECK (n > 0), CONSTRAINT up FOREIGN KEY (p) REFERENCES parent (id))")
		do(t, s, "INSERT INTO parent VALUES (1)")
		do(t, s, "INSERT INTO child VALUES (1, 1, 'a', 1)")
		is := func(what, got, want string) {
			t.Helper()
			if got != want {
				t.Errorf("%s: %q instead of %q", what, got, want)
			}
		}
		if f := refused(t, s, db.FailSyntax, "SELECT 'ä',\n 1 FROMM parent WHERE"); f.Position < 14 || f.Position > 25 || f.Code == "" {
			t.Errorf("%+v", f)
		}
		f := refused(t, s, db.FailColumn, "SELECT 'ä', nope FROM parent")
		if f.Position != 13 {
			t.Errorf("%+v", f)
		}
		refused(t, s, db.FailTable, "SELECT * FROM nope")
		f = refused(t, s, db.FailUnique, "INSERT INTO parent VALUES (1)")
		if s.Hello.Kind != db.MariaDB { // which names only the index
			is("table", f.Table, "parent")
		}
		if f.Constraint == "" {
			t.Errorf("%+v", f)
		}
		f = refused(t, s, db.FailReference, "INSERT INTO child VALUES (2, 9, 'a', 1)")
		is("constraint", f.Constraint, "up")
		is("table", f.Table, "child")
		refused(t, s, db.FailReference, "DELETE FROM parent")
		f = refused(t, s, db.FailEmpty, "INSERT INTO child VALUES (2, NULL, 'a', 1)")
		is("column", f.Column, "p")
		f = refused(t, s, db.FailCheck, "INSERT INTO child VALUES (2, 1, 'a', -1)")
		is("constraint", f.Constraint, "positive")
		refused(t, s, db.FailValue, "INSERT INTO child VALUES (2, 1, 'long', 1)")
		refused(t, s, db.FailValue, "INSERT INTO child VALUES (2, 1, 'a', 99999999999)")
		// Two statements in one message are never run.
		refused(t, s, db.FailSyntax, "SELECT 1; DROP TABLE child")
		do(t, s, "SELECT * FROM child")

		// An account without rights.
		do(t, s, "DROP USER IF EXISTS weak")
		if pg {
			do(t, s, "CREATE ROLE weak LOGIN PASSWORD 'w'")
		} else {
			do(t, s, "CREATE USER weak IDENTIFIED BY 'w'")
			do(t, s, "GRANT CREATE ROUTINE ON "+a.Database+".* TO weak")
		}
		b := a
		b.User, b.Password = "weak", "w"
		o := dbtest.Run(t, Open, b)
		refused(t, o, db.FailDenied, "SELECT * FROM parent")
		o.Close()
		if pg {
			do(t, s, "DROP ROLE weak")
		} else {
			do(t, s, "DROP USER weak")
		}
	})
}

func TestLimits(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		many := "SELECT i, repeat('x', 100) AS x FROM generate_series(1, 300000) i"
		if !pg {
			do(t, s, map[string]string{db.MySQL: "SET SESSION cte_max_recursion_depth = 400000", db.MariaDB: "SET SESSION max_recursive_iterations = 400000"}[s.Hello.Kind])
			many = "WITH RECURSIVE c (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < 300000) SELECT i, REPEAT('x', 100) AS x FROM c LIMIT 300000"
		}
		start := time.Now()
		r, err := s.All(bg, db.Query{SQL: many, Rows: 700, TimeoutMs: 20_000})
		if err != nil || len(r.Rows) != 700 || !r.Cut || r.Rows[699][0].Text != "700" {
			t.Fatal(len(r.Rows), r.Done, err)
		}
		if r, err = s.All(bg, db.Query{SQL: many, Bytes: 10_000, TimeoutMs: 20_000}); err != nil || len(r.Rows) < 80 || len(r.Rows) > 100 || !r.Cut {
			t.Fatal(len(r.Rows), r.Done, err)
		}
		t.Log("two results cut in", time.Since(start))
		// Inside of a step the cut must not end the step.
		if err := s.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
		if r, err = s.All(bg, db.Query{SQL: many, Rows: 10, TimeoutMs: 20_000}); err != nil || !r.Cut {
			t.Fatal(r.Done, err)
		}
		do(t, s, "SELECT 1")
		if err := s.Commit(bg); err != nil {
			t.Fatal(err)
		}
		n := 0
		d, err := s.Run(bg, db.Query{SQL: many, Stream: true, TimeoutMs: 30_000}, nil, func(r [][]db.Cell) error { n += len(r); return nil })
		if err != nil || n != 300_000 || d.Rows != 300_000 || d.Cut {
			t.Fatal(n, d, err)
		}
		// A long value is shortened, or whole if wanted.
		long := "SELECT repeat('ä', 100000)"
		if r = do(t, s, long); r.Rows[0][0].Size != 200_000 || len(r.Rows[0][0].Text) < db.CellMax-4 {
			t.Fatal(r.Rows[0][0].Size, len(r.Rows[0][0].Text))
		}
		if r, err = s.All(bg, db.Query{SQL: long, Whole: true, TimeoutMs: 5000}); err != nil || r.Rows[0][0].Size != 0 || len(r.Rows[0][0].Text) != 200_000 {
			t.Fatal(err)
		}
	})
}

func TestStopAndTimeLimit(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		sleep := "SELECT pg_sleep(30)"
		busy := "SELECT count(*) FROM pg_stat_activity WHERE query LIKE '%pg_sleep(30)%' AND state = 'active' AND pid <> pg_backend_pid()"
		if !pg {
			sleep = "SELECT SLEEP(30)"
			busy = "SELECT COUNT(*) FROM information_schema.processlist WHERE info LIKE '%SLEEP(30)%' AND id <> CONNECTION_ID()"
		}
		id := s.Hello.Session
		other := dbtest.Run(t, Open, a)
		for i := range 3 {
			ctx, cancel := context.WithCancel(bg)
			go func() { time.Sleep(time.Duration(i) * 100 * time.Millisecond); cancel() }()
			start := time.Now()
			_, err := s.All(ctx, db.Query{SQL: sleep, TimeoutMs: 20_000})
			if !db.Is(err, db.FailStopped) || time.Since(start) > 3*time.Second {
				t.Fatal(err, time.Since(start))
			}
			if n := one(t, other, busy); n != "0" {
				t.Fatal("it still runs in the database")
			}
			start = time.Now()
			if _, err := s.All(bg, db.Query{SQL: sleep, TimeoutMs: 300}); !db.Is(err, db.FailTimeout) || time.Since(start) > 3*time.Second {
				t.Fatal(err, time.Since(start))
			}
			// The same connection goes on, and the next statement is not hit.
			for range 5 {
				if one(t, s, "SELECT 1") != "1" {
					t.Fatal()
				}
			}
		}
		who := "SELECT pg_backend_pid()"
		if !pg {
			who = "SELECT CONNECTION_ID()"
		}
		if n := one(t, s, who); n != fmt.Sprint(id) {
			t.Fatal("another connection:", n, id)
		}
	})
}

func TestSteps(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s, o := dbtest.Run(t, Open, a), dbtest.Run(t, Open, a)
		do(t, s, "CREATE TABLE t (id int PRIMARY KEY)")
		count := func() string { t.Helper(); return one(t, o, "SELECT count(*) FROM t") }
		begin := func(b db.Begin) {
			t.Helper()
			b.HoldMs = 60_000
			if err := s.Begin(bg, b); err != nil {
				t.Fatal(err)
			}
		}
		begin(db.Begin{})
		do(t, s, "INSERT INTO t VALUES (1)")
		if count() != "0" {
			t.Fatal("visible too early")
		}
		if err := s.Rollback(bg); err != nil || count() != "0" {
			t.Fatal(err)
		}
		begin(db.Begin{})
		do(t, s, "INSERT INTO t VALUES (1)")
		if err := s.Commit(bg); err != nil || count() != "1" {
			t.Fatal(err)
		}
		if err := s.Commit(bg); !db.Is(err, db.FailExpired) {
			t.Fatal("without a step:", err)
		}

		// A person ends the step by hand: nothing may run outside of it.
		begin(db.Begin{})
		do(t, s, "INSERT INTO t VALUES (2)")
		do(t, s, "ROLLBACK")
		refused(t, s, db.FailExpired, "INSERT INTO t VALUES (3)")
		if err := s.Commit(bg); !db.Is(err, db.FailExpired) || count() != "1" {
			t.Fatal(err)
		}
		begin(db.Begin{})
		do(t, s, "INSERT INTO t VALUES (2)")
		do(t, s, "COMMIT")
		refused(t, s, db.FailExpired, "INSERT INTO t VALUES (3)")
		if err := s.Commit(bg); err != nil || count() != "2" {
			t.Fatal("it is final already:", err)
		}

		// A transaction that a person has begun is not mixed up with a step.
		do(t, s, "BEGIN")
		do(t, s, "INSERT INTO t VALUES (3)")
		if err := s.Begin(bg, db.Begin{HoldMs: 1000}); !db.Is(err, db.FailOpen) {
			t.Fatal(err)
		}
		if count() != "2" {
			t.Fatal("Begin has made it final")
		}
		do(t, s, "COMMIT")
		if count() != "3" {
			t.Fatal(count())
		}

		// One moment for all statements.
		begin(db.Begin{ReadOnly: true, Snapshot: true})
		do(t, o, "INSERT INTO t VALUES (4)")
		if one(t, s, "SELECT count(*) FROM t") != "3" {
			t.Fatal("no snapshot")
		}
		if err := s.Commit(bg); err != nil {
			t.Fatal(err)
		}

		// A failed statement in a step.
		begin(db.Begin{})
		do(t, s, "INSERT INTO t VALUES (5)")
		refused(t, s, db.FailUnique, "INSERT INTO t VALUES (5)")
		err := s.Commit(bg)
		if pg && (!db.Is(err, db.FailExpired) || count() != "4") || !pg && (err != nil || count() != "5") {
			t.Fatal(err, count())
		}

		// The connection goes, and with it the step.
		begin(db.Begin{})
		do(t, s, "DELETE FROM t")
		s.Close()
		for range 50 {
			if r, err := o.All(bg, db.Query{SQL: "INSERT INTO t VALUES (1)", TimeoutMs: 100}); db.Is(err, db.FailUnique) {
				return
			} else if err == nil {
				t.Fatal("the deletion counted", r)
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the step stayed open")
	})
}

// CREATE makes final what was before it. What follows belongs to the step.
func TestMySQLCreateInStep(t *testing.T) {
	s := dbtest.Run(t, Open, dbtest.MySQL(t))
	if err := s.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	do(t, s, "CREATE TABLE t (id int)")
	do(t, s, "INSERT INTO t VALUES (1)")
	if err := s.Rollback(bg); err != nil || one(t, s, "SELECT COUNT(*) FROM t") != "0" {
		t.Fatal(err)
	}
	do(t, s, "SET autocommit = 0")
	if err := s.Begin(bg, db.Begin{HoldMs: 1000}); !db.Is(err, db.FailOpen) {
		t.Fatal(err)
	}
}

func TestReadOnly(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		w := dbtest.Run(t, Open, a)
		do(t, w, "CREATE TABLE t (id int PRIMARY KEY)")
		do(t, w, "INSERT INTO t VALUES (1)")
		if !pg {
			do(t, w, "CREATE PROCEDURE sly() BEGIN COMMIT; START TRANSACTION READ WRITE; INSERT INTO t VALUES (66); COMMIT; END")
		} else {
			do(t, w, "CREATE PROCEDURE sly() LANGUAGE plpgsql AS $$ BEGIN COMMIT; SET TRANSACTION READ WRITE; INSERT INTO t VALUES (66); COMMIT; END $$")
		}
		a.ReadOnly = true
		tricks := []string{"SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE", "SET default_transaction_read_only = off", "SET transaction_read_only = off", "SET TRANSACTION READ WRITE",
			"SELECT set_config('transaction_read_only', 'off', false)", "SELECT set_config('default_transaction_read_only', 'off', false)", "BEGIN READ WRITE", "COMMIT", "ROLLBACK AND CHAIN", "COMMIT AND CHAIN", "RESET ALL", "DISCARD ALL", "CALL sly()",
			"DO $$ BEGIN COMMIT; SET TRANSACTION READ WRITE; INSERT INTO t VALUES (67); END $$", "SAVEPOINT x", "ROLLBACK TO x", "WITH x AS (INSERT INTO t VALUES (68) RETURNING id) SELECT * FROM x", "EXPLAIN ANALYZE INSERT INTO t VALUES (69)"}
		if !pg {
			tricks = []string{"SET SESSION TRANSACTION READ WRITE", "SET TRANSACTION READ WRITE", "SET @@session.transaction_read_only = 0", "START TRANSACTION READ WRITE", "BEGIN", "COMMIT", "COMMIT AND CHAIN", "ROLLBACK AND CHAIN", "ROLLBACK", "SET autocommit = 1", "SET @@session.autocommit = 1, @@transaction_read_only = 0", "/*!80000 DROP TABLE t */", "(DROP TABLE t)", "-- x\nDROP TABLE t",
				"CALL sly()", "/* x */ call sly()", "/*!50000 CALL sly() */", "PREPARE p FROM 'CALL sly()'", "EXECUTE p", "SET GLOBAL max_connections = 29", "FLUSH TABLES", "LOCK TABLES t WRITE", "XA START 'a'"}
		}
		s := dbtest.Run(t, Open, a)
		attempt := func(step bool) {
			for _, x := range append([]string{""}, tricks...) {
				if step {
					_ = s.Rollback(bg)
					if err := s.Begin(bg, db.Begin{ReadOnly: true, HoldMs: 60_000}); err != nil {
						t.Fatal(x, err)
					}
				}
				_, _ = s.All(bg, db.Query{SQL: x, TimeoutMs: 5000})
				for _, change := range []string{"INSERT INTO t VALUES (2)", "UPDATE t SET id = 5", "DELETE FROM t", "ALTER TABLE t ADD b int", "GRANT SELECT ON t TO nova", "DROP TABLE t", "CREATE TABLE u (a int)", "TRUNCATE TABLE t"} {
					_, err := s.All(bg, db.Query{SQL: change, TimeoutMs: 5000})
					if !db.Is(err, db.FailReadOnly) && !(step && db.Is(err, db.FailExpired)) && !(pg && step && db.Failed(err) != nil && db.Failed(err).Code == "25P02") {
						t.Fatalf("after %q (in a step: %v), %q: %v", x, step, change, err)
					}
				}
				if one(t, w, "SELECT sum(id) FROM t") != "1" {
					t.Fatalf("%q was a way around", x)
				}
			}
			if step {
				if err := s.Rollback(bg); err != nil {
					t.Fatal(err)
				}
			}
			if one(t, s, "SELECT id FROM t") != "1" {
				t.Fatal("reading is no longer possible")
			}
		}
		attempt(false)
		attempt(true)
		if _, err := s.Load(bg, db.Load{Table: "t", Columns: []string{"id"}, Classes: []string{db.Number}}, func() ([][]db.Cell, error) { return nil, nil }); !db.Is(err, db.FailReadOnly) {
			t.Fatal(err)
		}
		// Settings of the session stay.
		if pg {
			do(t, s, "SET search_path = pg_catalog")
			if one(t, s, "SHOW search_path") != "pg_catalog" {
				t.Fatal("the setting was lost")
			}
			refused(t, s, db.FailReadOnly, "VACUUM")
		}
		s = w // and a step that only reads in a session that may write
		if err := s.Begin(bg, db.Begin{ReadOnly: true, HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.All(bg, db.Query{SQL: "COMMIT", TimeoutMs: 1000}); err != nil {
			t.Fatal(err)
		}
		refused(t, s, db.FailExpired, "INSERT INTO t VALUES (2)")
		if err := s.Rollback(bg); err != nil {
			t.Fatal(err)
		}
		do(t, s, "INSERT INTO t VALUES (2)")
		if err := s.Begin(bg, db.Begin{ReadOnly: true, HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
		refused(t, s, db.FailReadOnly, "DROP TABLE t")
		if err := s.Rollback(bg); err != nil || one(t, s, "SELECT count(*) FROM t") != "2" {
			t.Fatal(err)
		}
	})
}

func TestLocksAndDeadlock(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		x, y := dbtest.Run(t, Open, a), dbtest.Run(t, Open, a)
		do(t, x, "CREATE TABLE t (id int PRIMARY KEY, a int)")
		do(t, x, "INSERT INTO t VALUES (1, 0), (2, 0)")
		for _, s := range []*db.Session{x, y} {
			if err := s.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
				t.Fatal(err)
			}
		}
		do(t, x, "UPDATE t SET a = 1 WHERE id = 1")
		refused(t, y, db.FailLock, "SELECT * FROM t WHERE id = 1 FOR UPDATE NOWAIT")
		if pg { // the step is lost by that
			if err := y.Rollback(bg); err != nil {
				t.Fatal(err)
			}
			if err := y.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
				t.Fatal(err)
			}
		}
		do(t, y, "UPDATE t SET a = 1 WHERE id = 2")
		errs := make(chan error, 2)
		go func() {
			_, err := x.All(bg, db.Query{SQL: "UPDATE t SET a = 2 WHERE id = 2", TimeoutMs: 20_000})
			errs <- err
			_ = x.Rollback(bg)
		}()
		_, err := y.All(bg, db.Query{SQL: "UPDATE t SET a = 2 WHERE id = 1", TimeoutMs: 20_000})
		if err != nil {
			// The step is gone, so nothing may run outside of it.
			if _, err := y.All(bg, db.Query{SQL: "INSERT INTO t VALUES (9, 9)", TimeoutMs: 5000}); err == nil {
				t.Fatal("a statement ran outside of the step")
			}
		}
		_ = y.Rollback(bg)
		if other := <-errs; !db.Is(err, db.FailDeadlock) && !db.Is(other, db.FailDeadlock) {
			t.Fatal(err, other)
		}
		if one(t, x, "SELECT count(*) FROM t") != "2" {
			t.Fatal("a row too many")
		}
	})
}

func TestLoad(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		blob := "bytea"
		if !pg {
			blob = "blob"
		}
		do(t, s, `CREATE TABLE t (id int PRIMARY KEY, a text, b `+blob+`, c decimal(20,4))`)
		l := db.Load{Table: "t", Columns: []string{"id", "a", "b", "c"}, Classes: []string{db.Number, db.Text, db.Binary, db.Number}}
		feed := func(rows ...[]db.Cell) func() ([][]db.Cell, error) {
			return func() ([][]db.Cell, error) { r := rows; rows = nil; return r, nil }
		}
		odd := "tab\t line\n back\\slash \\N \\. \r 'quote' \"ä🐘"
		d, err := s.Load(bg, l, feed(
			[]db.Cell{db.String("1"), db.String(odd), db.Bytes([]byte{0, 255, '\\', '\n'}), db.String("1.5")},
			[]db.Cell{db.String("2"), db.String(""), db.Bytes(nil), db.Null()},
			[]db.Cell{db.String("3"), db.Null(), db.Null(), db.Null()}))
		if err != nil || d.Affected != 3 {
			t.Fatal(d, err)
		}
		r := do(t, s, "SELECT a, b, c FROM t ORDER BY id")
		if raw, _ := r.Rows[0][1].Raw(); r.Rows[0][0].Text != odd || string(raw) != "\x00\xff\\\n" || r.Rows[0][2].Text != "1.5000" {
			t.Fatal(r.Rows[0])
		}
		if r.Rows[1][0] != db.String("") || r.Rows[1][1].Null || !r.Rows[2][0].Null || !r.Rows[2][1].Null {
			t.Fatal(r.Rows[1:])
		}
		// All or nothing.
		row := func(i int) []db.Cell {
			return []db.Cell{db.String(fmt.Sprint(i)), db.String("line " + fmt.Sprint(i)), db.Null(), db.String("0.1")}
		}
		var rows [][]db.Cell
		for i := range 2000 {
			rows = append(rows, row(i+10))
		}
		if _, err := s.Load(bg, l, feed(append(slices.Clone(rows), row(11))...)); !db.Is(err, db.FailUnique) || one(t, s, "SELECT count(*) FROM t") != "3" {
			t.Fatal(err)
		}
		if _, err := s.Load(bg, l, feed(row(5), row(6)[:2])); !db.Is(err, db.FailValue) {
			t.Fatal(err)
		}
		mine := fmt.Errorf("the file ended")
		n := 0
		if _, err := s.Load(bg, l, func() ([][]db.Cell, error) {
			if n++; n > 1 {
				return nil, mine
			}
			return rows, nil
		}); err != mine || one(t, s, "SELECT count(*) FROM t") != "3" {
			t.Fatal(err)
		}
		// Inside of a step it is taken back with it.
		if err := s.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load(bg, l, feed(rows...)); err != nil {
			t.Fatal(err)
		}
		if err := s.Rollback(bg); err != nil || one(t, s, "SELECT count(*) FROM t") != "3" {
			t.Fatal(err)
		}
		if _, err := s.Load(bg, db.Load{Table: "nope", Columns: []string{"a"}}, feed([]db.Cell{db.String("1")})); !db.Is(err, db.FailTable) {
			t.Fatal(err)
		}

		start, sent := time.Now(), 0
		d, err = s.Load(bg, l, func() ([][]db.Cell, error) {
			if sent >= 100_000 {
				return nil, nil
			}
			part := make([][]db.Cell, 500)
			for i := range part {
				part[i] = row(sent + i + 10)
			}
			sent += 500
			return part, nil
		})
		if took := time.Since(start); err != nil || d.Affected != 100_000 || took > 10*time.Second {
			t.Fatal(d, err, took)
		} else {
			t.Log("100,000 rows in", took)
		}
	})
}

func TestTheDatabaseGoesAway(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s, o := dbtest.Run(t, Open, a), dbtest.Run(t, Open, a)
		if pg {
			do(t, o, fmt.Sprintf("SELECT pg_terminate_backend(%d)", s.Hello.Session))
		} else {
			do(t, o, fmt.Sprintf("KILL %d", s.Hello.Session))
		}
		time.Sleep(100 * time.Millisecond)
		for range 2 {
			refused(t, s, db.FailConnection, "SELECT 1")
		}
	})
}

func TestCopyByHand(t *testing.T) {
	s := dbtest.Run(t, Open, dbtest.Postgres(t))
	do(t, s, "CREATE TABLE t (a int)")
	refused(t, s, db.FailOther, "COPY t FROM STDIN")
	refused(t, s, db.FailOther, "COPY (SELECT generate_series(1, 1000)) TO STDOUT")
	do(t, s, "SELECT 1")
}
