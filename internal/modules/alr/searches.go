package alr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
)

// Rules about entries in the logs (ALR-02, LOG-03). The Log Center counts; no
// line of a log comes here, and so none gets into a message.
const (
	onLog       = "log"
	mostOnLogs  = 20
	lookAtLogs  = 30 * time.Second
	entries     = "entries"
	mostEntries = 1e6
)

// searches is what these rules need from the Log Center.
type searches interface {
	MayWatch(c *core.Ctx, w logs.Wanted) (core.Object, error)
	Past(c *core.Ctx, w logs.Wanted, from time.Time) (logs.Times, error)
	Watch(w logs.Wanted, window time.Duration) (func(context.Context) (int64, bool), error)
}

func (m *Module) searches() (searches, bool) { return core.Use[searches](m.k, "log") }

// tooManySearches: each of these rules reads logs. The lock is held.
func (m *Module) tooManySearches(except string) bool {
	n := 0
	for id, r := range m.own {
		if id != except && r.Own.Condition == onLog {
			n++
		}
	}
	return n >= mostOnLogs
}

// watch is a search that runs for one rule.
type watch struct {
	id    string // what it looks for; another one begins anew
	look  func(context.Context) (int64, bool)
	n     int64
	known bool
}

func (o *Own) window() time.Duration { return time.Duration(o.ForSeconds) * time.Second }

func (o *Own) wanted() string {
	b, _ := json.Marshal(struct {
		W *logs.Wanted
		S int
	}{o.Search, o.ForSeconds})
	return string(b)
}

// checkSearch fills in where a rule about logs belongs.
func (m *Module) checkSearch(c *core.Ctx, o *Own) error {
	x, ok := m.searches()
	if !ok {
		return fault.Unavailable("The Log Center")
	}
	if o.Search == nil {
		return fault.Invalid("search", "Choose what to look for in the logs.")
	}
	if o.ForSeconds < 60 {
		return fault.Invalid("forSeconds", "Choose between 1 minute and 24 hours.")
	}
	if o.Threshold != math.Trunc(o.Threshold) || o.Threshold < 1 || o.Threshold > mostEntries {
		return fault.Invalid("threshold", "Enter a whole number from 1 to 1,000,000.")
	}
	at, err := x.MayWatch(c, *o.Search)
	if err != nil {
		// A log that is gone must not keep a rule from being changed or switched off.
		old := m.ownOf(o.ID)
		if old == nil || old.Condition != onLog || old.Search == nil || !reflect.DeepEqual(*old.Search, *o.Search) || !m.mayOwn(c, old) {
			return err
		}
		at = old.Object
	}
	o.Object, o.Need, o.Title, o.Unit, o.Value, o.Match, o.Margin, o.Missing = at, "logs.read", "Entries in the logs", entries, "", "", 0, "quiet"
	return nil
}

// lookLogs counts for every rule about logs. Only one goroutine calls it.
func (m *Module) lookLogs(ctx context.Context) {
	x, ok := m.searches()
	m.mu.Lock()
	var todo []*Own
	for id, r := range m.own {
		if o := r.Own; o.Condition == onLog && o.On {
			todo = append(todo, o)
		} else {
			delete(m.watches, id)
		}
	}
	for id := range m.watches {
		if m.own[id] == nil {
			delete(m.watches, id)
		}
	}
	m.mu.Unlock()
	for _, o := range todo {
		m.mu.Lock()
		w := m.watches[o.ID]
		m.mu.Unlock()
		if !ok {
			w = nil
		} else if id := o.wanted(); w == nil || w.id != id {
			look, err := x.Watch(*o.Search, o.window())
			if err != nil {
				m.k.Log.Warn("a rule about logs cannot be judged", "rule", o.ID, "err", err)
				continue
			}
			w = &watch{id: id, look: look}
		}
		if w == nil {
			continue
		}
		n, known := w.look(ctx)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		w.n, w.known = n, known
		m.watches[o.ID] = w
		m.mu.Unlock()
		m.poke()
	}
}

