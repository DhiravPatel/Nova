package mon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// UseOf is one line of the table of MON-08.
type UseOf struct {
	// Kind is project, shared (used by several projects), others (projects
	// that this person may not see), none (belongs to no project) or system
	// (the machine itself).
	Kind     string   `json:"kind"`
	ID       string   `json:"id,omitempty"`
	Name     string   `json:"name,omitempty"`
	Projects []string `json:"projects,omitempty"` // names of a shared part
	CPU      float64  `json:"cpu"`                // seconds of a core
	Memory   float64  `json:"memory"`             // average over the period, in bytes
	Read     float64  `json:"read"`
	Write    float64  `json:"write"`
	In       float64  `json:"in"`
	Out      float64  `json:"out"`
	// Share is the part of what all units used, in percent of the processor
	// and memory.
	CPUShare    Maybe `json:"cpuShare,omitzero"`
	MemoryShare Maybe `json:"memoryShare,omitzero"`
	// Before compares with the period before, in percent; null if unknown.
	CPUTrend    Maybe `json:"cpuTrend,omitzero"`
	MemoryTrend Maybe `json:"memoryTrend,omitzero"`
	// Peak is the largest average of one hour or day, and when it was.
	PeakMemory float64 `json:"peakMemory"`
	PeakCPU    float64 `json:"peakCpu"` // percent of a core
	PeakAt     string  `json:"peakAt,omitempty"`
	// Disk is the space of the folder of the project, as it was counted at
	// DiskAt; DiskMore is what came on since the beginning of the period.
	// DiskPart: some folders could not be read.
	Disk     Maybe  `json:"disk,omitzero"`
	DiskMore Maybe  `json:"diskMore,omitzero"`
	DiskAt   string `json:"diskAt,omitempty"`
	DiskPart bool   `json:"diskPart,omitempty"`
}

// Loose is a unit that belongs to no project, or was assigned by hand.
type Loose struct {
	Unit     string   `json:"unit"` // kind/name
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	CPU      float64  `json:"cpu"`
	Memory   float64  `json:"memory"`
	Projects []string `json:"projects"`
}

type useOut struct {
	Period string  `json:"period"`
	Shared string  `json:"shared"`
	From   string  `json:"from"`
	Until  string  `json:"until"`
	List   []UseOf `json:"list"`
	// Unassigned is the percentage of processor and memory that belongs to no
	// project.
	Unassigned Maybe        `json:"unassigned,omitzero"`
	Loose      []Loose      `json:"loose"` // only for those who may see the whole server
	Notice     *fault.Fault `json:"notice,omitempty"`
}

type useIn struct {
	Period string `json:"period"`
	Shared string `json:"shared"`
}

type assignment struct {
	Unit     string   `json:"unit"`
	Projects []string `json:"projects"`
}

func (m *Module) registerUse() {
	core.Handle(m.k, core.Action{Name: "mon.use", Feature: "MON-08"}, func(c *core.Ctx, in useIn) (useOut, error) {
		return m.use(c, in)
	})
	core.Handle(m.k, core.Action{Name: "mon.use.assign", Feature: "MON-08", Permission: "projects.edit", Risk: core.Change}, m.assign)
}

