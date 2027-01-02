package keep

import (
	"bytes"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/worker/trm/marks"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// What the keeper hears in the output: where commands begin and end, the text
// that somebody waits for, and silence.

const (
	startAfter = 1500 * time.Millisecond // without marks
	overGrace  = 10 * time.Minute        // for the running program of an elevated shell
	textMax    = 200
)

type command struct {
	text   string
	keep   bool
	folder string
	at     time.Time
	tag    string
}

type heed struct {
	in     marks.Reader
	start  string // typed at the first prompt
	begins string // its tag
	after  time.Time
	run    *command
	prior  string // text of the last command that the shell remembers
	folder string
	tag    string    // of a command that was typed by order
	typed  time.Time // when, until the shell reports its begin
	shell  string
	past   chan past.Entry
	book   *past.Book

	plain  marks.Plain
	tail   []byte // visible output, for the awaited text
	silent time.Time
	open   bool // the last line has not ended
	begun  bool // an elevated shell has reached its first prompt
}

func (h *heed) begin(k *keeper, c Config) {
	h.in.Word = c.Word
	h.start, h.begins, h.after = c.Start, c.Tag, time.Now().Add(startAfter)
	h.shell, h.folder = path.Base(c.Shell), c.Folder
	h.past = make(chan past.Entry, 32)
	if c.Past != nil {
		h.book, _ = past.Open(c.Past.Dir, c.Past.Key, c.Person)
	}
	if c.Raised != nil {
		h.shell, h.folder = "root", "/root"
		k.info.Program = h.shell
	}
}

// remember writes commands down beside the output, which never waits for it.
func (h *heed) remember() {
	for e := range h.past {
		if h.book != nil {
			_ = h.book.Add(e) // a full disk is no reason to disturb the shell
		}
	}
}

func (h *heed) seen() (bool, string, string) {
	if h.run == nil {
		return false, h.shell, h.folder
	}
	return true, programOf(h.run.text, h.shell), h.folder
}

// programOf is the first word of a command, if it can be shown.
func programOf(text, or string) string {
	for _, w := range strings.Fields(text) {
		if strings.Contains(w, "=") {
			continue
		}
		w = path.Base(w)
		if len(w) > 32 || strings.ContainsFunc(w, func(r rune) bool {
			return !(r == '-' || r == '_' || r == '.' || r == '+' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
		}) {
			break
		}
		return w
	}
	return or
}

// listenTo is called with every piece of output.
func (k *keeper) listenTo(p []byte, now time.Time) {
	h := &k.heed
	if k.over {
		return
	}
	changed := false
	h.in.Write(p, func(m marks.Mark) { k.mark(m, now); changed = true })
	h.open = len(p) > 0 && p[len(p)-1] != '\n'
	if !h.begun && (k.info.Marks || bytes.Contains(p, []byte("\x1b[?2004h")) || bytes.HasSuffix(p, []byte("# "))) {
		h.begun = true
	}
	if b := k.info.Bell; b != nil && b.Text != "" {
		h.tail = h.plain.Add(h.tail, p)
		if bytes.Contains(h.tail, []byte(b.Text)) {
			k.ring("text", 0, now)
			changed = true
		} else if n := len(h.tail) - len(b.Text); n > 0 {
			h.tail = append(h.tail[:0], h.tail[n:]...)
		}
	}
	h.silent = time.Time{}
	if changed {
		k.changed()
		k.poke()
	}
}

func (k *keeper) mark(m marks.Mark, now time.Time) {
	h := &k.heed
	switch m.Kind {
	case 'P':
		k.info.Marks = true
		h.folder = m.Text
		if k.info.Raised != nil && k.info.Raised.Over {
			go k.end(ByTime, 3*time.Second)
			return
		}
		k.begin()
	case 'C':
		k.info.Marks = true
		at := now.UTC()
		h.run = &command{text: m.Text, folder: h.folder, at: now, tag: h.tag}
		h.tag, h.typed = "", time.Time{}
		switch m.How {
		case '+':
			h.run.keep, h.prior = true, m.Text
		case '=':
			// Not in the history of the shell: the same command again, or one
			// that somebody keeps out with a blank in front.
			h.run.keep = !m.Space && h.prior == m.Text
			if h.prior == "" && !m.Space {
				h.prior = m.Text
			}
		}
		k.info.CommandAt = &at
		if k.info.Raised != nil {
			k.info.Busy, k.info.Program, _ = h.seen()
		}
	case 'D':
		r := h.run
		if r == nil {
			return
		}
		code, _ := strconv.Atoi(m.Text)
		ms := now.Sub(r.at).Milliseconds()
		n := 1
		if k.info.Last != nil {
			n = k.info.Last.N + 1
		}
		k.info.Last = &Last{N: n, Code: code, Ms: ms, Tag: r.tag}
		if b := k.info.Bell; b != nil {
			switch {
			case code != 0 && (b.Failed || b.Finished):
				k.ring("failed", code, now)
			case b.Finished:
				k.ring("finished", 0, now)
			case b.Failed:
				k.info.Bell = nil // it went well, so there is nothing to tell
			}
		}
		if r.keep {
			select {
			case h.past <- past.Entry{Command: r.text, Folder: r.folder, Project: k.info.Project, Shell: k.info.ID, At: r.at.UnixMilli(), Ms: ms, Code: code, Root: k.info.Raised != nil}:
			default:
			}
		}
		h.run, k.info.CommandAt = nil, nil
		if k.info.Raised != nil {
			k.info.Busy, k.info.Program, _ = h.seen()
		}
	}
}

// begin types what a profile starts with.
func (k *keeper) begin() {
	if s := k.heed.start; s != "" {
		k.heed.start = ""
		if k.heed.begins != "" {
			k.heed.tag, k.heed.typed = k.heed.begins, time.Now()
		}
		k.input = append(k.input, s+"\r"...)
	}
}

// ring tells about one thing and no longer waits for it.
func (k *keeper) ring(why string, code int, now time.Time) {
	b, h := k.info.Bell, &k.heed
	r := &Rang{N: 1, Why: why, Code: code, Outside: b.Outside, Asks: why == "silent" && h.open, Program: k.info.Program}
	if k.info.Rang != nil {
		r.N = k.info.Rang.N + 1
	}
	if h.run != nil {
		r.Ms = now.Sub(h.run.at).Milliseconds()
		r.Program = programOf(h.run.text, r.Program)
	}
	for v := range k.viewers {
		r.Seen = r.Seen || v.visible
	}
	k.info.Rang = r
	left := *b
	switch why {
	case "silent":
		left.SilentMs = 0
	case "text":
		left.Text, h.tail = "", nil
	default:
		left = Bell{}
	}
	if k.info.Bell = &left; !left.Finished && !left.Failed && left.SilentMs == 0 && left.Text == "" {
		k.info.Bell = nil
	}
}

// ringAtEnd: the shell itself has ended while somebody waited for a program.
func (k *keeper) ringAtEnd() {
	if k.info.Bell == nil || k.reason == ByPerson || k.reason == ByClosing {
		return
	}
	code := 0
	if k.info.ExitCode != nil {
		code = *k.info.ExitCode
	}
	why := "finished"
	if code != 0 {
		why = "failed"
	}
	k.ring(why, code, time.Now())
}

// watchful returns when silence, a start or a deadline has to be looked at.
func (k *keeper) watchful(now time.Time) time.Duration {
	next := time.Minute
	if k.heed.start != "" {
		if d := k.heed.after.Sub(now); d > 0 {
			next = min(next, d)
		} else {
			k.begin()
			k.cond.Broadcast()
		}
	}
	if b := k.info.Bell; b != nil && b.SilentMs > 0 && k.heed.silent.IsZero() {
		if d := time.Duration(b.SilentMs)*time.Millisecond - now.Sub(k.lastOut); d > 0 {
			next = min(next, d)
		} else {
			k.heed.silent = now
			if k.info.Busy || k.heed.run != nil {
				k.ring("silent", 0, now)
				k.changed()
			}
		}
	}
	return max(next, 20*time.Millisecond)
}

// deadline watches the time of an elevated shell. It returns when it wants to
// be asked again.
func (k *keeper) deadline(now time.Time) time.Duration {
	r := k.info.Raised
	if r == nil {
		return time.Minute
	}
	switch left := r.Until.Sub(now); {
	case left > 0:
		return max(min(left, time.Minute), 20*time.Millisecond)
	case k.heed.run == nil, left < -overGrace, now.After(r.Last):
		go k.end(ByTime, 3*time.Second)
	case !r.Over:
		// The program goes on; what was typed ahead does not.
		n := *r
		n.Over = true
		k.info.Raised = &n
		k.input, k.heed.start = nil, ""
		k.changed()
	}
	return time.Second
}

// allowed cuts input to what may still arrive. After the time of an elevated
// shell only the key that stops the running program counts.
func (k *keeper) allowed(p []byte) []byte {
	r := k.info.Raised
	if r == nil || !r.Over && time.Now().Before(r.Until) {
		return p
	}
	return bytes.Repeat([]byte{3}, bytes.Count(p, []byte{3}))
}

// passes tells how much of the waiting input may go to the terminal now.
//
// systemd-run loses the output of the new shell for ever if something is typed
// before the shell has opened its terminal. So an elevated shell gets nothing
// before its first prompt but the answer to a question of sudo: one line, when
// there is a line that has not ended.
func (k *keeper) passes() int {
	n := min(len(k.input), 4<<10)
	if n == 0 || k.info.Raised == nil || k.heed.begun {
		return n
	}
	if !k.heed.open {
		if k.input[0] == 3 {
			return 1
		}
		return 0
	}
	if i := bytes.IndexAny(k.input[:n], "\r\n"); i >= 0 {
		k.heed.open = false
		return i + 1
	}
	return n
}

func (k *keeper) people() (n int) {
	for v := range k.viewers {
		if !v.record {
			n++
		}
	}
	return n
}

// fit sets whose window decides about the size. Only one can.
func (k *keeper) fit(v *viewer, how string) {
	v.fit = ""
	switch how {
	case FitKeep:
		v.fit = how
	case FitMine:
		for o := range k.viewers {
			if o.fit == FitMine {
				o.fit = ""
			}
		}
		v.fit = how
	}
}

// Answers of order.
const (
	NoMarks = "no marks"
	IsBusy  = "busy"
	NotFit  = "not fit"
)

// order carries out a request about the running shell, or says why not.
func (k *keeper) order(r Request) string {
	if k.over {
		return NotFit
	}
	switch r.Op {
	case "bell":
		b := r.Bell
		if b != nil && (b.Finished || b.Failed) && !k.info.Marks {
			return NoMarks
		}
		if b != nil && (len(b.Text) > textMax || !utf8.ValidString(b.Text) || b.SilentMs < 0) {
			return NotFit
		}
		k.info.Bell, k.heed.tail, k.heed.silent, k.heed.plain = b, nil, time.Time{}, marks.Plain{}
		if b != nil && b.SilentMs > 0 {
			k.lastOut = time.Now() // the silence begins now
		}
	case "type":
		if r.Text == "" || strings.ContainsFunc(r.Text, func(c rune) bool { return c < 0x20 || c >= 0x7f && c < 0xa0 }) || !utf8.ValidString(r.Text) {
			return NotFit
		}
		k.look() // what was seen last can be older than the end of the last command
		if k.info.Busy || k.heed.run != nil || time.Since(k.heed.typed) < 2*time.Second || k.heed.start != "" || len(k.input) > 0 || k.info.Raised != nil && (k.info.Raised.Over || !time.Now().Before(k.info.Raised.Until)) {
			return IsBusy
		}
		// What stands half written at the prompt must not become a part of it.
		s := "\x15" + r.Text + "\r"
		if k.log.m.on(2004) {
			s = "\x05\x15\x1b[200~" + r.Text + "\x1b[201~\r"
		}
		k.input, k.heed.tag, k.heed.typed, k.typed = append(k.input, s...), r.Tag, time.Now(), true
		k.info.ActiveAt = time.Now().UTC()
	case "extend":
		if k.info.Raised == nil || r.Until == nil || k.reason != "" {
			return NotFit
		}
		n := *k.info.Raised
		n.Until, n.Over = *r.Until, false
		if n.Until.After(n.Last.Add(-overGrace)) {
			n.Until = n.Last.Add(-overGrace)
		}
		k.info.Raised = &n
	}
	_ = k.save()
	k.changed()
	k.poke()
	return ""
}
