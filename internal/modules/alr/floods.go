package alr

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// How alerts share a message (ALR-08).
const (
	byCause   = "cause"
	byProject = "project"
	byTime    = "time"
	byNothing = "off"

	repeatOften = "often"
	repeatNever = "never"
)

// floods is the choice of this server.
type floods struct {
	By     string `json:"by"`
	Repeat string `json:"repeat"`
}

// most alerts of one rule at the same time. One more stands for all others.
const most = 20

// crowd turns hundreds of equal conditions into a few and one that counts the
// rest. Those that people already know of stay.
func (m *Module) crowd(list []Condition) []Condition {
	n := map[string]int{}
	for _, c := range list {
		n[c.Rule]++
	}
	out := list[:0:0]
	room := map[string]int{}
	rest := map[string]*Condition{}
	known := func(c Condition) bool {
		k := key(c.Rule, c.Object)
		a := m.live[k]
		return a != nil && (a.active() || a.CauseLeft)
	}
	for _, c := range list { // first count what is kept anyway
		if n[c.Rule] > most && known(c) {
			room[c.Rule]++
		}
	}
	for _, c := range list {
		if n[c.Rule] <= most || known(c) || c.Object.ID == "more" {
			out = append(out, c)
			continue
		}
		if room[c.Rule] < most {
			room[c.Rule]++
			out = append(out, c)
			continue
		}
		r := rest[c.Rule]
		if r == nil {
			r = &Condition{Rule: c.Rule, Object: core.Object{Kind: "server", ID: "more"}, Since: c.Since, need: c.need}
			rest[c.Rule] = r
		}
		r.many++
		r.count += c.count
		if !c.Since.IsZero() && c.Since.Before(r.Since) {
			r.Since = c.Since
		}
	}
	for _, r := range rest {
		if i := slices.IndexFunc(out, func(c Condition) bool { return c.Rule == r.Rule && c.Object.ID == "more" }); i >= 0 {
			out[i].many, out[i].count = r.many, out[i].count+r.count
			continue
		}
		out = append(out, *r)
	}
	for i := range out { // the overflow of events without room for their names
		if out[i].Object.ID == "more" && out[i].many == 0 {
			out[i].many = max(1, out[i].count)
		}
	}
	return out
}

// Names of programs on which others depend. NOVA does not look into the
// settings of applications to find that out.
var (
	stores  = regexp.MustCompile(`(?i)(^|[^a-z])(postgres(ql)?|pg|mysql|mariadb|mongo(d|db)?|redis|valkey|memcached|rabbitmq|elasticsearch|opensearch|db|database)([^a-z]|$)`)
	webs    = regexp.MustCompile(`(?i)^(caddy|nginx|apache2|httpd|traefik|haproxy|nova-web)(\.service)?$`)
	engines = regexp.MustCompile(`(?i)^(docker|containerd|podman)(\.service|\.socket)?$`)
)

// explains tells whether one alert is the likely reason of another. Only
// connections that are known count, so that two real problems stay two.
func explains(c, a *Alert) bool {
	if c.ID == a.ID || c.Rule == a.Rule && c.Object == a.Object || c.Object.ID == "more" {
		return false
	}
	one := func(l ...string) bool { return slices.Contains(l, a.Rule) }
	cb, ab := core.ParseTime(c.Began), core.ParseTime(a.Began)
	after := !ab.Before(cb.Add(-2 * time.Minute))
	failed := c.Rule == svcFailed || c.Rule == unhealthy || c.Rule == restarting
	name := c.Object.Name
	switch {
	case c.Rule == diskFull || c.Rule == diskFiles:
		return after && one(svcFailed, unhealthy, restarting, noAnswer, bkpMissing, auditFails, release, schedule)
	case c.Rule == stopped:
		return after && ab.Before(cb.Add(10*time.Minute)) && one(svcFailed, unhealthy, restarting, noAnswer, release)
	case failed && engines.MatchString(name):
		return after && one(unhealthy, restarting, noAnswer)
	case failed && webs.MatchString(name):
		return after && one(noAnswer)
	case failed && stores.MatchString(name):
		return after && c.Object.Project != "" && c.Object.Project == a.Object.Project && !stores.MatchString(a.Object.Name) && one(svcFailed, unhealthy, restarting, noAnswer, release, schedule)
	case failed:
		return after && c.Object.Project != "" && c.Object.Project == a.Object.Project && one(noAnswer)
	}
	return false
}

