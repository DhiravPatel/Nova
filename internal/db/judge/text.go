package judge

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// Count writes the question how many rows an UPDATE or DELETE would change,
// with the same condition. Named inputs stay, so the answer goes through Bind.
// ok is false where it cannot be written safely: joins of MySQL, changes inside
// of WITH, MERGE, placeholders that are already bound.
func (s Statement) Count() (sql string, ok bool) {
	with, from, limited, ok := s.rowsOf()
	if !ok {
		return "", false
	}
	if limited {
		return s.checked(with + "SELECT count(*) FROM (SELECT 1 FROM " + from + ") AS nova_rows")
	}
	return s.checked(with + "SELECT count(*) FROM " + from)
}

// Before writes the question for the rows as they are before the change, each
// once and with all columns. The rules are those of Count.
func (s Statement) Before() (sql string, ok bool) {
	with, from, _, ok := s.rowsOf()
	if !ok {
		return "", false
	}
	return s.checked(with + "SELECT * FROM " + from)
}

// rowsOf writes the part behind FROM. The changed table stands there alone,
// others move into EXISTS, so no row comes twice and * means only its columns.
func (s Statement) rowsOf() (with, from string, limited, ok bool) {
	f := s.source
	if f == nil {
		return "", "", false, false
	}
	for _, t := range s.toks {
		if t.class == tSlot {
			return "", "", false, false // a number would lose its value
		}
	}
	if f.main > 0 {
		with = s.raw(0, f.main) + " "
	}
	from = s.raw(f.table[0], f.table[1])
	where := s.raw(f.where[0], f.where[1])
	if others := s.raw(f.others[0], f.others[1]); others != "" {
		from += " WHERE EXISTS (SELECT 1 FROM " + others
		if where != "" {
			from += " WHERE " + where
		}
		from += ")"
	} else if where != "" {
		from += " WHERE " + where
	}
	if rest := s.raw(f.rest[0], f.rest[1]); rest != "" {
		from, limited = from+" "+rest, true
	}
	return with, from, limited, true
}

// checked lets a text of our own pass only if it is judged as reading.
func (s Statement) checked(sql string) (string, bool) {
	list, err := Split(s.kind, sql)
	if err != nil || len(list) != 1 || !list[0].Reads {
		return "", false
	}
	return sql, true
}

// Limit adds a limit of n rows to a plain reading statement without its own.
func (s Statement) Limit(n int) (string, bool) {
	end := len(s.toks)
	if n < 1 || !s.Reads || s.marked || s.Verb != "select" && s.Verb != "table" ||
		s.find(0, end, "limit", "fetch", "procedure") < end {
		return s.Text, false
	}
	// SQLite knows LIMIT neither behind VALUES nor OFFSET before it.
	if s.kind != db.Postgres && s.find(0, end, "values", "offset", "for") < end {
		return s.Text, false
	}
	if out, ok := s.checked(s.Text + "\nLIMIT " + strconv.Itoa(n)); ok {
		return out, true
	}
	return s.Text, false
}

// each calls fn for every token of a text, comments included.
func each(kind, text string, fn func(token) error) error {
	l, err := newLexer(kind, text)
	if err != nil {
		return err
	}
	for {
		t, err := l.next()
		if err != nil {
			return err
		}
		if t.class == tEnd {
			return nil
		}
		if err := fn(t); err != nil {
			return err
		}
	}
}

// Inputs are the named placeholders (:name) of a text, each once, in order.
func Inputs(kind, text string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	err := each(kind, text, func(t token) error {
		if t.class == tInput && !seen[t.low(text)] {
			seen[t.low(text)] = true
			out = append(out, t.low(text))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Bind replaces :name by the placeholders of the database and returns the
// values in their order. A value never becomes part of the text. It takes one
// statement, because the database wants exactly the values of that one.
func Bind(kind, text string, values map[string]db.Cell) (string, []db.Cell, error) {
	var b strings.Builder
	var args []db.Cell
	numbers := map[string]int{}
	last, slot := 0, -1
	first := ""
	err := each(kind, text, func(t token) error {
		if first == "" && t.class == tWord {
			first = t.low(text)
		}
		if t.class == tSlot && slot < 0 {
			slot = int(t.start)
		}
		if t.class != tInput {
			return nil
		}
		v, ok := values[t.low(text)]
		if !ok {
			return failAt(text, int(t.start), fmt.Sprintf("The input %q has no value.", t.low(text)))
		}
		b.WriteString(text[last:t.start])
		last = int(t.end)
		if kind != db.Postgres {
			args = append(args, v)
			b.WriteByte('?')
			return nil
		}
		n := numbers[t.low(text)]
		if n == 0 {
			args = append(args, v)
			n = len(args)
			numbers[t.low(text)] = n
		}
		b.WriteString("$" + strconv.Itoa(n))
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	// PREPARE and CREATE FUNCTION have numbers of their own.
	if slot >= 0 && (len(args) > 0 || first != "prepare" && first != "create") {
		what := "?"
		if kind == db.Postgres {
			what = "$1"
		}
		return "", nil, failAt(text, slot, fmt.Sprintf("Placeholders like %s have no value here. Write a name instead, for example :id.", what))
	}
	b.WriteString(text[last:])
	return b.String(), args, nil
}

// Cover replaces literal values by … for the history and for statements of
// others. Names and structure stay, comments go, since they may hold values
// too. A text that cannot be cut into tokens is covered as a whole.
func Cover(kind, text string) string {
	var b strings.Builder
	last := 0
	var prev token  // no comment
	var held string // a quoted name of SQLite, until the next sign is known
	flush := func(dot bool) {
		if held != "" && !dot {
			held = "…" // SQLite takes "x" for a text if there is no such column
		}
		b.WriteString(held)
		held = ""
	}
	err := each(kind, text, func(t token) error {
		gap := text[last:t.start]
		last = int(t.end)
		if t.class == tComment {
			gap = " "
		}
		flush(t.is("."))
		b.WriteString(gap)
		switch raw := text[t.start:t.end]; {
		case t.class == tComment:
			return nil
		case t.class == tText, t.class == tNumber, t.class == tDouble:
			b.WriteString("…")
		case t.class == tName && kind == db.SQLite && raw[0] == '"' && !prev.is(".") && !(prev.class == tWord && tableWords[prev.low(text)]):
			held = raw
		default:
			b.WriteString(raw)
		}
		prev = t
		return nil
	})
	if err != nil {
		return "…"
	}
	flush(false)
	return strings.Trim(b.String(), " \t\n\v\f\r")
}

var tableWords = set("from join into update table")
