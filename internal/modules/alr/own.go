package alr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
)

// Conditions of an own rule (ALR-02).
const (
	above    = "above"
	below    = "below"
	unusual  = "unusual"
	missing  = "missing"
	onEvent  = "event"
	mostOwn  = 100
	tooOften = 30 // more alerts in a month than this only annoy
)

// Own is a rule that a person has written.
type Own struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Condition string `json:"condition"`
	// Value is the name of a curve, or of an event. A curve of a container or
	// service carries its name and not the number of one instance, so the rule
	// goes on when it is made anew.
	Value string `json:"value"`
	// Match limits an event to one object with this name.
	Match string `json:"match,omitempty"`
	// Search is what a rule about the logs looks for. Threshold is then the
	// number of entries within ForSeconds.
	Search *logs.Wanted `json:"search,omitempty"`
	// Threshold in the unit of the curve; for unusual ones in percent above
	// what this hour of the week usually shows.
	Threshold float64 `json:"threshold"`
	// Margin is the distance back to good, so that a value at the limit does
	// not ring again and again.
	Margin     float64 `json:"margin"`
	ForSeconds int     `json:"forSeconds"`
	Severity   string  `json:"severity"`
	// Missing says what it means when there is no value: quiet or alert. It is
	// asked, because both can be right.
	Missing     string   `json:"missing"`
	Explanation string   `json:"explanation"`
	First       string   `json:"first"`
	People      []string `json:"people"`   // empty: everybody who may see alerts there
	Channels    []string `json:"channels"` // ways outside; empty: only the desktop
	On          bool     `json:"on"`
	// Filled in by NOVA.
	Title   string      `json:"title"`
	Unit    string      `json:"unit"`
	Object  core.Object `json:"object"`
	Need    string      `json:"need,omitempty"`
	Version int         `json:"version"`
	At      string      `json:"at"`
	By      string      `json:"by"`
}

// curves is what own rules need from the System Monitor.
type curves interface {
	Curves() []mon.Curve
	Value(name string) (float64, mon.Known)
	Usual(name string) (float64, bool)
	Past(ctx context.Context, name string, from, to time.Time, points int) ([]history.Point, error)
	Events() map[string]string
	Times(ctx context.Context, event, object string, from time.Time) ([]time.Time, error)
}

func (m *Module) curves() (curves, bool) { c, ok := m.mon.(curves); return c, ok }

func (o *Own) rule() *Rule {
	r := &Rule{ID: o.ID, Name: o.Name, Module: "ALR", Severity: o.Severity, First: o.First, Unit: o.Unit, Own: o}
	if o.Condition == onEvent {
		r.Life = time.Hour
	}
	r.Title = func(at core.Object, v float64) string {
		switch {
		case o.Condition == onLog:
			return o.logTitle(v)
		case o.Condition == onEvent:
			return fmt.Sprintf("%s: %s", o.Name, strings.TrimSpace(o.Title+" "+at.Name))
		case math.IsNaN(v) || o.Condition == missing || v == gone:
			return fmt.Sprintf("%s: %s is missing.", o.Name, o.Title)
		}
		return fmt.Sprintf("%s: %s is %s.", o.Name, o.Title, amount(v, o.Unit))
	}
	return r
}

// gone marks a missing value, because NaN cannot be written as JSON.
const gone = -math.MaxFloat64

