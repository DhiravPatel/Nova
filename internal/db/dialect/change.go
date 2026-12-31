package dialect

import (
	"context"
	"encoding/json"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

var (
	dateText = regexp.MustCompile(`^\d{4,6}-\d{1,2}-\d{1,2}( (BC|AD))?$`)
	timeText = regexp.MustCompile(`^\d{4,6}-\d{1,2}-\d{1,2}([ T]\d{1,2}:\d{2}(:\d{2}(\.\d*)?)?)? ?(Z|[+-]\d{2}(:?\d{2}(:?\d{2})?)?)?( (BC|AD))?$`)
	dayText  = regexp.MustCompile(`^-?\d{1,3}:\d{2}(:\d{2}(\.\d*)?)? ?([+-]\d{2}(:?\d{2})?)?$`)
)

// ranges of whole numbers by the types of all databases.
var ranges = map[string][2]string{
	"smallint": {"-32768", "32767"}, "integer": {"-2147483648", "2147483647"}, "int": {"-2147483648", "2147483647"}, "bigint": {"-9223372036854775808", "9223372036854775807"},
	"tinyint": {"-128", "127"}, "mediumint": {"-8388608", "8388607"},
	"smallint unsigned": {"0", "65535"}, "int unsigned": {"0", "4294967295"}, "bigint unsigned": {"0", "18446744073709551615"}, "tinyint unsigned": {"0", "255"}, "mediumint unsigned": {"0", "16777215"},
}

// misfit tells what is wrong with a value for a column, before the database is
// asked. In doubt nothing is wrong: the database has the last word. write is
// false for filters, where lengths and ranges do not matter.
func (d *lang) misfit(c Column, v db.Cell, write bool) string {
	if v.Null {
		return ""
	}
	if d.lite() { // any value can stand in any column
		return ""
	}
	if v.Binary {
		if c.Class == db.Binary {
			return ""
		}
		return "binary"
	}
	s := strings.TrimSpace(v.Text)
	switch c.Class {
	case db.Number:
		special := d.pg() && slices.Contains([]string{"nan", "infinity", "-infinity", "inf", "-inf"}, strings.ToLower(s))
		if !special && !plainNumber.MatchString(s) {
			return "number"
		}
		b := base(c.Type)
		if strings.Contains(strings.ToLower(c.Type), "unsigned") {
			b += " unsigned"
		}
		if r, ok := ranges[b]; ok && write {
			if special || d.pg() && !whole.MatchString(s) {
				return "number"
			}
			n, ok := new(big.Rat).SetString(s)
			low, _ := new(big.Rat).SetString(r[0])
			high, _ := new(big.Rat).SetString(r[1])
			if len(s) > 100 || ok && (n.Cmp(low) < 0 || n.Cmp(high) > 0) {
				return "too-large"
			}
		}
	case db.Bool:
		if !slices.Contains([]string{"t", "f", "true", "false", "1", "0", "yes", "no", "on", "off", "y", "n"}, strings.ToLower(s)) {
			return "bool"
		}
	case db.Date:
		if !dateText.MatchString(s) && !(timeText.MatchString(s) && !write) && !(d.pg() && strings.HasSuffix(strings.ToLower(s), "infinity")) {
			return "date"
		}
	case db.Time:
		if !timeText.MatchString(s) && !(d.pg() && strings.HasSuffix(strings.ToLower(s), "infinity")) {
			return "time"
		}
	case db.JSON:
		if write && !json.Valid([]byte(v.Text)) {
			return "json"
		}
	case db.Text:
		if c.Options != nil && base(c.Type) != "set" && !slices.ContainsFunc(c.Options, func(o string) bool { return o == v.Text || d.my() && strings.EqualFold(o, v.Text) }) {
			return "option"
		}
		if write && c.Length > 0 && !d.fitsLength(c, v.Text) {
			return "too-long"
		}
		if d.pg() && strings.ContainsRune(v.Text, 0) {
			return "binary"
		}
	case db.Other:
		if t := bare(strings.ToLower(c.Type)); (t == "time" || strings.HasPrefix(t, "time ")) && !dayText.MatchString(s) {
			return "time"
		}
	}
	return ""
}

func (d *lang) fitsLength(c Column, s string) bool {
	n := utf8.RuneCountInString(s)
	if d.my() && strings.HasSuffix(base(c.Type), "text") {
		n = len(s) // these are limited by bytes
	}
	// Spaces at the end that do not fit are cut without a loss.
	return n <= c.Length || utf8.RuneCountInString(strings.TrimRight(s, " ")) <= c.Length && !d.my()
}

func (d *lang) Check(t Table, l []Change) []Problem {
	out := []Problem{}
	seen := map[string]bool{}
	for i, c := range l {
		add := func(column, code string, limit int) { out = append(out, Problem{i, column, code, limit}) }
		if c.Kind != "insert" {
			id := ""
			for _, n := range t.Unique {
				v, ok := c.Key[n]
				if !ok || v.Null || short(v) {
					id = ""
					break
				}
				id += v.Text + "\x00"
			}
			switch {
			case id == "":
				add("", "no-key", 0)
			case seen[id]:
				add("", "twice", 0)
			}
			seen[id] = true
		}
		if c.Kind == "delete" {
			continue
		}
		if c.Kind == "update" && len(c.New) == 0 {
			add("", "nothing", 0)
		}
		for _, n := range slices.Sorted(maps.Keys(c.New)) {
			v := c.New[n]
			k, err := t.find(n)
			switch {
			case err != nil:
				add(n, "unknown-column", 0)
			case k.Computed:
				add(n, "computed", 0)
			case v.Null && !k.Nullable && !(k.Counting && c.Kind == "insert"):
				add(n, "empty", 0)
			case short(v):
				add(n, "shortened", 0)
			default:
				if code := d.misfit(k, v, true); code == "too-long" {
					add(n, code, k.Length)
				} else if code != "" {
					add(n, code, 0)
				}
			}
		}
		if c.Kind == "insert" {
			for _, k := range t.Columns {
				if _, ok := c.New[k.Name]; !ok && !k.Nullable && !k.HasDefault && !k.Computed && !k.Counting {
					add(k.Name, "empty", 0)
				}
			}
		}
	}
	return out
}

// Change writes one change. Its condition holds the key and every old value
// that was given, so it finds nothing if somebody else was faster.
func (d *lang) Change(t Table, c Change) (Statement, error) {
	var w *text
	switch c.Kind {
	case "insert", "update":
		for n, v := range c.New {
			k, err := t.find(n)
			switch {
			case err != nil:
				return Statement{}, err
			case k.Computed && !(k.Counting && c.Kind == "insert"):
				return Statement{}, fault.Invalid("new", "The database computes this column itself.").With("column", n)
			case short(v):
				return Statement{}, fault.Invalid("new", "Only the beginning of this value is known.").With("column", n)
			}
		}
	case "delete":
	default:
		return Statement{}, fault.Invalid("kind", "Unknown kind of change.")
	}
	var set []Column // in the order of the table
	for _, k := range t.Columns {
		if _, ok := c.New[k.Name]; ok {
			set = append(set, k)
		}
	}
	number := func(k Column) form { return form{number: k.Class == db.Number} }
	switch c.Kind {
	case "insert":
		w = d.text("INSERT INTO ", d.n(t.Name))
		switch {
		case len(set) == 0 && d.my():
			w.add(" () VALUES ()")
		case len(set) == 0:
			w.add(" DEFAULT VALUES")
		default:
			l, counting := make([]string, len(set)), false
			for i, k := range set {
				l[i], counting = k.Name, counting || k.Counting
			}
			w.add(" (", d.qs(l), ")")
			if d.pg() && counting { // a row that comes back keeps its number
				w.add(" OVERRIDING SYSTEM VALUE")
			}
			w.add(" VALUES (")
			for i, k := range set {
				if i > 0 {
					w.add(", ")
				}
				w.value(c.New[k.Name], number(k))
			}
			w.add(")")
		}
	case "update":
		if len(set) == 0 {
			return Statement{}, fault.Invalid("new", "Nothing would change.")
		}
		w = d.text("UPDATE ", d.n(t.Name), " SET ")
		for i, k := range set {
			if i > 0 {
				w.add(", ")
			}
			w.add(d.q(k.Name), " = ").value(c.New[k.Name], number(k))
		}
	case "delete":
		w = d.text("DELETE FROM ", d.n(t.Name))
	}
	if c.Kind != "insert" {
		if err := d.unchanged(w, t, c); err != nil {
			return Statement{}, err
		}
	}
	// The other databases do not tell the new row; Apply asks for it.
	returns := c.Kind != "delete" && (d.pg() || d.lite() || d.maria() && c.Kind == "insert")
	if returns {
		w.add(" RETURNING ")
		w.add(d.all(t))
	}
	s := w.done()
	s.Returns = returns
	return s, nil
}

func (d *lang) all(t Table) string {
	l := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		l[i] = c.Name
	}
	return d.qs(l)
}

