package lite

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
)

func target(t testing.TB, like string) string {
	t.Helper()
	h, _, err := ReadHeader(like)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // links are refused
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "to.sqlite")
	if err := os.WriteFile(p, Blank(h, 4711), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDBS21_T01_Copy(t *testing.T) {
	ctx := context.Background()
	for _, x := range []string{"delete 512", "wal 4096", "wal 65536", "delete 8192"} {
		var mode, size string
		fmt.Sscan(x, &mode, &size)
		a := dbtest.SQLite(t)
		os.Remove(a.File)
		d := app(t, a.File)
		run := func(q string) {
			t.Helper()
			if _, err := d.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		run("PRAGMA page_size=" + size)
		run("PRAGMA journal_mode=" + mode)
		run("PRAGMA user_version=12")
		run("CREATE TABLE t(a, b)")
		run("INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) SELECT i, hex(i) FROM n")
		// The newest changes are still in the log, and the application is open.
		to := target(t, a.File)
		if err := Copy(ctx, a.File, to, 4711); err != nil {
			t.Fatalf("%s: %v", x, err)
		}
		run("INSERT INTO t VALUES(1, 1)")
		if l, err := Check(ctx, to); err != nil || len(l) != 0 {
			t.Errorf("%s: %v, %v", x, l, err)
		}
		s := dbtest.Run(t, Open, db.Address{Kind: db.SQLite, File: to, ReadOnly: true})
		if n, v, p := one(t, s, "SELECT count(*) FROM t"), one(t, s, "PRAGMA user_version"), one(t, s, "PRAGMA page_size"); n != "5000" || v != "12" || p != size {
			t.Errorf("%s: %s rows, version %s, pages of %s", x, n, v, p)
		}
		if l := beside(t, to); len(l) != 0 {
			t.Errorf("%s: %v lies beside the copy", x, l)
		}
	}
}

// Somebody has put another file in the place of the new one.
func TestDBS21_CopyIntoAnotherFile(t *testing.T) {
	a, other := file(t, "CREATE TABLE t(a)"), file(t, "CREATE TABLE precious(a)")
	was, _ := os.ReadFile(other.File)
	if err := Copy(context.Background(), a.File, other.File, 4711); err == nil {
		t.Error("the file was overwritten")
	}
	if _, err := Rescue(context.Background(), a.File, other.File, 4711); err == nil {
		t.Error("the file was overwritten")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(other.File, link); err != nil {
		t.Fatal(err)
	}
	if err := Copy(context.Background(), a.File, link, 0); err == nil {
		t.Error("a link was followed")
	}
	if now, _ := os.ReadFile(other.File); string(now) != string(was) {
		t.Error("the file has changed")
	}
}

func TestDBS21_T02_CopyOfABusyFile(t *testing.T) {
	was := wholeSize
	wholeSize = 0
	defer func() { wholeSize = was }()
	a := file(t, "CREATE TABLE t(a, b)", "INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 20000) SELECT 1, zeroblob(1000) FROM n")
	d := app(t, a.File)
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		defer func() { done <- n }()
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				if _, err := d.Exec("UPDATE t SET a = a + 1 WHERE rowid < 100"); err == nil {
					n++
				}
			}
		}
	}()
	to := target(t, a.File)
	err := Copy(context.Background(), a.File, to, 4711)
	close(stop)
	if n := <-done; n == 0 {
		t.Error("the application was held up")
	}
	if err != nil && !db.Is(err, db.FailLock) {
		t.Fatal(err)
	}
	if err == nil {
		s := dbtest.Run(t, Open, db.Address{Kind: db.SQLite, File: to, ReadOnly: true})
		if n := one(t, s, "SELECT count(DISTINCT a) FROM t WHERE rowid < 100"); n != "1" {
			t.Errorf("%s moments in one copy", n)
		}
	}
	t.Log(err)
}

