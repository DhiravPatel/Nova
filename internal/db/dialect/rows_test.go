package dialect

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func ids(r Rows, column int) []string {
	var l []string
	for _, x := range r.Rows {
		l = append(l, x[column].Text)
	}
	return l
}

// walk goes through all pages in one direction and back again.
func (p place) walk(t Table, q Page) []string {
	p.t.Helper()
	ctx := context.Background()
	var all, returned []string
	var last Rows
	for n := 0; ; n++ {
		r, err := p.d.ReadPage(ctx, p.s, t, q)
		if err != nil {
			s, _ := p.d.Page(t, q)
			p.t.Fatalf("%+v: %v\n%s", q, err, s.Shown)
		}
		all = append(all, ids(r, 0)...)
		last = r
		if r.Next == nil {
			if r.Cut {
				p.t.Fatal("more rows, but no way to them")
			}
			break
		}
		if n > 100 {
			p.t.Fatalf("no end: %+v", q)
		}
		q.After = r.Next
	}
	returned = ids(last, 0)
	for last.Prev != nil {
		q.After, q.Back = last.Prev, true
		r, err := p.d.ReadPage(ctx, p.s, t, q)
		if err != nil {
			p.t.Fatal(err)
		}
		if r.Next == nil {
			p.t.Fatal("no way forward again")
		}
		returned = append(ids(r, 0), returned...)
		last = r
	}
	if !slices.Equal(all, returned) {
		p.t.Fatalf("%+v: back is different\n%v\n%v", q, all, returned)
	}
	return all
}

func TestDBS05_Pages(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		types := map[string]string{"n": "integer", "s": "varchar(20)", "x": "text", "f": "real", "d": "numeric(20,4)", "at": "timestamp", "b": "bytea", "j": "jsonb", "u": "uuid"}
		if p.d.my() {
			types = map[string]string{"n": "integer", "s": "varchar(20)", "x": "text", "f": "float", "d": "decimal(20,4)", "at": "datetime(3)", "b": "blob", "j": "json", "e": "enum('z','m','a')", "bit": "bit(6)", "big": "bigint unsigned"}
		}
		if p.d.lite() {
			types = map[string]string{"n": "INTEGER", "s": "TEXT COLLATE NOCASE", "x": "TEXT", "f": "REAL", "d": "NUMERIC", "at": "TIMESTAMP", "b": "BLOB", "any": ""}
		}
		names := []string{}
		for k := range types {
			names = append(names, k)
		}
		slices.Sort(names)
		sql := "CREATE TABLE rows1 (id integer PRIMARY KEY"
		for _, k := range names {
			sql += ", " + p.d.q(k) + " " + types[k] + " NULL"
		}
		p.run(sql + ")")
		table := p.table("rows1")
		value := func(k string, i int) db.Cell {
			if i%5 == 0 {
				return db.Null()
			}
			v := i * 7 % 13
			switch k {
			case "s":
				return str([]string{"Ab", "ab", "", "aB ", "ß", "b'"}[v%6])
			case "x":
				return str(strings.Repeat("lang ", v*20) + fmt.Sprint(v))
			case "f":
				return str(fmt.Sprintf("%d.1", v-6))
			case "d":
				return str(fmt.Sprintf("%d.%d", v-5, v%4))
			case "at":
				return str(fmt.Sprintf("2024-01-%02d 10:00:00.%03d", v+1, v))
			case "b":
				return db.Bytes([]byte{0xff, byte(v), 0})
			case "j":
				return str(fmt.Sprintf(`{"a": %d}`, v))
			case "u":
				return str(fmt.Sprintf("00000000-0000-0000-0000-0000000000%02d", v))
			case "e":
				return str([]string{"z", "m", "a"}[v%3])
			case "bit":
				return db.Bytes([]byte{byte(v)})
			case "big":
				return str(fmt.Sprintf("184467440737095516%02d", v))
			case "any":
				return []db.Cell{str("text"), db.Bytes([]byte{1, 2}), str("7")}[v%3]
			}
			return str(fmt.Sprint(v - 6))
		}
		var rows [][]db.Cell
		const count = 53
		for i := range count {
			row := []db.Cell{str(fmt.Sprint(i + 1))}
			for _, k := range names {
				row = append(row, value(k, i))
			}
			rows = append(rows, row)
		}
		s, err := p.d.Insert(table, append([]string{"id"}, names...), rows, "stop")
		if err != nil {
			t.Fatal(err)
		}
		p.run(s.SQL, s.Args...)
		if p.d.lite() {
			p.run(`UPDATE rows1 SET "any" = id - 20 WHERE id % 4 = 1`)
		}
		check := func(q Page) {
			q.Rows = 11
			all := p.walk(table, q)
			if len(all) != count {
				p.t.Errorf("%+v: %d rows instead of %d", q.Sort, len(all), count)
			}
			seen := map[string]bool{}
			for _, x := range all {
				if seen[x] {
					p.t.Errorf("%+v: %s twice", q.Sort, x)
				}
				seen[x] = true
			}
		}
		check(Page{})
		for i, k := range names {
			check(Page{Sort: []Sort{{k, false}}})
			check(Page{Sort: []Sort{{k, true}}})
			o := names[(i+1)%len(names)]
			check(Page{Sort: []Sort{{k, false}, {o, true}}})
			check(Page{Sort: []Sort{{k, true}, {o, false}, {"id", true}}})
		}
		// Without NULL one comparison of rows is used.
		req := table
		req.Columns = slices.Clone(table.Columns)
		req.Unique = []string{"id"}
		p.run("UPDATE rows1 SET n = 0 WHERE n IS NULL")
		for i := range req.Columns {
			if req.Columns[i].Name == "n" {
				req.Columns[i].Nullable = false
			}
		}
		table = req
		check(Page{Sort: []Sort{{"n", false}}})
		check(Page{Sort: []Sort{{"n", true}, {"id", true}}})

		// The end, only some columns, and sorting by one that is not shown.
		r, err := p.d.ReadPage(context.Background(), p.s, table, Page{Rows: 5, Back: true, Only: []string{"id"}, Sort: []Sort{{"id", false}}})
		if err != nil || !slices.Equal(ids(r, 0), []string{"49", "50", "51", "52", "53"}) || r.Next != nil || r.Prev == nil || len(r.Columns) != 1 || len(r.Rows[0]) != 1 {
			t.Fatal("last page:", r, err)
		}
		r, err = p.d.ReadPage(context.Background(), p.s, table, Page{Rows: 5, Only: []string{"id"}, Sort: []Sort{{"n", false}}})
		if err != nil || !r.NoIndex || r.Prev != nil || r.Next == nil {
			t.Fatal("sorted without an index:", r, err)
		}
	})
}

