package mon

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// CloudFacts is what the link to the provider knows about this machine. CLD
// offers a CloudLink as "cld.machine"; without it everything here is derived
// from measured values, and the page says so.
type CloudFacts struct {
	Provider, Kind string
	// Credit is the rest of the allowance of the processor in percent, nil if
	// not known. Unlimited means that more costs money instead of time.
	Credit    *float64
	Unlimited bool
	Disks     map[string]DiskLimit // by the name of the device
	PerGB     *float64             // price of sent traffic
	FreeGB    float64              // each month
	Currency  string
}

type DiskLimit struct {
	Kind  string   `json:"kind"`
	Ops   float64  `json:"ops"`            // operations per second, 0 if not known
	Bytes float64  `json:"bytes"`          // bytes per second, 0 if not known
	Left  *float64 `json:"left,omitempty"` // percent of the allowance
}

type CloudLink interface {
	CloudFacts(context.Context) (CloudFacts, bool)
}

func (m *Module) linked(ctx context.Context) (CloudFacts, bool) {
	if l, ok := core.Use[CloudLink](m.k, "cld.machine"); ok {
		return l.CloudFacts(ctx)
	}
	return CloudFacts{}, false
}

// Drive is the speed of one disk, as the average of the last minute.
type Drive struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Model string `json:"model"`
	Size  uint64 `json:"size"`
	Read  Maybe  `json:"read,omitzero"`
	Write Maybe  `json:"write,omitzero"`
	Ops   Maybe  `json:"ops,omitzero"`
	Wait  Maybe  `json:"wait,omitzero"`
	Queue Maybe  `json:"queue,omitzero"`
	Busy  Maybe  `json:"busy,omitzero"`
	// Limit is known from the provider. Brake says which limit is hit: ops or
	// bytes, and Sure whether that is known or only seen from a flat line.
	Limit *DiskLimit `json:"limit,omitempty"`
	Brake string     `json:"brake,omitempty"`
	At    Maybe      `json:"brakeAt,omitzero"`
	Sure  bool       `json:"sure"`
}

// Busy is work of NOVA that explains a peak.
type Busy struct {
	Kind    string `json:"kind"` // backup, release or other
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
}

type diskOut struct {
	For    string  `json:"for"`
	Disks  []Drive `json:"disks"`
	Waits  Maybe   `json:"waits,omitzero"` // percent of the last minute in which somebody waited for a disk
	Shares []Share `json:"shares"`
	Causes []Share `json:"causes"`
	Work   []Busy  `json:"work"`
	// Slow: people notice it. Without waiting nobody has to do anything.
	Slow   bool         `json:"slow"`
	Notice *fault.Fault `json:"notice,omitempty"`
}

// flat tells whether values stand at one height although work waits. Nothing
// but a brake makes such a line.
func flat(v []float64) (at float64, ok bool) {
	if len(v) < 6 {
		return 0, false
	}
	sum := 0.0
	for _, x := range v {
		if math.IsNaN(x) {
			return 0, false
		}
		sum += x
	}
	at = sum / float64(len(v))
	dev := 0.0
	for _, x := range v {
		dev += (x - at) * (x - at)
	}
	return at, at > 0 && math.Sqrt(dev/float64(len(v)))/at < 0.04
}

func mean(v []float64) float64 {
	sum, n := 0.0, 0
	for _, x := range v {
		if !math.IsNaN(x) {
			sum, n = sum+x, n+1
		}
	}
	if n == 0 {
		return math.NaN()
	}
	return sum / float64(n)
}

func drives(recent []meter.Sample, known map[string]DiskLimit) []Drive {
	out := []Drive{}
	if len(recent) == 0 {
		return out
	}
	for _, d := range recent[len(recent)-1].Disks {
		var read, write, ops, bytes, wait, queue, busy []float64
		for _, s := range recent {
			for _, x := range s.Disks {
				if x.Name == d.Name {
					read, write, ops, bytes = append(read, x.Read), append(write, x.Write), append(ops, x.Reads+x.Saves), append(bytes, x.Read+x.Write)
					wait, queue, busy = append(wait, x.Wait), append(queue, x.Queue), append(busy, x.Busy)
				}
			}
		}
		r := Drive{Name: d.Name, Kind: d.Kind, Model: d.Model, Size: d.Size, Read: Maybe(mean(read)), Write: Maybe(mean(write)), Ops: Maybe(mean(ops)), Wait: Maybe(mean(wait)), Queue: Maybe(mean(queue)), Busy: Maybe(mean(busy)), At: unknownValue}
		if l, ok := known[d.Name]; ok {
			r.Limit = &l
			switch {
			case l.Ops > 0 && float64(r.Ops) >= 0.95*l.Ops:
				r.Brake, r.At, r.Sure = "ops", Maybe(l.Ops), true
			case l.Bytes > 0 && mean(bytes) >= 0.95*l.Bytes:
				r.Brake, r.At, r.Sure = "bytes", Maybe(l.Bytes), true
			}
		}
		// Programs stand in a queue, every operation takes long, and still
		// the number never changes.
		if r.Brake == "" && float64(r.Queue) >= 2 && float64(r.Wait) >= 2 && float64(r.Busy) >= 80 {
			if at, ok := flat(ops); ok && at >= 50 {
				r.Brake, r.At = "ops", Maybe(math.Round(at))
			} else if at, ok := flat(bytes); ok && at >= 5<<20 {
				r.Brake, r.At = "bytes", Maybe(math.Round(at))
			}
		}
		out = append(out, r)
	}
	return out
}

