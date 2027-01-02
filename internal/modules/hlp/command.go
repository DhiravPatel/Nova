package hlp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// The command behind a click (HLP-01). It is built from the action and the
// values that were sent with it. Nothing is run and nothing is looked up, so
// the answer never says more than the person has said.

// Word is one part of a command with its meaning.
type Word struct {
	Text string `json:"text"`
	Why  string `json:"why,omitempty"`
}

// Line is one command.
type Line struct {
	Words []Word `json:"words"`
	Text  string `json:"text"` // the whole line, for copying
	// Root tells that the line needs the rights of root.
	Root bool `json:"root,omitempty"`
}

// CommandIn names an action with the values that were sent, or an entry of the
// audit log with its object.
type CommandIn struct {
	Action string          `json:"action"`
	Input  json.RawMessage `json:"input,omitempty"`
	Name   string          `json:"name,omitempty"` // of the object, if the values are not known
}

// CommandOut is the answer. Without lines there is no counterpart.
type CommandOut struct {
	Action string `json:"action"`
	Title  string `json:"title"`
	Lines  []Line `json:"lines"`
	// Says is HLP-01-E1 when several commands are needed.
	Says string `json:"says,omitempty"`
	// Differs names what NOVA does besides the bare command.
	Differs []string `json:"differs"`
	// Blanks tells that the line has words in capitals that have to be filled in.
	Blanks bool `json:"blanks,omitempty"`
}

const mostWords = 50 // of the things that one line names

// builder collects the lines. Its readers take values out of the input.
type builder struct {
	in      map[string]any
	name    string
	read    map[string]bool // fields that were asked for, for the tests
	secrets *redact.Redactor
	lines   []Line
	differs []string
	blanks  bool
}

func (b *builder) value(path string) any {
	if b.read != nil {
		b.read[path] = true
	}
	var v any = b.in
	for p := range strings.SplitSeq(path, ".") {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}

// str is a text of the input, or what stands for a missing one.
func (b *builder) str(path string) string { s, _ := b.value(path).(string); return s }
func (b *builder) yes(path string) bool   { v, _ := b.value(path).(bool); return v }
func (b *builder) num(path string) (float64, bool) {
	v, ok := b.value(path).(float64)
	return v, ok
}

// list reads texts, or one field of things.
func (b *builder) list(path, field string) (out []string) {
	l, _ := b.value(path).([]any)
	if b.read != nil && field != "" {
		b.read[path+"."+field] = true
	}
	for _, v := range l {
		if field != "" {
			m, _ := v.(map[string]any)
			v = m[field]
		}
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// or takes the first value that is known, then the name of the object, then a
// blank in capitals.
func (b *builder) or(blank string, values ...string) Word {
	for _, v := range append(values, b.name) {
		if v != "" {
			return b.w(v, "")
		}
	}
	b.blanks = true
	return Word{Text: blank}
}

// w quotes a value. A value that looks like a secret becomes a blank.
func (b *builder) w(v, why string) Word {
	if b.secrets.Text(v) != v {
		b.blanks = true
		return Word{"SECRET", "a secret, which is not shown"}
	}
	return Word{quote(v), why}
}

// run adds a command of fixed words and values. Every text is taken as it
// stands, so values must come from w, or and names.
func (b *builder) run(root bool, words ...any) {
	l := Line{Root: root}
	if root {
		l.Words = append(l.Words, Word{"sudo", "with the rights of root"})
	}
	for _, x := range words {
		switch x := x.(type) {
		case string:
			if x == "" { // an option that was not chosen
				continue
			}
			text, why, _ := strings.Cut(x, " # ")
			l.Words = append(l.Words, Word{text, why})
		case Word:
			l.Words = append(l.Words, x)
		case []Word:
			l.Words = append(l.Words, x...)
		}
	}
	t := make([]string, len(l.Words))
	for i, w := range l.Words {
		t[i] = w.Text
	}
	l.Text = strings.Join(t, " ")
	b.lines = append(b.lines, l)
}

// names quotes a list of values and explains the first one.
func (b *builder) names(why, blank string, l ...string) (out []Word) {
	if len(l) == 0 {
		w := b.or(blank)
		w.Why = why
		return []Word{w}
	}
	if len(l) > mostWords {
		b.differ(fmt.Sprintf("Only the first %d of %d names are shown here.", mostWords, len(l)))
		l = l[:mostWords]
	}
	for i, v := range l {
		w := b.w(v, "")
		if i == 0 && w.Why == "" {
			w.Why = why
		}
		out = append(out, w)
	}
	return out
}

func (b *builder) differ(s string) { b.differs = append(b.differs, s) }

// quote writes a value so that a shell takes it as one word, whatever is in it.
// Characters that change the screen are written as numbers.
func quote(s string) string {
	plain, strange := s != "", !utf8.ValidString(s)
	for i, r := range s {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./:@%+,-", r) || r == '=' && i > 0) {
			continue
		}
		plain = false
		strange = strange || unicode.IsControl(r) || !unicode.IsGraphic(r)
	}
	switch {
	case plain:
		return s
	case !strange:
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	var b strings.Builder
	b.WriteString("$'")
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		switch {
		case r == '\'' || r == '\\':
			b.WriteString(`\` + string(r))
		case r == utf8.RuneError && n == 1 || !unicode.IsGraphic(r):
			for _, c := range []byte(s[:n]) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		default:
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String() + "'"
}

func (m *module) command(_ *core.Ctx, in CommandIn) (CommandOut, error) {
	f, ok := m.features[in.Action]
	if !ok || len(in.Name) > 4096 {
		return CommandOut{}, fault.NotFound()
	}
	return build(in, f, nil)
}

func build(in CommandIn, feature string, read map[string]bool) (CommandOut, error) {
	out := CommandOut{Action: in.Action, Title: catalog.Features[feature].Title, Lines: []Line{}, Differs: []string{}}
	fn := commands[in.Action]
	if fn == nil {
		return out, nil
	}
	b := &builder{in: map[string]any{}, name: in.Name, read: read, secrets: redact.New(nil)}
	if len(in.Input) > 0 && json.Unmarshal(in.Input, &b.in) != nil {
		return out, fault.Invalid("input", "These values do not belong to an action.")
	}
	fn(b)
	out.Lines, out.Differs, out.Blanks = append(out.Lines, b.lines...), append(out.Differs, b.differs...), b.blanks
	if len(out.Lines) > 1 {
		out.Says = strings.Replace(fault.Spec("HLP-01-E1").Message, "4", strconv.Itoa(len(out.Lines)), 1)
	}
	return out, nil
}

// known are the actions that have a counterpart, so that the page offers it
// only where there is one.
func known() []string {
	out := make([]string, 0, len(commands))
	for n := range commands {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
