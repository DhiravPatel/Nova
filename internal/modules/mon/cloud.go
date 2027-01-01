package mon

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// burst is a kind of machine whose processor may only be used fully for a
// while. Base is the use in percent of all cores that it may always have, Full
// the largest allowance in minutes of one core at full speed. The numbers are
// those of the providers' own tables.
type burst struct{ Base, Full float64 }

var families = []struct {
	name *regexp.Regexp
	// unlimited: this family goes on at full speed for money unless somebody
	// has chosen otherwise.
	unlimited bool
	sizes     map[string]burst
}{
	{regexp.MustCompile(`^t2\.(\w+)$`), false, map[string]burst{"nano": {5, 72}, "micro": {10, 144}, "small": {20, 288}, "medium": {20, 576}, "large": {30, 864}, "xlarge": {22.5, 1296}, "2xlarge": {16.95, 1958.4}}},
	{regexp.MustCompile(`^t(?:3|3a|4g)\.(\w+)$`), true, map[string]burst{"nano": {5, 144}, "micro": {10, 288}, "small": {20, 576}, "medium": {20, 576}, "large": {30, 864}, "xlarge": {40, 2304}, "2xlarge": {40, 4608}}},
}

// clouds are recognised by how the machine describes itself.
var clouds = []struct{ find, name string }{
	{"amazon ec2", "Amazon Web Services"}, {"google", "Google Cloud"}, {"microsoft corporation", "Microsoft Azure"}, {"digitalocean", "DigitalOcean"}, {"hetzner", "Hetzner"},
	{"scaleway", "Scaleway"}, {"vultr", "Vultr"}, {"akamai", "Akamai"}, {"linode", "Akamai"}, {"openstack", "OpenStack"}, {"alibaba cloud", "Alibaba Cloud"}, {"oraclecloud", "Oracle Cloud"}, {"upcloud", "UpCloud"}, {"exoscale", "Exoscale"}, {"ovh", "OVHcloud"},
}

func cloudOf(h meter.Hardware) string {
	s := strings.ToLower(h.Vendor + " " + h.Product)
	for _, c := range clouds {
		if strings.Contains(s, c.find) {
			return c.name
		}
	}
	return ""
}

func burstOf(kind string) (b burst, unlimited, ok bool) {
	for _, f := range families {
		if x := f.name.FindStringSubmatch(kind); x != nil {
			b, ok = f.sizes[x[1]]
			return b, f.unlimited, ok
		}
	}
	return b, false, false
}

// replay follows the allowance through the measured use. It begins empty, as
// a machine does that has just started, so an early estimate is careful.
// Values come in order; gaps count as base use.
func replay(b burst, cores int, p []history.Point, left float64) float64 {
	for i, x := range p {
		mins := 1.0
		if i > 0 {
			mins = min(float64(x.At-p[i-1].At)/60_000, 60)
		}
		if math.IsNaN(x.Avg) {
			continue
		}
		left = min(max(left+mins*float64(cores)*(b.Base-x.Avg)/100, 0), b.Full)
	}
	return left
}

// Brake is a limit of the provider that works right now.
type Brake struct {
	Kind  string `json:"kind"` // processor, stolen, disk or network
	Value Maybe  `json:"value,omitzero"`
	Since string `json:"since"`
	// Until is when it is expected to end, if that can be told.
	Until string `json:"until,omitempty"`
	Sure  bool   `json:"sure"`
}

// Warning is when to be told about the allowance.
type CloudWarn struct {
	Unit  string  `json:"unit"` // minutes or percent
	Value float64 `json:"value"`
}

type cloudOut struct {
	// Shown is false if this machine has no allowance and nothing brakes it.
	Shown     bool   `json:"shown"`
	Provider  string `json:"provider"`
	Machine   string `json:"machine"`
	Allowance bool   `json:"allowance"`
	Base      Maybe  `json:"base,omitzero"` // percent of the processor that is always there
	// Credit is the rest in percent, Left the minutes until the brake at the
	// present use (null if it does not shrink).
	Credit    Maybe        `json:"credit,omitzero"`
	Left      Maybe        `json:"leftMinutes,omitzero"`
	At        string       `json:"brakeAt,omitempty"`
	Estimated bool         `json:"estimated"`
	Unlimited bool         `json:"unlimited"` // more use costs money
	Maybe     bool         `json:"maybeUnlimited"`
	Stolen    Maybe        `json:"stolen,omitzero"`
	Brakes    []Brake      `json:"brakes"`
	Warn      CloudWarn    `json:"warn"`
	Quiet     *int         `json:"quietHour,omitempty"` // in which hour (UTC) the machine has most to spare
	Notice    *fault.Fault `json:"notice,omitempty"`
}

type cloud struct {
	mu       sync.Mutex
	out      cloudOut
	warn     CloudWarn
	left     float64 // minutes of one core
	began    bool
	lastAt   time.Time
	brakes   map[string]time.Time // since when, by kind
	told     map[string]bool
	trouble  *Trouble
	quietAt  time.Time
	quietFor *int
}

