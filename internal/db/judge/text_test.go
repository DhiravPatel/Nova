package judge

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

func only(t *testing.T, kind, text string) Statement {
	t.Helper()
	list, err := Split(kind, text)
	if err != nil || len(list) != 1 {
		t.Fatal(text, list, err)
	}
	return list[0]
}

func TestCountAndBefore(t *testing.T) {
	for _, c := range []struct{ kind, text, count, before string }{
		{db.Postgres, "DELETE FROM t WHERE a = :a -- x", "SELECT count(*) FROM t WHERE a = :a", "SELECT * FROM t WHERE a = :a"},
		{db.Postgres, "DELETE FROM t RETURNING *", "SELECT count(*) FROM t", "SELECT * FROM t"},
		{db.Postgres, "UPDATE ONLY s.t AS x SET a = :a WHERE x.b = :b RETURNING a", "SELECT count(*) FROM ONLY s.t AS x WHERE x.b = :b", "SELECT * FROM ONLY s.t AS x WHERE x.b = :b"},
		{db.Postgres, "DELETE FROM a USING b WHERE a.id = b.id", "SELECT count(*) FROM a WHERE EXISTS (SELECT 1 FROM b WHERE a.id = b.id)", "SELECT * FROM a WHERE EXISTS (SELECT 1 FROM b WHERE a.id = b.id)"},
		{db.SQLite, "UPDATE a SET v = b.v FROM b WHERE a.id = b.id", "SELECT count(*) FROM a WHERE EXISTS (SELECT 1 FROM b WHERE a.id = b.id)", "SELECT * FROM a WHERE EXISTS (SELECT 1 FROM b WHERE a.id = b.id)"},
		{db.SQLite, "WITH x AS (SELECT 1 AS id) DELETE FROM t WHERE id IN (SELECT id FROM x)", "WITH x AS (SELECT 1 AS id) SELECT count(*) FROM t WHERE id IN (SELECT id FROM x)", "WITH x AS (SELECT 1 AS id) SELECT * FROM t WHERE id IN (SELECT id FROM x)"},
		{db.MySQL, "DELETE FROM t WHERE a = 1 OR b = 2 ORDER BY id LIMIT 5", "SELECT count(*) FROM (SELECT 1 FROM t WHERE a = 1 OR b = 2 ORDER BY id LIMIT 5) AS nova_rows", "SELECT * FROM t WHERE a = 1 OR b = 2 ORDER BY id LIMIT 5"},
		{db.MySQL, "UPDATE t SET a = 1 LIMIT 5", "SELECT count(*) FROM (SELECT 1 FROM t LIMIT 5) AS nova_rows", "SELECT * FROM t LIMIT 5"},
		{db.MySQL, "DELETE a FROM a JOIN b ON a.id = b.id WHERE b.x = 1", "", ""},
		{db.MySQL, "UPDATE a JOIN b ON a.id = b.id SET a.x = 1 WHERE b.x = 1", "", ""},
		{db.MySQL, "DELETE FROM t WHERE id = ?", "", ""},
		{db.MySQL, "DELETE FROM t /*! WHERE id = 1 */", "", ""},
		{db.Postgres, "DELETE FROM t WHERE id = $1", "", ""},
		{db.Postgres, "WITH x AS (DELETE FROM a WHERE id=1 RETURNING *) DELETE FROM b WHERE id IN (SELECT id FROM x)", "", ""},
		{db.Postgres, "DELETE FROM t WHERE CURRENT OF c", "", ""},
		{db.Postgres, "DELETE FROM t WHERE id = 1 AND pg_terminate_backend(5)", "", ""},
		{db.Postgres, "EXPLAIN ANALYZE DELETE FROM t WHERE id = 1", "", ""},
		{db.Postgres, "INSERT INTO t VALUES (1)", "", ""},
		{db.Postgres, "SELECT 1", "", ""},
	} {
		s := only(t, c.kind, c.text)
		count, ok := s.Count()
		if count != c.count || ok != (c.count != "") {
			t.Errorf("%s\n got  %s\n want %s", c.text, count, c.count)
		}
		before, ok := s.Before()
		if before != c.before || ok != (c.before != "") {
			t.Errorf("%s\n got  %s\n want %s", c.text, before, c.before)
		}
	}
}

