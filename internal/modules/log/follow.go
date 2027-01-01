package logs

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Ask is what a person can choose when following a log.
type Ask struct {
	Lines int    `json:"lines,omitempty"` // 500
	Since string `json:"since,omitempty"` // a time
	// Speed is "sample" (the start: above 2,000 lines in a second only a part
	// is sent, with the exact number of the others) or "all".
	Speed string `json:"speed,omitempty"`
	// Text and Levels leave out other lines. They look at the text after
	// secrets were hidden, so nobody can guess a secret by searching for it.
	Text   string   `json:"text,omitempty"`
	Levels []string `json:"levels,omitempty"`
}

// Source is one log as Follow reads it.
type Source struct {
	Object core.Object
	Name   string
	// Open starts a reader that sends logline.Batch messages. Another first
	// message goes to Head.
	Open func(logapi.Place) (*rpc.Call, error)
	// Head may return fingerprints of secrets that belong to this source.
	Head func(json.RawMessage) (*redact.Prints, error)
	// Bytes: positions are bytes in a file and not times.
	Bytes bool
	// Key and Columns are set by the view of all logs: entries say where they
	// come from, and one source that cannot be read does not end the others.
	Key string
	// File: the positions are bytes, but the place is asked as a time.
	File    bool
	Read    fields.Reader
	Columns []string
	// Begin replaces the place of a first look, for example the last start.
	Begin func(logapi.Place) logapi.Place
}

// Entry is one line for people.
type Entry struct {
	// ID is the same whenever the line is read again, so that a browser
	// recognises lines that it has already.
	ID     string `json:"id"`
	At     string `json:"at,omitempty"`
	Text   string `json:"text"`
	Level  string `json:"level,omitempty"`
	Err    bool   `json:"err,omitempty"`
	From   string `json:"from,omitempty"`
	Source int    `json:"source,omitempty"`
	Cut    int    `json:"cut,omitempty"`
	// Skipped is the exact number of lines that were left out here. Such an
	// entry has no text.
	Skipped int `json:"skipped,omitempty"`
	// Pos is the place of the entry for logs.entry, in the view of all logs.
	Pos string `json:"pos,omitempty"`
	// Fields are those that were asked for as columns (LOG-04).
	Fields map[string]string `json:"fields,omitempty"`

	sort int64 // the time, without jumps of clocks
	at   int64
	pos  int64
}

// Message is what the browser receives. Seq is a time in microseconds or a
// position in bytes; with it the browser continues after a break.
type Message struct {
	Seq     int64    `json:"seq"`
	Entries []Entry  `json:"entries"`
	Sources []string `json:"sources,omitempty"` // in the first message
	Live    bool     `json:"live,omitempty"`    // all that existed was sent
	Resumed bool     `json:"resumed,omitempty"` // the gap was filled
	Looked  int      `json:"looked,omitempty"`  // lines that a filter has read
	Rate    int      `json:"rate,omitempty"`    // lines in the last second, above the limit
	// Keys, Unread and Local belong to the view of all logs (LOG-01).
	Keys   []string `json:"keys,omitempty"`
	Unread []Unread `json:"unread,omitempty"`
	Local  []int    `json:"local,omitempty"` // sources whose times name no zone
}

const (
	usualLines = 500
	maxLines   = 50_000
	gapLines   = 10_000 // more missed lines are not sent afterwards
	perSecond  = 2000
	tick       = 100 * time.Millisecond
	overlap    = time.Second // read again after a break, against clocks that jump
	filterLook = 20
	perMessage = 500
)

func (a *Ask) check() error {
	if a.Lines == 0 {
		a.Lines = usualLines
	}
	if a.Lines < 1 || a.Lines > maxLines {
		return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
	}
	if a.Speed != "" && a.Speed != "sample" && a.Speed != "all" {
		return fault.Invalid("speed", "Choose a sample or everything.")
	}
	if len(a.Text) > 200 {
		return fault.Invalid("text", "Search for at most 200 characters.")
	}
	for _, l := range a.Levels {
		if !slices.Contains([]string{logline.Error, logline.Warning, logline.Info, logline.Debug, "none"}, l) {
			return fault.Invalid("levels", "Choose from the offered levels.")
		}
	}
	return nil
}

func (a *Ask) filters() bool { return a.Text != "" || len(a.Levels) > 0 }

func (a *Ask) fits(e *Entry) bool {
	if len(a.Levels) > 0 {
		l := e.Level
		if l == "" {
			l = "none"
		}
		if !slices.Contains(a.Levels, l) {
			return false
		}
	}
	return a.Text == "" || strings.Contains(strings.ToLower(e.Text), a.Text)
}

