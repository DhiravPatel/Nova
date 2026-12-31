package dialect

import (
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// begin opens a part. A change needs the table alone for a moment. While it
// waits for that, everybody else would wait behind it; so it gives up after
// three seconds, and one tries again later.
func (p *plan) begin() {
	if n := len(p.steps); n > 0 && p.steps[n-1].Part == p.part && !p.steps[n-1].Outside {
		return
	}
	p.part++
	p.add(Step{Statement: plain("SET LOCAL lock_timeout = '3s'"), Blocks: "nothing"})
}

// next ends a part, so that its lock is given back before the next one.
func (p *plan) next() { p.part++; p.begin() }

// alone runs a step outside of any part.
func (p *plan) alone(s Step) {
	p.part++
	s.Outside = true
	p.add(s)
}

// Functions that give every row another value, or that may do so, make
// PostgreSQL write the table anew. These are known not to.
var steady = []string{"now()", "current_timestamp", "current_date", "current_time", "localtimestamp", "localtime", "current_user", "session_user", "transaction_timestamp()", "statement_timestamp()"}

func pgSteady(expression string) bool {
	s := strings.ToLower(strings.TrimSpace(expression))
	if fixed(s) || slices.Contains(steady, s) {
		return true
	}
	// 'x'::type and nothing else
	l, t, ok := strings.Cut(s, "::")
	return ok && fixed(l) && pgType.MatchString(strings.TrimSpace(t))
}

// pgKeeps tells whether PostgreSQL can change a type in the catalogue alone.
func pgKeeps(from, to string) bool {
	a, x := sized(from)
	b, y := sized(to)
	open := a == "text" || a == "character varying"
	switch {
	case open && (b == "text" || b == "character varying"):
		return len(y) == 0 || a == b && len(x) == 1 && x[0] <= y[0]
	case a != b || strings.Contains(from, "["):
		return a == b && slices.Equal(x, y)
	case a == "numeric":
		return len(y) == 0 || len(x) > 0 && x[0] <= y[0] && scale(x) == scale(y)
	case a == "bit varying" || strings.HasPrefix(a, "time"):
		return len(y) == 0 || len(x) == 1 && x[0] <= y[0]
	}
	return slices.Equal(x, y)
}

func (p *plan) pg(e Edit) error {
	d := p.d
	alter := "ALTER TABLE " + p.table() + " "
	column := ""
	if e.Name != "" {
		column = "ALTER COLUMN " + d.q(e.Name) + " "
	}
	small := !p.large()
	// rule adds a rule in two parts: from now on, and then for present rows,
	// during which everybody can go on.
	rule := func(name, text, blocks string) {
		undo := alter + "DROP CONSTRAINT " + d.q(name)
		if small || strings.Contains(text, "FOREIGN KEY") && p.t.Kind == "partitioned" && d.num < 180000 {
			p.add(Step{Statement: plain(alter + "ADD " + text), Blocks: blocks, Reads: true, Bytes: p.data(), Undo: undo})
			return
		}
		p.add(Step{Statement: plain(alter + "ADD " + text + " NOT VALID"), Blocks: blocks, Undo: undo})
		p.next()
		p.add(Step{Statement: plain(alter + "VALIDATE CONSTRAINT " + d.q(name)), Blocks: "nothing", Reads: true, Bytes: p.data()})
		p.part++
	}
	if e.Do != "add-index" && e.Do != "drop-index" || small {
		p.begin()
	}
	switch e.Do {
	case "create-table":
		p.create(e)

	case "drop-table":
		word := map[string]string{"view": "VIEW", "materialized": "MATERIALIZED VIEW", "foreign": "FOREIGN TABLE"}[p.t.Kind]
		undo := ""
		if word == "VIEW" || word == "MATERIALIZED VIEW" {
			undo = "CREATE " + word + " " + p.table() + " AS " + strings.TrimSuffix(strings.TrimSpace(p.t.Text), ";")
		}
		if word == "" {
			word = "TABLE"
		}
		s := Step{Statement: plain("DROP " + word + " " + p.table()), Blocks: "everything", Removes: undo == "", Undo: undo}
		if word == "TABLE" && p.t.Rebuild && !p.moved {
			s.Undo, s.UndoLast = p.pgAgain()
		}
		p.add(s)

	case "rename-table":
		to := Name{p.n.Schema, e.To}
		p.quick(alter+"RENAME TO "+d.q(e.To), "ALTER TABLE "+d.n(to)+" RENAME TO "+d.q(p.n.Name))
		p.n, p.moved = to, true

	case "add-column":
		c := *e.Column
		undo := alter + "DROP COLUMN " + d.q(c.Name)
		fill := e.Fill != nil && !e.Fill.Null
		if fill {
			// A constant default reaches the present rows without writing them.
			f := c
			f.HasDefault, f.Default = false, ""
			p.add(Step{Statement: plain(alter + "ADD COLUMN " + d.define(f) + " DEFAULT " + d.constant(*e.Fill)), Blocks: "everything", Undo: undo})
			if c.HasDefault {
				x, _ := d.expression(c.Default)
				p.quick(alter+"ALTER COLUMN "+d.q(c.Name)+" SET DEFAULT "+x, alter+"ALTER COLUMN "+d.q(c.Name)+" DROP DEFAULT")
			} else {
				p.quick(alter+"ALTER COLUMN "+d.q(c.Name)+" DROP DEFAULT", "")
			}
		} else {
			anew := c.Counting || strings.Contains(strings.ToLower(c.Type), "serial") || c.HasDefault && !pgSteady(c.Default)
			s := Step{Statement: plain(alter + "ADD COLUMN " + d.define(c)), Blocks: "everything", Rewrites: anew, Undo: undo}
			if anew {
				s.Bytes = p.data()
			}
			p.add(s)
		}
		if c.Comment != "" {
			p.quick("COMMENT ON COLUMN "+p.table()+"."+d.q(c.Name)+" IS "+d.literal(c.Comment), "")
		}
		p.t.Columns = append(p.t.Columns, c)

	case "drop-column":
		s := Step{Statement: plain(alter + "DROP COLUMN " + d.q(e.Name)), Blocks: "everything", Removes: true}
		if p.returns(*p.column(e.Name)) {
			s.Undo, s.UndoLast = p.pgColumn(*p.column(e.Name))
		}
		p.add(s)
		p.forget(e.Name)

	case "rename-column":
		p.quick(alter+"RENAME COLUMN "+d.q(e.Name)+" TO "+d.q(e.To), alter+"RENAME COLUMN "+d.q(e.To)+" TO "+d.q(e.Name))
		p.rename(e.Name, e.To)

	case "change-type":
		c := p.column(e.Name)
		change := func(from, to string) string {
			s := column + "TYPE " + to
			if b, _ := sized(to); c.Collation != "" && (b == "text" || strings.HasPrefix(b, "character")) {
				s += " COLLATE " + c.Collation
			}
			// The cast leaves out the length: then a value that is too long is
			// refused, while a cast to varchar(3) would cut it silently.
			s += " USING " + d.q(c.Name) + "::" + bare(to)
			if c.Default == "" || c.Counting || c.Computed || pgKeeps(from, to) {
				return alter + s
			}
			// A default has its own kind and does not follow by itself.
			return alter + column + "DROP DEFAULT, " + s + ", " + column + "SET DEFAULT (" + c.Default + ")::" + bare(to)
		}
		to := e.Column.Type
		keeps := pgKeeps(c.Type, to)
		s := Step{Statement: plain(change(c.Type, to)), Blocks: "everything", Rewrites: !keeps, Removes: loses(c.Type, to), Undo: change(to, c.Type)}
		if !keeps {
			s.Bytes = p.data()
		}
		p.add(s)
		c.Type = to

	case "set-default", "drop-default":
		c := p.column(e.Name)
		undo := alter + column + "DROP DEFAULT"
		if c.Default != "" {
			undo = alter + column + "SET DEFAULT " + c.Default
		}
		if e.Do == "drop-default" {
			if c.Default == "" {
				return fault.Invalid("name", "This column has no default that could be removed.")
			}
			p.quick(alter+column+"DROP DEFAULT", undo)
			c.Default, c.HasDefault = "", false
			break
		}
		x, _ := d.expression(e.Text)
		p.quick(alter+column+"SET DEFAULT "+x, undo)
		c.Default, c.HasDefault = x, true

	case "require":
		if e.Fill != nil {
			p.fill(e)
			if !small {
				p.next()
			}
		}
		undo := alter + column + "DROP NOT NULL"
		if small {
			p.add(Step{Statement: plain(alter + column + "SET NOT NULL"), Blocks: "everything", Reads: true, Bytes: p.data(), Undo: undo})
		} else {
			// With a proven rule PostgreSQL does not read the table again.
			name := d.name(p.n.Name, []string{e.Name}, "required")
			text := "CONSTRAINT " + d.q(name) + " CHECK (" + d.q(e.Name) + " IS NOT NULL)"
			rule(name, text, "everything")
			p.begin()
			p.quick(alter+column+"SET NOT NULL", undo)
			p.quick(alter+"DROP CONSTRAINT "+d.q(name), alter+"ADD "+text+" NOT VALID")
		}
		p.column(e.Name).Nullable = false

	case "allow-empty":
		p.quick(alter+column+"DROP NOT NULL", alter+column+"SET NOT NULL")
		p.column(e.Name).Nullable = true

	case "comment":
		what, old := map[string]string{"view": "VIEW", "materialized": "MATERIALIZED VIEW", "foreign": "FOREIGN TABLE"}[p.t.Kind]+" "+p.table(), p.t.Comment
		if what[0] == ' ' {
			what = "TABLE" + what
		}
		if c := p.column(e.Name); c != nil {
			what, old = "COLUMN "+p.table()+"."+d.q(e.Name), c.Comment
			c.Comment = e.Text
		} else {
			p.t.Comment = e.Text
		}
		say := func(s string) string {
			if s == "" {
				return "COMMENT ON " + what + " IS NULL"
			}
			return "COMMENT ON " + what + " IS " + d.literal(s)
		}
		p.add(Step{Statement: plain(say(e.Text)), Blocks: "nothing", Undo: say(old)})

	case "add-index":
		if e.Kind == "primary" {
			p.begin()
			p.add(Step{Statement: plain(alter + "ADD CONSTRAINT " + d.q(e.Name) + " PRIMARY KEY (" + d.qs(e.On) + ")"), Blocks: "everything", Reads: true, Bytes: p.data(), Undo: alter + "DROP CONSTRAINT " + d.q(e.Name)})
			p.keys(e.On)
			break
		}
		unique, where := "", ""
		if e.Unique {
			unique = "UNIQUE "
		}
		if e.Text != "" {
			where = " WHERE (" + e.Text + ")"
		}
		name := d.n(Name{p.n.Schema, e.Name})
		gentle := !small && p.t.Kind != "partitioned"
		how := ""
		if gentle {
			how = "CONCURRENTLY "
		}
		s := Step{Statement: plain("CREATE " + unique + "INDEX " + how + d.q(e.Name) + " ON " + p.table() + " USING " + e.Kind + " (" + d.qs(e.On) + ")" + where), Blocks: "writing", Reads: true, Bytes: p.data(), Undo: "DROP INDEX " + how + name}
		if gentle {
			// If it fails, a useless index stays behind.
			s.Blocks, s.OnFail = "nothing", "DROP INDEX CONCURRENTLY IF EXISTS "+name
			p.alone(s)
		} else {
			p.begin()
			p.add(s)
		}
		p.t.Indexes = append(p.t.Indexes, Index{Name: e.Name, Columns: e.On, Unique: e.Unique, Kind: e.Kind, Where: e.Text, Text: s.SQL})

	case "drop-index":
		x := *p.index(e.Name)
		name := d.n(Name{p.n.Schema, e.Name})
		switch {
		case x.Rule:
			undo := ""
			if x.Kind == "btree" && x.Where == "" && !slices.ContainsFunc(x.Columns, func(c string) bool { return p.column(c) == nil }) {
				word := " UNIQUE ("
				if x.Primary {
					word = " PRIMARY KEY ("
				}
				undo = alter + "ADD CONSTRAINT " + d.q(x.Name) + word + d.qs(x.Columns) + ")"
			}
			p.begin()
			p.quick(alter+"DROP CONSTRAINT "+d.q(x.Name), undo)
			if x.Primary {
				p.keys(nil)
			}
		case small || p.t.Kind == "partitioned":
			p.begin()
			p.quick("DROP INDEX "+name, x.Text)
		default:
			// The word belongs behind INDEX, wherever the name says the same.
			undo := strings.Replace(x.Text, "INDEX ", "INDEX CONCURRENTLY ", 1)
			if strings.Contains(x.Text, "INDEX CONCURRENTLY ") {
				undo = x.Text
			}
			p.alone(Step{Statement: plain("DROP INDEX CONCURRENTLY " + name), Blocks: "nothing", Undo: undo})
		}
		p.t.Indexes = slices.DeleteFunc(p.t.Indexes, func(i Index) bool { return i.Name == e.Name })

	case "add-relation":
		r := Relation{Name: e.Name, Table: p.n, Columns: e.On, Target: e.Target.Target, TargetColumns: e.Target.TargetColumns, OnDelete: e.Target.OnDelete, OnUpdate: e.Target.OnUpdate}
		rule(e.Name, d.relation(r), "writing")
		p.t.From = append(p.t.From, r)

	case "drop-relation":
		i := slices.IndexFunc(p.t.From, func(r Relation) bool { return r.Name == e.Name })
		p.quick(alter+"DROP CONSTRAINT "+d.q(e.Name), alter+"ADD "+d.relation(p.t.From[i]))
		p.t.From = slices.Delete(p.t.From, i, i+1)

	case "add-check":
		rule(e.Name, "CONSTRAINT "+d.q(e.Name)+" CHECK ("+e.Text+")", "everything")
		p.t.Checks = append(p.t.Checks, Rule{e.Name, e.Text})

	case "drop-check":
		i := slices.IndexFunc(p.t.Checks, func(r Rule) bool { return r.Name == e.Name })
		p.quick(alter+"DROP CONSTRAINT "+d.q(e.Name), alter+"ADD CONSTRAINT "+d.q(e.Name)+" CHECK ("+p.t.Checks[i].Text+")")
		p.t.Checks = slices.Delete(p.t.Checks, i, i+1)
	}
	return nil
}

// returns tells whether the content of a column can be written back: the rows
// have to be found by a key that stays, and the column has to take values.
func (p *plan) returns(c Column) bool {
	return !p.moved && !c.Computed && !c.Counting && len(p.t.Unique) > 0 && !p.t.isKey(c.Name)
}

// pgColumn writes the way back for a removed column. PostgreSQL removes with
// it every index and rule that speaks of it.
func (p *plan) pgColumn(c Column) (undo string, last []string) {
	d, alter := p.d, "ALTER TABLE "+p.table()+" "
	f := c
	if !c.Nullable && !c.HasDefault { // the rows have no value yet
		f.Nullable = true
		last = append(last, alter+"ALTER COLUMN "+d.q(c.Name)+" SET NOT NULL")
	}
	if c.Comment != "" {
		last = append(last, "COMMENT ON COLUMN "+p.table()+"."+d.q(c.Name)+" IS "+d.literal(c.Comment))
	}
	for _, x := range p.t.Indexes {
		if mentions(x.Text, c.Name) {
			last = append(last, p.pgIndex(x))
		}
	}
	for _, r := range p.t.Checks {
		if mentions(r.Text, c.Name) {
			last = append(last, alter+"ADD CONSTRAINT "+d.q(r.Name)+" CHECK ("+r.Text+")")
		}
	}
	for _, r := range p.t.From {
		if slices.Contains(r.Columns, c.Name) {
			last = append(last, alter+"ADD "+d.relation(r))
		}
	}
	return alter + "ADD COLUMN " + d.define(f), last
}

// pgIndex makes an index again, or the rule that it belongs to.
func (p *plan) pgIndex(x Index) string {
	if !x.Rule {
		return x.Text
	}
	word := " UNIQUE ("
	if x.Primary {
		word = " PRIMARY KEY ("
	}
	return "ALTER TABLE " + p.table() + " ADD CONSTRAINT " + p.d.q(x.Name) + word + p.d.qs(x.Columns) + ")"
}

// pgAgain makes a whole table again. The rows come between undo and last.
func (p *plan) pgAgain() (undo string, last []string) {
	d, alter := p.d, "ALTER TABLE "+p.table()+" "
	var l []string
	for _, c := range p.t.Columns {
		if c.Counting && c.HasDefault && c.Default != "" { // its own counter went with the table
			serial := map[string]string{"smallint": "smallserial", "integer": "serial", "bigint": "bigserial"}[c.Type]
			if serial == "" {
				return "", nil
			}
			c.Type, c.Default, c.HasDefault, c.Counting = serial, "", false, false
		} else if c.Counting {
			c.HasDefault = false
		}
		l = append(l, d.define(c))
	}
	for _, r := range p.t.Checks {
		l = append(l, "CONSTRAINT "+d.q(r.Name)+" CHECK ("+r.Text+")")
	}
	undo = "CREATE TABLE " + p.table() + " (\n  " + strings.Join(l, ",\n  ") + "\n)"
	for _, x := range p.t.Indexes {
		last = append(last, p.pgIndex(x))
	}
	for _, r := range p.t.From {
		last = append(last, alter+"ADD "+d.relation(r))
	}
	if p.t.Comment != "" {
		last = append(last, "COMMENT ON TABLE "+p.table()+" IS "+d.literal(p.t.Comment))
	}
	for _, c := range p.t.Columns {
		if c.Counting { // goes on behind the largest number
			last = append(last, "SELECT pg_catalog.setval(pg_catalog.pg_get_serial_sequence("+d.literal(p.table())+", "+d.literal(c.Name)+"), coalesce((SELECT max("+d.q(c.Name)+") FROM "+p.table()+"), 1), EXISTS (SELECT 1 FROM "+p.table()+"))")
		}
		if c.Comment != "" {
			last = append(last, "COMMENT ON COLUMN "+p.table()+"."+d.q(c.Name)+" IS "+d.literal(c.Comment))
		}
	}
	for _, g := range p.t.Triggers {
		last = append(last, g.Text)
	}
	return undo, append(last, p.t.Keep...)
}

// fill gives the present rows a value before a column begins to require one.
func (p *plan) fill(e Edit) {
	c := *p.column(e.Name)
	w := p.d.text("UPDATE ", p.table(), " SET ", p.d.q(e.Name), " = ").value(*e.Fill, form{number: c.Class == db.Number}).add(" WHERE ", p.d.q(e.Name), " IS NULL")
	p.add(Step{Statement: w.done(), Outside: p.d.my(), Blocks: "writing", Reads: true, Bytes: p.data()})
}

// keys sets the primary key of the table as it will be.
func (p *plan) keys(l []string) {
	for i := range p.t.Columns {
		c := &p.t.Columns[i]
		c.Key = slices.Index(l, c.Name) + 1
		if c.Key > 0 {
			c.Nullable = false
		}
	}
}
