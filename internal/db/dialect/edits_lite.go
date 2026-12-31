package dialect

import (
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// SQLite renames, adds simple columns and makes indexes by itself. For the
// rest the table is written anew in the order that its manual prescribes:
// a new table, all rows, the old one away, the new one gets the name, then
// indexes and triggers again. Several edits share one such writing. All of it
// is one step, which counts as a whole or not at all.

type liteWork struct {
	def  liteDef
	from map[string]source // where a new column takes its values from
	any  bool
	loss bool
	drop []string // indexes that go with a column
	off  bool     // the checks of relations are off
	to   string   // the new name of the table
}

type source struct {
	old  string // name of the column before, empty for a new one
	fill *db.Cell
}

func (p *plan) liteBegin() error {
	if p.lite != nil {
		return nil
	}
	def, err := readLite(p.t.Text)
	if err != nil {
		return err
	}
	p.lite = &liteWork{def: def, from: map[string]source{}}
	for _, c := range def.columns {
		p.lite.from[c.name] = source{old: c.name}
	}
	return nil
}

func (w *liteWork) column(name string) *liteColumn {
	for i := range w.def.columns {
		if w.def.columns[i].name == name {
			return &w.def.columns[i]
		}
	}
	return nil
}

func (c *liteColumn) without(kinds ...string) []liteRule {
	return slices.DeleteFunc(slices.Clone(c.rules), func(r liteRule) bool { return slices.Contains(kinds, r.kind) })
}

// ruleOn tells whether a rule of the table speaks of a column.
func (r liteRule) on(column string) bool { return mentions(r.text, column) }

// listed are the columns in the first parentheses of a rule.
func (r liteRule) listed() []string {
	var l []string
	for _, x := range split(liteTokens(r.inner())) {
		if len(x) > 0 {
			l = append(l, x[0].word)
		}
	}
	return l
}

func sameNames(a, b []string) bool {
	return slices.EqualFunc(a, b, strings.EqualFold)
}

func (p *plan) liteEdit(e Edit) error {
	d := p.d
	n := p.table()
	if e.Do != "create-table" && e.Do != "drop-table" && p.t.Kind == "table" {
		if err := p.liteBegin(); err != nil {
			return err
		}
	}
	w := p.lite
	quick := func(sql, undo string) { p.add(Step{Statement: plain(sql), Blocks: "writing", Undo: undo}) }
	switch e.Do {
	case "create-table":
		p.create(e)

	case "drop-table":
		word, undo := "TABLE", ""
		if p.t.Kind == "view" {
			word, undo = "VIEW", p.t.Text
		}
		p.liteOff() // else rows that refer to these would be deleted with them
		s := Step{Statement: plain("DROP " + word + " " + n), Blocks: "writing", Removes: undo == "", Undo: undo}
		if word == "TABLE" && !p.moved && (w == nil || !w.any) {
			s.Undo = p.t.Text
			for _, x := range p.t.Indexes {
				if x.Text != "" {
					s.UndoLast = append(s.UndoLast, x.Text)
				}
			}
			for _, g := range p.t.Triggers {
				s.UndoLast = append(s.UndoLast, g.Text)
			}
		}
		p.add(s)

	case "rename-table":
		// This comes last, because indexes and triggers name the table too.
		if p.lite == nil {
			p.lite = &liteWork{}
		}
		p.lite.to = e.To

	case "rename-column":
		if err := p.liteFlush(); err != nil {
			return err
		}
		quick("ALTER TABLE "+n+" RENAME COLUMN "+d.q(e.Name)+" TO "+d.q(e.To), "ALTER TABLE "+n+" RENAME COLUMN "+d.q(e.To)+" TO "+d.q(e.Name))
		again := func(s string) string {
			l := liteTokens(s)
			for _, t := range slices.Backward(l) {
				if strings.EqualFold(t.word, e.Name) && !strings.HasPrefix(t.text, "'") {
					s = s[:t.start] + d.q(e.To) + s[t.end:]
				}
			}
			return s
		}
		for i := range w.def.columns {
			c := &w.def.columns[i]
			for j := range c.rules {
				if c.rules[j].kind != "references" {
					c.rules[j].text = again(c.rules[j].text)
				}
			}
		}
		for i := range w.def.rules {
			w.def.rules[i].text = again(w.def.rules[i].text)
		}
		for i := range p.t.Indexes {
			p.t.Indexes[i].Text = again(p.t.Indexes[i].Text)
		}
		for i := range p.t.Triggers {
			p.t.Triggers[i].Text = again(p.t.Triggers[i].Text)
		}
		c := w.column(e.Name)
		c.name = e.To
		delete(w.from, e.Name)
		w.from[e.To] = source{old: e.To}
		p.rename(e.Name, e.To)

	case "add-column":
		c := *e.Column
		x := liteColumn{name: c.Name, typ: c.Type}
		if !c.Nullable {
			x.rules = append(x.rules, liteRule{kind: "not", text: "NOT NULL"})
		}
		if c.HasDefault {
			s, _ := d.expression(c.Default)
			x.rules = append(x.rules, liteRule{kind: "default", text: "DEFAULT " + s})
		}
		w.def.columns = append(w.def.columns, x)
		s := strings.ToLower(strings.TrimSpace(c.Default))
		native := e.Fill == nil && !c.Counting && !w.any && (!c.HasDefault || fixed(s) && !strings.HasPrefix(s, "current_")) && (c.Nullable || c.HasDefault && s != "null")
		if native {
			quick("ALTER TABLE "+n+" ADD COLUMN "+d.define(c), "ALTER TABLE "+n+" DROP COLUMN "+d.q(c.Name))
			w.from[c.Name] = source{old: c.Name}
		} else {
			w.from[c.Name], w.any = source{fill: e.Fill}, true
		}
		p.t.Columns = append(p.t.Columns, c)

	case "drop-column":
		c := w.column(e.Name)
		old := *c
		plainly := !w.any && !slices.ContainsFunc(c.rules, func(r liteRule) bool {
			return r.kind == "primary" || r.kind == "unique" || r.kind == "references" || r.kind == "check"
		})
		for i := range w.def.columns {
			o := &w.def.columns[i]
			if o != c && slices.ContainsFunc(o.rules, func(r liteRule) bool { return r.kind != "references" && r.on(e.Name) }) {
				return fault.Invalid("name", "Another column is computed or checked with this one. Remove that rule first.").With("column", o.name)
			}
		}
		for _, r := range w.def.rules {
			plainly = plainly && !r.on(e.Name)
		}
		for _, x := range p.t.Indexes {
			if mentions(x.Text, e.Name) {
				plainly = false
				w.drop = append(w.drop, x.Name)
			}
		}
		for _, g := range p.t.Triggers {
			plainly = plainly && !mentions(g.Text, e.Name)
		}
		w.def.columns = slices.DeleteFunc(w.def.columns, func(c liteColumn) bool { return c.name == e.Name })
		w.def.rules = slices.DeleteFunc(w.def.rules, func(r liteRule) bool { return r.on(e.Name) })
		delete(w.from, e.Name)
		if plainly {
			s := Step{Statement: plain("ALTER TABLE " + n + " DROP COLUMN " + d.q(e.Name)), Blocks: "writing", Rewrites: true, Reads: true, Bytes: p.data(), Removes: true}
			// SQLite adds only columns that need no value and no computing.
			if o := *p.column(e.Name); p.returns(o) && (!o.HasDefault && o.Nullable || o.HasDefault && fixed(o.Default) && !strings.HasPrefix(strings.ToLower(o.Default), "current_")) {
				s.Undo = "ALTER TABLE " + n + " ADD COLUMN " + d.q(old.name) + " " + old.typ
				for _, r := range old.rules {
					s.Undo += " " + r.text
				}
			}
			p.add(s)
		} else {
			w.any, w.loss = true, true
		}
		p.forget(e.Name)

	case "change-type":
		w.column(e.Name).typ, w.any = e.Column.Type, true
		p.column(e.Name).Type = e.Column.Type

	case "set-default", "drop-default":
		c := w.column(e.Name)
		old := len(c.rules)
		if c.rules = c.without("default"); e.Do == "set-default" {
			s, _ := d.expression(e.Text)
			c.rules = append(c.rules, liteRule{kind: "default", text: "DEFAULT " + s})
		} else if len(c.rules) == old {
			return fault.Invalid("name", "This column has no default that could be removed.")
		}
		w.any = true

	case "require", "allow-empty":
		c := w.column(e.Name)
		c.rules, w.any = c.without("not", "null"), true
		if e.Do == "require" {
			c.rules = append(c.rules, liteRule{kind: "not", text: "NOT NULL"})
			s := w.from[e.Name]
			s.fill = e.Fill
			w.from[e.Name] = s
		}

	case "comment":
		return fault.Invalid("do", "SQLite keeps no comments.")

	case "add-index":
		if e.Kind == "primary" {
			w.def.rules = append(w.def.rules, liteRule{kind: "primary", text: "PRIMARY KEY (" + d.qs(e.On) + ")"})
			for _, n := range e.On { // else SQLite would accept keys without a value
				c := w.column(n)
				c.rules = append(c.without("not", "null"), liteRule{kind: "not", text: "NOT NULL"})
			}
			w.any = true
			p.keys(e.On)
			break
		}
		if err := p.liteFlush(); err != nil {
			return err
		}
		word, where := "INDEX ", ""
		if e.Unique {
			word = "UNIQUE INDEX "
		}
		if e.Text != "" {
			where = " WHERE " + e.Text
		}
		sql := "CREATE " + word + d.q(e.Name) + " ON " + d.q(p.n.Name) + " (" + d.qs(e.On) + ")" + where
		p.add(Step{Statement: plain(sql), Blocks: "writing", Reads: true, Bytes: p.data(), Undo: "DROP INDEX " + d.q(e.Name)})
		p.t.Indexes = append(p.t.Indexes, Index{Name: e.Name, Columns: e.On, Unique: e.Unique, Kind: "btree", Where: e.Text, Text: sql})

	case "drop-index":
		x := *p.index(e.Name)
		if !x.Rule {
			if err := p.liteFlush(); err != nil {
				return err
			}
			quick("DROP INDEX "+d.q(e.Name), x.Text)
		} else {
			kind := "unique"
			if x.Primary {
				kind = "primary"
			}
			for i := range w.def.columns {
				if c := &w.def.columns[i]; sameNames([]string{c.name}, x.Columns) {
					c.rules = c.without(kind)
				}
			}
			w.def.rules = slices.DeleteFunc(w.def.rules, func(r liteRule) bool { return r.kind == kind && sameNames(r.listed(), x.Columns) })
			if x.Primary && strings.Contains(strings.ToLower(w.def.tail), "rowid") {
				return fault.Invalid("name", "This table is ordered by its key and cannot be without one.")
			}
			w.any = true
		}
		p.t.Indexes = slices.DeleteFunc(p.t.Indexes, func(i Index) bool { return i.Name == e.Name })

	case "add-relation":
		r := Relation{Name: liteRelation(e.On), Table: p.n, Columns: e.On, Target: Name{"", e.Target.Target.Name}, TargetColumns: e.Target.TargetColumns, OnDelete: e.Target.OnDelete, OnUpdate: e.Target.OnUpdate}
		w.def.rules = append(w.def.rules, liteRule{kind: "foreign", name: r.Name, text: d.relation(r)})
		w.any = true
		p.t.From = append(p.t.From, r)

	case "drop-relation":
		i := slices.IndexFunc(p.t.From, func(r Relation) bool { return r.Name == e.Name })
		on := p.t.From[i].Columns
		for j := range w.def.columns {
			if c := &w.def.columns[j]; sameNames([]string{c.name}, on) {
				c.rules = c.without("references")
			}
		}
		w.def.rules = slices.DeleteFunc(w.def.rules, func(r liteRule) bool { return r.kind == "foreign" && sameNames(r.listed(), on) })
		w.any = true
		p.t.From = slices.Delete(p.t.From, i, i+1)

	case "add-check":
		w.def.rules = append(w.def.rules, liteRule{kind: "check", name: e.Name, text: "CONSTRAINT " + d.q(e.Name) + " CHECK (" + e.Text + ")"})
		w.any = true
		p.t.Checks = append(p.t.Checks, Rule{e.Name, e.Text})

	case "drop-check":
		i := slices.IndexFunc(p.t.Checks, func(r Rule) bool { return r.Name == e.Name && (e.Name != "" || r.Text == e.Text) })
		is := func(r liteRule) bool {
			return r.kind == "check" && r.name == p.t.Checks[i].Name && r.inner() == p.t.Checks[i].Text
		}
		for j := range w.def.columns {
			w.def.columns[j].rules = slices.DeleteFunc(w.def.columns[j].rules, is)
		}
		w.def.rules = slices.DeleteFunc(w.def.rules, is)
		w.any = true
		p.t.Checks = slices.Delete(p.t.Checks, i, i+1)
	}
	return nil
}

// liteOff switches off what would follow from removing the old table: SQLite
// would delete its rows one by one, and with them those that refer to them.
// This has no effect inside of a step, so it comes before everything.
func (p *plan) liteOff() {
	if p.lite == nil {
		p.lite = &liteWork{}
	}
	p.lite.off = true
}

// liteFlush writes the table anew if something is waiting for that.
func (p *plan) liteFlush() error {
	w, d := p.lite, p.d
	if w == nil || !w.any {
		return nil
	}
	p.liteOff()
	fresh := "nova_new_" + p.n.Name
	n, f := p.table(), d.q(fresh)
	steps := func(sql string) { p.add(Step{Statement: plain(sql), Blocks: "writing"}) }
	steps(w.def.write(d, fresh))

	var to []string
	from := d.text()
	for _, c := range w.def.columns {
		if slices.ContainsFunc(c.rules, func(r liteRule) bool { return r.kind == "generated" }) {
			continue
		}
		s := w.from[c.name]
		if s.old == "" && s.fill == nil {
			continue // takes its default
		}
		if len(to) > 0 {
			from.add(", ")
		}
		to = append(to, c.name)
		switch {
		case s.old != "" && s.fill != nil:
			from.add("coalesce(", d.q(s.old), ", ").value(*s.fill, form{}).add(")")
		case s.old != "":
			from.add(d.q(s.old))
		default:
			from.value(*s.fill, form{})
		}
	}
	if len(to) == 0 {
		return fault.Invalid("edits", "At least one of the present columns has to stay.")
	}
	x := d.text("INSERT INTO ", f, " (", d.qs(to), ") SELECT ")
	x.sql.WriteString(from.sql.String())
	x.shown.WriteString(from.shown.String())
	x.args = from.args
	x.add(" FROM ", n)
	p.add(Step{Statement: x.done(), Blocks: "writing", Reads: true, Rewrites: true, Bytes: p.data(), Removes: w.loss})

	counts := slices.ContainsFunc(w.def.columns, func(c liteColumn) bool {
		return slices.ContainsFunc(c.rules, func(r liteRule) bool { return r.kind == "primary" && mentions(r.text, "autoincrement") })
	})
	if counts { // numbers of deleted rows are not given again
		steps("DELETE FROM sqlite_sequence WHERE name = " + d.literal(fresh))
		steps("INSERT INTO sqlite_sequence (name, seq) SELECT " + d.literal(fresh) + ", seq FROM sqlite_sequence WHERE name = " + d.literal(p.n.Name))
	}
	steps("DROP TABLE " + n)
	// In the old way of renaming, views that name the table stay as they are.
	steps("PRAGMA legacy_alter_table = ON")
	steps("ALTER TABLE " + f + " RENAME TO " + n)
	steps("PRAGMA legacy_alter_table = OFF")
	for _, i := range p.t.Indexes {
		if i.Text != "" && !i.Rule && !slices.Contains(w.drop, i.Name) {
			steps(i.Text)
		}
	}
	for _, g := range p.t.Triggers {
		steps(g.Text)
	}
	p.add(Step{Statement: plain("PRAGMA foreign_key_check(" + n + ")"), Blocks: "writing", Reads: true, Bytes: p.data(), Empty: true})

	w.any, w.loss, w.drop = false, false, nil
	for _, c := range w.def.columns {
		w.from[c.name] = source{old: c.name}
	}
	return nil
}

// liteEnd writes what is left and puts the switches around everything.
func (p *plan) liteEnd() error {
	if err := p.liteFlush(); err != nil {
		return err
	}
	if p.lite != nil && p.lite.to != "" {
		n, to := p.table(), p.d.q(p.lite.to)
		p.add(Step{Statement: plain("ALTER TABLE " + n + " RENAME TO " + to), Blocks: "writing", Undo: "ALTER TABLE " + to + " RENAME TO " + n})
	}
	if p.lite == nil || !p.lite.off {
		return nil
	}
	set := func(name, value string, always bool) Step {
		return Step{Statement: plain("PRAGMA " + name + " = " + value), Outside: true, Blocks: "nothing", Always: always}
	}
	p.steps = append([]Step{set("foreign_keys", "OFF", false)}, p.steps...)
	p.part++
	p.add(set("legacy_alter_table", "OFF", true))
	p.add(set("foreign_keys", "ON", true))
	return nil
}
