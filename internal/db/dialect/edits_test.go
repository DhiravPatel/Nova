package dialect

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/lite"
)

// dump is the structure and the content of a table, to compare before and after.
func (p place) dump(name string) string {
	p.t.Helper()
	t := p.table(name)
	s := ""
	for _, c := range t.Columns {
		c.Key = min(c.Key, 9)
		s += fmt.Sprintf("%+v\n", c)
	}
	slices.SortFunc(t.Indexes, func(a, b Index) int { return strings.Compare(a.Name, b.Name) })
	for _, x := range t.Indexes {
		x.Bytes, x.Uses, x.Text = 0, 0, ""
		s += fmt.Sprintf("%+v\n", x)
	}
	s += fmt.Sprintf("%+v\n%+v\n%s\n", t.From, t.Checks, t.Comment)
	return s + fmt.Sprint(p.run("SELECT * FROM "+p.d.n(t.Name)+" ORDER BY 1").Rows)
}

func unlike(a, b string) string {
	x, y, s := strings.Split(a, "\n"), strings.Split(b, "\n"), ""
	for i := range max(len(x), len(y)) {
		if i >= len(x) || i >= len(y) || x[i] != y[i] {
			s += fmt.Sprintf("\n- %q\n+ %q", strings.Join(x[min(i, len(x)):min(i+1, len(x))], ""), strings.Join(y[min(i, len(y)):min(i+1, len(y))], ""))
		}
	}
	return s
}

// undo runs the ways back of steps, the last one first.
func (p place) undo(l []Step) {
	p.t.Helper()
	for _, s := range slices.Backward(l) {
		for _, x := range append([]string{s.Undo}, s.UndoLast...) {
			if x != "" {
				p.run(x)
			}
		}
	}
}

