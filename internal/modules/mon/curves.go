package mon

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// Curve is a value that a rule can watch (ALR-02).
type Curve struct {
	// Name stays when a container or service is made anew.
	Name   string      `json:"name"`
	Title  string      `json:"title"`
	Unit   string      `json:"unit"`   // percent, bytes, bytes/s, ms or empty
	Group  string      `json:"group"`  // server, disk, project, service or container
	Coarse bool        `json:"coarse"` // the past is only known by the hour
	Object core.Object `json:"object"`
}

// Known tells what is known about a value.
type Known int

const (
	Here     Known = iota
	Missing        // the thing is not there at the moment
	NotKnown       // nothing was measured
)

var serverCurves = []Curve{
	{Name: meter.CPU, Title: "The use of the processor", Unit: "percent"}, {Name: meter.CPUSteal, Title: "Time that the provider keeps back", Unit: "percent"}, {Name: meter.Load, Title: "The number of waiting programs", Unit: ""},
	{Name: meter.MemUsed, Title: "The memory used by programs", Unit: "bytes"}, {Name: meter.SwapUsed, Title: "The used swap", Unit: "bytes"}, {Name: meter.PressMem, Title: "Waiting for memory", Unit: "percent"}, {Name: meter.PressIO, Title: "Waiting for the disk", Unit: "percent"},
	{Name: meter.DiskRead, Title: "Reading from the disks", Unit: "bytes/s"}, {Name: meter.DiskWrite, Title: "Writing to the disks", Unit: "bytes/s"}, {Name: meter.DiskOps, Title: "Operations of the disks for each second", Unit: ""}, {Name: meter.DiskWait, Title: "The waiting time of a disk operation", Unit: "ms"},
	{Name: meter.NetIn, Title: "Arriving traffic", Unit: "bytes/s"}, {Name: meter.NetOut, Title: "Sent traffic", Unit: "bytes/s"},
}

// unitCurves of one unit or project, by the end of their name.
var unitCurves = []struct{ end, title, unit string }{{"cpu", "The processor time of ", "percent"}, {"memory", "The memory of ", "bytes"}, {"sent", "The traffic sent by ", "bytes/s"}}

// live are the units of the last look by the name that stays.
type live struct {
	at time.Duration
	m  map[string]Use
}

// named joins the units of the last look under their lasting names, and the
// projects beside them.
func (m *Module) named() map[string]Use {
	m.mu.RLock()
	at, have := m.units.at, m.live
	m.mu.RUnlock()
	if have.m != nil && have.at == at {
		return have.m
	}
	out := map[string]Use{}
	add := func(k string, u Use) {
		o, ok := out[k]
		if !ok {
			out[k] = u
			return
		}
		o.CPU, o.Memory, o.In, o.Out, o.Read, o.Write, o.Net = o.CPU+u.CPU, o.Memory+u.Memory, o.In+u.In, o.Out+u.Out, o.Read+u.Read, o.Write+u.Write, o.Net || u.Net
		out[k] = o
	}
	for _, u := range m.Top(5000, byMemory) {
		if u.Kind == "service" || u.Kind == "container" {
			add("unit:"+u.Kind+"/"+unitName(u), u)
		}
		if u.Project != "" {
			p := u
			p.Kind, p.Name = "project", u.ProjectName
			add("project:"+u.Project, p)
		}
	}
	m.mu.Lock()
	m.live = live{at, out}
	m.mu.Unlock()
	return out
}

