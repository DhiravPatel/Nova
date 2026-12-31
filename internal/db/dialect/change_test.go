package dialect

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func cells(kv ...any) map[string]db.Cell {
	m := map[string]db.Cell{}
	for i := 0; i < len(kv); i += 2 {
		switch v := kv[i+1].(type) {
		case nil:
			m[kv[i].(string)] = db.Null()
		case []byte:
			m[kv[i].(string)] = db.Bytes(v)
		default:
			m[kv[i].(string)] = str(fmt.Sprint(v))
		}
	}
	return m
}

func (p place) apply(t Table, c Change) Applied {
	p.t.Helper()
	a, err := p.d.Apply(context.Background(), p.s, t, c)
	if err != nil {
		s, _ := p.d.Change(t, c)
		p.t.Fatalf("%v\n%s", err, s.Shown)
	}
	return a
}

// copyOf reads a row as Core does before a change.
func (p place) copyOf(t Table, c Change) map[string]db.Cell {
	p.t.Helper()
	l, err := p.d.Copy(t, []Change{c})
	if err != nil || len(l) != 1 {
		p.t.Fatal(l, err)
	}
	r, err := p.s.All(context.Background(), db.Query{SQL: l[0].SQL, Args: l[0].Args, Whole: true, TimeoutMs: 5000})
	if err != nil || len(r.Rows) != 1 {
		p.t.Fatal(len(r.Rows), err, l[0].Shown)
	}
	return record(t, r.Rows[0])
}

