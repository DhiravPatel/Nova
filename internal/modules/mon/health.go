package mon

import (
	"context"
	"math"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/rpc"
)

// States of the server.
const (
	OK       = "ok"
	Starting = "starting" // the first five minutes
	Warning  = "warning"
	Critical = "critical"
	Silent   = "silent"  // no new values
	Waiting  = "waiting" // not a single value yet
)

const (
	settle  = 5 * time.Minute
	silence = 40 * time.Second
)

func rank(s string) int {
	switch s {
	case Warning:
		return 1
	case Critical:
		return 2
	}
	return 0
}

// verdict is one judgement with its cause.
type verdict struct {
	state, reason string
	value         float64
	object        core.Object
}

// judge keeps the sentence calm: worse only if it lasts, better only if it
// stays.
type judge struct {
	state, reason string
	value         float64
	object        core.Object
	cause         *Use
	since         time.Time
	next          verdict
	nextAt        time.Duration
	started       bool
}

// average of the last minute; NaN if nothing was measured.
func (m *Module) average(name string) float64 {
	sum, n := 0.0, 0
	for _, s := range m.recent {
		if v := s.Get(name); !math.IsNaN(v) {
			sum += v
			n++
		}
	}
	if n == 0 {
		return math.NaN()
	}
	return sum / float64(n)
}

// look compares pressure first: it describes what people feel. A high use
// without anybody waiting is a machine that is well used.
func (m *Module) look(ctx context.Context) verdict {
	m.mu.RLock()
	r := m.reading
	mem, memF := m.average(meter.PressMem), m.average(meter.PressMemF)
	io, ioF := m.average(meter.PressIO), m.average(meter.PressIOF)
	cpu, cpuP, steal := m.average(meter.CPU), m.average(meter.PressCPU), m.average(meter.CPUSteal)
	find := m.findings
	m.mu.RUnlock()

	best := verdict{state: OK}
	take := func(v verdict) {
		if rank(v.state) > rank(best.state) {
			best = v
		}
	}
	server := core.Object{Kind: "server"}
	for _, f := range r.FileSystems {
		if f.ReadOnly {
			continue
		}
		o := core.Object{Kind: "disk", ID: f.Mount, Name: f.Mount}
		switch p := f.Percent(); {
		case p >= 95:
			take(verdict{state: Critical, reason: "disk-full", value: p, object: o})
		case f.FilesPercent() >= 90:
			take(verdict{state: Warning, reason: "disk-files", value: f.FilesPercent(), object: o})
		case p >= 80:
			take(verdict{state: Warning, reason: "disk-filling", value: p, object: o})
		}
	}
	for _, fn := range find {
		for _, f := range fn(ctx) {
			take(verdict{state: f.State, reason: f.Reason, object: f.Object})
		}
	}
	// In the first minutes everything is busy.
	if r.Sample.Clock >= settle {
		switch {
		case memF >= 10:
			take(verdict{state: Critical, reason: "memory", value: mem, object: server})
		case mem >= 10:
			take(verdict{state: Warning, reason: "memory", value: mem, object: server})
		}
		if io >= 40 && ioF >= 15 && m.unusual(meter.PressIO, io) {
			take(verdict{state: Warning, reason: "disk-slow", value: io, object: server})
		}
		if cpu >= 90 && cpuP >= 40 && m.unusual(meter.CPU, cpu) {
			take(verdict{state: Warning, reason: "processor", value: cpu, object: server})
		}
		if steal >= 20 {
			take(verdict{state: Warning, reason: "stolen", value: steal, object: server})
		}
	}
	return best
}