// link puts consequences under their cause.
func (m *Module) link(ctx context.Context) {
	if m.floods.By == byNothing {
		for _, a := range m.live {
			a.Cause = ""
		}
		return
	}
	for _, a := range m.live {
		if !a.active() {
			continue
		}
		best := ""
		var at string
		for _, c := range m.live {
			if c.active() && explains(c, a) && (best == "" || c.Began < at || c.Began == at && c.ID < best) {
				best, at = c.ID, c.Began
			}
		}
		if best == a.Cause {
			continue
		}
		had := a.Cause
		a.Cause = best
		if best == "" && had != "" && a.Quiet {
			// The cause is gone and this is still broken: now it counts itself.
			a.Quiet = false
			m.tell(ctx, a, "open")
			continue
		}
		m.save(ctx, a)
	}
}

// root follows the causes up.
func (m *Module) root(a *Alert) *Alert {
	for range 4 {
		c := m.find(a.Cause)
		if c == nil || !c.active() {
			break
		}
		a = c
	}
	return a
}

// covered tells whether the message about the cause is enough. A cause that
// somebody has postponed explains nothing any more, and neither does one that
// is less serious.
func (m *Module) covered(a *Alert) bool {
	c := m.root(a)
	return c != a && c.ID != a.ID && c.State != Postponed && severityRank(c.Severity) >= severityRank(a.Severity)
}

// bundle is what an alert shares a message with.
func (m *Module) bundle(t told) string {
	switch m.floods.By {
	case byNothing:
		return t.ID
	case byTime:
		return ""
	case byProject:
		return "project:" + t.Object.Project
	}
	if a := m.find(t.ID); a != nil {
		if c := m.root(a); c.ID != a.ID {
			return "rule:" + c.Rule
		}
	}
	return "rule:" + t.Rule
}

// onDesk prepares what the desktop shows. Many equal ones are one message.
// The lock is held; what it returns runs without it.
func (m *Module) onDesk(ctx context.Context, news []told) (out []func()) {
	d, ok := deskOf(m.k)
	if !ok || len(news) == 0 {
		return nil
	}
	settle := func(cause string) {
		out = append(out, func() { _ = d.Settle(ctx, cause, "") })
	}
	groups := map[string][]*Alert{}
	var order []string
	touch := map[string]bool{} // causes whose text lists a new consequence
	for _, t := range news {
		a := m.find(t.ID)
		if t.what == "resolved" || t.what == "gone" || t.what == "closed" {
			settle("alert:" + t.ID)
			if b := t.Bundle; b != "" && !slices.ContainsFunc(m.all(), func(x *Alert) bool { return x.Bundle == b && x.active() }) {
				settle(b)
			}
			continue
		}
		if a == nil || !a.active() {
			continue
		}
		if m.floods.By != byNothing && m.covered(a) {
			a.Quiet = true
			m.save(ctx, a)
			touch[m.root(a).ID] = true
			continue
		}
		b := m.bundle(t)
		b += "\x00" + a.Object.Project + "\x00" + a.Need
		if r := m.rule(a.Rule); r.Own != nil {
			b = t.ID // own rules have their own recipients
		}
		if m.floods.By == byTime || m.floods.By == byProject || t.what != "open" {
			b = t.ID // the desktop has room for each of them
		}
		if groups[b] == nil {
			order = append(order, b)
		}
		if !slices.Contains(groups[b], a) {
			groups[b] = append(groups[b], a)
		}
	}
	for _, b := range order {
		l := groups[b]
		delete(touch, l[0].ID)
		if len(l) <= 3 {
			for _, a := range l {
				out = append(out, m.note(ctx, d, a, false))
			}
			continue
		}
		worst := l[0]
		names := []string{}
		for _, a := range l {
			a.Bundle = "alerts:" + l[0].ID
			m.save(ctx, a)
			if severityRank(a.Severity) > severityRank(worst.Severity) {
				worst = a
			}
			if len(names) < 5 && a.Object.Name != "" {
				names = append(names, a.Object.Name)
			}
		}
		r := m.rule(l[0].Rule)
		// All of them are in one place, so whoever may see one may see all.
		n := dsk.Note{Cause: l[0].Bundle, Need: "alerts.read", Severity: deskSeverity(worst.Severity), Kind: dsk.KindAlert, Module: "ALR", Title: fmt.Sprintf("%d alerts at once: %s.", len(l), r.Name),
			Body: "First step: " + r.First + ".", Object: core.Object{Kind: "alert-group", ID: l[0].Rule, Name: r.Name}, Project: dsk.Project{ID: l[0].Object.Project}}
		if l[0].Need != "" {
			n.Need = l[0].Need
		}
		switch more := len(l) - len(names); {
		case len(names) == 0:
		case more > 0:
			n.Body = fmt.Sprintf("Concerned: %s and %d more. %s", strings.Join(names, ", "), more, n.Body)
		default:
			n.Body = fmt.Sprintf("Concerned: %s. %s", strings.Join(names, ", "), n.Body)
		}
		out = append(out, func() { m.told(d.TellAll(ctx, n)) })
	}
	for id := range touch {
		if a := m.find(id); a != nil && a.active() {
			out = append(out, m.note(ctx, d, a, true))
		}
	}
	return out
}