func TestDBS06_ReverseRestoresExactly(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		columns := map[string][3]any{ // type, before, after
			"s": {"varchar(50)", "Ab ", "ab "}, "s2": {"varchar(50)", nil, ""}, "s3": {"varchar(50)", "", nil},
			"n": {"numeric(40,12)", "12345678901234567890.123456789012", "12345678901234567890.123456789013"}, "i": {"bigint", "9007199254740993", "9007199254740992"},
			"f": {"real", "0.1", "0.2"}, "d": {"double precision", "0.1", "0.30000000000000004"},
			"b": {"bytea", []byte{0, 255, '\'', '\\', 128}, []byte{}}, "j": {"json", `{"a":1,  "a":2}`, `[]`}, "jb": {"jsonb", `{"a": 1}`, nil},
			"x": {"xml", "<a>1</a>", "<b/>"}, "p": {"point", "(1,2)", "(1,3)"}, "l": {"integer[]", "{1,NULL,3}", "{}"}, "t": {"timestamptz", "2024-01-01 10:00:00.123456+00", nil},
			"iv": {"interval", "1 day", "24:00:00"}, "ip": {"inet", "10.0.0.1", "10.0.0.0/8"}, "bo": {"boolean", "t", "f"}, "bi": {"bit(4)", "1010", "0000"}, "c": {"char(5)", "ab   ", "cd   "}, "u": {"uuid", "00000000-0000-0000-0000-000000000001", nil},
			"box": {"box", "(2,2),(0,0)", "(4,1),(0,0)"}, "m": {"money", "$1.00", "$2.00"}, "ts": {"tsvector", "'a':1", "'b'"}, "ti": {"time", "10:00:00", "24:00:00"}, "da": {"date", "infinity", "0044-03-15 BC"},
		}
		if p.d.my() {
			columns = map[string][3]any{
				"s": {"varchar(50)", "Ab ", "ab "}, "s2": {"varchar(50)", nil, ""}, "s3": {"varchar(50)", "", nil}, "l1": {"varchar(20) character set latin1", "é", "e"},
				"n": {"decimal(40,12)", "12345678901234567890.123456789012", "12345678901234567890.123456789013"}, "i": {"bigint unsigned", "18446744073709551615", "18446744073709551614"},
				"f": {"float", "0.1", "16777217"}, "d": {"double", "0.1", "0.30000000000000004"}, "b": {"blob", []byte{0, 255, '\'', '\\', 128}, []byte{}}, "vb": {"varbinary(9)", []byte("a "), []byte("a")},
				"j": {"json", `{"a": 1}`, `[]`}, "t": {"datetime(6)", "2024-01-01 10:00:00.123456", nil}, "ts": {"timestamp(3)", "2024-01-01 10:00:00.123", nil}, "ti": {"time", "-838:59:59", "10:00:00"}, "da": {"date", "2024-02-29", nil}, "y": {"year", "2024", "1999"},
				"e": {"enum('a','B')", "a", "B"}, "se": {"set('x','y')", "x,y", ""}, "bi": {"bit(12)", []byte{0x0a, 0x01}, []byte{0, 0}}, "g": {"point", nil, nil}, "c": {"char(5)", "ab", "cd"},
				"up": {"timestamp default current_timestamp on update current_timestamp", "2020-01-01 00:00:00", nil},
			}
		}
		if p.d.lite() {
			columns = map[string][3]any{"s": {"TEXT COLLATE NOCASE", "Ab ", "ab "}, "s2": {"TEXT", nil, ""}, "s3": {"TEXT", "", nil}, "i": {"INTEGER", "9007199254740993", "abc"}, "f": {"REAL", "0.1", "0.30000000000000004"},
				"n": {"NUMERIC", "12.5", "7"}, "b": {"BLOB", []byte{0, 255, '\''}, []byte{}}, "a": {"", "text", nil}, "t": {"DATETIME", "2024-01-01 10:00:00", nil}}
		}
		names := slices.Sorted(maps.Keys(columns))
		sql := "CREATE TABLE r (id integer PRIMARY KEY, gen " + map[bool]string{true: "integer", false: "bigint"}[p.d.lite()] + " GENERATED ALWAYS AS (id + 1) STORED"
		before, after := cells("id", 1), map[string]db.Cell{}
		for _, n := range names {
			c := columns[n]
			sql += ", " + n + " " + c[0].(string)
			if p.d.my() && !strings.Contains(c[0].(string), "default") {
				sql += " NULL"
			}
			maps.Copy(before, cells(n, c[1]))
			if n != "up" {
				maps.Copy(after, cells(n, c[2]))
			}
		}
		p.run(sql + ")")
		table := p.table("r")
		if l := p.d.Check(table, []Change{{Kind: "insert", New: before}, {Kind: "update", Key: cells("id", 1), New: after}}); len(l) > 0 {
			t.Fatal("good values are refused:", l)
		}
		first := p.apply(table, Change{Kind: "insert", New: before})
		if p.d.my() { // as the browser cannot type a point
			p.run("UPDATE r SET g = ST_GeomFromText('POINT(1 2)'), f = 16777217, up = '2020-01-01 00:00:00'")
		}
		key := cells("id", 1)
		start := p.copyOf(table, Change{Kind: "update", Key: key})
		look := func() string { // everything, as exactly as the database can tell
			s := ""
			for _, c := range table.Columns {
				q := p.d.q(c.Name)
				switch {
				case p.d.pg():
					s += ", " + q + "::text"
				case p.d.my() && c.Class == db.Binary:
					s += ", HEX(CAST(" + q + " AS BINARY))"
				case p.d.my() && myReal(c.Type):
					s += ", " + q + "+0e0"
				case p.d.my():
					s += ", HEX(CONVERT(" + q + " USING utf8mb4))"
				default:
					s += ", quote(" + q + ")"
				}
			}
			return fmt.Sprint(p.run("SELECT " + s[2:] + " FROM r").Rows)
		}
		old := look()

		// Every value as it was read has to be recognised again.
		page, err := p.d.ReadPage(context.Background(), p.s, table, Page{Rows: 1})
		if err != nil {
			t.Fatal(err)
		}
		shown := record(table, page.Rows[0])
		for _, c := range table.Columns {
			for _, row := range []map[string]db.Cell{shown, start} {
				w := p.d.text("SELECT count(*) FROM ", p.d.n(table.Name), " WHERE ")
				p.d.same(w, c, row[c.Name])
				s := w.done()
				if n := p.run(s.SQL, s.Args...).Rows[0][0].Text; n != "1" {
					t.Errorf("%s: %+v is not recognised: %s", c.Name, row[c.Name], s.Shown)
				}
			}
			if n := c.Name; after[n] != before[n] && n != "up" && n != "id" && n != "gen" {
				w := p.d.text("SELECT count(*) FROM ", p.d.n(table.Name), " WHERE ")
				p.d.same(w, c, after[n])
				s := w.done()
				if x := p.run(s.SQL, s.Args...).Rows[0][0].Text; x != "0" {
					t.Errorf("%s: another value counts as the same: %s", n, s.Shown)
				}
			}
		}
		if first.New == nil {
			t.Error("the new row is not told")
		}

		c := Change{Kind: "update", Key: key, Old: shown, New: after}
		a := p.apply(table, c)
		if a.Conflict {
			s, _ := p.d.Change(table, c)
			t.Fatal("conflict with nobody: ", s.Shown)
		}
		if look() == old {
			t.Fatal("nothing was changed")
		}
		back, err := p.d.Reverse(table, c, start, a.New)
		if err != nil {
			t.Fatal(err)
		}
		if b := p.apply(table, back); b.Conflict {
			s, _ := p.d.Change(table, back)
			t.Fatal("reversing found another row: ", s.Shown)
		}
		if now := look(); now != old {
			t.Errorf("not the same after reversing:\n%s\n%s", old, now)
		}

		c = Change{Kind: "delete", Key: key, Old: shown}
		if a := p.apply(table, c); a.Conflict || len(p.run("SELECT id FROM r").Rows) != 0 {
			t.Fatal("not deleted")
		}
		if back, err = p.d.Reverse(table, c, start, nil); err != nil {
			t.Fatal(err)
		}
		a = p.apply(table, back)
		if now := look(); now != old {
			t.Errorf("not the same after bringing back:\n%s\n%s", old, now)
		}
		if back, err = p.d.Reverse(table, back, nil, a.New); err != nil {
			t.Fatal(err)
		}
		if a := p.apply(table, back); a.Conflict || len(p.run("SELECT id FROM r").Rows) != 0 {
			t.Fatal("an insertion was not reversed")
		}
	})
}