// assign changes to which projects a unit belongs. It counts for the past as
// well, because the sums are kept by unit.
func (m *Module) assign(c *core.Ctx, in assignment) (assignment, error) {
	kind, name, ok := strings.Cut(in.Unit, "/")
	if !ok || name == "" || len(in.Unit) > 300 || !slices.Contains([]string{"service", "container", "session"}, kind) {
		return in, fault.Invalid("unit", "Choose a service, a container or a session of this server.")
	}
	if len(in.Projects) > 20 {
		return in, fault.Invalid("projects", "Choose at most 20 projects.")
	}
	slices.Sort(in.Projects)
	in.Projects = slices.Compact(in.Projects)
	known := false
	l, err := m.ledger.read(c, m.k, m.now().Add(-hoursKept), m.now().Add(time.Minute), kind)
	if err != nil {
		return in, err
	}
	for _, r := range l {
		known = known || r.Name == name && r.Project == ""
	}
	if !known {
		return in, fault.Invalid("unit", "This belongs to a project already, or it was not seen for two months.")
	}
	for _, p := range in.Projects {
		if _, there := m.k.Places(c, c.Person, core.Object{Kind: "project", ID: p}); !there {
			return in, fault.Invalid("projects", "One of these projects does not exist.")
		}
	}
	if in.Projects == nil {
		in.Projects = []string{}
	}
	c.Note("unit", in.Unit)
	c.Note("projects", len(in.Projects))
	b, err := json.Marshal(in.Projects)
	if err != nil {
		return in, err
	}
	return in, m.k.Tx(c, func(tx *sql.Tx) error {
		if len(in.Projects) == 0 {
			_, err := tx.Exec(`DELETE FROM mon_assign WHERE unit=?`, in.Unit)
			return err
		}
		_, err := tx.Exec(`INSERT INTO mon_assign VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET projects=excluded.projects, by=excluded.by, at=excluded.at`, in.Unit, string(b), c.Person.ID, core.FormatTime(m.now()))
		return err
	})
}

