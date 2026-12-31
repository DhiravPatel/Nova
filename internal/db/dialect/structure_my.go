package dialect

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

const mySystem = `('mysql','sys','information_schema','performance_schema')`

// MySQL knows no number of its structure. Names, times of creation, columns and
// indexes together change with nearly everything; what they miss shows in the
// mark of the table.
const myMark = `SELECT COUNT(*), COALESCE(SUM(CRC32(CONCAT_WS('.', TABLE_SCHEMA, TABLE_NAME, CREATE_TIME))), 0),
 (SELECT COALESCE(SUM(CRC32(COLUMN_NAME)), 0) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA NOT IN ` + mySystem + `),
 (SELECT COALESCE(SUM(CRC32(CONCAT_WS('.', INDEX_NAME, COLUMN_NAME))), 0) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA NOT IN ` + mySystem + `),` + myMarkEnd

// mariaMark needs less: every change writes the file of the table anew, whose
// time is told here, in whole seconds: two changes of a table in the same second
// look like one. Columns and indexes would mean to open all tables.
const mariaMark = `SELECT COUNT(*), COALESCE(SUM(CRC32(CONCAT_WS('.', TABLE_SCHEMA, TABLE_NAME, CREATE_TIME))), 0),` + myMarkEnd

const myMarkEnd = `
 (SELECT COALESCE(SUM(CRC32(CONCAT_WS('.', ROUTINE_SCHEMA, ROUTINE_NAME, LAST_ALTERED))), 0) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA NOT IN ` + mySystem + `)
FROM information_schema.TABLES WHERE TABLE_SCHEMA NOT IN ` + mySystem

const myObjects = `SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, TABLE_ROWS, DATA_LENGTH + INDEX_LENGTH, INDEX_LENGTH, TABLE_COMMENT, COALESCE(UPDATE_TIME, CREATE_TIME), TABLE_SCHEMA IN ` + mySystem + ` FROM information_schema.TABLES`

func myObject(x []string) Object {
	o := Object{Name: Name{x[0], x[1]}, Kind: "table", Rows: number(x[3]), Bytes: number(x[4]), IndexBytes: number(x[5]), Comment: x[6], ChangedAt: x[7], System: yes(x[8])}
	switch {
	case strings.Contains(x[2], "VIEW"):
		o.Kind, o.Comment = "view", "" // the comment is only the word VIEW
	case x[2] == "SEQUENCE":
		o.Kind = "sequence"
	}
	return o
}

