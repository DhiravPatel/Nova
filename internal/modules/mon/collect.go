package mon

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

const (
	liveEvery  = 2 * time.Second // while somebody watches
	diskEvery  = time.Minute
	groupsIdle = time.Minute
	killsEvery = 4 * time.Second
	groupsBusy = 10 * time.Second // while somebody watches or something is wrong
)

// sums joins the looks of one stored interval.
type sums struct {
	n             []int
	sum, min, max []float64
	since         time.Duration
}

func (s *sums) add(x meter.Sample) {
	if s.n == nil {
		k := len(meter.Fixed)
		s.n, s.sum, s.min, s.max = make([]int, k), make([]float64, k), make([]float64, k), make([]float64, k)
		s.since = x.Clock - x.Span
	}
	for i, v := range x.Values {
		if math.IsNaN(v) {
			continue
		}
		if s.n[i] == 0 {
			s.min[i], s.max[i] = v, v
		}
		s.min[i], s.max[i] = min(s.min[i], v), max(s.max[i], v)
		s.sum[i] += v
		s.n[i]++
	}
}

func (s *sums) values() []history.Value {
	out := make([]history.Value, 0, len(s.n)+4)
	for i, n := range s.n {
		if n > 0 {
			out = append(out, history.Value{Name: meter.Fixed[i], Min: s.min[i], Avg: s.sum[i] / float64(n), Max: s.max[i]})
		}
	}
	return out
}

// FileSystemSeries is the name of the fill level of a place in the history, in
// percent.
func FileSystemSeries(mount string) string { return "fs:" + mount }

// run is the only goroutine that touches the source and adds to the store.
func (m *Module) run(ctx context.Context) {
	defer m.src.Close()
	defer m.nets.close()
	defer func() {
		if err := m.ledger.flush(context.WithoutCancel(ctx), m.k); err != nil {
			m.k.Log.Error("the use of the projects was not stored", "err", err)
		}
		if m.store != nil {
			if err := m.store.Close(); err != nil {
				m.k.Log.Error("the history was not closed properly", "err", err)
			}
		}
	}()
	var c collector
	for {
		m.step(ctx, &c)
		if !m.pause(ctx, m.interval()) {
			return
		}
	}
}

type collector struct {
	s                 sums
	disksAt, groupsAt time.Duration
	failed            int
}

