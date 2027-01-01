package builder

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/redact"
)

// Unlike the readers of logs, the Builder holds the secret values themselves.
// So it can also find one that is spread over any number of lines, as
// `base64` prints it. White space does not count in a comparison.

const (
	headLen = redact.MinValue // shorter values would hide ordinary words
	// Longer forms are cut into tiles. Whoever prints all of a form also
	// prints all of its tiles.
	formMax = 256
	tileLen = 64
	// Of a longer value only the plain form is known.
	encodeMax = 64 << 10
	// The part of a value that may appear when its rest does not follow in time.
	beginMax = 3
)

// forms are the spellings of all secret values.
type forms struct {
	by     map[uint64][]string // by the first characters, the longest first
	bits   [4096]uint64
	begins map[string]bool // up to headLen-1 characters
}

func blank(r byte) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

func newForms(values []string) *forms {
	f := &forms{by: map[uint64][]string{}, begins: map[string]bool{}}
	seen := map[string]bool{}
	for _, v := range values {
		for _, s := range spellings(v) {
			for _, t := range tiles(compact(s)) {
				if !seen[t] {
					seen[t] = true
					f.add(t)
				}
			}
		}
	}
	for _, l := range f.by {
		slices.SortFunc(l, func(a, b string) int { return len(b) - len(a) })
	}
	return f
}

func compact(s string) string {
	b := make([]byte, 0, len(s))
	for i := range len(s) {
		if !blank(s[i]) {
			b = append(b, s[i])
		}
	}
	return string(b)
}

func tiles(s string) []string {
	if len(s) < headLen {
		return nil
	}
	if len(s) <= formMax {
		return []string{s}
	}
	var out []string
	for len(s) >= 2*tileLen {
		out = append(out, s[:tileLen])
		s = s[tileLen:]
	}
	return append(out, s)
}

func spellings(v string) []string {
	if len(compact(v)) < headLen {
		return nil
	}
	out := []string{v}
	if len(v) > encodeMax {
		return out
	}
	h := hex.EncodeToString([]byte(v))
	out = append(out, h, strings.ToUpper(h))
	for _, e := range []string{url.QueryEscape(v), url.PathEscape(v)} {
		out = append(out, e, lowerEscapes(e))
	}
	if b, err := json.Marshal(v); err == nil {
		out = append(out, string(b[1:len(b)-1]))
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for pad := range 3 {
			// Characters at the edges also depend on the neighbours.
			s := enc.EncodeToString([]byte(strings.Repeat("x", pad) + v))
			from, to := []int{0, 2, 3}[pad], len(s)
			if (pad+len(v))%3 != 0 {
				to--
			}
			out = append(out, s[from:to])
		}
	}
	return out
}

func lowerEscapes(s string) string {
	b := []byte(s)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			copy(b[i+1:], strings.ToLower(s[i+1:i+3]))
			i += 2
		}
	}
	return string(b)
}

func head(s string) (x uint64) {
	for i := range headLen {
		x = x<<8 | uint64(s[i])
	}
	return x
}

func bit(x uint64) (int, uint64) {
	x *= 0x9e3779b97f4a7c15
	return int(x >> 52), 1 << (x >> 46 & 63)
}

func (f *forms) add(s string) {
	x := head(s)
	i, b := bit(x)
	f.bits[i] |= b
	f.by[x] = append(f.by[x], s)
	for n := 1; n < headLen; n++ {
		f.begins[s[:n]] = true
	}
}

func (f *forms) at(s string) []string {
	x := head(s)
	if i, b := bit(x); f.bits[i]&b == 0 {
		return nil
	}
	return f.by[x]
}

type cut struct{ from, to int }

// find returns every place of a form in s.
func (f *forms) find(s string) (out []cut) {
	for i := 0; i+headLen <= len(s); i++ {
		for _, x := range f.at(s[i:]) {
			if strings.HasPrefix(s[i:], x) {
				out = append(out, cut{i, i + len(x)})
				break
			}
		}
	}
	return out
}

// open is where the longest end of s begins that could go on as a form.
func (f *forms) open(s string) int {
	for i := max(0, len(s)-formMax+1); i < len(s); i++ {
		t := s[i:]
		if len(t) < headLen {
			if f.begins[t] {
				return i
			}
			continue
		}
		for _, x := range f.at(t) {
			if len(x) > len(t) && strings.HasPrefix(x, t) {
				return i
			}
		}
	}
	return len(s)
}

// held is a line that is not yet passed on, because a secret may have begun
// in it.
type held struct {
	text string
	pos  []int // of each character that counts
	cuts []cut // in text
	// from is where the characters of this line begin in flow.tail. It may be
	// negative: what lies before is settled.
	from int
}

// flow follows one output. A line comes back when it is certain what of it
// has to be hidden: usually at once, otherwise with the next line or Flush.
type flow struct {
	f    *forms
	next *redact.Stream // the known forms of keys
	tail string         // could be the beginning of a form
	wait []*held        // lines with a part of tail
}

func newFlow(f *forms) *flow { return &flow{f: f, next: redact.New(nil).Stream()} }

func (w *flow) Line(l string) []string {
	h := &held{text: l, from: len(w.tail)}
	b := make([]byte, 0, len(l))
	for i := range len(l) {
		if !blank(l[i]) {
			b = append(b, l[i])
			h.pos = append(h.pos, i)
		}
	}
	t := w.tail + string(b)
	w.wait = append(w.wait, h)
	for _, c := range w.f.find(t) {
		w.hide(c)
	}
	at := w.f.open(t)
	w.tail = t[at:]
	for _, x := range w.wait {
		x.from -= at
	}
	return w.settle(func(x *held) bool { return x.from+len(x.pos) <= 0 })
}

// hide marks a place of the joined text in the lines that it comes from.
func (w *flow) hide(c cut) {
	for _, x := range w.wait {
		from, to := max(c.from-x.from, 0), min(c.to-x.from, len(x.pos))
		if from < to {
			x.cuts = append(x.cuts, cut{x.pos[from], x.pos[to-1] + 1})
		}
	}
}

func (w *flow) settle(done func(*held) bool) (out []string) {
	n := 0
	for n < len(w.wait) && (done(w.wait[n]) || len(w.wait[n].pos) == 0 && w.tail == "") {
		s, _ := w.next.Line(w.wait[n].put())
		out = append(out, s)
		n++
	}
	w.wait = slices.Delete(w.wait, 0, n)
	return out
}

// Flush gives everything back that waits. What looks like the beginning of a
// secret is hidden, unless it is as short as the ends of ordinary words. The
// rest is still recognised when it comes later.
func (w *flow) Flush() []string {
	if len(w.wait) == 0 {
		return nil
	}
	if len(w.tail) > beginMax {
		w.hide(cut{0, len(w.tail)})
	}
	return w.settle(func(*held) bool { return true })
}

func (h *held) put() string {
	if len(h.cuts) == 0 {
		return h.text
	}
	slices.SortFunc(h.cuts, func(a, b cut) int { return a.from - b.from })
	var b strings.Builder
	at := -1
	last := 0
	for _, c := range h.cuts {
		if at < 0 || c.from > last {
			b.WriteString(h.text[last:c.from])
			b.WriteString(redact.Mark("secret"))
			at = c.from
		}
		last = max(last, c.to)
	}
	b.WriteString(h.text[last:])
	return b.String()
}