func TestDBS11_EditsAndTheirUndo(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		text, number := "varchar(20)", "integer"
		p.run("CREATE TABLE target (id integer PRIMARY KEY, code varchar(9) UNIQUE)")
		p.run("INSERT INTO target VALUES (1, 'a'), (2, 'b')")
		p.run("CREATE TABLE e (id integer PRIMARY KEY, s " + text + " DEFAULT 'it''s', n " + number + " NOT NULL DEFAULT 5, r integer, e varchar(9), CONSTRAINT e_r_fkey FOREIGN KEY (r) REFERENCES target (id) ON DELETE CASCADE, CONSTRAINT n_ok CHECK (id > 0))")
		p.run("CREATE UNIQUE INDEX e_s ON e (s, n)")
		p.run("INSERT INTO e VALUES (1, 'one', 1, 1, ''), (2, 'two', 2, NULL, 'x')")
		if !p.d.lite() {
			table := p.table("e")
			for _, big := range []bool{false, true} {
				if big { // the gentle ways, without a big table
					table.Bytes = 1 << 40
				}
				for _, e := range []Edit{
					{Do: "rename-table", To: "Größe \"`; x"},
					{Do: "add-column", Column: &Column{Name: "a\"`b", Type: "varchar(5)", Nullable: true, Default: "'x''y'"}},
					{Do: "add-column", Column: &Column{Name: "req", Type: "integer", Default: "7"}},
					{Do: "add-column", Column: &Column{Name: "req", Type: "varchar(30)"}, Fill: &db.Cell{Text: `it's \ "`}},
					{Do: "add-column", Column: &Column{Name: "now", Type: "timestamp", Nullable: true, Default: "CURRENT_TIMESTAMP"}},
					{Do: "rename-column", Name: "s", To: "select"},
					{Do: "change-type", Name: "s", Column: &Column{Type: "varchar(50)"}},
					{Do: "change-type", Name: "s", Column: &Column{Type: "text"}},
					{Do: "change-type", Name: "n", Column: &Column{Type: "bigint"}},
					{Do: "change-type", Name: "n", Column: &Column{Type: "numeric(12,2)"}},
					{Do: "set-default", Name: "n", Text: "8"},
					{Do: "set-default", Name: "s", Text: "concat('a', 'b')"},
					{Do: "drop-default", Name: "n"},
					{Do: "require", Name: "e"},
					{Do: "allow-empty", Name: "n"},
					{Do: "comment", Text: `it's \ new`},
					{Do: "comment", Name: "s", Text: "a 'word'"},
					{Do: "add-index", On: []string{"r", "e"}},
					{Do: "add-index", On: []string{"n"}, Name: "a unique", Unique: true},
					{Do: "drop-index", Name: "e_s"},
					{Do: "drop-relation", Name: "e_r_fkey"},
					{Do: "add-relation", On: []string{"r"}, Name: "second", Target: &Relation{Target: Name{table.Schema, "target"}, TargetColumns: []string{"id"}, OnDelete: "null"}},
					{Do: "add-check", Text: "n < 100 AND e <> ';'"},
					{Do: "drop-check", Name: "n_ok"},
				} {
					if p.d.my() && (e.Text == `concat('a', 'b')` && p.d.maria() || e.Do == "change-type" && e.Column.Type == "text") {
						continue // a default of a text is only possible as an expression
					}
					before := p.dump("e")
					steps, err := p.d.Edits(&table, Name{}, []Edit{e})
					if e.Do == "add-check" && p.d.pg() && err != nil {
						t.Errorf("%+v: %v", e, err)
						continue
					}
					if err != nil {
						t.Errorf("%+v: %v", e, err)
						continue
					}
					if n, err := Perform(context.Background(), p.s, steps, nil); err != nil {
						t.Errorf("%s: step %d: %v\n%s", e.Do, n, err, steps[n].SQL)
						continue
					}
					if e.Do != "rename-table" {
						if after := p.dump("e"); after == before {
							t.Errorf("%s: nothing changed", e.Do)
						}
					}
					p.undo(steps)
					if after := p.dump("e"); after != before {
						t.Errorf("%+v: not the same after undoing: %s", e.Do, unlike(before, after))
					}
				}
			}
		}

		// Several edits that build on each other.
		table := p.table("e")
		p.perform(&table, Name{}, Edit{Do: "add-column", Column: &Column{Name: "k", Type: "varchar(9)", Nullable: true}}, Edit{Do: "rename-column", Name: "k", To: "kk"}, Edit{Do: "require", Name: "kk", Fill: &db.Cell{Text: "f"}},
			Edit{Do: "add-index", On: []string{"kk"}}, Edit{Do: "drop-column", Name: "s"}, Edit{Do: "rename-table", To: "ee"}, Edit{Do: "add-check", Name: "last", Text: "n < 7"})
		x := p.table("ee")
		if c, err := x.find("kk"); err != nil || c.Nullable || len(x.Checks) != 2 || len(x.From) != 1 {
			t.Errorf("%+v", x)
		}
		if got := fmt.Sprint(p.run("SELECT id, n, r, e, kk FROM ee ORDER BY id").Rows); got != fmt.Sprint([][]db.Cell{{str("1"), str("1"), str("1"), str(""), str("f")}, {str("2"), str("2"), db.Null(), str("x"), str("f")}}) {
			t.Error(got)
		}
	})
}

