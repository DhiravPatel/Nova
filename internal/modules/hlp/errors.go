package hlp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// Looking up an error (HLP-06): a number of NOVA, or a message of another
// program, of which only the parts that never change are compared.

const mostText = 8 << 10

// Explained is the page of one error: cause, effect and solution, in this
// order.
type Explained struct {
	Code string `json:"code,omitempty"` // a number of NOVA
	// Message is how it looks, with “…” for the parts that change.
	Message string `json:"message"`
	// Program and its own help, for messages of others.
	Program string   `json:"program,omitempty"`
	More    string   `json:"more,omitempty"`
	Feature string   `json:"feature,omitempty"` // what was being done
	Causes  []string `json:"causes"`            // the most likely one first
	Effect  string   `json:"effect"`
	Next    string   `json:"next"`
	// App and Module say where it can be solved.
	App    string `json:"app,omitempty"`
	Module string `json:"module,omitempty"`

	score int
}

// Before is one earlier time of the same error on this server.
type Before struct {
	At     string      `json:"at"`
	Title  string      `json:"title"`
	Object core.Object `json:"object"`
	// Worked is when the same thing succeeded afterwards, and Helped what was
	// done in between.
	Worked string   `json:"worked,omitempty"`
	Helped []string `json:"helped"`
}

type ErrorIn struct {
	Text string `json:"text"`
	// App is the open window; its causes come first.
	App string `json:"app,omitempty"`
}

type ErrorOut struct {
	// Text is the message after cleaning.
	Text  string      `json:"text"`
	Found []Explained `json:"found"`
	// Before are earlier times here, the newest first.
	Before []Before `json:"before"`
	// Says is HLP-06-E1, and Parts are words of the message that are known.
	Says  string `json:"says,omitempty"`
	Next  string `json:"next,omitempty"`
	Parts []Word `json:"parts"`
}

type pattern struct {
	text  string // as in the list
	part  string // the longest fixed part, in small letters
	expr  *regexp.Regexp
	alone bool // only if nothing else stands there
	size  int
}

type message struct {
	patterns []pattern
	program  string
	causes   []string
	effect   string
	next     string
	app      string
}

// ownCode is a line of data/codes.json, which tools/helpcodes collects.
type ownCode struct{ Code, Says, Next string }

type library struct {
	messages []message
	programs map[string][2]string // id: name, address
	own      map[string][]string  // rows of own.txt by number
	codes    map[string]ownCode
}