func (m *Module) registerCloud() {
	core.Handle(m.k, core.Action{Name: "mon.cloud", Feature: "MON-09"}, func(c *core.Ctx, _ struct{}) (cloudOut, error) {
		if _, err := m.fresh(); err != nil {
			return cloudOut{Brakes: []Brake{}}, err
		}
		m.cloud.mu.Lock()
		empty := m.cloud.out.Brakes == nil
		m.cloud.mu.Unlock()
		if empty {
			m.lookAtCloud(c)
		}
		m.cloud.mu.Lock()
		defer m.cloud.mu.Unlock()
		o := m.cloud.out
		o.Brakes = slices.Clone(o.Brakes)
		return o, nil
	})
	core.Handle(m.k, core.Action{Name: "mon.cloud.warn", Feature: "MON-09", Permission: "alerts.manage", Risk: core.Change}, func(c *core.Ctx, in CloudWarn) (CloudWarn, error) {
		if in.Unit != "minutes" && in.Unit != "percent" {
			return in, fault.Invalid("unit", "Choose minutes or percent.")
		}
		if most := map[string]float64{"minutes": 24 * 60, "percent": 90}[in.Unit]; !(in.Value >= 1 && in.Value <= most) {
			return in, fault.Invalid("value", "Choose 1 to 1440 minutes, or 1 to 90 percent.")
		}
		b, err := json.Marshal(in)
		if err != nil {
			return in, err
		}
		if _, err := m.k.Volatile.Exec(c, `INSERT INTO mon_state VALUES ('cloud-warn',?) ON CONFLICT DO UPDATE SET value=excluded.value`, string(b)); err != nil {
			return in, err
		}
		c.Note("unit", in.Unit)
		c.Note("value", in.Value)
		m.cloud.mu.Lock()
		m.cloud.warn = in
		m.cloud.mu.Unlock()
		m.lookAtCloud(c)
		return in, nil
	})
}

func (m *Module) loadCloud(ctx context.Context) {
	m.cloud.warn = CloudWarn{"minutes", 30}
	var s string
	if m.k.Volatile.Read().QueryRowContext(ctx, `SELECT value FROM mon_state WHERE key='cloud-warn'`).Scan(&s) == nil {
		var w CloudWarn
		if json.Unmarshal([]byte(s), &w) == nil && w.Value > 0 {
			m.cloud.warn = w
		}
	}
}

