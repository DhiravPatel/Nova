package dialect

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// gentleFrom is the size from which on a change takes the ways that hold up
// nobody, although these cannot be taken back as a whole. Below it everything
// is done in one step within a moment.
const gentleFrom = 32 << 20

// plan collects the steps. t is the table as it will be after the steps so
// far, so that later edits can build on earlier ones.
type plan struct {
	d     *lang
	t     Table
	n     Name
	made  bool // the table is created by this plan
	moved bool // something has another name than in the catalogue
	part  int
	steps []Step
	// lite holds what has to be written anew.
	lite *liteWork
}

func (d *lang) Edits(t *Table, n Name, l []Edit) ([]Step, error) {
	if len(l) == 0 {
		return nil, fault.Invalid("edits", "Nothing would change.")
	}
	p := &plan{d: d, n: n, steps: []Step{}}
	if t != nil {
		p.t, p.n = *t, t.Name
		p.t.Columns, p.t.Indexes = slices.Clone(t.Columns), slices.Clone(t.Indexes)
		p.t.From, p.t.Checks = slices.Clone(t.From), slices.Clone(t.Checks)
	} else if l[0].Do != "create-table" {
		return nil, fault.Invalid("table", "There is no such table.")
	}
	if _, err := d.Named(p.n); err != nil {
		return nil, err
	}
	do := p.pg
	switch {
	case d.my():
		do = p.my
	case d.lite():
		do = p.liteEdit
	}
	for i, e := range l {
		if (e.Do == "create-table") != (i == 0 && t == nil) {
			return nil, fault.Invalid("edits", "A table can only be created at the beginning.")
		}
		if err := p.check(&e); err != nil {
			return nil, err
		}
		if err := do(e); err != nil {
			return nil, err
		}
	}
	switch {
	case d.my():
		// Without this a waiting ALTER would hold up everybody who comes after
		// it, for up to a year.
		p.steps = append([]Step{{Statement: plain("SET SESSION lock_wait_timeout = 5"), Outside: true, Blocks: "nothing"}}, p.steps...)
		p.add(Step{Statement: plain("SET SESSION lock_wait_timeout = DEFAULT"), Outside: true, Blocks: "nothing", Always: true})
	case d.lite():
		if err := p.liteEnd(); err != nil {
			return nil, err
		}
	}
	return p.steps, nil
}

func (p *plan) add(s Step) {
	s.Part = p.part
	p.steps = append(p.steps, s)
}

// quick is a step that takes a moment: only the catalogue changes. It needs
// the whole table for this moment.
func (p *plan) quick(sql, undo string) {
	p.add(Step{Statement: plain(sql), Blocks: "everything", Undo: undo})
}

func (p *plan) table() string { return p.d.n(p.n) }

// data is the size without indexes; unknown sizes count as large.
func (p *plan) data() int64 {
	if p.made {
		return 0
	}
	if p.t.Bytes < 0 {
		return -1
	}
	return max(p.t.Bytes-max(p.t.IndexBytes, 0), 0)
}

func (p *plan) large() bool { return !p.made && (p.t.Bytes < 0 || p.t.Bytes >= gentleFrom) }

func (p *plan) column(name string) *Column {
	for i := range p.t.Columns {
		if p.t.Columns[i].Name == name {
			return &p.t.Columns[i]
		}
	}
	return nil
}

func (p *plan) index(name string) *Index {
	for i := range p.t.Indexes {
		if p.t.Indexes[i].Name == name {
			return &p.t.Indexes[i]
		}
	}
	return nil
}

var relationWords = map[string]string{"": "", "nothing": "NO ACTION", "refuse": "RESTRICT", "cascade": "CASCADE", "null": "SET NULL", "default": "SET DEFAULT"}

