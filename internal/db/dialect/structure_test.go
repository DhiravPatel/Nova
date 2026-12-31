package dialect

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

func (p place) structure() Structure {
	p.t.Helper()
	s := must[Structure](p.t)(p.d.Structure(context.Background(), p.s, false))
	if b, _ := json.Marshal(s); strings.Contains(string(b), "null") {
		p.t.Fatalf("null in %.300s", b)
	}
	if p.d.my() { // every database of the server is there, also those of other tests
		s.Objects = slices.DeleteFunc(s.Objects, func(o Object) bool { return o.Schema != p.a.Database })
	}
	return s
}

func (s Structure) object(name string) *Object {
	for i := range s.Objects {
		if s.Objects[i].Name.Name == name {
			return &s.Objects[i]
		}
	}
	return nil
}

// Names as people should not choose them, everywhere a name can stand.
func TestDBS06_HostileNames(t *testing.T) {
	everywhere(t, func(p place) {
		t, d, ctx := p.t, p.d, context.Background()
		schema, id := p.a.Database, "INT"
		if d.pg() {
			schema = `my "own".schema`
			p.run("CREATE SCHEMA " + d.q(schema))
		} else if d.lite() {
			schema, id = "", "INTEGER"
		}
		names := []string{`a"b`, "a`b", `drop table`, `a.b`, `x; DROP TABLE y --`, `it's`, `back\slash`, `100%_`, `?`, `$1`, ` lead`, "żółć"}
		if !d.my() { // MySQL has no names beyond three bytes
			names = append(names, "🦊 fox")
		}
		var columns []Column
		row := map[string]db.Cell{}
		for _, n := range names {
			columns = append(columns, Column{Name: n, Type: "varchar(40)", Class: db.Text, Nullable: true})
			row[n] = str("of " + n)
		}
		columns = append([]Column{{Name: `the "key"`, Type: id, Class: db.Number, Key: 1}}, columns...)
		row[`the "key"`] = str("1")
		for _, n := range names {
			at := Name{schema, n}
			p.perform(nil, at, Edit{Do: "create-table", Columns: columns})
			x := must[Table](t)(d.Table(ctx, p.s, at))
			if len(x.Columns) != len(columns) {
				t.Fatalf("%q: %+v", n, x.Columns)
			}
			a, err := d.Apply(ctx, p.s, x, Change{Kind: "insert", New: row})
			if err != nil || a.New[n].Text != "of "+n {
				t.Fatalf("%q: %+v %v", n, a, err)
			}
			key := map[string]db.Cell{`the "key"`: str("1")}
			if a, err = d.Apply(ctx, p.s, x, Change{Kind: "update", Key: key, Old: map[string]db.Cell{n: str("of " + n)}, New: map[string]db.Cell{n: str("new")}}); err != nil || a.Conflict {
				t.Fatalf("%q: %+v %v", n, a, err)
			}
			q := Page{Rows: 10, Sort: []Sort{{Column: n}}, Filters: []Filter{{Column: n, Op: "is", Value: str("new")}}}
			if r := must[Rows](t)(d.ReadPage(ctx, p.s, x, q)); len(r.Rows) != 1 {
				t.Errorf("%q: %d rows", n, len(r.Rows))
			}
			p.perform(&x, Name{}, Edit{Do: "add-index", Name: n + " index", On: []string{n}}, Edit{Do: "rename-column", Name: n, To: n + "2"}, Edit{Do: "drop-column", Name: n + "2"})
		}
		s := p.structure()
		words := must[map[Name][]string](t)(d.Words(ctx, p.s))
		for _, n := range names {
			if s.object(n) == nil || len(words[Name{schema, n}]) != len(names) {
				t.Errorf("%q is missing: %v", n, words[Name{schema, n}])
			}
			x := must[Table](t)(d.Table(ctx, p.s, Name{schema, n}))
			p.perform(&x, Name{}, Edit{Do: "drop-table"})
		}
		if s := p.structure(); len(s.Objects) != 0 {
			t.Errorf("%+v", s.Objects)
		}
		for _, n := range []string{"", "a\x00b", strings.Repeat("x", 200)} {
			if _, err := d.Table(ctx, p.s, Name{schema, n}); code(err) != "INVALID" && code(err) != "DBS-NO-TABLE" {
				t.Errorf("%q: %v", n, err)
			}
		}
	})
}

