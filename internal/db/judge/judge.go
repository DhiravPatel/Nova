// Package judge takes statements apart for safe mode. It never searches a text
// for words: it cuts it into tokens as the database would and reads their order.
//
// Every doubt falls on the careful side: a statement that is not understood is
// Unreadable, counts as a change and as one that cannot be taken back.
//
// No analysis can see into a function, a view or a rule. What is judged as
// Reads must therefore run in a read-only step, where the database itself
// refuses a change.
//
// The order of use is: Split the text as the person wrote it, then Bind each
// statement (and what Count, Before and Limit make of it) on its own. These
// keep the named inputs, so Bind finds the values that are still needed.
//
// The session has to have the settings that the tokenizer assumes, see lexer.
package judge

import (
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// Changes of a statement.
const (
	Rows      = "rows"
	Structure = "structure"
	Accounts  = "accounts"
	Settings  = "settings"
	Step      = "step"  // begin, commit, savepoint…
	Locks     = "locks" // changes nothing, but others wait: FOR UPDATE, LOCK TABLE
	Unknown   = "unknown"
)

// Reasons why a statement is never run from a person's window.
const (
	OutsideFiles   = "outside-files"   // reads or writes files, or loads a library
	CopyStream     = "copy-stream"     // COPY … STDIN/STDOUT needs a stream of its own
	Protection     = "protection"      // would switch off what NOVA relies on
	FileDanger     = "file-danger"     // a PRAGMA that can damage the file
	VersionComment = "version-comment" // means different things on different servers
)

// Name of a table. Schema is the database in MySQL. A whole database or schema
// that is removed has only a Name.
type Name struct{ Schema, Name string }

type Statement struct {
	Text       string // from the first to the last token, without the semicolon
	Start, End int    // bytes in the whole text
	Line       int    // from 1

	// Verb is the first word, "other" if it is unknown. A reading statement with
	// a change in its WITH has the verb of the change. START is begin, END is
	// commit, ABORT is rollback.
	Verb string
	// Object is the kind of thing for create, alter and drop. ROLLBACK TO has
	// "savepoint", two-phase statements have "prepared".
	Object string
	// Options are the words after BEGIN and COMMIT: "read only", "and chain".
	Options string

	Reads       bool   // only reads, as far as can be seen; Changes is empty then
	Changes     string // see above
	Targets     []Name // tables that are changed, removed or created
	NoCondition bool   // no condition, or one that does not depend on the row
	Whole       bool   // removes a table, schema, database, column or all rows
	Reversible  bool   // a step can take it back in this kind of database
	EndsStep    bool   // ends or commits an open step
	Forbidden   string // see above
	Unreadable  bool

	kind    string
	src     string
	toks    []token
	pair    []int32 // the other bracket, for brackets
	source  *source
	marked  bool // has comments that are executed
	planned bool // EXPLAIN without running it
	writes  int  // changes inside of brackets
}

// statementsMax keeps a text of semicolons from filling the memory.
const (
	statementsMax = 20_000
	depthMax      = 500
)

// Split takes a text apart into statements and judges each. It fails with an
// *Error for text that cannot be cut into tokens.
func Split(kind, text string) ([]Statement, error) {
	l, err := newLexer(kind, text)
	if err != nil {
		return nil, err
	}
	var out []Statement
	var toks []token
	b := block{kind: kind, src: text}
	line, seen := 1, 0
	finish := func() error {
		if len(toks) == 0 {
			return nil
		}
		s := Statement{kind: kind, src: text, Start: int(toks[0].start), End: int(toks[len(toks)-1].end)}
		s.Text = text[s.Start:s.End]
		if n := len(toks); l.mysql && n > 1 && toks[n-1].is("-") && toks[n-2].is("-") && strings.HasSuffix(s.Text, "--") {
			// No comment in the whole text, but one if the statement is sent alone.
			return failAt(text, s.End-2, "Write a blank behind -- to begin a comment.")
		}
		line += strings.Count(text[seen:s.Start], "\n")
		s.Line, seen = line, s.Start
		s.judge(toks)
		out = append(out, s)
		toks = nil
		b = block{kind: kind, src: text}
		return nil
	}
	for {
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		if t.class == tEnd {
			if err := finish(); err != nil {
				return nil, err
			}
			return out, nil
		}
		if t.class == tComment {
			continue
		}
		if t.is(";") && l.exec == 0 && b.depth == 0 {
			if err := finish(); err != nil {
				return nil, err
			}
			if len(out) >= statementsMax {
				return nil, failAt(text, l.at, "There are too many statements in one text.")
			}
			continue
		}
		if len(toks) == 0 {
			if msg := foreign(l, t); msg != "" {
				return nil, failAt(text, int(t.start), msg)
			}
		}
		if len(toks) == cap(toks) { // append alone copies a long text many times
			toks = slices.Grow(toks, len(toks)+16)
		}
		toks = append(toks, t)
		b.see(t)
	}
}

// foreign names lines that belong to a program and not to the database.
func foreign(l *lexer, t token) string {
	switch {
	case l.mysql && t.low(l.src) == "delimiter" && t.class == tWord:
		return "DELIMITER belongs to the program mysql and is not SQL. Leave it out: a body with BEGIN … END is recognised without it."
	case l.kind == db.Postgres && t.is(`\`):
		return `Commands with \ belong to the program psql and are not SQL.`
	case l.kind == db.SQLite && t.is("."):
		return "Commands with a dot belong to the program sqlite3 and are not SQL."
	}
	return ""
}

// block follows bodies of triggers and procedures, whose semicolons do not end
// the statement. If it errs, a piece is cut wrongly, but each piece is judged
// as what it is, so nothing gets past.
type block struct {
	kind   string
	src    string
	n      int
	first  string
	object string
	prev   token
	depth  int
}

func (b *block) low(t token) string { return t.low(b.src) }

func (b *block) see(t token) {
	if t.class == tOpen || t.class == tClose {
		return
	}
	prev := b.prev
	b.prev = t
	b.n++
	if t.class == tSign && b.object == "rule" && b.kind == db.Postgres { // DO ALSO (a; b)
		if b.low(t) == "(" {
			b.depth++
		} else if b.low(t) == ")" && b.depth > 0 {
			b.depth--
		}
	}
	if t.class != tWord || prev.is(".") {
		return
	}
	if b.n == 1 {
		b.first = b.low(t)
		return
	}
	if b.object == "" {
		if (b.first == "create" || b.first == "alter") && objects[b.low(t)] && !prev.is("=") {
			b.object = b.low(t)
		} else if b.kind == db.MariaDB && b.first == "begin" && b.n == 2 && b.low(t) == "not" { // BEGIN NOT ATOMIC
			b.object, b.depth = "block", 1
		}
		return
	}
	switch b.kind {
	case db.Postgres:
		if b.depth == 0 && !(b.low(t) == "atomic" && b.low(prev) == "begin" && (b.object == "function" || b.object == "procedure")) {
			return
		}
		if b.low(t) == "atomic" && b.depth == 0 {
			b.depth = 1
			return
		}
		if b.object == "rule" {
			return
		}
	case db.SQLite:
		if b.object != "trigger" {
			return
		}
	default:
		if !bodies[b.object] {
			return
		}
	}
	after := prev.class == tWord && b.low(prev) == "end" // END IF, END CASE
	switch b.low(t) {
	case "begin", "case":
		if !after {
			b.depth++
		}
	case "if", "while", "loop", "repeat", "for":
		// Only where a statement begins; IF(…) and REPEAT(…) are functions too.
		starts := prev.class == tWord && startsAfter[b.low(prev)] || prev.is(";") || prev.is(":") || prev.is(")")
		if b.kind != db.Postgres && b.kind != db.SQLite && starts {
			b.depth++
		}
	case "end":
		if b.depth > 0 {
			b.depth--
		}
	}
}

func (s *Statement) mysql() bool { return s.kind == db.MySQL || s.kind == db.MariaDB }

// at is the token i, tEnd outside.
func (s *Statement) at(i int) token {
	if i < 0 || i >= len(s.toks) {
		return token{}
	}
	return s.toks[i]
}

func (s *Statement) low(t token) string { return t.low(s.src) }

func (s *Statement) sign(i int, low string) bool { return s.at(i).is(low) }

func (s *Statement) word(i int, lows ...string) bool {
	t := s.at(i)
	if t.class != tWord {
		return false
	}
	for _, w := range lows {
		if t.a == w[0]|0x20 && int(t.b) == len(w) && same(s.src[t.start:t.end], w) {
			return true
		}
	}
	return false
}

// find looks for a word between lo and hi, not inside of brackets, and
// returns hi if there is none.
func (s *Statement) find(lo, hi int, lows ...string) int {
	for i := lo; i < hi; {
		if s.toks[i].class != tWord {
			i = s.skip(i)
			continue
		}
		if s.word(i, lows...) && !s.sign(i-1, ".") {
			return i
		}
		i++
	}
	return hi
}

// skip is the next token on the same level.
func (s *Statement) skip(i int) int {
	if t := s.at(i); t.is("(") || t.is("[") {
		return int(s.pair[i]) + 1
	}
	return i + 1
}

// raw is the text of the tokens from lo to hi.
func (s *Statement) raw(lo, hi int) string {
	if lo >= hi {
		return ""
	}
	return s.src[s.toks[lo].start:s.toks[hi-1].end]
}

// judge fills the fields. It begins with the careful answer.
func (s *Statement) judge(toks []token) {
	s.unclear("other")
	s.toks = toks
	parts := 0 // of the text that some servers execute and others do not
	inside, outside := false, false
	plain := toks[:0:0]
	for i, t := range toks {
		switch t.class {
		case tOpen, tClose:
			if !s.marked {
				plain = append(plain, toks[:i]...)
			}
			s.marked = true
			inside = t.class == tOpen && t.a == '?'
			if inside {
				parts++
			}
			continue
		}
		outside = outside || !inside
		if s.marked {
			plain = append(plain, t)
		}
	}
	if s.marked {
		s.toks = plain
	}
	if s.match() && len(s.toks) > 0 {
		s.run(0)
	}
	s.sweep()
	if parts > 1 || parts == 1 && outside {
		s.unclear(s.Verb)
		s.NoCondition = s.NoCondition || s.Verb == "update" || s.Verb == "delete"
		s.Forbidden = VersionComment
	}
	if s.kind == db.Postgres && s.Forbidden == "" {
		for _, n := range s.Targets { // a change of this view is a SET
			if n.Name == "pg_settings" && s.Changes == Rows {
				s.Forbidden = Protection
			}
		}
	}
	if s.Unreadable || s.Forbidden != "" {
		s.Reads = false
	}
	if !s.Reads && s.Changes == "" {
		s.Changes = Unknown
	}
	if s.marked || s.Unreadable || s.Forbidden != "" || s.writes > 0 {
		s.source = nil
	}
}

// unclear is the answer for everything that is not understood.
func (s *Statement) unclear(verb string) {
	s.Verb, s.Unreadable, s.Changes = verb, true, Unknown
	s.Reads, s.Reversible, s.EndsStep = false, false, true
}

// set is the usual answer for a kind of change.
func (s *Statement) set(verb, changes string) {
	s.Verb, s.Changes, s.Unreadable, s.Reads = verb, changes, false, false
	s.Reversible, s.EndsStep = true, false
	if s.mysql() && changes != Rows && changes != Locks {
		// MySQL commits before and after these by itself.
		s.Reversible, s.EndsStep = false, true
	}
}

// final marks what no step can take back.
func (s *Statement) final() { s.Reversible = false }

// match pairs the brackets.
func (s *Statement) match() bool {
	s.pair = make([]int32, len(s.toks))
	var open []int32
	for i, t := range s.toks {
		if t.class != tSign {
			continue
		}
		switch s.low(t) {
		case "(", "[":
			if open = append(open, int32(i)); len(open) > depthMax {
				return false
			}
		case ")", "]":
			if len(open) == 0 {
				return false
			}
			o := open[len(open)-1]
			if (s.low(s.toks[o]) == "(") != (s.low(t) == ")") {
				return false
			}
			open = open[:len(open)-1]
			s.pair[i], s.pair[o] = o, int32(i)
		}
	}
	return len(open) == 0
}

// run judges the statement that begins at i and goes to the end.
func (s *Statement) run(i int) {
	end := len(s.toks)
	t := s.at(i)
	if t.is("(") { // (SELECT …) UNION …
		j := i
		for s.sign(j, "(") {
			j++
		}
		if s.word(j, "select", "with", "values", "table") {
			s.read("select", i)
		}
		return
	}
	if t.class != tWord {
		return
	}
	pg, lite := s.kind == db.Postgres, s.kind == db.SQLite
	switch v := s.low(t); v {
	case "select", "values":
		s.read(v, i)
	case "table":
		if !lite {
			s.read(v, i)
		}
	case "with":
		s.with(i)
	case "insert", "update", "delete", "replace", "merge":
		s.write(i, end)
	case "explain", "describe", "desc":
		s.explain(i)
	case "show":
		if !lite {
			s.set(v, "")
			s.Reads = true
			s.Reversible, s.EndsStep = true, false
		}
	case "create", "alter", "drop":
		s.ddl(v, i)
	case "truncate":
		if lite {
			return
		}
		s.set(v, Rows)
		s.NoCondition, s.Whole = true, true
		if s.mysql() {
			s.Reversible, s.EndsStep = false, true
		}
		if s.word(i+1, "table") {
			i++
		}
		s.names(i+1, false)
	case "rename":
		if !s.mysql() {
			return
		}
		s.set(v, Structure)
		if s.word(i+1, "user") {
			s.Changes, s.Object = Accounts, "user"
			return
		}
		s.Object = "table"
		s.names(i+2, false)
	case "grant", "revoke":
		if !lite {
			s.set(v, Accounts)
		}
	case "set":
		s.setting(i)
	case "reset", "discard":
		if !pg {
			return
		}
		s.set(v, Settings)
		if s.word(i+1, "all") || s.guarded(i+1) {
			s.Forbidden = Protection
		}
	case "pragma":
		if lite {
			s.pragma(i)
		}
	case "begin", "start", "commit", "end", "rollback", "abort", "savepoint", "release", "xa":
		s.step(i)
	case "copy":
		if pg {
			s.copy(i)
		}
	case "analyze", "analyse":
		if s.kind == db.MariaDB && !s.word(i+1, "table", "local", "no_write_to_binlog") {
			s.explain(i) // MariaDB runs the statement to measure it
			return
		}
		s.set("analyze", Structure)
	default:
		s.simple(v, i)
	}
}

// simple are statements that need no closer look.
func (s *Statement) simple(v string, i int) {
	table := simpleLite
	switch {
	case s.kind == db.Postgres:
		table = simplePostgres
	case s.mysql():
		table = simpleMySQL
	}
	e, ok := table[v]
	if !ok {
		return
	}
	s.set(v, e.changes)
	if e.final {
		s.final()
	}
	switch v {
	case "prepare":
		if s.word(i+1, "transaction") { // two-phase
			s.Changes, s.Object = Step, "prepared"
			s.Reversible, s.EndsStep = false, true
		}
	case "vacuum":
		if s.kind == db.SQLite && s.find(i, len(s.toks), "into") < len(s.toks) {
			s.Forbidden = OutsideFiles
		}
	case "load":
		if s.kind == db.Postgres || s.word(i+1, "data", "xml") {
			s.Forbidden = OutsideFiles
		}
	case "import":
		if s.mysql() {
			s.Forbidden = OutsideFiles
		}
	case "attach", "detach":
		s.Forbidden = OutsideFiles
	case "lock", "unlock":
		if s.mysql() { // ends the open step
			s.Reversible, s.EndsStep = false, true
		}
		if v == "unlock" {
			return
		}
		if s.word(i+1, "table", "tables") {
			i++
		}
		s.names(i+1, false)
	}
}

// step judges what begins and ends steps.
func (s *Statement) step(i int) {
	v := s.low(s.at(i))
	if v == "xa" && !s.mysql() {
		return
	}
	if v == "start" && !s.word(i+1, "transaction") || v == "begin" && s.word(i+1, "not") {
		return // START REPLICA; BEGIN NOT ATOMIC is a program
	}
	s.set(v, Step)
	s.Reversible, s.EndsStep = true, false
	var words []string
	for j := i + 1; j < len(s.toks) && j < i+20; j++ {
		if t := s.at(j); t.class == tWord && s.low(t) != "transaction" && s.low(t) != "work" {
			words = append(words, s.low(t))
		}
	}
	s.Options = strings.Join(words, " ")
	switch v {
	case "begin", "start":
		s.Verb = "begin"
		s.EndsStep = s.mysql()
	case "savepoint", "release":
		s.Options = ""
	case "rollback", "abort":
		s.Verb = "rollback"
		if len(words) > 0 && words[0] == "to" {
			s.Object, s.Options = "savepoint", ""
			return
		}
		s.EndsStep = true
	default: // commit, end, xa
		if v == "end" {
			s.Verb = "commit"
		}
		s.EndsStep = true
	}
	if v == "xa" || s.word(i+1, "prepared") {
		s.Object, s.EndsStep = "prepared", true
	}
	s.Reversible = !s.EndsStep
}

// explain judges EXPLAIN. Only the one that measures runs the statement.
func (s *Statement) explain(i int) {
	verb, runs := s.low(s.at(i)), s.word(i, "analyze", "analyse")
	if runs || verb == "describe" || verb == "desc" {
		if !s.mysql() {
			return
		}
		verb = "explain"
	}
	j := i + 1
	if s.sign(j, "(") && !s.word(j+1, "select", "with", "values", "table") && !s.sign(j+1, "(") {
		// Options. A quoted name counts as one too, and ANALYZE false as true.
		for ; !s.sign(j, ")"); j++ {
			runs = runs || s.word(j, "analyze", "analyse") || s.at(j).class == tName || s.at(j).class == tOdd
		}
		j++
	}
	for ; j < len(s.toks) && !s.sign(j, "("); j++ {
		t := s.at(j)
		if t.class == tWord && (explained[s.low(t)] || !s.mysql() && !explainWords[s.low(t)]) {
			break
		}
		runs = runs || s.word(j, "analyze", "analyse")
	}
	switch {
	case j == len(s.toks) && s.mysql() && !runs: // DESCRIBE table
		s.read(verb, i)
	case s.sign(j, "(") || explained[s.low(s.at(j))] || runs && s.word(j, "create", "execute", "declare", "refresh"):
		s.run(j)
		s.Verb = verb
		if !runs && !s.Unreadable {
			s.planned = true
			s.Object, s.Options, s.Targets = "", "", nil
			s.NoCondition, s.Whole = false, false
			s.Changes, s.Reads, s.Reversible, s.EndsStep = "", true, true, false
		}
		s.source = nil
	}
}

// with steps over WITH to the statement behind it.
func (s *Statement) with(i int) {
	start := i
	if i++; s.word(i, "recursive") {
		i++
	}
	for {
		if c := s.at(i).class; c != tWord && c != tName && c != tDouble && (c != tText || s.kind != db.SQLite) {
			return
		}
		if i++; s.sign(i, "(") {
			i = s.skip(i)
		}
		if !s.word(i, "as") {
			return
		}
		if i++; s.word(i, "not") {
			i++
		}
		if s.word(i, "materialized") {
			i++
		}
		if !s.sign(i, "(") {
			return
		}
		if i = s.skip(i); !s.sign(i, ",") {
			break
		}
		i++
	}
	switch {
	case s.sign(i, "("), s.word(i, "select", "values", "table"):
		s.read("select", start)
	case s.word(i, "insert", "update", "delete", "replace", "merge"):
		s.write(i, len(s.toks))
	}
}

// read judges a statement that reads unless something in it speaks against it.
func (s *Statement) read(verb string, i int) {
	s.set(verb, "")
	s.Reads, s.Reversible, s.EndsStep = true, true, false
	for ; i < len(s.toks); i++ {
		t := s.at(i)
		if s.changeAt(i) {
			i = s.skip(i) - 1 // the sweep judges it
			continue
		}
		if t.class != tWord || s.sign(i-1, ".") || s.word(i-1, "as") {
			continue
		}
		switch s.low(t) {
		case "into":
			s.into(i)
			return
		case "update", "share":
			if s.word(i-1, "for", "key") || s.word(i-1, "in") && s.word(i-2, "lock") {
				// Read-only steps refuse it in PostgreSQL, and others wait for it.
				s.Changes, s.Reads = Locks, false
				continue
			}
			if s.low(t) == "share" {
				continue
			}
			fallthrough
		case "insert", "delete", "merge":
			if !s.sign(i+1, "(") { // INSERT(…) is a function
				s.unclear(verb)
				return
			}
		}
	}
}

// changeAt tells whether a change begins inside of the bracket at i.
func (s *Statement) changeAt(i int) bool {
	c := s.at(i + 2).class
	return s.sign(i, "(") && s.word(i+1, "insert", "update", "delete", "replace", "merge") && c != tSign && c != tEnd
}

// into is SELECT … INTO: a new table in PostgreSQL, a variable in MySQL.
func (s *Statement) into(i int) {
	switch {
	case s.kind == db.Postgres:
		s.set(s.Verb, Structure)
		for i++; s.word(i, "temporary", "temp", "unlogged", "table", "local", "global"); i++ {
		}
		s.names(i, true)
	case s.mysql() && s.at(i+1).class == tVar:
		s.set(s.Verb, Settings)
		s.EndsStep = false
	default:
		s.unclear(s.Verb)
	}
}

// sweep looks at every token once for what matters wherever it stands.
func (s *Statement) sweep() {
	paired := len(s.pair) == len(s.toks)
	body := s.Verb == "create" && (bodies[s.Object] || s.Object == "rule")
	inner := 0 // end of the last change in brackets
	for i, t := range s.toks {
		switch t.class {
		case tOdd:
			s.unclear(s.Verb)
		case tSign:
			if s.low(t) == ";" && !body {
				s.unclear(s.Verb)
			}
			if s.planned || body || !paired || !s.changeAt(i) {
				continue
			}
			s.writes++
			if i < inner { // no database allows this
				s.unclear(s.Verb)
				s.NoCondition = true
				continue
			}
			inner = int(s.pair[i])
			s.inner(i+1, inner)
		case tWord, tName:
			s.loud(i, t)
		}
	}
}

// inner adds a change in brackets, as in WITH x AS (DELETE …) SELECT.
func (s *Statement) inner(lo, hi int) {
	was := *s
	s.write(lo, hi)
	if was.Verb == "explain" || !was.Reads {
		s.Verb = was.Verb
	}
	if was.Changes != "" && was.Changes != Locks {
		s.Changes = was.Changes
	}
	if s.Unreadable = s.Unreadable || was.Unreadable; s.Unreadable {
		s.unclear(s.Verb)
		return
	}
	s.Reversible = s.Reversible && was.Reversible
	s.EndsStep = s.EndsStep || was.EndsStep
}

// loud finds what a read-only step does not hold back: files, libraries, other
// sessions, settings.
func (s *Statement) loud(i int, t token) {
	low := s.low(t)
	if t.class == tWord && s.mysql() {
		switch {
		case (low == "outfile" || low == "dumpfile") && s.word(i-1, "into"), low == "infile", low == "soname":
			s.Forbidden = OutsideFiles
		}
	}
	called := s.sign(i+1, "(")
	if s.kind == db.SQLite && s.Reads && !s.planned {
		// PRAGMAs are tables too: SELECT * FROM pragma_optimize runs it.
		if p, ok := strings.CutPrefix(lower(s.unquote(i)), "pragma_"); ok && !pragmasRead[p] && (called || !pragmasAsk[p]) {
			s.Reads, s.Changes = false, Settings
		}
	}
	if !called {
		return
	}
	if t.class == tName {
		low = lower(s.unquote(i))
	}
	if low == "set_config" && s.kind == db.Postgres && s.Forbidden == "" {
		s.Forbidden = Protection
	}
	if fileFunctions[low] || strings.HasPrefix(low, "pg_ls_") || strings.HasPrefix(low, "pg_file_") {
		s.Forbidden = OutsideFiles
	}
	if s.planned {
		return
	}
	noisy := loudFunctions[low] || fileFunctions[low]
	for _, p := range loudPrefixes {
		noisy = noisy || strings.HasPrefix(low, p)
	}
	if s.kind == db.Postgres && strings.HasPrefix(low, "pg_") {
		noisy = noisy || !quiet(low)
	}
	if noisy && s.Reads {
		s.Reads, s.Changes, s.Reversible = false, Unknown, false
	} else if noisy && low != "nextval" { // INSERT … nextval(…) is usual
		s.Reversible = false
	}
}