// SQLite writes the table anew for most edits. Nothing around it may suffer.
func TestDBS11_SQLiteAnew(t *testing.T) {
	for i, c := range []struct {
		e    Edit
		want string // in the new text of the table
	}{
		{Edit{Do: "change-type", Name: "s", Column: &Column{Type: "INTEGER"}}, `"s" INTEGER DEFAULT 'a,b)' COLLATE NOCASE`},
		{Edit{Do: "set-default", Name: "s", Text: "lower('X')"}, `DEFAULT (lower('X'))`},
		{Edit{Do: "drop-default", Name: "s"}, `"s" TEXT COLLATE NOCASE`},
		{Edit{Do: "require", Name: "n", Fill: &db.Cell{Text: "3"}}, `NOT NULL`},
		{Edit{Do: "allow-empty", Name: "q"}, `"q" DECIMAL(10, 2) UNIQUE`},
		{Edit{Do: "add-column", Column: &Column{Name: "x", Type: "TEXT", Nullable: true, Default: "current_timestamp"}}, `"x" TEXT DEFAULT current_timestamp`},
		{Edit{Do: "add-column", Column: &Column{Name: "x", Type: "TEXT"}, Fill: &db.Cell{Text: "f'"}}, `"x" TEXT NOT NULL`},
		{Edit{Do: "drop-column", Name: "q"}, `GENERATED`},
		{Edit{Do: "add-relation", On: []string{"n"}, Target: &Relation{Target: Name{"", "p"}, TargetColumns: []string{"id"}, OnDelete: "cascade"}}, `FOREIGN KEY ("n") REFERENCES "p" ("id") ON DELETE CASCADE`},
		{Edit{Do: "drop-relation", Name: "r_fkey"}, `"r" INTEGER`},
		{Edit{Do: "add-check", Text: "id > 0", Name: "c2"}, `CONSTRAINT "c2" CHECK (id > 0)`},
		{Edit{Do: "drop-check", Name: "", Text: "n <> 77"}, `"n" INTEGER,`},
		{Edit{Do: "drop-index", Name: "sqlite_autoindex_p_1"}, `UNSET`},
		{Edit{Do: "rename-column", Name: "s", To: "a s"}, `"a s" TEXT`},
		{Edit{Do: "rename-table", To: "pp"}, `CREATE TABLE "pp"`},
	} {
		t.Run(fmt.Sprintf("%d-%s", i, c.e.Do), func(t *testing.T) {
			t.Parallel()
			p := enter(t, lite.Open, dbtest.SQLite(t))
			p.run("PRAGMA foreign_keys = ON")
			p.run(`CREATE TABLE p ( -- a remark, with )
 id INTEGER PRIMARY KEY AUTOINCREMENT, s TEXT DEFAULT 'a,b)' COLLATE NOCASE, n INTEGER CHECK (n <> 77), q DECIMAL(10, 2) NOT NULL UNIQUE,
 r INTEGER REFERENCES p (id) ON DELETE SET NULL, g INTEGER GENERATED ALWAYS AS (n + 1) VIRTUAL)`)
			p.run("CREATE TABLE child (id INTEGER PRIMARY KEY, p INTEGER NOT NULL REFERENCES p ON DELETE CASCADE)")
			p.run("CREATE INDEX p_s ON p (s, n) WHERE n > 0")
			p.run("CREATE TABLE log (t)")
			p.run("CREATE TRIGGER p_new AFTER INSERT ON p BEGIN INSERT INTO log VALUES (new.id); END")
			p.run("CREATE VIEW v AS SELECT id, n FROM p")
			p.run("INSERT INTO p (id, s, n, q, r) VALUES (1, 'one', 1, 1.5, NULL), (2, 'two', NULL, 2.5, 1), (9, '', 5, 3, NULL)")
			p.run("DELETE FROM p WHERE id = 9")
			p.run("INSERT INTO child VALUES (1, 1), (2, 2)")
			table := p.table("p")
			if len(table.To) != 2 || len(table.From) != 1 || !slices.Equal(table.Users, []Name{{"", "v"}}) || len(table.Checks) != 1 || len(table.Triggers) != 1 || !slices.ContainsFunc(table.Indexes, func(x Index) bool { return x.Name == "p_s" && x.Where == "n > 0" }) {
				t.Fatalf("to %+v from %+v users %v checks %+v triggers %+v indexes %+v", table.To, table.From, table.Users, table.Checks, table.Triggers, table.Indexes)
			}
			if c.want == "UNSET" {
				c.want = `"q" DECIMAL(10, 2) NOT NULL,`
			}
			p.perform(&table, Name{}, c.e)
			name := "p"
			if c.e.Do == "rename-table" {
				name = c.e.To
			}
			after := p.table(name)
			if !strings.Contains(after.Text, c.want) {
				t.Errorf("no %q in %s", c.want, after.Text)
			}
			if n := len(p.run("SELECT * FROM child").Rows); n != 2 {
				t.Errorf("%d children are left", n)
			}
			if x := p.run("SELECT count(*), max(id) FROM v").Rows[0]; x[0].Text != "2" || x[1].Text != "2" {
				t.Error("the view sees", x)
			}
			if len(after.Triggers) != 1 || len(after.Indexes) < 2 || len(after.To) < 1 {
				t.Errorf("indexes %+v triggers %+v to %+v", after.Indexes, after.Triggers, after.To)
			}
			row := cells("q", 7)
			if c.e.Do == "drop-column" {
				row = cells("n", 7)
			} else if c.e.Do == "require" {
				row = cells("q", 7, "n", 1)
			} else if c.e.Fill != nil {
				row = cells("q", 7, "x", 1)
			}
			if a := p.apply(after, Change{Kind: "insert", New: row}); a.New["id"].Text != "10" {
				t.Errorf("the numbers begin again: %+v", a.New)
			}
			if n := p.run("SELECT count(*) FROM log").Rows[0][0].Text; n != "4" {
				t.Error("the trigger has run", n, "times")
			}
			if x := p.run("PRAGMA foreign_keys").Rows[0][0].Text; x != "1" {
				t.Error("relations are no longer checked")
			}
			if x := p.run("PRAGMA legacy_alter_table").Rows[0][0].Text; x != "0" {
				t.Error("the old way of renaming is still on")
			}
			if x := p.run("PRAGMA integrity_check").Rows[0][0].Text; x != "ok" {
				t.Error(x)
			}
		})
	}
}