func (m *Module) told(err error) {
	if err != nil {
		m.k.Log.Error("alert was not told on the desktop", "err", err)
	}
}

func (m *Module) all() []*Alert {
	out := make([]*Alert, 0, len(m.live))
	for _, a := range m.live {
		out = append(out, a)
	}
	return out
}

// note is the message about one alert.
func (m *Module) note(ctx context.Context, d *dsk.Desk, a *Alert, quiet bool) func() {
	r := m.rule(a.Rule)
	body := strings.TrimSpace(a.Detail + " First step: " + a.First + ".")
	if n := m.consequences(a); n > 0 {
		body += fmt.Sprintf(" %s explained by this.", plural(n, "further alert is", "further alerts are"))
	}
	n := dsk.Note{Cause: "alert:" + a.ID, Need: "alerts.read", Severity: deskSeverity(a.Severity), Kind: dsk.KindAlert, Module: "ALR", Title: a.Title, Body: body,
		Object: core.Object{Kind: "alert", ID: a.ID, Name: r.Name}, Project: dsk.Project{ID: a.Object.Project}, Same: quiet}
	if a.Need != "" {
		n.Need = a.Need
	}
	people := []string(nil)
	if r.Own != nil {
		people = r.Own.People
	}
	return func() {
		if len(people) == 0 {
			m.told(d.TellAll(ctx, n))
			return
		}
		for _, p := range people {
			if err := d.Tell(ctx, p, n); err != nil { // somebody who left is no reason to be silent for the others
				m.k.Log.Warn("one person was not told about an alert", "err", err)
			}
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (m *Module) consequences(a *Alert) (n int) {
	for _, x := range m.live {
		if x.ID != a.ID && x.active() && x.Cause != "" && m.root(x).ID == a.ID {
			n++
		}
	}
	return n
}

type floodsIn struct {
	By      string `json:"by"`
	Repeat  string `json:"repeat"`
	Minutes int    `json:"minutes"`
}

func (m *Module) floodsNow() floodsIn {
	return floodsIn{m.floods.By, m.floods.Repeat, m.k.Settings.Int("alr.repeat-critical-alerts")}
}

func (m *Module) setFloods(c *core.Ctx, in floodsIn) (map[string]floodsIn, error) {
	if !slices.Contains([]string{byCause, byProject, byTime, byNothing}, in.By) {
		return nil, fault.Invalid("by", "Choose cause, project, time or off.")
	}
	if in.Repeat != repeatNever && in.Repeat != repeatOften {
		return nil, fault.Invalid("repeat", "Choose never or often.")
	}
	if in.Repeat == repeatOften && (in.Minutes < 15 || in.Minutes > 24*60) {
		return nil, fault.Invalid("minutes", "Choose a time between 15 minutes and 24 hours.")
	}
	c.Target = core.Object{Kind: "alert-rule", ID: "floods", Name: "Combining of alerts"}
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.floodsNow()
	f := floods{in.By, in.Repeat}
	b, _ := json.Marshal(f)
	if in.Repeat == repeatOften && in.Minutes != before.Minutes {
		if _, err := m.k.Settings.Set(c, c.Person.ID, "", "alr.repeat-critical-alerts", in.Minutes); err != nil {
			return nil, err
		}
	}
	m.setMeta(c, "floods", string(b))
	m.floods = f
	c.Note("before", before)
	c.Note("after", m.floodsNow())
	c.Emit("alert.rule-changed", core.Data{"by": in.By, "repeat": in.Repeat})
	m.poke()
	m.changed()
	return map[string]floodsIn{"before": before}, nil
}

// Noisy is a rule that speaks often and is not heard.
type Noisy struct {
	Rule      string  `json:"rule"`
	Name      string  `json:"name"`
	Own       bool    `json:"own"`
	Times     int     `json:"times"`
	Ignored   int     `json:"ignored"` // nobody took it, wrote a note or took a step
	Short     int     `json:"short"`   // ended by themselves within ten minutes
	Worst     float64 `json:"worst"`   // the usual highest value
	Threshold float64 `json:"threshold"`
	// Better is a suggested threshold; 0 if only the time or the switch helps.
	Better float64 `json:"better,omitempty"`
}

type report struct {
	From  string  `json:"from"`
	Total int     `json:"total"`
	Noisy []Noisy `json:"noisy"`
}

// report looks back on the last week.
func (m *Module) report(ctx context.Context) (report, error) {
	from := m.now().Add(-7 * 24 * time.Hour)
	out := report{From: core.FormatTime(from), Noisy: []Noisy{}}
	l, err := m.alerts(ctx, `WHERE opened_at > ? ORDER BY opened_at`, out.From)
	if err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT DISTINCT alert FROM alr_history WHERE person<>'' AND at > ?`, out.From)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	heard := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return out, err
		}
		heard[id] = true
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	by := map[string]*Noisy{}
	worsts := map[string][]float64{}
	for _, a := range l {
		if a.Quiet {
			continue
		}
		out.Total += 1 + a.Returned
		r := m.rule(a.Rule)
		if r == nil {
			continue
		}
		n := by[a.Rule]
		if n == nil {
			n = &Noisy{Rule: r.ID, Name: r.Name, Own: r.Own != nil, Threshold: m.limits(r).threshold}
			by[a.Rule] = n
		}
		n.Times += 1 + a.Returned
		if !heard[a.ID] && !a.active() {
			n.Ignored += 1 + a.Returned
			if a.Resolved != "" && core.ParseTime(a.Resolved).Sub(core.ParseTime(a.Opened)) < 10*time.Minute {
				n.Short += 1 + a.Returned
			}
		}
		worsts[a.Rule] = append(worsts[a.Rule], a.Worst)
	}
	for id, n := range by {
		if n.Times < 5 || n.Ignored*5 < n.Times*4 {
			continue
		}
		r, w := m.rule(id), worsts[id]
		slices.Sort(w)
		n.Worst = w[len(w)*3/4]
		if r.Unit == "percent" && r.Own == nil {
			if b := min(r.Max, float64(int(n.Worst)+2)); b > n.Threshold {
				n.Better = b
			}
		}
		out.Noisy = append(out.Noisy, *n)
	}
	slices.SortFunc(out.Noisy, func(a, b Noisy) int { return b.Ignored - a.Ignored })
	return out, nil
}

const reportCause = "alr:report"

// weekly names the rules that teach people to look away.
func (m *Module) weekly(ctx context.Context) {
	last := m.meta(ctx, "reported")
	now := core.FormatTime(m.now())
	if last == "" { // the first week begins now
		m.setMeta(ctx, "reported", now)
		return
	}
	if m.now().Sub(core.ParseTime(last)) < 7*24*time.Hour {
		return
	}
	r, err := m.report(ctx)
	if err != nil {
		m.k.Log.Warn("the weekly look at the alerts failed", "err", err)
		return
	}
	m.setMeta(ctx, "reported", now)
	d, ok := deskOf(m.k)
	if !ok || len(r.Noisy) == 0 {
		return
	}
	n := r.Noisy[0]
	body := fmt.Sprintf("“%s” spoke %d times in a week, and %d times nobody reacted. Such rules teach people to look away.", n.Name, n.Times, n.Ignored)
	if len(r.Noisy) > 1 {
		body += fmt.Sprintf(" %s.", plural(len(r.Noisy)-1, "further rule is similar", "further rules are similar"))
	}
	m.told(d.TellAll(ctx, dsk.Note{Cause: reportCause, Need: "alerts.manage", Severity: dsk.Info, Kind: dsk.KindNews, Module: "ALR", Title: "Some alerts are never answered.", Body: body,
		Object: core.Object{Kind: "alert-rule", ID: n.Rule, Name: n.Name}}))
}