// lookAtCloud runs once a minute.
func (m *Module) lookAtCloud(ctx context.Context) {
	r, ok := m.Now()
	if !ok {
		return
	}
	now := m.now()
	h := m.src.Hardware()
	facts, linked := m.linked(ctx)
	o := cloudOut{Provider: cloudOf(h), Machine: h.Product, Brakes: []Brake{}, Base: unknownValue, Credit: unknownValue, Left: unknownValue}
	if linked {
		o.Provider, o.Machine = facts.Provider, facts.Kind
	}
	m.mu.RLock()
	cpu, steal, waits := m.average(meter.CPU), m.average(meter.CPUSteal), m.average(meter.PressCPU)
	recent := slices.Clone(m.recent)
	m.mu.RUnlock()
	o.Stolen = Maybe(steal)
	b, unlimited, known := burstOf(o.Machine)
	if known && o.Provider == "" {
		known = false // a name alone proves nothing
	}
	l := &m.cloud
	l.mu.Lock()
	began, last, left := l.began, l.lastAt, l.left
	l.mu.Unlock()
	found := map[string]Brake{}
	if known {
		o.Allowance, o.Base = true, Maybe(b.Base)
		cores := r.Machine.Cores
		if m.store != nil {
			from := last
			if !began {
				from, left = now.Add(-24*time.Hour), 0
			}
			if s, err := m.store.Query([]string{meter.CPU}, from, now, int(now.Sub(from)/time.Minute)+1); err == nil {
				left = replay(b, cores, s.Points[meter.CPU], left)
			}
		}
		if linked && facts.Credit != nil {
			left = b.Full * *facts.Credit / 100
		} else {
			o.Estimated = true
			o.Notice = fault.Spec("MON-09-E1").WithStatus(200)
		}
		o.Credit = Maybe(100 * left / b.Full)
		o.Unlimited = linked && facts.Unlimited
		o.Maybe = !linked && unlimited
		if shrink := float64(cores) * (cpu - b.Base) / 100; shrink > 0.01 {
			o.Left = Maybe(left / shrink)
			o.At = core.FormatTime(now.Add(time.Duration(left / shrink * float64(time.Minute))))
		}
		// The brake itself: the use lies flat at the base while work waits.
		if !o.Unlimited && waits >= 25 && cpu <= b.Base*1.15 && cpu >= b.Base*0.7 {
			if o.Estimated {
				left = 0
				o.Credit = 0
			}
			found["processor"] = Brake{Kind: "processor", Value: Maybe(b.Base), Sure: linked}
		}
	}
	if steal >= 10 {
		found["stolen"] = Brake{Kind: "stolen", Value: Maybe(steal), Sure: true}
	}
	for _, d := range drives(recent, facts.Disks) {
		if d.Brake != "" {
			found["disk"] = Brake{Kind: "disk", Value: d.At, Sure: d.Sure}
		}
	}
	if at, ok := netPlateau(recent); ok {
		found["network"] = Brake{Kind: "network", Value: Maybe(at)}
	}
	o.Shown = o.Allowance || o.Provider != "" && len(found) > 0 || steal >= 10
	if known {
		o.Quiet = m.quietHour(now)
	}

	l.mu.Lock()
	if l.brakes == nil {
		l.brakes, l.told = map[string]time.Time{}, map[string]bool{}
	}
	l.began, l.lastAt, l.left = true, now, left
	announce := []Brake{}
	for _, kind := range []string{"processor", "stolen", "disk", "network"} {
		x, on := found[kind]
		if !on {
			delete(l.brakes, kind)
			delete(l.told, kind)
			continue
		}
		if l.brakes[kind].IsZero() {
			l.brakes[kind] = now
		}
		x.Since = core.FormatTime(l.brakes[kind])
		if kind == "processor" && !o.Unlimited {
			// It ends for the work at hand when enough was saved for an hour
			// at full speed; that is a sum and not a promise of the provider.
			if gain := float64(r.Machine.Cores) * b.Base / 100; gain > 0 {
				x.Until = core.FormatTime(now.Add(time.Duration(min(60*float64(r.Machine.Cores), b.Full/4) / gain * float64(time.Minute))))
			}
		}
		o.Brakes = append(o.Brakes, x)
		// One minute is a hiccup, two are a limit.
		if !l.told[kind] && now.Sub(l.brakes[kind]) >= time.Minute && (o.Provider != "" || kind == "stolen") {
			l.told[kind] = true
			announce = append(announce, x)
		}
	}
	o.Warn = l.warn
	before := l.trouble
	l.trouble = nil
	if known && !o.Unlimited {
		low := l.warn.Unit == "percent" && float64(o.Credit) <= l.warn.Value && cpu > b.Base || l.warn.Unit == "minutes" && float64(o.Left) <= l.warn.Value
		// A machine that has just been measured for the first time begins with
		// an empty allowance only in our books.
		if low && (!o.Estimated || m.measuredFor(now) >= 24*time.Hour) || slices.ContainsFunc(o.Brakes, func(x Brake) bool { return x.Kind == "processor" }) {
			since := now
			if before != nil {
				since = before.Since
			}
			v := float64(o.Left)
			if math.IsNaN(v) {
				v = 0
			}
			detail := ""
			if o.Estimated {
				detail = "This is estimated from the measured use, because the provider is not linked."
			}
			l.trouble = &Trouble{Rule: "burst-allowance-nearly-used-up", Object: core.Object{Kind: "server", ID: "server"}, Value: math.Round(v), Detail: detail, Since: since}
		}
	}
	l.out = o
	l.mu.Unlock()
	for _, x := range announce {
		m.k.Emit("cloud.throttled", core.Object{Kind: "server", ID: "server", Name: "server"}, core.Data{"limit": x.Kind, "to": x.Kind, "end": x.Until, "sure": x.Sure})
	}
}

func (m *Module) measuredFor(now time.Time) time.Duration {
	if m.store == nil {
		return 0
	}
	if b := m.store.Began(); !b.IsZero() {
		return now.Sub(b)
	}
	return 0
}

// netPlateau finds sending at one unchanging height of at least 12 MB/s (100
// Mbit). Downloads do that by themselves when the other side is slow, so this
// is only ever shown as a suspicion.
func netPlateau(recent []meter.Sample) (float64, bool) {
	v := make([]float64, 0, len(recent))
	for _, s := range recent {
		if s.Span > 0 {
			v = append(v, s.Get(meter.NetOut))
		}
	}
	at, ok := flat(v)
	return at, ok && at >= 12e6
}

// quietHour is the hour of the day in which the processor had least to do in
// the last week, for moving heavy jobs. Asked once a day.
func (m *Module) quietHour(now time.Time) *int {
	l := &m.cloud
	l.mu.Lock()
	at, have := l.quietAt, l.quietFor
	l.mu.Unlock()
	if !at.IsZero() && now.Sub(at) < 24*time.Hour {
		return have
	}
	have = nil
	if m.store != nil && m.measuredFor(now) >= 3*24*time.Hour {
		if s, err := m.store.Query([]string{meter.CPU}, now.Add(-7*24*time.Hour), now, 7*24); err == nil {
			var sum, n [24]float64
			for _, p := range s.Points[meter.CPU] {
				h := p.At / 3_600_000 % 24
				sum[h], n[h] = sum[h]+p.Avg, n[h]+1
			}
			best := -1
			for h := range 24 {
				if n[h] >= 2 && (best < 0 || sum[h]/n[h] < sum[best]/n[best]) {
					best = h
				}
			}
			if best >= 0 {
				have = &best
			}
		}
	}
	l.mu.Lock()
	l.quietAt, l.quietFor = now, have
	l.mu.Unlock()
	return have
}

func (m *Module) cloudTrouble() []Trouble {
	m.cloud.mu.Lock()
	defer m.cloud.mu.Unlock()
	if m.cloud.trouble == nil {
		return nil
	}
	return []Trouble{*m.cloud.trouble}
}