// exact is all without a loss: MySQL shows only six digits of a float.
func (d *lang) exact(t Table) string {
	l := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		if l[i] = d.q(c.Name); d.my() && base(c.Type) == "float" {
			l[i] += " + 0e0 AS " + l[i]
		}
	}
	return strings.Join(l, ", ")
}

// unchanged is the condition that a row is still as it was read.
func (d *lang) unchanged(w *text, t Table, c Change) error {
	w.add(" WHERE ")
	if err := d.where(w, t, c.Key); err != nil {
		return err
	}
	for n := range c.Old {
		if _, err := t.find(n); err != nil {
			return err
		}
	}
	for _, k := range t.Columns {
		if v, ok := c.Old[k.Name]; ok {
			w.add(" AND ")
			d.same(w, k, v)
		}
	}
	return nil
}

func record(t Table, row []db.Cell) map[string]db.Cell {
	m := make(map[string]db.Cell, len(row))
	for i, c := range t.Columns {
		if i < len(row) {
			m[c.Name] = row[i]
		}
	}
	return m
}

func (d *lang) one(ctx context.Context, r Runner, t Table, s Statement) (map[string]db.Cell, error) {
	x, err := r.All(ctx, db.Query{SQL: s.SQL, Args: s.Args, TimeoutMs: left(ctx)})
	if err != nil || len(x.Rows) == 0 {
		return nil, err
	}
	return record(t, x.Rows[0]), nil
}

