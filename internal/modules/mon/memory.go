package mon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// Share is one line of a division: a project, a kind, a unit or a program.
type Share struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Kind   string      `json:"kind"`
	Object core.Object `json:"object"`
	Value  float64     `json:"value"`
	// Parts are the largest units inside.
	Parts []Share `json:"parts,omitempty"`
}

// Stop is an emergency stop by the system.
type Stop struct {
	At      string       `json:"at"`
	Victim  string       `json:"victim"`
	Object  core.Object  `json:"object"`
	Largest string       `json:"largest,omitempty"` // who used the most; often somebody else
	Limit   bool         `json:"limit"`             // only the limit of this one was reached
	Notice  *fault.Fault `json:"notice"`
}

// Growth is a steady growth over days with the day on which it gets tight.
type Growth struct {
	Name   string      `json:"name"`
	Object core.Object `json:"object"`
	PerDay float64     `json:"perDay"` // bytes
	Now    float64     `json:"now"`
	Day    string      `json:"day"`
	Days   int         `json:"days"`
}

// Advice is a suggestion with its reason. The browser knows the words.
type Advice struct {
	Kind   string       `json:"kind"`
	Object *core.Object `json:"object,omitempty"`
	Value  float64      `json:"value,omitempty"`
}

type memoryOut struct {
	Parts meter.Memory `json:"parts"`
	// Waits is how long programs really had to wait, in percent of the last
	// minute; null if this kernel does not tell.
	Waits    Maybe   `json:"waits,omitzero"`
	WaitsAll Maybe   `json:"waitsAll,omitzero"` // the time in which nobody could work
	Tight    bool    `json:"tight"`
	View     string  `json:"view"`
	Shares   []Share `json:"shares"`
	// Swap says why used swap is harmless or not: none, unused, harmless,
	// busy.
	Swap   string   `json:"swap"`
	Stops  []Stop   `json:"stops"`
	Growth []Growth `json:"growth"`
	Advice []Advice `json:"advice"`
}

func kindOfUnit(u Use) string {
	if u.Kind == "" {
		return "other"
	}
	return u.Kind
}