// refiner turns the raw lines of one source into entries.
type refiner struct {
	m     *Module
	src   *Source
	n     int
	hide  *redact.Redactor
	extra *redact.Prints
	line  map[bool]*redact.Stream // each output has its own flow of lines
	last  int64
	same  map[uint64]int // equal lines at the same moment
	clock int64          // the latest time so far
	local bool
}

func (r *refiner) reset() { r.line = map[bool]*redact.Stream{} }

func (r *refiner) refine(l logline.Raw) Entry {
	if h := r.m.hide.Load(); h != r.hide {
		r.hide, r.line = h, map[bool]*redact.Stream{}
	}
	st := r.line[l.Err]
	if st == nil {
		h := r.hide
		if r.extra != nil {
			h = h.With(*r.extra)
		}
		st = h.Stream()
		r.line[l.Err] = st
	}
	// First the control sequences: they could cut a secret into pieces.
	text, kinds := st.Line(logline.Clean(l.Text))
	e := Entry{Text: text, Level: l.Level, Err: l.Err, From: logline.Clean(l.From), Source: r.n, Cut: l.Cut, at: l.At}
	if e.Level == "" || e.Level == logline.Info {
		if v := logline.Level(text); v != "" {
			e.Level = v
		}
	}
	if len(kinds) > 0 {
		r.m.found(r.src.Object, r.src.Name, kinds)
	}
	h := fnv.New64a()
	if r.src.Bytes {
		e.pos, _ = strconv.ParseInt(l.Pos, 10, 64)
		_, _ = io.WriteString(h, l.Pos)
	} else {
		if l.At != r.last || r.same == nil {
			r.last, r.same = l.At, map[uint64]int{}
		}
		_, _ = io.WriteString(h, strconv.FormatInt(l.At, 36)+"\x00"+strconv.FormatBool(l.Err)+l.From+"\x00"+strconv.Itoa(r.n)+"\x00"+l.Text)
		n := r.same[h.Sum64()]
		r.same[h.Sum64()]++
		if n > 0 {
			_, _ = io.WriteString(h, "\x00"+strconv.Itoa(n))
		}
	}
	e.ID = strconv.FormatUint(h.Sum64(), 36)
	e.sort = r.steady(l.At)
	r.local = r.local || l.Local
	if r.src.Key != "" {
		if e.Pos = l.Pos; e.Pos == "" && l.At > 0 {
			e.Pos = strconv.FormatInt(l.At, 10) + ".0"
		}
		e.Level, e.Fields = columns(&r.src.Read, &e, r.src.Columns)
	}
	if l.At > 0 {
		e.At = time.Unix(0, l.At).UTC().Format("2006-01-02T15:04:05.000000Z")
	}
	return e
}

// steady keeps the order of a source: programs with several threads mix their
// times a little, and a clock can jump. Only real steps back are followed.
func (r *refiner) steady(at int64) int64 {
	if at == 0 || at > time.Now().Add(5*time.Minute).UnixNano() || at < r.clock && r.clock-at <= int64(5*time.Second) {
		return r.clock
	}
	r.clock = at
	return at
}

func (e *Entry) seq(bytes bool) int64 {
	if bytes {
		return e.pos
	}
	return e.at / 1000
}

type arrived struct {
	n    int
	b    logline.Batch
	err  error
	over bool
}

// Follow sends the lines of one or several sources to a browser until it
// leaves. Several sources are put in the order of time.
func (m *Module) Follow(c *core.Ctx, s *rpc.Stream, ask Ask, src []Source) error {
	if err := ask.check(); err != nil {
		return err
	}
	ask.Text = strings.ToLower(ask.Text)
	place := logapi.Place{Lines: ask.Lines}
	if ask.filters() {
		place.Lines = min(ask.Lines*filterLook, maxLines)
	}
	if ask.Since != "" {
		t, err := time.Parse(time.RFC3339Nano, ask.Since)
		if err != nil || t.Year() < 1971 || t.Year() > 2200 {
			return fault.Invalid("since", "Choose a time.")
		}
		place.Since = t.UnixNano()
	}
	resumed := false
	if c.After != nil && *c.After > 0 && *c.After < math.MaxInt64/2000 {
		resumed = true
		place = logapi.Place{Since: *c.After * 1000, Lines: gapLines + 1}
		if src[0].Bytes {
			place.Since = *c.After
		} else {
			place.Since -= int64(overlap)
		}
	}
	names := make([]string, len(src))
	for i := range src {
		names[i] = src[i].Name
	}
	return m.run(c, s, ask, src, place, resumed, names)
}