func TestDBS03_Structure(t *testing.T) {
	everywhere(t, func(p place) {
		t, d, ctx := p.t, p.d, context.Background()
		p.run("CREATE TABLE person (id INTEGER PRIMARY KEY, name VARCHAR(20) NOT NULL)")
		p.run("CREATE TABLE cat (id INTEGER PRIMARY KEY, person INTEGER, CONSTRAINT cat_of FOREIGN KEY (person) REFERENCES person (id) ON DELETE CASCADE)")
		p.run("CREATE VIEW names AS SELECT name FROM person")
		p.run("CREATE VIEW more AS SELECT * FROM names")
		s := p.structure()
		for n, k := range map[string]string{"person": "table", "cat": "table", "names": "view"} {
			if o := s.object(n); o == nil || o.Kind != k || o.System {
				t.Errorf("%s: %+v", n, o)
			}
		}
		person, cat, names := p.table("person"), p.table("cat"), p.table("names")
		if len(person.To) != 1 || len(person.From) != 0 || person.To[0].Table.Name != "cat" || !slices.Equal(person.To[0].Columns, []string{"person"}) || person.To[0].OnDelete != "cascade" {
			t.Errorf("%+v %+v", person.To, person.From)
		}
		if len(cat.From) != 1 || cat.From[0].Name != map[bool]string{false: "cat_of", true: "person_fkey"}[d.lite()] || cat.From[0].Target.Name != "person" || !slices.Equal(cat.From[0].TargetColumns, []string{"id"}) || cat.From[0].Slow == d.my() {
			t.Errorf("%+v", cat.From) // MySQL makes the index itself
		}
		if !slices.ContainsFunc(person.Users, func(n Name) bool { return n.Name == "names" }) || !slices.ContainsFunc(names.Users, func(n Name) bool { return n.Name == "more" }) {
			t.Errorf("%+v %+v", person.Users, names.Users)
		}
		if names.Kind != "view" || len(names.Columns) != 1 || len(names.Unique) != 0 || !strings.Contains(strings.ToLower(names.Text), "select") {
			t.Errorf("%+v", names)
		}
		if !slices.Equal(person.Unique, []string{"id"}) || person.Columns[1].Nullable || person.Columns[1].Length != 20 && !d.lite() {
			t.Errorf("%+v", person)
		}
		if b, _ := json.Marshal([]Table{person, cat, names}); strings.Contains(string(b), "null,") || strings.Contains(string(b), "null}") {
			t.Errorf("null in %s", b)
		}

		// The mark tells whether the structure has to be read again.
		mark := func() string { return must[string](t)(d.Mark(ctx, p.s)) }
		a := mark()
		p.run("INSERT INTO person VALUES (1, 'x')")
		if a == "" || !d.my() && (a != mark() || a != s.Mark) { // other tests change the server of MySQL
			t.Error("the mark changes with the content")
		}
		for _, sql := range []string{"ALTER TABLE person ADD COLUMN age INTEGER", "CREATE INDEX by_name ON person (name)", "CREATE TABLE dog (id INTEGER)", "DROP TABLE dog", "DROP VIEW more"} {
			if d.maria() {
				time.Sleep(1100 * time.Millisecond) // it tells whole seconds
				a = mark()
			}
			p.run(sql)
			if b := mark(); a == b {
				t.Errorf("the mark stays after %q", sql)
			} else {
				a = b
			}
		}
		if x := p.table("person"); x.Mark == person.Mark {
			t.Error("the mark of the table stays")
		}
		n := person.Name
		n.Name = "nobody"
		if _, err := d.Table(ctx, p.s, n); code(err) != "DBS-NO-TABLE" {
			t.Error(err)
		}
		if x := must[Structure](t)(d.Structure(ctx, p.s, true)); !d.lite() && !slices.ContainsFunc(x.Objects, func(o Object) bool { return o.System }) {
			t.Error("no objects of the system")
		}
		if x := must[string](t)(d.Standing(ctx, p.s)); x != "admin" && !d.lite() {
			t.Error(x)
		}
	})
}

func TestDBS03_Partitions(t *testing.T) {
	servers(t, func(p place) {
		if p.d.my() {
			p.run("CREATE TABLE log (id INT, day INT) PARTITION BY RANGE (day) (PARTITION a VALUES LESS THAN (10), PARTITION b VALUES LESS THAN (20))")
			if s := p.structure(); len(s.Objects) != 1 || s.Objects[0].Name.Name != "log" {
				t.Errorf("%+v", s.Objects)
			}
			return
		}
		p.run("CREATE TABLE log (id int, day int) PARTITION BY RANGE (day)")
		p.run("CREATE TABLE log_a PARTITION OF log FOR VALUES FROM (0) TO (10) PARTITION BY RANGE (id)")
		p.run("CREATE TABLE log_a1 PARTITION OF log_a FOR VALUES FROM (0) TO (1000)")
		p.run("CREATE TABLE log_b PARTITION OF log FOR VALUES FROM (10) TO (20)")
		p.run("INSERT INTO log SELECT i, i % 20 FROM generate_series(1, 200) i")
		p.run("ANALYZE log")
		s := p.structure()
		l, a, b := s.object("log"), s.object("log_a1"), s.object("log_b")
		if l.Kind != "partitioned" || l.Part || !a.Part || !b.Part || l.Rows != 200 || l.Bytes != a.Bytes+b.Bytes || l.Bytes <= 0 {
			t.Errorf("%+v %+v %+v", l, a, b)
		}
		p.run("CREATE TYPE mood AS ENUM ('good', 'so, so')")
		p.run("CREATE FUNCTION f(a int, b text) RETURNS int LANGUAGE sql AS 'SELECT 1'")
		p.run("CREATE FUNCTION f(a int) RETURNS int LANGUAGE sql AS 'SELECT 1'")
		p.run("CREATE MATERIALIZED VIEW mv AS SELECT * FROM log")
		p.run("CREATE SEQUENCE sq")
		s = p.structure()
		n := 0
		for _, o := range s.Objects {
			if o.Name.Name == "f" && strings.HasPrefix(o.Signature, "a integer") {
				n++
			}
		}
		if n != 2 || s.object("mood").Kind != "type" || s.object("mv").Kind != "materialized" || s.object("sq").Kind != "sequence" {
			t.Errorf("%+v", s.Objects)
		}
	})
}