func TestLimit(t *testing.T) {
	for _, c := range []struct {
		kind, text string
		added      bool
	}{
		{db.Postgres, "SELECT * FROM t -- x", true},
		{db.Postgres, "SELECT * FROM t OFFSET 5", true},
		{db.Postgres, "SELECT * FROM (SELECT 1 LIMIT 5) x", true},
		{db.Postgres, "WITH x AS (SELECT 1 LIMIT 1) SELECT * FROM x", true},
		{db.Postgres, "SELECT 'limit'", true},
		{db.Postgres, "TABLE t", true},
		{db.Postgres, "SELECT 1 LIMIT 5", false},
		{db.Postgres, "SELECT 1 FETCH FIRST ROW ONLY", false},
		{db.Postgres, "SELECT 1 FOR UPDATE", false},
		{db.Postgres, "EXPLAIN SELECT 1", false},
		{db.Postgres, "SHOW x", false},
		{db.Postgres, "DELETE FROM t", false},
		{db.MySQL, "(SELECT 1) UNION (SELECT 2 LIMIT 1)", true},
		{db.MySQL, "SELECT 1 /*! , 2 */", false},
		{db.SQLite, "SELECT 1 UNION VALUES (2)", false},
		{db.SQLite, "PRAGMA table_info(t)", false},
	} {
		s := only(t, c.kind, c.text)
		got, ok := s.Limit(10)
		want := s.Text
		if c.added {
			want += "\nLIMIT 10"
		}
		if ok != c.added || got != want {
			t.Errorf("%s: %q", c.text, got)
		}
	}
	if _, ok := only(t, db.SQLite, "SELECT 1").Limit(0); ok {
		t.Error("limit 0")
	}
}

func TestInputsAndBind(t *testing.T) {
	v := map[string]db.Cell{"a": db.String("1"), "b": db.String("'; DROP TABLE t; --"), "c": db.Null()}
	for _, c := range []struct {
		kind, text, names, want string
		args                    []db.Cell
	}{
		{db.Postgres, "SELECT :a, :b, :a", "a b", "SELECT $1, $2, $1", []db.Cell{v["a"], v["b"]}},
		{db.MySQL, "SELECT :a, :b, :a", "a b", "SELECT ?, ?, ?", []db.Cell{v["a"], v["b"], v["a"]}},
		{db.SQLite, "SELECT :a /* :b */", "a", "SELECT ? /* :b */", []db.Cell{v["a"]}},
		{db.Postgres, "SELECT ':a', \":b\", $$:c$$, x::text, y[1:n], z[:m], q[:b], f(k := :a), :c::int -- :b", "a c",
			"SELECT ':a', \":b\", $$:c$$, x::text, y[1:n], z[:m], q[:b], f(k := $1), $2::int -- :b", []db.Cell{v["a"], v["c"]}},
		{db.Postgres, "SELECT ARRAY[:a, :b], x[(:c)]", "a b c", "SELECT ARRAY[$1, $2], x[($3)]", []db.Cell{v["a"], v["b"], v["c"]}},
		{db.Postgres, "SELECT a ? 'x', a->>:b", "b", "SELECT a ? 'x', a->>$1", []db.Cell{v["b"]}},
		{db.MySQL, "SET @x := :a", "a", "SET @x := ?", []db.Cell{v["a"]}},
		{db.MySQL, "lbl:begin", "", "lbl:begin", nil},
		{db.Postgres, "PREPARE x AS SELECT $1", "", "PREPARE x AS SELECT $1", nil},
	} {
		names, err := Inputs(c.kind, c.text)
		if err != nil || strings.Join(names, " ") != c.names {
			t.Errorf("%s: %v %v", c.text, names, err)
		}
		got, args, err := Bind(c.kind, c.text, v)
		if err != nil || got != c.want || !reflect.DeepEqual(args, c.args) {
			t.Errorf("%s: %q %v %v", c.text, got, args, err)
		}
	}
	for _, c := range [][2]string{
		{db.Postgres, "SELECT $1"}, {db.Postgres, "SELECT $1, :a"}, {db.MySQL, "SELECT ?"}, {db.SQLite, "SELECT @a, :a"},
		{db.SQLite, "SELECT ?1"}, {db.Postgres, "SELECT :missing"}, {db.Postgres, "SELECT ':a"},
	} {
		if text, _, err := Bind(c[0], c[1], v); err == nil {
			t.Errorf("%s: %q", c[1], text)
		}
	}
}

func TestCover(t *testing.T) {
	for _, c := range []struct{ kind, text, want string }{
		{db.Postgres, "SELECT * FROM t WHERE a = 'x' AND b > 1.5e3 AND \"c\" = $$y$$ -- secret", `SELECT * FROM t WHERE a = … AND b > … AND "c" = …`},
		{db.Postgres, "ALTER ROLE x PASSWORD E'se\\'cret'", "ALTER ROLE x PASSWORD …"},
		{db.Postgres, "SELECT a/* secret */b, $1, :n", "SELECT a b, $1, :n"},
		{db.Postgres, "SELECT 'open secret", "…"},
		{db.MySQL, "SET PASSWORD FOR 'u'@'h' = \"secret\"", "SET PASSWORD FOR …@… = …"},
		{db.MySQL, "SELECT x'ff', 0xff, `a` /*!50000 , 'secret' */", "SELECT x…, …, `a` /*!50000 , … */"},
		{db.SQLite, `SELECT t."a" FROM "t" WHERE t."b" = "secret"`, `SELECT t."a" FROM "t" WHERE t."b" = …`},
		{db.SQLite, `SELECT "t"."a"`, `SELECT "t"."a"`},
		{"oracle", "SELECT 1", "…"},
	} {
		if got := Cover(c.kind, c.text); got != c.want {
			t.Errorf("%s\n got  %s\n want %s", c.text, got, c.want)
		}
	}
}