func TestDBS06_T02_SomebodyWasFaster(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		p.run("CREATE TABLE c (id integer PRIMARY KEY, name varchar(20), other varchar(20))")
		p.run("INSERT INTO c VALUES (1, 'old', NULL), (2, 'two', 'x')")
		table := p.table("c")
		c := Change{Kind: "update", Key: cells("id", 1), Old: cells("name", "old"), New: cells("name", "mine")}
		other := enter(t, p.open, p.a)
		if !p.d.lite() { // in an open step, while the other is faster
			if err := p.s.Begin(context.Background(), db.Begin{HoldMs: 10_000}); err != nil {
				t.Fatal(err)
			}
			p.run("SELECT * FROM c")
		}
		other.run("UPDATE c SET name = 'OLD' WHERE id = 1")
		a := p.apply(table, c)
		if !a.Conflict || a.Now["name"].Text != "OLD" {
			t.Fatalf("%+v", a)
		}
		if err := p.s.Rollback(context.Background()); err != nil {
			t.Fatal(err)
		}
		if a := p.apply(table, Change{Kind: "delete", Key: cells("id", 9)}); !a.Conflict || a.Now != nil {
			t.Fatalf("a row that is gone: %+v", a)
		}
		// Equal values are no conflict, and other columns of others are none.
		if a := p.apply(table, Change{Kind: "update", Key: cells("id", 2), Old: cells("name", "two"), New: cells("name", "two")}); a.Conflict || a.New["name"].Text != "two" {
			t.Fatalf("%+v", a)
		}
		if a := p.apply(table, Change{Kind: "update", Key: cells("id", 2), Old: cells("name", "two"), New: cells("id", 3, "other", nil)}); a.Conflict || a.New["id"].Text != "3" || !a.New["other"].Null {
			t.Fatalf("%+v", a)
		}
	})
}