// check refuses what cannot be meant, and completes names.
func (p *plan) check(e *Edit) error {
	d := p.d
	gone := func(what string) error {
		return fault.Invalid("name", fmt.Sprintf("There is no %s %q.", what, e.Name)).With("name", e.Name)
	}
	if p.t.Kind != "" && p.t.Kind != "table" && p.t.Kind != "partitioned" && e.Do != "drop-table" && e.Do != "rename-table" && e.Do != "comment" {
		return fault.Invalid("table", "Only tables can be changed like this.")
	}
	column := func(c *Column) error {
		if c == nil {
			return fault.Invalid("column", "A column is missing.")
		}
		c.Collation = ""
		if err := d.fresh(c.Name); err != nil {
			return err
		}
		if err := d.CheckType(c.Type); err != nil {
			return err
		}
		if c.Computed {
			return fault.Invalid("column", "Computed columns can only be made in the query window.")
		}
		if c.HasDefault = c.HasDefault || c.Default != ""; c.HasDefault {
			_, err := d.expression(c.Default)
			return err
		}
		return nil
	}
	free := func(name string) error {
		if p.column(name) != nil {
			return fault.Invalid("name", fmt.Sprintf("There is a column %q already.", name)).With("name", name)
		}
		return nil
	}
	known := func(l []string) error {
		if len(l) == 0 {
			return fault.Invalid("on", "Choose at least one column.")
		}
		for _, n := range l {
			if p.column(n) == nil {
				return fault.Invalid("on", fmt.Sprintf("There is no column %q.", n)).With("name", n)
			}
		}
		return nil
	}
	name := func(end string) error {
		if e.Name == "" {
			e.Name = d.name(p.n.Name, e.On, end)
		}
		return d.fresh(e.Name)
	}
	switch e.Do {
	case "create-table":
		if err := d.fresh(p.n.Name); err != nil {
			return err
		}
		if len(e.Columns) == 0 {
			return fault.Invalid("columns", "A table needs at least one column.")
		}
		seen := map[string]bool{}
		for i := range e.Columns {
			c := &e.Columns[i]
			if err := column(c); err != nil {
				return err
			}
			if n := strings.ToLower(c.Name); seen[n] {
				return fault.Invalid("columns", fmt.Sprintf("Two columns have the name %q.", c.Name))
			} else {
				seen[n] = true
			}
		}
	case "drop-table", "comment":
		if e.Do == "comment" && e.Name != "" && p.column(e.Name) == nil {
			return gone("column")
		}
		if strings.ContainsRune(e.Text, 0) || !utf8.ValidString(e.Text) {
			return fault.Invalid("text", "This is not a text.")
		}
	case "rename-table":
		return d.fresh(e.To)
	case "add-column":
		if err := column(e.Column); err != nil {
			return err
		}
		if e.Column.Key > 0 {
			return fault.Invalid("column", "Add the column first and the key afterwards.")
		}
		if e.Fill != nil && short(*e.Fill) {
			return fault.Invalid("fill", "This value is not complete.")
		}
		return free(e.Column.Name)
	case "drop-column", "rename-column", "change-type", "set-default", "drop-default", "require", "allow-empty":
		c := p.column(e.Name)
		if c == nil {
			return gone("column")
		}
		switch e.Do {
		case "drop-column":
			if len(p.t.Columns) == 1 {
				return fault.Invalid("name", "The last column cannot be removed. Remove the table instead.")
			}
		case "rename-column":
			if err := d.fresh(e.To); err != nil {
				return err
			}
			if !strings.EqualFold(e.To, e.Name) {
				return free(e.To)
			}
		case "change-type":
			if e.Column == nil {
				return fault.Invalid("column", "The new kind is missing.")
			}
			if c.Computed {
				return fault.Invalid("name", "The kind of a computed column can only be changed in the query window.")
			}
			return d.CheckType(e.Column.Type)
		case "set-default":
			_, err := d.expression(e.Text)
			return err
		case "require":
			if e.Fill != nil && (e.Fill.Null || short(*e.Fill)) {
				return fault.Invalid("fill", "Enter a value for the rows that have none.")
			}
		}
	case "add-index":
		if e.Kind == "" {
			e.Kind = "btree"
		}
		kinds := []string{"btree", "primary"}
		switch {
		case d.pg():
			kinds = append(kinds, "hash", "gin", "gist", "brin", "spgist")
		case d.my():
			kinds = append(kinds, "fulltext", "spatial")
		}
		if !slices.Contains(kinds, e.Kind) {
			return fault.Invalid("kind", "This database has no such kind of index.")
		}
		if err := known(e.On); err != nil {
			return err
		}
		if e.Text != "" {
			if d.my() || e.Kind == "primary" {
				return fault.Invalid("text", "This database has no indexes with a condition.")
			}
			if err := d.CheckExpression(e.Text); err != nil {
				return err
			}
		}
		if e.Kind == "primary" {
			if slices.ContainsFunc(p.t.Columns, func(c Column) bool { return c.Key > 0 }) {
				return fault.Invalid("kind", "The table has a primary key already.")
			}
			e.Unique, e.Name = true, d.name(p.n.Name, nil, "pkey")
			return nil
		}
		return name("idx")
	case "drop-index":
		if p.index(e.Name) == nil {
			return gone("index")
		}
	case "add-relation":
		if e.Target == nil {
			return fault.Invalid("target", "The table to refer to is missing.")
		}
		if err := known(e.On); err != nil {
			return err
		}
		if _, err := d.Named(e.Target.Target); err != nil {
			return err
		}
		if len(e.Target.TargetColumns) != len(e.On) {
			return fault.Invalid("target", "Both sides of a relation need the same number of columns.")
		}
		for _, n := range e.Target.TargetColumns {
			if _, err := d.Quote(n); err != nil {
				return err
			}
		}
		for _, a := range []string{e.Target.OnDelete, e.Target.OnUpdate} {
			if _, ok := relationWords[a]; !ok {
				return fault.Invalid("target", "Unknown behaviour of a relation.")
			}
		}
		return name("fkey")
	case "drop-relation":
		if !slices.ContainsFunc(p.t.From, func(r Relation) bool { return r.Name == e.Name }) {
			return gone("relation")
		}
	case "add-check":
		if err := d.CheckExpression(e.Text); err != nil {
			return err
		}
		return name("check")
	case "drop-check":
		if !slices.ContainsFunc(p.t.Checks, func(r Rule) bool { return r.Name == e.Name && (e.Name != "" || r.Text == e.Text) }) {
			return gone("rule")
		}
	default:
		return fault.Invalid("do", "Unknown change of a table.")
	}
	return nil
}

