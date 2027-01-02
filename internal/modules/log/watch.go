package logs

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
)

// Wanted is a search that a rule repeats (LOG-03, ALR-02). Only numbers leave
// this file, never a line.
type Wanted struct {
	Sources []string `json:"sources"`
	Text    string   `json:"text,omitempty"`
	Levels  []string `json:"levels,omitempty"`
}

// Times counts what was found, by the beginning of each step.
type Times struct {
	Counts map[int64]int64 // milliseconds
	Since  time.Time       // how far back everything was searched
}

const (
	pastStep    = time.Minute
	pastSeconds = 20
	pastKept    = 2 * time.Minute
	lookSeconds = 20
)

func (w *Wanted) query() (q scan.Query, err error) {
	if q, err = parse(w.Text); err != nil {
		return q, err
	}
	if err = (&Ask{Lines: 1, Levels: w.Levels}).check(); err != nil {
		return q, err
	}
	q.Levels = slices.Sorted(slices.Values(w.Levels))
	if strings.TrimSpace(w.Text) == "" && (len(q.Levels) == 0 || slices.Contains(q.Levels, "none")) {
		return q, fault.Invalid("text", "Say what to look for. Every entry would count otherwise.")
	}
	return q, nil
}

// MayWatch checks a search for a rule and says where it belongs: to a project
// if all sources are of the same one, and to the server otherwise. Each source
// has to be readable for the person, because the numbers of a search tell
// something about what stands in it.
func (m *Module) MayWatch(c *core.Ctx, w Wanted) (at core.Object, err error) {
	if _, err := w.query(); err != nil {
		return at, err
	}
	if len(w.Sources) > 20 {
		return at, fault.Invalid("sources", "Choose at most 20 sources for a rule.")
	}
	src, missing, err := m.find(c, w.Sources, false)
	if err != nil {
		return at, err
	}
	if len(missing) > 0 {
		return at, fault.Invalid("sources", "One of these logs does not exist, or you may not read it.")
	}
	for _, x := range src {
		if x.Kind == logapi.Path {
			return at, fault.Invalid("sources", "Nobody is signed in when the rule looks. Add this file to the logs first.")
		}
	}
	project := src[0].Project
	for _, x := range src {
		if x.Project != project {
			project = ""
		}
	}
	for _, k := range w.Sources {
		id, ok := strings.CutPrefix(k, "project:")
		if !ok {
			continue
		}
		l, err := m.all(c, id)
		if err != nil {
			return at, err
		}
		if slices.ContainsFunc(l, func(x *from) bool { return !x.may(c, false) }) {
			return at, fault.Invalid("sources", "You may not read every log of this project. Choose single ones.")
		}
	}
	if project == "" {
		return core.Object{Kind: "server", ID: "server"}, nil
	}
	return core.Object{Kind: "project", ID: project, Name: cmp.Or(m.projectName(project), project), Project: project}, nil
}

// behind are the sources of a rule as they are now. One that is away writes
// nothing.
func (m *Module) behind(ctx context.Context, keys []string) (out []*from, err error) {
	seen := map[string]bool{}
	add := func(x *from) {
		if !seen[x.Key] && len(out) < mostAtOnce {
			seen[x.Key] = true
			out = append(out, x)
		}
	}
	for _, k := range keys {
		if project, ok := strings.CutPrefix(k, "project:"); ok {
			l, err := m.all(ctx, project)
			if err != nil {
				return nil, err
			}
			for _, x := range l {
				add(x)
			}
			continue
		}
		x, err := m.known(ctx, k)
		if err != nil {
			if fault.From(err).Code == "NOT-FOUND" {
				continue
			}
			return nil, err
		}
		if x.Kind != logapi.Path {
			add(x)
		}
	}
	return out, nil
}

// counted runs one search and adds up its parts. got is called for one part at
// a time.
func (m *Module) counted(c *core.Ctx, src []*from, q scan.Query, after func(int) string, seconds int, got func(int, scan.Part)) {
	var mu sync.Mutex
	m.each(c, src, q, after, func(i int, p scan.Part) {
		mu.Lock()
		defer mu.Unlock()
		got(i, p)
	}, seconds)
}

type pastTimes struct {
	Times
	at time.Time
}

