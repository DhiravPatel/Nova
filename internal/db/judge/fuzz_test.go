package judge

import (
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
)

var kinds = []string{db.Postgres, db.MySQL, db.MariaDB, db.SQLite}

func seeds(f *testing.F) {
	for i := range kinds {
		for _, c := range common {
			f.Add(i, c.text)
		}
		for _, text := range []string{
			"SELECT $a$ $b$ $a$, E'a'\n'\\''", "/*!50000 SELECT 1 */", "/*M! DELETE FROM t */", "SELECT a[1:n], :x::int, ARRAY[:y]",
			"DELETE a, b.* FROM a JOIN b ON a.id=b.id WHERE NOT (a.x BETWEEN 1 AND 2) ORDER BY 1 LIMIT 2",
			"MERGE INTO t USING u ON t.id=u.id WHEN MATCHED THEN DELETE", "SET NAMES", "SET STATEMENT x=1 FOR DELETE FROM t",
			"CREATE TRIGGER x AFTER INSERT ON t BEGIN DELETE FROM u; END", "PRAGMA x", "COPY t FROM", "EXPLAIN (", "ALTER TABLE t DROP", "LOCK TABLES",
			"WITH x", "UPDATE", "GRANT", "[", "\"", "`a", "$", "$1", "@@a.b", "0x", "1e", ".5", "U&\"x\"", "a.", "ROLLBACK TO", "TRUNCATE",
		} {
			f.Add(i, text)
		}
	}
}

func FuzzSplit(f *testing.F) {
	seeds(f)
	f.Fuzz(func(t *testing.T, k int, text string) {
		kind := kinds[uint(k)%4]
		list, err := Split(kind, text)
		if err != nil {
			return
		}
		at := 0
		for _, s := range list {
			if s.Start < at || s.End <= s.Start || s.End > len(text) || text[s.Start:s.End] != s.Text || s.Line != 1+strings.Count(text[:s.Start], "\n") {
				t.Fatalf("places: %+v", s)
			}
			at = s.End
			if s.Reads && (s.Changes != "" || s.Unreadable || s.Forbidden != "" || s.NoCondition || s.Targets != nil) || !s.Reads && s.Changes == "" || s.Unreadable && s.Reversible {
				t.Fatalf("contradiction: %s", tell(s))
			}
			// Alone it is the same statement.
			if again, err := Split(kind, s.Text); err != nil || len(again) != 1 || tell(again[0]) != tell(s) {
				t.Fatalf("alone: %q %v: %s, %v", s.Text, err, tell(s), judged(kind, s.Text))
			}
			for _, fn := range []func() (string, bool){s.Count, s.Before, func() (string, bool) { return s.Limit(5) }} {
				if sql, ok := fn(); ok {
					if q, err := Split(kind, sql); err != nil || len(q) != 1 || !q[0].Reads {
						t.Fatalf("%q is no question", sql)
					}
				}
			}
		}
	})
}

// FuzzBind proves that what was judged is what is executed.
func FuzzBind(f *testing.F) {
	seeds(f)
	f.Fuzz(func(t *testing.T, k int, text string) {
		kind := kinds[uint(k)%4]
		names, err := Inputs(kind, text)
		values := map[string]db.Cell{}
		for _, n := range names {
			values[n] = db.String("'; secret")
		}
		bound, args, err2 := Bind(kind, text, values)
		if err2 != nil {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if (len(args) > 0) != (len(names) > 0) || !strings.Contains(text, "secret") && strings.Contains(bound, "secret") {
			t.Fatalf("%q %v", bound, args)
		}
		a, errA := Split(kind, text)
		b, errB := Split(kind, bound)
		if (errA == nil) != (errB == nil) || len(a) != len(b) {
			t.Fatalf("%q %v, %q %v", text, errA, bound, errB)
		}
		for i := range a {
			if tell(a[i]) != tell(b[i]) {
				t.Fatalf("%q: %s, %s", text, tell(a[i]), tell(b[i]))
			}
		}
	})
}

func FuzzCover(f *testing.F) {
	seeds(f)
	f.Fuzz(func(t *testing.T, k int, text string) {
		kind := kinds[uint(k)%4]
		out := Cover(kind, text)
		if err := each(kind, text, func(token) error { return nil }); err != nil && out != "…" {
			t.Fatalf("%q", out)
		}
		_ = each(kind, out, func(tk token) error {
			if tk.class == tText || tk.class == tNumber || tk.class == tDouble {
				t.Fatalf("%q shows a value of %q", out, text)
			}
			return nil
		})
	})
}

func FuzzNear(f *testing.F) {
	f.Add("emial", "email")
	f.Add("", "\xff")
	f.Fuzz(func(t *testing.T, a, b string) { Near(a, []string{b, a}) })
}
