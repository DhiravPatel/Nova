package compose

import (
	"strings"
)

// Variable is one that a file asks for.
type Variable struct {
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
	// Missing: it has no value, and the file brings none for this case.
	Missing bool `json:"missing,omitempty"`
	// Needed: the file itself says that it does not work without.
	Needed bool   `json:"needed,omitempty"`
	Secret bool   `json:"secret,omitempty"`
	Hint   string `json:"hint,omitempty"` // what the file says about it
}

// fill replaces variables in all values, never in names.
func (r *reader) fill(n *node) {
	if n == nil {
		return
	}
	switch n.kind {
	case 's':
		if strings.ContainsRune(n.text, '$') {
			n.text, n.secret = r.expand(n, n.text, 0)
		}
	case 'l':
		for _, x := range n.list {
			r.fill(x)
		}
	case 'm':
		for _, k := range n.keys {
			if !strings.HasPrefix(k.name, "x-") {
				r.fill(k.val)
			}
		}
	}
}

func nameStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func nameByte(c byte) bool  { return nameStart(c) || c >= '0' && c <= '9' }

// expand follows the rules of Compose: $A, ${A}, ${A:-b}, ${A-b}, ${A:?b},
// ${A?b}, ${A:+b}, ${A+b}, and $$ for one sign.
func (r *reader) expand(n *node, s string, depth int) (string, bool) {
	var b strings.Builder
	secret := false
	wrong := func() (string, bool) {
		r.at(n, "variable", "This use of a variable cannot be read: "+clip(s)+".", "Write ${NAME}, or $$ for the sign itself.")
		return s, secret
	}
	if depth > 10 {
		return wrong()
	}
	for i := 0; i < len(s); {
		if s[i] != '$' {
			j := strings.IndexByte(s[i:], '$')
			if j < 0 {
				j = len(s) - i
			}
			b.WriteString(s[i : i+j])
			i += j
			continue
		}
		if i++; i == len(s) {
			return wrong()
		}
		switch c := s[i]; {
		case c == '$':
			b.WriteByte('$')
			i++
		case nameStart(c):
			j := i
			for j < len(s) && nameByte(s[j]) {
				j++
			}
			v, _, sec := r.value(n, s[i:j], "", "")
			b.WriteString(v)
			secret = secret || sec
			i = j
		case c == '{':
			end, level := -1, 0
			for j := i; j < len(s); j++ {
				if s[j] == '{' {
					level++
				} else if s[j] == '}' {
					if level--; level == 0 {
						end = j
						break
					}
				}
			}
			if end < 0 {
				return wrong()
			}
			in := s[i+1 : end]
			j := 0
			for j < len(in) && nameByte(in[j]) {
				j++
			}
			if j == 0 || !nameStart(in[0]) {
				return wrong()
			}
			name, rest := in[:j], in[j:]
			op, word := "", ""
			for _, o := range []string{":-", ":?", ":+", "-", "?", "+"} {
				if strings.HasPrefix(rest, o) {
					op, word = o, rest[len(o):]
					break
				}
			}
			if op == "" && rest != "" {
				return wrong()
			}
			v, useWord, sec := r.value(n, name, op, word)
			if useWord {
				var more bool
				v, more = r.expand(n, word, depth+1)
				sec = sec || more
			}
			b.WriteString(v)
			secret = secret || sec
			i = end + 1
		default:
			return wrong()
		}
	}
	return b.String(), secret
}

func (r *reader) value(n *node, name, op, word string) (v string, useWord, secret bool) {
	v, set := r.in.Values[name]
	there := set && (v != "" || !strings.HasPrefix(op, ":"))
	x := Variable{Name: name, File: n.file, Line: n.line, Secret: r.in.Secrets[name]}
	switch strings.TrimPrefix(op, ":") {
	case "-":
		useWord = !there
	case "+":
		if there {
			useWord = true
		}
		v = ""
	case "?":
		x.Missing, x.Needed = !there, !there
		if !strings.Contains(word, "$") {
			x.Hint = clip(word)
		}
	default:
		x.Missing = !set || v == ""
	}
	r.variable(x)
	return v, useWord, x.Secret && !useWord && v != ""
}

func (r *reader) variable(x Variable) {
	for i := range r.out.Variables {
		if y := &r.out.Variables[i]; y.Name == x.Name {
			if x.Missing && !y.Missing || x.Needed && !y.Needed {
				y.Missing, y.Needed, y.File, y.Line, y.Hint = x.Missing, x.Needed, x.File, x.Line, x.Hint
			}
			return
		}
	}
	r.out.Variables = append(r.out.Variables, x)
}

func clip(s string) string {
	if r := []rune(s); len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}