func (d *lang) myStructure(ctx context.Context, r Runner, system bool, s *Structure) error {
	own := func(column string) string {
		if system {
			return ""
		}
		return " WHERE " + column + " NOT IN " + mySystem
	}
	// Schemas without rights are not even counted by the database.
	l, err := ask(ctx, r, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA"+own("SCHEMA_NAME")+" ORDER BY 1")
	if err != nil {
		return err
	}
	for _, x := range l {
		s.Schemas = append(s.Schemas, x[0])
	}
	l, err = ask(ctx, r, myObjects+own("TABLE_SCHEMA")+" ORDER BY 1, 2")
	if err != nil {
		return err
	}
	for _, x := range l {
		s.Objects = append(s.Objects, myObject(x))
	}
	l, err = ask(ctx, r, "SELECT ROUTINE_SCHEMA, ROUTINE_NAME, LOWER(ROUTINE_TYPE), ROUTINE_COMMENT, LAST_ALTERED, ROUTINE_SCHEMA IN "+mySystem+" FROM information_schema.ROUTINES"+own("ROUTINE_SCHEMA")+" ORDER BY 1, 2, 3")
	if err != nil {
		return err
	}
	for _, x := range l {
		s.Objects = append(s.Objects, Object{Name: Name{x[0], x[1]}, Kind: "function", Rows: -1, Bytes: -1, IndexBytes: -1, Comment: x[3], ChangedAt: x[4], System: yes(x[5]), Signature: x[2]})
	}
	return nil
}

var enumPart = regexp.MustCompile(`'((?:[^']|'')*)'`)

// options reads enum('a','b”c').
func options(t string) []string {
	var l []string
	for _, m := range enumPart.FindAllStringSubmatch(t, -1) {
		l = append(l, strings.ReplaceAll(m[1], "''", "'"))
	}
	return l
}

func myClass(t string) string {
	switch b := base(t); b {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "float", "double", "year":
		return db.Number
	case "datetime", "timestamp":
		return db.Time
	case "date":
		return db.Date
	case "json":
		return db.JSON
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob", "bit", "vector",
		"geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "geomcollection":
		return db.Binary
	case "time", "uuid", "inet4", "inet6":
		return db.Other
	}
	return db.Text
}

// myDefault writes the default as an expression. MySQL gives the bare content
// of a constant and marks everything else; MariaDB always gives an expression.
func (d *lang) myDefault(value, extra, class string, present bool) (string, bool) {
	update := ""
	if i := strings.Index(strings.ToLower(extra), "on update "); i >= 0 {
		update = " " + extra[i:]
	}
	switch {
	case !present || d.maria() && strings.EqualFold(value, "NULL"):
		if update != "" {
			return "NULL" + update, true
		}
		return "", false
	case !d.maria() && strings.Contains(extra, "DEFAULT_GENERATED"):
		return strings.ReplaceAll(value, `\'`, `'`) + update, true
	case !d.maria() && !(class == db.Number && plainNumber.MatchString(value)) && !strings.HasPrefix(value, "b'") && !(class == db.Binary && strings.HasPrefix(value, "0x")):
		return d.literal(value) + update, true
	}
	return value + update, true
}

func (d *lang) myTable(ctx context.Context, r Runner, t *Table) error {
	if t.Schema == "" {
		t.Schema = d.hello.Database
	}
	s, n := t.Schema, t.Name.Name
	l, err := ask(ctx, r, myObjects+" WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", s, n)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return missing(t.Name)
	}
	t.Object = myObject(l[0])

	l, err = ask(ctx, r, `SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_DEFAULT IS NOT NULL, EXTRA, COLUMN_COMMENT, CHARACTER_MAXIMUM_LENGTH, GENERATION_EXPRESSION, PRIVILEGES, COLLATION_NAME
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, s, n)
	if err != nil {
		return err
	}
	insert, update := false, false
	for _, x := range l {
		c := Column{Name: x[0], Type: x[1], Class: myClass(x[1]), Nullable: yes(x[2]), Comment: x[6], Computed: x[8] != "", Counting: strings.Contains(x[5], "auto_increment"), Collation: x[10]}
		c.Default, c.HasDefault = d.myDefault(x[3], x[5], c.Class, yes(x[4]))
		if c.Computed {
			c.Default, c.HasDefault = x[8], true
		}
		if c.Class == db.Text {
			c.Length = int(max(number(x[7]), 0))
		}
		if b := base(c.Type); b == "enum" || b == "set" {
			c.Options, c.Length = options(c.Type), 0
		}
		p := strings.ToLower(x[9])
		insert, update = insert || strings.Contains(p, "insert"), update || strings.Contains(p, "update")
		t.Columns = append(t.Columns, c)
	}

	expression := "NULL"
	if !d.maria() && d.num >= 80013 {
		expression = "EXPRESSION"
	}
	l, err = ask(ctx, r, `SELECT INDEX_NAME, NON_UNIQUE, COLUMN_NAME, SUB_PART, INDEX_TYPE, `+expression+` FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME <> 'PRIMARY', INDEX_NAME, SEQ_IN_INDEX`, s, n)
	if err != nil {
		return err
	}
	for _, x := range l {
		if k := len(t.Indexes); k == 0 || t.Indexes[k-1].Name != x[0] {
			t.Indexes = append(t.Indexes, Index{Name: x[0], Columns: []string{}, Unique: !yes(x[1]), Primary: x[0] == "PRIMARY", Rule: x[0] == "PRIMARY", Kind: strings.ToLower(x[4]), Bytes: -1, Uses: -1})
		}
		i := &t.Indexes[len(t.Indexes)-1]
		switch {
		case x[2] == "":
			i.Columns = append(i.Columns, "("+strings.ReplaceAll(x[5], `\'`, `'`)+")")
		case x[3] != "": // only the beginning: does not tell rows apart
			i.Columns = append(i.Columns, d.q(x[2])+"("+x[3]+")")
		default:
			i.Columns = append(i.Columns, x[2])
			if i.Primary {
				for k := range t.Columns {
					if t.Columns[k].Name == x[2] {
						t.Columns[k].Key = len(i.Columns)
					}
				}
			}
		}
	}

	l, err = ask(ctx, r, `SELECT k.CONSTRAINT_NAME, k.TABLE_SCHEMA, k.TABLE_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME, c.DELETE_RULE, c.UPDATE_RULE
FROM information_schema.KEY_COLUMN_USAGE k JOIN information_schema.REFERENTIAL_CONSTRAINTS c ON c.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND c.TABLE_NAME = k.TABLE_NAME
WHERE k.REFERENCED_TABLE_NAME IS NOT NULL AND (k.TABLE_SCHEMA = ? AND k.TABLE_NAME = ? OR k.REFERENCED_TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME = ?)
ORDER BY k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`, s, n, s, n)
	if err != nil {
		return err
	}
	var all []Relation
	for _, x := range l {
		from := Name{x[1], x[2]}
		if k := len(all); k == 0 || all[k-1].Name != x[0] || all[k-1].Table != from {
			// InnoDB gives every relation an index, so none is slow.
			all = append(all, Relation{Name: x[0], Table: from, Columns: []string{}, Target: Name{x[4], x[5]}, TargetColumns: []string{}, OnDelete: actions[x[7]], OnUpdate: actions[x[8]]})
		}
		f := &all[len(all)-1]
		f.Columns, f.TargetColumns = append(f.Columns, x[3]), append(f.TargetColumns, x[6])
	}
	for _, f := range all {
		if f.Table == t.Name {
			t.From = append(t.From, f)
		}
		if f.Target == t.Name {
			t.To = append(t.To, f)
		}
	}

	checks := `SELECT c.CONSTRAINT_NAME, c.CHECK_CLAUSE FROM information_schema.TABLE_CONSTRAINTS t JOIN information_schema.CHECK_CONSTRAINTS c ON c.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = t.CONSTRAINT_NAME
WHERE t.CONSTRAINT_TYPE = 'CHECK' AND t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ? ORDER BY 1`
	switch {
	case d.maria():
		checks = `SELECT CONSTRAINT_NAME, CHECK_CLAUSE FROM information_schema.CHECK_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ? AND TABLE_NAME = ? ORDER BY 1`
	case d.num < 80016:
		checks = `SELECT '', '' FROM DUAL WHERE ? = '' AND ? = ''`
	}
	if l, err = ask(ctx, r, checks, s, n); err != nil {
		return err
	}
	for _, x := range l {
		// MariaDB keeps JSON as text with such a rule.
		json := false
		for i := range t.Columns {
			if d.maria() && x[1] == "json_valid("+d.q(t.Columns[i].Name)+")" {
				t.Columns[i].Class, t.Columns[i].Length, json = db.JSON, 0, true
			}
		}
		if !json {
			t.Checks = append(t.Checks, Rule{x[0], strings.ReplaceAll(x[1], `\'`, `'`)})
		}
	}

	l, err = ask(ctx, r, `SELECT TRIGGER_NAME, CONCAT(ACTION_TIMING, ' ', EVENT_MANIPULATION, ' ', ACTION_STATEMENT) FROM information_schema.TRIGGERS WHERE EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = ? ORDER BY 1`, s, n)
	if err != nil {
		return err
	}
	for _, x := range l {
		t.Triggers = append(t.Triggers, Rule{x[0], x[1]})
	}

	if t.Kind == "table" {
		if err := d.myText(ctx, r, t); err != nil {
			return err
		}
	}
	if t.Kind == "view" {
		l, err = ask(ctx, r, `SELECT VIEW_DEFINITION, IS_UPDATABLE FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, s, n)
		if err != nil {
			return err
		}
		if len(l) > 0 {
			t.Text = l[0][0]
			insert, update = insert && yes(l[0][1]), update && yes(l[0][1])
		}
	}
	if err := d.myUsers(ctx, r, t); err != nil {
		return err
	}
	if l, err = ask(ctx, r, "SHOW GRANTS"); err != nil {
		return err
	}
	t.CanInsert, t.CanUpdate = insert, update
	roles := false
	for _, g := range readGrants(l) {
		if g.on == "" {
			roles = true
		} else if g.covers(t.Name) && g.has("DELETE") {
			t.CanDelete = t.Kind == "table" || update
		}
	}
	// What a role allows is not listed; whoever may change may mostly delete.
	t.CanDelete = t.CanDelete || roles && update
	return nil
}