func loadLibrary() (*library, error) {
	l := &library{programs: map[string][2]string{}, own: map[string][]string{}, codes: map[string]ownCode{}}
	p, err := rows("programs.txt", 2)
	if err != nil {
		return nil, err
	}
	for _, r := range p {
		at := [2]string{strings.TrimSuffix(r[1], " |")}
		if len(r) > 2 {
			at[1] = r[2]
		}
		l.programs[r[0]] = at
	}
	own, err := rows("own.txt", 5)
	if err != nil {
		return nil, err
	}
	for _, r := range own {
		l.own[r[0]] = r
	}
	var all struct {
		Own  []ownCode
		Used []string
	}
	b, err := files.ReadFile("data/codes.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for _, c := range all.Own {
		l.codes[c.Code] = c
	}
	for _, r := range own {
		if _, ok := l.codes[r[0]]; !ok {
			l.codes[r[0]] = ownCode{Code: r[0]}
		}
	}
	// Numbers of the specification that this version can show. Those of later
	// versions are left out.
	for c, e := range catalog.Errors {
		r := catalog.Features[c[:strings.LastIndexByte(c, '-')]].Release
		if r == "Alpha" || r == "Beta" || r == "1.0" || slices.Contains(all.Used, c) {
			l.codes[c] = ownCode{Code: c, Says: e.Says, Next: e.Next}
		}
	}
	for _, f := range []string{"messages-system.txt", "messages-programs.txt", "messages-data.txt", "messages-code.txt"} {
		if err := l.read(f); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func (l *library) read(name string) error {
	list, err := rows(name, 5)
	if err != nil {
		return err
	}
	program, effect := "", ""
	for _, r := range list {
		if len(r) == 1 {
			switch {
			case r[0][0] == '@':
				program = r[0][1:]
				if _, ok := l.programs[program]; !ok {
					return fmt.Errorf("%s: %s is no known program", name, program)
				}
			case strings.HasPrefix(r[0], "! "):
				effect = r[0][2:]
			default:
				return fmt.Errorf("%s: %q cannot be read", name, r[0])
			}
			continue
		}
		m := message{program: program, causes: strings.Split(r[1], " // "), effect: r[2], next: r[3], app: r[4]}
		if m.effect == "-" {
			m.effect = effect
		}
		if m.app == "-" {
			m.app = ""
		}
		for p := range strings.SplitSeq(r[0], " || ") {
			m.patterns = append(m.patterns, newPattern(strings.TrimSpace(p)))
		}
		l.messages = append(l.messages, m)
	}
	return nil
}

func newPattern(s string) pattern {
	p := pattern{text: strings.ReplaceAll(s, "*", "…")}
	var b strings.Builder
	b.WriteString(`(?i)`)
	for i, x := range strings.Split(s, "*") {
		if i > 0 {
			b.WriteString(`[^\n]{0,300}?`)
		}
		b.WriteString(regexp.QuoteMeta(x))
		p.size += len(strings.TrimSpace(x))
		if len(x) > len(p.part) {
			p.part = strings.ToLower(x)
		}
	}
	// A bare number or a single short word means something only by itself.
	p.alone = p.size < 9 && !strings.ContainsAny(s, " *") || strings.Trim(s, "0123456789") == "" || len(s) == 5 && strings.ToUpper(s) == s && strings.ContainsAny(s, "0123456789")
	if p.alone {
		p.expr = regexp.MustCompile(`(?i)^(http |error |errno |sqlstate |code |status |exit |exit code |err )*[\[(]?` + regexp.QuoteMeta(s) + `[\])]?[.:]?$`)
	} else {
		p.expr = regexp.MustCompile(b.String())
	}
	return p
}

var (
	number = regexp.MustCompile(`[A-Z][A-Z0-9]*(?:-[A-Z0-9]+)*`)
	colour = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	stamp  = regexp.MustCompile(`(?m)^\s*\[?\d{4}[-/]\d{2}[-/]\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?\]?\s*`)
)

// clean takes away what hides the message: colours, times, and secrets that
// were pasted with it.
func clean(s string) string {
	s = colour.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = redact.New(nil).Text(stamp.ReplaceAllString(s, ""))
	return strings.TrimSpace(s)
}

var (
	reference = regexp.MustCompile(`\[(?:[A-Z]{2,4}-\d+ )?([^\]]+)\]\([^)]*\)`)
	somebody  = regexp.MustCompile(`\b([Tt])he person( [a-z]+|'s\b|\.)`)
	verbs     = map[string]string{"is": "are", "was": "were", "has": "have", "fixes": "fix", "does": "do"}
	// These say more about somebody, who need not be the reader.
	others = []string{"who", "whose", "whom", "and", "or", "whether", "changing"}
)

// toYou turns a sentence of the specification, which speaks about a person,
// into one that speaks to the reader.
func toYou(s string) string {
	s = reference.ReplaceAllString(s, "“$1”")
	out := []string{}
	for _, l := range strings.SplitAfter(s, ". ") {
		changed := false
		l = somebody.ReplaceAllStringFunc(l, func(x string) string {
			you, rest := "you", x[len("the person"):]
			if x[0] == 'T' {
				you = "You"
			}
			word := strings.TrimSpace(rest)
			switch {
			case slices.Contains(others, word):
				return x
			case rest == "'s":
				return you + "r"
			case verbs[word] != "":
				rest = " " + verbs[word]
			case strings.HasSuffix(word, "s"):
				rest = " " + strings.TrimSuffix(word, "s")
			}
			changed = true
			return you + rest
		})
		if changed {
			l = strings.NewReplacer(" they ", " you ", " themselves", " yourself", " their ", " your ", " and sees ", " and see ").Replace(l)
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

func (l *library) own1(code string) (Explained, bool) {
	c, ok := l.codes[code]
	if !ok {
		return Explained{}, false
	}
	e := Explained{Code: code, Message: c.Says, Next: c.Next, Causes: []string{}, score: 1000}
	if r := l.own[code]; r != nil {
		e.Causes, e.Effect, e.Next = []string{r[1]}, r[2], r[3]
		if r[4] != "-" {
			e.App = r[4]
		}
		if e.Message == "" || code == "INVALID" || code == "NO-PERMISSION" || code == "CONFIRM" || code == "TOO-LARGE" || code == "TOO-SLOW" || code == "STOPPED" {
			e.Message = r[1]
		}
		return e, true
	}
	head, _, _ := strings.Cut(code, "-")
	if at := strings.LastIndexByte(code, '-'); at > 0 {
		if f, ok := catalog.Features[code[:at]]; ok {
			e.Feature = f.Title
			if f.Risk == "View" {
				e.Effect = "Only looking did not work. Nothing was changed."
			}
		}
	}
	if x, ok := catalog.Errors[code]; ok {
		why := strings.TrimSuffix(x.When, ".") + "."
		if head != "PRM" { // there it is mostly about somebody else
			why = toYou(why)
		}
		e.Causes, e.Next = append(e.Causes, why), toYou(c.Next)
	} else if e.Message != "" {
		e.Causes = append(e.Causes, e.Message)
	}
	if e.Effect == "" {
		e.Effect = "This step did not go through. If it belonged to a longer job, the list of jobs shows how far it came."
	}
	if e.Next == "" {
		e.Next = "Open the details of the message. If they do not help, report the number."
	}
	e.Module = map[string]string{"BUILD": "DEP", "NAMES": "DOM", "SAFETY": "SVC", "JOB": "", "TOKEN": "IAM", "DISK": "STO"}[head]
	if e.Module == "" && len(head) == 3 {
		e.Module = head
	}
	return e, true
}

// look finds the numbers and messages in a text, best first.
func (l *library) look(text, app string) []Explained {
	out := []Explained{}
	// Whoever types a number does not mind capitals.
	for _, n := range append([]string{strings.ToUpper(strings.Trim(text, " .:"))}, number.FindAllString(text, 200)...) {
		if e, ok := l.own1(n); ok && !slices.ContainsFunc(out, func(x Explained) bool { return x.Code == n }) {
			// A single word in capitals inside of a longer text is only a word.
			if strings.Contains(n, "-") || strings.EqualFold(n, strings.Trim(text, " .:")) || strings.HasPrefix(text, n+":") || strings.HasPrefix(text, n+"\n") {
				out = append(out, e)
			}
		}
	}
	small := strings.ToLower(text)
	for i := range l.messages {
		m := &l.messages[i]
		best, name := 0, ""
		for _, p := range m.patterns {
			if p.size > best && (p.alone || strings.Contains(small, p.part)) && p.expr.MatchString(text) {
				best, name = p.size, p.text
			}
		}
		if best == 0 {
			continue
		}
		e := Explained{Message: name, Program: l.programs[m.program][0], More: l.programs[m.program][1], Effect: m.effect, Next: m.next, App: m.app, score: best}
		for _, c := range m.causes {
			// "{containers}" in front: this cause is the likely one there.
			if at, rest, ok := strings.Cut(c, "} "); ok && c[0] == '{' {
				if c = rest; app != "" && at[1:] == app {
					e.Causes = append([]string{c}, e.Causes...)
					continue
				}
			}
			e.Causes = append(e.Causes, c)
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b Explained) int { return b.score - a.score })
	return out[:min(len(out), 5)]
}

func (m *module) lookUp(c *core.Ctx, in ErrorIn) (ErrorOut, error) {
	out := ErrorOut{Found: []Explained{}, Before: []Before{}, Parts: []Word{}}
	if len(in.Text) > mostText {
		in.Text = in.Text[:mostText]
	}
	if out.Text = clean(in.Text); len([]rune(out.Text)) < 2 {
		return out, fault.Invalid("text", "Enter the number of an error, or a message.")
	}
	out.Found = m.lib.look(out.Text, in.App)
	if len(out.Found) == 0 {
		f := fault.Spec("HLP-06-E1")
		out.Says, out.Next = f.Message, f.Next
		out.Parts = m.index.parts(out.Text)
		return out, nil
	}
	var err error
	if out.Found[0].Code != "" {
		out.Before, err = m.before(c, out.Found[0].Code)
	}
	return out, err
}

// before answers whether an error happened here before, and what helped. People
// see their own past; whoever may read the audit log sees that of all.
func (m *module) before(c *core.Ctx, code string) ([]Before, error) {
	out := []Before{}
	who, args := "", []any{core.FormatTime(time.Now().AddDate(0, -6, 0)), `%"error":"` + code + `"%`}
	all := c.MayAll("audit.read")
	if !all {
		who = " AND person=?"
		args = append(args, c.Person.ID)
	}
	l, err := m.k.Audit.Query(c, `WHERE at>? AND phase IN ('failed','refused') AND detail LIKE ?`+who+` ORDER BY seq DESC LIMIT 3`, args...)
	if err != nil {
		return nil, err
	}
	for _, e := range l {
		b := Before{At: e.At, Title: catalog.Features[e.Feature].Title, Object: e.Object, Helped: []string{}}
		args := []any{e.Action, e.Object.Kind, e.Object.ID, e.Seq}
		if !all {
			args = append(args, c.Person.ID)
		}
		good, err := m.k.Audit.Query(c, `WHERE action=? AND object_kind=? AND object_id=? AND phase='done' AND seq>?`+who+` ORDER BY seq LIMIT 1`, args...)
		if err != nil {
			return nil, err
		}
		if len(good) == 1 {
			b.Worked = good[0].At
			if e.Object.ID != "" {
				args := []any{e.Object.Kind, e.Object.ID, e.Seq, good[0].Seq}
				if !all {
					args = append(args, c.Person.ID)
				}
				between, err := m.k.Audit.Query(c, `WHERE object_kind=? AND object_id=? AND phase='done' AND seq>? AND seq<?`+who+` ORDER BY seq DESC LIMIT 20`, args...)
				if err != nil {
					return nil, err
				}
				for _, x := range between {
					if t := catalog.Features[x.Feature].Title; t != "" && x.Action != e.Action && len(b.Helped) < 3 && !slices.Contains(b.Helped, t) {
						b.Helped = append(b.Helped, t)
					}
				}
			}
		}
		out = append(out, b)
	}
	return out, nil
}