// A removed column and a removed table come back with everything in them.
func TestDBS11_RemovedAndBack(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		p.run("CREATE TABLE target (id integer PRIMARY KEY)")
		p.run("INSERT INTO target VALUES (1)")
		id := "integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, old serial"
		if p.d.my() {
			id = "integer AUTO_INCREMENT PRIMARY KEY, old int"
		} else if p.d.lite() {
			id = "INTEGER PRIMARY KEY, old integer"
		}
		p.run("CREATE TABLE d (id " + id + ", s varchar(20) NOT NULL, n integer DEFAULT 5, r integer, CONSTRAINT d_r FOREIGN KEY (r) REFERENCES target (id), CONSTRAINT n_ok CHECK (n > 0))")
		p.run("CREATE UNIQUE INDEX d_s ON d (s, n)")
		p.run("CREATE INDEX d_n ON d (n)")
		p.run("INSERT INTO d (old, s, n, r) VALUES (1, 'one', 1, 1), (2, 'two', 2, NULL)")
		if p.d.pg() {
			p.run("COMMENT ON COLUMN d.s IS 'it''s'")
			p.run("CREATE ROLE " + p.s.Hello.Database + "_reads")
			p.run("GRANT SELECT ON d TO " + p.s.Hello.Database + "_reads")
		}
		before, table := p.dump("d"), p.table("d")
		rows, err := p.d.Copy(table, []Change{{Kind: "delete", Key: cells("id", 1)}, {Kind: "delete", Key: cells("id", 2)}})
		if err != nil {
			t.Fatal(err)
		}
		content := p.run(rows[0].SQL, rows[0].Args...).Rows
		again := func(l []string) {
			for _, x := range l {
				p.run(x)
			}
		}
		drop := []string{"s", "n"}
		if p.d.lite() {
			drop = nil
		}
		for _, c := range drop {
			steps := p.perform(&table, Name{}, Edit{Do: "drop-column", Name: c})
			i := slices.IndexFunc(steps, func(s Step) bool { return s.Removes })
			if i < 0 || steps[i].Undo == "" {
				t.Fatalf("no way back for %s: %+v", c, steps)
			}
			p.run(steps[i].Undo)
			for _, row := range content {
				r := record(table, row)
				if a := p.apply(p.table("d"), Change{Kind: "update", Key: map[string]db.Cell{"id": r["id"]}, New: map[string]db.Cell{c: r[c]}}); a.Conflict {
					t.Fatal("no row")
				}
			}
			again(steps[i].UndoLast)
			// PostgreSQL has it at the end now.
			a, b := strings.Split(before, "\n"), strings.Split(p.dump("d"), "\n")
			if p.d.pg() {
				slices.Sort(a[:len(a)-1])
				slices.Sort(b[:len(b)-1])
				a, b = a[:len(a)-1], b[:len(b)-1]
			}
			if !slices.Equal(a, b) {
				t.Errorf("%s:\n%s\n%s", c, strings.Join(a, "\n"), strings.Join(b, "\n"))
			}
		}
		table = p.table("d")
		before = p.dump("d")
		if rows, err = p.d.Copy(table, []Change{{Kind: "delete", Key: cells("id", 1)}, {Kind: "delete", Key: cells("id", 2)}}); err != nil {
			t.Fatal(err)
		}
		keep := fmt.Sprint(table.Keep)
		content = p.run(rows[0].SQL, rows[0].Args...).Rows
		steps := p.perform(&table, Name{}, Edit{Do: "drop-table"})
		if _, err := p.d.Table(context.Background(), p.s, table.Name); err == nil {
			t.Fatal("still there")
		}
		i := slices.IndexFunc(steps, func(s Step) bool { return s.Removes })
		if i < 0 || steps[i].Undo == "" {
			t.Fatalf("no way back: %+v", steps)
		}
		p.run(steps[i].Undo)
		s, err := p.d.Insert(table, []string{"id", "old", "s", "n", "r"}, func() (l [][]db.Cell) {
			for _, row := range content {
				r := record(table, row)
				l = append(l, []db.Cell{r["id"], r["old"], r["s"], r["n"], r["r"]})
			}
			return l
		}(), "stop")
		if err != nil {
			t.Fatal(err)
		}
		p.run(s.SQL, s.Args...)
		again(steps[i].UndoLast)
		if after := p.dump("d"); after != before || fmt.Sprint(p.table("d").Keep) != keep {
			t.Errorf("the table is another one: %s", unlike(before, after))
		}
		if a := p.apply(p.table("d"), Change{Kind: "insert", New: cells("s", "new")}); a.New["id"].Text != "3" {
			t.Errorf("counting goes on with %+v", a.New)
		}
	})
}

