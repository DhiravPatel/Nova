package weak

import (
	"errors"
	"strings"
)

// toml reads what lock files of Python and pyproject.toml hold: tables, lists
// of tables, texts, lists and small tables in one line. Numbers, dates and
// true or false stay texts. What does not fit is an error.
func toml(s string) (map[string]any, error) {
	p := &tomlReader{s: s}
	root := map[string]any{}
	at := root
	for {
		p.blank(true)
		if p.end() {
			return root, nil
		}
		if p.s[p.i] == '[' {
			p.i++
			list := p.take('[')
			keys, err := p.path()
			if err != nil || !p.take(']') || list && !p.take(']') {
				return nil, errToml
			}
			if at, err = table(root, keys, list); err != nil {
				return nil, err
			}
		} else if err := p.pair(at, 0); err != nil {
			return nil, err
		}
		p.blank(false)
		if !p.end() && p.s[p.i] != '\n' {
			return nil, errToml
		}
	}
}

var errToml = errors.New("this file is not written as expected")

type tomlReader struct {
	s string
	i int
}

func (p *tomlReader) end() bool { return p.i >= len(p.s) }

func (p *tomlReader) take(c byte) bool {
	if !p.end() && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

// blank leaves out spaces and notes, with lines also the ends of lines.
func (p *tomlReader) blank(lines bool) {
	for !p.end() {
		switch c := p.s[p.i]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' && lines:
			p.i++
		case c == '#':
			for !p.end() && p.s[p.i] != '\n' {
				p.i++
			}
		default:
			return
		}
	}
}

func (p *tomlReader) path() ([]string, error) {
	var out []string
	for {
		p.blank(false)
		if p.end() {
			return nil, errToml
		}
		if c := p.s[p.i]; c == '"' || c == '\'' {
			t, err := p.text()
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		} else {
			from := p.i
			for !p.end() && (p.s[p.i] == '-' || p.s[p.i] == '_' || p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i]|32 >= 'a' && p.s[p.i]|32 <= 'z') {
				p.i++
			}
			if p.i == from {
				return nil, errToml
			}
			out = append(out, p.s[from:p.i])
		}
		p.blank(false)
		if !p.take('.') {
			return out, nil
		}
		if len(out) > 20 {
			return nil, errToml
		}
	}
}

func table(root map[string]any, keys []string, list bool) (map[string]any, error) {
	at := root
	for i, k := range keys {
		switch x := at[k].(type) {
		case nil:
			n := map[string]any{}
			if list && i == len(keys)-1 {
				at[k] = []any{n}
			} else {
				at[k] = n
			}
			at = n
		case map[string]any:
			at = x
		case []any:
			if list && i == len(keys)-1 {
				n := map[string]any{}
				at[k] = append(x, n)
				return n, nil
			}
			if len(x) == 0 {
				return nil, errToml
			}
			n, ok := x[len(x)-1].(map[string]any)
			if !ok {
				return nil, errToml
			}
			at = n
		default:
			return nil, errToml
		}
	}
	return at, nil
}

func (p *tomlReader) pair(at map[string]any, depth int) error {
	keys, err := p.path()
	if err != nil || !p.take('=') {
		return errToml
	}
	v, err := p.value(depth)
	if err != nil {
		return err
	}
	if at, err = table(at, keys[:len(keys)-1], false); err != nil {
		return err
	}
	at[keys[len(keys)-1]] = v
	return nil
}

func (p *tomlReader) value(depth int) (any, error) {
	if p.blank(false); p.end() || depth > 20 {
		return nil, errToml
	}
	switch c := p.s[p.i]; c {
	case '"', '\'':
		return p.text()
	case '[':
		p.i++
		out := []any{}
		for {
			if p.blank(true); p.take(']') {
				return out, nil
			}
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			p.blank(true)
			if !p.take(',') {
				if p.take(']') {
					return out, nil
				}
				return nil, errToml
			}
		}
	case '{':
		p.i++
		out := map[string]any{}
		for {
			if p.blank(true); p.take('}') {
				return out, nil
			}
			if err := p.pair(out, depth+1); err != nil {
				return nil, err
			}
			p.blank(true)
			if !p.take(',') {
				if p.take('}') {
					return out, nil
				}
				return nil, errToml
			}
		}
	}
	from := p.i
	for !p.end() && !strings.ContainsRune(",]}#\n\r", rune(p.s[p.i])) {
		p.i++
	}
	t := strings.TrimSpace(p.s[from:p.i])
	if t == "" {
		return nil, errToml
	}
	return t, nil
}

func (p *tomlReader) text() (string, error) {
	q := p.s[p.i]
	if three := strings.Repeat(string(q), 3); strings.HasPrefix(p.s[p.i:], three) {
		p.i += 3
		for from := p.i; p.i < len(p.s); p.i++ {
			if q == '"' && p.s[p.i] == '\\' {
				p.i++
				continue
			}
			if strings.HasPrefix(p.s[p.i:], three) {
				t := p.s[from:p.i]
				p.i += 3
				return t, nil
			}
		}
		return "", errToml
	}
	p.i++
	var b strings.Builder
	for ; !p.end() && p.s[p.i] != '\n'; p.i++ {
		c := p.s[p.i]
		if c == q {
			p.i++
			return b.String(), nil
		}
		if c == '\\' && q == '"' {
			if p.i++; p.end() {
				break
			}
			switch c = p.s[p.i]; c {
			case '"', '\\':
			case 'n':
				c = '\n'
			case 't':
				c = '\t'
			default: // names and versions have no others
				b.WriteByte('\\')
			}
		}
		b.WriteByte(c)
	}
	return "", errToml
}