func (d *lang) Apply(ctx context.Context, r Runner, t Table, c Change) (Applied, error) {
	s, err := d.Change(t, c)
	if err != nil {
		return Applied{}, err
	}
	x, err := r.All(ctx, db.Query{SQL: s.SQL, Args: s.Args, TimeoutMs: left(ctx)})
	if err != nil {
		return Applied{}, err
	}
	// MySQL would count only rows that became different, so that saving equal
	// values looked like a conflict; the session asks it for the rows found.
	n := x.Affected
	if s.Returns {
		n = int64(len(x.Rows))
	}
	switch {
	case n > 1: // cannot be, as long as the key is unique; the step is taken back
		return Applied{}, fault.New(409, "DBS-MANY", "More than one row would have been changed.", "Refresh the table and try again.")
	case n == 0:
		if c.Kind == "insert" { // a trigger has swallowed it
			return Applied{Conflict: true}, nil
		}
		q, err := d.Conflict(t, c)
		if err != nil {
			return Applied{}, err
		}
		now, err := d.one(ctx, r, t, q)
		return Applied{Conflict: true, Now: now}, err
	case c.Kind == "delete":
		return Applied{}, nil
	case s.Returns:
		return Applied{New: record(t, x.Rows[0])}, nil
	}
	q, ok := d.written(t, c)
	if !ok {
		return Applied{}, nil
	}
	now, err := d.one(ctx, r, t, q)
	return Applied{New: now}, err
}