func TestNear(t *testing.T) {
	known := []string{"id", "email", "created_at", "Name"}
	for name, want := range map[string]string{"emial": "email", "emal": "email", "create_at": "created_at", "nmae": "Name", "xyz": "", "i": "", "email": "", "": ""} {
		if got, ok := Near(name, known); got != want || ok != (want != "") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// hostile are texts of about a megabyte that would be slow if anything was
// looked at again and again.
func hostile() map[string]string {
	const mb = 1 << 20
	fill := func(head, s, tail string) string { return head + strings.Repeat(s, mb/len(s)) + tail }
	return map[string]string{
		"plain":      fill("SELECT 1", ", a.b + 'text' ", "FROM t"),
		"statements": fill("", "UPDATE t SET a = 1 WHERE id = 1 AND b = 'abc' AND c IN (SELECT id FROM u);  \n", ""),
		"values":     fill("INSERT INTO t VALUES (0)", ",(1,'a')", ""),
		"open":       fill("", "(", ""),
		"brackets":   fill("DELETE FROM t WHERE 1", " AND ((id=1) OR (2))", ""),
		"deep":       "DELETE FROM t WHERE " + strings.Repeat("(1=1 AND (", 200) + fill("id", "+id", "") + strings.Repeat("))", 200),
		"or":         fill("DELETE FROM t WHERE a=1", " OR a=1", ""),
		"not":        fill("DELETE FROM t WHERE", " NOT", " a"),
		"equal":      "DELETE FROM t WHERE " + strings.Repeat("(", 400) + fill("a", "=a", "") + strings.Repeat(")", 400),
		"exists":     "DELETE FROM t WHERE " + strings.Repeat("EXISTS (SELECT 1 WHERE ", 400) + fill("1", "+1", "") + strings.Repeat(")", 400),
		"nested":     strings.Repeat("WITH x AS (DELETE FROM t WHERE a IN ", 400) + fill("", "a ", "") + strings.Repeat(")", 400),
		"semicolons": fill("", ";", ""),
		"comments":   fill("", "/**/", ""),
		"open/*":     fill("", "/*", ""),
		"open/*!":    fill("", "/*!", ""),
		"dollars":    fill("", "$a$ $b$", ""),
		"quotes":     fill("", "'", ""),
		"escapes":    fill("SELECT E'", `\'`, ""),
		"texts":      fill("SELECT ", "E'a'\n--\n", ""),
		"minus":      fill("SELECT 1", "-", ""),
		"with":       fill("WITH a AS (SELECT 1)", ", a AS (SELECT 1)", " SELECT 1"),
		"as":         fill("DELETE FROM t WHERE a", " as a", ""),
		"create":     fill("CREATE TABLE t (a int", ", b int", ")"),
		"alter":      fill("ALTER TABLE t DROP CONSTRAINT a", ", DROP CONSTRAINT b", ""),
		"set":        fill("SET a = 1", ", b = 2", ""),
		"froms":      fill("UPDATE t SET a = b", " IS DISTINCT FROM b", " WHERE a = 1"),
		"tables":     fill("DELETE t FROM t", ", t", " WHERE t.a = 1"),
	}
}

// TestSpeed has room for a computer that is busy with other things; the
// target of 50 ms is read from BenchmarkSplit. Anything that looks twice at a
// text for each of its tokens would take minutes.
func TestSpeed(t *testing.T) {
	const limit = 2 * time.Second
	for name, text := range hostile() {
		for _, kind := range []string{db.Postgres, db.MySQL, db.SQLite} {
			best := time.Hour
			for i := 0; i < 5 && best > limit; i++ {
				at := time.Now()
				list, _ := Split(kind, text)
				if len(list) == 1 {
					list[0].Count()
					list[0].Limit(5)
				}
				Cover(kind, text)
				best = min(best, time.Since(at))
			}
			if best > limit {
				t.Errorf("%s %s: %v", kind, name, best)
			}
		}
	}
}

func BenchmarkSplit(b *testing.B) {
	for name, text := range hostile() {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			for b.Loop() {
				_, _ = Split(db.Postgres, text)
			}
		})
	}
}
