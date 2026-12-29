// Package redact hides secrets in text before it leaves the server (LOG-10).
//
//	r := redact.New(nil)            // the known kinds; nothing can switch them off
//	clean := r.Text(s)              // one independent text of any length
//	st := r.Stream(); st.Line(l)    // lines of one source, one after the other
//	w := r.Writer(dst); w.Close()   // any flow of bytes, cut anywhere
//
// Two methods work together: forms of keys and names of fields (scan.go), and
// fingerprints of values that are known to be secret (prints.go), so that a
// reader of logs never holds the values themselves.
//
// A secret that begins in one line and goes on in the next is recognised as
// well; for this a Stream remembers the last word of the line before. A mark
// replaces the value and names its kind: [hidden: github-token].
//
// It is a net and not a proof: a value in an unknown form that nobody named as
// a secret passes. Remove control sequences first (internal/logline), because
// they could cut a secret into pieces.
package redact

import (
	"bytes"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Pattern is an own pattern of the administrators.
type Pattern struct {
	Name string
	Expr *regexp.Regexp // linear in the length of the text, whatever it says
}

// Redactor is fixed after New and may be used by several goroutines.
type Redactor struct {
	own  []Pattern
	sets []*set
}

func New(own []Pattern, prints ...Prints) *Redactor {
	r := &Redactor{own: own}
	for _, p := range prints {
		if s := p.set(); s != nil {
			r.sets = append(r.sets, s)
		}
	}
	return r
}

// With returns a redactor that knows further values, for example those of one
// container.
func (r *Redactor) With(prints ...Prints) *Redactor {
	n := New(r.own, prints...)
	n.sets = append(n.sets, r.sets...)
	return n
}

type span struct {
	from, to int
	kind     string
	// open: the value may go on in the next line.
	open bool
	// part: a known beginning that is too short to be complete.
	part bool
}

// Mark is what replaces a value.
func Mark(kind string) string { return "[hidden: " + kind + "]" }

// find returns all spans in order and without overlaps.
func (r *Redactor) find(s string) []span {
	l := scan(s)
	for _, x := range r.sets {
		l = x.find(s, l)
	}
	for _, p := range r.own {
		for _, m := range p.Expr.FindAllStringIndex(s, -1) {
			if m[1] > m[0] {
				l = append(l, span{from: m[0], to: m[1], kind: p.Name})
			}
		}
	}
	return merge(l)
}

func merge(l []span) []span {
	if len(l) < 2 {
		return l
	}
	slices.SortStableFunc(l, func(a, b span) int { return a.from - b.from })
	out := l[:1]
	for _, x := range l[1:] {
		if last := &out[len(out)-1]; x.from < last.to {
			if x.to > last.to {
				last.to, last.open, last.part = x.to, x.open, x.part
			}
			continue
		}
		out = append(out, x)
	}
	return out
}

func put(s string, l []span) string {
	if len(l) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	at := 0
	for _, x := range l {
		b.WriteString(s[at:x.from])
		b.WriteString(Mark(x.kind))
		at = x.to
	}
	b.WriteString(s[at:])
	return b.String()
}

// Text hides the secrets of one text, which may have several lines.
func (r *Redactor) Text(s string) string {
	if !strings.Contains(s, "\n") {
		return put(s, r.find(s))
	}
	var b strings.Builder
	st := r.Stream()
	for l := range strings.Lines(s) {
		body := strings.TrimSuffix(l, "\n")
		out, _ := st.Line(body)
		b.WriteString(out)
		b.WriteString(l[len(body):])
	}
	return b.String()
}

// Stream follows the lines of one source. It is not for several goroutines.
type Stream struct {
	r    *Redactor
	key  int    // lines left inside a private key
	tail string // last word of the line before
}

func (r *Redactor) Stream() *Stream { return &Stream{r: r} }

const (
	keyLines = 200
	tailMax  = 256
)

// Line hides the secrets of the next line and names the kinds it found.
func (s *Stream) Line(l string) (string, []string) {
	var found []span
	if s.key > 0 {
		s.key--
		end := strings.Index(l, "-----END")
		stop := len(l)
		if end >= 0 {
			stop, s.key = end, 0
		}
		found = merge(append(keyText(l[:stop]), s.r.find(l)...))
	} else {
		found = s.r.find(l)
		if s.tail != "" {
			found = s.joined(l, found)
		}
		if i := strings.LastIndex(l, "-----BEGIN"); i >= 0 && isKeyHead(l[i:]) && !strings.Contains(l[i:], "-----END") {
			s.key = keyLines
		}
	}
	s.tail = lastWord(l)
	if len(found) == 0 {
		return l, nil
	}
	kinds := make([]string, 0, 1)
	for _, x := range found {
		if !slices.Contains(kinds, x.kind) {
			kinds = append(kinds, x.kind)
		}
	}
	return put(l, found), kinds
}

// joined looks for a secret that began in the line before.
func (s *Stream) joined(l string, found []span) []span {
	indent := len(l) - len(strings.TrimLeft(l, " \t"))
	rest := l[indent:]
	word := rest
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		word = rest[:i]
	}
	if len(word) < 4 || len(word) > 16<<10 {
		return found
	}
	alone := strings.TrimSpace(rest) == word
	n := len(s.tail)
	before := s.r.find(s.tail)
	for _, x := range s.r.find(s.tail + word) {
		if x.from >= n || x.to <= n {
			continue
		}
		// Was it complete already? Then the next line only belongs to it if
		// it consists of nothing but one word that looks like a key.
		done := slices.ContainsFunc(before, func(b span) bool { return b.from <= x.from && !b.part })
		if (done || x.open) && !(alone && looksRandom(word)) {
			continue
		}
		cut := span{from: indent, to: indent + x.to - n, kind: x.kind, open: x.open}
		found = slices.DeleteFunc(found, func(f span) bool { return f.from < cut.to })
		return append([]span{cut}, found...)
	}
	return found
}

func lastWord(l string) string {
	i := strings.LastIndexAny(l, " \t")
	w := l[i+1:]
	if len(w) > tailMax {
		w = w[len(w)-tailMax:]
	}
	return w
}

// Writer hides secrets in a flow of bytes. What it passes on is complete only
// after Close. A line longer than 64 KB is cut, at a space if there is one.
func (r *Redactor) Writer(w io.Writer) io.WriteCloser { return &writer{w: w, s: r.Stream()} }

type writer struct {
	w   io.Writer
	s   *Stream
	buf []byte
}

const maxHeld = 64 << 10

func (w *writer) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 && len(w.buf) < maxHeld {
			return len(p), nil
		}
		sep := 1
		if i < 0 {
			if i, sep = bytes.LastIndexByte(w.buf, ' '), 0; i <= 0 {
				i = len(w.buf)
			}
		}
		if err := w.line(w.buf[:i], w.buf[i:i+sep]); err != nil {
			return 0, err
		}
		w.buf = w.buf[i+sep:]
	}
}

func (w *writer) line(b, end []byte) error {
	s, _ := w.s.Line(string(b))
	_, err := io.WriteString(w.w, s+string(end))
	return err
}

func (w *writer) Close() error {
	b := w.buf
	w.buf = nil
	return w.line(b, nil)
}
