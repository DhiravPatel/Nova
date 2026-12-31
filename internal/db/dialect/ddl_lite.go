package dialect

import (
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// SQLite can change little of a table by itself; the rest is done by writing
// the table anew. Its own text is the only place with everything in it, so the
// text is taken apart, changed in one place and put together again.

type liteToken struct {
	text       string // as written
	start, end int
	word       string // small letters for words, the content for quoted names
	quoted     bool
}

// liteTokens leaves out spaces and comments.
func liteTokens(s string) []liteToken {
	var l []liteToken
	letter := func(c byte) bool {
		return c == '_' || c == '$' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; i < len(s); {
		start := i
		t := liteToken{start: i}
		switch c := s[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
			continue
		case strings.HasPrefix(s[i:], "--"):
			if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(s)
			}
			continue
		case strings.HasPrefix(s[i:], "/*"):
			if n := strings.Index(s[i+2:], "*/"); n >= 0 {
				i += n + 4
			} else {
				i = len(s)
			}
			continue
		case c == '\'' || c == '"' || c == '`' || c == '[':
			end := c
			if c == '[' {
				end = ']'
			}
			for i++; i < len(s); i++ {
				if s[i] == end {
					if c != '[' && i+1 < len(s) && s[i+1] == end {
						i++
						continue
					}
					break
				}
			}
			t.word = s[start+1 : min(i, len(s))]
			if c != '[' {
				t.word = strings.ReplaceAll(t.word, string(c)+string(c), string(c))
			}
			t.quoted = true
			i = min(i+1, len(s))
		case letter(c):
			for i < len(s) && letter(s[i]) {
				i++
			}
			t.word = strings.ToLower(s[start:i])
		default:
			i++
			t.word = s[start:i]
		}
		t.text, t.end = s[start:i], i
		l = append(l, t)
	}
	return l
}

// liteRule is a rule of a column or a table with its name, if it has one.
type liteRule struct {
	kind string // primary, not, null, unique, check, default, collate, references, generated, foreign
	name string
	text string
}

type liteColumn struct {
	name  string
	typ   string
	rules []liteRule
}

type liteDef struct {
	columns []liteColumn
	rules   []liteRule
	tail    string // WITHOUT ROWID, STRICT
}

var liteStarts = map[string]bool{"constraint": true, "primary": true, "not": true, "null": true, "unique": true, "check": true, "default": true, "collate": true, "references": true, "generated": true, "as": true, "foreign": true}

// split cuts a list at commas that are not inside of parentheses.
func split(l []liteToken) [][]liteToken {
	var out [][]liteToken
	depth, start := 0, 0
	for i, t := range l {
		switch {
		case t.quoted:
		case t.text == "(":
			depth++
		case t.text == ")":
			depth--
		case t.text == "," && depth == 0:
			out = append(out, l[start:i])
			start = i + 1
		}
	}
	return append(out, l[start:])
}

// liteRules cuts the rules behind a type. What belongs together, such as
// NOT NULL or ON DELETE SET NULL, stays together.
func liteRules(s string, l []liteToken) []liteRule {
	var out []liteRule
	for i := 0; i < len(l); {
		r := liteRule{}
		start := i
		if l[i].word == "constraint" && !l[i].quoted && i+1 < len(l) {
			r.name = l[i+1].word
			i += 2
			if i >= len(l) {
				break
			}
		}
		r.kind = l[i].word
		if r.kind == "as" {
			r.kind = "generated"
		}
		depth := 0
		for i++; i < len(l); i++ {
			t := l[i]
			if t.quoted {
				continue
			}
			if t.text == "(" {
				depth++
			}
			if t.text == ")" {
				depth--
			}
			if depth > 0 || !liteStarts[t.word] {
				continue
			}
			before := l[i-1].word
			switch {
			case t.word == "null" && (before == "not" || before == "set" || before == "default"), // NOT NULL, ON DELETE SET NULL
				t.word == "default" && before == "set",
				t.word == "as" && r.kind == "generated",
				t.word == "references" && r.kind == "foreign",
				t.word == "not" && r.kind == "references" && i+1 < len(l) && l[i+1].word == "deferrable":
				continue
			}
			break
		}
		r.text = s[l[start].start:l[i-1].end]
		out = append(out, r)
	}
	return out
}

func readLite(sql string) (liteDef, error) {
	var d liteDef
	odd := fault.New(422, "DBS-SQLITE-FORM", "NOVA cannot take the text of this table apart.", "Change it in the query window.")
	l := liteTokens(sql)
	open := -1
	for i, t := range l {
		if !t.quoted && (t.word == "as" || t.word == "virtual") {
			return d, odd
		}
		if t.text == "(" {
			open = i
			break
		}
	}
	depth, end := 0, -1
	for i := max(open, 0); i < len(l) && open >= 0; i++ {
		if l[i].text == "(" {
			depth++
		}
		if l[i].text == ")" {
			if depth--; depth == 0 {
				end = i
				break
			}
		}
	}
	if end < 0 {
		return d, odd
	}
	if end+1 < len(l) {
		d.tail = sql[l[end+1].start:l[len(l)-1].end]
	}
	for _, p := range split(l[open+1 : end]) {
		if len(p) == 0 {
			return d, odd
		}
		if !p[0].quoted && liteStarts[p[0].word] {
			d.rules = append(d.rules, liteRules(sql, p)...)
			continue
		}
		c := liteColumn{name: p[0].word}
		if !p[0].quoted {
			c.name = p[0].text
		}
		i, depth := 1, 0
		for ; i < len(p); i++ {
			if p[i].text == "(" {
				depth++
			}
			if p[i].text == ")" {
				depth--
			}
			if depth == 0 && !p[i].quoted && liteStarts[p[i].word] {
				break
			}
		}
		if i > 1 {
			c.typ = sql[p[1].start:p[i-1].end]
		}
		c.rules = liteRules(sql, p[i:])
		d.columns = append(d.columns, c)
	}
	return d, nil
}

func (x liteDef) write(d *lang, name string) string {
	var l []string
	for _, c := range x.columns {
		s := d.q(c.name)
		if c.typ != "" {
			s += " " + c.typ
		}
		for _, r := range c.rules {
			s += " " + r.text
		}
		l = append(l, s)
	}
	for _, r := range x.rules {
		l = append(l, r.text)
	}
	s := "CREATE TABLE " + d.q(name) + " (\n  " + strings.Join(l, ",\n  ") + "\n)"
	if x.tail != "" {
		s += " " + x.tail
	}
	return s
}

// inner is the text between the first parenthesis of a rule and its partner.
func (r liteRule) inner() string {
	l := liteTokens(r.text)
	depth, start := 0, -1
	for _, t := range l {
		switch t.text {
		case "(":
			if depth++; start < 0 {
				start = t.end
			}
		case ")":
			if depth--; depth == 0 {
				return strings.TrimSpace(r.text[start:t.start])
			}
		}
	}
	return ""
}

// mentions tells whether a text of SQL uses a name.
func mentions(sql, name string) bool {
	for _, t := range liteTokens(sql) {
		if strings.EqualFold(t.word, name) && !strings.HasPrefix(t.text, "'") {
			return true
		}
	}
	return false
}