func (m *Module) run(c *core.Ctx, s *rpc.Stream, ask Ask, src []Source, place logapi.Place, resumed bool, names []string) error {
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	in := make(chan arrived) // without a store: a slow browser slows the source
	refiners := make([]*refiner, len(src))
	waiting, open, looked := len(src), len(src), 0
	done := make([]bool, len(src))
	var unread []Unread
	for i := range src {
		p := place
		if src[i].Begin != nil && !resumed {
			p = src[i].Begin(p)
		}
		refiners[i] = &refiner{m: m, src: &src[i], n: i, line: map[bool]*redact.Stream{}}
		call, err := src[i].Open(p)
		if err == nil {
			defer call.Close()
			err = refiners[i].head(call)
		}
		if err != nil {
			if src[i].Key == "" || ctx.Err() != nil {
				return err
			}
			unread = append(unread, Unread{Source: i, Key: src[i].Key, Fault: fault.From(err)})
			done[i] = true
			waiting, open = waiting-1, open-1
			continue
		}
		go func() {
			for {
				a := arrived{n: i}
				if f, err := call.Recv(); err != nil {
					a.err, a.over = err, true
				} else {
					a.err = json.Unmarshal(f.Message, &a.b)
				}
				select {
				case in <- a:
				case <-ctx.Done():
					return
				}
				if a.over || a.err != nil {
					return
				}
			}
		}()
	}
	out := &sender{s: s, ask: ask, bytes: src[0].Bytes, first: Message{Sources: names, Resumed: resumed}}
	// The past of all sources is collected and put in order.
	begin := time.Now().UnixNano()
	var past []Entry
	seen := make([]int, len(src))
	for waiting > 0 {
		var a arrived
		select {
		case <-ctx.Done():
			return ctx.Err()
		case a = <-in:
		}
		if a.over || a.err != nil {
			if !errors.Is(a.err, io.EOF) {
				if src[a.n].Key == "" {
					return a.err
				}
				unread = append(unread, Unread{Source: a.n, Key: src[a.n].Key, Fault: fault.From(a.err)})
				a.over = true
			}
			open--
		}
		late := a.over || a.b.Live
		for _, l := range a.b.Lines {
			e := refiners[a.n].refine(l)
			looked++
			seen[a.n]++
			late = late || l.At >= begin
			if ask.fits(&e) {
				past = append(past, e)
			}
		}
		if !ask.filters() && seen[a.n] >= maxLines {
			late = true
		}
		if late && !done[a.n] {
			done[a.n] = true
			waiting--
		}
		if resumed && looked > gapLines {
			// Too much was missed: the browser begins again.
			if err := s.Send(core.Gap{Gap: true}); err != nil {
				return err
			}
			cancel()
			return m.run(c, s, ask, src, logapi.Place{Lines: ask.Lines}, false, names)
		}
	}
	if len(src) > 1 {
		slices.SortStableFunc(past, func(a, b Entry) int {
			switch {
			case a.sort < b.sort:
				return -1
			case a.sort > b.sort:
				return 1
			}
			return a.Source - b.Source // each source keeps its own order
		})
	}
	if !resumed && len(past) > ask.Lines && place.Since == 0 && src[0].Begin == nil {
		past = past[len(past)-ask.Lines:]
	}
	if ask.filters() {
		out.first.Looked = looked
	}
	out.first.Live = true
	if src[0].Key != "" {
		out.first.Unread = unread
		for i := range src {
			out.first.Keys = append(out.first.Keys, src[i].Key)
			if refiners[i].local {
				out.first.Local = append(out.first.Local, i)
			}
		}
	}
	if err := out.past(past); err != nil {
		return err
	}
	for open > 0 {
		var a arrived
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-out.timer():
			if err := out.flush(); err != nil {
				return err
			}
			continue
		case a = <-in:
		}
		if a.over || a.err != nil {
			open--
			if !errors.Is(a.err, io.EOF) {
				if err := out.flush(); src[a.n].Key == "" || err != nil {
					return a.err
				}
				if err := out.send(nil, Message{Unread: []Unread{{Source: a.n, Key: src[a.n].Key, Fault: fault.From(a.err)}}}); err != nil {
					return err
				}
			}
			continue
		}
		for _, l := range a.b.Lines {
			if err := out.add(refiners[a.n].refine(l)); err != nil {
				return err
			}
		}
	}
	return out.flush()
}

func (r *refiner) head(call *rpc.Call) error {
	if r.src.Head == nil {
		return nil
	}
	f, err := call.Recv()
	if err != nil {
		return err
	}
	r.extra, err = r.src.Head(f.Message)
	return err
}