func TestDBS05_Filters(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		p.run("CREATE TABLE f (id integer PRIMARY KEY, s varchar(40) NULL, n numeric(30,2) NULL, d date NULL)")
		p.run("INSERT INTO f VALUES (1,'100% sure',1.50,'2024-01-01'), (2,'under_score',-2,'2024-02-01'), (3,'',NULL,NULL), (4,NULL,9007199254740993,'2024-03-01'), (5,'',9007199254740992,NULL)")
		p.run("UPDATE f SET s = "+map[bool]string{true: "$1", false: "?"}[p.d.pg()]+" WHERE id = 5", str(`It's \ !x`))
		table := p.table("f")
		for _, c := range []struct {
			f    Filter
			want string
		}{
			{Filter{Column: "s", Op: "contains", Value: str("0%")}, "1"},
			{Filter{Column: "s", Op: "contains", Value: str("R_s")}, "2"},
			{Filter{Column: "s", Op: "contains", Value: str(`\ !X`)}, "5"},
			{Filter{Column: "s", Op: "contains", Value: str(`'; DROP TABLE f; --`)}, ""},
			{Filter{Column: "s", Op: "begins", Value: str("UNDER")}, "2"},
			{Filter{Column: "s", Op: "ends", Value: str("SURE")}, "1"},
			{Filter{Column: "s", Op: "empty"}, "4"},
			{Filter{Column: "s", Op: "not-empty"}, "1235"},
			{Filter{Column: "s", Op: "is", Value: str("")}, "3"},
			{Filter{Column: "s", Op: "is", Value: db.Null()}, "4"},
			{Filter{Column: "s", Op: "is-not", Value: str("")}, "1245"},
			{Filter{Column: "n", Op: "is", Value: str("9007199254740993")}, "4"},
			{Filter{Column: "n", Op: "more", Value: str("9007199254740992")}, "4"},
			{Filter{Column: "n", Op: "at-least", Value: str("1.5")}, "145"},
			{Filter{Column: "n", Op: "less", Value: str("1.499")}, "2"},
			{Filter{Column: "n", Op: "at-most", Value: str("1.5")}, "12"},
			{Filter{Column: "n", Op: "contains", Value: str("740")}, "45"},
			{Filter{Column: "d", Op: "more", Value: str("2024-01-15")}, "24"},
			{Filter{Column: "id", Op: "one-of", Values: []db.Cell{str("1"), str("3"), str("77")}}, "13"},
			{Filter{Column: "s", Op: "one-of", Values: []db.Cell{db.Null(), str("")}}, "34"},
		} {
			r, err := p.d.ReadPage(context.Background(), p.s, table, Page{Rows: 50, Filters: []Filter{c.f}})
			if got := strings.Join(ids(r, 0), ""); err != nil || got != c.want {
				t.Errorf("%+v: %q instead of %q, %v", c.f, got, c.want, err)
			}
			s, err := p.d.Count(table, []Filter{c.f})
			if err != nil {
				t.Fatal(err)
			}
			if n := p.run(s.SQL, s.Args...).Rows[0][0].Text; n != fmt.Sprint(len(c.want)) {
				t.Errorf("%+v: counted %s", c.f, n)
			}
		}
		for _, f := range []Filter{{Column: "nope", Op: "is"}, {Column: "s", Op: "or 1=1"}, {Column: "s", Op: "less", Value: db.Null()}, {Column: "id", Op: "one-of"}} {
			if _, err := p.d.Page(table, Page{Rows: 5, Filters: []Filter{f}}); fault.From(err).Code != "INVALID" {
				t.Errorf("%+v is accepted: %v", f, err)
			}
		}
		if !p.d.lite() {
			if _, err := p.d.Page(table, Page{Rows: 5, Filters: []Filter{{Column: "n", Op: "is", Value: str("1 or 1")}}}); err == nil {
				t.Error("a text as a number")
			}
		}
	})
}

