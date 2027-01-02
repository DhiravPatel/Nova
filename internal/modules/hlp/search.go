package hlp

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The search works on words in the memory of Core (HLP-05). It forgives one
// wrong letter, and knows words of everyday speech and of other tools.

// Hit is one result.
type Hit struct {
	Kind  string `json:"kind"` // article, setting, command, error
	ID    string `json:"id"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"` // the place that fits
	App   string `json:"app,omitempty"`
	// At is the number of the block in the article.
	At int `json:"at,omitempty"`
	// Example belongs to a command of Linux.
	Example string `json:"example,omitempty"`

	score float64
}

// Answer is a question that the manual answers, word for word.
type Answer struct {
	Question string `json:"question"`
	Parts    []Span `json:"parts"`
	Article  string `json:"article"`
	Title    string `json:"title"`
}

type SearchIn struct {
	Text string `json:"text"`
	App  string `json:"app,omitempty"` // the open window
}

type SearchOut struct {
	Answer  *Answer `json:"answer,omitempty"`
	Results []Hit   `json:"results"`
	// Close are words that exist, for a mistake in typing.
	Close []string `json:"close"`
	// Says is HLP-05-E1.
	Says string `json:"says,omitempty"`
	Next string `json:"next,omitempty"`
}

type doc struct {
	hit   Hit
	words map[string]float64 // with their weight
	// need is asked before a result is shown.
	need func(*core.Ctx) bool
}

type question struct {
	words []string // with weight, without "how do I"
	a     Answer
}

type index struct {
	docs      []doc
	questions []question
	same      map[string][]string // words that mean the same
	all       map[string]bool     // every word that leads somewhere
	linux     map[string]Hit
}

// Words that say nothing about what somebody wants.
var empty = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("a an the to of in on at is are was be i my me we you your it its this that and or for with from by as do does did can could how what why where when which who not no if will would should has have had get got there nova please want need use using into about all any some") {
		empty[w] = true
	}
}