// name makes one as the databases do: table_column_idx.
func (d *lang) name(table string, columns []string, end string) string {
	s := strings.Join(append([]string{table}, columns...), "_")
	for len(s)+1+len(end) > 63 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s + "_" + end
}

// define writes a column. The expression was checked before.
func (d *lang) define(c Column) string {
	s := d.q(c.Name)
	if c.Type != "" {
		s += " " + c.Type
	}
	if c.Collation != "" {
		s += " COLLATE " + c.Collation
	}
	if d.pg() && c.Counting && !c.HasDefault {
		if c.Computed {
			s += " GENERATED ALWAYS AS IDENTITY"
		} else {
			s += " GENERATED BY DEFAULT AS IDENTITY"
		}
	}
	if !c.Nullable {
		s += " NOT NULL"
	} else if d.my() {
		s += " NULL" // else old servers make a timestamp required
	}
	if c.HasDefault && c.Default != "" {
		x, err := d.expression(c.Default)
		if err != nil { // from the catalogue, in a form that people may not use
			x = "(" + c.Default + ")"
		}
		s += " DEFAULT " + x
	}
	if d.my() {
		if c.Counting {
			s += " AUTO_INCREMENT"
		}
		if c.Comment != "" {
			s += " COMMENT " + d.literal(c.Comment)
		}
	}
	return s
}