func (m *Module) assigned(ctx context.Context) (map[string][]string, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT unit,projects FROM mon_assign`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var unit, s string
		if err := rows.Scan(&unit, &s); err != nil {
			return nil, err
		}
		var l []string
		if json.Unmarshal([]byte(s), &l) == nil {
			out[unit] = l
		}
	}
	return out, rows.Err()
}

// bag collects what belongs to one line.
type bag struct {
	amounts
	kind, id, name string
	projects       []string
	byTime         map[int64]*amounts
	spans          map[int64]float64 // how long that was: an hour or a day
}

// belongs decides for one record: no project, one, or several.
func belongs(r record, by map[string][]string) []string {
	if r.Project != "" {
		return []string{r.Project}
	}
	return by[r.Kind+"/"+r.Name]
}

// gather divides records among projects. What several projects use is a line
// of its own, or is divided by the processor time that these projects used
// themselves in the same period.
func gather(l []record, by map[string][]string, divide bool) map[string]*bag {
	out := map[string]*bag{}
	get := func(kind, id string) *bag {
		b := out[kind+":"+id]
		if b == nil {
			b = &bag{kind: kind, id: id, byTime: map[int64]*amounts{}, spans: map[int64]float64{}}
			out[kind+":"+id] = b
		}
		return b
	}
	put := func(b *bag, r record, a amounts) {
		at := r.At
		b.add(a)
		b.spans[at] = max(b.spans[at], float64(r.Span))
		if b.byTime[at] == nil {
			b.byTime[at] = &amounts{}
		}
		b.byTime[at].add(a)
	}
	shared := []record{}
	for _, r := range l {
		if r.Kind == kindServer || r.Kind == kindCard {
			continue
		}
		switch p := belongs(r, by); {
		case len(p) == 0 && (r.Kind == "system" || r.Kind == "nova"):
			put(get("system", ""), r, r.amounts)
		case len(p) == 0:
			put(get("none", ""), r, r.amounts)
		case len(p) == 1:
			b := get("project", p[0])
			if r.Title != "" {
				b.name = r.Title
			}
			put(b, r, r.amounts)
		default:
			shared = append(shared, r)
		}
	}
	own := map[string]float64{}
	for _, b := range out {
		if b.kind == "project" {
			own[b.id] = b.CPU
		}
	}
	for _, r := range shared {
		p := belongs(r, by)
		if !divide {
			b := get("shared", r.Kind+"/"+r.Name)
			b.name, b.projects = r.Name, p
			put(b, r, r.amounts)
			continue
		}
		sum := 0.0
		for _, x := range p {
			sum += own[x]
		}
		for _, x := range p {
			part := 1 / float64(len(p))
			if sum > 0 {
				part = own[x] / sum
			}
			a := r.amounts
			put(get("project", x), r, amounts{a.Secs * part, a.CPU * part, a.Mem * part, a.Read * part, a.Write * part, a.In * part, a.Out * part})
		}
	}
	return out
}

func (m *Module) use(c *core.Ctx, in useIn) (useOut, error) {
	if in.Period == "" {
		in.Period = "week"
	}
	if in.Shared == "" {
		in.Shared = "separate"
	}
	out := useOut{Period: in.Period, Shared: in.Shared, List: []UseOf{}, Loose: []Loose{}, Unassigned: unknownValue}
	now := m.now()
	from, ok := periodOf(in.Period, now)
	if !ok {
		return out, fault.Invalid("period", "Choose a day, a week, a month or a year.")
	}
	if in.Shared != "separate" && in.Shared != "divide" {
		return out, fault.Invalid("shared", "Show shared parts separately, or divide them.")
	}
	if err := m.unsupported(); err != nil {
		return out, err
	}
	out.From, out.Until = core.FormatTime(from), core.FormatTime(now)
	by, err := m.assigned(c)
	if err != nil {
		return out, err
	}
	l, err := m.ledger.read(c, m.k, from, now.Add(time.Second))
	if err != nil {
		return out, err
	}
	back := now.Sub(from)
	old, err := m.ledger.read(c, m.k, from.Add(-back), from)
	if err != nil {
		return out, err
	}
	// The server was measured in this time; a unit that ran for an hour of it
	// needs less memory than one that ran all day.
	measured := func(l []record) (s float64) {
		for _, r := range l {
			if r.Kind == kindServer {
				s += r.Secs
			}
		}
		return s
	}
	secs, before := measured(l), measured(old)
	bags, past := gather(l, by, in.Shared == "divide"), gather(old, by, in.Shared == "divide")
	var all amounts
	for _, b := range bags {
		all.add(b.amounts)
	}
	room, err := m.spaces(c, from)
	if err != nil {
		return out, err
	}
	// A project that did nothing takes space all the same; one that is gone
	// takes none.
	plots, _ := m.plots()
	there := map[string]bool{}
	for _, p := range plots {
		there[p.ID] = true
		if _, ok := room[p.ID]; ok && bags["project:"+p.ID] == nil {
			bags["project:"+p.ID] = &bag{kind: "project", id: p.ID, name: p.Name}
		}
	}
	may := func(id string) bool { return c.MayIn("projects.read", id) }
	whole := c.MayAll("metrics.read")
	merged := map[string]*UseOf{}
	for key, b := range bags {
		u := UseOf{Kind: b.kind, ID: b.id, Name: b.name, CPU: b.CPU, Read: b.Read, Write: b.Write, In: b.In, Out: b.Out, CPUTrend: unknownValue, MemoryTrend: unknownValue, Disk: unknownValue, DiskMore: unknownValue}
		if x, ok := room[b.id]; ok && b.kind == "project" && there[b.id] {
			u.Disk, u.DiskAt, u.DiskPart = Maybe(x.bytes), x.at, x.unread > 0
			if x.was >= 0 {
				u.DiskMore = Maybe(x.bytes - x.was)
			}
		}
		if secs > 0 {
			u.Memory = b.Mem / secs
		}
		for at, a := range b.byTime {
			if a.Secs < 60 {
				continue
			}
			// Several units of one project each count their own time.
			span := min(a.Secs, b.spans[at])
			if v := a.Mem / span; v > u.PeakMemory {
				u.PeakMemory, u.PeakAt = v, core.FormatTime(time.Unix(at, 0))
			}
			u.PeakCPU = max(u.PeakCPU, a.CPU/span*100)
		}
		// Half a period says nothing about a whole one.
		if p := past[key]; p != nil && before >= 0.8*secs && secs > 0 && before > 0 {
			if p.CPU > 1 {
				u.CPUTrend = Maybe(100 * (b.CPU/secs/(p.CPU/before) - 1))
			}
			if p.Mem > 0 {
				u.MemoryTrend = Maybe(100 * (b.Mem/secs/(p.Mem/before) - 1))
			}
		}
		for _, id := range b.projects {
			if may(id) {
				u.Projects = append(u.Projects, m.projectName(c, id))
			}
		}
		hidden := b.kind == "project" && !may(b.id) || b.kind == "shared" && !whole && len(u.Projects) == 0 || (b.kind == "none" || b.kind == "system") && !whole
		if b.kind == "project" {
			if n := m.projectName(c, b.id); n != "" && !hidden {
				u.Name = n
			}
		}
		if !hidden {
			merged[key] = &u
			continue
		}
		o := merged["others"]
		if o == nil {
			o = &UseOf{Kind: "others", CPUTrend: unknownValue, MemoryTrend: unknownValue, Disk: unknownValue, DiskMore: unknownValue}
			merged["others"] = o
		}
		if !u.Disk.IsZero() {
			if o.Disk.IsZero() {
				o.Disk = 0
			}
			o.Disk, o.DiskPart = o.Disk+u.Disk, o.DiskPart || u.DiskPart
		}
		o.CPU, o.Memory, o.Read, o.Write, o.In, o.Out = o.CPU+u.CPU, o.Memory+u.Memory, o.Read+u.Read, o.Write+u.Write, o.In+u.In, o.Out+u.Out
	}
	memory := 0.0
	if secs > 0 {
		memory = all.Mem / secs
	}
	pct := func(a, b float64) Maybe {
		if b <= 0 {
			return unknownValue
		}
		return Maybe(100 * a / b)
	}
	for _, u := range merged {
		u.CPUShare, u.MemoryShare = pct(u.CPU, all.CPU), pct(u.Memory, memory)
		out.List = append(out.List, *u)
	}
	rank := map[string]int{"project": 0, "shared": 1, "others": 2, "none": 3, "system": 4}
	slices.SortFunc(out.List, func(a, b UseOf) int {
		if d := rank[a.Kind] - rank[b.Kind]; d != 0 {
			return d
		}
		if a.CPU != b.CPU {
			return int(math.Copysign(1, b.CPU-a.CPU))
		}
		return strings.Compare(a.ID, b.ID)
	})
	if !whole {
		return out, nil
	}
	if b := bags["none:"]; b != nil && (all.CPU > 0 || all.Mem > 0) {
		// One number for both: the average of the two shares.
		var n, sum float64
		for _, x := range [][2]float64{{b.CPU, all.CPU}, {b.Mem, all.Mem}} {
			if x[1] > 0 {
				sum, n = sum+100*x[0]/x[1], n+1
			}
		}
		out.Unassigned = Maybe(sum / n)
		if sum/n >= 1 {
			f := fault.Spec("MON-08-E1").With("percent", math.Round(sum/n))
			f.Message = fmt.Sprintf("%.0f percent belongs to no project.", sum/n)
			out.Notice = f
		}
	}
	out.Loose = m.loose(c, l, by, secs)
	return out, nil
}

// loose lists what can be assigned by hand, the largest first.
func (m *Module) loose(c *core.Ctx, l []record, by map[string][]string, secs float64) []Loose {
	sum := map[string]*Loose{}
	for _, r := range l {
		if r.Project != "" || r.Kind != "service" && r.Kind != "container" && r.Kind != "session" {
			continue
		}
		k := r.Kind + "/" + r.Name
		if sum[k] == nil {
			sum[k] = &Loose{Unit: k, Kind: r.Kind, Name: r.Name, Projects: []string{}}
			for _, p := range by[k] {
				if c.MayIn("projects.read", p) {
					sum[k].Projects = append(sum[k].Projects, p)
				}
			}
		}
		sum[k].CPU += r.CPU
		if secs > 0 {
			sum[k].Memory += r.Mem / secs
		}
	}
	out := []Loose{}
	for _, x := range sum {
		out = append(out, *x)
	}
	slices.SortFunc(out, func(a, b Loose) int {
		if d := b.Memory - a.Memory; d != 0 {
			return int(math.Copysign(1, d))
		}
		return strings.Compare(a.Unit, b.Unit)
	})
	return out[:min(len(out), 50)]
}

// projectName is the present name, or nothing for a project that is gone; its
// past then keeps the name of that time.
func (m *Module) projectName(c *core.Ctx, id string) string {
	l, ok := m.k.Places(c, c.Person, core.Object{Kind: "project", ID: id})
	if ok && len(l) > 0 {
		return l[0].Name
	}
	return ""
}