func TestDBS21_T03_Check(t *testing.T) {
	ctx := context.Background()
	a := file(t, "CREATE TABLE p(id INTEGER PRIMARY KEY)", "CREATE TABLE k(p REFERENCES p)", "INSERT INTO k VALUES(5)", "CREATE TABLE t(a)",
		"INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 20000) SELECT hex(i) FROM n", "CREATE INDEX i ON t(a)")
	if l, err := Check(ctx, a.File); err != nil || len(l) != 1 || !strings.Contains(l[0], "row of k") {
		t.Errorf("%q, %v", l, err)
	}
	b, _ := os.ReadFile(a.File)
	for p := 20; p < 100; p++ {
		copy(b[p*4096:], "broken broken")
	}
	if err := os.WriteFile(a.File, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := Check(ctx, a.File); err != nil || len(l) == 0 || len(l) > linesMax {
		t.Errorf("%d lines, %v", len(l), err)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Check(c, a.File); !db.Is(err, db.FailStopped) {
		t.Error(err)
	}
}

func TestDBS21_T03_Rescue(t *testing.T) {
	ctx := context.Background()
	const n = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) SELECT "
	a := file(t, "PRAGMA user_version=3", "CREATE TABLE plain(a, b)", "CREATE TABLE ids(id INTEGER PRIMARY KEY AUTOINCREMENT, a UNIQUE)", "CREATE TABLE keyed(a, b, PRIMARY KEY(a, b)) WITHOUT ROWID",
		`CREATE TABLE odd(rowid, "a b", c AS (rowid + 1))`, "CREATE VIRTUAL TABLE f USING fts5(x)", "CREATE VIEW w AS SELECT * FROM plain", "CREATE TRIGGER g AFTER INSERT ON ids BEGIN DELETE FROM plain; END",
		"INSERT INTO f VALUES('hello world')", "INSERT INTO odd VALUES(1, x'00ff')", "INSERT INTO plain VALUES(1, zeroblob(100000))", "INSERT INTO plain "+n+"i, 'row ' || i FROM n", "INSERT INTO keyed "+n+"i, i FROM n",
		"INSERT INTO ids(a) "+n+"'id ' || i FROM n", "DELETE FROM plain", "INSERT INTO plain "+n+"i, 'row ' || i FROM n", "CREATE INDEX late ON plain(b)")

	rescue := func(what string, s string) (Rescued, *db.Session) {
		t.Helper()
		to := target(t, s)
		start := time.Now()
		r, err := Rescue(ctx, s, to, 4711)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		t.Logf("%s: %+v in %v", what, r, time.Since(start))
		if l, err := Check(ctx, to); err != nil || len(l) != 0 {
			t.Errorf("%s: the new file: %v, %v", what, l, err)
		}
		x := dbtest.Run(t, Open, db.Address{Kind: db.SQLite, File: to})
		for _, q := range r.Tables {
			if got := one(t, x, "SELECT count(*) FROM "+Quote(q.Name)); got != fmt.Sprint(q.Rows) {
				t.Errorf("%s: %s has %s rows, not %d", what, q.Name, got, q.Rows)
			}
		}
		return r, x
	}
	table := func(r Rescued, name string) RescuedTable {
		for _, x := range r.Tables {
			if x.Name == name {
				return x
			}
		}
		t.Errorf("%s is missing", name)
		return RescuedTable{}
	}

	r, s := rescue("undamaged", a.File)
	for name, rows := range map[string]int64{"plain": 5000, "ids": 5000, "keyed": 5000, "odd": 1} {
		if x := table(r, name); x.Rows != rows || x.Lost != 0 {
			t.Errorf("%+v", x)
		}
	}
	if len(r.Left) != 0 || one(t, s, "PRAGMA user_version") != "3" || one(t, s, "SELECT x FROM f WHERE f MATCH 'world'") != "hello world" ||
		one(t, s, "SELECT seq FROM sqlite_sequence") != "5000" || one(t, s, "SELECT count(*) FROM w") != "5000" || one(t, s, "SELECT hex(\"a b\") FROM odd") != "00FF" ||
		one(t, s, "SELECT count(*) FROM sqlite_schema WHERE name IN ('late', 'g')") != "2" || one(t, s, "SELECT b FROM plain WHERE rowid = 777") != "row 777" {
		t.Errorf("%+v", r)
	}

	// Every tenth page is gone, only the structure is left.
	b, _ := os.ReadFile(a.File)
	for p := 25; p*4096 < len(b); p += 10 {
		copy(b[p*4096:(p+1)*4096], strings.Repeat("\xee", 4096))
	}
	damaged := filepath.Join(t.TempDir(), "damaged.sqlite")
	if err := os.WriteFile(damaged, b, 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ = rescue("every tenth page", damaged)
	for _, name := range []string{"plain", "ids"} {
		if x := table(r, name); x.Rows < 3500 || x.Rows > 4990 || x.Lost != -1 && x.Lost+x.Rows != 5000 {
			t.Errorf("%+v", x)
		}
	}

	// The end is missing, as after a full disk.
	b, _ = os.ReadFile(a.File)
	if err := os.WriteFile(damaged, b[:len(b)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	rescue("half of the file", damaged)

	// The upper page of a table is gone, and with it the way to all others.
	b, _ = os.ReadFile(a.File)
	root := dbtest.Run(t, Open, a)
	var at int
	fmt.Sscan(one(t, root, "SELECT rootpage FROM sqlite_schema WHERE name = 'plain'"), &at)
	copy(b[(at-1)*4096:at*4096], strings.Repeat("\xee", 4096))
	if err := os.WriteFile(damaged, b, 0o600); err != nil {
		t.Fatal(err)
	}
	r, s = rescue("without the upper page", damaged)
	if x := table(r, "plain"); x.Rows != 0 || x.Lost != 5000 {
		t.Errorf("%+v", x)
	}
	if one(t, s, "SELECT count(DISTINCT c0) FROM lost_and_found WHERE c1 = 'row ' || c0 AND id = c0") != "5000" {
		t.Errorf("%+v", r)
	}

	// The structure itself.
	copy(b[100:4096], strings.Repeat("\xee", 3996))
	if err := os.WriteFile(damaged, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Rescue(ctx, damaged, target(t, damaged), 4711); !db.Is(err, db.FailDamaged) {
		t.Error(err)
	}
}

func TestDBS21_Header(t *testing.T) {
	a := file(t, "PRAGMA journal_mode=WAL", "CREATE TABLE t(a)")
	h, ok, err := ReadHeader(a.File)
	i, _ := os.Stat(a.File)
	if !ok || err != nil || !h.Log || h.PageSize != 4096 || h.Pages*h.PageSize != i.Size() || h.Encoding != 1 {
		t.Errorf("%+v, %v, %v", h, ok, err)
	}
	for _, size := range []int64{512, 4096, 65536} {
		b := Blank(Header{PageSize: size, Encoding: 1}, 5)
		if h, ok := ParseHeader(b); !ok || h.PageSize != size || int64(len(b)) != size || h.Pages != 1 || binary.BigEndian.Uint32(b[60:]) != 5 {
			t.Errorf("%d: %+v", size, h)
		}
	}
}

// Values of rows without a table are taken apart by NOVA itself.
func TestDBS21_T03_RescueValues(t *testing.T) {
	for _, enc := range []string{"UTF-8", "UTF-16le", "UTF-16be"} {
		a := dbtest.SQLite(t)
		os.Remove(a.File)
		d := app(t, a.File)
		for _, q := range []string{"PRAGMA encoding='" + enc + "'", "CREATE TABLE t(long, n, r, b, big)",
			"INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 120) SELECT printf('%.*c', i * 100, 'ü') || i, -i * i * i, i / 8.0, CASE i % 3 WHEN 0 THEN NULL WHEN 1 THEN x'' ELSE zeroblob(i) END, 9223372036854775807 - i FROM n"} {
			if _, err := d.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		const sum = "SELECT group_concat(quote(long) || quote(n) || quote(r) || quote(b) || quote(big)) FROM "
		want := one(t, dbtest.Run(t, Open, a), "SELECT hex(sha) FROM (SELECT ("+sum+"(SELECT * FROM t ORDER BY big DESC)) AS sha)")
		d.Close()
		b, _ := os.ReadFile(a.File)
		copy(b[4096:8192], strings.Repeat("\xee", 4096))
		if err := os.WriteFile(a.File, b, 0o600); err != nil {
			t.Fatal(err)
		}
		to := target(t, a.File)
		r, err := Rescue(context.Background(), a.File, to, 4711)
		if err != nil || len(r.Tables) != 2 || r.Tables[1].Rows != 120 {
			t.Fatalf("%s: %+v, %v", enc, r, err)
		}
		got := one(t, dbtest.Run(t, Open, db.Address{Kind: db.SQLite, File: to}), "SELECT hex(sha) FROM (SELECT ("+sum+"(SELECT c0 AS long, c1 AS n, c2 AS r, c3 AS b, c4 AS big FROM lost_and_found ORDER BY c4 DESC)) AS sha)")
		if got != want || want == "" {
			t.Errorf("%s: other values", enc)
		}
	}
}