// working lists heavy jobs of NOVA that run right now.
func (m *Module) working(c *core.Ctx) []Busy {
	out := []Busy{}
	l, err := m.k.Jobs.List(c, `WHERE state='running' ORDER BY started_at DESC LIMIT 50`)
	if err != nil {
		m.k.Log.Warn("the running jobs are not known", "err", err)
		return out
	}
	for _, j := range l {
		b := Busy{Kind: "other", Title: j.Title, Project: j.Object.Project}
		var need string // without it, a person sees only that something runs
		switch {
		case strings.HasPrefix(j.Feature, "BKP-"):
			b.Kind, need = "backup", "backups.read"
		case strings.HasPrefix(j.Feature, "DEP-"):
			b.Kind, need = "release", "apps.read"
		default:
			continue
		}
		if !c.MayAt(need, j.Object) {
			b.Title, b.Project = "", ""
		}
		out = append(out, b)
	}
	return out
}

func (m *Module) disk(c *core.Ctx, view string) (diskOut, error) {
	if view == "" {
		view = "disk"
	}
	out := diskOut{For: view, Disks: []Drive{}, Shares: []Share{}, Causes: []Share{}, Work: []Busy{}}
	if !slices.Contains([]string{"disk", "project", "program"}, view) {
		return out, fault.Invalid("for", "Choose disks, projects or programs.")
	}
	r, err := m.fresh()
	if err != nil {
		return out, err
	}
	facts, _ := m.linked(c)
	m.mu.RLock()
	recent := slices.Clone(m.recent)
	out.Waits = Maybe(m.average(meter.PressIO))
	m.mu.RUnlock()
	out.Disks = drives(recent, facts.Disks)
	out.Work = m.working(c)
	out.Slow = float64(out.Waits) >= 20 || !r.Machine.Pressure && slices.ContainsFunc(out.Disks, func(d Drive) bool { return float64(d.Busy) >= 90 && float64(d.Queue) >= 4 })
	units := m.Top(5000, byDisk)
	rate := func(u Use) float64 { return u.Read + u.Write }
	for _, u := range units[:min(len(units), 5)] {
		if rate(u) >= 1<<10 {
			out.Causes = append(out.Causes, Share{ID: u.ID, Name: u.Name, Kind: kindOfUnit(u), Object: unitObject(u), Value: rate(u)})
		}
	}
	switch view {
	case "project":
		out.Shares = divide(units, "project", rate)
	case "program":
		list, _, err := m.scan.Scan()
		if err != nil {
			return out, err
		}
		hidden := false
		for _, p := range list {
			if p.Read < 0 || p.Write < 0 {
				hidden = true
				continue
			}
			if v := p.Read + p.Write; v > 0 {
				out.Shares = append(out.Shares, Share{ID: fmt.Sprint(p.ID), Name: p.Name, Kind: "program", Object: core.Object{Kind: "program", ID: fmt.Sprint(p.ID), Name: p.Name}, Value: v})
			}
		}
		if hidden {
			// The kernel shows this only to the account itself. The values of
			// the services are exact.
			out.Notice, out.Shares = fault.Spec("MON-06-E1"), flatten(divide(units, "project", rate))
		}
		slices.SortFunc(out.Shares, func(a, b Share) int { return int(b.Value - a.Value) })
		out.Shares = out.Shares[:min(len(out.Shares), 40)]
	}
	return out, nil
}

func flatten(l []Share) []Share {
	out := []Share{}
	for _, s := range l {
		for _, p := range s.Parts {
			if p.Kind != "rest" {
				out = append(out, p)
			}
		}
	}
	return out
}

// ---- network -----------------------------------------------------------------------