// divide sums up units by project or by kind.
func divide(l []Use, view string, value func(Use) float64) []Share {
	by := map[string]*Share{}
	for _, u := range l {
		v := value(u)
		if v <= 0 {
			continue
		}
		s := Share{ID: u.Project, Name: u.ProjectName, Kind: "project", Object: core.Object{Kind: "project", ID: u.Project, Name: u.ProjectName, Project: u.Project}}
		if u.Project == "" {
			s = Share{Kind: "none"}
		}
		if view == "kind" {
			s = Share{ID: kindOfUnit(u), Kind: kindOfUnit(u)}
		}
		e := by[s.Kind+s.ID]
		if e == nil {
			e = &s
			by[s.Kind+s.ID] = e
		}
		e.Value += v
		e.Parts = append(e.Parts, Share{ID: u.ID, Name: u.Name, Kind: kindOfUnit(u), Object: unitObject(u), Value: v})
	}
	out := []Share{}
	for _, e := range by {
		slices.SortFunc(e.Parts, func(a, b Share) int { return int((b.Value - a.Value) / 1024) })
		if len(e.Parts) > 8 {
			rest := Share{Kind: "rest"}
			for _, p := range e.Parts[8:] {
				rest.Value += p.Value
			}
			e.Parts = append(e.Parts[:8:8], rest)
		}
		out = append(out, *e)
	}
	slices.SortFunc(out, func(a, b Share) int {
		if d := b.Value - a.Value; d != 0 {
			return int(math.Copysign(1, d))
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func unitObject(u Use) core.Object {
	o := core.Object{Kind: u.Kind, ID: u.ID, Name: u.Name, Project: u.Project}
	if u.Kind == "service" || u.Kind == "container" {
		o.ID = strings.TrimPrefix(u.ID, u.Kind+":")
	}
	return o
}

func (m *Module) registerExplain() {
	core.Handle(m.k, core.Action{Name: "mon.memory", Feature: "MON-05"}, func(c *core.Ctx, in struct {
		View string `json:"view"`
	}) (memoryOut, error) {
		return m.memory(c, in.View)
	})
	core.Handle(m.k, core.Action{Name: "mon.disk", Feature: "MON-06"}, func(c *core.Ctx, in struct {
		For string `json:"for"`
	}) (diskOut, error) {
		return m.disk(c, in.For)
	})
	core.Handle(m.k, core.Action{Name: "mon.network", Feature: "MON-07"}, func(c *core.Ctx, in struct {
		Period string `json:"period"`
	}) (netOut, error) {
		return m.network(c, in.Period)
	})
}

// fresh returns the last look, and one that is new enough for a page.
func (m *Module) fresh() (Reading, error) {
	if err := m.unsupported(); err != nil {
		return Reading{}, err
	}
	r, ok := m.Now()
	if !ok {
		return r, fault.Spec("MON-01-E1").WithStatus(503)
	}
	return r, nil
}

func (m *Module) memory(c *core.Ctx, view string) (memoryOut, error) {
	if view == "" {
		view = "project"
	}
	out := memoryOut{View: view, Shares: []Share{}, Stops: []Stop{}, Growth: []Growth{}, Advice: []Advice{}}
	if !slices.Contains([]string{"project", "kind", "program"}, view) {
		return out, fault.Invalid("view", "Choose by project, by kind or by program.")
	}
	r, err := m.fresh()
	if err != nil {
		return out, err
	}
	if out.Parts, err = m.src.Memory(); err != nil {
		return out, err
	}
	out.Waits, out.WaitsAll = Maybe(r.Sample.Get(meter.PressMem)), Maybe(r.Sample.Get(meter.PressMemF))
	p := out.Parts
	out.Tight = float64(out.Waits) >= 10 || !r.Machine.Pressure && p.Total > 0 && float64(p.Available)/float64(p.Total) < 0.05
	units := m.Top(5000, byMemory)
	mem := func(u Use) float64 { return float64(u.Memory) }
	if view == "program" {
		if out.Shares, err = m.programMemory(units); err != nil {
			return out, err
		}
	} else {
		out.Shares = divide(units, view, mem)
	}
	out.Swap = m.swap(r, p)
	if out.Stops, err = m.stops(c); err != nil {
		return out, err
	}
	out.Growth = m.growth(c, units, p)
	out.Advice = m.adviseMemory(out, units)
	return out, nil
}

// swap explains why memory lies on the disk although some is free: Linux
// moves what nobody has used for long, and that only hurts when it has to come
// back again and again.
func (m *Module) swap(r Reading, p meter.Memory) string {
	switch {
	case p.SwapTotal == 0:
		return "none"
	case p.SwapUsed < 16<<20:
		return "unused"
	case r.Sample.Get(meter.PressMem) >= 5 || p.Total > 0 && float64(p.Available)/float64(p.Total) < 0.05:
		return "busy"
	}
	return "harmless"
}

// programMemory divides fairly: several programs of one service use the same
// pages, and counting those for each of them would give more memory than the
// machine has. The kernel knows the exact sum of each service, so the parts
// are fitted to it.
func (m *Module) programMemory(units []Use) ([]Share, error) {
	list, _, err := m.scan.Scan()
	if err != nil {
		return nil, err
	}
	sum := map[string]float64{}
	for _, p := range list {
		sum[p.Group] += float64(p.Memory)
	}
	by := map[string]Use{}
	for _, u := range units {
		by[u.ID] = u
	}
	type name struct{ name, group string }
	join := map[name]*Share{}
	for _, p := range list {
		u, ok := by[p.Group]
		v := float64(p.Memory)
		if ok && sum[p.Group] > float64(u.Memory) && sum[p.Group] > 0 {
			v *= float64(u.Memory) / sum[p.Group]
		}
		if v < 1<<20 {
			continue
		}
		k := name{p.Name, p.Group}
		s := join[k]
		if s == nil {
			o := core.Object{Kind: "program", ID: fmt.Sprint(p.ID), Name: p.Name, Project: u.Project}
			s = &Share{ID: p.Group + "/" + p.Name, Name: p.Name, Kind: "program", Object: o}
			if ok {
				s.Parts = []Share{{ID: u.ID, Name: u.Name, Kind: kindOfUnit(u), Object: unitObject(u)}}
			}
			join[k] = s
		}
		s.Value += v
	}
	out := []Share{}
	for _, s := range join {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b Share) int { return int((b.Value - a.Value) / 1024) })
	return out[:min(len(out), 40)], nil
}

// stops lists the emergency stops of the last thirty days.
func (m *Module) stops(c *core.Ctx) ([]Stop, error) {
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,object_kind,object_id,object_name,project,data FROM mon_mark WHERE name='memory.emergency-stop' AND at > ? ORDER BY at DESC LIMIT 20`, core.FormatTime(m.now().Add(-30*24*time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stop{}
	for rows.Next() {
		var s Stop
		var data string
		if err := rows.Scan(&s.At, &s.Object.Kind, &s.Object.ID, &s.Object.Name, &s.Object.Project, &data); err != nil {
			return nil, err
		}
		var d struct {
			Victim, Largest string
			Limit           bool
		}
		_ = json.Unmarshal([]byte(data), &d)
		s.Victim, s.Largest, s.Limit = d.Victim, d.Largest, d.Limit
		if s.Victim == "" {
			s.Victim = s.Object.Name
		}
		name := s.Victim
		if name == "" {
			name = "a program"
		} else {
			name = `"` + name + `"`
		}
		f := fault.Spec("MON-05-E1").With("at", s.At).With("victim", s.Victim)
		f.Message = fmt.Sprintf("At %s the system stopped %s, because memory was used up.", core.ParseTime(s.At).Format("15:04"), name)
		s.Notice = f
		out = append(out, s)
	}
	return out, rows.Err()
}

// growth looks for units that grow for days.
func (m *Module) growth(ctx context.Context, units []Use, p meter.Memory) []Growth {
	out := []Growth{}
	l, err := m.ledger.read(ctx, m.k, m.now().Add(-14*24*time.Hour), m.now(), "service", "container")
	if err != nil {
		return out
	}
	by := map[string][]history.Point{}
	for _, r := range l {
		if r.Secs >= 600 {
			v := r.Mem / r.Secs
			by[r.Kind+"/"+r.Name] = append(by[r.Kind+"/"+r.Name], history.Point{At: r.At * 1000, Min: v, Avg: v, Max: v})
		}
	}
	for _, u := range units {
		q := by[u.Kind+"/"+unitName(u)]
		if u.Memory < 64<<20 || len(q) < 72 {
			continue
		}
		slices.SortFunc(q, func(a, b history.Point) int { return int((a.At - b.At) / 1000) })
		rate, ok := steady(q)
		if !ok || rate < 5<<20 || rate < 0.01*float64(u.Memory) {
			continue
		}
		days := float64(p.Available) / rate
		if days > 60 {
			continue
		}
		day := m.now().Add(time.Duration(days * 24 * float64(time.Hour)))
		out = append(out, Growth{Name: u.Name, Object: unitObject(u), PerDay: math.Round(rate), Now: float64(u.Memory), Day: core.FormatTime(day), Days: int(days)})
	}
	slices.SortFunc(out, func(a, b Growth) int { return a.Days - b.Days })
	return out[:min(len(out), 5)]
}

// steady returns the growth for each day, if it really grows day by day. A
// restart or one jump is no trend.
func steady(q []history.Point) (perDay float64, ok bool) {
	const day = 86_400_000
	means := []float64{}
	var sum float64
	n, at := 0, q[0].At/day
	flush := func() {
		if n >= 6 {
			means = append(means, sum/float64(n))
		}
		sum, n = 0, 0
	}
	for _, x := range q {
		if x.At/day != at {
			flush()
			at = x.At / day
		}
		sum, n = sum+x.Avg, n+1
	}
	flush()
	if len(means) < 4 {
		return 0, false
	}
	steps := make([]float64, len(means)-1)
	up := 0
	for i := range steps {
		steps[i] = means[i+1] - means[i]
		if steps[i] > 0 {
			up++
		}
	}
	slices.Sort(steps)
	return steps[len(steps)/2], up*5 >= len(steps)*4
}

func (m *Module) adviseMemory(o memoryOut, units []Use) []Advice {
	out := []Advice{}
	p := o.Parts
	recent := len(o.Stops) > 0 && m.now().Sub(core.ParseTime(o.Stops[0].At)) < 7*24*time.Hour
	if !o.Tight && !recent && len(o.Growth) == 0 {
		return out
	}
	if len(units) > 0 && p.Used > 0 && float64(units[0].Memory) > 0.4*float64(p.Used) && units[0].Kind != "session" {
		ob := unitObject(units[0])
		out = append(out, Advice{Kind: "limit", Object: &ob, Value: float64(units[0].Memory)})
	}
	if p.SwapTotal == 0 {
		out = append(out, Advice{Kind: "swap", Value: float64(min(max(p.Total, 1<<30), 4<<30))})
	}
	if p.Total > 0 && float64(p.Used)/float64(p.Total) > 0.7 {
		out = append(out, Advice{Kind: "larger", Value: float64(2 * p.Total)})
	}
	return out
}

// What the kernel writes when it ends a program.
var killed = regexp.MustCompile(`Killed process (\d+) \((.{1,16}?)\)`)

// victim asks the log of the kernel for the name of the program that was
// stopped. The counters know only the service.
func (m *Module) victim(ctx context.Context) (name string, limit bool) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	c := m.k.System(ctx, "mon.memory", "MON-05")
	call, err := core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Kernel, Place: logapi.Place{Since: m.now().Add(-30 * time.Second).UnixNano(), Limit: 200}})
	if err != nil {
		return "", false
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if err != nil {
			return "", false
		}
		var b logline.Batch
		if json.Unmarshal(f.Message, &b) != nil {
			return "", false
		}
		// The last one of this moment belongs to the event.
		for _, l := range b.Lines {
			if x := killed.FindStringSubmatch(l.Text); x != nil {
				name, limit = x[2], strings.Contains(l.Text, "emory cgroup out of memory")
			}
		}
		if b.Live {
			return name, limit
		}
	}
}
