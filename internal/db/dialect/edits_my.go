package dialect

import (
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// The way is always written into the statement. If the database cannot go it,
// it refuses, instead of quietly copying the table while everybody waits.
const (
	instant = ", ALGORITHM=INSTANT"
	inplace = ", ALGORITHM=INPLACE, LOCK=NONE"
	copying = ", ALGORITHM=COPY, LOCK=SHARED"
)

// since tells whether the database is at least of this version.
func (d *lang) since(mysql, maria int) bool {
	if d.maria() {
		return d.num >= maria
	}
	return d.num >= mysql
}

// alter adds a step that nobody has to wait for, unless how says otherwise.
func (p *plan) alter(sql, how, undo string, s Step) {
	s.Statement, s.Outside, s.Undo = plain("ALTER TABLE "+p.table()+" "+sql+how), true, undo
	if undo != "" {
		s.Undo = "ALTER TABLE " + p.table() + " " + undo
	}
	s.Blocks = "nothing"
	if how == copying {
		s.Blocks, s.Reads, s.Rewrites = "writing", true, true
	}
	if s.Reads || s.Rewrites {
		s.Bytes = p.data()
		if s.Rewrites && p.t.Bytes > 0 { // indexes are written as well
			s.Bytes = p.t.Bytes
		}
	}
	p.add(s)
}

func letterBytes(collation string) int {
	switch s, _, _ := strings.Cut(collation, "_"); s {
	case "latin1", "latin2", "latin5", "latin7", "ascii", "binary", "cp1250", "cp1251", "cp1252", "koi8r", "koi8u":
		return 1
	case "utf8", "utf8mb3":
		return 3
	}
	return 4
}

// myKeeps tells which way a change of a type can go: instant, inplace or copying.
func myKeeps(c Column, to string) string {
	a, x := sized(c.Type)
	b, y := sized(to)
	switch {
	case strings.EqualFold(c.Type, to):
		return inplace
	case a == "character varying" && b == a && len(x) == 1 && len(y) == 1 && x[0] <= y[0]:
		// The length of a value takes one byte up to 255 and two above.
		n := letterBytes(c.Collation)
		if (x[0]*n > 255) == (y[0]*n > 255) {
			return inplace
		}
	case base(c.Type) == "enum" && base(to) == "enum":
		old, now := options(c.Type), options(to)
		if len(now) >= len(old) && slices.Equal(old, now[:len(old)]) && (len(old) > 255) == (len(now) > 255) {
			return instant
		}
	}
	return copying
}

func (p *plan) my(e Edit) error {
	d := p.d
	q := d.q(e.Name)
	updates := func(s string) bool { return strings.Contains(strings.ToLower(s), " on update ") }
	// modify writes the whole column anew, as MySQL wants it.
	modify := func(c Column) string { return "MODIFY COLUMN " + d.define(c) }
	c := p.column(e.Name)
	if c != nil && c.Computed && e.Do != "drop-column" && e.Do != "rename-column" {
		return fault.Invalid("name", "Computed columns can only be changed in the query window.")
	}
	switch e.Do {
	case "create-table":
		p.create(e)

	case "drop-table":
		word, undo := "TABLE", ""
		if p.t.Kind == "view" {
			word, undo = "VIEW", "CREATE VIEW "+p.table()+" AS "+p.t.Text
		}
		s := Step{Statement: plain("DROP " + word + " " + p.table()), Outside: true, Blocks: "everything", Removes: undo == "", Undo: undo}
		if word == "TABLE" && p.t.Rebuild && !p.moved {
			s.Undo = p.t.Text
		}
		p.add(s)

	case "rename-table":
		to := Name{p.n.Schema, e.To}
		p.add(Step{Statement: plain("RENAME TABLE " + p.table() + " TO " + d.n(to)), Outside: true, Blocks: "everything", Undo: "RENAME TABLE " + d.n(to) + " TO " + p.table()})
		p.n, p.moved = to, true

	case "add-column":
		c := *e.Column
		fill := e.Fill != nil && !e.Fill.Null
		if b := base(c.Type); fill && !d.maria() && (strings.HasSuffix(b, "text") || strings.HasSuffix(b, "blob") || b == "json") {
			return fault.Invalid("fill", "MySQL cannot give a column of this kind a value for all rows. Add it with empty values allowed, and fill it afterwards.")
		}
		f := c
		if fill {
			f.HasDefault, f.Default = false, ""
		}
		how := instant
		if !d.since(80012, 100302) || f.Counting || f.HasDefault && !fixed(f.Default) {
			how = copying
		}
		sql := "ADD COLUMN " + d.define(f)
		if fill {
			sql += " DEFAULT " + d.constant(*e.Fill)
		}
		undo := "DROP COLUMN " + d.q(c.Name)
		p.alter(sql, how, undo, Step{})
		if fill {
			after := "ALTER COLUMN " + d.q(c.Name) + " DROP DEFAULT"
			if c.HasDefault {
				x, _ := d.expression(c.Default)
				after = "ALTER COLUMN " + d.q(c.Name) + " SET DEFAULT " + x
			}
			p.alter(after, instant, "", Step{})
		}
		p.t.Columns = append(p.t.Columns, c)

	case "drop-column":
		how, s := instant, Step{Removes: true}
		indexed := slices.ContainsFunc(p.t.Indexes, func(x Index) bool {
			return slices.ContainsFunc(x.Columns, func(c string) bool {
				return c == e.Name || strings.HasPrefix(c, q+"(") || strings.HasPrefix(c, "(") && strings.Contains(c, q)
			})
		})
		if !d.since(80029, 100400) || indexed {
			how, s.Rewrites, s.Reads = inplace, true, true
		}
		undo := ""
		if p.returns(*c) {
			undo, s.UndoLast = p.myColumn(*c)
		}
		sql := "DROP COLUMN " + q
		// MariaDB refuses to take a column out of a unique index of several: the
		// rest might not be unique. The index then has to go as a whole.
		whole := func(x Index) bool {
			return d.maria() && x.Unique && len(x.Columns) > 1 && slices.Contains(x.Columns, e.Name)
		}
		for _, x := range p.t.Indexes {
			if whole(x) {
				if sql += ", DROP INDEX " + d.q(x.Name); x.Primary {
					how = copying
				}
			}
		}
		p.t.Indexes = slices.DeleteFunc(p.t.Indexes, whole)
		p.alter(sql, how, undo, s)
		p.forget(e.Name)

	case "rename-column":
		p.alter("RENAME COLUMN "+q+" TO "+d.q(e.To), inplace, "RENAME COLUMN "+d.q(e.To)+" TO "+q, Step{})
		p.rename(e.Name, e.To)

	case "change-type":
		old, now := *c, *c
		now.Type = e.Column.Type
		if myClass(now.Type) != db.Text {
			now.Collation = ""
		}
		p.alter(modify(now), myKeeps(old, now.Type), modify(old), Step{Removes: loses(old.Type, now.Type)})
		*c = now

	case "set-default", "drop-default":
		old, now := *c, *c
		now.Default, now.HasDefault = "", false
		if e.Do == "set-default" {
			now.Default, _ = d.expression(e.Text)
			now.HasDefault = true
		} else if !old.HasDefault {
			return fault.Invalid("name", "This column has no default that could be removed.")
		}
		say := func(c Column) string {
			if !c.HasDefault {
				if c.Nullable { // DROP DEFAULT would leave a column that must be named
					return "ALTER COLUMN " + q + " SET DEFAULT NULL"
				}
				return "ALTER COLUMN " + q + " DROP DEFAULT"
			}
			x, _ := d.expression(c.Default)
			return "ALTER COLUMN " + q + " SET DEFAULT " + x
		}
		if updates(old.Default) || updates(now.Default) || base(c.Type) == "timestamp" || base(c.Type) == "datetime" {
			p.alter(modify(now), inplace, modify(old), Step{})
		} else {
			p.alter(say(now), instant, say(old), Step{})
		}
		*c = now

	case "require", "allow-empty":
		if e.Fill != nil {
			p.fill(e)
		}
		old, now := *c, *c
		now.Nullable = e.Do == "allow-empty"
		if !now.Nullable && strings.EqualFold(now.Default, "NULL") {
			now.Default, now.HasDefault = "", false
		}
		p.alter(modify(now), inplace, modify(old), Step{Rewrites: true, Reads: true})
		*c = now

	case "comment":
		if c != nil {
			old, now := *c, *c
			now.Comment = e.Text
			p.alter(modify(now), inplace, modify(old), Step{})
			*c = now
			break
		}
		p.alter("COMMENT = "+d.literal(e.Text), inplace, "COMMENT = "+d.literal(p.t.Comment), Step{})
		p.t.Comment = e.Text

	case "add-index":
		if e.Kind == "primary" {
			p.alter("ADD PRIMARY KEY ("+d.qs(e.On)+")", inplace, "DROP PRIMARY KEY", Step{Rewrites: true, Reads: true})
			p.keys(e.On)
			p.t.Indexes = append(p.t.Indexes, Index{Name: "PRIMARY", Columns: e.On, Unique: true, Primary: true, Rule: true, Kind: "btree"})
			break
		}
		word, how := "INDEX", inplace
		switch {
		case e.Kind == "fulltext", e.Kind == "spatial":
			word, how = strings.ToUpper(e.Kind)+" INDEX", ", ALGORITHM=INPLACE, LOCK=SHARED"
		case e.Unique:
			word = "UNIQUE INDEX"
		}
		var on []string
		for _, n := range e.On {
			s := d.q(n)
			if c := p.column(n); e.Kind == "btree" && d.long(*c) {
				if e.Unique {
					return fault.Invalid("on", "MySQL cannot keep long texts unique. Give the column a kind with a length first.")
				}
				s += "(191)" // only the beginning fits into an index
			}
			on = append(on, s)
		}
		x, undo := Index{Name: e.Name, Columns: e.On, Unique: e.Unique, Kind: e.Kind}, "DROP INDEX "+q
		sql := "ADD " + word + " " + q + " (" + strings.Join(on, ", ") + ")"
		for _, r := range p.t.From {
			// An index that was made for a relation is not needed beside this one.
			// The database would mostly remove it without a word, and then the new
			// one could not be taken away again.
			if own := p.index(r.Name); own != nil && !own.Unique && slices.Equal(own.Columns, r.Columns) && x.leads(r.Columns) {
				sql, undo = sql+", DROP INDEX "+d.q(own.Name), undo+", ADD "+p.myIndex(*own)
				p.t.Indexes = slices.DeleteFunc(p.t.Indexes, func(i Index) bool { return i.Name == r.Name })
			}
		}
		p.alter(sql, how, undo, Step{Reads: true})
		if how != inplace {
			p.steps[len(p.steps)-1].Blocks = "writing"
		}
		p.t.Indexes = append(p.t.Indexes, x)

	case "drop-index":
		x := *p.index(e.Name)
		if x.Primary {
			p.alter("DROP PRIMARY KEY", copying, "ADD "+p.myIndex(x), Step{})
			p.keys(nil)
		} else {
			p.alter("DROP INDEX "+q, inplace, "ADD "+p.myIndex(x), Step{})
		}
		p.t.Indexes = slices.DeleteFunc(p.t.Indexes, func(i Index) bool { return i.Name == e.Name })

	case "add-relation":
		r := Relation{Name: e.Name, Table: p.n, Columns: e.On, Target: e.Target.Target, TargetColumns: e.Target.TargetColumns, OnDelete: e.Target.OnDelete, OnUpdate: e.Target.OnUpdate}
		if r.OnDelete == "default" || r.OnUpdate == "default" {
			return fault.Invalid("target", "MySQL does not know this behaviour of a relation.")
		}
		undo := "DROP FOREIGN KEY " + q
		if !slices.ContainsFunc(p.t.Indexes, func(x Index) bool { return x.leads(e.On) }) {
			undo += ", DROP INDEX " + q // the database makes one by itself
			p.t.Indexes = append(p.t.Indexes, Index{Name: e.Name, Columns: e.On, Kind: "btree"})
		}
		// Without copying MySQL would not look at the present rows.
		p.alter("ADD "+d.relation(r), copying, undo, Step{})
		p.t.From = append(p.t.From, r)

	case "drop-relation":
		i := slices.IndexFunc(p.t.From, func(r Relation) bool { return r.Name == e.Name })
		p.alter("DROP FOREIGN KEY "+q, inplace, "ADD "+d.relation(p.t.From[i]), Step{})
		p.t.From = slices.Delete(p.t.From, i, i+1)

	case "add-check", "drop-check":
		if !d.since(80016, 0) {
			return fault.Invalid("do", "This version of MySQL ignores such rules.")
		}
		text := e.Text
		i := slices.IndexFunc(p.t.Checks, func(r Rule) bool { return r.Name == e.Name })
		drop := "DROP CHECK " + q
		if d.maria() {
			drop = "DROP CONSTRAINT " + q
		}
		if e.Do == "drop-check" {
			text = p.t.Checks[i].Text
		}
		add := "ADD CONSTRAINT " + q + " CHECK (" + text + ")"
		if e.Do == "add-check" {
			p.alter(add, copying, drop, Step{})
			p.t.Checks = append(p.t.Checks, Rule{e.Name, text})
		} else {
			p.alter(drop, inplace, add, Step{})
			p.t.Checks = slices.Delete(p.t.Checks, i, i+1)
		}
	}
	return nil
}

// myIndex writes an index as it is in the statement of the table.
func (p *plan) myIndex(x Index) string {
	if x.Text != "" && !p.moved {
		return x.Text
	}
	var on []string
	for _, n := range x.Columns {
		if p.column(n) != nil {
			n = p.d.q(n)
		}
		on = append(on, n)
	}
	l := " (" + strings.Join(on, ", ") + ")"
	switch {
	case x.Primary:
		return "PRIMARY KEY" + l
	case x.Kind == "fulltext" || x.Kind == "spatial":
		return strings.ToUpper(x.Kind) + " INDEX " + p.d.q(x.Name) + l
	case x.Unique:
		return "UNIQUE INDEX " + p.d.q(x.Name) + l
	}
	return "INDEX " + p.d.q(x.Name) + l
}

// myColumn writes the way back for a removed column, at its old place. MySQL
// takes it out of its indexes; one that has other columns stays with those.
func (p *plan) myColumn(c Column) (undo string, last []string) {
	d, alter := p.d, "ALTER TABLE "+p.table()+" "
	f := c
	if !c.Nullable && !c.HasDefault { // the rows have no value yet
		f.Nullable = true
		last = append(last, alter+"MODIFY COLUMN "+d.define(c))
	}
	place := " FIRST"
	for i, o := range p.t.Columns {
		if o.Name == c.Name && i > 0 {
			place = " AFTER " + d.q(p.t.Columns[i-1].Name)
		}
	}
	for _, x := range p.t.Indexes {
		if !mentions(x.Text, c.Name) && !slices.Contains(x.Columns, c.Name) {
			continue
		}
		s := "ADD " + p.myIndex(x)
		if len(x.Columns) > 1 && !(d.maria() && x.Unique) { // there it is gone, see drop-column
			s = "DROP INDEX " + d.q(x.Name) + ", " + s
		}
		last = append(last, alter+s)
	}
	for _, r := range p.t.Checks {
		if mentions(r.Text, c.Name) {
			last = append(last, alter+"ADD CONSTRAINT "+d.q(r.Name)+" CHECK ("+r.Text+")")
		}
	}
	return "ADD COLUMN " + d.define(f) + place, last
}