func TestDBS11_CreateTable(t *testing.T) {
	everywhere(t, func(p place) {
		t := p.t
		n := Name{p.table2(), "a \"`' table"}
		var l []Column
		for i, c := range []string{db.Number, db.Text, db.Bool, db.Time, db.Date, db.JSON, db.Binary} {
			l = append(l, Column{Name: fmt.Sprintf("c%d", i), Type: p.d.TypeFor(c, 40), Nullable: true})
		}
		l = append(l, Column{Name: "id", Type: "integer", Counting: true, Key: 1, Comment: "the 'key'"})
		steps := p.perform(nil, n, Edit{Do: "create-table", Columns: l}, Edit{Do: "add-index", On: []string{"c1"}, Unique: true})
		table, err := p.d.Table(context.Background(), p.s, n)
		if err != nil {
			t.Fatal(err)
		}
		if len(table.Columns) != 8 || !slices.Equal(table.Unique, []string{"id"}) || !table.Columns[7].Counting || len(table.Indexes) != 2 {
			t.Fatalf("%+v", table)
		}
		p.apply(table, Change{Kind: "insert", New: cells("c0", "1.5", "c1", "x")})
		p.undo(steps)
		if _, err := p.d.Table(context.Background(), p.s, n); err == nil {
			t.Fatal("still there")
		}
	})
}