func TestDBS06_CountingAndInserting(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		sql := "CREATE TABLE k (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, v varchar(20) NOT NULL DEFAULT 'x')"
		if p.d.my() {
			sql = "CREATE TABLE k (id integer AUTO_INCREMENT PRIMARY KEY, v varchar(20) NOT NULL DEFAULT 'x')"
		} else if p.d.lite() {
			sql = "CREATE TABLE k (id INTEGER PRIMARY KEY, v varchar(20) NOT NULL DEFAULT 'x')"
		}
		p.run(sql)
		table := p.table("k")
		if c := table.Columns[0]; !c.Counting || c.Key != 1 || c.Nullable || !slices.Equal(table.Unique, []string{"id"}) {
			t.Fatalf("%+v", c)
		}
		if a := p.apply(table, Change{Kind: "insert"}); a.New["id"].Text != "1" || a.New["v"].Text != "x" {
			t.Fatalf("%+v", a)
		}
		s, err := p.d.Insert(table, []string{"id", "v"}, [][]db.Cell{{str("1"), str("a")}, {str("7"), str("b")}}, "skip")
		if err != nil {
			t.Fatal(err)
		}
		p.run(s.SQL, s.Args...)
		s, err = p.d.Insert(table, []string{"id", "v"}, [][]db.Cell{{str("7"), str("c")}, {str("8"), str("d")}, {str("7"), str("e")}}, "replace")
		if err != nil {
			t.Fatal(err)
		}
		p.run(s.SQL, s.Args...)
		got := fmt.Sprint(p.run("SELECT id, v FROM k ORDER BY id").Rows)
		if want := fmt.Sprint([][]db.Cell{{str("1"), str("x")}, {str("7"), str("e")}, {str("8"), str("d")}}); got != want {
			t.Fatal(got)
		}
		s, _ = p.d.Insert(table, []string{"id", "v"}, [][]db.Cell{{str("7"), str("c")}}, "stop")
		if _, err := p.s.All(context.Background(), db.Query{SQL: s.SQL, Args: s.Args, TimeoutMs: 5000}); !db.Is(err, db.FailUnique) {
			t.Fatal(err)
		}
		// A value that does not fit is refused also when rows are skipped.
		if !p.d.lite() {
			s, _ = p.d.Insert(table, []string{"id", "v"}, [][]db.Cell{{str("20"), str(strings.Repeat("z", 30))}, {str("21"), str("ok")}}, "skip")
			if _, err := p.s.All(context.Background(), db.Query{SQL: s.SQL, Args: s.Args, TimeoutMs: 5000}); !db.Is(err, db.FailValue) {
				t.Fatal(err)
			}
		}
	})
}

func TestDBS06_Check(t *testing.T) {
	d := &lang{kind: db.MySQL, num: 80400}
	table := Table{Object: Object{Name: Name{"a", "t"}, Kind: "table"}, Unique: []string{"id"}, Columns: []Column{
		{Name: "id", Type: "int", Class: db.Number, Key: 1, Counting: true}, {Name: "s", Type: "varchar(3)", Class: db.Text, Length: 3}, {Name: "n", Type: "tinyint unsigned", Class: db.Number, Nullable: true},
		{Name: "d", Type: "date", Class: db.Date, Nullable: true}, {Name: "t", Type: "datetime", Class: db.Time, Nullable: true}, {Name: "e", Type: "enum('a')", Class: db.Text, Options: []string{"a"}, Nullable: true},
		{Name: "j", Type: "json", Class: db.JSON, Nullable: true}, {Name: "g", Type: "int", Class: db.Number, Computed: true, Nullable: true}}}
	l := d.Check(table, []Change{
		{Kind: "insert", New: cells("s", "äöü", "n", 255, "d", "2024-02-29", "t", "2024-01-01 10:00", "e", "A", "j", "1")},
		{Kind: "insert", New: cells("s", "four", "n", 256, "d", "today", "t", "10", "e", "b", "j", "{", "g", 1, "zz", 1)},
		{Kind: "insert", New: cells("n", "1e", "s", nil)},
		{Kind: "insert", New: cells("n", []byte{1})},
		{Kind: "update", Key: cells("id", 1), New: cells("s", "")},
		{Kind: "update", Key: cells("id", 1), New: cells("s", "a")},
		{Kind: "update", New: cells("s", "a")},
		{Kind: "update", Key: cells("id", 2)},
	})
	var got []string
	for _, x := range l {
		got = append(got, fmt.Sprintf("%d %s %s %d", x.Row, x.Column, x.Code, x.Limit))
	}
	want := []string{"1 d date 0", "1 e option 0", "1 g computed 0", "1 j json 0", "1 n too-large 0", "1 s too-long 3", "1 t time 0", "1 zz unknown-column 0", "2 n number 0", "2 s empty 0",
		"3 n binary 0", "3 s empty 0", "5  twice 0", "6  no-key 0", "7  nothing 0"}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := d.Change(Table{Object: table.Object, Columns: table.Columns}, Change{Kind: "delete", Key: cells("id", 1)}); fault.From(err).Code != "DBS-NO-KEY" {
		t.Error("a table without a key:", err)
	}
}
