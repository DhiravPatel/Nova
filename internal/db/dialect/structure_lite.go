package dialect

import (
	"context"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// liteSizeMax is the largest file whose sizes are read table by table, because
// that reads the whole file.
const liteSizeMax = 200 << 20

func (d *lang) liteStructure(ctx context.Context, r Runner, system bool, s *Structure) error {
	l, err := ask(ctx, r, `SELECT m.type, m.name, m.tbl_name, (SELECT p.page_count * z.page_size FROM pragma_page_count p, pragma_page_size z), (SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_stat1') FROM sqlite_master m ORDER BY 2`)
	if err != nil {
		return err
	}
	bytes, index, rows := map[string]int64{}, map[string]int64{}, map[string]int64{}
	of := map[string]string{}
	for _, x := range l {
		of[x[1]] = x[2]
	}
	sized := false
	if len(l) > 0 && number(l[0][3]) <= liteSizeMax {
		// Not every SQLite is built with this table; then sizes stay unknown.
		if z, err := ask(ctx, r, `SELECT name, sum(pgsize) FROM dbstat GROUP BY name`); err == nil {
			sized = true
			for _, x := range z {
				t := of[x[0]]
				if bytes[t] += number(x[1]); t != x[0] {
					index[t] += number(x[1])
				}
			}
		}
	}
	if len(l) > 0 && yes(l[0][4]) {
		z, err := ask(ctx, r, `SELECT tbl, max(CAST(stat AS INTEGER)) FROM sqlite_stat1 GROUP BY tbl`)
		if err != nil {
			return err
		}
		for _, x := range z {
			rows[x[0]] = number(x[1])
		}
	}
	for _, x := range l {
		o := Object{Name: Name{"", x[1]}, Kind: x[0], Rows: -1, Bytes: -1, IndexBytes: -1, System: strings.HasPrefix(x[1], "sqlite_")}
		if o.Kind == "index" || o.System && !system {
			continue
		}
		if o.Kind == "table" {
			if n, ok := rows[x[1]]; ok {
				o.Rows = n
			}
			if sized {
				o.Bytes, o.IndexBytes = bytes[x[1]], index[x[1]]
			}
		}
		s.Objects = append(s.Objects, o)
	}
	return nil
}

func liteClass(t string) string {
	u := strings.ToUpper(t)
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(s string) bool { return strings.Contains(u, s) })
	}
	switch {
	case has("BOOL"):
		return db.Bool
	case has("DATETIME", "TIMESTAMP"):
		return db.Time
	case u == "DATE":
		return db.Date
	case has("JSON"):
		return db.JSON
	case has("INT"):
		return db.Number
	case has("CHAR", "CLOB", "TEXT"):
		return db.Text
	case has("BLOB"):
		return db.Binary
	case has("REAL", "FLOA", "DOUB", "NUM", "DEC"):
		return db.Number
	}
	return db.Other
}

// loose columns keep every value as it came, a number beside a text.
func loose(c Column) bool {
	u := strings.ToUpper(c.Type)
	return u == "" || u == "ANY" || strings.Contains(u, "BLOB") && !strings.Contains(u, "INT")
}

// liteNumeric columns turn a text into a number where that loses nothing, and
// may hold broken numbers.
func liteNumeric(c Column) bool {
	u := strings.ToUpper(c.Type)
	return !loose(c) && !strings.Contains(u, "INT") && !strings.Contains(u, "CHAR") && !strings.Contains(u, "CLOB") && !strings.Contains(u, "TEXT")
}

