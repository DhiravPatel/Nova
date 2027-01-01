package dep

import (
	"slices"
	"strings"
)

// Reading SQL for steps that the present version of an application may not
// survive. It knows the words of PostgreSQL, MySQL, MariaDB and SQLite. What
// it does not know for certain it reports as not read; it never says that a
// step is harmless only because it did not understand it.

type token struct {
	word string // upper case for a plain word, "" for others
	name string // of a word or a quoted name, as written
	sign byte   // one other character
}

type statement []token

// tokens takes a text apart into statements. whole is false if a text or a
// comment does not end.
func tokens(s string) (out []statement, whole bool) {
	var cur statement
	whole = true
	end := func() {
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur = nil
	}
	until := func(from int, what string) int {
		if i := strings.Index(s[from:], what); i >= 0 {
			return from + i + len(what)
		}
		whole = false
		return len(s)
	}
	start := true // of a line, where "#" is a comment of MySQL
	for i := 0; i < len(s); {
		c := s[i]
		first := start
		start = c == '\n' || start && (c == ' ' || c == '\t' || c == '\r')
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case strings.HasPrefix(s[i:], "--") || c == '#' && first:
			if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
				i += j
			} else {
				i = len(s)
			}
		case strings.HasPrefix(s[i:], "/*!"):
			// MySQL carries this out. Only its marks are left out.
			i += 3
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
		case strings.HasPrefix(s[i:], "*/"):
			i += 2
		case strings.HasPrefix(s[i:], "/*"):
			depth := 1
			for i += 2; depth > 0; {
				a, b := strings.Index(s[i:], "/*"), strings.Index(s[i:], "*/")
				if b < 0 {
					whole = false
					i = len(s)
					break
				}
				if a >= 0 && a < b { // PostgreSQL nests, others do not: both end safely
					depth++
					i += a + 2
				} else {
					depth--
					i += b + 2
				}
			}
		case c == '\'':
			back := len(cur) > 0 && cur[len(cur)-1].word == "E" && i > 0 && (s[i-1] == 'E' || s[i-1] == 'e')
			if back {
				cur = cur[:len(cur)-1]
			}
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\\' && back {
					j++
				} else if s[j] == '\'' {
					if j+1 < len(s) && s[j+1] == '\'' {
						j++
						continue
					}
					break
				}
			}
			if j >= len(s) {
				whole = false
				j = len(s) - 1
			}
			// MySQL also ends a text later after \', which cannot be told
			// apart here.
			if !back && j > i && s[j-1] == '\\' {
				whole = false
			}
			cur = append(cur, token{sign: '\''})
			i = j + 1
		case c == '"' || c == '`':
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						j++
						continue
					}
					break
				}
			}
			if j >= len(s) {
				whole = false
				j = len(s) - 1
			}
			cur = append(cur, token{name: s[min(i+1, j):j], sign: '"'})
			i = j + 1
		case c == '$' && dollar(s[i:]) != "":
			t := dollar(s[i:])
			i = until(i+len(t), t)
			cur = append(cur, token{sign: '\''})
		case c == ';':
			end()
			i++
		case letter(c):
			j := i
			for j < len(s) && (letter(s[j]) || s[j] >= '0' && s[j] <= '9' || s[j] == '$') {
				j++
			}
			cur = append(cur, token{word: strings.ToUpper(s[i:j]), name: s[i:j]})
			i = j
		default:
			cur = append(cur, token{sign: c})
			i++
		}
	}
	end()
	return out, whole
}

func letter(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// dollar returns the mark of a text such as $$ or $body$.
func dollar(s string) string {
	for j := 1; j < len(s) && j < 65; j++ {
		if s[j] == '$' {
			return s[:j+1]
		}
		if !letter(s[j]) && (j == 1 || s[j] < '0' || s[j] > '9') {
			return ""
		}
	}
	return ""
}

func (s statement) is(i int, words ...string) bool {
	return i >= 0 && i < len(s) && s[i].word != "" && slices.Contains(words, s[i].word)
}

// after skips words that may stand in a place.
func (s statement) after(i int, words ...string) int {
	for s.is(i, words...) {
		i++
	}
	return i
}

// named reads a name such as shop."Orders" and returns its last part.
func (s statement) named(i int) (string, int) {
	n := ""
	for i < len(s) && s[i].name != "" {
		n = s[i].name
		if i+1 < len(s) && s[i+1].sign == '.' {
			i += 2
			continue
		}
		return n, i + 1
	}
	return n, i
}

// actions cuts at the commas that lie in no brackets.
func (s statement) actions() []statement {
	out, depth, from := []statement{}, 0, 0
	for i, t := range s {
		switch t.sign {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out, from = append(out, s[from:i]), i+1
			}
		}
	}
	return append(out, s[from:])
}