// Flow is traffic in both directions, in bytes, or bytes per second if live.
type Flow struct {
	In  Maybe `json:"in"`
	Out Maybe `json:"out"`
}

type FlowOf struct {
	Share
	In  float64 `json:"in"`
	Out float64 `json:"out"`
}

type netOut struct {
	Period string          `json:"period"`
	From   string          `json:"from,omitempty"`
	Kinds  map[string]Flow `json:"kinds"`  // internet, private, inside
	Before map[string]Flow `json:"before"` // the same length of time before
	Shares []FlowOf        `json:"shares"`
	// Unassigned is the percentage of the internet and private traffic that
	// belongs to nothing known; null without traffic.
	Unassigned Maybe        `json:"unassigned,omitzero"`
	Notice     *fault.Fault `json:"notice,omitempty"`
	// Estimate is what will have been sent to the internet at the end of this
	// month, null in its first hours.
	Estimate Maybe    `json:"estimate,omitzero"`
	Cost     *Cost    `json:"cost,omitempty"`
	Work     []Busy   `json:"work"`
	Unusual  *Unusual `json:"unusual,omitempty"`
	// Backups of the period, which explain peaks.
	Backups []Mark `json:"backups"`
}

type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// Unusual is a day on which much more was sent than on others.
type Unusual struct {
	Sent  float64 `json:"sent"`
	Usual float64 `json:"usual"`
}

func periodOf(name string, now time.Time) (from time.Time, ok bool) {
	switch name {
	case "day":
		return now.Add(-24 * time.Hour), true
	case "week":
		return now.Add(-7 * 24 * time.Hour), true
	case "month":
		// The bill follows the calendar.
		y, mo, _ := now.UTC().Date()
		return time.Date(y, mo, 1, 0, 0, 0, 0, time.UTC), true
	case "year":
		return now.Add(-365 * 24 * time.Hour), true
	}
	return now, false
}

func (m *Module) network(c *core.Ctx, period string) (netOut, error) {
	if period == "" {
		period = "live"
	}
	out := netOut{Period: period, Kinds: map[string]Flow{}, Before: map[string]Flow{}, Shares: []FlowOf{}, Work: []Busy{}, Backups: []Mark{}, Unassigned: unknownValue, Estimate: unknownValue}
	if !slices.Contains([]string{"live", "day", "week", "month"}, period) {
		return out, fault.Invalid("period", "Choose now, a day, a week or a month.")
	}
	if _, err := m.fresh(); err != nil {
		return out, err
	}
	now := m.now()
	out.Unusual = m.unusualTraffic(c)
	if err := m.estimate(c, &out); err != nil {
		return out, err
	}
	if period == "live" {
		out.Work = m.working(c)
		m.mu.RLock()
		for k, v := range m.cards.now {
			out.Kinds[k] = Flow{Maybe(v[0]), Maybe(v[1])}
		}
		m.mu.RUnlock()
		l := []record{}
		for _, u := range m.Top(5000, byMemory) {
			if u.Net {
				l = append(l, record{Kind: u.Kind, Name: unitName(u), Project: u.Project, Title: u.ProjectName, amounts: amounts{In: u.In, Out: u.Out}})
			}
		}
		out.Shares = flows(l)
	} else {
		from, _ := periodOf(period, now)
		out.From = core.FormatTime(from)
		l, err := m.ledger.read(c, m.k, from, now)
		if err != nil {
			return out, err
		}
		out.Kinds, out.Shares = cardSums(l), flows(l)
		// The month before counts as far as this one has come.
		back := now.Sub(from)
		start := from.Add(-back)
		if period == "month" {
			start = from.AddDate(0, -1, 0)
		}
		b, err := m.ledger.read(c, m.k, start, start.Add(back), kindCard)
		if err != nil {
			return out, err
		}
		out.Before = cardSums(b)
		marks, err := m.marks(c, from, now, 5000)
		if err != nil {
			return out, err
		}
		for _, x := range marks {
			if x.Name == "backup.finished" && len(out.Backups) < 50 {
				out.Backups = append(out.Backups, x)
			}
		}
	}
	m.unassigned(&out)
	return out, nil
}

func cardSums(l []record) map[string]Flow {
	out := map[string]Flow{}
	for _, r := range l {
		if r.Kind == kindCard {
			f := out[r.Name]
			out[r.Name] = Flow{f.In + Maybe(r.In), f.Out + Maybe(r.Out)}
		}
	}
	return out
}