// table2 is the schema for new tables.
func (p place) table2() string {
	switch {
	case p.d.pg():
		return "public"
	case p.d.my():
		return p.s.Hello.Database
	}
	return ""
}

func TestDBS11_T02_Misfits(t *testing.T) {
	everywhere(t, func(p place) {
		p.run("CREATE TABLE target (id integer PRIMARY KEY)")
		p.run("INSERT INTO target VALUES (1)")
		p.run("CREATE TABLE m (id integer, s varchar(20), n integer)")
		p.run("INSERT INTO m VALUES (1, '12', 1), (1, 'x', 2), (2, NULL, NULL), (NULL, 'long text', 1)")
		table := p.table("m")
		for _, c := range []struct {
			e    Edit
			want string
		}{
			{Edit{Do: "add-column", Column: &Column{Name: "a", Type: "integer"}}, "4"},
			{Edit{Do: "add-column", Column: &Column{Name: "a", Type: "integer", Nullable: true}}, ""},
			{Edit{Do: "require", Name: "s"}, "1"},
			{Edit{Do: "add-index", On: []string{"id"}, Unique: true}, "2"},
			{Edit{Do: "add-index", On: []string{"id"}, Kind: "primary"}, "3"},
			{Edit{Do: "add-relation", On: []string{"id"}, Target: &Relation{Target: Name{table.Schema, "target"}, TargetColumns: []string{"id"}}}, "1"},
			{Edit{Do: "add-check", Text: "n > 1"}, "2"},
			{Edit{Do: "change-type", Name: "s", Column: &Column{Type: "varchar(5)"}}, "1"},
			{Edit{Do: "change-type", Name: "s", Column: &Column{Type: "integer"}}, "2"},
		} {
			s, err := p.d.Misfits(table, c.e)
			if err != nil {
				p.t.Fatal(c.e.Do, err)
			}
			if p.d.lite() && c.e.Do == "change-type" {
				c.want = "" // everything fits everywhere
			}
			got := ""
			if s.SQL != "" {
				got = p.run(s.SQL).Rows[0][0].Text
			}
			if got != c.want {
				p.t.Errorf("%s: %s instead of %s\n%s", c.e.Do, got, c.want, s.SQL)
			}
		}
	})
}

