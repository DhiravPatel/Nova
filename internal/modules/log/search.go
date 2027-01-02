package logs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

// SearchIn searches the past of sources (LOG-03).
type SearchIn struct {
	Sources []string `json:"sources"`
	Text    string   `json:"text,omitempty"`
	Levels  []string `json:"levels,omitempty"`
	// Last is a period in seconds that ends now. From and To are times; without
	// any of them, everything is searched.
	Last    int      `json:"last,omitempty"`
	From    string   `json:"from,omitempty"`
	To      string   `json:"to,omitempty"`
	Columns []string `json:"columns,omitempty"`
}

// State is how far the search of one source is.
type State struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Found  int64  `json:"found"`
	Looked int64  `json:"looked"` // entries
	Read   int64  `json:"read"`   // bytes
	All    int64  `json:"all,omitempty"`
	// Back is how far back this source has been searched, while it goes on and
	// when it ended early.
	Back    string       `json:"back,omitempty"`
	Local   bool         `json:"local,omitempty"`
	Skipped []string     `json:"skipped,omitempty"` // files that could not be read
	Done    bool         `json:"done"`
	Short   string       `json:"short,omitempty"` // bytes or time: it ended before everything was searched
	Fault   *fault.Fault `json:"fault,omitempty"`

	back int64
}

// Bar is one column of the distribution.
type Bar struct {
	At       string `json:"at"`
	Errors   int64  `json:"errors"`
	Warnings int64  `json:"warnings"`
	Others   int64  `json:"others"`
}

// Found is the whole present state; each message replaces the one before.
type Found struct {
	Hits    []Entry  `json:"hits"` // the newest first; Source is an index in Sources
	More    bool     `json:"more"` // there are more hits than are shown
	Found   int64    `json:"found"`
	Bars    []Bar    `json:"bars"`
	StepMs  int64    `json:"stepMs"`
	From    string   `json:"from,omitempty"`
	To      string   `json:"to"`
	Sources []State  `json:"sources"`
	Unread  []Unread `json:"unread"`
	Done    bool     `json:"done"`
	Waiting bool     `json:"waiting,omitempty"` // other searches run first
	// LeftMs is a guess. Notice is LOG-03-E1, if it will take long.
	LeftMs int64        `json:"leftMs,omitempty"`
	Notice *fault.Fault `json:"notice,omitempty"`
}

const (
	hitsShown   = 200
	barsWanted  = 60
	searchLimit = 600 // seconds
	atOnce      = 2
	shareFor    = 20 * time.Second
	longWait    = 20 * time.Second
)

// hunt is one search that runs. Equal searches share it.
type hunt struct {
	m       *Module
	q       scan.Query
	src     []*from
	columns []string
	from    time.Time
	to      time.Time
	step    time.Duration
	asked   time.Time // never changes
	begun   time.Time // when it ran, after others; held by mu
	cancel  context.CancelFunc

	mu      sync.Mutex
	states  []State
	hits    []Entry
	more    bool
	bars    map[int64]*scan.Count
	done    bool
	running bool
	rev     int
	users   int
}

// step is a round width that gives at most 120 bars.
func stepOf(d time.Duration) time.Duration {
	for _, s := range []time.Duration{time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
		if d <= 2*barsWanted*s {
			return s
		}
	}
	return 30 * 24 * time.Hour
}

func (in *SearchIn) period(now time.Time) (a, b time.Time, err error) {
	b = now
	bad := fault.Invalid("period", "Choose a period.")
	if in.Last < 0 || time.Duration(in.Last)*time.Second > longestBack {
		return a, b, bad
	}
	if in.Last > 0 {
		return now.Add(-time.Duration(in.Last) * time.Second), now, nil
	}
	read := func(s string, t *time.Time) error {
		if s == "" {
			return nil
		}
		x, err := time.Parse(time.RFC3339Nano, s)
		if err != nil || x.Year() < 1971 || x.Year() > 2200 {
			return bad
		}
		*t = x
		return nil
	}
	if err := errors.Join(read(in.From, &a), read(in.To, &b)); err != nil {
		return a, b, bad
	}
	if !a.IsZero() && !a.Before(b) {
		return a, b, fault.Invalid("period", "The period ends before it begins.")
	}
	return a, b, nil
}