// create makes a table. Comments of PostgreSQL follow as steps of their own.
func (p *plan) create(e Edit) {
	d := p.d
	p.made = true
	p.t = Table{Object: Object{Name: p.n, Kind: "table"}, Columns: slices.Clone(e.Columns)}
	var l, keys []string
	for i := 1; i <= len(e.Columns); i++ {
		for _, c := range e.Columns {
			if c.Key == i {
				keys = append(keys, c.Name)
			}
		}
	}
	for i, c := range e.Columns {
		if c.Key > 0 {
			p.t.Columns[i].Nullable, c.Nullable = false, false
		}
		s := d.define(c)
		if d.lite() && c.Counting && len(keys) == 1 && c.Key > 0 { // only this form counts
			s = d.q(c.Name) + " INTEGER PRIMARY KEY"
			p.t.Columns[i].Type = "INTEGER"
			keys = nil
		}
		l = append(l, s)
	}
	if len(keys) > 0 {
		l = append(l, "PRIMARY KEY ("+d.qs(keys)+")")
	}
	sql := "CREATE TABLE " + p.table() + " (\n  " + strings.Join(l, ",\n  ") + "\n)"
	if d.my() && e.Text != "" {
		sql += " COMMENT = " + d.literal(e.Text)
	}
	p.t.Text = sql
	p.add(Step{Statement: plain(sql), Outside: d.my(), Blocks: "nothing", Undo: "DROP TABLE " + p.table()})
	if d.pg() {
		if e.Text != "" {
			p.quick("COMMENT ON TABLE "+p.table()+" IS "+d.literal(e.Text), "")
		}
		for _, c := range e.Columns {
			if c.Comment != "" {
				p.quick("COMMENT ON COLUMN "+p.table()+"."+d.q(c.Name)+" IS "+d.literal(c.Comment), "")
			}
		}
	}
}

func (d *lang) relation(r Relation) string {
	s := "CONSTRAINT " + d.q(r.Name) + " FOREIGN KEY (" + d.qs(r.Columns) + ") REFERENCES " + d.n(r.Target) + " (" + d.qs(r.TargetColumns) + ")"
	if w := relationWords[r.OnDelete]; w != "" {
		s += " ON DELETE " + w
	}
	if w := relationWords[r.OnUpdate]; w != "" {
		s += " ON UPDATE " + w
	}
	return s
}

// forget takes a column out of the table as it will be.
func (p *plan) forget(name string) {
	uses := func(l []string) bool { return slices.Contains(l, name) }
	p.t.Columns = slices.DeleteFunc(p.t.Columns, func(c Column) bool { return c.Name == name })
	p.t.Indexes = slices.DeleteFunc(p.t.Indexes, func(x Index) bool { return uses(x.Columns) })
	p.t.From = slices.DeleteFunc(p.t.From, func(r Relation) bool { return uses(r.Columns) })
}

func (p *plan) rename(from, to string) {
	change := func(l []string) []string {
		l = slices.Clone(l)
		for i := range l {
			if l[i] == from {
				l[i] = to
			}
		}
		return l
	}
	p.moved = true
	p.column(from).Name = to
	for i := range p.t.Indexes {
		p.t.Indexes[i].Columns = change(p.t.Indexes[i].Columns)
	}
	for i := range p.t.From {
		p.t.From[i].Columns = change(p.t.From[i].Columns)
	}
}

// sized takes a type apart: varchar(20) → character varying, [20].
func sized(t string) (string, []int) {
	t = strings.ToLower(t)
	var n []int
	if i, j := strings.IndexByte(t, '('), strings.IndexByte(t, ')'); i >= 0 && j > i {
		for _, x := range strings.Split(t[i+1:j], ",") {
			if v, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				n = append(n, v)
			}
		}
		t = strings.TrimSpace(t[:i]) + t[j+1:]
	}
	t = strings.TrimSpace(t)
	if s, ok := map[string]string{"varchar": "character varying", "char": "character", "decimal": "numeric", "dec": "numeric", "int": "integer", "int4": "integer", "int8": "bigint", "int2": "smallint",
		"bool": "boolean", "timestamptz": "timestamp with time zone", "timestamp": "timestamp without time zone", "float8": "double precision", "float4": "real", "varbit": "bit varying"}[t]; ok {
		t = s
	}
	return t, n
}

// loses tells whether values may lose something in a new kind.
func loses(from, to string) bool {
	a, x := sized(from)
	b, y := sized(to)
	texts := []string{"text", "character varying", "character", "mediumtext", "longtext", "tinytext"}
	if slices.Contains(texts, b) && (slices.Contains(texts, a) || len(y) == 0) {
		return false // what is too long is refused, not cut
	}
	if a == b {
		return a == "numeric" && len(y) > 0 && (len(x) == 0 || scale(y) < scale(x)) || strings.HasPrefix(a, "time") && len(y) > 0 && (len(x) == 0 || y[0] < x[0])
	}
	whole := map[string]int{"smallint": 1, "integer": 2, "bigint": 3}
	if whole[a] > 0 && (whole[b] > 0 || b == "numeric") {
		return false // what is too large is refused
	}
	return true
}