func TestDBS03_TenThousandTables(t *testing.T) {
	if testing.Short() {
		t.Skip("takes long")
	}
	// Not beside the other tests: so many new files hold them up.
	each(t, func(p place) {
		t, d, ctx := p.t, p.d, context.Background()
		count := 10_000
		switch {
		case d.pg():
			// One step would hold a lock for each table, which are too many. Most
			// are partitioned, because those have no file and are made quickly.
			for i := 0; i < count; i += 1000 {
				p.run("DO $$ BEGIN FOR i IN " + strconv.Itoa(i) + ".." + strconv.Itoa(i+999) + " LOOP EXECUTE 'CREATE TABLE t' || i || ' (id int' || CASE WHEN i % 8 = 0 THEN ' PRIMARY KEY' ELSE '' END || ')' || CASE WHEN i % 8 > 0 THEN ' PARTITION BY RANGE (id)' ELSE '' END; END LOOP; END $$")
			}
		case d.my():
			count = 200 // each table is a file with much around it here
			fallthrough
		default:
			count = min(count, 1500)
			p.begin()
			for i := range count {
				p.run("CREATE TABLE t" + strconv.Itoa(i) + " (id INTEGER PRIMARY KEY, name TEXT, at TIMESTAMP)")
			}
			if err := p.s.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		best := time.Hour
		for i := range 3 {
			if i == 1 && d.pg() { // as if all of them had been counted
				p.run("UPDATE pg_class SET relpages = 2, reltuples = 30 WHERE relname ~ '^t[0-9]'")
			}
			begin := time.Now()
			s := p.structure()
			whole := time.Since(begin)
			if n := len(s.Objects); n != count || s.object("t199") == nil {
				t.Fatalf("%d objects", n)
			}
			begin = time.Now()
			mark := must[string](t)(d.Mark(ctx, p.s))
			quick := time.Since(begin)
			begin = time.Now()
			words := must[map[Name][]string](t)(d.Words(ctx, p.s))
			t.Logf("structure %v, mark %v, words %v", whole, quick, time.Since(begin))
			if d.my() {
				for n := range words {
					if n.Schema != p.a.Database {
						delete(words, n)
					}
				}
			}
			if !d.my() && mark != s.Mark || len(words) != count {
				t.Errorf("%s, %s, %d tables with words", mark, s.Mark, len(words))
			}
			if i > 0 && d.pg() {
				// 1250 have a file, 1000 of them are measured: an empty table and one
				// page of its index. For the others the catalogue counts, 2 and 2 pages.
				sizes := map[[2]int64]int{}
				for _, o := range s.Objects {
					if o.Kind == "table" && o.Rows == 30 {
						sizes[[2]int64{o.Bytes / 8192, o.IndexBytes / 8192}]++
					}
				}
				if sizes[[2]int64{1, 1}] != 1000 || sizes[[2]int64{4, 2}] != 250 {
					t.Errorf("pages: %v", sizes)
				}
			}
			if i > 0 {
				best = min(best, whole)
			}
		}
		limit := time.Second
		if d.pg() {
			// A computer with much else to do is slow. This sum takes a quarter of a
			// second on one that has time, and tells how much slower it is now.
			begin := time.Now()
			p.run("SELECT sum(i) FROM generate_series(1, 3000000) i")
			limit = max(limit, 4*time.Since(begin))
		}
		if best > limit { // the best, as other tests run beside this one
			t.Errorf("the structure takes %v, not %v", best, limit)
		}
		begin := time.Now()
		p.table("t199")
		t.Logf("one table %v", time.Since(begin))
	})
}

// An extension brings dozens of functions that nobody made here.
func TestDBS03_Extensions(t *testing.T) {
	everywhere(t, func(p place) {
		if p.d.my() || p.d.lite() {
			p.t.Skip("only PostgreSQL has them")
		}
		p.run("CREATE EXTENSION citext")
		p.run("CREATE FUNCTION mine() RETURNS int LANGUAGE sql AS 'SELECT 1'")
		p.run("CREATE TYPE mood AS ENUM ('good', 'bad')")
		s := p.structure()
		if len(s.Objects) != 2 || s.object("mine") == nil || s.object("mood") == nil {
			p.t.Errorf("%+v", s.Objects)
		}
		if o := must[Structure](p.t)(p.d.Structure(context.Background(), p.s, true)).object("citext_eq"); o == nil || !o.System {
			p.t.Errorf("%+v", o)
		}
	})
}