func (m *Module) search(c *core.Ctx, in SearchIn, s *rpc.Stream) error {
	q, err := parse(in.Text)
	if err != nil {
		return err
	}
	if err := checkColumns(in.Columns); err != nil {
		return err
	}
	if err := (&Ask{Lines: 1, Levels: in.Levels}).check(); err != nil {
		return err
	}
	q.Levels = slices.Sorted(slices.Values(in.Levels))
	a, b, err := in.period(time.Now())
	if err != nil {
		return err
	}
	// The rights are asked for this person, and for as long as they look.
	src, missing, err := m.find(c, in.Sources, true)
	if err != nil {
		return err
	}
	if len(src) == 0 {
		return unreadable(len(missing), len(missing)).With("unread", missing)
	}
	names := make([]string, len(src))
	for i, x := range src {
		names[i] = x.Name
	}
	if err := m.opened(c, names); err != nil {
		return err
	}
	h, leave := m.join(c, in, q, a, b, src)
	defer leave()
	unread := append([]Unread{}, notFound(missing, len(src)+len(missing))...)
	wait, seen := 100*time.Millisecond, -1
	for {
		out, rev := h.state()
		if rev != seen || out.LeftMs > 0 {
			out.Unread, seen = unread, rev
			if err := s.Send(out); err != nil {
				return err
			}
		}
		if out.Done {
			return nil
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-time.After(wait):
			wait = min(2*wait, time.Second)
		}
	}
}

// join finds an equal search or begins one. Files of a person are read by
// their own account, so such a search is shared only with themselves.
func (m *Module) join(c *core.Ctx, in SearchIn, q scan.Query, a, b time.Time, src []*from) (h *hunt, leave func()) {
	id := struct {
		Q         scan.Query
		Last      int
		From, To  string
		Columns   []string
		Keys      []string
		Meta      []Meta
		Whose     string
		Redaction string
	}{Q: q, Last: in.Last, From: in.From, To: in.To, Columns: in.Columns, Redaction: fmt.Sprintf("%p", m.hide.Load())}
	for _, x := range src {
		id.Keys, id.Meta = append(id.Keys, x.Key), append(id.Meta, x.Meta)
		if x.worker {
			id.Whose = c.Person.ID
		}
	}
	raw, _ := json.Marshal(id)
	key := string(raw)
	m.hmu.Lock()
	defer m.hmu.Unlock()
	h = m.hunts[key]
	if h == nil || time.Since(h.asked) > shareFor {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context), 2*searchLimit*time.Second)
		now := time.Now()
		h = &hunt{m: m, q: q, src: src, columns: in.Columns, from: a, to: b, asked: now, begun: now, cancel: cancel, bars: map[int64]*scan.Count{}}
		h.q.Hits, h.q.To = hitsShown, b.UnixNano()
		if !a.IsZero() {
			h.q.From = a.UnixNano()
			h.step = stepOf(b.Sub(a))
		} else {
			h.step = 24 * time.Hour
		}
		h.q.Step = int64(h.step)
		for _, x := range src {
			h.states = append(h.states, State{Key: x.Key, Name: x.Name})
		}
		m.hunts[key] = h
		run := c.With(ctx)
		m.k.Go(func(stop context.Context) {
			defer context.AfterFunc(stop, cancel)()
			defer cancel()
			h.run(run)
			// It stays for a moment for people who ask the same.
			time.AfterFunc(shareFor, func() {
				m.hmu.Lock()
				defer m.hmu.Unlock()
				if m.hunts[key] == h {
					delete(m.hunts, key)
				}
			})
		})
	}
	h.mu.Lock()
	h.users++
	h.mu.Unlock()
	return h, func() {
		m.hmu.Lock()
		defer m.hmu.Unlock()
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.users--; h.users == 0 && !h.done {
			h.cancel() // nobody looks any more
			if m.hunts[key] == h {
				delete(m.hunts, key)
			}
		}
	}
}