// written reads the row that a change has just left behind, if its key is known.
func (d *lang) written(t Table, c Change) (Statement, bool) {
	key := maps.Clone(c.Key)
	if key == nil {
		key = map[string]db.Cell{}
	}
	last := ""
	for _, n := range t.Unique {
		k, _ := t.find(n)
		if v, ok := c.New[n]; ok && !v.Null {
			key[n] = v
		} else if c.Kind == "insert" && k.Counting && len(t.Unique) == 1 {
			last = n
		}
	}
	w := d.text("SELECT ", d.all(t), " FROM ", d.n(t.Name), " WHERE ")
	if last != "" {
		return w.add(d.q(last), " = LAST_INSERT_ID()").done(), true
	}
	err := d.where(w, t, key)
	return w.done(), err == nil
}

func (d *lang) Conflict(t Table, c Change) (Statement, error) {
	w := d.text("SELECT ", d.all(t), " FROM ", d.n(t.Name), " WHERE ")
	err := d.where(w, t, c.Key)
	if d.my() { // sees what others have made final since the step began
		w.add(" FOR UPDATE")
	}
	return w.done(), err
}

// copyRows is how many rows one statement of Copy asks for.
const copyRows = 200

func (d *lang) Copy(t Table, l []Change) ([]Statement, error) {
	out := []Statement{}
	var w *text
	n := 0
	end := func() {
		if w == nil {
			return
		}
		if !d.lite() && t.CanUpdate && (t.Kind == "table" || t.Kind == "partitioned") {
			w.add(" FOR UPDATE")
		}
		out, w, n = append(out, w.done()), nil, 0
	}
	for _, c := range l {
		if c.Kind == "insert" {
			continue
		}
		if w == nil {
			w = d.text("SELECT ", d.exact(t), " FROM ", d.n(t.Name), " WHERE (")
		} else {
			w.add(") OR (")
		}
		if err := d.where(w, t, c.Key); err != nil {
			return out, err
		}
		if n++; n == copyRows {
			w.add(")")
			end()
		}
	}
	if w != nil {
		w.add(")")
		end()
	}
	return out, nil
}

// sameCell compares two values as they were read.
func sameCell(a, b db.Cell) bool {
	return a.Null == b.Null && a.Binary == b.Binary && a.Text == b.Text && a.Size == b.Size
}

func (d *lang) Reverse(t Table, c Change, before, after map[string]db.Cell) (Change, error) {
	lost := fault.New(409, "DBS-NO-COPY", "The state before this change is not known completely.", "Restore the row from a backup.")
	key := func(row map[string]db.Cell) (map[string]db.Cell, error) {
		k := map[string]db.Cell{}
		for _, n := range t.Unique {
			v, ok := row[n]
			if !ok || v.Null || short(v) {
				return nil, lost
			}
			k[n] = v
		}
		if len(k) == 0 {
			return nil, lost
		}
		return k, nil
	}
	switch c.Kind {
	case "insert":
		k, err := key(after)
		return Change{Kind: "delete", Key: k, Old: maps.Clone(after)}, err
	case "delete":
		x := Change{Kind: "insert", New: map[string]db.Cell{}}
		for _, col := range t.Columns {
			v, ok := before[col.Name]
			if !ok || short(v) {
				return Change{}, lost
			}
			if !col.Computed || col.Counting {
				x.New[col.Name] = v
			}
		}
		return x, nil
	case "update":
		k, err := key(after)
		if err != nil {
			return Change{}, err
		}
		x := Change{Kind: "update", Key: k, Old: map[string]db.Cell{}, New: map[string]db.Cell{}}
		for _, col := range t.Columns {
			b, known := before[col.Name]
			a, ok := after[col.Name]
			if !known || !ok {
				return Change{}, lost
			}
			// Also what a trigger or the database itself has set.
			if col.Computed || sameCell(a, b) {
				continue
			}
			if short(b) {
				return Change{}, lost
			}
			x.New[col.Name], x.Old[col.Name] = b, a
		}
		return x, nil
	}
	return Change{}, fault.Invalid("kind", "Unknown kind of change.")
}

