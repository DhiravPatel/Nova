// Package unitfile reads and writes definitions of systemd: which lines are in
// effect, what each may contain, and how a value has to be quoted. Core uses
// it to explain and to check early; the Privileged Helper uses it to decide.
package unitfile

import (
	"fmt"
	"slices"
	"strings"
)

// Line is one setting as it stands in a file. Long values over several lines
// are joined; N is the first line.
type Line struct {
	N       int    `json:"n"`
	Section string `json:"section"`
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// Problem is a line that cannot be used, and what would be possible instead.
type Problem struct {
	N       int
	Word    string
	Text    string // a sentence about the word
	Allowed string
}

func (p *Problem) Error() string { return fmt.Sprintf("Line %d: %s", p.N, p.Text) }

const maxText = 64 << 10

// Parse splits a text as systemd does.
func Parse(text string) ([]Line, *Problem) {
	var out []Line
	if len(text) > maxText {
		return nil, &Problem{N: 1, Text: "The text is too long.", Allowed: "At most 64 KB."}
	}
	section := ""
	rows := strings.Split(text, "\n")
	for i := 0; i < len(rows); i++ {
		n, s := i+1, trim(rows[i])
		if c := strings.IndexFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }); c >= 0 {
			return out, &Problem{N: n, Text: "It contains a character that cannot be shown.", Allowed: "Write only ordinary text."}
		}
		if s == "" || s[0] == '#' || s[0] == ';' {
			continue
		}
		for goesOn(s) && i+1 < len(rows) {
			i++
			next := trim(rows[i])
			if next != "" && (next[0] == '#' || next[0] == ';') { // comments inside are left out
				continue
			}
			s = trim(strings.TrimSuffix(s, `\`)) + " " + next
		}
		if s[0] == '[' {
			if !strings.HasSuffix(s, "]") {
				return out, &Problem{N: n, Word: s, Text: quoted(s) + " is not the name of a section.", Allowed: "Write [Unit], [Service] or [Timer]."}
			}
			section = s[1 : len(s)-1]
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return out, &Problem{N: n, Word: s, Text: quoted(cut(s)) + " is not a setting.", Allowed: "Write a name, an equals sign and a value, such as: Restart=always"}
		}
		if section == "" {
			return out, &Problem{N: n, Word: k, Text: quoted(trim(k)) + " stands before the first section.", Allowed: "Begin with a line such as [Service]."}
		}
		out = append(out, Line{n, section, trim(k), trim(v)})
	}
	return out, nil
}

// trim takes away what systemd does, and nothing else.
func trim(s string) string { return strings.Trim(s, " \t\r") }

// goesOn: two backslashes at the end are one that is meant.
func goesOn(s string) bool {
	return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1
}

func quoted(s string) string { return `"` + s + `"` }

func cut(s string) string {
	if len(s) > 60 {
		return strings.ToValidUTF8(s[:60], "") + "…"
	}
	return s
}

// File is one of the files whose sum is a service, in the order of effect.
type File struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// Setting is a line with its origin. Over names the file that cancels it.
type Setting struct {
	Line
	Path string `json:"path"`
	Over string `json:"over,omitempty"`
}

// aliases are older names of the same setting.
var aliases = map[string]string{"MemoryLimit": "MemoryMax", "StartLimitInterval": "StartLimitIntervalSec", "BlockIOWeight": "IOWeight", "CPUShares": "CPUWeight"}

// Merge puts the files together: a later value replaces an earlier one, lists
// grow, and an empty value clears what stood before.
func Merge(files []File) []Setting {
	out := []Setting{}
	for _, f := range files {
		l, _ := Parse(f.Text) // what can be read before a mistake
		for _, x := range l {
			name := func(k string) string {
				if a := aliases[k]; a != "" {
					return a
				}
				return k
			}
			d := Find(x.Section, name(x.Key))
			list := d == nil || d.List
			if !list || x.Value == "" {
				for i := range out {
					o := &out[i]
					same := name(o.Key) == name(x.Key) || d != nil && d.Kind == Trigger && Find(o.Section, o.Key) != nil && Find(o.Section, o.Key).Kind == Trigger
					if o.Over == "" && o.Section == x.Section && same {
						o.Over = f.Path
					}
				}
			}
			out = append(out, Setting{x, f.Path, ""})
		}
	}
	return out
}

// Value is the one in effect of a setting that has a single value.
func Value(l []Setting, section, key string) (Setting, bool) {
	for _, s := range slices.Backward(l) {
		if s.Section == section && s.Key == key && s.Over == "" && s.Value != "" {
			return s, true
		}
	}
	return Setting{}, false
}

// Values are all in effect of a list.
func Values(l []Setting, section, key string) []string {
	out := []string{}
	for _, s := range l {
		if s.Section == section && s.Key == key && s.Over == "" && s.Value != "" {
			out = append(out, s.Value)
		}
	}
	return out
}

// Arg quotes one word of a start line, so that the program receives exactly
// this text: no variable, no specifier and no separator is read from it.
func Arg(s string) string { return word(s, true) }

// Plain quotes a word in which only specifiers have a meaning, such as a
// variable: NAME=value.
func Plain(s string) string { return word(s, false) }

func word(s string, dollar bool) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s)
	if dollar {
		s = strings.ReplaceAll(s, "$", "$$")
	}
	if s != "" && !strings.ContainsAny(s, " \t'\";\\#") {
		return s
	}
	return `"` + s + `"`
}

// Text makes a value of one line in which only the percent sign is special.
func Text(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// Words splits a start line as systemd does, for showing it.
func Words(s string) ([]string, bool) {
	var out []string
	var b strings.Builder
	in, open := false, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 's':
				b.WriteByte(' ')
			case '\\', '"', '\'', ' ', ';':
				b.WriteByte(s[i])
			default: // numbers of characters and the like are not read here
				return append(out, b.String()), false
			}
			in = true
		case open != 0:
			if c == open {
				open = 0
			} else {
				b.WriteByte(c)
			}
		case (c == '"' || c == '\'') && !in:
			open, in = c, true
		case c == ' ' || c == '\t':
			if in {
				out = append(out, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, b.String())
	}
	return out, open == 0
}