func TestDBS11_WhatItDoes(t *testing.T) {
	big := Table{Object: Object{Name: Name{"s", "t"}, Kind: "table", Bytes: 1 << 40, IndexBytes: 1 << 30}, Unique: []string{"id"}, Columns: []Column{{Name: "id", Type: "integer", Class: db.Number, Key: 1},
		{Name: "v", Type: "character varying(20)", Class: db.Text, Length: 20, Nullable: true}, {Name: "n", Type: "numeric(10,2)", Class: db.Number, Nullable: true}}}
	pg := &lang{kind: db.Postgres, num: 160000}
	for _, c := range []struct {
		e      Edit
		has    string
		blocks string
		writes bool
	}{
		{Edit{Do: "add-column", Column: &Column{Name: "a", Type: "int", Default: "5"}}, "ADD COLUMN", "everything", false},
		{Edit{Do: "add-column", Column: &Column{Name: "a", Type: "timestamptz", Default: "now()"}}, "ADD COLUMN", "everything", false},
		{Edit{Do: "add-column", Column: &Column{Name: "a", Type: "uuid", Default: "gen_random_uuid()"}}, "ADD COLUMN", "everything", true},
		{Edit{Do: "add-index", On: []string{"v"}}, "CREATE INDEX CONCURRENTLY", "nothing", false},
		{Edit{Do: "change-type", Name: "v", Column: &Column{Type: "varchar(30)"}}, "TYPE varchar(30)", "everything", false},
		{Edit{Do: "change-type", Name: "v", Column: &Column{Type: "varchar(10)"}}, "TYPE varchar(10)", "everything", true},
		{Edit{Do: "change-type", Name: "n", Column: &Column{Type: "numeric(12,2)"}}, "TYPE numeric(12,2)", "everything", false},
		{Edit{Do: "change-type", Name: "n", Column: &Column{Type: "numeric(12,3)"}}, "TYPE numeric(12,3)", "everything", true},
		{Edit{Do: "require", Name: "v"}, "VALIDATE CONSTRAINT", "nothing", false},
	} {
		steps, err := pg.Edits(&big, Name{}, []Edit{c.e})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(steps, func(s Step) bool { return strings.Contains(s.SQL, c.has) })
		if i < 0 || steps[i].Blocks != c.blocks || steps[i].Rewrites != c.writes || c.writes && steps[i].Bytes != big.Bytes-big.IndexBytes {
			t.Errorf("%+v: %+v", c.e, steps)
		}
	}
	for _, s := range []string{"int) ; drop", "int default 5", "int references x", "int not null", "varchar(3), x int", "", `"a""`, "enum('a')", "int--", "numeric(1,2,3)"} {
		if pg.CheckType(s) == nil {
			t.Error("a type for PostgreSQL:", s)
		}
	}
	for _, s := range []string{"int", "character varying(20)", "timestamp(3) with time zone", "numeric(10, 2)[]", `"My ""type"`, "public.citext", "double precision", "geometry(Point,4326)", "vector(3)", "text[][3]"} {
		if err := pg.CheckType(s); err != nil {
			t.Error(s, err)
		}
	}
	my := &lang{kind: db.MySQL, num: 80400}
	for _, s := range []string{"int unsigned", "enum('a','b''c')", "varchar(20) character set latin1 collate latin1_bin", "decimal(10,2) unsigned"} {
		if err := my.CheckType(s); err != nil {
			t.Error(s, err)
		}
	}
	for _, s := range []string{`enum('a\')`, "int auto_increment", "int comment 'x'", "foo"} {
		if my.CheckType(s) == nil {
			t.Error("a type for MySQL:", s)
		}
	}
	for _, d := range []*lang{pg, my, {kind: db.SQLite}} {
		for _, s := range []string{"1; DROP TABLE x", "1) , (2", "(1", "1 -- x", "/* */ 1", "'a", `'\' OR 1=1 --'`, "$1", "`) ' (`)", "['] ) , x ([']", "", "\x00", "1 # x\n"} {
			if d.CheckExpression(s) == nil && !(d.pg() && (strings.Contains(s, "#") || s[0] == '[')) {
				t.Errorf("%s accepts %q", d.kind, s)
			}
		}
		for _, s := range []string{"n > 0 AND s <> ';'", "'it''s -- fine'", "now()", "coalesce(a, 'x') || 'y'"} {
			if err := d.CheckExpression(s); err != nil {
				t.Error(d.kind, s, err)
			}
		}
	}
}

// Somebody else uses the table: a change gives up instead of holding up all.
func TestDBS11_GivesUp(t *testing.T) {
	everywhere(t, func(p place) {
		if p.d.lite() {
			p.t.Skip("one file, one writer")
		}
		p.run("CREATE TABLE w (id integer PRIMARY KEY)")
		table := p.table("w")
		other := enter(p.t, p.open, p.a)
		if err := other.s.Begin(context.Background(), db.Begin{HoldMs: 30_000}); err != nil {
			p.t.Fatal(err)
		}
		other.run("SELECT * FROM w")
		steps, err := p.d.Edits(&table, Name{}, []Edit{{Do: "add-column", Column: &Column{Name: "a", Type: "integer", Nullable: true}}})
		if err != nil {
			p.t.Fatal(err)
		}
		start := time.Now()
		if _, err = Perform(context.Background(), p.s, steps, nil); !db.Is(err, db.FailLock) || time.Since(start) > 9*time.Second {
			p.t.Fatal(time.Since(start), err)
		}
	})
}
