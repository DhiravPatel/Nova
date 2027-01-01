package edt

import (
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Style is what .editorconfig of the project says about a file. Reading it
// runs nothing (rule EDT-R3).
type Style struct {
	IndentWith string `json:"indentWith,omitempty"` // tab or space
	IndentSize int    `json:"indentSize,omitempty"`
	TabWidth   int    `json:"tabWidth,omitempty"`
	Trim       *bool  `json:"trimSpaces,omitempty"`
	FinalLine  *bool  `json:"finalLine,omitempty"`
	LineEnds   string `json:"lineEnds,omitempty"`
}

func styleOf(file safefs.Name) *Style {
	props := map[string]string{}
	found := false
	dir := file.Parent()
	for range 40 {
		text, ok := readConfig(dir)
		if ok {
			found = true
			rel := strings.TrimPrefix(strings.TrimPrefix(string(file), string(dir)), "/")
			p, root := configFor(text, rel)
			for k, v := range p {
				if _, nearer := props[k]; !nearer {
					props[k] = v
				}
			}
			if root {
				break
			}
		}
		if dir == "/" {
			break
		}
		dir = dir.Parent()
	}
	if !found || len(props) == 0 {
		return nil
	}
	s := &Style{}
	num := func(k string) int { n, _ := strconv.Atoi(props[k]); return min(max(n, 0), 32) }
	flag := func(k string) *bool {
		switch props[k] {
		case "true", "false":
			v := props[k] == "true"
			return &v
		}
		return nil
	}
	if v := props["indent_style"]; v == "tab" || v == "space" {
		s.IndentWith = v
	}
	s.IndentSize, s.TabWidth = num("indent_size"), num("tab_width")
	if props["indent_size"] == "tab" {
		s.IndentSize = s.TabWidth
	}
	if s.TabWidth == 0 {
		s.TabWidth = s.IndentSize
	}
	s.Trim, s.FinalLine = flag("trim_trailing_whitespace"), flag("insert_final_newline")
	if v := props["end_of_line"]; v == "lf" || v == "crlf" || v == "cr" {
		s.LineEnds = v
	}
	return s
}

func readConfig(dir safefs.Name) (string, bool) {
	d, err := safefs.Open(dir)
	if err != nil {
		return "", false
	}
	defer d.Close()
	f, _, err := d.OpenFile(".editorconfig")
	if err != nil {
		return "", false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	return string(b), err == nil
}

// configFor returns the values for a file; later sections win.
func configFor(text, rel string) (props map[string]string, root bool) {
	props = map[string]string{}
	section, here := false, false
	for l := range strings.Lines(strings.TrimPrefix(text, "\uFEFF")) {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if l[0] == '[' && l[len(l)-1] == ']' {
			section, here = true, matches(l[1:len(l)-1], rel)
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.ToLower(strings.TrimSpace(v))
		if !section {
			root = root || k == "root" && v == "true"
		} else if here {
			props[k] = v
		}
	}
	return props, root
}

var numbers = regexp.MustCompile(`^(-?\d+)\.\.(-?\d+)$`)

// matches knows the patterns of .editorconfig: * ? ** [abc] {a,b} {1..3}.
func matches(pattern, rel string) bool {
	r := glob(pattern)
	if r == nil {
		return false
	}
	if !strings.Contains(pattern, "/") {
		rel = path.Base(rel)
	}
	return r.MatchString(rel)
}

// glob makes an expression of such a pattern, or nothing.
func glob(pattern string) *regexp.Regexp {
	if len(pattern) > 500 {
		return nil
	}
	pattern = strings.TrimPrefix(pattern, "/")
	var b strings.Builder
	depth := 0
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(pattern[i:], ']')
			if end < 2 {
				b.WriteString(`\[`)
				continue
			}
			set := pattern[i+1 : i+end]
			b.WriteByte('[')
			if set[0] == '!' {
				b.WriteByte('^')
				set = set[1:]
			}
			b.WriteString(strings.NewReplacer(`\`, `\\`, "[", `\[`, "^", `\^`).Replace(set) + "]")
			i += end
		case '{':
			end := strings.IndexByte(pattern[i:], '}')
			if end > 0 {
				if m := numbers.FindStringSubmatch(pattern[i+1 : i+end]); m != nil {
					lo, _ := strconv.Atoi(m[1])
					hi, _ := strconv.Atoi(m[2])
					var alt []string
					for n := lo; n <= hi && len(alt) < 1000; n++ {
						alt = append(alt, strconv.Itoa(n))
					}
					b.WriteString("(?:" + strings.Join(alt, "|") + ")")
					i += end
					continue
				}
				if !strings.Contains(pattern[i:i+end], ",") {
					b.WriteString(`\{`)
					continue
				}
			}
			depth++
			b.WriteString("(?:")
		case '}':
			if depth > 0 {
				depth--
				b.WriteByte(')')
			} else {
				b.WriteString(`\}`)
			}
		case ',':
			if depth > 0 {
				b.WriteByte('|')
			} else {
				b.WriteByte(',')
			}
		case '\\':
			if i+1 < len(pattern) {
				i++
				b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	r, err := regexp.Compile("^" + b.String() + "$")
	if err != nil {
		return nil
	}
	return r
}
