package logs

import (
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline/scan"
)

var fieldName = regexp.MustCompile(`^[A-Za-z_@][A-Za-z0-9_.@-]{0,60}$`)

// parse reads what a person has typed (LOG-03):
//
//	timeout payment        both words
//	"connection refused"   exactly this
//	-health                not this word
//	status:500  status>=500  duration>200  path:/api*   fields
//	/time(d )?out/         a pattern
func parse(text string) (q scan.Query, err error) {
	if len(text) > 2000 {
		return q, fault.Invalid("text", "Search for at most 2,000 characters.")
	}
	s := strings.TrimSpace(text)
	for s != "" {
		not := false
		if s[0] == '-' && len(s) > 1 && s[1] != ' ' {
			not, s = true, s[1:]
		}
		if s[0] == '/' {
			if i := patternEnd(s); i > 1 && (i+1 == len(s) || s[i+1] == ' ') {
				if not || q.Expr != "" {
					return q, fault.Invalid("text", "Use one pattern between slashes, and not with a minus.")
				}
				q.Expr = strings.ReplaceAll(s[1:i], `\/`, `/`)
				s = strings.TrimLeft(s[i+1:], " ")
				continue
			}
		}
		var w string
		quoted := s[0] == '"'
		w, s = token(s)
		if w == "" {
			continue
		}
		if c, ok := condition(w); ok && !quoted {
			if not {
				switch c.Op {
				case "=":
					c.Op = "!"
				default:
					return q, fault.Invalid("text", "A minus can stand before a word or a field with a colon.")
				}
			}
			q.Fields = append(q.Fields, c)
			continue
		}
		w = strings.ToLower(w)
		if not {
			q.Not = append(q.Not, w)
		} else {
			q.Words = append(q.Words, w)
		}
	}
	return q, q.Check()
}

func patternEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '/':
			return i
		}
	}
	return -1
}

// token takes the next word. Quotes can begin it or stand behind a field.
func token(s string) (w, rest string) {
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"' && (in || b.Len() == 0 || strings.ContainsRune(":=<>", rune(s[i-1]))):
			in = !in
			if !in {
				return b.String(), strings.TrimLeft(s[i+1:], " ")
			}
		case s[i] == '\\' && in && i+1 < len(s) && s[i+1] == '"':
			i++
			b.WriteByte('"')
		case s[i] == ' ' && !in:
			return b.String(), strings.TrimLeft(s[i:], " ")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), ""
}

func condition(w string) (c scan.Cond, ok bool) {
	i := strings.IndexAny(w, ":<>")
	if i < 1 || !fieldName.MatchString(w[:i]) {
		return c, false
	}
	c.Name, c.Value = w[:i], w[i+1:]
	switch w[i] {
	case ':':
		c.Op = "="
		// http://x and C:\x are words.
		if strings.HasPrefix(c.Value, "//") || strings.HasPrefix(c.Value, `\`) || c.Value == "" || c.Value[0] == ':' {
			return c, false
		}
	case '>', '<':
		c.Op = string(w[i])
		if v, same := strings.CutPrefix(c.Value, "="); same {
			c.Value, c.Op = v, map[string]string{">": "]", "<": "["}[c.Op]
		}
		if c.Value == "" || !strings.ContainsAny(c.Value, "0123456789") {
			return c, false
		}
	}
	return c, true
}