func TestDBS05_LongValues(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		text, blob := "text", "bytea"
		if p.d.my() {
			text, blob = "longtext", "longblob"
		} else if p.d.lite() {
			blob = "blob"
		}
		p.run("CREATE TABLE l (id integer PRIMARY KEY, t " + text + ", b " + blob + ")")
		long, bytes := strings.Repeat("ä€", 100_000), make([]byte, 300_000)
		bytes[299_999] = 7
		table := p.table("l")
		c := Change{Kind: "insert", New: map[string]db.Cell{"id": str("1"), "t": str(long), "b": db.Bytes(bytes)}}
		if _, err := p.d.Apply(context.Background(), p.s, table, c); err != nil {
			t.Fatal(err)
		}
		r, err := p.d.ReadPage(context.Background(), p.s, table, Page{Rows: 5})
		if err != nil {
			t.Fatal(err)
		}
		row := record(table, r.Rows[0])
		if x := row["t"]; x.Size != len(long) || len(x.Text) > db.CellMax || !strings.HasPrefix(long, x.Text) {
			t.Fatal("text", x.Size, len(x.Text))
		}
		if x := row["b"]; x.Size != len(bytes) || !short(x) {
			t.Fatal("bytes", x.Size)
		}
		s, err := p.d.Whole(table, map[string]db.Cell{"id": str("1")}, "t")
		if err != nil {
			t.Fatal(err)
		}
		w, err := p.s.All(context.Background(), db.Query{SQL: s.SQL, Args: s.Args, Whole: true, TimeoutMs: 5000})
		if err != nil || w.Rows[0][0].Text != long {
			t.Fatal("whole value", err)
		}
		// The known beginning and the size are enough to notice others.
		u := Change{Kind: "update", Key: map[string]db.Cell{"id": str("1")}, Old: row, New: map[string]db.Cell{"t": str("short")}}
		a, err := p.d.Apply(context.Background(), p.s, table, u)
		if err != nil || a.Conflict {
			t.Fatal("old values were not recognised", a.Conflict, err)
		}
		if a, err = p.d.Apply(context.Background(), p.s, table, u); err != nil || !a.Conflict || a.Now["t"].Text != "short" {
			t.Fatal("change of a long value was not noticed", err)
		}
		if l := p.d.Check(table, []Change{{Kind: "update", Key: u.Key, New: row}}); len(l) < 2 || l[0].Code != "shortened" {
			t.Fatal(l)
		}
	})
}