func (d *lang) liteTable(ctx context.Context, r Runner, t *Table) error {
	n := t.Name.Name
	t.Schema = ""
	l, err := ask(ctx, r, `SELECT m.type, m.name, m.sql, coalesce(p.wr, 0) FROM sqlite_master m LEFT JOIN pragma_table_list p ON p.schema = 'main' AND p.name = m.name WHERE m.type IN ('table','view') AND m.name = ? COLLATE NOCASE`, n)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return missing(t.Name)
	}
	t.Kind, t.Name.Name, t.System = l[0][0], l[0][1], strings.HasPrefix(l[0][1], "sqlite_")
	n = t.Name.Name
	rowid := !yes(l[0][3])
	if t.Text = l[0][2]; t.Kind == "table" {
		t.CanInsert, t.CanUpdate, t.CanDelete = !t.System, !t.System, !t.System
	}

	l, err = ask(ctx, r, `SELECT name, type, "notnull", dflt_value, pk, hidden, dflt_value IS NOT NULL FROM pragma_table_xinfo(?) WHERE hidden <> 1 ORDER BY cid`, n)
	if err != nil {
		return err
	}
	keys := 0
	for _, x := range l {
		c := Column{Name: x[0], Type: x[1], Class: liteClass(x[1]), Nullable: !yes(x[2]), Default: x[3], HasDefault: yes(x[6]), Key: int(number(x[4])), Computed: number(x[5]) > 0}
		if c.Key > 0 {
			keys++
		}
		if t.Kind == "view" {
			c.Nullable = true
		}
		t.Columns = append(t.Columns, c)
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		// Only such a key is the number of the row; others may even be empty.
		if c.Key > 0 && rowid && keys == 1 && strings.EqualFold(c.Type, "INTEGER") {
			c.Counting, c.Nullable = true, false
		}
		if c.Key > 0 && !rowid {
			c.Nullable = false
		}
	}

	l, err = ask(ctx, r, `SELECT i.name, i."unique", i.origin, x.name, m.sql FROM pragma_index_list(?) i JOIN pragma_index_xinfo(i.name) x ON x.key = 1 LEFT JOIN sqlite_master m ON m.type = 'index' AND m.name = i.name ORDER BY i.origin <> 'pk', i.name, x.seqno`, n)
	if err != nil {
		return err
	}
	for _, x := range l {
		if k := len(t.Indexes); k == 0 || t.Indexes[k-1].Name != x[0] {
			w := ""
			if tokens := liteTokens(x[4]); len(tokens) > 0 {
				depth := 0
				for _, y := range tokens {
					if y.text == "(" {
						depth++
					}
					if y.text == ")" {
						depth--
					}
					if depth == 0 && y.word == "where" && !y.quoted {
						w = strings.TrimSpace(x[4][y.end:])
						break
					}
				}
			}
			t.Indexes = append(t.Indexes, Index{Name: x[0], Columns: []string{}, Unique: yes(x[1]), Primary: x[2] == "pk", Kind: "btree", Where: w, Bytes: -1, Uses: -1, Rule: x[2] != "c", Text: x[4]})
		}
		i := &t.Indexes[len(t.Indexes)-1]
		if x[3] != "" {
			i.Columns = append(i.Columns, x[3])
		} else {
			i.Columns = append(i.Columns, liteIndexPart(x[4], len(i.Columns)))
		}
	}
	// The number of the row is an index without a name of its own.
	for _, c := range t.Columns {
		if c.Counting {
			t.Indexes = slices.Insert(t.Indexes, 0, Index{Name: "", Columns: []string{c.Name}, Unique: true, Primary: true, Kind: "btree", Bytes: -1, Uses: -1, Rule: true})
		}
	}

	if err := d.liteRelations(ctx, r, t); err != nil {
		return err
	}
	if t.Kind == "table" {
		if x, err := readLite(t.Text); err == nil {
			add := func(rules []liteRule) {
				for _, y := range rules {
					if y.kind == "check" {
						t.Checks = append(t.Checks, Rule{y.name, y.inner()})
					}
				}
			}
			for _, c := range x.columns {
				add(c.rules)
			}
			add(x.rules)
		}
	}

	l, err = ask(ctx, r, `SELECT type, name, tbl_name, sql FROM sqlite_master WHERE type IN ('trigger','view') ORDER BY 2`)
	if err != nil {
		return err
	}
	for _, x := range l {
		if x[0] == "trigger" && strings.EqualFold(x[2], n) {
			t.Triggers = append(t.Triggers, Rule{x[1], x[3]})
		}
	}
	for todo, seen := []string{n}, map[string]bool{n: true}; len(todo) > 0; todo = todo[1:] {
		for _, x := range l {
			if x[0] == "view" && !seen[x[1]] && mentions(x[3], todo[0]) {
				seen[x[1]] = true
				todo, t.Users = append(todo, x[1]), append(t.Users, Name{"", x[1]})
			}
		}
	}
	return nil
}

// liteIndexPart is the text of one expression of an index.
func liteIndexPart(sql string, place int) string {
	l := liteTokens(sql)
	for i, t := range l {
		if t.text != "(" {
			continue
		}
		depth := 0
		for j := i; j < len(l); j++ {
			if l[j].text == "(" {
				depth++
			}
			if l[j].text == ")" {
				if depth--; depth == 0 {
					if p := split(l[i+1 : j]); place < len(p) && len(p[place]) > 0 {
						return sql[p[place][0].start:p[place][len(p[place])-1].end]
					}
					return ""
				}
			}
		}
	}
	return ""
}

// liteRelations reads both directions. SQLite gives relations no names that it
// would tell, so they are called by their columns.
func (d *lang) liteRelations(ctx context.Context, r Runner, t *Table) error {
	l, err := ask(ctx, r, `SELECT m.name, f.id, f."table", f."from", f."to", f.on_delete, f.on_update,
 (SELECT k.name FROM pragma_table_info(f."table") k WHERE k.pk = f.seq + 1),
 NOT EXISTS (SELECT 1 FROM pragma_index_list(m.name) i JOIN pragma_index_info(i.name) x ON x.seqno = 0 AND x.name = f."from" COLLATE NOCASE WHERE i.partial = 0)
  AND NOT EXISTS (SELECT 1 FROM pragma_table_info(m.name) k WHERE k.pk = 1 AND k.name = f."from" COLLATE NOCASE)
FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) f WHERE m.type = 'table' AND (m.name = ?1 OR f."table" = ?1 COLLATE NOCASE) ORDER BY m.name, f.id, f.seq`, t.Name.Name)
	if err != nil {
		return err
	}
	var all []Relation
	id := ""
	for _, x := range l {
		if k := x[0] + "\x00" + x[1]; k != id {
			id = k
			all = append(all, Relation{Table: Name{"", x[0]}, Columns: []string{}, Target: Name{"", x[2]}, TargetColumns: []string{}, OnDelete: actions[x[5]], OnUpdate: actions[x[6]], Slow: yes(x[8])})
		}
		f := &all[len(all)-1]
		to := x[4]
		if to == "" {
			to = x[7]
		}
		f.Columns, f.TargetColumns = append(f.Columns, x[3]), append(f.TargetColumns, to)
	}
	for _, f := range all {
		f.Name = liteRelation(f.Columns)
		if f.Table.Name == t.Name.Name {
			t.From = append(t.From, f)
		}
		if strings.EqualFold(f.Target.Name, t.Name.Name) {
			t.To = append(t.To, f)
		}
	}
	return nil
}

func liteRelation(columns []string) string { return strings.Join(columns, "_") + "_fkey" }