func (h *hunt) state() (Found, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := Found{Hits: slices.Clone(h.hits), More: h.more, StepMs: h.step.Milliseconds(), To: core.FormatTime(h.to), Done: h.done, Waiting: !h.running && !h.done, Bars: []Bar{}, Sources: slices.Clone(h.states)}
	if out.Hits == nil {
		out.Hits = []Entry{}
	}
	if !h.from.IsZero() {
		out.From = core.FormatTime(h.from)
	}
	var read, all int64
	known := true
	for i := range out.Sources {
		s := &out.Sources[i]
		out.Found += s.Found
		if s.back > 0 && (!s.Done || s.Short != "" || s.Fault != nil) {
			s.Back = core.FormatTime(time.Unix(0, s.back))
		}
		if !s.Done {
			read, all = read+s.Read, all+s.All
			known = known && s.All > 0
		}
	}
	for _, b := range h.bars {
		out.Bars = append(out.Bars, Bar{At: core.FormatTime(time.Unix(0, b.At)), Errors: b.Errors, Warnings: b.Warns, Others: b.Others})
	}
	slices.SortFunc(out.Bars, func(a, b Bar) int { return strings.Compare(a.At, b.At) })
	if spent := time.Since(h.begun); h.running && !h.done && spent > time.Second && known && read > 0 && all > read {
		left := time.Duration(float64(spent) * float64(all-read) / float64(read))
		out.LeftMs = left.Milliseconds()
		if left > longWait {
			out.Notice = h.long(spent + left)
		}
	}
	return out, h.rev
}

// long is LOG-03-E1.
func (h *hunt) long(d time.Duration) *fault.Fault {
	what := "everything"
	if !h.from.IsZero() {
		switch p := h.to.Sub(h.from); {
		case p > 36*time.Hour:
			what = fmt.Sprintf("%d days", int(p.Hours()/24+0.5))
		case p > 90*time.Minute:
			what = fmt.Sprintf("%d hours", int(p.Hours()+0.5))
		default:
			what = fmt.Sprintf("%d minutes", int(p.Minutes()+0.5))
		}
	}
	took := fmt.Sprintf("%d seconds", int(d.Seconds()+0.5))
	if d > 90*time.Second {
		took = fmt.Sprintf("%d minutes", int(d.Minutes()+0.5))
	}
	f := fault.Spec("LOG-03-E1")
	f.Message = "Searching " + what + " will take about " + took + "."
	return f
}

func (h *hunt) run(c *core.Ctx) {
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i := range h.states {
			h.states[i].Done = true
		}
		h.done = true
		h.rev++
	}()
	select { // others go first
	case h.m.slots <- struct{}{}:
		defer func() { <-h.m.slots }()
	case <-c.Done():
		return
	}
	h.mu.Lock()
	h.running = true
	h.rev++
	h.begun = time.Now()
	h.mu.Unlock()
	h.m.each(c, h.src, h.q, h.after, h.part, searchLimit)
}

func (h *hunt) after(int) string { return "" }