func scale(n []int) int {
	if len(n) > 1 {
		return n[1]
	}
	return 0
}

// Misfits writes the question that a change of structure would fail on.
func (d *lang) Misfits(t Table, e Edit) (Statement, error) {
	p := &plan{d: d, t: t, n: t.Name}
	if err := p.check(&e); err != nil {
		return Statement{}, err
	}
	n := d.n(t.Name)
	present := func(prefix string, l []string) string {
		var s []string
		for _, c := range l {
			s = append(s, prefix+d.q(c)+" IS NOT NULL")
		}
		return strings.Join(s, " AND ")
	}
	switch e.Do {
	case "add-column":
		// MySQL would invent a zero or an empty text for the present rows.
		if c := e.Column; !c.Nullable && !c.HasDefault && !c.Counting && (e.Fill == nil || e.Fill.Null) {
			return plain("SELECT count(*) FROM " + n), nil
		}
	case "require":
		if e.Fill == nil {
			return plain("SELECT count(*) FROM " + n + " WHERE " + d.q(e.Name) + " IS NULL"), nil
		}
	case "add-index":
		if !e.Unique {
			break
		}
		where := " WHERE " + present("", e.On)
		if e.Text != "" {
			where += " AND (" + e.Text + ")"
		}
		same := "SELECT COALESCE(SUM(k.n), 0) FROM (SELECT count(*) AS n FROM " + n + where + " GROUP BY " + d.qs(e.On) + " HAVING count(*) > 1) k"
		if e.Kind == "primary" {
			return plain("SELECT (" + same + ") + (SELECT count(*) FROM " + n + " WHERE NOT (" + present("", e.On) + "))"), nil
		}
		return plain(same), nil
	case "add-relation":
		var on []string
		for i, c := range e.On {
			on = append(on, "p."+d.q(e.Target.TargetColumns[i])+" = c."+d.q(c))
		}
		return plain("SELECT count(*) FROM " + n + " c WHERE " + present("c.", e.On) + " AND NOT EXISTS (SELECT 1 FROM " + d.n(e.Target.Target) + " p WHERE " + strings.Join(on, " AND ") + ")"), nil
	case "add-check":
		return plain("SELECT count(*) FROM " + n + " WHERE NOT (" + e.Text + ")"), nil
	case "change-type":
		return d.unconvertible(t, *p.column(e.Name), e.Column.Type), nil
	}
	return Statement{}, nil
}

// unconvertible asks for values that do not fit into a new kind, as far as a
// database can be asked without failing at the first one.
func (d *lang) unconvertible(t Table, c Column, to string) Statement {
	if d.lite() {
		return Statement{}
	}
	head := "SELECT count(*) FROM " + d.n(t.Name) + " WHERE "
	kind, n := sized(to)
	q := d.q(c.Name)
	whole := map[string][2]string{"smallint": ranges["smallint"], "integer": ranges["integer"], "bigint": ranges["bigint"]}
	switch r, isWhole := whole[kind]; {
	case (kind == "character varying" || kind == "character") && len(n) == 1:
		size := "char_length(" + q + "::text)"
		if d.my() {
			size = "CHAR_LENGTH(" + d.textOf(c) + ")"
		}
		return plain(head + size + " > " + strconv.Itoa(n[0]))
	case d.pg() && c.Class == db.Text && d.num >= 160000:
		return plain(head + q + " IS NOT NULL AND NOT pg_catalog.pg_input_is_valid(" + q + "::text, " + d.literal(to) + ")")
	case isWhole && c.Class == db.Number:
		return plain(head + q + " NOT BETWEEN " + r[0] + " AND " + r[1])
	case (isWhole || kind == "numeric") && c.Class == db.Text:
		if d.pg() {
			return plain(head + q + `::text !~ '^\s*[+-]?([0-9]+([.][0-9]*)?|[.][0-9]+)([eE][+-]?[0-9]+)?\s*$'`)
		}
		return plain(head + q + ` NOT REGEXP '^ *[+-]?([0-9]+([.][0-9]*)?|[.][0-9]+)([eE][+-]?[0-9]+)? *$'`)
	}
	return Statement{}
}
