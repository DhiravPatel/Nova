package dialect

import (
	"context"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func (d *lang) pg() bool    { return d.kind == db.Postgres }
func (d *lang) maria() bool { return d.kind == db.MariaDB }
func (d *lang) my() bool    { return d.kind == db.MySQL || d.kind == db.MariaDB }
func (d *lang) lite() bool  { return d.kind == db.SQLite }

// Quote writes a name so that it can only be a name. The databases double the
// quotation mark inside; nothing else has a meaning there.
func (d *lang) Quote(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		return "", fault.Invalid("name", "This cannot be a name in a database.")
	}
	return d.q(name), nil
}

// q is Quote for names that came from the catalogue or were checked before.
func (d *lang) q(name string) string {
	if d.my() {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (d *lang) qs(names []string) string {
	l := make([]string, len(names))
	for i, n := range names {
		l[i] = d.q(n)
	}
	return strings.Join(l, ", ")
}

func (d *lang) Named(n Name) (string, error) {
	if n.Schema != "" {
		if _, err := d.Quote(n.Schema); err != nil {
			return "", err
		}
	}
	if _, err := d.Quote(n.Name); err != nil {
		return "", err
	}
	return d.n(n), nil
}

func (d *lang) n(n Name) string {
	if n.Schema == "" {
		return d.q(n.Name)
	}
	return d.q(n.Schema) + "." + d.q(n.Name)
}

// fresh checks a name that a person gives to something new. PostgreSQL would
// cut a long one without a failure, and nobody would find it again.
func (d *lang) fresh(name string) error {
	if _, err := d.Quote(name); err != nil {
		return err
	}
	switch {
	case d.pg() && len(name) > 63, d.my() && utf8.RuneCountInString(name) > 64:
		return fault.Invalid("name", "This name is too long for the database.")
	case d.my() && strings.HasSuffix(name, " "):
		return fault.Invalid("name", "A name must not end with a space.")
	case d.lite() && strings.HasPrefix(strings.ToLower(name), "sqlite_"):
		return fault.Invalid("name", `Names beginning with "sqlite_" belong to the database.`)
	}
	return nil
}

// literal writes a text for the few places that take no placeholders, such as
// comments and defaults, and for reading. It stays one literal under every
// setting: quotation marks are doubled, backslashes come in pairs.
func (d *lang) literal(s string) string {
	x := strings.ReplaceAll(s, "'", "''")
	if strings.Contains(s, `\`) && !d.lite() {
		x = strings.ReplaceAll(x, `\`, `\\`)
		if d.pg() {
			return "E'" + x + "'"
		}
	}
	return "'" + x + "'"
}

var plainNumber = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// constant is a value as a literal in a statement of structure.
func (d *lang) constant(c db.Cell) string {
	switch {
	case c.Null:
		return "NULL"
	case c.Binary:
		b, _ := c.Raw()
		if d.pg() {
			return `'\x` + hex.EncodeToString(b) + `'::bytea`
		}
		return "X'" + hex.EncodeToString(b) + "'"
	}
	return d.literal(c.Text)
}

const shownMax = 1000 // characters of one value

func (d *lang) shown(c db.Cell, number bool) string {
	if number && plainNumber.MatchString(c.Text) && !c.Binary {
		return c.Text
	}
	if len(c.Text) > shownMax {
		s := c.Text[:shownMax]
		for !utf8.ValidString(s) && len(s) > shownMax-4 {
			s = s[:len(s)-1]
		}
		if c.Binary { // whole groups of base64
			c = db.Cell{Text: s[:len(s)/4*4], Binary: true}
			return d.constant(c) + " …"
		}
		return d.literal(s) + " …"
	}
	return d.constant(c)
}

// form is what surrounds a placeholder so that the value has the kind of its
// column.
type form struct {
	pre, post string
	number    bool
}

// text builds a statement, its values and its readable twin together.
type text struct {
	d          *lang
	sql, shown strings.Builder
	args       []db.Cell
}

func (d *lang) text(parts ...string) *text { return (&text{d: d}).add(parts...) }

func (w *text) add(parts ...string) *text {
	for _, p := range parts {
		w.sql.WriteString(p)
		w.shown.WriteString(p)
	}
	return w
}

func (w *text) value(c db.Cell, f form) *text {
	w.args = append(w.args, c)
	p := "?"
	if w.d.pg() {
		p = "$" + strconv.Itoa(len(w.args))
	}
	w.sql.WriteString(f.pre + p + f.post)
	w.shown.WriteString(w.d.shown(c, f.number))
	return w
}

func (w *text) done() Statement {
	return Statement{SQL: w.sql.String(), Args: w.args, Shown: w.shown.String()}
}

func plain(sql string) Statement { return Statement{SQL: sql, Shown: sql} }

// asking limits every question to the catalogue.
const asking = 30_000

// ask reads from the catalogue: many short values in text form.
func ask(ctx context.Context, r Runner, sql string, args ...string) ([][]string, error) {
	q := db.Query{SQL: sql, TimeoutMs: min(asking, left(ctx)), Whole: true}
	for _, a := range args {
		q.Args = append(q.Args, db.String(a))
	}
	x, err := r.All(ctx, q)
	if err != nil {
		return nil, err
	}
	if x.Cut {
		return nil, fault.New(422, "DBS-TOO-MUCH", "This database has more objects than NOVA can show.", "Connect with an account that sees fewer schemas.")
	}
	l := make([][]string, len(x.Rows))
	for i, row := range x.Rows {
		l[i] = make([]string, len(row))
		for j, c := range row {
			if c.Binary { // MySQL calls some texts of its catalogue binary
				b, err := c.Raw()
				if err != nil {
					return nil, err
				}
				l[i][j] = string(b)
			} else if !c.Null {
				l[i][j] = c.Text
			}
		}
	}
	return l, nil
}

// yes reads a truth, which each database writes in its own way.
func yes(s string) bool { return s == "1" || s == "t" || s == "true" || s == "YES" || s == "Y" }

// number reads a count; what is missing is -1.
func number(s string) int64 {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(f)
	}
	return -1
}

func fraction(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return -1
	}
	return f
}

// Types. A type is typed by a person and becomes part of a statement, so only
// a form that can be nothing else than a type is let through.

const ident = `[A-Za-z_][A-Za-z0-9_]*`

var (
	pgType = regexp.MustCompile(`(?i)^(` + strings.Join([]string{
		`double precision`,
		`(character|char|national character|nchar)( varying)?( ?\(\d+\))?`,
		`bit( varying)?( ?\(\d+\))?`,
		`time(stamp)?( ?\(\d\))?( with(out)? time zone)?`,
		`interval( (year|month|day|hour|minute|second|year to month|day to hour|day to minute|day to second|hour to minute|hour to second|minute to second))?( ?\(\d\))?`,
		`(` + ident + `|"([^"\x00]|"")+")(\.(` + ident + `|"([^"\x00]|"")+"))?( ?\( ?(` + ident + `|-?\d+)( ?, ?-?\d+)? ?\))?`,
	}, "|") + `)( ?\[\d*\])*$`)
	myType = regexp.MustCompile(`(?i)^(` + strings.Join([]string{
		`(tinyint|smallint|mediumint|int|integer|bigint)( ?\(\d+\))?( unsigned)?( zerofill)?`,
		`(decimal|numeric|dec|fixed|float|double|double precision|real)( ?\(\d+( ?, ?\d+)?\))?( unsigned)?( zerofill)?`,
		`(bit|binary|varbinary|blob|year|datetime|timestamp|time)( ?\(\d+\))?`,
		`(char|varchar|text|tinytext|mediumtext|longtext)( ?\(\d+\))?( character set ` + ident + `)?( collate ` + ident + `)?`,
		`(enum|set) ?\( ?'([^'\\\x00]|'')*'( ?, ?'([^'\\\x00]|'')*')* ?\)( character set ` + ident + `)?( collate ` + ident + `)?`,
		`(bool|boolean|date|json|tinyblob|mediumblob|longblob|serial|uuid|inet4|inet6|geometry|point|linestring|polygon|multipoint|multilinestring|multipolygon|geometrycollection|geomcollection)`,
		`vector( ?\(\d+\))?`,
	}, "|") + `)$`)
	liteType = regexp.MustCompile(`(?i)^` + ident + `( ` + ident + `){0,3}( ?\( ?\d+( ?, ?\d+)? ?\))?$`)
	// Words that would end a type and begin a rule of the column.
	notType = regexp.MustCompile(`(?i)\b(constraint|primary|not|null|unique|check|default|collate|references|generated|as|on)\b`)
)

func (d *lang) CheckType(s string) error {
	ok := len(s) <= 4000
	switch {
	case d.pg():
		ok = ok && pgType.MatchString(s)
	case d.my():
		ok = ok && myType.MatchString(s)
	default:
		ok = ok && (s == "" || liteType.MatchString(s) && !notType.MatchString(s))
	}
	if !ok {
		return fault.Invalid("type", "NOVA does not know this kind of value.")
	}
	return nil
}

func (d *lang) TypeFor(class string, length int) string {
	pick := func(pg, my, lite string) string {
		switch {
		case d.pg():
			return pg
		case d.my():
			return my
		}
		return lite
	}
	switch class {
	case db.Number:
		return pick("numeric", "decimal(38,10)", "NUMERIC")
	case db.Bool:
		return pick("boolean", "tinyint(1)", "INTEGER")
	case db.Time:
		return pick("timestamp with time zone", "datetime(6)", "TEXT")
	case db.Date:
		return pick("date", "date", "TEXT")
	case db.JSON:
		return pick("jsonb", "json", "TEXT")
	case db.Binary:
		return pick("bytea", "longblob", "BLOB")
	}
	// An index in MySQL needs a limit, and so does a short row.
	if d.my() && length > 0 && length <= 255 {
		return "varchar(255)"
	}
	return pick("text", "longtext", "TEXT")
}

// bare is a type of PostgreSQL without its length, so that a cast to it never
// cuts a value: numeric(10,2)[] → numeric[]. "character" alone would mean one
// letter, therefore it becomes bpchar.
func bare(t string) string {
	var b strings.Builder
	quoted, depth := false, 0
	for _, c := range t {
		switch {
		case c == '"':
			quoted = !quoted
		case !quoted && c == '(':
			depth++
			continue
		case !quoted && c == ')':
			depth--
			continue
		}
		if depth == 0 {
			b.WriteRune(c)
		}
	}
	s := b.String()
	base := strings.TrimRight(s, "[]")
	switch base {
	case "character":
		return "bpchar" + s[len(base):]
	case "bit":
		return "bit varying" + s[len(base):]
	}
	return s
}

// base is the first word of a type in small letters: decimal(10,2) → decimal.
func base(t string) string {
	t = strings.ToLower(t)
	if i := strings.IndexAny(t, " ("); i >= 0 {
		return t[:i]
	}
	return t
}

// Expressions: defaults and conditions. They are always written inside of
// parentheses, so it is enough that nothing in them can close these, hide the
// rest or end the statement.

func (d *lang) CheckExpression(s string) error {
	bad := func(why string) error { return fault.Invalid("text", why) }
	if strings.TrimSpace(s) == "" || len(s) > 20_000 || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return bad("Enter an expression.")
	}
	var open []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		two := ""
		if i+1 < len(s) {
			two = s[i : i+2]
		}
		switch {
		case c == '`' && d.pg() || c == '[' && !d.pg():
			// No quotation for this database, or one that hides others.
			return bad("This sign cannot be used here: " + string(c))
		case c == '\'' || c == '"' || c == '`':
			end := -1
			for j := i + 1; j < len(s); j++ {
				if s[j] != c {
					continue
				}
				// Whether \' ends a text depends on a setting; so it is refused.
				if s[j-1] == '\\' {
					return bad(`A backslash must not stand before a quotation mark.`)
				}
				if j+1 < len(s) && s[j+1] == c {
					j++
					continue
				}
				end = j
				break
			}
			if end < 0 {
				return bad("A quotation mark is not closed.")
			}
			i = end
		case c == ';':
			return bad("An expression must not contain a semicolon.")
		case two == "--" || two == "/*" || two == "*/" || c == '#' && !d.pg():
			return bad("An expression must not contain a comment.")
		case c == '$' || c == '?' && !d.pg():
			return bad("An expression must not contain placeholders.")
		case c == '\\':
			return bad("A backslash can only stand inside of a text.")
		case c == '(' || c == '[':
			open = append(open, c)
		case c == ')' || c == ']':
			want := byte('(')
			if c == ']' {
				want = '['
			}
			if len(open) == 0 || open[len(open)-1] != want {
				return bad("The parentheses do not match.")
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return bad("The parentheses do not match.")
	}
	return nil
}

var (
	textLiteral = regexp.MustCompile(`^'([^'\\]|'')*'$`)
	keyword     = regexp.MustCompile(`(?i)^(null|true|false|current_date|current_time|current_timestamp(\(\d?\))?)$`)
	myNow       = regexp.MustCompile(`(?i)^(current_timestamp|now|localtimestamp)(\(\d?\))?( on update (current_timestamp|now)(\(\d?\))?)?$`)
)

// fixed tells whether an expression is a constant of the statement: then no
// database has to compute it for every row.
func fixed(s string) bool {
	s = strings.TrimSpace(s)
	return plainNumber.MatchString(s) || textLiteral.MatchString(s) || keyword.MatchString(s)
}

// expression writes a default. Constants stand alone, because MySQL and SQLite
// treat anything in parentheses as something to compute.
func (d *lang) expression(s string) (string, error) {
	if err := d.CheckExpression(s); err != nil {
		return "", err
	}
	s = strings.TrimSpace(s)
	if fixed(s) || d.my() && myNow.MatchString(s) {
		return s, nil
	}
	return "(" + s + ")", nil
}

// find gives a column of the table or refuses the name.
func (t *Table) find(name string) (Column, error) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, nil
		}
	}
	return Column{}, fault.Invalid("column", fmt.Sprintf("The table has no column %q.", name)).With("column", name)
}

func (t *Table) isKey(name string) bool { return slices.Contains(t.Unique, name) }

// long columns may hold values that are too large to be fetched for a page.
func (d *lang) long(c Column) bool {
	switch b := base(c.Type); {
	case d.pg():
		return c.Length == 0 && (b == "text" || strings.HasPrefix(b, "character") && !strings.Contains(c.Type, "(")) || b == "bytea" || c.Class == db.JSON
	case d.my():
		return strings.HasSuffix(b, "text") || strings.HasSuffix(b, "blob") || c.Class == db.JSON
	default:
		return c.Class != db.Number && c.Class != db.Bool
	}
}

func query30(sql string) db.Query { return db.Query{SQL: sql, TimeoutMs: asking} }