// sender collects entries for a moment and leaves out what nobody could read.
type sender struct {
	s     *rpc.Stream
	ask   Ask
	bytes bool
	first Message
	seq   int64

	buf     []Entry
	due     *time.Timer
	window  time.Time
	budget  int
	skipped int

	second time.Time
	count  int
	rate   int
}

func (o *sender) send(l []Entry, base Message) error {
	for i := range l {
		o.seq = max(o.seq, l[i].seq(o.bytes))
	}
	base.Seq, base.Entries, base.Rate = max(o.seq, 1), l, o.rate
	if base.Entries == nil {
		base.Entries = []Entry{}
	}
	return o.s.Send(base)
}

func (o *sender) past(l []Entry) error {
	for len(l) > perMessage {
		m := o.first
		m.Live, m.Looked, m.Unread, m.Local = false, 0, nil, nil
		if err := o.send(l[:perMessage], m); err != nil {
			return err
		}
		o.first.Sources, o.first.Resumed, o.first.Keys = nil, false, nil
		l = l[perMessage:]
	}
	return o.send(l, o.first)
}

func (o *sender) timer() <-chan time.Time {
	if o.due == nil {
		return nil
	}
	return o.due.C
}

func (o *sender) add(e Entry) error {
	now := time.Now()
	if now.Sub(o.second) >= time.Second {
		o.rate = 0
		if o.count > perSecond {
			o.rate = o.count
		}
		o.second, o.count = now, 0
	}
	o.count++
	if !o.ask.fits(&e) {
		return nil
	}
	if o.ask.Speed != "all" && e.Level != logline.Error {
		if now.Sub(o.window) >= tick {
			o.window, o.budget = now, perSecond/int(time.Second/tick)
		}
		if o.budget--; o.budget < 0 {
			// The place in the log is still remembered.
			o.seq = max(o.seq, e.seq(o.bytes))
			o.skipped++
			o.wake()
			return nil
		}
	}
	o.gap()
	o.buf = append(o.buf, e)
	if len(o.buf) >= perMessage {
		return o.flush()
	}
	o.wake()
	return nil
}

func (o *sender) wake() {
	if o.due == nil {
		o.due = time.NewTimer(tick / 2)
	}
}

func (o *sender) gap() {
	if o.skipped > 0 {
		o.buf = append(o.buf, Entry{ID: "skip-" + core.NewID()[:8], Skipped: o.skipped})
		o.skipped = 0
	}
}

func (o *sender) flush() error {
	if o.due != nil {
		o.due.Stop()
		o.due = nil
	}
	o.gap()
	if len(o.buf) == 0 {
		return nil
	}
	l := o.buf
	o.buf = nil
	return o.send(l, Message{})
}

// Tail reads the last lines of a source once, clean and without secrets.
func (m *Module) Tail(c *core.Ctx, src Source, p logapi.Place) ([]Entry, error) {
	call, err := src.Open(p)
	if err != nil {
		return nil, err
	}
	defer call.Close()
	r := &refiner{m: m, src: &src, line: map[bool]*redact.Stream{}}
	if err := r.head(call); err != nil {
		return nil, err
	}
	out := []Entry{}
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		var b logline.Batch
		if err := json.Unmarshal(f.Message, &b); err != nil {
			return nil, err
		}
		for _, l := range b.Lines {
			out = append(out, r.refine(l))
		}
		if b.Live {
			return out, nil
		}
	}
}

// found tells once a day that a source writes secrets into its log. The event
// names the place and the kind, never the value.
func (m *Module) found(o core.Object, name string, kinds []string) {
	now := time.Now()
	for _, k := range kinds {
		key := o.Kind + ":" + o.ID + "\x00" + k
		m.mu.Lock()
		fresh := now.Sub(m.told[key]) > 24*time.Hour
		if fresh {
			if len(m.told) > 5000 {
				clear(m.told)
			}
			m.told[key] = now
		}
		m.mu.Unlock()
		if !fresh || o.Kind == "" {
			continue
		}
		at := core.Now()
		var before int
		_ = m.k.Volatile.Read().QueryRow(`SELECT count(*) FROM log_find WHERE source=? AND kind=? AND last_at > ?`, o.Kind+":"+o.ID, k, core.FormatTime(now.Add(-24*time.Hour))).Scan(&before)
		_, err := m.k.Volatile.Exec(context.Background(), `INSERT INTO log_find VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET last_at=excluded.last_at`, o.Kind+":"+o.ID, k, name, at, at)
		if err != nil {
			m.k.Log.Warn("find was not stored", "err", err)
		}
		if before == 0 {
			m.k.Emit("secret.found-in-log", o, core.Data{"source": name, "kind": k})
		}
	}
}

func percent(share float64) string { return strconv.Itoa(int(math.Round(share * 100))) }
