package judge

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
	_ "modernc.org/sqlite"
)

// TestSQLiteAgrees asks a real database: what is judged as reading leaves the
// file as it was although nothing protects it, and Count and Before find
// exactly the rows that are changed.
func TestSQLiteAgrees(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.db")
	d, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, a, b, x, name);
		CREATE TABLE u (id INTEGER PRIMARY KEY, a);
		INSERT INTO t VALUES (1,1,1,1,'a'),(2,1,2,2,'b'),(3,0,3,3,'c'),(4,0,1,1,'x');
		INSERT INTO u VALUES (1,1),(3,1),(9,1)`); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	texts := []string{
		"SELECT * FROM t; SELECT 'a\\'; SELECT [id], `a`, \"b\" FROM t",
		"SELECT 1 /* open ; DELETE FROM t",
		"EXPLAIN DELETE FROM t; EXPLAIN QUERY PLAN UPDATE t SET a=1; EXPLAIN DROP TABLE t; EXPLAIN PRAGMA user_version=3",
		"PRAGMA table_info(t); PRAGMA user_version; PRAGMA journal_mode; PRAGMA integrity_check; PRAGMA quick_check(5); PRAGMA page_size; PRAGMA auto_vacuum; PRAGMA encoding; PRAGMA secure_delete",
	}
	for p := range pragmasRead {
		texts = append(texts, "PRAGMA "+p, "PRAGMA "+p+"(t)", "PRAGMA "+p+"=1", "SELECT * FROM pragma_"+p, "SELECT * FROM pragma_"+p+"('t')")
	}
	for p := range pragmasAsk {
		texts = append(texts, "SELECT * FROM pragma_"+p)
		texts = append(texts, "PRAGMA "+p, "PRAGMA main."+p, "PRAGMA "+p+"=1", "PRAGMA "+p+"(1)")
	}
	for _, c := range common {
		texts = append(texts, c.text)
	}
	ran := 0
	for _, text := range texts {
		list, err := Split(db.SQLite, text)
		if err != nil {
			continue
		}
		for _, s := range list {
			if !s.Reads {
				continue
			}
			names, _ := Inputs(db.SQLite, s.Text)
			if len(names) > 0 {
				continue
			}
			was := read()
			rows, err := d.Query(s.Text)
			if err != nil {
				continue // no such column and the like
			}
			for rows.Next() {
			}
			rows.Close()
			ran++
			if !bytes.Equal(was, read()) {
				t.Errorf("%s is judged as reading and changed the file", s.Text)
			}
		}
	}
	if ran < 50 {
		t.Errorf("only %d statements ran", ran)
	}

	number := func(tx *sql.Tx, text string) (n int) {
		if err := tx.QueryRow(text).Scan(&n); err != nil {
			t.Errorf("%s: %v", text, err)
		}
		return n
	}
	counted := 0
	for _, c := range append(common, sample{text: "UPDATE t SET a = 5 FROM u WHERE u.id = t.id"}, sample{text: "WITH x AS (SELECT 1 AS id) DELETE FROM t WHERE id NOT IN (SELECT id FROM x)"}) {
		list, err := Split(db.SQLite, c.text)
		if err != nil || len(list) != 1 {
			continue
		}
		s := list[0]
		names, _ := Inputs(db.SQLite, s.Text)
		count, ok := s.Count()
		if !ok || len(names) > 0 {
			continue
		}
		before, _ := s.Before()
		tx, err := d.Begin()
		if err != nil {
			t.Fatal(err)
		}
		total := number(tx, "SELECT count(*) FROM t")
		var expected, kept int
		if tx.QueryRow(count).Scan(&expected) == nil {
			kept = number(tx, "SELECT count(*) FROM ("+before+")")
			if r, err := tx.Exec(s.Text); err == nil {
				n, _ := r.RowsAffected()
				if int(n) != expected || kept != expected {
					t.Errorf("%s: counted %d, kept %d, changed %d", s.Text, expected, kept, n)
				}
				// These hold for all four rows by chance of the values.
				if int(n) == total && !s.NoCondition && !strings.Contains(s.Text, "BETWEEN 1 AND 5") {
					t.Errorf("%s: all rows, and it was not announced", s.Text)
				}
				counted++
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	if counted < 20 {
		t.Errorf("only %d changes were counted", counted)
	}
}