func (d *lang) Insert(t Table, columns []string, rows [][]db.Cell, clash string) (Statement, error) {
	if len(columns) == 0 || len(rows) == 0 {
		return Statement{}, fault.Invalid("rows", "There is nothing to bring in.")
	}
	// The limits of the databases for values in one statement.
	most := 65535
	if d.lite() {
		most = 32766
	}
	if len(columns)*len(rows) > most {
		return Statement{}, fault.Invalid("rows", "These are too many values for one statement.")
	}
	l := make([]Column, len(columns))
	counting := false
	for i, n := range columns {
		c, err := t.find(n)
		if err != nil {
			return Statement{}, err
		}
		if c.Computed && !c.Counting {
			return Statement{}, fault.Invalid("columns", "The database computes this column itself.").With("column", n)
		}
		l[i], counting = c, counting || c.Counting
	}
	if clash != "stop" {
		for _, n := range t.Unique {
			if !slices.Contains(columns, n) {
				return Statement{}, fault.Invalid("columns", "Without the key of the table nobody can tell which rows exist already.").With("column", n)
			}
		}
		if len(t.Unique) == 0 {
			return Statement{}, fault.Invalid("clash", "This table has no unique key, so no row can exist already.")
		}
	}
	if clash == "replace" {
		rows = lastOnes(t, columns, rows)
	}
	w := d.text("INSERT INTO ", d.n(t.Name), " (", d.qs(columns), ")")
	if d.pg() && counting {
		w.add(" OVERRIDING SYSTEM VALUE")
	}
	w.add(" VALUES ")
	for i, row := range rows {
		if len(row) != len(l) {
			return Statement{}, fault.Invalid("rows", "A row has another number of values than there are columns.")
		}
		if i > 0 {
			w.add(", ")
		}
		w.add("(")
		for j, v := range row {
			if j > 0 {
				w.add(", ")
			}
			f := form{number: l[j].Class == db.Number}
			if d.pg() && len(rows) > 1 {
				// In a list of rows PostgreSQL does not look at the columns.
				f = d.form(l[j], v)
			}
			w.value(v, f)
		}
		w.add(")")
	}
	var others []string
	for _, n := range columns {
		if !t.isKey(n) {
			others = append(others, n)
		}
	}
	switch {
	case clash == "stop":
	case clash != "skip" && clash != "replace":
		return Statement{}, fault.Invalid("clash", "Choose skip, replace or stop.")
	case d.my() && (clash == "skip" || len(others) == 0):
		// INSERT IGNORE would also hide values that do not fit.
		w.add(" ON DUPLICATE KEY UPDATE ", d.q(t.Unique[0]), " = ", d.n(t.Name), ".", d.q(t.Unique[0]))
	case d.my():
		w.add(" ON DUPLICATE KEY UPDATE ")
		for i, n := range others {
			if i > 0 {
				w.add(", ")
			}
			w.add(d.q(n), " = VALUES(", d.q(n), ")")
		}
	case clash == "skip" || len(others) == 0:
		w.add(" ON CONFLICT DO NOTHING")
	default:
		w.add(" ON CONFLICT (", d.qs(t.Unique), ") DO UPDATE SET ")
		for i, n := range others {
			if i > 0 {
				w.add(", ")
			}
			w.add(d.q(n), " = excluded.", d.q(n))
		}
	}
	return w.done(), nil
}

// lastOnes keeps the last of several rows with the same key, because
// PostgreSQL refuses to write one row twice in a statement.
func lastOnes(t Table, columns []string, rows [][]db.Cell) [][]db.Cell {
	last := map[string]int{}
	id := func(row []db.Cell) string {
		s := ""
		for i, n := range columns {
			if t.isKey(n) && i < len(row) {
				s += row[i].Text + "\x00"
			}
		}
		return s
	}
	for i, row := range rows {
		last[id(row)] = i
	}
	if len(last) == len(rows) {
		return rows
	}
	out := make([][]db.Cell, 0, len(last))
	for i, row := range rows {
		if last[id(row)] == i {
			out = append(out, row)
		}
	}
	return out
}
