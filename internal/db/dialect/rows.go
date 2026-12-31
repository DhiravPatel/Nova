package dialect

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

var whole = regexp.MustCompile(`^[+-]?\d+$`)

func myReal(t string) bool {
	b := base(t)
	return b == "float" || b == "double" || b == "real"
}

// form gives a value the kind of its column, so that an index can be used and
// no digit is lost: MySQL would compare a number with a text as rough numbers.
func (d *lang) form(c Column, v db.Cell) form {
	n := c.Class == db.Number
	switch {
	case d.pg():
		return form{"", "::" + bare(c.Type), n}
	case d.lite():
		return form{number: n}
	}
	b := base(c.Type)
	switch {
	case c.Class == db.Time:
		return form{"CAST(", " AS DATETIME(6))", false}
	case c.Class == db.Date:
		return form{"CAST(", " AS DATE)", false}
	case b == "time":
		return form{"CAST(", " AS TIME(6))", false}
	case c.Class == db.JSON && !d.maria():
		return form{"CAST(", " AS JSON)", false}
	case !n:
		return form{}
	case myReal(c.Type):
		return form{"(", " + 0e0)", true}
	}
	return myNumber(v.Text)
}

// myNumber chooses by the value, because a number may lie outside of what the
// column can hold and still be a sensible border. AS UNSIGNED would be of no
// use: with a placeholder MySQL cuts it at the largest signed number.
func myNumber(v string) form {
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return form{"CAST(", " AS SIGNED)", true}
	}
	if whole.MatchString(v) {
		return form{"CAST(", " AS DECIMAL(65,0))", true}
	}
	return form{"CAST(", " AS DECIMAL(65,30))", true}
}

// Values of these types of PostgreSQL are equal exactly if they mean the same.
var pgSame = map[string]bool{"inet": true, "cidr": true, "macaddr": true, "macaddr8": true, "money": true,
	"time without time zone": true, "time with time zone": true, "bit varying": true}