// has looks for a word that lies in no brackets.
func (s statement) has(words ...string) bool {
	depth := 0
	for i, t := range s {
		switch t.sign {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth <= 0 && s.is(i, words...) {
			return true
		}
	}
	return false
}

type judge struct {
	dangers []string
	what    string
	unread  bool
	made    map[string]bool // tables that this file makes itself
	drops   []string        // tables, judged at the end
	renamed map[string]string
}

func (r *judge) add(danger string, what ...string) {
	if !slices.Contains(r.dangers, danger) {
		r.dangers = append(r.dangers, danger)
	}
	if r.what == "" {
		r.what = strings.Join(slices.DeleteFunc(what, func(s string) bool { return s == "" }), ".")
	}
}

func key(n string) string { return strings.ToLower(n) }

// readSQL names what is dangerous in a file.
func readSQL(text string) (dangers []string, what string, unread bool) {
	r := &judge{dangers: []string{}, made: map[string]bool{}, renamed: map[string]string{}}
	all, whole := tokens(text)
	r.unread = !whole
	for _, s := range all {
		r.statement(s)
	}
	for _, t := range r.drops {
		if from, ok := r.renamed[key(t)]; ok && r.made[key(from)] {
			// SQLite changes a table by making a new one and giving it the name
			// of the old one. What is missing in it cannot be said for certain.
			r.add("type", t)
			r.unread = true
			continue
		}
		r.add("drop-table", t)
	}
	return r.dangers, r.what, r.unread
}

// Statements that take nothing away from the present version.
var harmless = []string{"INSERT", "UPDATE", "SELECT", "SET", "RESET", "COMMENT", "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE", "GRANT", "PRAGMA", "ANALYZE", "SHOW", "USE", "REPLACE", "UNLOCK", "VALUES"}

func (r *judge) statement(s statement) {
	switch {
	case s.is(0, "ALTER"):
		r.alter(s)
	case s.is(0, "DROP"):
		i := s.after(1, "TEMPORARY")
		switch {
		case s.is(i, "TABLE"):
			for _, a := range s[i+1:].actions() {
				t, _ := a.named(a.after(0, "IF", "EXISTS"))
				if !r.made[key(t)] || r.renamed[key(t)] != "" {
					r.drops = append(r.drops, t)
				}
			}
		case s.is(i, "SCHEMA", "DATABASE"):
			t, _ := s.named(s.after(i+1, "IF", "EXISTS"))
			r.add("drop-table", t)
		case s.is(i, "INDEX", "TRIGGER", "SEQUENCE", "EXTENSION", "POLICY", "RULE", "STATISTICS", "COLLATION"):
		default: // a view, a function or a type that may be in use
			r.unread = true
		}
	case s.is(0, "CREATE"):
		r.create(s)
	case s.is(0, "RENAME"):
		t, _ := s.named(s.after(1, "TABLE"))
		r.add("rename", t)
	case s.is(0, "TRUNCATE"):
		t, _ := s.named(s.after(1, "TABLE", "ONLY"))
		r.add("delete", t)
	case s.is(0, "LOCK"):
		t, _ := s.named(s.after(1, "TABLE", "TABLES", "ONLY"))
		r.add("lock-table", t)
	case s.is(0, "DELETE"):
		r.erase(s, 0)
	case s.is(0, "WITH"):
		for i := range s {
			if s.is(i, "DELETE") {
				r.erase(s, i)
			}
		}
	case s.is(0, harmless...):
		if s.is(0, "SELECT") && slices.ContainsFunc(s, func(t token) bool { return t.sign == '(' }) {
			r.unread = r.unread || !plainSelect(s)
		}
	default: // DO, CALL, EXECUTE, commands of a tool, a language that is not SQL
		r.unread = true
	}
}

// plainSelect: a function can do anything. These only read or set numbers.
func plainSelect(s statement) bool {
	for i := range s {
		if i > 0 && s[i].sign == '(' && s[i-1].word != "" && !s.is(i-1, "SETVAL", "MAX", "MIN", "COUNT", "COALESCE", "SET_CONFIG", "NEXTVAL", "CURRVAL", "NOW", "IN", "FROM", "AND", "OR", "WHERE", "AS", "SELECT", "GREATEST", "PG_GET_SERIAL_SEQUENCE", "EXISTS", "NOT") {
			return false
		}
	}
	return true
}

// erase looks for the condition of a DELETE on its own level of brackets.
func (r *judge) erase(s statement, i int) {
	j := i + 1
	if s.is(j, "FROM") {
		j++
	}
	t, _ := s.named(s.after(j, "ONLY"))
	depth := 0
	for k := i; k < len(s) && depth >= 0; k++ {
		switch {
		case s[k].sign == '(':
			depth++
		case s[k].sign == ')':
			depth--
		case depth == 0 && s.is(k, "WHERE", "LIMIT"):
			return
		}
	}
	if !r.made[key(t)] {
		r.add("delete", t)
	}
}

func (r *judge) create(s statement) {
	i := s.after(1, "OR", "REPLACE", "TEMPORARY", "TEMP", "UNLOGGED", "GLOBAL", "LOCAL", "UNIQUE", "FULLTEXT", "SPATIAL")
	switch {
	case s.is(i, "TABLE"):
		t, _ := s.named(s.after(i+1, "IF", "NOT", "EXISTS"))
		r.made[key(t)] = true
	case s.is(i, "INDEX"):
		if s.has("CONCURRENTLY") {
			return
		}
		for j := i + 1; j < len(s); j++ {
			if s.is(j, "ON") {
				if t, _ := s.named(s.after(j+1, "ONLY")); !r.made[key(t)] {
					r.add("lock-table", t)
				}
				return
			}
		}
		r.unread = true
	}
	// Everything else is only new.
}

// Words that do not name a column behind ADD or DROP.
var notColumns = []string{"CONSTRAINT", "INDEX", "KEY", "PRIMARY", "FOREIGN", "UNIQUE", "CHECK", "PARTITION", "FULLTEXT", "SPATIAL", "EXCLUDE"}

func (r *judge) alter(s statement) {
	i := s.after(1, "ONLINE", "IGNORE")
	if !s.is(i, "TABLE") {
		if s.is(i, "SEQUENCE", "INDEX", "DEFAULT", "EXTENSION", "ROLE", "USER", "POLICY", "SYSTEM", "PUBLICATION") {
			return
		}
		if s.is(i, "TYPE") && s.has("ADD") {
			return // a further value of a list
		}
		if s.has("RENAME") {
			t, _ := s.named(i + 1)
			r.add("rename", t)
			return
		}
		r.unread = true
		return
	}
	table, i := s.named(s.after(i+1, "IF", "EXISTS", "ONLY"))
	if table == "" || i >= len(s) {
		r.unread = true
		return
	}
	if s[i].sign == '*' {
		i++
	}
	fresh := r.made[key(table)]
	for _, a := range s[i:].actions() {
		r.action(table, fresh, a)
	}
}

func (r *judge) action(table string, fresh bool, a statement) {
	switch {
	case a.is(0, "DROP"):
		if a.is(1, "CONSTRAINT", "INDEX", "KEY", "PRIMARY", "FOREIGN", "CHECK") {
			return
		}
		if a.is(1, "PARTITION") {
			r.add("delete", table)
			return
		}
		c, _ := a.named(a.after(1, "COLUMN", "IF", "EXISTS"))
		if !fresh {
			r.add("drop-column", table, c)
		}
	case a.is(0, "RENAME"):
		if a.is(1, "CONSTRAINT", "INDEX", "KEY") {
			return
		}
		if a.is(1, "TO", "AS") {
			to, _ := a.named(2)
			r.renamed[key(to)] = table
			if !fresh {
				r.add("rename", table)
			}
			return
		}
		c, _ := a.named(a.after(1, "COLUMN"))
		if !fresh {
			r.add("rename", table, c)
		}
	case a.is(0, "CHANGE"):
		c, i := a.named(a.after(1, "COLUMN"))
		if to, _ := a.named(i); key(to) != key(c) {
			r.add("rename", table, c)
		} else {
			r.add("type", table, c)
		}
	case a.is(0, "MODIFY"):
		c, _ := a.named(a.after(1, "COLUMN"))
		r.add("type", table, c)
	case a.is(0, "ALTER"):
		if a.is(1, "INDEX", "CONSTRAINT", "CHECK") {
			return
		}
		c, i := a.named(a.after(1, "COLUMN"))
		switch {
		case fresh:
		case a.is(i, "TYPE") || a.is(i, "SET") && a.is(i+1, "DATA"):
			r.add("type", table, c)
		case a.is(i, "SET") && a.is(i+1, "NOT"):
			r.add("not-null", table, c)
		case a.is(i, "SET", "DROP", "ADD", "RESET", "RESTART"):
		default: // the form of other databases: ALTER COLUMN x int
			r.add("type", table, c)
		}
	case a.is(0, "ADD"):
		i := a.after(1, "COLUMN", "IF", "NOT", "EXISTS")
		if a.is(1, notColumns...) {
			// Building an index holds up everybody who wants to write.
			if !fresh && (a.is(1, "PRIMARY", "UNIQUE") || a.is(1, "CONSTRAINT") && a.has("PRIMARY", "UNIQUE")) && !a.has("USING") {
				r.add("lock-table", table)
			}
			return
		}
		if fresh {
			return
		}
		cols := []statement{a[min(i, len(a)):]}
		if len(cols[0]) > 0 && cols[0][0].sign == '(' { // MySQL: ADD (a int, b int)
			cols = cols[0][1:].actions()
		}
		for _, c := range cols {
			n, _ := c.named(0)
			for j := range c {
				if c.is(j, "NOT") && c.is(j+1, "NULL") && !c.has("DEFAULT", "GENERATED", "IDENTITY", "SERIAL", "BIGSERIAL", "SMALLSERIAL", "AUTO_INCREMENT") {
					r.add("not-null", table, n)
				}
			}
			if c.has("PRIMARY", "UNIQUE") {
				r.add("lock-table", table)
			}
		}
	case a.is(0, "ENABLE", "DISABLE", "OWNER", "SET", "RESET", "VALIDATE", "COMMENT", "ENGINE", "AUTO_INCREMENT", "ATTACH", "REPLICA", "CLUSTER", "INHERIT"):
	case a.is(0, "CONVERT", "DETACH"):
		r.add("type", table)
	default:
		r.unread = true
	}
}