// each searches sources: what the helper reads in one request, and the others
// one after the other for each part of NOVA.
func (m *Module) each(c *core.Ctx, src []*from, q scan.Query, after func(int) string, got func(i int, p scan.Part), seconds int) {
	var helper []int
	groups := map[string][]int{}
	for i, x := range src {
		switch {
		case x.origin == nil && !x.worker:
			helper = append(helper, i)
		case x.Kind == "container":
			groups["broker"] = append(groups["broker"], i)
		default: // each worker by itself, so that a slow one holds nobody up
			groups[x.Kind+x.Project] = append(groups[x.Kind+x.Project], i)
		}
	}
	var wg sync.WaitGroup
	failed := func(i int, err error) {
		f := fault.From(err)
		got(i, scan.Part{Done: true, Fault: f})
	}
	if len(helper) > 0 {
		wg.Go(func() {
			in := logapi.SearchIn{Query: q, Hide: m.hides(), Seconds: seconds}
			for _, i := range helper {
				t := src[i].target
				t.After, t.Age = after(i), src[i].Age
				in.Targets = append(in.Targets, t)
			}
			call, err := core.Open(c, c.Helper(), logapi.OpSearch, in)
			over := map[int]bool{}
			if err == nil {
				err = parts(call, func(p scan.Part) {
					if p.Source >= 0 && p.Source < len(helper) {
						i := helper[p.Source]
						over[i] = over[i] || p.Done
						got(i, p)
					}
				})
			}
			for _, i := range helper {
				if !over[i] {
					failed(i, cmp.Or(err, error(fault.Unavailable("The part that reads logs"))))
				}
			}
		})
	}
	limit := make(chan struct{}, 4)
	for _, l := range groups {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			for _, i := range l {
				x, ask := src[i], SearchAsk{Query: q, Hide: m.hides(), After: after(i), Seconds: seconds, Format: src[i].Format, Own: src[i].Own}
				var call *rpc.Call
				var err error
				if x.origin != nil {
					call, err = x.origin.LogSearch(c, x.id, ask)
				} else {
					call, err = core.Open(c, x.part(c), logapi.OpSearch, ask.Target(x.target))
				}
				over := false
				if err == nil {
					err = parts(call, func(p scan.Part) {
						over = over || p.Done
						got(i, m.again(x, p))
					})
				}
				if !over {
					failed(i, cmp.Or(err, error(fault.Unavailable("The part that reads logs"))))
				}
			}
		})
	}
	wg.Wait()
}

func parts(call *rpc.Call, got func(scan.Part)) error {
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var p scan.Part
		if err := json.Unmarshal(f.Message, &p); err != nil {
			return err
		}
		got(p)
	}
}

// again hides the secrets of the server in what a worker has found: it does
// not know them. If that changes a hit, numbers would tell whether a guess was
// right, so only what is shown is counted.
func (m *Module) again(x *from, p scan.Part) scan.Part {
	if !x.worker && x.Kind == "container" {
		return p // the broker has hidden them before it searched
	}
	h := m.hide.Load()
	changed := false
	clean := func(s string) string {
		t := h.Text(s)
		changed = changed || t != s
		return t
	}

	p.Hits = slices.DeleteFunc(p.Hits, func(r logline.Raw) bool {
		t := clean(r.Text)
		return t != r.Text
	})
	if changed {
		p.Found, p.Counts = int64(len(p.Hits)), nil
	}
	for i := range p.Groups {
		g := &p.Groups[i]
		g.Title = clean(g.Title)
		for j := range g.Samples {
			g.Samples[j].Text = clean(g.Samples[j].Text)
		}
	}
	return p
}

func (h *hunt) part(i int, p scan.Part) {
	x := h.src[i]
	r := &refiner{m: h.m, src: &Source{Object: x.at, Name: x.Name, Key: x.Key, Read: x.reader, Columns: h.columns}, n: i}
	r.reset()
	var fresh []Entry
	for _, l := range p.Hits {
		e := r.refine(l)
		e.sort = l.At
		r.line = map[bool]*redact.Stream{} // hits are no neighbours
		fresh = append(fresh, e)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &h.states[i]
	s.Found += p.Found
	s.Looked += p.Looked
	s.Read += p.Read
	s.All += p.All
	if p.Back > 0 {
		s.back = p.Back
	}
	s.Local = s.Local || p.Local
	for _, n := range p.Skipped {
		if len(s.Skipped) < 20 {
			s.Skipped = append(s.Skipped, n)
		}
	}
	if p.Done {
		s.Done, s.Short, s.Fault = true, p.Short, p.Fault
	}
	for _, c := range p.Counts {
		b := h.bars[c.At]
		if b == nil {
			b = &scan.Count{At: c.At}
			h.bars[c.At] = b
		}
		b.Errors += c.Errors
		b.Warns += c.Warns
		b.Others += c.Others
	}
	if h.hits = append(h.hits, fresh...); len(fresh) > 0 {
		slices.SortStableFunc(h.hits, func(a, b Entry) int { return cmp.Compare(b.sort, a.sort) })
		if len(h.hits) > hitsShown {
			h.hits, h.more = slices.Clone(h.hits[:hitsShown]), true
		}
	}
	h.rev++
}
