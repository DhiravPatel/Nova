// Package scan searches logs where they lie: in the Privileged Helper, the
// engine broker and the Session Worker (LOG-03).
//
// The reader hides secrets before it compares anything. Otherwise the number of
// hits would tell whether a guessed secret stands in a log. Everything has a
// limit: the time, the bytes, the hits that are kept and the length of each.
package scan

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/redact"
)

// Query says what is searched. All conditions have to fit.
type Query struct {
	From   int64    `json:"from,omitempty"` // nanoseconds, 0 for no limit
	To     int64    `json:"to,omitempty"`
	Words  []string `json:"words,omitempty"`
	Not    []string `json:"not,omitempty"`
	Fields []Cond   `json:"fields,omitempty"`
	Expr   string   `json:"expr,omitempty"`
	Levels []string `json:"levels,omitempty"` // none: an entry without one
	Hits   int      `json:"hits,omitempty"`   // the newest ones that are kept
	Step   int64    `json:"step,omitempty"`   // width of one column of the distribution
	// Group counts equal messages instead of returning single entries.
	Group bool     `json:"group,omitempty"`
	Fine  []string `json:"fine,omitempty"` // groups that people have split
	// Bytes ends the search of one source after so many.
	Bytes int64 `json:"bytes,omitempty"`
}