func (m *Module) evaluate(ctx context.Context) {
	v := m.look(ctx)
	m.mu.Lock()
	j := &m.judge
	clock := m.reading.Sample.Clock
	if !j.started {
		j.started, j.state, j.since = true, OK, m.now()
	}
	if v.state == j.state && v.reason == j.reason && v.object.ID == j.object.ID {
		j.value, j.next, j.nextAt = v.value, verdict{}, 0
		m.mu.Unlock()
		return
	}
	if j.next.state != v.state || j.next.reason != v.reason || j.next.object.ID != v.object.ID {
		j.next, j.nextAt = v, clock
	}
	wait := 10 * time.Second
	if rank(v.state) < rank(j.state) {
		wait = time.Minute
	}
	if clock-j.nextAt < wait {
		m.mu.Unlock()
		return
	}
	before := j.state
	j.state, j.reason, j.value, j.object, j.since, j.cause = v.state, v.reason, v.value, v.object, m.now(), nil
	j.next, j.nextAt = verdict{}, 0
	m.mu.Unlock()

	d := core.Data{"before": before, "state": v.state, "reason": v.reason}
	if c := m.Cause(v.reason); c != nil {
		m.mu.Lock()
		j.cause = c
		m.mu.Unlock()
		d["cause"] = c.Name
		d["causeKind"] = c.Kind
	} else if v.object.Name != "" {
		d["cause"] = v.object.Name
		d["causeKind"] = v.object.Kind
	}
	m.k.Emit("health.changed", core.Object{Kind: "server", Name: "server"}, d)
}

// Cause names what uses most of the scarce thing.
func (m *Module) Cause(reason string) *Use {
	by := byCPU
	switch reason {
	case "memory":
		by = byMemory
	case "disk-slow":
		by = byDisk
	case "processor":
	default:
		return nil
	}
	if t := m.Top(1, by); len(t) == 1 {
		return &t[0]
	}
	return nil
}

type usualValue struct {
	hour int64
	max  float64
	ok   bool
}

// Usual is the highest average of this hour of the week during the last four
// weeks. ok is false before a whole week was measured.
func (m *Module) Usual(name string) (float64, bool) {
	if m.store == nil {
		return 0, false
	}
	now := m.now()
	hour := now.Unix() / 3600
	m.mu.RLock()
	u, have := m.usual[name]
	m.mu.RUnlock()
	if have && u.hour == hour {
		return u.max, u.ok
	}
	u = usualValue{hour: hour}
	if b := m.store.Began(); !b.IsZero() && now.Sub(b) >= 7*24*time.Hour {
		for w := range 4 {
			at := time.Unix(hour*3600, 0).Add(-time.Duration(w+1) * 7 * 24 * time.Hour)
			s, err := m.store.Query([]string{name}, at, at.Add(time.Hour), 1)
			if err != nil {
				break
			}
			for _, p := range s.Points[name] {
				u.max, u.ok = max(u.max, p.Avg), true
			}
		}
	}
	m.mu.Lock()
	m.usual[name] = u
	m.mu.Unlock()
	return u.max, u.ok
}

func (m *Module) unusual(name string, v float64) bool {
	u, ok := m.Usual(name)
	return !ok || v > u*1.15+5
}

// Value is a number or nothing at all.
type Value float64

func (v Value) MarshalJSON() ([]byte, error) {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	if math.Abs(f) < 1000 {
		f = math.Round(f*100) / 100
	} else {
		f = math.Round(f)
	}
	return []byte(formatFloat(f)), nil
}

// Maybe is a number that is left out if nobody knows it.
type Maybe float64

var unknownValue = Maybe(math.NaN())

func (v Maybe) IsZero() bool                 { return math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) }
func (v Maybe) MarshalJSON() ([]byte, error) { return Value(v).MarshalJSON() }