// Curves lists everything that can be watched at the moment.
func (m *Module) Curves() []Curve {
	out := []Curve{}
	r, ok := m.Now()
	if !ok {
		return out
	}
	server := core.Object{Kind: "server", ID: "server"}
	for _, c := range serverCurves {
		if strings.HasPrefix(c.Name, "press.") && !r.Machine.Pressure {
			continue
		}
		c.Group, c.Object = "server", server
		out = append(out, c)
	}
	for _, f := range r.FileSystems {
		out = append(out, Curve{Name: FileSystemSeries(f.Mount), Title: "The use of the disk " + f.Mount, Unit: "percent", Group: "disk", Object: core.Object{Kind: "disk", ID: f.Mount, Name: f.Mount}})
	}
	units := []Curve{}
	for k, u := range m.named() {
		o := core.Object{Kind: u.Kind, ID: u.ID, Name: unitName(u), Project: u.Project}
		if u.Kind == "project" {
			o.ID, o.Name = u.Project, u.ProjectName
		}
		for _, c := range unitCurves {
			if c.end != "sent" || u.Net {
				units = append(units, Curve{Name: k + "/" + c.end, Title: c.title + o.Name, Unit: c.unit, Group: u.Kind, Coarse: true, Object: o})
			}
		}
	}
	slices.SortFunc(units, func(a, b Curve) int {
		if a.Group != b.Group {
			return -strings.Compare(a.Group, b.Group)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return append(out, units...)
}

// Value is the present value of a curve.
func (m *Module) Value(name string) (float64, Known) {
	r, ok := m.Now()
	if !ok || m.now().Sub(r.Sample.At) > 40*time.Second+r.Interval {
		return 0, NotKnown
	}
	if mount, ok := strings.CutPrefix(name, "fs:"); ok {
		for _, f := range r.FileSystems {
			if f.Mount == mount {
				return f.Percent(), Here
			}
		}
		return 0, Missing
	}
	if key, end, ok := unitCurve(name); ok {
		u, ok := m.named()[key]
		if !ok {
			return 0, Missing
		}
		switch end {
		case "cpu":
			return u.CPU, Here
		case "memory":
			return float64(u.Memory), Here
		}
		if !u.Net {
			return 0, Missing
		}
		return u.Out, Here
	}
	v := r.Sample.Get(name)
	if v != v { // not a number: this machine does not tell
		return 0, NotKnown
	}
	return v, Here
}

// unitCurve splits "unit:container/web/cpu" and "project:<id>/memory".
func unitCurve(name string) (key, end string, ok bool) {
	if !strings.HasPrefix(name, "unit:") && !strings.HasPrefix(name, "project:") {
		return "", "", false
	}
	i := strings.LastIndexByte(name, '/')
	if i < 0 {
		return "", "", false
	}
	return name[:i], name[i+1:], true
}

// Past returns the stored values of a curve. Those of services, containers
// and projects are averages of an hour.
func (m *Module) Past(ctx context.Context, name string, from, to time.Time, points int) ([]history.Point, error) {
	key, end, ok := unitCurve(name)
	if !ok {
		if m.store == nil {
			return nil, nil
		}
		s, err := m.store.Query([]string{name}, from, to, min(max(points, 1), 3000))
		if err != nil {
			return nil, err
		}
		return s.Points[name], nil
	}
	l, err := m.ledger.read(ctx, m.k, from, to, "service", "container")
	if err != nil {
		return nil, err
	}
	sum := map[int64]*amounts{}
	longest := map[int64]float64{}
	for _, r := range l {
		if key != "unit:"+r.Kind+"/"+r.Name && key != "project:"+r.Project {
			continue
		}
		if sum[r.At] == nil {
			sum[r.At] = &amounts{}
		}
		sum[r.At].add(r.amounts)
		longest[r.At] = max(longest[r.At], r.Secs)
	}
	out := []history.Point{}
	for at, a := range sum {
		secs := longest[at]
		if secs < 60 {
			continue
		}
		v := a.CPU / secs * 100
		switch end {
		case "memory":
			v = a.Mem / secs
		case "sent":
			v = a.Out / secs
		}
		out = append(out, history.Point{At: at * 1000, Min: v, Avg: v, Max: v})
	}
	slices.SortFunc(out, func(a, b history.Point) int { return int(a.At/1000 - b.At/1000) })
	return out, nil
}

// Events are those that a rule may listen to, with the permission that their
// reader needs.
func (m *Module) Events() map[string]string {
	out := map[string]string{}
	for n, k := range marked {
		if k.need != "" {
			out[n] = k.need
		}
	}
	return out
}

// Times tells when an event happened, oldest first.
func (m *Module) Times(ctx context.Context, event, object string, from time.Time) ([]time.Time, error) {
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT at FROM mon_mark WHERE name=? AND at >= ? AND (?='' OR object_name=?) ORDER BY at`, event, core.FormatTime(from), object, object)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []time.Time{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, core.ParseTime(s))
	}
	return out, rows.Err()
}

// Trouble is a broken standard rule that this module judges itself. Alerts
// ask for them with every look.
type Trouble struct {
	Rule   string
	Object core.Object
	Value  float64
	Detail string
	Since  time.Time
}

// Near is a container that comes close to the memory that it may have.
type Near struct {
	Object      core.Object
	Percent     float64
	Used, Limit uint64
}

// Limited lists the containers that use at least this share of their limit, in
// percent. ok is false as long as nobody has looked at the groups lately.
func (m *Module) Limited(from float64) (out []Near, ok bool) {
	m.mu.RLock()
	ok = m.units.at > 0 && m.reading.Sample.Clock-m.units.at <= 3*groupsIdle
	var l []Use
	for _, u := range m.units.list {
		if u.Kind == "container" && u.limit > 0 && 100*float64(u.within) >= from*float64(u.limit) {
			l = append(l, u)
		}
	}
	m.mu.RUnlock()
	for _, u := range l {
		m.label(&u)
		out = append(out, Near{Object: unitObject(u), Percent: 100 * float64(u.within) / float64(u.limit), Used: u.within, Limit: u.limit})
	}
	return out, ok
}

// Undecided are the rules about which nothing is known yet, for example right
// after a start. Their alerts neither begin nor end.
func (m *Module) Undecided() []string {
	m.cloud.mu.Lock()
	defer m.cloud.mu.Unlock()
	if m.cloud.began {
		return nil
	}
	return []string{burstRule}
}

const burstRule = "burst-allowance-nearly-used-up"

// Troubles are the allowance of the cloud (MON-09) and addresses that do not
// answer (MON-13).
func (m *Module) Troubles() []Trouble { return append(m.cloudTrouble(), m.checks.troubles()...) }