// onLogs judges one rule. The lock is held.
func (m *Module) onLogs(o *Own, unknown map[string]bool) (Condition, bool) {
	w := m.watches[o.ID]
	// What was found is enough, also if another source could not be read.
	if w != nil && w.id == o.wanted() && float64(w.n) >= o.Threshold {
		return Condition{Rule: o.ID, Object: o.Object, Value: float64(w.n), Detail: o.Explanation, need: o.Need}, true
	}
	if w == nil || !w.known || w.id != o.wanted() {
		unknown[o.ID] = true
	}
	return Condition{}, false
}

// pastLogs applies a rule to what stands in the logs of the last thirty days.
func (m *Module) pastLogs(c *core.Ctx, o *Own) (preview, error) {
	out := preview{Firings: []Firing{}, Curve: [][2]float64{}, Limit: &o.Threshold}
	x, ok := m.searches()
	if !ok {
		return out, fault.Unavailable("The Log Center")
	}
	now := m.now()
	t, err := x.Past(c, *o.Search, now.Add(-back))
	if err != nil {
		return out, err
	}
	out.Since = core.FormatTime(t.Since)
	const step = int64(time.Minute / time.Millisecond)
	first, last := t.Since.UnixMilli()/step*step, now.UnixMilli()/step*step
	width := max(1, int((o.window()+time.Minute-1)/time.Minute))
	n := int((last-first)/step) + 1
	if n < 1 {
		return out, nil
	}
	sums := make([]float64, n)
	sum := 0.0
	for i := range sums {
		sum += float64(t.Counts[first+int64(i)*step])
		if i >= width {
			sum -= float64(t.Counts[first+int64(i-width)*step])
		}
		sums[i] = sum
	}
	out.Now = &sums[n-1]
	out.Firings, out.TotalMs = bursts(sums, first, step, o.Threshold)
	out.Times = len(out.Firings)
	m.tooOften(o, &out, nil)
	if out.Notice != nil {
		l := slices.Sorted(slices.Values(sums))
		for _, q := range []float64{0.9, 0.95, 0.98, 0.99, 0.995, 0.999, 1} {
			v := nice(l[min(n-1, int(q*float64(n)))]+1, false)
			if f, _ := bursts(sums, first, step, v); v > o.Threshold && v <= mostEntries && len(f) <= 4 {
				out.Better = &v
				break
			}
		}
	}
	every := max(1, n/600)
	for i := 0; i < n; i += every {
		out.Curve = append(out.Curve, [2]float64{float64(first + int64(i)*step), slices.Max(sums[i:min(n, i+every)])})
	}
	out.Firings = out.Firings[max(0, len(out.Firings)-100):]
	return out, nil
}

// bursts are the times with enough entries. Within an hour they are one alert.
func bursts(sums []float64, first, step int64, limit float64) (out []Firing, total int64) {
	out = []Firing{}
	on, begin, end := false, int64(0), int64(0)
	for i, v := range sums {
		at := first + int64(i)*step
		if v < limit {
			if on {
				on, end = false, at
				total += at - begin
				out[len(out)-1].Until = core.FormatTime(time.UnixMilli(at))
			}
			continue
		}
		if !on {
			on, begin = true, at
			if len(out) == 0 || at-end > returns.Milliseconds() {
				out = append(out, Firing{From: core.FormatTime(time.UnixMilli(at))})
			}
		}
		f := &out[len(out)-1]
		f.Worst, f.Until = max(f.Worst, v), core.FormatTime(time.UnixMilli(at))
	}
	if on {
		total += first + int64(len(sums)-1)*step - begin
	}
	return out, total
}

func (o *Own) logTitle(v float64) string {
	what := "entries fit"
	if v == 1 {
		what = "entry fits"
	}
	return fmt.Sprintf("%s: %.0f %s the search within %s.", o.Name, v, what, span(o.window()))
}

func span(d time.Duration) string {
	n, unit := int(d.Minutes()+0.5), "minute"
	if n >= 60 && n%60 == 0 {
		n, unit = n/60, "hour"
	}
	if n == 1 {
		return "one " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