// Cond compares a field: = ! > < ( >= and <= are written as ] and [ ).
type Cond struct {
	Name  string `json:"name"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// Hide are the rules of this server for secrets. They never go to a worker,
// which belongs to an account of a person.
type Hide struct {
	Prints []redact.Prints `json:"prints,omitempty"`
	Own    []Own           `json:"own,omitempty"`
}

type Own struct {
	Name string `json:"name"`
	Expr string `json:"expr"`
}

func (h Hide) Redactor() *redact.Redactor {
	var own []redact.Pattern
	for _, p := range h.Own {
		if x, err := regexp.Compile(p.Expr); err == nil {
			own = append(own, redact.Pattern{Name: p.Name, Expr: x})
		}
	}
	return redact.New(own, h.Prints...)
}

// Count is one column of the distribution.
type Count struct {
	At     int64 `json:"at"`
	Errors int64 `json:"errors,omitempty"`
	Warns  int64 `json:"warnings,omitempty"`
	Others int64 `json:"others,omitempty"`
}

// Group are equal messages.
type Group struct {
	fields.Problem
	Level string `json:"level,omitempty"`
	Count int64  `json:"count"`
	First int64  `json:"first"`
	Last  int64  `json:"last"`
	// Unit is the service, if one source holds several.
	Unit    string        `json:"unit,omitempty"`
	Samples []logline.Raw `json:"samples"`
}

// Part is a message about one source. Counts, Groups and numbers are added to
// those of the messages before.
type Part struct {
	Source int           `json:"source"`
	Hits   []logline.Raw `json:"hits,omitempty"`
	Counts []Count       `json:"counts,omitempty"`
	Groups []Group       `json:"groups,omitempty"`
	Found  int64         `json:"found,omitempty"`
	Looked int64         `json:"looked,omitempty"` // lines
	Read   int64         `json:"read,omitempty"`   // bytes
	// All are the bytes that have to be read at most, with the first message.
	All int64 `json:"all,omitempty"`
	// Back is how far back everything has been searched, while it goes on.
	Back int64 `json:"back,omitempty"`
	// Local: this source writes times without a zone, and it could not be found.
	Local bool `json:"local,omitempty"`
	// Skipped are files that could not be read.
	Skipped []string `json:"skipped,omitempty"`
	Done    bool     `json:"done,omitempty"`
	// Short says why it ended early: bytes or time.
	Short string       `json:"short,omitempty"`
	Fault *fault.Fault `json:"fault,omitempty"`
	// Mark is where the next run goes on.
	Mark string `json:"mark,omitempty"`
}

const (
	mostHits   = 1000
	mostText   = 8 << 10 // of one hit
	mostGroups = 500
	samples    = 3
	every      = 200 * time.Millisecond
	// MostColumns bounds the distribution.
	MostColumns = 5000
)

// Check refuses what no reader should try.
func (q *Query) Check() error {
	bad := func(m string) error { return fault.Invalid("text", m) }
	if q.From < 0 || q.To < 0 || q.Hits < 0 || q.Hits > mostHits || q.Step < 0 || q.Bytes < 0 || q.Step > 0 && q.Step < int64(time.Second) {
		return fault.Invalid("period", "Choose a period.")
	}
	if len(q.Words) > 20 || len(q.Not) > 20 || len(q.Fields) > 20 || len(q.Levels) > 5 || len(q.Fine) > 1000 {
		return bad("Search for fewer things at once.")
	}
	for _, w := range append(slices.Clone(q.Words), q.Not...) {
		if w == "" || len(w) > 500 || w != strings.ToLower(w) {
			return bad("Search for at most 500 characters.")
		}
	}
	for _, f := range q.Fields {
		if f.Name == "" || len(f.Name) > 100 || len(f.Value) > 500 || !strings.Contains("=!<>[]", f.Op) || len(f.Op) != 1 {
			return bad("Write a field as name:value.")
		}
	}
	if len(q.Expr) > 500 {
		return bad("Enter a pattern of at most 500 characters.")
	}
	if q.Expr != "" {
		if _, err := regexp.Compile("(?i)" + q.Expr); err != nil {
			return bad("This pattern cannot be read.").(*fault.Fault).WithDetail(err.Error())
		}
	}
	return nil
}

// Search compares entries with a query and collects what it reports.
type Search struct {
	q      Query
	hide   *redact.Redactor
	read   fields.Reader
	expr   *regexp.Regexp
	needle string // small letters of ASCII that every hit contains, or ""
	send   func(Part) error

	part   Part
	counts map[int64]*Count
	groups map[string]*Group
	same   map[string]fields.Problem
	hits   []logline.Raw
	total  int64 // bytes so far
	sent   time.Time
	until  time.Time
}

// New prepares the search of one source. send gets a message a few times in a
// second; the last one is sent by End.
func New(q Query, hide *redact.Redactor, r fields.Reader, source int, until time.Time, send func(Part) error) (*Search, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	if hide == nil {
		hide = redact.New(nil)
	}
	if q.Hits == 0 {
		q.Hits = 200
	}
	s := &Search{q: q, hide: hide, read: r, send: send, until: until, sent: time.Now(), counts: map[int64]*Count{}, groups: map[string]*Group{}}
	s.part.Source = source
	if q.Expr != "" {
		s.expr = regexp.MustCompile("(?i)" + q.Expr)
	}
	for _, w := range q.Words {
		if n := plainest(w); len(n) > len(s.needle) && !strings.Contains(w, "hidden") && !strings.ContainsAny(w, "[]") {
			s.needle = n
		}
	}
	return s, nil
}

var marks = regexp.MustCompile(`\[hidden: [^\]]*\]`)

// plainest is the longest part of a word that looks the same in every
// encoding.
func plainest(w string) (best string) {
	for _, p := range strings.FieldsFunc(w, func(r rune) bool { return r < 0x20 || r >= 0x7f }) {
		if len(p) > len(best) {
			best = p
		}
	}
	return best
}

var (
	errTime  = fault.New(408, "LOG-TIME", "The search took too long.", "Choose a shorter period.")
	errBytes = fault.New(413, "LOG-BYTES", "The search read as much as it may.", "Choose a shorter period.")
)

// step is asked between pieces of work.
func (s *Search) step(ctx context.Context, lines, bytes int64) error {
	s.part.Looked += lines
	s.part.Read += bytes
	s.total += bytes
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	if now.Sub(s.sent) >= every {
		if err := s.flush(); err != nil {
			return err
		}
	}
	switch {
	case !s.until.IsZero() && now.After(s.until):
		return errTime
	case s.q.Bytes > 0 && s.total >= s.q.Bytes:
		return errBytes
	}
	return nil
}

// Needle is a text in small letters that every hit contains, or "".
func (s *Search) Needle() string { return s.needle }

// Step and Back are for readers with a source of their own.
func (s *Search) Step(ctx context.Context, lines, bytes int64) error {
	return s.step(ctx, lines, bytes)
}

// Back says how far back everything has been searched.
func (s *Search) Back(at int64) { s.part.Back = at }

// newest puts entries of the same moment in the order of their places.
func newest(a, b logline.Raw) int {
	return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(len(b.Pos), len(a.Pos)), cmp.Compare(b.Pos, a.Pos))
}

func (s *Search) flush() error {
	p := s.part
	s.trim()
	p.Hits, s.hits = s.hits, nil
	for _, c := range s.counts {
		p.Counts = append(p.Counts, *c)
	}
	slices.SortFunc(p.Counts, func(a, b Count) int { return cmp.Compare(a.At, b.At) })
	clear(s.counts)
	s.part = Part{Source: p.Source, Back: p.Back}
	s.sent = time.Now()
	return s.send(p)
}

func (s *Search) trim() {
	slices.SortStableFunc(s.hits, newest)
	s.hits = s.hits[:min(len(s.hits), s.q.Hits)]
}

// End sends the rest. err is why the reading ended: nil at the end of
// everything.
func (s *Search) End(err error, mark string) error {
	switch {
	case err == errTime: //nolint:errorlint // the very same
		s.part.Short = "time"
	case err == errBytes: //nolint:errorlint // the very same
		s.part.Short = "bytes"
	case err != nil:
		if f := fault.From(err); f.Code != "INTERNAL" {
			s.part.Fault = f
		} else {
			s.part.Fault = fault.New(500, "LOG-UNREADABLE", "This source could not be read to its end.", "Try again.").WithDetail(err.Error())
		}
	}
	s.part.Done, s.part.Mark = true, mark
	for _, g := range s.groups {
		s.part.Groups = append(s.part.Groups, *g)
	}
	slices.SortFunc(s.part.Groups, func(a, b Group) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Key, b.Key)) })
	return s.flush()
}

// numeric values can have a unit behind them: 120ms.
func numeric(v string) (float64, bool) {
	n := strings.TrimRight(v, "abcdefghijklmnopqrstuvwxyzµ% ")
	f, err := strconv.ParseFloat(n, 64)
	return f, err == nil && len(v)-len(n) <= 3
}

func (c Cond) fits(l *fields.Line) bool {
	vals := l.Get(c.Name)
	if c.Op == "!" {
		return !(Cond{c.Name, "=", c.Value}).fits(l)
	}
	want := strings.ToLower(c.Value)
	for _, v := range vals {
		v = strings.ToLower(v)
		if c.Op == "=" {
			head, star := strings.CutSuffix(want, "*")
			if v == want || star && strings.HasPrefix(v, head) || want == "" {
				return true
			}
			continue
		}
		a, ok := numeric(v)
		b, ok2 := numeric(want)
		if !ok || !ok2 {
			continue
		}
		if c.Op == ">" && a > b || c.Op == "<" && a < b || c.Op == "]" && a >= b || c.Op == "[" && a <= b {
			return true
		}
	}
	return false
}

// maybe is a quick look at the text as it stands in the log.
func (s *Search) maybe(text string) bool {
	return s.needle == "" || !plainText(text) || strings.Contains(strings.ToLower(text), s.needle)
}

func plainText(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 && s[i] != '\n' && s[i] != '\t' && s[i] != '\r' {
			return false
		}
	}
	return true
}

func (s *Search) inTime(at int64) bool {
	return at == 0 || at >= s.q.From && (s.q.To == 0 || at < s.q.To)
}

// take judges one entry whose secrets are hidden already.
func (s *Search) take(e logline.Raw) {
	if !s.inTime(e.At) {
		return
	}
	low := ""
	if len(s.q.Words)+len(s.q.Not) > 0 {
		low = strings.ToLower(e.Text)
		if s.needle != "" {
			// The quick look at the raw text must not find a word inside a
			// secret that the name of its mark contains as well.
			low = marks.ReplaceAllString(low, "\x00")
		}
		for _, w := range s.q.Words {
			if !strings.Contains(low, w) {
				return
			}
		}
		for _, w := range s.q.Not {
			if strings.Contains(low, w) {
				return
			}
		}
	}
	if s.expr != nil && !s.expr.MatchString(e.Text) {
		return
	}
	if e.Level == "" || e.Level == logline.Info {
		if l := Level(&s.read, e.Text); l != "" {
			e.Level = l
		}
	}
	if len(s.q.Levels) > 0 && !slices.Contains(s.q.Levels, cmp.Or(e.Level, "none")) {
		return
	}
	if len(s.q.Fields) > 0 {
		l, _ := s.read.Read(e.Text)
		l.Level = e.Level
		if e.From != "" {
			l.Fields = append(l.Fields, fields.Field{Name: "program", Value: fromProgram(e.From)})
		}
		for _, c := range s.q.Fields {
			if !c.fits(&l) {
				return
			}
		}
	}
	s.part.Found++
	if s.q.Step > 0 && e.At > 0 {
		at := e.At - e.At%s.q.Step
		c := s.counts[at]
		if c == nil && len(s.counts) < MostColumns {
			c = &Count{At: at}
			s.counts[at] = c
		}
		switch {
		case c == nil:
		case e.Level == logline.Error:
			c.Errors++
		case e.Level == logline.Warning:
			c.Warns++
		default:
			c.Others++
		}
	}
	if len(e.Text) > mostText {
		n := mostText
		for n > 0 && !utf8.RuneStart(e.Text[n]) {
			n--
		}
		e.Cut += len(e.Text) - n
		e.Text = e.Text[:n]
	}
	if s.q.Group {
		s.group(e)
		return
	}
	if s.hits = append(s.hits, e); len(s.hits) >= 2*s.q.Hits+100 {
		s.trim()
	}
}

// fromProgram: sshd[412] is the program sshd.
func fromProgram(s string) string {
	if i := strings.LastIndexByte(s, '['); i > 0 {
		return s[:i]
	}
	return s
}

// Level of an entry: what it states, or what its form and a trace say.
func Level(r *fields.Reader, text string) string {
	if l := logline.Level(text); l != "" {
		return l
	}
	if strings.Contains(text, "\n") && fields.Trace(text) || strings.HasPrefix(text, "panic: ") {
		return logline.Error
	}
	switch r.Format { // these state it in a way of their own
	case fields.Access, fields.Redis, fields.Klog, fields.Own:
		l, _ := r.Read(text)
		return l.Level
	case "":
		if strings.Contains(text, "] \"") || strings.Contains(text, " * ") || strings.Contains(text, " # ") {
			l, _ := r.Read(text)
			return l.Level
		}
	}
	return ""
}

// problem remembers texts that differ only in numbers, because a flood repeats
// the same message.
func (s *Search) problem(text string) fields.Problem {
	if strings.Contains(text, "\n") || len(text) > 1000 {
		return fields.Group(&s.read, text, false)
	}
	k := make([]byte, 0, len(text))
	for i := 0; i < len(text); {
		e := i
		for e < len(text) && text[e] >= '0' && text[e] <= '9' {
			e++
		}
		switch {
		case e == i:
			k = append(k, text[i])
			i++
			continue
		case e-i == 3: // it may be a status
			k = append(k, text[i:e]...)
		default:
			k = append(k, '0')
		}
		i = e
	}
	if p, ok := s.same[string(k)]; ok {
		return p
	}
	p := fields.Group(&s.read, text, false)
	if s.same == nil || len(s.same) >= 5000 {
		s.same = map[string]fields.Problem{}
	}
	s.same[string(k)] = p
	return p
}

func (s *Search) group(e logline.Raw) {
	p := s.problem(e.Text)
	if slices.Contains(s.q.Fine, p.Key) {
		p = fields.Group(&s.read, e.Text, true)
	}
	key := e.Unit + "\x00" + p.Key
	g := s.groups[key]
	if g == nil {
		if len(s.groups) >= mostGroups {
			return
		}
		g = &Group{Problem: p, Level: e.Level, First: e.At, Last: e.At, Unit: e.Unit, Samples: []logline.Raw{}}
		s.groups[key] = g
	}
	g.Count++
	if e.At > 0 {
		if g.First == 0 || e.At < g.First {
			g.First = e.At
		}
		g.Last = max(g.Last, e.At)
	}
	if len(e.Text) > 4<<10 {
		e.Text = strings.ToValidUTF8(e.Text[:4<<10], "")
	}
	if g.Samples = append(g.Samples, e); len(g.Samples) > samples { // the first one and the newest
		g.Samples = append(g.Samples[:1], g.Samples[2:]...)
	}
}

// ---- lines one after the other ---------------------------------------------

// Flow takes the lines of one output in their order, joins what belongs
// together and hides secrets, also those that reach over several lines.
type Flow struct {
	s     *Search
	join  fields.Joiner
	lines []string // of the present entry, as they came
	now   logline.Raw
	prev  string // line before the entry
	key   int    // lines left inside a private key
	keyed bool   // the entry began inside one
	size  int
	// Loc is the zone for times that name none.
	Loc  *time.Location
	Near time.Time
	last int64 // time of the entry before, for lines without one
	// Alone: every line is an entry, and its neighbours are not known.
	Alone bool
	// Local is set when a time without a zone was seen.
	Local bool
}

func (s *Search) Flow() *Flow { return &Flow{s: s, Near: time.Now()} }

const keyLines = 200

// Feed takes the next line.
func (f *Flow) Feed(r logline.Raw) {
	if f.Alone || !f.join.Continues(strings.TrimRight(r.Text, "\r")) || len(f.lines) == 0 {
		f.End()
		f.now, f.keyed = r, f.key > 0
	} else {
		f.now.Cut += r.Cut
	}
	if f.size += len(r.Text); f.size <= 4*logline.MaxLine {
		f.lines = append(f.lines, r.Text)
	} else {
		f.now.Cut += len(r.Text)
	}
	if f.key > 0 {
		if f.key--; strings.Contains(r.Text, "-----END") {
			f.key = 0
		}
	}
	if i := strings.LastIndex(r.Text, "-----BEGIN"); i >= 0 && strings.Contains(r.Text[i:], "PRIVATE KEY") && !strings.Contains(r.Text[i:], "-----END") {
		f.key = keyLines
	}
}

// End finishes the present entry.
func (f *Flow) End() {
	if len(f.lines) == 0 {
		return
	}
	lines, e := f.lines, f.now
	f.lines, f.size = f.lines[:0:0], 0
	prev := f.prev
	f.prev = lines[len(lines)-1]
	if e.At == 0 {
		if m, ok := fields.Time(lines[0], f.Loc, f.Near); ok {
			e.At = m.T.UnixNano()
			f.Local = f.Local || !m.Zoned
		} else {
			e.At = f.last
		}
	}
	if e.At > 0 {
		f.last = e.At
	}
	s := f.s
	if !s.inTime(e.At) {
		return
	}
	if s.needle != "" {
		ok := false
		for _, l := range lines {
			if ok = s.maybe(l); ok {
				break
			}
		}
		if !ok {
			return
		}
	}
	e.Text = f.hidden(lines, prev)
	e.From = logline.Clean(e.From)
	s.take(e)
}

func (f *Flow) hidden(lines []string, prev string) string {
	st := f.s.hide.Stream()
	switch {
	case f.keyed:
		st.Line("-----BEGIN PRIVATE KEY-----")
	case prev != "":
		st.Line(logline.Clean(prev))
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		l = logline.Clean(l)
		if f.Alone && lonely(l) {
			out[i] = redact.Mark("private-key")
			continue
		}
		out[i], _ = st.Line(l)
	}
	return strings.Join(out, "\n")
}

// lonely: nothing but one long word that could be a line of a key whose
// beginning was not seen.
func lonely(l string) bool {
	l = strings.TrimSpace(l)
	if len(l) < 16 {
		return false
	}
	upper, other := false, false
	for i := range len(l) {
		switch c := l[i]; {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=':
			other = true
		case c >= 'a' && c <= 'z':
		default:
			return false
		}
	}
	return upper && other || len(l) >= 60
}

// Inside tells the flow that it begins in the middle of a private key.
func (f *Flow) Inside() { f.key = keyLines }

// Before tells it the line in front of its first one.
func (f *Flow) Before(l string, at int64) { f.prev, f.last = l, at }