// flows sums up by project, with the units inside.
func flows(l []record) []FlowOf {
	type part struct{ kind, name string }
	by, parts := map[string]*FlowOf{}, map[string]map[part]float64{}
	for _, r := range l {
		if r.Kind == kindCard || r.Kind == kindServer || r.In+r.Out <= 0 {
			continue
		}
		f := by[r.Project]
		if f == nil {
			f = &FlowOf{Share: Share{ID: r.Project, Name: r.Title, Kind: "project", Object: core.Object{Kind: "project", ID: r.Project, Name: r.Title, Project: r.Project}}}
			if r.Project == "" {
				f.Share = Share{Kind: "none"}
			}
			by[r.Project], parts[r.Project] = f, map[part]float64{}
		}
		f.In, f.Out, f.Value = f.In+r.In, f.Out+r.Out, f.Value+r.In+r.Out
		parts[r.Project][part{r.Kind, r.Name}] += r.In + r.Out
	}
	out := []FlowOf{}
	for id, f := range by {
		for p, v := range parts[id] {
			f.Parts = append(f.Parts, Share{ID: p.kind + "/" + p.name, Name: p.name, Kind: p.kind, Object: core.Object{Kind: p.kind, ID: p.name, Name: p.name, Project: id}, Value: v})
		}
		slices.SortFunc(f.Parts, func(a, b Share) int { return int(b.Value - a.Value) })
		f.Parts = f.Parts[:min(len(f.Parts), 8)]
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b FlowOf) int { return int(b.Value - a.Value) })
	return out
}

// unassigned compares the cards with what is known of services and
// containers. Traffic between two programs of this server passes no card that
// leads outside, so the units may have more than the cards; then nothing is
// claimed to be missing.
func (m *Module) unassigned(o *netOut) {
	var cards, units float64
	for k, f := range o.Kinds {
		if k != meter.Inside {
			cards += float64(f.In) + float64(f.Out)
		}
	}
	for _, s := range o.Shares {
		if s.ID != "" {
			units += s.Value
		}
	}
	if cards <= 0 {
		return
	}
	p := min(max(100*(1-units/cards), 0), 100)
	o.Unassigned = Maybe(p)
	if p >= 1 {
		f := fault.Spec("MON-07-E1").With("percent", math.Round(p))
		f.Message = fmt.Sprintf("%.0f percent of the traffic could not be assigned.", p)
		o.Notice = f
	}
}

func (m *Module) estimate(ctx context.Context, o *netOut) error {
	now := m.now()
	from, _ := periodOf("month", now)
	l, err := m.ledger.read(ctx, m.k, from, now, kindCard)
	if err != nil {
		return err
	}
	var sent, secs float64
	for _, r := range l {
		if r.Name == meter.Internet {
			sent, secs = sent+r.Out, secs+r.Secs
		}
	}
	if secs < 24*3600 {
		return nil // a day decides too little about a month
	}
	// Times in which nothing was measured are taken as usual ones.
	whole := sent + sent/secs*from.AddDate(0, 1, 0).Sub(now).Seconds()
	o.Estimate = Maybe(whole)
	if f, ok := m.linked(ctx); ok && f.PerGB != nil {
		o.Cost = &Cost{Amount: math.Round(max(0, whole/1e9-f.FreeGB)**f.PerGB*100) / 100, Currency: f.Currency}
	}
	return nil
}

const (
	muchMore = 5
	muchSent = 1 << 30
)

// unusualTraffic compares the last 24 hours with the days before.
func (m *Module) unusualTraffic(ctx context.Context) *Unusual {
	now := m.now()
	l, err := m.ledger.read(ctx, m.k, now.Add(-29*24*time.Hour), now, kindCard)
	if err != nil {
		return nil
	}
	days := make([]float64, 29)
	seen := make([]bool, 29)
	for _, r := range l {
		if r.Name != meter.Internet {
			continue
		}
		if i := int((now.Unix() - r.At) / daily); i >= 0 && i < len(days) {
			days[i] += r.Out
			seen[i] = true
		}
	}
	usual := []float64{}
	for i := 1; i < len(days); i++ {
		if seen[i] {
			usual = append(usual, days[i])
		}
	}
	if len(usual) < 7 {
		return nil
	}
	slices.Sort(usual)
	mid := usual[len(usual)/2]
	if days[0] < muchSent || days[0] < muchMore*mid {
		return nil
	}
	return &Unusual{Sent: days[0], Usual: mid}
}

// UnusualTraffic is what the Security Center asks for (MON-07): much more was
// sent within a day than usual. ok is false if all is as always or too little
// is known.
func (m *Module) UnusualTraffic(ctx context.Context) (sent, usual float64, ok bool) {
	if u := m.unusualTraffic(ctx); u != nil {
		return u.Sent, u.Usual, true
	}
	return 0, 0, false
}