func (m *Module) step(ctx context.Context, c *collector) {
	base := m.interval()
	x, err := m.src.Read()
	if err != nil {
		if c.failed++; c.failed == 1 {
			m.k.Log.Error("measuring failed", "err", err)
		}
		return
	}
	c.failed = 0
	// After a pause of the whole machine the counters say nothing about any
	// single moment.
	if x.Span > 4*max(base, liveEvery) {
		for i, n := range meter.Fixed {
			switch n {
			case meter.Load, meter.MemUsed, meter.MemCache, meter.SwapUsed:
			default:
				x.Values[i] = math.NaN()
			}
		}
	}
	fs := m.reading.FileSystems // only written by this goroutine
	if c.disksAt == 0 || x.Clock-c.disksAt >= diskEvery {
		if l, err := m.src.FileSystems(); err == nil {
			fs = l
		}
		c.disksAt = x.Clock
	}
	m.ledger.total(x, m.src.Machine().Cores)
	c.s.add(x)
	if x.Clock-c.s.since >= base-base/10 || x.Span == 0 {
		if m.store != nil && x.Span > 0 {
			v := c.s.values()
			for _, f := range fs[:min(len(fs), 16)] {
				p := f.Percent()
				v = append(v, history.Value{Name: FileSystemSeries(f.Mount), Min: p, Avg: p, Max: p})
			}
			if err := m.store.Add(m.src.Machine().Boot, x.Clock, x.At, v); err != nil {
				m.k.Log.Error("values were not stored", "err", err)
			}
		}
		c.s = sums{}
	}
	r := Reading{Sample: x, Machine: m.src.Machine(), FileSystems: fs, Interval: base}
	m.mu.Lock()
	m.reading = r
	m.recent = append(m.recent, x)
	for len(m.recent) > 0 && x.Clock-m.recent[0].Clock > time.Minute {
		m.recent = m.recent[1:]
	}
	every := groupsIdle
	if len(m.subs) > 0 || m.judge.state != OK {
		every = groupsBusy
	}
	m.mu.Unlock()
	if c.groupsAt == 0 || x.Clock-c.groupsAt >= every {
		m.lookAtGroups(ctx, x.Clock, x.At)
		c.groupsAt = x.Clock
	}
	if x.Kills > 0 {
		m.killed(int(x.Kills))
	}
	m.evaluate(ctx)
	for _, fn := range m.readers {
		fn(r)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// lookAtGroups brings the live list and the sums of all units up to date.
func (m *Module) lookAtGroups(ctx context.Context, clock time.Duration, at time.Time) {
	g, err := m.src.Groups()
	if err != nil {
		return
	}
	m.nets.fill(ctx, g, clock)
	m.mu.Lock()
	m.units.update(g, clock)
	m.mu.Unlock()
	cards, err := m.src.Cards()
	if err != nil {
		cards = nil
	}
	m.ledger.take(m.src.Machine().Boot, clock, at, g, cards, m.label)
	m.mu.Lock()
	m.cards.update(cards, clock)
	m.mu.Unlock()
	if at.Sub(m.ledger.flushed) >= flushEvery {
		m.ledger.flushed = at
		if err := m.ledger.flush(ctx, m.k); err != nil && ctx.Err() == nil {
			m.k.Log.Error("the use of the projects was not stored", "err", err)
		}
	}
}

// pause waits for the next look. A new watcher or a changed setting ends it.
func (m *Module) pause(ctx context.Context, base time.Duration) bool {
	m.mu.RLock()
	watched := len(m.subs) > 0
	m.mu.RUnlock()
	d := base
	if watched {
		if live := liveEvery; !m.lowMemory() {
			d = min(d, live)
		} else {
			d = min(d, 5*time.Second)
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	// An emergency stop is noticed within five seconds also by those who
	// measure rarely (MON-05).
	var often <-chan time.Time
	if d > killsEvery {
		x := time.NewTicker(killsEvery)
		defer x.Stop()
		often = x.C
	}
wait:
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-often:
		if !m.src.Killed() {
			goto wait
		}
	case <-m.wake:
		if m.store != nil {
			o := m.options()
			if err := m.store.Resize(o.Interval, o.Keep, o.MaxBytes); err != nil {
				m.k.Log.Error("the history could not be resized", "err", err)
			}
		}
		select { // not faster than once a second
		case <-ctx.Done():
			return false
		case <-time.After(min(d, time.Second)):
		}
	}
	return true
}

// follow tells the collector that somebody watches.
func (m *Module) follow() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	first := len(m.subs) == 1
	m.mu.Unlock()
	if first {
		m.poke()
	}
	return ch, func() { m.mu.Lock(); delete(m.subs, ch); m.mu.Unlock() }
}

// Use is what one service, container or session needs at the moment.
type Use struct {
	procs.Unit
	CPU    float64 `json:"cpu"` // percent of one core
	Memory uint64  `json:"memory"`
	Read   float64 `json:"read"`
	Write  float64 `json:"write"`
	// In and Out are bytes per second on the network; Net is false if nobody
	// counts them for this unit.
	In  float64 `json:"in"`
	Out float64 `json:"out"`
	Net bool    `json:"net"`
	// Project is filled in by the module that knows it.
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`

	limit, within uint64 // the limit of a container and what it uses of it
}

// usage compares two looks at the control groups. Guarded by Module.mu.
type usage struct {
	at    time.Duration
	last  map[string]meter.Group
	list  []Use
	kills []string // units in which a program was stopped last
}

func (u *usage) update(gs []meter.Group, clock time.Duration) {
	span := (clock - u.at).Seconds()
	last := make(map[string]meter.Group, len(gs))
	by := map[string]*Use{}
	kills := []string{}
	for _, g := range gs {
		last[g.Path] = g
		unit := procs.UnitOf(g.Path)
		e := by[unit.ID]
		if e == nil {
			e = &Use{Unit: unit}
			by[unit.ID] = e
		}
		e.Memory += g.Memory
		if g.Limit > 0 {
			e.limit, e.within = g.Limit, g.Memory
		}
		e.Net = e.Net || g.Net
		if o, ok := u.last[g.Path]; ok && span > 0 && g.CPU >= o.CPU {
			e.CPU += 100 * (g.CPU - o.CPU).Seconds() / span
			if g.Read >= o.Read && g.Write >= o.Write {
				e.Read += float64(g.Read-o.Read) / span
				e.Write += float64(g.Write-o.Write) / span
			}
			if g.Net && o.Net && g.In >= o.In && g.Out >= o.Out {
				e.In += float64(g.In-o.In) / span
				e.Out += float64(g.Out-o.Out) / span
			}
			if g.Kills > o.Kills {
				kills = append(kills, unit.ID)
			}
		}
	}
	list := make([]Use, 0, len(by))
	for _, e := range by {
		list = append(list, *e)
	}
	slices.SortFunc(list, func(a, b Use) int {
		if a.CPU != b.CPU {
			return map[bool]int{true: -1, false: 1}[a.CPU > b.CPU]
		}
		return map[bool]int{true: -1, false: 1}[a.Memory > b.Memory]
	})
	u.at, u.last, u.list, u.kills = clock, last, list, kills
}

// cardUse is the present traffic of each kind of card. Guarded by Module.mu.
type cardUse struct {
	at   time.Duration
	last map[string]meter.Card
	now  map[string][2]float64 // in and out in bytes per second, by kind
}

func (u *cardUse) update(l []meter.Card, clock time.Duration) {
	span := (clock - u.at).Seconds()
	last, now := map[string]meter.Card{}, map[string][2]float64{}
	for _, c := range l {
		last[c.Name] = c
		x := now[c.Kind]
		if o, ok := u.last[c.Name]; ok && span > 0 && c.In >= o.In && c.Out >= o.Out {
			x[0] += float64(c.In-o.In) / span
			x[1] += float64(c.Out-o.Out) / span
		}
		now[c.Kind] = x
	}
	u.at, u.last, u.now = clock, last, now
}

// Labeller gives units of the kernel the names that people know. Containers
// and projects provide one as "ctr.labels" and "prj.labels".
type Labeller interface {
	// Label is asked with a unit, for example {Kind: "container", ID:
	// "container:<64 digits>"}. ok is false if the module does not know it.
	Label(u procs.Unit) (name, project, projectName string, ok bool)
}

func (m *Module) label(u *Use) {
	for _, n := range []string{"ctr.labels", "svc.labels", "prj.labels", "dep.labels"} {
		if l, ok := core.Use[Labeller](m.k, n); ok {
			if name, id, title, ok := l.Label(u.Unit); ok {
				if name != "" {
					u.Name = name
				}
				if id != "" {
					u.Project, u.ProjectName = id, title
				}
			}
		}
	}
}

// Top lists the units with the largest use.
func (m *Module) Top(n int, less func(a, b Use) int) []Use {
	m.mu.RLock()
	l := append([]Use{}, m.units.list...)
	m.mu.RUnlock()
	slices.SortStableFunc(l, less)
	l = l[:min(n, len(l))]
	for i := range l {
		m.label(&l[i])
	}
	return l
}

func byMemory(a, b Use) int { return int(int64(b.Memory>>10) - int64(a.Memory>>10)) }
func byCPU(a, b Use) int    { return int(100 * (b.CPU - a.CPU)) }
func byDisk(a, b Use) int   { return int(b.Read + b.Write - a.Read - a.Write) }

// killed announces an emergency stop because of memory (MON-05).
func (m *Module) killed(n int) {
	if g, err := m.src.Groups(); err == nil {
		m.mu.Lock()
		m.units.update(g, m.src.Clock())
		m.mu.Unlock()
	}
	m.mu.RLock()
	ids := m.units.kills
	m.mu.RUnlock()
	o := core.Object{Kind: "server", Name: "server"}
	d := core.Data{"count": n}
	for _, u := range m.Top(100, byMemory) {
		if slices.Contains(ids, u.ID) {
			o = unitObject(u)
		}
	}
	if t := m.Top(1, byMemory); len(t) > 0 {
		d["largest"] = t[0].Name
	}
	// The name of the program stands only in the log of the kernel.
	m.k.Go(func(ctx context.Context) {
		if name, limit := m.victim(ctx); name != "" {
			d["victim"], d["limit"] = name, limit
		}
		m.k.Emit("memory.emergency-stop", o, d)
	})
}