// Past counts what a search would have found, minute by minute. It ends after
// twenty seconds and says how far it came.
func (m *Module) Past(c *core.Ctx, w Wanted, from time.Time) (Times, error) {
	out := Times{Counts: map[int64]int64{}, Since: from}
	q, err := w.query()
	if err != nil {
		return out, err
	}
	raw, _ := json.Marshal(w)
	key := c.Person.ID + "\x00" + string(raw)
	m.hmu.Lock()
	for k, x := range m.pasts {
		if time.Since(x.at) > pastKept {
			delete(m.pasts, k)
		}
	}
	old, ok := m.pasts[key]
	m.hmu.Unlock()
	if ok {
		return old.Times, nil
	}
	src, err := m.behind(c, w.Sources)
	if err != nil {
		return out, err
	}
	select { // as many at once as other searches
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-c.Done():
		return out, c.Err()
	}
	q.From, q.Step = from.UnixNano(), int64(pastStep)
	backs := make([]int64, len(src))
	failed := 0
	var why *fault.Fault
	m.counted(c, src, q, func(int) string { return "" }, pastSeconds, func(i int, p scan.Part) {
		for _, n := range p.Counts {
			out.Counts[n.At/1e6] += n.Errors + n.Warns + n.Others
		}
		if p.Back > 0 {
			backs[i] = p.Back
		}
		if !p.Done {
			return
		}
		if p.Fault != nil {
			failed++
			why = p.Fault
		}
		if p.Short != "" {
			back := time.Now()
			if backs[i] > 0 {
				back = time.Unix(0, backs[i])
			}
			if back.After(out.Since) {
				out.Since = back
			}
		}
	})
	if err := c.Err(); err != nil {
		return out, err
	}
	if len(src) > 0 && failed == len(src) {
		return out, why
	}
	m.hmu.Lock()
	m.pasts[key] = pastTimes{out, time.Now()}
	m.hmu.Unlock()
	return out, nil
}

// watcher goes on with a search where it ended the last time.
type watcher struct {
	m      *Module
	q      scan.Query
	keys   []string
	window time.Duration
	step   int64
	places map[string]*reached
}

// reached is how far one source was read, and what was found in the window.
type reached struct {
	mark   string
	failed int
	counts map[int64]int64
}

// lost is how often a place may fail before it is given up: the journal may
// have thrown it away.
const lost = 3

// Watch prepares a search that is repeated. Each call of the function reads
// what was written since the one before and returns how many entries of the
// last window fit. ok is false if that is not known. It must not be called
// twice at once.
func (m *Module) Watch(w Wanted, window time.Duration) (func(context.Context) (n int64, ok bool), error) {
	q, err := w.query()
	if err != nil {
		return nil, err
	}
	// In groups it is read forward, so that the next run can go on behind it.
	q.Group, q.Bytes, q.Step = true, perRun, max(int64(time.Second), int64(window)/300)
	x := &watcher{m: m, q: q, keys: slices.Clone(w.Sources), window: window, step: q.Step, places: map[string]*reached{}}
	return x.look, nil
}

func (w *watcher) look(ctx context.Context) (n int64, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, (lookSeconds+10)*time.Second)
	defer cancel()
	c := w.m.k.System(ctx, "logs.watch", "LOG-03")
	src, err := w.m.behind(c, w.keys)
	if err != nil {
		return 0, false
	}
	now := time.Now()
	from := now.Add(-w.window).UnixNano()
	q := w.q
	q.From = from
	ok = true
	at := make([]*reached, len(src))
	fresh := make([]map[int64]int64, len(src))
	for i, x := range src {
		r := w.places[x.Key]
		if r == nil || r.failed >= lost {
			r = &reached{counts: map[int64]int64{}}
			w.places[x.Key] = r
		}
		at[i], fresh[i] = r, map[int64]int64{}
	}
	marks := make([]string, len(src))
	for i, r := range at {
		marks[i] = r.mark
	}
	w.m.counted(c, src, q, func(i int) string { return marks[i] }, lookSeconds, func(i int, p scan.Part) {
		left := p.Found
		for _, x := range p.Counts {
			k := x.Errors + x.Warns + x.Others
			fresh[i][x.At] += k
			left -= k
		}
		// Entries without a time are new if the place before is known.
		if left > 0 && marks[i] != "" {
			t := now.UnixNano()
			fresh[i][t-t%w.step] += left
		}
		if !p.Done {
			return
		}
		// What would be read once more the next time is not counted now.
		if p.Mark != "" && (p.Fault == nil || p.Mark != marks[i]) {
			at[i].mark, at[i].failed = p.Mark, 0
			for t, k := range fresh[i] {
				at[i].counts[t] += k
			}
		}
		if p.Fault == nil {
			return
		}
		at[i].failed++
		// An output that has ended writes nothing, and its account may be away.
		if p.Fault.Code != "NOT-FOUND" && (src[i].Running || src[i].origin == nil) {
			ok = false
		}
	})
	for _, r := range w.places { // also of a source that is away now
		for t, k := range r.counts {
			if t+w.step <= from {
				delete(r.counts, t)
			} else {
				n += k
			}
		}
	}
	return n, ok && ctx.Err() == nil
}