func amount(v float64, unit string) string {
	size := func(v float64) string {
		for _, u := range []string{"bytes", "KiB", "MiB", "GiB"} {
			if math.Abs(v) < 1024 {
				return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + u
			}
			v /= 1024
		}
		return fmt.Sprintf("%.1f TiB", v)
	}
	switch unit {
	case "percent":
		return percent(v)
	case "bytes":
		return size(v)
	case "bytes/s":
		return size(v) + " per second"
	case "ms":
		return fmt.Sprintf("%.0f ms", v)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.2f", v), ".00")
}

// ownConditions judges the own rules about values. The lock is held.
func (m *Module) ownConditions(unknown map[string]bool) (list []Condition) {
	x, ok := m.curves()
	for id, r := range m.own {
		o := r.Own
		if !o.On || o.Condition == onEvent {
			continue
		}
		if o.Condition == onLog {
			if c, broken := m.onLogs(o, unknown); broken {
				list = append(list, c)
			}
			continue
		}
		if !ok {
			unknown[id] = true
			continue
		}
		at := o.Object
		v, known := x.Value(o.Value)
		switch known {
		case mon.NotKnown:
			unknown[id] = true
			continue
		case mon.Missing:
			if o.Condition == missing || o.Missing == "alert" {
				list = append(list, Condition{Rule: id, Object: at, Value: gone, Detail: o.Explanation})
			}
			continue
		}
		if o.Condition == missing {
			continue
		}
		limit, have := o.Threshold, true
		if o.Condition == unusual {
			u, ok := x.Usual(o.Value)
			limit, have = u*(1+o.Threshold/100), ok
		}
		if !have {
			unknown[id] = true
			continue
		}
		k := key(id, at)
		held := m.pending[k] != nil || m.live[k] != nil && m.live[k].active()
		if o.broken(v, limit, held) {
			list = append(list, Condition{Rule: id, Object: at, Value: v, Detail: o.Explanation})
		}
	}
	return list
}

func (o *Own) broken(v, limit float64, held bool) bool {
	if held {
		if o.Condition == below {
			limit += o.Margin
		} else {
			limit -= o.Margin
		}
	}
	if o.Condition == below {
		return v < limit
	}
	return v > limit
}

// listenOwn lets own rules hear events.
func (m *Module) listenOwn() {
	m.k.On("*", func(_ context.Context, e core.Event) {
		if e.Person != "" || strings.HasPrefix(e.Name, "alert.") || strings.HasPrefix(e.Name, "notification.") {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for id, r := range m.own {
			if o := r.Own; o.On && o.Condition == onEvent && o.Value == e.Name && (o.Match == "" || o.Match == e.Object.Name) {
				m.hold(id, e.Object, 0, o.Explanation, o.Need)
			}
		}
	})
}

func (m *Module) loadOwn(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT info, removed FROM alr_own WHERE (id, version) IN (SELECT id, max(version) FROM alr_own GROUP BY id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m.own = map[string]*Rule{}
	for rows.Next() {
		var s string
		var removed bool
		if err := rows.Scan(&s, &removed); err != nil {
			return err
		}
		o := &Own{}
		if err := json.Unmarshal([]byte(s), o); err != nil {
			return err
		}
		if !removed {
			m.own[o.ID] = o.rule()
		}
	}
	return rows.Err()
}

func words(s string, least, most int) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	return s, n >= least && n <= most && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\n' })
}

// check looks at a wish and fills in what NOVA knows. It also decides whether
// the person may write this rule: a rule about one project needs the right
// there, everything else the right on the whole server.
func (m *Module) check(c *core.Ctx, o *Own) error {
	if !slices.Contains([]string{above, below, unusual, missing, onEvent, onLog}, o.Condition) {
		return fault.Invalid("condition", "Choose above, below, unusual, missing, an event or entries in the logs.")
	}
	x, ok := m.curves()
	if !ok && o.Condition != onLog {
		return fault.Unavailable("The System Monitor")
	}
	if o.ForSeconds < 0 || o.ForSeconds > 86_400 {
		return fault.Invalid("forSeconds", "Choose between 0 seconds and 24 hours.")
	}
	if severityRank(o.Severity) == 0 {
		return fault.Invalid("severity", "Choose notice, warning or critical.")
	}
	for _, v := range []float64{o.Threshold, o.Margin} {
		if math.IsNaN(v) || math.Abs(v) > 1e15 {
			return fault.Invalid("threshold", "This is not a usable number.")
		}
	}
	if o.Margin < 0 {
		return fault.Invalid("margin", "Enter 0 or more.")
	}
	o.Match, _ = words(o.Match, 0, 200)
	if o.Condition == onLog {
		if err := m.checkSearch(c, o); err != nil {
			return err
		}
	} else if o.Search = nil; o.Condition == onEvent {
		need, ok := x.Events()[o.Value]
		if !ok {
			return fault.Invalid("value", "NOVA has no such event for rules.")
		}
		if !c.MayAll(need) {
			return fault.New(403, "NO-PERMISSION", "You may not see this event, so you cannot write a rule about it.", "Ask an administrator.")
		}
		o.Need, o.Title, o.Unit, o.ForSeconds, o.Object, o.Missing = need, eventName(o.Value), "", 0, core.Object{}, "quiet"
	} else {
		i := slices.IndexFunc(x.Curves(), func(v mon.Curve) bool { return v.Name == o.Value })
		// A value of a project that this person may not see does not exist for them.
		if i >= 0 && x.Curves()[i].Object.Project != "" && !c.MayIn("alerts.manage", x.Curves()[i].Object.Project) {
			return fault.Invalid("value", "This value does not exist.")
		}
		if i < 0 {
			if old := m.ownOf(o.ID); old == nil || old.Value != o.Value || !m.mayOwn(c, old) { // one that is missing now may be kept
				return fault.Invalid("value", "This value does not exist.")
			} else {
				o.Title, o.Unit, o.Object = old.Title, old.Unit, old.Object
			}
		} else {
			v := x.Curves()[i]
			o.Title, o.Unit, o.Object = v.Title, v.Unit, v.Object
		}
		o.Need, o.Match = "", ""
		if o.Condition == missing {
			o.Missing = "alert"
		}
		if o.Missing != "quiet" && o.Missing != "alert" {
			return fault.Invalid("missing", "Say whether it means trouble when there is no value.")
		}
		if o.Condition == unusual && (o.Threshold < 5 || o.Threshold > 10_000) {
			return fault.Invalid("threshold", "Enter between 5 and 10,000 percent above the usual value.")
		}
	}
	if !m.mayOwn(c, o) {
		return fault.New(403, "NO-PERMISSION", "You may only write rules about your projects.", "Choose a value of one of your projects, or ask an administrator.")
	}
	return nil
}

func (m *Module) mayOwn(c *core.Ctx, o *Own) bool {
	if o.Object.Project != "" {
		return c.MayIn("alerts.manage", o.Object.Project)
	}
	return c.MayAll("alerts.manage")
}

func (m *Module) ownOf(id string) *Own {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.own[id]; r != nil {
		x := *r.Own
		return &x
	}
	return nil
}

func eventName(s string) string {
	a, b, _ := strings.Cut(s, ".")
	return title(strings.ReplaceAll(a, "-", " ")) + " " + strings.ReplaceAll(b, "-", " ")
}

// words that a rule cannot do without.
func (m *Module) checkWords(c *core.Ctx, o *Own) error {
	var ok bool
	if o.Name, ok = words(o.Name, 1, 100); !ok || strings.Contains(o.Name, "\n") {
		return fault.Invalid("name", "Give the rule a name with at most 100 characters.")
	}
	if o.First, ok = words(o.First, 5, 300); !ok {
		return fault.Invalid("first", "Say what the person should do first. A message without that only makes helpless.")
	}
	o.First = strings.TrimRight(oneLine(o.First), ". ")
	if o.Explanation, ok = words(o.Explanation, 0, 500); !ok {
		return fault.Invalid("explanation", "Write at most 500 characters.")
	}
	o.Explanation = oneLine(o.Explanation)
	if len(o.People) > 50 || len(o.Channels) > 20 {
		return fault.Invalid("people", "Choose fewer recipients.")
	}
	if o.People == nil {
		o.People = []string{}
	}
	if o.Channels == nil {
		o.Channels = []string{}
	}
	people, err := dsk.People(c, m.k)
	if err != nil {
		return err
	}
	at := core.Object{Kind: "alert", Project: o.Object.Project}
	for _, id := range o.People {
		if !slices.ContainsFunc(people, func(p *core.Person) bool { return p.ID == id && m.k.Decide(p, "alerts.read", at).Allowed }) {
			return fault.Invalid("people", "One of these people does not exist or may not see this alert.")
		}
	}
	chs, err := m.channels(c, `WHERE removed_at='' AND proven_at<>''`)
	if err != nil {
		return err
	}
	for _, id := range o.Channels {
		if !slices.ContainsFunc(chs, func(ch *Channel) bool { return ch.ID == id }) {
			return fault.Invalid("channels", "One of these channels does not exist or is not proven.")
		}
	}
	if o.Severity == Critical && len(o.Channels) == 0 {
		return fault.Invalid("channels", "A critical rule needs at least one way that reaches people away from the desktop.")
	}
	return nil
}

// Firing is a time in which the rule would have spoken.
type Firing struct {
	From  string  `json:"from"`
	Until string  `json:"until"`
	Worst float64 `json:"worst"`
}

type preview struct {
	Since   string       `json:"since"` // how far the past reaches
	Times   int          `json:"times"`
	TotalMs int64        `json:"totalMs"`
	Firings []Firing     `json:"firings"`
	Curve   [][2]float64 `json:"curve"` // time in milliseconds and value
	Limit   *float64     `json:"limit,omitempty"`
	Gaps    bool         `json:"gaps"` // the value exists only sometimes
	Notice  *fault.Fault `json:"notice,omitempty"`
	Better  *float64     `json:"better,omitempty"`
	Now     *float64     `json:"now,omitempty"`
}

const back = 30 * 24 * time.Hour

// past applies a rule to the last thirty days.
func (m *Module) past(c *core.Ctx, o *Own) (preview, error) {
	if o.Condition == onLog {
		return m.pastLogs(c, o)
	}
	ctx := c.Context
	out := preview{Firings: []Firing{}, Curve: [][2]float64{}}
	x, ok := m.curves()
	if !ok {
		return out, fault.Unavailable("The System Monitor")
	}
	now := m.now()
	from := now.Add(-back)
	if o.Condition == onEvent {
		l, err := x.Times(ctx, o.Value, o.Match, from)
		if err != nil {
			return out, err
		}
		out.Since = core.FormatTime(from)
		var last time.Time
		for _, t := range l { // within an hour they are one alert
			if last.IsZero() || t.Sub(last) > time.Hour {
				out.Firings = append(out.Firings, Firing{From: core.FormatTime(t), Until: core.FormatTime(t)})
			}
			last = t
		}
		out.Times = len(out.Firings)
		m.tooOften(o, &out, nil)
		return out, nil
	}
	p, err := x.Past(ctx, o.Value, from, now, 2880)
	if err != nil {
		return out, err
	}
	if v, k := x.Value(o.Value); k == mon.Here {
		out.Now = &v
	}
	if len(p) == 0 {
		out.Since = core.FormatTime(now)
		return out, nil
	}
	out.Since = core.FormatTime(time.UnixMilli(p[0].At))
	step := int64(time.Minute / time.Millisecond)
	for i := 1; i < len(p); i++ { // the usual distance; gaps are larger
		if d := p[i].At - p[i-1].At; i == 1 || d < step {
			step = d
		}
	}
	for i := 1; i < len(p); i++ {
		out.Gaps = out.Gaps || p[i].At-p[i-1].At > 3*step
	}
	out.Firings, out.TotalMs = o.simulate(p, step, o.Threshold)
	out.Times = len(out.Firings)
	if o.Condition != unusual && o.Condition != missing {
		t := o.Threshold
		out.Limit = &t
	}
	m.tooOften(o, &out, func(t float64) int { l, _ := o.simulate(p, step, t); return len(l) })
	if out.Notice != nil && out.Better == nil && (o.Condition == above || o.Condition == below) {
		if b, ok := o.better(p, step); ok {
			out.Better = &b
		}
	}
	every := max(1, len(p)/600)
	for i := 0; i < len(p); i += every {
		best := o.of(p[i], step)
		for _, q := range p[i:min(len(p), i+every)] { // a peak stays visible
			if v := o.of(q, step); o.Condition == below && v < best || o.Condition != below && v > best {
				best = v
			}
		}
		out.Curve = append(out.Curve, [2]float64{float64(p[i].At), best})
	}
	if len(out.Firings) > 100 {
		out.Firings = out.Firings[len(out.Firings)-100:]
	}
	return out, nil
}

func (m *Module) tooOften(o *Own, out *preview, _ func(float64) int) {
	if out.Times <= tooOften {
		return
	}
	f := fault.Spec("ALR-02-E1").With("times", out.Times)
	f.Message = fmt.Sprintf("This rule would have fired %d times last month.", out.Times)
	out.Notice = f
	if o.Condition == unusual {
		b := o.Threshold * 2
		out.Better = &b
	}
}

// of is the value of a stored moment that counts for the rule. When the time
// of the rule is longer than the moment, its average decides, or a single peak
// would count for the whole moment.
func (o *Own) of(p history.Point, step int64) float64 {
	if int64(o.ForSeconds)*1000 >= step && step > 0 || o.Condition == unusual {
		return p.Avg
	}
	if o.Condition == below {
		return p.Min
	}
	return p.Max
}

// simulate finds the times in which the rule would have spoken.
func (o *Own) simulate(p []history.Point, step int64, threshold float64) (out []Firing, total int64) {
	out = []Firing{}
	hold := int64(o.ForSeconds) * 1000
	usual := map[int64][]history.Point{}
	if o.Condition == unusual {
		for _, q := range p {
			h := q.At / 3_600_000 % 168
			usual[h] = append(usual[h], q)
		}
	}
	var begin, last int64
	open, pending := false, false
	var worst float64
	end := func(at int64) {
		if open {
			out[len(out)-1].Until = core.FormatTime(time.UnixMilli(at))
			out[len(out)-1].Worst = worst
			total += at - begin
		}
		open, pending = false, false
	}
	for i, q := range p {
		if i > 0 && q.At-last > 3*step {
			// A gap: nobody knows, unless missing means trouble.
			end(last)
			if (o.Condition == missing || o.Missing == "alert") && q.At-last-step >= hold {
				out = append(out, Firing{From: core.FormatTime(time.UnixMilli(last + step + hold)), Until: core.FormatTime(time.UnixMilli(q.At))})
				total += q.At - last - step
			}
		}
		last = q.At
		if o.Condition == missing {
			continue
		}
		v, limit := o.of(q, step), threshold
		if o.Condition == unusual {
			u, n := 0.0, 0
			for _, r := range usual[q.At/3_600_000%168] {
				if d := q.At - r.At; d > 3*86_400_000 {
					u, n = max(u, r.Avg), n+1
				}
			}
			if n == 0 {
				end(q.At)
				continue
			}
			limit = u * (1 + threshold/100)
		}
		if !o.broken(v, limit, open || pending) {
			end(q.At)
			continue
		}
		if !pending && !open {
			pending, begin, worst = true, q.At, v
		}
		if o.Condition == below {
			worst = min(worst, v)
		} else {
			worst = max(worst, v)
		}
		if !open && q.At+step-begin >= hold {
			open = true
			out = append(out, Firing{From: core.FormatTime(time.UnixMilli(begin + hold)), Until: core.FormatTime(time.UnixMilli(q.At))})
		}
	}
	end(last)
	return out, total
}

// better looks for the closest threshold that would have spoken at most once
// a week.
func (o *Own) better(p []history.Point, step int64) (float64, bool) {
	l := make([]float64, len(p))
	for i, q := range p {
		l[i] = o.of(q, step)
	}
	slices.Sort(l)
	if o.Condition == below {
		slices.Reverse(l)
	}
	for _, q := range []float64{0.9, 0.95, 0.98, 0.99, 0.995, 0.999, 1} {
		v := l[min(len(l)-1, int(q*float64(len(l))))]
		t := nice(v, o.Condition == below)
		if o.Condition == above && t <= o.Threshold || o.Condition == below && t >= o.Threshold {
			continue
		}
		if f, _ := o.simulate(p, step, t); len(f) <= 4 {
			if o.Unit == "percent" && t >= 100 {
				return 0, false
			}
			return t, true
		}
	}
	return 0, false
}

// nice rounds to two digits, away from the usual values.
func nice(v float64, down bool) float64 {
	if v == 0 {
		return 0
	}
	e := math.Pow(10, math.Floor(math.Log10(math.Abs(v)))-1)
	if down {
		return math.Floor(v/e) * e
	}
	return math.Ceil(v/e) * e
}

type saveIn struct {
	Own
	// Anyway saves a rule that would have spoken very often.
	Anyway bool `json:"anyway"`
}

func (m *Module) saveOwn(c *core.Ctx, in saveIn) (*Own, error) {
	o := in.Own
	if err := m.check(c, &o); err != nil {
		return nil, err
	}
	if err := m.checkWords(c, &o); err != nil {
		return nil, err
	}
	if !in.Anyway && o.On {
		p, err := m.past(c, &o)
		if err != nil {
			return nil, err
		}
		if p.Notice != nil {
			f := p.Notice.WithStatus(409)
			if p.Better != nil {
				f = f.With("better", *p.Better)
			}
			return nil, f
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if o.Condition == onLog && m.tooManySearches(o.ID) {
		return nil, fault.New(409, "ALR-TOO-MANY", "There are already 20 rules about logs.", "Remove some that nobody needs. Each one reads the logs every half minute.")
	}
	before := (*Own)(nil)
	if o.ID != "" {
		r := m.own[o.ID]
		if r == nil || !m.mayOwn(c, r.Own) {
			return nil, fault.NotFound()
		}
		before = r.Own
	} else {
		if len(m.own) >= mostOwn {
			return nil, fault.New(409, "ALR-TOO-MANY", "There are already 100 own rules.", "Remove some that nobody needs.")
		}
		o.ID = "own-" + core.NewID()
	}
	return m.keepOwn(c, &o, before, false)
}

// keepOwn writes the next version. Earlier ones stay, so that each can come
// back. The lock is held.
func (m *Module) keepOwn(c *core.Ctx, o, before *Own, removed bool) (*Own, error) {
	o.At, o.By = core.FormatTime(m.now()), c.Person.Name
	var last int
	if err := m.k.DB().QueryRowContext(c, `SELECT coalesce(max(version),0) FROM alr_own WHERE id=?`, o.ID).Scan(&last); err != nil {
		return nil, err
	}
	o.Version = last + 1
	b, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	if _, err := m.k.Records.Exec(c, `INSERT INTO alr_own VALUES (?,?,?,?,?,?)`, o.ID, o.Version, string(b), o.At, o.By, removed); err != nil {
		return nil, err
	}
	c.Target = core.Object{Kind: "alert-rule", ID: o.ID, Name: o.Name, Project: o.Object.Project}
	c.Note("before", before)
	what := "saved"
	if removed {
		what = "removed"
		delete(m.own, o.ID)
		for k, h := range m.held {
			if h.Rule == o.ID {
				delete(m.held, k)
			}
		}
	} else {
		c.Note("after", o)
		m.own[o.ID] = o.rule()
		if before != nil && (before.Value != o.Value || before.Condition != o.Condition) {
			for k, p := range m.pending {
				if p.Rule == o.ID {
					delete(m.pending, k)
				}
			}
		}
	}
	c.Emit("alert.rule-changed", core.Data{"change": what, "version": o.Version})
	m.poke()
	m.changed()
	x := *o
	return &x, nil
}

type ownRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

type version struct {
	Own
	Removed bool `json:"removed"`
}

func (m *Module) versions(c *core.Ctx, id string) ([]version, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT info, removed FROM alr_own WHERE id=? ORDER BY version DESC LIMIT 50`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []version{}
	for rows.Next() {
		var s string
		var v version
		if err := rows.Scan(&s, &v.Removed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(s), &v.Own); err != nil {
			return nil, err
		}
		if !m.mayOwn(c, &v.Own) {
			return nil, fault.NotFound()
		}
		out = append(out, v)
	}
	if len(out) == 0 && rows.Err() == nil {
		return nil, fault.NotFound()
	}
	return out, rows.Err()
}

type choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type choices struct {
	Curves   []mon.Curve `json:"curves"`
	Events   []choice    `json:"events"`
	People   []choice    `json:"people"`
	Channels []choice    `json:"channels"`
	Projects []choice    `json:"projects"`
	// Logs: a rule can look for entries in the logs.
	Logs bool `json:"logs"`
}

// choices are what a person may put into a rule or a quiet time.
func (m *Module) choices(c *core.Ctx, _ struct{}) (choices, error) {
	out := choices{Curves: []mon.Curve{}, Events: []choice{}, People: []choice{}, Channels: []choice{}, Projects: []choice{}}
	whole := c.MayAll("alerts.manage")
	_, out.Logs = m.searches()
	out.Logs = out.Logs && c.Can("logs.read")
	if x, ok := m.curves(); ok {
		for _, v := range x.Curves() {
			if v.Object.Project == "" && whole || v.Object.Project != "" && c.MayIn("alerts.manage", v.Object.Project) {
				out.Curves = append(out.Curves, v)
			}
		}
		if whole {
			for n, need := range x.Events() {
				if c.MayAll(need) {
					out.Events = append(out.Events, choice{n, eventName(n)})
				}
			}
			slices.SortFunc(out.Events, func(a, b choice) int { return strings.Compare(a.Name, b.Name) })
		}
	}
	for _, p := range m.projects() {
		if c.MayIn("alerts.manage", p.ID) {
			out.Projects = append(out.Projects, choice{p.ID, p.Name})
		}
	}
	people, err := dsk.People(c, m.k)
	if err != nil {
		return out, err
	}
	for _, p := range people {
		if whole || p.ID == c.Person.ID {
			out.People = append(out.People, choice{p.ID, p.Name})
		}
	}
	chs, err := m.channels(c, `WHERE removed_at='' AND proven_at<>'' ORDER BY name`)
	for _, ch := range chs {
		out.Channels = append(out.Channels, choice{ch.ID, ch.Name})
	}
	return out, err
}

func (m *Module) ownActions() {
	act := func(name string, risk core.Risk) core.Action {
		// The past of a search in the logs takes up to half a minute.
		return core.Action{Name: name, Feature: "ALR-02", Permission: "alerts.manage", Risk: risk, Timeout: time.Minute}
	}
	core.Handle(m.k, act("alerts.choices", core.View), m.choices)
	core.Handle(m.k, act("alerts.own.preview", core.View), func(c *core.Ctx, o Own) (preview, error) {
		if err := m.check(c, &o); err != nil {
			return preview{}, err
		}
		return m.past(c, &o)
	})
	core.Handle(m.k, act("alerts.own.save", core.Change), m.saveOwn)
	core.Handle(m.k, act("alerts.own.remove", core.Change), func(c *core.Ctx, in alertRef) (*Own, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r := m.own[in.ID]
		if r == nil || !m.mayOwn(c, r.Own) {
			return nil, fault.NotFound()
		}
		o := *r.Own
		return m.keepOwn(c, &o, r.Own, true)
	})
	core.Handle(m.k, act("alerts.own.versions", core.View), func(c *core.Ctx, in alertRef) ([]version, error) { return m.versions(c, in.ID) })
	core.Handle(m.k, act("alerts.own.restore", core.Change), func(c *core.Ctx, in ownRef) (*Own, error) {
		l, err := m.versions(c, in.ID)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(l, func(v version) bool { return v.Version == in.Version || in.Version == 0 && !v.Removed })
		if in.Version == 0 && len(l) > 0 { // the undo of a removal
			i = 0
		}
		if i < 0 {
			return nil, fault.NotFound()
		}
		o := l[i].Own
		if err := m.check(c, &o); err != nil {
			return nil, err
		}
		if err := m.checkWords(c, &o); err != nil {
			return nil, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if o.Condition == onLog && m.tooManySearches(o.ID) {
			return nil, fault.New(409, "ALR-TOO-MANY", "There are already 20 rules about logs.", "Remove some that nobody needs. Each one reads the logs every half minute.")
		}
		if m.own[o.ID] == nil && len(m.own) >= mostOwn {
			return nil, fault.New(409, "ALR-TOO-MANY", "There are already 100 own rules.", "Remove some that nobody needs.")
		}
		var before *Own
		if r := m.own[o.ID]; r != nil {
			before = r.Own
		}
		return m.keepOwn(c, &o, before, false)
	})
	core.Handle(m.k, act("alerts.own.test", core.Change), func(c *core.Ctx, in alertRef) (map[string]int, error) {
		o := m.ownOf(in.ID)
		if o == nil || !m.mayOwn(c, o) {
			return nil, fault.NotFound()
		}
		c.Target = core.Object{Kind: "alert-rule", ID: o.ID, Name: o.Name, Project: o.Object.Project}
		if last := m.meta(c, "test:"+o.ID); last != "" && m.now().Sub(core.ParseTime(last)) < 10*time.Second {
			return nil, fault.New(429, "ALR-TOO-FAST", "A test message was sent a moment ago.", "Wait ten seconds.")
		}
		m.setMeta(c, "test:"+o.ID, core.FormatTime(m.now()))
		msg := m.message("rule-test", nil)
		msg.Title = fmt.Sprintf("Test of the rule “%s”.", o.Name)
		msg.Note = strings.TrimSpace(o.Explanation + " First step: " + o.First + ".")
		n := 0
		for _, id := range o.Channels {
			if m.enqueue(c, id, msg) == nil {
				n++
			}
		}
		if d, ok := deskOf(m.k); ok {
			note := dsk.Note{Need: "alerts.read", Severity: dsk.Info, Kind: dsk.KindNews, Module: "ALR", Title: msg.Title, Body: msg.Note, Object: c.Target, Project: dsk.Project{ID: o.Object.Project}}
			if len(o.People) == 0 {
				if err := d.TellAll(c, note); err != nil {
					return nil, err
				}
			}
			for _, p := range o.People {
				_ = d.Tell(c, p, note)
			}
		}
		return map[string]int{"channels": n}, nil
	})
}