// myText asks for the statement that makes the table; it is complete. Each
// index stands in a line of its own.
func (d *lang) myText(ctx context.Context, r Runner, t *Table) error {
	l, err := may(ctx, r, "SHOW CREATE TABLE "+d.n(t.Name))
	if err != nil || len(l) == 0 || len(l[0]) < 2 {
		return err
	}
	text, ok := strings.CutPrefix(l[0][1], "CREATE TABLE "+d.q(t.Name.Name)+" (")
	if !ok {
		return nil
	}
	t.Text = "CREATE TABLE " + d.n(t.Name) + " (" + text
	t.Rebuild = len(t.Triggers) == 0 // their makers would be others
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		for i := range t.Indexes {
			x := &t.Indexes[i]
			if x.Primary && strings.HasPrefix(line, "PRIMARY KEY ") {
				x.Text = line
			}
			for _, word := range []string{"KEY ", "UNIQUE KEY ", "FULLTEXT KEY ", "SPATIAL KEY "} {
				if strings.HasPrefix(line, word+d.q(x.Name)+" ") {
					x.Text = line
				}
			}
		}
	}
	return nil
}

func (d *lang) myUsers(ctx context.Context, r Runner, t *Table) error {
	seen := map[Name]bool{t.Name: true}
	for todo := []Name{t.Name}; len(todo) > 0; todo = todo[1:] {
		q, args := `SELECT VIEW_SCHEMA, VIEW_NAME FROM information_schema.VIEW_TABLE_USAGE WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY 1, 2`, []string{todo[0].Schema, todo[0].Name}
		if d.maria() || d.num < 80013 {
			q, args = `SELECT TABLE_SCHEMA, TABLE_NAME FROM information_schema.VIEWS WHERE INSTR(VIEW_DEFINITION, ?) > 0 ORDER BY 1, 2`, []string{d.n(todo[0])}
		}
		l, err := ask(ctx, r, q, args...)
		if err != nil {
			return err
		}
		for _, x := range l {
			n := Name{x[0], x[1]}
			if !seen[n] {
				seen[n] = true
				t.Users, todo = append(t.Users, n), append(todo, n)
			}
		}
	}
	return nil
}