// plainly tells whether = and < work on a column itself. Others, such as json,
// points or lists, are compared by their text.
func (d *lang) plainly(c Column) bool {
	switch c.Class {
	case db.Number, db.Text, db.Bool, db.Time, db.Date:
		return true
	case db.Binary:
		return !d.my() || !slices.Contains([]string{"bit", "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "geomcollection", "vector"}, base(c.Type))
	}
	return d.pg() && pgSame[bare(c.Type)] || d.my() && c.Class == db.Other || d.lite()
}

// textOf writes the text of a column as people see it.
func (d *lang) textOf(c Column) string {
	switch {
	case d.pg():
		return d.q(c.Name) + "::text"
	case d.my() && c.Class == db.Binary:
		return "HEX(CAST(" + d.q(c.Name) + " AS BINARY))"
	case d.my():
		return "CONVERT(" + d.q(c.Name) + " USING utf8mb4)"
	}
	return "CAST(" + d.q(c.Name) + " AS TEXT)"
}

// Filters.

const listMax = 1000

func escape(s string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s)
}

func (d *lang) filters(w *text, t Table, l []Filter) error {
	for i, f := range l {
		if i == 0 {
			w.add(" WHERE ")
		} else {
			w.add(" AND ")
		}
		c, err := t.find(f.Column)
		if err != nil {
			return err
		}
		if err := d.filter(w, c, f); err != nil {
			return err
		}
	}
	return nil
}

func (d *lang) filter(w *text, c Column, f Filter) error {
	n := d.q(c.Name)
	fits := func(v db.Cell) error {
		if short(v) {
			return fault.Invalid("filter", "This value is not complete.").With("column", c.Name)
		}
		if code := d.misfit(c, v, false); code != "" {
			return fault.Invalid("filter", "This value does not fit the kind of the column.").With("column", c.Name)
		}
		return nil
	}
	equal := func(v db.Cell) error {
		if err := fits(v); err != nil {
			return err
		}
		if !d.plainly(c) {
			d.same(w, c, v)
			return nil
		}
		w.add(n, " = ").value(v, d.form(c, v))
		return nil
	}
	order := map[string]string{"less": " < ", "at-most": " <= ", "more": " > ", "at-least": " >= "}
	switch f.Op {
	case "empty":
		w.add(n, " IS NULL")
	case "not-empty":
		w.add(n, " IS NOT NULL")
	case "is":
		if f.Value.Null {
			w.add(n, " IS NULL")
			return nil
		}
		return equal(f.Value)
	case "is-not": // a row without a value is not that value either
		if f.Value.Null {
			w.add(n, " IS NOT NULL")
			return nil
		}
		w.add("(", n, " IS NULL OR NOT ")
		if err := equal(f.Value); err != nil {
			return err
		}
		w.add(")")
	case "less", "at-most", "more", "at-least":
		if f.Value.Null || !d.plainly(c) {
			return fault.Invalid("filter", "This column has no order that could be compared.").With("column", c.Name)
		}
		if err := fits(f.Value); err != nil {
			return err
		}
		w.add(n, order[f.Op]).value(f.Value, d.form(c, f.Value))
	case "contains", "begins", "ends":
		if f.Value.Null || f.Value.Binary || c.Class == db.Binary {
			return fault.Invalid("filter", "Only text can be searched like this.").With("column", c.Name)
		}
		p := escape(f.Value.Text)
		if f.Op != "begins" {
			p = "%" + p
		}
		if f.Op != "ends" {
			p += "%"
		}
		switch {
		case d.pg():
			w.add(n, "::text ILIKE ").value(db.String(p), form{"", "::text", false})
		case d.my():
			w.add("CONVERT(", n, " USING utf8mb4) COLLATE utf8mb4_general_ci LIKE ").value(db.String(p), form{})
		default:
			w.add("CAST(", n, " AS TEXT) LIKE ").value(db.String(p), form{})
		}
		w.add(" ESCAPE '!'")
	case "one-of":
		if len(f.Values) == 0 || len(f.Values) > listMax {
			return fault.Invalid("filter", "Choose between one and 1,000 values.").With("column", c.Name)
		}
		w.add("(")
		for i, v := range f.Values {
			if i > 0 {
				w.add(" OR ")
			}
			if v.Null {
				w.add(n, " IS NULL")
			} else if err := equal(v); err != nil {
				return err
			}
		}
		w.add(")")
	default:
		return fault.Invalid("filter", "Unknown comparison.")
	}
	return nil
}

func (d *lang) Count(t Table, l []Filter) (Statement, error) {
	w := d.text("SELECT count(*) FROM ", d.n(t.Name))
	err := d.filters(w, t, l)
	return w.done(), err
}

// Pages.

// key is one column of the order. cursor reads its value so that it can be
// compared again without a loss.
type key struct {
	column   Column
	down     bool
	order    string
	cursor   string
	form     func(v db.Cell) form
	nullable bool
}

// sortText is how much of a long text counts for the order. Without a limit
// the position after a very long value could not be named, and MySQL looks at
// the first thousand bytes only.
const sortText = "200"

func (d *lang) key(t Table, c Column, down bool) key {
	n := d.q(c.Name)
	k := key{column: c, down: down, order: n, cursor: n, nullable: c.Nullable, form: func(v db.Cell) form { return d.form(c, v) }}
	indexed := slices.ContainsFunc(t.Indexes, func(x Index) bool { return x.leads([]string{c.Name}) })
	cut := func(expression string, f form) {
		k.order, k.form = expression, func(db.Cell) form { return f }
		k.cursor = expression
	}
	b := base(c.Type)
	switch {
	case d.pg() && (!d.plainly(c) || d.long(c) && c.Class == db.Text && !indexed):
		cut("left("+n+"::text, "+sortText+")", form{"", "::text", false})
	case d.pg() && c.Class == db.Binary && !indexed:
		cut("substr("+n+", 1, "+sortText+")", form{"", "::bytea", false})
	case d.my() && (c.Options != nil || b == "bit"): // ordered by number, not by name
		cut(n+" + 0", form{"CAST(", " AS UNSIGNED)", true})
	case d.my() && myReal(c.Type): // the text of a float is shorter than its value
		k.cursor = n + " + 0e0"
	case d.my() && !d.plainly(c) && c.Class == db.Binary:
		cut("LEFT("+d.textOf(c)+", "+sortText+")", form{})
	case d.my() && (d.long(c) || !d.plainly(c)):
		cut("LEFT("+n+", "+sortText+")", form{})
		if c.Class == db.JSON {
			cut("LEFT("+d.textOf(c)+", "+sortText+")", form{})
		}
	case d.lite() && loose(c):
		// Numbers, then texts, then bytes, as SQLite orders them; the kind of a
		// value does not survive the way to the browser and back, its text does.
		cut("CASE typeof("+n+") WHEN 'null' THEN NULL WHEN 'blob' THEN 'z' || hex("+n+") WHEN 'text' THEN 't' || "+n+
			" ELSE iif("+n+" < 0, printf('m%040.12f', 1e26 + "+n+"), printf('n%040.12f', "+n+")) END", form{})
	case d.lite() && liteNumeric(c):
		k.cursor = "CASE typeof(" + n + ") WHEN 'real' THEN printf('%!.17g', " + n + ") ELSE " + n + " END"
	}
	return k
}

func (d *lang) keys(t Table, p Page) ([]key, error) {
	var l []key
	add := func(name string, down bool) error {
		c, err := t.find(name)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(l, func(k key) bool { return k.column.Name == name }) {
			l = append(l, d.key(t, c, down))
		}
		return nil
	}
	for _, s := range p.Sort {
		if err := add(s.Column, s.Down); err != nil {
			return nil, err
		}
	}
	for _, n := range t.Unique {
		// In the direction of the sorting before, one index can serve both.
		if err := add(n, len(p.Sort) > 0 && p.Sort[len(p.Sort)-1].Down); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// beyond is the condition for rows after the position v in the direction of k.
// PostgreSQL puts missing values above everything, the others below.
func (d *lang) beyond(w *text, k key, v db.Cell, down, orEqual bool) {
	high := d.pg()
	op := " > "
	if down {
		op = " < "
	}
	if v.Null {
		switch {
		case orEqual && high == down: // they come first: all rows
			w.add("(1 = 1)")
		case orEqual:
			w.add(k.order, " IS NULL")
		case high == down:
			w.add(k.order, " IS NOT NULL")
		default:
			w.add("(1 = 0)")
		}
		return
	}
	if orEqual {
		op = strings.TrimSuffix(op, " ") + "= "
	}
	if k.nullable && high != down {
		w.add("(", k.order, op).value(v, k.form(v)).add(" OR ", k.order, " IS NULL)")
		return
	}
	w.add(k.order, op).value(v, k.form(v))
}

func (d *lang) after(w *text, l []key, v []db.Cell, back bool) {
	uniform := !d.my()
	for i, k := range l {
		uniform = uniform && !k.nullable && k.down == l[0].down && !v[i].Null
	}
	if uniform && len(l) > 1 { // one comparison of all, which an index can follow
		w.add("(")
		for i, k := range l {
			if i > 0 {
				w.add(", ")
			}
			w.add(k.order)
		}
		if l[0].down != back {
			w.add(") < (")
		} else {
			w.add(") > (")
		}
		for i, k := range l {
			if i > 0 {
				w.add(", ")
			}
			w.value(v[i], k.form(v[i]))
		}
		w.add(")")
		return
	}
	// Later in the first column, or equal there and later in the second, …
	// The border of the first column stands alone too, so that an index on it
	// leads to the place at once.
	if len(l) > 1 {
		d.beyond(w, l[0], v[0], l[0].down != back, true)
		w.add(" AND (")
	}
	for i := range l {
		if i > 0 {
			w.add(" OR (")
			for j := range i {
				w.add(l[j].order)
				if v[j].Null {
					w.add(" IS NULL AND ")
				} else {
					w.add(" = ").value(v[j], l[j].form(v[j])).add(" AND ")
				}
			}
		}
		d.beyond(w, l[i], v[i], l[i].down != back, false)
		if i > 0 {
			w.add(")")
		}
	}
	if len(l) > 1 {
		w.add(")")
	}
}

// columns are those that a page shows.
func (t *Table) shownColumns(only []string) ([]Column, error) {
	if len(only) == 0 {
		return t.Columns, nil
	}
	l := make([]Column, 0, len(only))
	for _, n := range only {
		c, err := t.find(n)
		if err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, nil
}

// Page reads the columns, then the sizes of long ones, then the position. One
// row more than wanted tells whether there is another page.
func (d *lang) Page(t Table, p Page) (Statement, error) {
	if p.Rows < 1 || p.Rows >= db.RowsMax {
		return Statement{}, fault.Invalid("rows", "This number of rows is not possible.")
	}
	columns, err := t.shownColumns(p.Only)
	if err != nil {
		return Statement{}, err
	}
	if len(columns) == 0 {
		return Statement{}, fault.Invalid("table", "This table has no columns.")
	}
	keys, err := d.keys(t, p)
	if err != nil {
		return Statement{}, err
	}
	w := d.text("SELECT ")
	for i, c := range columns {
		if i > 0 {
			w.add(", ")
		}
		w.add(d.beginning(c))
	}
	for _, c := range columns {
		if d.long(c) {
			w.add(", ", d.size(c))
		}
	}
	byKey := len(t.Unique) > 0
	if byKey {
		for _, k := range keys {
			w.add(", ", k.cursor)
		}
	}
	w.add(" FROM ", d.n(t.Name))
	if err := d.filters(w, t, p.Filters); err != nil {
		return Statement{}, err
	}
	if len(p.After) > 0 {
		if !byKey || len(p.After) != len(keys) {
			return Statement{}, fault.Invalid("after", "This position does not belong to this sorting.")
		}
		if slices.ContainsFunc(p.After, short) {
			return Statement{}, fault.Invalid("after", "This position is not complete.")
		}
		if len(p.Filters) == 0 {
			w.add(" WHERE ")
		} else {
			w.add(" AND ")
		}
		d.after(w, keys, p.After, p.Back)
	}
	for i, k := range keys {
		if i == 0 {
			w.add(" ORDER BY ")
		} else {
			w.add(", ")
		}
		w.add(k.order)
		if k.down != (p.Back && byKey) {
			w.add(" DESC")
		}
	}
	w.add(" LIMIT ", strconv.Itoa(p.Rows+1))
	if !byKey && p.Offset > 0 {
		w.add(" OFFSET ", strconv.FormatInt(p.Offset, 10))
	}
	return w.done(), nil
}

// beginning reads no more of a long value than a page shows.
func (d *lang) beginning(c Column) string {
	n, most := d.q(c.Name), strconv.Itoa(db.CellMax+1)
	switch {
	case !d.long(c):
		return n
	case d.pg() && c.Class == db.Binary:
		return "substring(" + n + " FROM 1 FOR " + most + ")"
	case d.pg():
		return "left(" + n + "::text, " + most + ")"
	case d.my() && c.Class == db.JSON:
		return "LEFT(CONVERT(" + n + " USING utf8mb4), " + most + ")"
	case d.my():
		return "LEFT(" + n + ", " + most + ")"
	}
	return "CASE WHEN typeof(" + n + ") IN ('text','blob') THEN substr(" + n + ", 1, " + most + ") ELSE " + n + " END"
}

// size is the length of the whole value in bytes, as a session counts it.
func (d *lang) size(c Column) string {
	n := d.q(c.Name)
	switch {
	case d.pg() && c.Class == db.Binary:
		return "octet_length(" + n + ")"
	case d.pg():
		return "octet_length(" + n + "::text)"
	case d.my() && c.Class == db.Binary:
		return "LENGTH(" + n + ")"
	case d.my():
		return "LENGTH(CONVERT(" + n + " USING utf8mb4))"
	}
	return "length(CAST(" + n + " AS BLOB))"
}

// short tells whether only the beginning of a value is known.
func short(c db.Cell) bool {
	if !c.Binary {
		return c.Size > 0
	}
	b, err := c.Raw()
	return err != nil || c.Size > len(b)
}

func (d *lang) ReadPage(ctx context.Context, r Runner, t Table, p Page) (Rows, error) {
	out := Rows{Result: db.Result{Columns: []db.Column{}, Rows: [][]db.Cell{}}}
	s, err := d.Page(t, p)
	if err != nil {
		return out, err
	}
	x, err := r.All(ctx, db.Query{SQL: s.SQL, Args: s.Args, Rows: p.Rows + 1, TimeoutMs: left(ctx)})
	if err != nil {
		return out, err
	}
	columns, _ := t.shownColumns(p.Only)
	var longs []int
	for i, c := range columns {
		out.Columns = append(out.Columns, db.Column{Name: c.Name, Type: c.Type, Class: c.Class})
		if d.long(c) {
			longs = append(longs, i)
		}
	}
	cursor := len(columns) + len(longs)
	more := x.Cut || len(x.Rows) > p.Rows
	rows := x.Rows[:min(len(x.Rows), p.Rows)]
	byKey := len(t.Unique) > 0
	back := p.Back && byKey
	if back {
		slices.Reverse(rows)
	}
	if byKey && len(rows) > 0 {
		first, last := slices.Clone(rows[0][cursor:]), slices.Clone(rows[len(rows)-1][cursor:])
		if back && len(p.After) > 0 || !back && more {
			out.Next = last
		}
		if !back && len(p.After) > 0 || back && more {
			out.Prev = first
		}
		if slices.ContainsFunc(append(slices.Clone(out.Next), out.Prev...), short) {
			return out, fault.New(422, "DBS-LONG-ORDER", "The values of this column are too long to sort by them.", "Sort by another column.")
		}
	}
	for _, row := range rows {
		for j, i := range longs {
			if n := int(number(row[len(columns)+j].Text)); !row[i].Null && n > db.CellMax {
				row[i].Size = n
			}
		}
		out.Rows = append(out.Rows, row[:len(columns):len(columns)])
	}
	out.Done = x.Done
	out.Done.Rows, out.Cut = int64(len(rows)), more
	if len(p.Sort) > 0 && t.Kind != "view" && t.Kind != "foreign" {
		out.NoIndex = !slices.ContainsFunc(t.Indexes, func(x Index) bool { return x.leads([]string{p.Sort[0].Column}) })
	}
	return out, nil
}

func (d *lang) Whole(t Table, key map[string]db.Cell, column string) (Statement, error) {
	c, err := t.find(column)
	if err != nil {
		return Statement{}, err
	}
	w := d.text("SELECT ", d.q(c.Name), " FROM ", d.n(t.Name), " WHERE ")
	err = d.where(w, t, key)
	return w.done(), err
}

// where finds one row by its unique columns, all of them.
func (d *lang) where(w *text, t Table, key map[string]db.Cell) error {
	if len(t.Unique) == 0 {
		return fault.New(422, "DBS-NO-KEY", "This table has no unique key, so no single row can be named.", "Give the table a primary key.")
	}
	for i, n := range t.Unique {
		c, err := t.find(n)
		if err != nil {
			return err
		}
		v, ok := key[n]
		if !ok || v.Null || short(v) {
			return fault.Invalid("key", "The key of the row is not complete.").With("column", n)
		}
		if i > 0 {
			w.add(" AND ")
		}
		if d.my() && myReal(c.Type) || !d.plainly(c) || d.lite() && loose(c) {
			d.same(w, c, v)
		} else {
			w.add(d.q(n), " = ").value(v, d.form(c, v))
		}
	}
	return nil
}

// same is true if a column holds exactly the value that was read from it: with
// the same capital letters and spaces, and also for kinds that cannot be
// compared otherwise.
func (d *lang) same(w *text, c Column, v db.Cell) {
	n := d.q(c.Name)
	if v.Null {
		w.add(n, " IS NULL")
		return
	}
	if short(v) {
		d.sameStart(w, c, v)
		return
	}
	switch {
	case d.pg() && d.plainly(c) && (c.Class != db.Text || bare(c.Type) == "bpchar"):
		w.add(n, " = ").value(v, d.form(c, v))
	case d.pg():
		w.add(n, `::text COLLATE "C" = `).value(v, form{"", "::text", false})
	case d.lite() && loose(c) && !v.Binary:
		w.add("(", n, " = ").value(v, form{}).add(" COLLATE BINARY OR typeof(", n, ") IN ('integer', 'real') AND CAST(", n, " AS TEXT) = ").value(v, form{}).add(")")
	case d.lite():
		w.add(n, " = ").value(v, d.form(c, v)).add(" COLLATE BINARY")
	case !d.plainly(c) && c.Class == db.Binary:
		w.add(d.textOf(c), " = ").value(v, form{"HEX(", ")", false})
	case c.Class == db.Binary:
		w.add(n, " = ").value(v, d.form(c, v))
	case myReal(c.Type): // equal as a number or in the text that was shown
		w.add("(", n, " = ").value(v, d.form(c, v)).add(" OR ", d.textOf(c), " = ").value(v, form{}).add(")")
	case c.Class != db.Number: // in the text that was shown, also dates without a day
		w.add("CAST(", d.textOf(c), " AS BINARY) = ").value(v, form{"CAST(", " AS BINARY)", false})
	default:
		w.add(n, " = ").value(v, d.form(c, v))
	}
}

// sameStart compares the size and the beginning, which is all that is known.
func (d *lang) sameStart(w *text, c Column, v db.Cell) {
	n, size := d.q(c.Name), db.String(strconv.Itoa(v.Size))
	letters := strconv.Itoa(utf8.RuneCountInString(v.Text))
	if b, err := v.Raw(); v.Binary && err == nil {
		letters, v = strconv.Itoa(len(b)), db.Bytes(b)
	} else {
		v.Size = 0
	}
	number := form{"CAST(", " AS INTEGER)", true}
	if d.my() {
		number.post = " AS SIGNED)"
	}
	w.add("(", d.size(c), " = ").value(size, number).add(" AND ")
	switch {
	case d.pg() && v.Binary:
		w.add("substring(", n, " FROM 1 FOR ", letters, ") = ").value(v, form{"", "::bytea", false})
	case d.pg():
		w.add("left(", n, "::text, ", letters, `) COLLATE "C" = `).value(v, form{"", "::text", false})
	case d.my() && v.Binary:
		w.add("LEFT(", n, ", ", letters, ") = ").value(v, form{})
	case d.my():
		w.add("CAST(LEFT(", d.textOf(c), ", ", letters, ") AS BINARY) = ").value(v, form{"CAST(", " AS BINARY)", false})
	default:
		w.add("substr(", n, ", 1, ", letters, ") = ").value(v, form{}).add(" COLLATE BINARY")
	}
	w.add(")")
}