func split(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// stem joins the usual endings. It need not be right, only the same each time.
func stem(w string) string {
	for _, e := range []string{"ations", "ation", "ings", "ing", "ies", "ied", "es", "ed", "s", "y", "e"} {
		if len(w)-len(e) >= 3 && strings.HasSuffix(w, e) {
			w = w[:len(w)-len(e)]
			if n := len(w); n > 3 && w[n-1] == w[n-2] && w[n-1] != 's' && w[n-1] != 'l' { // stopped, stop
				w = w[:n-1]
			}
			return w
		}
	}
	return w
}

func stems(s string) (out []string) {
	for _, w := range split(s) {
		if !empty[w] {
			out = append(out, stem(w))
		}
	}
	return out
}

var marked = regexp.MustCompile(`\{value:([^}]+)\}`)

func (x *index) add(d doc, texts ...any) {
	d.words = map[string]float64{}
	for i := 0; i+1 < len(texts); i += 2 {
		weight := texts[i+1].(float64)
		for _, w := range stems(marked.ReplaceAllString(texts[i].(string), "")) {
			d.words[w] = max(d.words[w], weight)
			x.all[w] = true
		}
	}
	x.docs = append(x.docs, d)
}

func (m *module) buildIndex() error {
	x := &index{same: map[string][]string{}, all: map[string]bool{}, linux: map[string]Hit{}}
	words, err := rows("words.txt", 0)
	if err != nil {
		return err
	}
	for _, r := range words {
		l := stems(r[0])
		for _, w := range l {
			x.same[w] = append(x.same[w], l...)
		}
	}
	for _, a := range sorted(m.articles) {
		title := Hit{Kind: "article", ID: a.ID, Title: a.Title, App: a.App}
		if len(a.Blocks) > 0 {
			title.Text = flat(a.Blocks[0].Parts)
		}
		body := ""
		for i, b := range a.Blocks {
			t := flat(b.Parts)
			for _, l := range b.Items {
				t += " " + flat(l)
			}
			body += " " + t
			if b.Kind == "question" && i+1 < len(a.Blocks) && a.Blocks[i+1].Kind == "text" {
				x.questions = append(x.questions, question{stems(t), Answer{t, a.Blocks[i+1].Parts, a.ID, a.Title}})
			}
		}
		x.add(doc{hit: title}, a.Title, 10.0, a.words, 7.0, a.App, 6.0, body, 2.0)
		// A part with a heading of its own is found by itself as well.
		for i, b := range a.Blocks {
			if b.Kind != "heading" && b.Kind != "question" || i+1 == len(a.Blocks) {
				continue
			}
			rest := ""
			for _, n := range a.Blocks[i+1:] {
				if n.Kind == "heading" || n.Kind == "question" {
					break
				}
				rest += " " + flat(n.Parts)
				for _, l := range n.Items {
					rest += " " + flat(l)
				}
			}
			h := title
			h.At, h.Title, h.Text = i, flat(b.Parts), strings.TrimSpace(rest)
			x.add(doc{hit: h}, h.Title, 9.0, rest, 3.0, a.Title, 2.0)
		}
	}
	for _, d := range m.k.Settings.Defs() {
		server := !d.Personal
		x.add(doc{hit: Hit{Kind: "setting", ID: d.Key, Title: d.Name, Text: d.Meaning, App: "settings"}, need: func(c *core.Ctx) bool { return !server || c.Can("server.settings") }}, d.Name, 7.0, d.Meaning, 3.0)
	}
	linux, err := rows("linux.txt", 4)
	if err != nil {
		return err
	}
	for _, r := range linux {
		h := Hit{Kind: "command", ID: r[0], Title: r[0], Text: r[1], Example: r[2]}
		x.linux[r[0]] = h
		x.add(doc{hit: h}, r[0], 9.0, r[3], 5.0, r[1], 3.0)
	}
	m.index = x
	return nil
}

// fits says how well a document fits one wanted word: itself, the beginning of
// a word, a word with the same meaning, or one wrong letter.
func (x *index) fits(d *doc, w string, known bool) float64 {
	best := d.words[w]
	for _, s := range x.same[w] {
		best = max(best, d.words[s]*0.6)
	}
	if best > 0 || len(w) < 3 {
		return best
	}
	for h, v := range d.words {
		if strings.HasPrefix(h, w) {
			best = max(best, v*0.6)
		} else if !known && len(w) > 3 && distance(w, h) <= 1+len(w)/8 {
			best = max(best, v*0.4)
		}
	}
	return best
}

const mostResults = 20

func (x *index) search(c *core.Ctx, in SearchIn) SearchOut {
	out := SearchOut{Results: []Hit{}, Close: []string{}}
	want := stems(in.Text)
	if len(want) == 0 {
		for _, w := range split(in.Text) {
			want = append(want, stem(w))
		}
	}
	slices.Sort(want)
	want = slices.Compact(want)
	want = want[:min(len(want), 12)]
	if len(want) == 0 {
		return out
	}
	known := map[string]bool{}
	for _, w := range want {
		known[w] = x.all[w] || len(x.same[w]) > 0
	}
	seen := map[string]int{}
	for i := range x.docs {
		d := &x.docs[i]
		sum, hit := 0.0, 0
		for _, w := range want {
			if v := x.fits(d, w, known[w]); v > 0 {
				sum += v
				hit++
			}
		}
		// Whole sentences rarely fit word by word, but most of them must.
		if hit == 0 || hit*3 < len(want)*2 || d.need != nil && !d.need(c) {
			continue
		}
		h := d.hit
		h.score = sum * float64(hit) / float64(len(want))
		if in.App != "" && h.App == in.App {
			h.score *= 1.6
		}
		if h.Kind == "command" && (len(want) > 1 || want[0] != stem(strings.ToLower(h.ID))) {
			h.score *= 0.7
		}
		// An article stands in the list once, with its best part.
		key := h.Kind + " " + h.ID
		if at, ok := seen[key]; ok {
			if out.Results[at].score < h.score {
				if h.At > 0 {
					h.Text = h.Title + " " + h.Text
					h.Title = out.Results[at].titleOf(x)
				}
				out.Results[at] = h
			}
			continue
		}
		seen[key] = len(out.Results)
		if h.At > 0 {
			h.Text = h.Title + " " + h.Text
		}
		out.Results = append(out.Results, h)
	}
	slices.SortStableFunc(out.Results, func(a, b Hit) int { return cmp.Compare(b.score, a.score) })
	out.Results = out.Results[:min(len(out.Results), mostResults)]
	out.Answer = x.answer(want, known, in.App, out.Results)
	return out
}

// titleOf is the title of the whole article.
func (h *Hit) titleOf(x *index) string {
	for i := range x.docs {
		if d := &x.docs[i].hit; d.Kind == h.Kind && d.ID == h.ID && d.At == 0 {
			return d.Title
		}
	}
	return h.Title
}

// answer gives a question of the manual only if the wanted words and its own
// fit in both directions and no other question fits as well.
func (x *index) answer(want []string, known map[string]bool, app string, results []Hit) *Answer {
	best, second := 0.0, 0.0
	var found *question
	for i := range x.questions {
		q := &x.questions[i]
		have := 0
		for _, w := range want {
			if slices.Contains(q.words, w) || slices.ContainsFunc(x.same[w], func(s string) bool { return slices.Contains(q.words, s) }) {
				have++
			} else if !known[w] && slices.ContainsFunc(q.words, func(s string) bool { return len(w) > 3 && distance(w, s) <= 1 }) {
				have++
			}
		}
		s := 2 * float64(have) / float64(len(want)+len(q.words))
		if have < 2 && len(q.words) > 1 {
			continue
		}
		if s > best {
			best, second, found = s, best, q
		} else {
			second = max(second, s)
		}
	}
	if found == nil || best < 0.75 || best-second < 0.1 {
		return nil
	}
	a := found.a
	return &a
}

func shorten(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	s = string(r[:n])
	if i := strings.LastIndexByte(s, ' '); i > n/2 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ,;:") + "…"
}

// near names words that exist and look like the wanted ones.
func (x *index) near(text string) []string {
	titles := map[string]string{} // stem: the word as it is written
	for i := range x.docs {
		for _, w := range split(marked.ReplaceAllString(x.docs[i].hit.Title+" "+x.docs[i].hit.Text, "")) {
			if !empty[w] && len(w) > 2 {
				if s := stem(w); titles[s] == "" || len(w) < len(titles[s]) {
					titles[s] = w
				}
			}
		}
	}
	type guess struct {
		w string
		d int
	}
	l := []guess{}
	for _, w := range split(text) {
		if empty[w] || len(w) < 3 {
			continue
		}
		for _, s := range slices.Sorted(maps.Keys(titles)) {
			if d := min(distance(w, titles[s]), distance(stem(w), s)); d <= 1+len(w)/4 {
				l = append(l, guess{titles[s], d})
			}
		}
	}
	slices.SortStableFunc(l, func(a, b guess) int { return a.d - b.d })
	out := []string{}
	for _, g := range l {
		if len(out) < 3 && !slices.Contains(out, g.w) {
			out = append(out, g.w)
		}
	}
	return out
}

// parts explains the words of a message that are known by themselves.
func (x *index) parts(text string) []Word {
	out := []Word{}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`“”:;,()[]", r) }) {
		if h, ok := x.linux[w]; ok && len(out) < 5 && !slices.ContainsFunc(out, func(o Word) bool { return o.Text == w }) && len(w) > 2 {
			out = append(out, Word{w, h.Text})
		}
	}
	return out
}

// distance counts wrong, missing, additional and exchanged letters.
func distance(a, b string) int {
	if d := len(a) - len(b); d > 3 || d < -3 {
		return 9
	}
	x, y := []rune(a), []rune(b)
	var two []int
	last := make([]int, len(y)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(x); i++ {
		now := make([]int, len(y)+1)
		now[0] = i
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			now[j] = min(last[j]+1, now[j-1]+1, last[j-1]+c)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				now[j] = min(now[j], two[j-2]+1)
			}
		}
		two, last = last, now
	}
	return last[len(y)]
}

func (m *module) search(c *core.Ctx, in SearchIn) (SearchOut, error) {
	if len(in.Text) > 500 || strings.TrimSpace(in.Text) == "" {
		return SearchOut{}, fault.Invalid("text", "Enter what you are looking for, with up to 500 characters.")
	}
	out := m.index.search(c, in)
	for i := range out.Results {
		t := marked.ReplaceAllStringFunc(out.Results[i].Text, func(s string) string { return m.present(c, marked.FindStringSubmatch(s)[1]) })
		out.Results[i].Text = shorten(t, 180)
	}
	if out.Answer != nil {
		out.Answer.Parts = m.fill(c, out.Answer.Parts)
	}
	// A number is not searched for but looked up.
	if n := strings.ToUpper(strings.TrimSpace(in.Text)); strings.ContainsRune(n, '-') || m.lib.own[n] != nil {
		if e, ok := m.lib.own1(n); ok {
			out.Results = append([]Hit{{Kind: "error", ID: n, Title: n, Text: e.Message}}, out.Results...)
		}
	}
	if len(out.Results) == 0 {
		out.Says = fmt.Sprintf("Nothing found for “%s”.", shorten(in.Text, 60))
		out.Next = fault.Spec("HLP-05-E1").Next
		out.Close = m.index.near(in.Text)
	}
	return out, nil
}