// myGrant is one line of SHOW GRANTS. on is empty for a role.
type myGrant struct {
	rights []string
	on     string
}

var grantLine = regexp.MustCompile("^GRANT (.+?) ON (?:TABLE )?((?:\\*|`(?:[^`]|``)*`)\\.(?:\\*|`(?:[^`]|``)*`)) TO ")
var grantColumns = regexp.MustCompile(` ?\([^)]*\)`)

func readGrants(l [][]string) []myGrant {
	var out []myGrant
	for _, x := range l {
		m := grantLine.FindStringSubmatch(x[0])
		switch {
		case m != nil:
			g := myGrant{on: m[2]}
			for _, p := range strings.Split(grantColumns.ReplaceAllString(m[1], ""), ",") {
				g.rights = append(g.rights, strings.TrimSpace(p))
			}
			if strings.Contains(x[0], "WITH GRANT OPTION") {
				g.rights = append(g.rights, "GRANT OPTION")
			}
			out = append(out, g)
		case strings.HasPrefix(x[0], "GRANT `") && !strings.Contains(x[0], " ON "):
			out = append(out, myGrant{})
		}
	}
	return out
}

func (g myGrant) has(rights ...string) bool {
	return slices.ContainsFunc(g.rights, func(p string) bool {
		return p == "ALL PRIVILEGES" && !slices.Contains(rights, "GRANT OPTION") || p == "ALL" || slices.Contains(rights, p)
	})
}

// covers tells whether the grant reaches a table. In the name of a database
// _ and % stand for others, unless a backslash is before them.
func (g myGrant) covers(n Name) bool {
	if g.on == "*.*" {
		return true
	}
	unquote := func(s string) string {
		return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(s, "`"), "`"), "``", "`")
	}
	if s, whole := strings.CutSuffix(g.on, ".*"); whole {
		var re strings.Builder
		s = unquote(s)
		for i := 0; i < len(s); i++ {
			switch {
			case s[i] == '\\' && i+1 < len(s):
				i++
				re.WriteString(regexp.QuoteMeta(s[i : i+1]))
			case s[i] == '%':
				re.WriteString(".*")
			case s[i] == '_':
				re.WriteString(".")
			default:
				re.WriteString(regexp.QuoteMeta(s[i : i+1]))
			}
		}
		ok, _ := regexp.MatchString("(?s)^"+re.String()+"$", n.Schema)
		return ok
	}
	return g.on == "`"+strings.ReplaceAll(n.Schema, "`", "``")+"`.`"+strings.ReplaceAll(n.Name, "`", "``")+"`"
}

func myStanding(l [][]string) string {
	s := "read"
	for _, g := range readGrants(l) {
		switch {
		case g.on == "*.*" && g.has("SUPER", "CREATE USER", "SYSTEM_USER", "GRANT OPTION", "SHUTDOWN", "SYSTEM_VARIABLES_ADMIN"):
			return "admin"
		case g.on != "" && g.has("INSERT", "UPDATE", "DELETE", "CREATE", "ALTER", "DROP"):
			s = "normal"
		case g.on == "" && s == "read":
			s = "unknown" // a role may allow more
		}
	}
	return s
}