// Health is the answer to "how is the server?".
type Health struct {
	State    string             `json:"state"`
	Reason   string             `json:"reason"`
	Value    Value              `json:"value"`
	Object   core.Object        `json:"object"`
	Cause    *Use               `json:"cause,omitempty"`
	Since    string             `json:"since"`
	At       string             `json:"at"` // of the last measurement
	Values   map[string]Value   `json:"values"`
	Usual    map[string]Value   `json:"usual"`
	Learning int                `json:"learning"` // days until the usual values are known, 0 when they are
	Machine  meter.Machine      `json:"machine"`
	Uptime   int64              `json:"uptimeMs"`
	Disks    []meter.FileSystem `json:"disks"`
	Top      []Use              `json:"top"`
	Interval int64              `json:"intervalMs"`
	Problem  *fault.Fault       `json:"problem,omitempty"`
}

// values leaves out what was not measured: rates need two looks, and some
// kernels have no pressure values.
func values(s meter.Sample) map[string]Value {
	out := make(map[string]Value, len(s.Values))
	for i, v := range s.Values {
		if !Maybe(v).IsZero() {
			out[meter.Fixed[i]] = Value(v)
		}
	}
	return out
}

func (m *Module) unsupported() error {
	if m.src == nil {
		return m.why
	}
	return nil
}

func (m *Module) health() Health {
	m.mu.RLock()
	r, j := m.reading, m.judge
	m.mu.RUnlock()
	h := Health{State: j.state, Reason: j.reason, Value: Value(j.value), Object: j.object, Cause: j.cause, Machine: r.Machine, Values: values(r.Sample),
		Usual: map[string]Value{}, Disks: r.FileSystems, Interval: r.Interval.Milliseconds(), Uptime: r.Sample.Clock.Milliseconds()}
	if h.Disks == nil {
		h.Disks = []meter.FileSystem{}
	}
	if !j.since.IsZero() {
		h.Since = core.FormatTime(j.since)
	}
	h.Top = m.Top(5, byMemory)
	for _, u := range m.Top(5, byCPU) {
		known := false
		for _, t := range h.Top {
			known = known || t.ID == u.ID
		}
		if !known {
			h.Top = append(h.Top, u)
		}
	}
	for _, n := range []string{meter.CPU, meter.MemUsed} {
		if u, ok := m.Usual(n); ok {
			h.Usual[n] = Value(u)
		}
	}
	if m.store != nil && len(h.Usual) == 0 {
		h.Learning = 7
		if b := m.store.Began(); !b.IsZero() {
			h.Learning = max(1, 7-int(m.now().Sub(b).Hours()/24))
		}
	}
	switch {
	case r.Sample.At.IsZero():
		h.State = Waiting
	case m.src.Clock()-r.Sample.Clock > silence+r.Interval:
		h.State, h.Problem = Silent, fault.Spec("MON-01-E1")
		h.At = core.FormatTime(r.Sample.At)
	default:
		h.At = core.FormatTime(r.Sample.At)
		if h.State == OK && r.Sample.Clock < settle {
			h.State = Starting
		}
	}
	return h
}

// Live is one message of the stream mon.live.
type Live struct {
	Seq    int64            `json:"seq"`
	At     string           `json:"at"`
	Values map[string]Value `json:"values"`
	State  string           `json:"state"`
}

func (m *Module) registerHealth() {
	core.Handle(m.k, core.Action{Name: "mon.health", Feature: "MON-01"}, func(*core.Ctx, struct{}) (Health, error) {
		if err := m.unsupported(); err != nil {
			return Health{}, err
		}
		return m.health(), nil
	})
	core.Stream(m.k, core.Action{Name: "mon.live", Feature: "MON-01"}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
		if err := m.unsupported(); err != nil {
			return err
		}
		ch, stop := m.follow()
		defer stop()
		sent := time.Time{}
		for {
			m.mu.RLock()
			x, state := m.reading.Sample, m.judge.state
			m.mu.RUnlock()
			if x.At != sent && !x.At.IsZero() {
				sent = x.At
				if err := s.Send(Live{x.Clock.Milliseconds(), core.FormatTime(x.At), values(x), state}); err != nil {
					return err
				}
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-ch:
			}
		}
	})
}
