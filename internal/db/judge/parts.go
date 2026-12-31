package judge

import (
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// ref is a table in a list of tables.
type ref struct {
	Name
	alias string
}

// called is the word by which columns refer to it.
func (r ref) called() string {
	if r.alias != "" {
		return lower(r.alias)
	}
	return lower(r.Name.Name)
}

// source is where the rows of an UPDATE or DELETE come from, as places of
// tokens, for Count and Before.
type source struct {
	main          int // the verb; before it stands WITH
	table, others [2]int
	where, rest   [2]int // rest is ORDER BY and LIMIT
}

func (s *Statement) unquote(i int) string {
	t := s.toks[i]
	raw := s.src[t.start:t.end]
	switch t.class {
	case tWord:
		if s.kind == db.Postgres {
			return s.low(t)
		}
		return raw
	case tName, tDouble, tText:
		q := raw[:1]
		if raw = raw[1 : len(raw)-1]; q == "[" {
			return raw
		}
		return strings.ReplaceAll(raw, q+q, q)
	}
	return raw
}

// isName tells whether a name can stand at i.
func (s *Statement) isName(i int) bool {
	switch t := s.at(i); t.class {
	case tWord:
		return !clauses[s.low(t)]
	case tName:
		return true
	case tDouble:
		return s.mysql()
	case tText:
		return s.kind == db.SQLite && s.src[t.start] == '\''
	}
	return false
}

// name reads schema.table and returns the place behind it.
func (s *Statement) name(i int) (Name, int, bool) {
	if !s.isName(i) {
		return Name{}, i, false
	}
	n := Name{Name: s.unquote(i)}
	for i++; s.sign(i, "."); i += 2 {
		if s.sign(i+1, "*") { // DELETE a.* FROM a …
			return n, i + 2, true
		}
		if c := s.at(i + 1).class; c != tWord && !s.isName(i+1) {
			return Name{}, i, false
		}
		n = Name{Schema: n.Name, Name: s.unquote(i + 1)}
	}
	return n, i, true
}

// names adds one target or a list of them.
func (s *Statement) names(i int, one bool) {
	for {
		for s.word(i, "only", "if", "not", "exists", "concurrently") {
			i++
		}
		wrapped := s.sign(i, "(") && s.word(i-1, "only")
		if wrapped {
			i++
		}
		n, next, ok := s.name(i)
		if !ok {
			s.unclear(s.Verb)
			return
		}
		s.Targets = append(s.Targets, n)
		if one {
			return
		}
		if i = next; wrapped {
			i++
		}
		if s.sign(i, "*") {
			i++
		}
		if s.word(i, "to") && s.Verb == "rename" {
			i++
			continue
		}
		if s.Verb == "lock" { // LOCK TABLES a AS b READ, c WRITE
			for i < len(s.toks) && !s.sign(i, ",") {
				i++
			}
		}
		if !s.sign(i, ",") {
			return
		}
		i++
	}
}

// refs reads a list of tables. sole means exactly one and nothing beside it.
func (s *Statement) refs(lo, hi int) (list []ref, sole, ok bool) {
	want, extra := true, false
	for i := lo; i < hi; {
		if !want {
			switch {
			case s.sign(i, ","), s.word(i, "join", "straight_join"):
				want, extra = true, true
				i++
			case s.sign(i, ")"):
				i++
			default:
				extra = true
				i = s.skip(i)
			}
			continue
		}
		if s.kind == db.Postgres && s.word(i, "only") || s.word(i, "lateral") {
			i++
			continue
		}
		if s.sign(i, "(") {
			extra = true
			if s.word(i+1, "select", "with", "values", "table") {
				i, want = s.skip(i), false
			} else {
				i++
			}
			continue
		}
		n, next, valid := s.name(i)
		if !valid {
			return nil, false, false
		}
		i, want = next, false
		if s.sign(i, "(") { // a function
			i, extra = s.skip(i), true
		}
		r := ref{Name: n}
		if s.sign(i, "*") {
			i++
		}
		if s.word(i, "partition") && s.sign(i+1, "(") {
			i = s.skip(i + 1)
		}
		if s.word(i, "as") {
			i++
		}
		if i < hi && s.isName(i) && !(s.at(i).class == tWord && notAlias[s.low(s.at(i))]) {
			r.alias = s.unquote(i)
			i++
		}
		list = append(list, r)
	}
	return list, len(list) == 1 && !extra, len(list) > 0 && !want
}

// write judges a change of rows between lo and hi.
func (s *Statement) write(lo, hi int) {
	verb := s.low(s.at(lo))
	s.set(verb, Rows)
	fine := false
	switch verb {
	case "insert", "replace":
		i := lo + 1
		for ; s.word(i, "or", "low_priority", "high_priority", "delayed", "ignore", "replace", "abort", "fail", "rollback", "overwrite"); i++ {
		}
		if s.word(i, "into") {
			i++
		}
		if n, _, ok := s.name(i); ok {
			s.Targets, fine = append(s.Targets, n), true
		}
	case "update":
		fine = s.update(lo, hi)
	case "delete":
		fine = s.delete(lo, hi)
	case "merge":
		fine = s.merge(lo, hi)
	}
	if !fine {
		s.unclear(verb)
		s.NoCondition = s.NoCondition || verb != "insert" && verb != "replace"
	}
}

func (s *Statement) update(lo, hi int) bool {
	i := lo + 1
	for ; s.word(i, "low_priority", "ignore") && s.mysql(); i++ {
	}
	if s.word(i, "or") && s.kind == db.SQLite {
		i += 2
	}
	set := s.find(i, hi, "set")
	list, sole, ok := s.refs(i, set)
	if !ok || set == hi || len(list) > 1 && !s.mysql() {
		return false
	}
	where := s.find(set, hi, "where")
	from := set
	for {
		if from = s.find(from+1, where, "from"); from >= where || !s.word(from-1, "distinct") {
			break
		}
	}
	for _, r := range list {
		s.Targets = append(s.Targets, r.Name)
	}
	s.rows(source{main: lo, table: [2]int{i, set}, others: [2]int{from + 1, where}}, list, where, hi, sole)
	return true
}

func (s *Statement) delete(lo, hi int) bool {
	i := lo + 1
	for ; s.word(i, "low_priority", "quick", "ignore") && s.mysql(); i++ {
	}
	if s.word(i, "history") && s.word(i+1, "from") { // of tables with versions in MariaDB
		return false
	}
	where := s.find(i, hi, "where")
	end := s.find(i, where, "returning", "order", "limit")
	if s.word(i, "from") {
		i++
		using := s.find(i, end, "using")
		if using == end || !s.mysql() {
			list, sole, ok := s.refs(i, using)
			if !ok || len(list) != 1 {
				return false
			}
			s.Targets = append(s.Targets, list[0].Name)
			s.rows(source{main: lo, table: [2]int{i, using}, others: [2]int{using + 1, end}}, list, where, hi, sole)
			return true
		}
		return s.deleteMany(lo, [2]int{i, using}, [2]int{using + 1, end}, where, hi)
	}
	from := s.find(i, end, "from")
	return s.mysql() && from < end && s.deleteMany(lo, [2]int{i, from}, [2]int{from + 1, end}, where, hi)
}

// deleteMany is MySQL's DELETE a, b FROM a JOIN b … and … FROM a USING a JOIN b.
func (s *Statement) deleteMany(lo int, named, tables [2]int, where, hi int) bool {
	list, _, ok := s.refs(tables[0], tables[1])
	if !ok {
		return false
	}
	called := map[string]ref{}
	for _, r := range list {
		called[r.called()] = r
	}
	var mine []ref
	for i := named[0]; ; {
		n, next, ok := s.name(i)
		if !ok {
			return false
		}
		r, known := called[lower(n.Name)]
		if !known {
			r = ref{Name: n}
		}
		mine = append(mine, r)
		s.Targets = append(s.Targets, r.Name)
		if i = next; i == named[1] {
			break
		}
		if !s.sign(i, ",") {
			return false
		}
		i++
	}
	s.rows(source{main: lo, others: tables}, mine, where, hi, false)
	return true
}

// rows judges the condition and remembers the source for Count.
func (s *Statement) rows(from source, mine []ref, where, hi int, sole bool) {
	end := s.find(where, hi, "returning", "order", "limit")
	c := cond{s: s, mine: map[string]bool{}}
	for _, r := range mine {
		c.mine[r.called()] = true
	}
	// Other tables count if the join binds them to the changed one.
	if from.others[0] < from.others[1] && s.mysql() {
		c.any = s.find(from.others[0], from.others[1], "on", "using", "natural") < from.others[1] && c.mentions(from.others[0], from.others[1])
	} else if s.mysql() {
		c.any = c.mentions(from.table[0], from.table[1])
	}
	if where >= hi || c.free(where+1, end, holds) {
		s.NoCondition = true
		s.Whole = s.Whole || s.low(s.at(from.main)) == "delete"
	}
	if !sole || s.find(where, end, "current") < end {
		return
	}
	from.where = [2]int{where + 1, end}
	behind := where
	if where >= hi {
		behind = from.table[0]
	}
	rest := s.find(behind, hi, "order", "limit")
	from.rest = [2]int{rest, s.find(rest, hi, "returning")}
	s.source = &from
}

func (s *Statement) merge(lo, hi int) bool {
	i := lo + 1
	if s.word(i, "into") {
		i++
	}
	using := s.find(i, hi, "using")
	list, _, ok := s.refs(i, using)
	if !ok || len(list) != 1 || using == hi {
		return false
	}
	s.Targets = append(s.Targets, list[0].Name)
	when := s.find(using, hi, "when")
	on := when
	for j := using; j < when; j = s.skip(j) { // the last ON belongs to MERGE
		if s.word(j, "on") {
			on = j
		}
	}
	c := cond{s: s, mine: map[string]bool{list[0].called(): true}}
	// Rows that the source does not know are not bound by the condition.
	s.NoCondition = s.NoCondition || on == when || c.free(on+1, when, holds)
	for j := when; j < hi; j = s.skip(j) {
		if s.word(j, "source") && s.word(j-1, "by") {
			s.NoCondition = true
		}
	}
	return true
}

func (s *Statement) ddl(verb string, i int) {
	end := len(s.toks)
	j := i + 1
	for ; ; j++ {
		t := s.at(j)
		if j >= end || j > i+24 || t.is("(") {
			s.Verb = verb
			return
		}
		if t.class == tWord && objects[s.low(t)] && !s.sign(j-1, "=") {
			break
		}
	}
	s.set(verb, Structure)
	s.Object = s.low(s.at(j))
	if s.word(j-1, "materialized") {
		s.Object = "materialized view"
	}
	if s.Object == "event" && s.word(j+1, "trigger") {
		j++
		s.Object = "trigger"
	}
	pg := s.kind == db.Postgres
	switch {
	case accountObjects[s.Object]:
		s.Changes = Accounts
	case s.Object == "system", s.Object == "instance":
		s.Changes = Settings
	}
	if pg && (singleObjects[s.Object] || s.find(j, end, "concurrently") < end) {
		s.final()
	}
	if s.Object == "system" {
		for k := j; k < end; k++ {
			if low := s.low(s.at(k)); fileSettings[low] || strings.HasSuffix(low, "_command") || strings.HasSuffix(low, "_libraries") || s.at(k).class == tName {
				s.Forbidden = OutsideFiles
			}
		}
	}

	switch s.Object {
	case "table", "view", "materialized view", "sequence", "database", "schema":
		at := j + 1
		if s.Object == "schema" && s.word(at, "authorization") || s.Object == "database" && verb == "alter" && s.mysql() && !s.isName(at) {
			break
		}
		if s.word(at, "only", "if") && s.sign(at+1, ".") { // a table with that name
			s.names(at, true)
			break
		}
		if !s.word(at, "set", "character", "collate", "default") || verb != "alter" {
			s.names(at, verb != "drop")
		}
	case "index", "trigger", "policy":
		if on := s.find(j, end, "on"); on < end {
			s.names(on+1, true)
		} else {
			s.names(j+1, verb != "drop")
		}
	}

	switch verb {
	case "drop":
		s.Whole = lossObjects[s.Object] || s.Object == "materialized view" || s.find(j, end, "cascade") < end
	case "create": // OR REPLACE TABLE of MariaDB removes the old one
		s.Whole = s.Object == "table" && s.find(i, j, "replace") < j
	case "alter":
		if s.Object != "table" {
			s.Whole = s.Object == "type" && s.find(j, end, "drop") < end
			return
		}
		for k := j + 2; k < end; k = s.skip(k) {
			t := s.at(k)
			if t.class != tWord || s.sign(k-1, ".") {
				continue
			}
			switch s.low(t) {
			case "drop":
				next := s.at(k + 1)
				s.Whole = s.Whole || next.class != tWord || !kept[s.low(next)]
			case "truncate", "discard", "exchange":
				s.Whole, s.NoCondition = true, true
			}
		}
	}
}

// base is the last part of a setting: session.sql_mode is sql_mode.
func (s *Statement) base(i int) string {
	t := s.toks[i]
	switch t.class {
	case tName, tDouble:
		return lower(s.unquote(i))
	case tWord, tVar:
		low := s.low(t)
		return low[strings.LastIndexByte(low, '.')+1:]
	}
	return ""
}

// guarded tells whether a protected setting is named from i on, on whichever
// side of the equals sign.
func (s *Statement) guarded(i int) bool {
	for ; i < len(s.toks); i++ {
		if protected[s.base(i)] {
			return true
		}
	}
	return false
}

func (s *Statement) setting(i int) {
	if s.kind == db.SQLite {
		return
	}
	end := len(s.toks)
	if s.word(i+1, "statement") && s.kind == db.MariaDB {
		// SET STATEMENT x=1 FOR DELETE … runs what follows.
		f := s.find(i, end, "for")
		if !explained[s.low(s.at(f+1))] {
			return
		}
		s.run(f + 1)
		s.source, s.Reads = nil, false
	} else {
		s.set("set", Settings)
	}
	guarded := s.guarded(i + 1)
	for j := i + 1; j < end; j++ {
		switch b := s.base(j); {
		case fileSettings[b] || strings.HasSuffix(b, "_libraries") || strings.HasSuffix(b, "_command"):
			s.Forbidden = OutsideFiles
			return
		case b == "write" && s.word(j-1, "read"): // SET TRANSACTION READ WRITE
			guarded = true
		case (b == "names" || b == "charset" || b == "set" && s.word(j-1, "character")) && !s.utf8(j+1):
			guarded = true
		}
	}
	switch {
	case s.mysql() && (s.word(i+1, "password") || s.word(i+1, "default") && s.word(i+2, "role")):
		s.Changes = Accounts
	case guarded:
		s.Forbidden = Protection
	}
}

// utf8 tells whether the character set at i is the one the tokenizer reads.
func (s *Statement) utf8(i int) bool {
	if s.sign(i, "=") || s.word(i, "to") {
		i++
	}
	if i >= len(s.toks) {
		return false
	}
	low := s.low(s.at(i))
	if c := s.at(i).class; c == tText || c == tDouble {
		low = lower(strings.Trim(s.raw(i, i+1), `'"`))
	}
	return low == "utf8" || low == "utf8mb4" || low == "utf8mb3" || low == "utf-8"
}

func (s *Statement) pragma(i int) {
	n, next, ok := s.name(i + 1)
	low := lower(n.Name)
	if !ok {
		return
	}
	s.set("pragma", Settings)
	bare := next == len(s.toks)
	switch {
	case pragmasRead[low], bare && pragmasAsk[low]:
		s.Reads, s.Changes = true, ""
	case low == "query_only":
		s.Forbidden = Protection
	case pragmasSet[low]:
		s.Reversible = low == "user_version" || low == "application_id"
	default:
		s.final()
		s.Forbidden = FileDanger
	}
}

func (s *Statement) copy(i int) {
	s.set("copy", Unknown)
	j := s.find(i, len(s.toks), "from", "to")
	if s.word(j, "from") {
		s.Changes = Rows
		if s.word(i+1, "binary") {
			i++
		}
		s.names(i+1, true)
	}
	s.Forbidden = OutsideFiles
	if s.word(j+1, "stdin", "stdout") {
		s.Forbidden = CopyStream
	}
}
