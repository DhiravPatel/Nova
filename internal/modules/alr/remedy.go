package alr

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// Step is something that a person can do about an alert: an action that runs
// from the alert itself, or the place where the answer stands.
type Step struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	// App and Params open a place in an application.
	App    string         `json:"app,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	// Action and Input are a wish. The kernel asks for the confirmation that
	// its class needs; an alert gives no right that the person does not have.
	Action string         `json:"action,omitempty"`
	Input  map[string]any `json:"input,omitempty"`
	Risk   string         `json:"risk"`
	// Effect says what it does to people who use the server.
	Effect string `json:"effect,omitempty"`
	May    bool   `json:"may"`
	// Who may do it instead, if this person may not.
	Who   []string `json:"who,omitempty"`
	Tried bool     `json:"tried,omitempty"`

	need string // permission for a place
}

// Tried is the last step that was taken, and the ones before it.
type Tried struct {
	Step   string   `json:"step"`
	Text   string   `json:"text"`
	At     string   `json:"at"`
	By     string   `json:"by"`
	Before []string `json:"before,omitempty"`
}

func place(id, text, app, need string, params map[string]any) Step {
	return Step{ID: id, Text: text, App: app, Params: params, need: need}
}

func do(id, text, action, effect string, input map[string]any) Step {
	return Step{ID: id, Text: text, Action: action, Effect: effect, Input: input}
}

type p = map[string]any

// stepsFor lists what usually helps, the most helpful first. Every place and
// every action in it is checked by TestALR04_EveryStepExists.
func stepsFor(rule string, own *Own, o core.Object) []Step {
	log := func() Step {
		switch o.Kind {
		case "service":
			return place("log", "Read its log", "services", "services.read", p{"service": o.ID, "tab": "log"})
		case "container":
			return place("log", "Read its log", "containers", "containers.logs", p{"container": strings.TrimPrefix(o.ID, "container:"), "tab": "logs"})
		}
		return place("log", "Look into the logs", "logs", "logs.read", p{})
	}
	restart := func() []Step {
		switch o.Kind {
		case "service":
			return []Step{do("restart", "Restart the service", "services.restart", "Whoever uses it waits for a moment.", p{"unit": o.ID})}
		case "container":
			return []Step{do("restart", "Restart the container", "containers.restart", "Whoever uses it waits for a moment.", p{"targets": []any{p{"id": strings.TrimPrefix(o.ID, "container:"), "name": o.Name}}})}
		}
		return nil
	}
	changes := place("changes", "See what changed before", "monitor", "metrics.read", p{"tab": "changes"})
	memory := place("memory", "See who uses the memory", "monitor", "metrics.read", p{"tab": "memory"})
	switch rule {
	case diskWill:
		return []Step{place("map", "See what grows", "disks", "storage.read", p{"tab": "map", "path": o.ID}), place("clean", "Clean up", "disks", "storage.clean", p{"tab": "rescue"})}
	case diskFull:
		return []Step{place("clean", "Start the guided clean-up", "disks", "storage.clean", p{"tab": "rescue"}), place("map", "See what fills it", "disks", "storage.read", p{"tab": "map", "path": o.ID})}
	case diskFiles:
		return []Step{place("map", "Look for folders with many files", "disks", "storage.read", p{"tab": "map", "path": o.ID}), place("clean", "Clean up", "disks", "storage.clean", p{"tab": "rescue"})}
	case memPress:
		return []Step{memory, place("programs", "End a program", "monitor", "processes.read", p{"tab": "programs", "sort": "memory"}), changes}
	case stopped:
		l := []Step{memory}
		if o.Project != "" {
			l = append(l, place("project", "Open the project", "projects", "projects.read", p{"project": o.Project}))
		}
		return append(append(l, restart()...), changes)
	case cpuBusy:
		return []Step{place("use", "See the main cause by project", "monitor", "metrics.read", p{"tab": "use"}), place("programs", "End or slow down a program", "monitor", "processes.read", p{"tab": "programs"}), changes}
	case burst:
		return []Step{place("cloud", "See when it ends", "monitor", "metrics.read", p{"tab": "cloud"}), place("use", "See what uses most", "monitor", "metrics.read", p{"tab": "use"})}
	case svcFailed, unhealthy, restarting:
		return append(append([]Step{log()}, restart()...), changes)
	case noAnswer:
		l := []Step{do("again", "Ask the address again", "mon.check.run", "", p{"id": o.ID}), place("check", "See which part fails", "monitor", "metrics.read", p{"tab": "checks", "check": o.ID})}
		if o.Project != "" {
			l = append(l, place("project", "Open the project", "projects", "projects.read", p{"project": o.Project}))
		}
		return append(l, changes)
	case certEnds:
		return []Step{place("address", "See the reason of the last attempt", "domains", "domains.read", p{"address": o.ID}), do("renew", "Try again now", "domains.certificate.renew", "", p{"id": o.ID})}
	case bkpMissing:
		return []Step{do("run", "Run it now", "backups.run", "The disk is busier while it runs.", p{"plan": o.ID}), place("plan", "Look at the plan", "backups", "backups.read", p{"plan": o.ID})}
	case bkpTest, bkpUnusual:
		return []Step{place("plan", "Look at the plan", "backups", "backups.read", p{"plan": o.ID}), do("run", "Make a new copy", "backups.run", "The disk is busier while it runs.", p{"plan": o.ID})}
	case release:
		return []Step{place("app", "See the first error", "releases", "apps.read", p{"app": o.ID}), changes}
	case nearLimit:
		l := []Step{place("limits", "See its use over the week and raise the limit", "containers", "containers.read", p{"container": o.ID, "tab": "limits"}), log()}
		return append(append(l, restart()...), changes)
	case attack:
		return []Step{place("blocks", "See who is blocked", "account", "access.policy", p{"tab": "blocks"}), place("rules", "Make the sign-in stricter", "settings", "server.settings", p{"group": "server.IAM"})}
	case oddSignIn:
		return []Step{place("entry", "Look at the records", "audit", "audit.read", p{}), place("people", "Look at the person", "people", "people.manage", p{"tab": "people"})}
	case openDoor:
		return []Step{place("ports", "See which program listens", "previews", "ports.read", p{"tab": "ports", "all": true})}
	case urgent:
		return []Step{place("update", "Install the update", "updates", "server.update", p{})}
	case auditFails:
		return []Step{place("clean", "Free space on the disk", "disks", "storage.clean", p{"tab": "rescue"}), place("audit", "Look at the audit log", "audit", "audit.read", p{})}
	case fileEdited:
		return []Step{changes, place("audit", "Look at the audit log", "audit", "audit.read", p{})}
	case secretEnds:
		return []Step{place("secret", "Open the secret", "secrets", "secrets.read", p{"secret": o.ID})}
	case schedule:
		return []Step{log(), changes}
	case restartDue:
		return []Step{place("window", "Plan a quiet time for it", "alerts", "alerts.manage", p{"tab": "quiet", "add": true})}
	case silent:
		return []Step{place("life", "See when the last sign arrived", "alerts", "alerts.manage", p{"tab": "life"})}
	case channelBad:
		return []Step{place("channel", "See the reason and send a test message", "alerts", "alerts.channels", p{"tab": "channels", "channel": o.ID})}
	}
	if own != nil {
		if own.Condition == onLog {
			at := p{"find": true, "last": max(3600, 2*own.ForSeconds), "level": "all"}
			if own.Search != nil {
				at["sources"], at["text"] = own.Search.Sources, own.Search.Text
				switch strings.Join(slices.Sorted(slices.Values(own.Search.Levels)), ",") {
				case "error":
					at["level"] = "errors"
				case "error,warning":
					at["level"] = "warnings"
				}
			}
			return []Step{place("entries", "Look at the entries", "logs", "logs.read", at), changes}
		}
		if own.Condition == onEvent {
			return []Step{changes}
		}
		return []Step{place("curve", "See the curve", "monitor", "metrics.read", p{"tab": "history"}), changes}
	}
	return nil
}

// steps fits the list to this person, and leaves out what this version cannot
// do.
func (m *Module) steps(c *core.Ctx, a *Alert, own *Own, people []*core.Person) []Step {
	out := []Step{}
	if a.Many > 0 {
		return out
	}
	known := map[string]core.Action{}
	for _, x := range m.k.Actions() {
		known[x.Name] = x
	}
	for _, s := range stepsFor(a.Rule, own, a.Object) {
		need, whole := s.need, false
		s.Risk = core.View.String()
		if s.Action != "" {
			x, ok := known[s.Action]
			if !ok {
				continue
			}
			need, s.Risk = x.Permission, x.Risk.String()
			if !m.complete(c, &s, a.Object) {
				continue
			}
			r, _ := m.k.ReachOf(s.Action)
			whole = r.Mode == core.ReachServer
		}
		may := func(p *core.Person) bool {
			if whole {
				return m.k.Everywhere(p, need)
			}
			return m.k.MayAt(p, need, a.Object)
		}
		if s.App == "monitor" && s.Params["tab"] == "changes" {
			s.Params["around"] = a.Began
			if a.Object.Project != "" {
				s.Params["project"] = a.Object.Project
			}
		}
		if s.May = may(c.Person); !s.May {
			for _, p := range people {
				if p.ID != c.Person.ID && may(p) && len(s.Who) < 3 {
					s.Who = append(s.Who, p.Name)
				}
			}
		}
		if t := a.Tried; t != nil {
			s.Tried = t.Step == s.ID || slices.Contains(t.Before, s.ID)
		}
		out = append(out, s)
	}
	return out
}

// complete adds the engine to the wish for a container. Its module knows a
// container as engine and name; one that is gone cannot be restarted.
func (m *Module) complete(c *core.Ctx, s *Step, o core.Object) bool {
	if s.Action != "containers.restart" {
		return true
	}
	l, ok := m.k.Places(c, c.Person, core.Object{Kind: "container", ID: strings.TrimPrefix(o.ID, "container:")})
	if !ok || len(l) == 0 {
		return false
	}
	engine, _, ok := strings.Cut(l[0].ID, "/")
	if t, is := s.Input["targets"].([]any); ok && is {
		t[0].(p)["engine"] = engine
	}
	return ok
}

// brief names a connected alert.
type brief struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	State    string      `json:"state"`
	Severity string      `json:"severity"`
	Object   core.Object `json:"object"`
}

func briefly(a *Alert) brief { return brief{a.ID, a.Title, a.State, a.Severity, a.Object} }

type turn struct {
	At     string `json:"at"`
	Before string `json:"before"`
	After  string `json:"after"`
	Person string `json:"person,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Book is a runbook that fits an alert. RBK offers a function for it as
// "alerts.runbooks": func(c *core.Ctx, rule string, o core.Object) []Book.
type Book struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type detail struct {
	*Alert
	History []turn   `json:"history"`
	Earlier []*Alert `json:"earlier"` // of the same rule and object, with their notes
	// Above explains this alert, Below are its consequences.
	Above *brief  `json:"above,omitempty"`
	Below []brief `json:"below"`
	Steps []Step  `json:"steps"`
	Books []Book  `json:"books"`
	// Notice says that it ended by itself, or that a step did not help.
	Notice *fault.Fault `json:"notice,omitempty"`
	// Next is the step that is left, Contact are people who can help.
	Next    string   `json:"next,omitempty"`
	Contact []string `json:"contact"`
	// Explanation is what the author of an own rule wrote.
	Explanation string       `json:"explanation,omitempty"`
	Own         bool         `json:"own"`
	Changes     *mon.Changes `json:"changes,omitempty"` // the hour before
	Curve       [][2]float64 `json:"curve"`
}

type getIn struct {
	ID   string `json:"id"`
	View string `json:"view"` // short or complete, the start
}

// enough is the time after which a step should have helped.
const enough = 2 * time.Minute

func (m *Module) get(c *core.Ctx, in getIn) (detail, error) {
	d := detail{History: []turn{}, Earlier: []*Alert{}, Below: []brief{}, Steps: []Step{}, Books: []Book{}, Contact: []string{}, Curve: [][2]float64{}}
	if in.View != "" && in.View != "short" && in.View != "complete" {
		return d, fault.Invalid("view", "Choose short or complete.")
	}
	var own *Own
	m.mu.Lock()
	if a := m.find(in.ID); a != nil {
		x := *a
		d.Alert = &x
		if r := m.root(a); r.ID != a.ID && seen(c, r) {
			b := briefly(r)
			d.Above = &b
		}
		for _, y := range m.live {
			if y.ID != a.ID && y.active() && m.root(y).ID == a.ID && seen(c, y) {
				d.Below = append(d.Below, briefly(y))
			}
		}
	}
	m.mu.Unlock()
	if d.Alert == nil {
		l, err := m.alerts(c, `WHERE id=?`, in.ID)
		if err != nil {
			return d, err
		}
		if len(l) == 0 {
			return d, fault.NotFound()
		}
		d.Alert = l[0]
	}
	if !seen(c, d.Alert) {
		return d, fault.NotFound()
	}
	slices.SortFunc(d.Below, func(a, b brief) int { return strings.Compare(a.Title, b.Title) })
	if own = m.ownOf(d.Rule); own != nil {
		d.Explanation, d.Own = own.Explanation, true
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT at,before,after,person,note FROM alr_history WHERE alert=? ORDER BY id DESC LIMIT 200`, in.ID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var s turn
		if err := rows.Scan(&s.At, &s.Before, &s.After, &s.Person, &s.Note); err != nil {
			return d, err
		}
		d.History = append(d.History, s)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	slices.Reverse(d.History)
	l, err := m.alerts(c, `WHERE rule=? AND id<>? ORDER BY opened_at DESC LIMIT 200`, d.Rule, in.ID)
	if err != nil {
		return d, err
	}
	for _, withNote := range []bool{true, false} { // what somebody noted helps more
		for _, a := range l {
			if a.Object.Kind == d.Object.Kind && a.Object.ID == d.Object.ID && (a.Note != "") == withNote && seen(c, a) && len(d.Earlier) < 10 {
				d.Earlier = append(d.Earlier, a)
			}
		}
	}
	slices.SortStableFunc(d.Earlier, func(a, b *Alert) int { return strings.Compare(b.Opened, a.Opened) })
	people, err := dsk.People(c, m.k)
	if err != nil {
		return d, err
	}
	d.Steps = m.steps(c, d.Alert, own, people)
	if fn, ok := core.Use[func(*core.Ctx, string, core.Object) []Book](m.k, "alerts.runbooks"); ok {
		if b := fn(c, d.Rule, d.Object); b != nil {
			d.Books = b
		}
	}
	m.judgeSteps(c, &d, people)
	if in.View == "short" {
		return d, nil
	}
	m.course(c, &d, own)
	return d, nil
}

// judgeSteps says whether the trouble is over, or whether the last step did
// not help.
func (m *Module) judgeSteps(c *core.Ctx, d *detail, people []*core.Person) {
	a := d.Alert
	if !a.active() {
		handled := slices.ContainsFunc(d.History, func(h turn) bool { return h.Person != "" && h.After != Closed })
		if a.Resolved != "" && !handled && !a.CauseLeft {
			f := fault.Spec("ALR-04-E1")
			f.Message = fmt.Sprintf("This ended by itself after %s.", lasted(core.ParseTime(a.Resolved).Sub(core.ParseTime(a.Began))))
			d.Notice = f
		}
		return
	}
	t := a.Tried
	if t == nil || m.now().Sub(core.ParseTime(t.At)) < enough {
		return
	}
	f := fault.Spec("ALR-04-E2")
	f.Message = "This step did not solve it: " + strings.ToLower(t.Text[:1]) + t.Text[1:] + "."
	if t.Step == "restart" {
		f.Message = "The restart did not solve it."
	}
	d.Notice = f
	if i := slices.IndexFunc(d.Steps, func(s Step) bool { return !s.Tried }); i >= 0 {
		d.Next = d.Steps[i].ID
	}
	for _, p := range people {
		if p.ID != c.Person.ID && len(d.Contact) < 3 && m.k.MayAt(p, "alerts.respond", a.Object) {
			d.Contact = append(d.Contact, p.Name)
		}
	}
}

func lasted(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return plural(max(1, int(d.Seconds())), "second", "seconds")
	case d < 90*time.Minute:
		return plural(int(d.Round(time.Minute).Minutes()), "minute", "minutes")
	case d < 48*time.Hour:
		return plural(int(d.Round(time.Hour).Hours()), "hour", "hours")
	}
	return plural(int(d.Hours()/24), "day", "days")
}

// course adds the curve and what changed in the hour before.
func (m *Module) course(c *core.Ctx, d *detail, own *Own) {
	began := core.ParseTime(d.Began)
	if x, ok := m.mon.(interface {
		ChangesAround(c *core.Ctx, at time.Time, project string) (mon.Changes, error)
	}); ok && c.Can("metrics.read") {
		if l, err := x.ChangesAround(c, began, d.Object.Project); err == nil {
			d.Changes = &l
		}
	}
	name := ""
	switch d.Rule {
	case diskWill, diskFull:
		name = mon.FileSystemSeries(d.Object.ID)
	case memPress:
		name = meter.PressMem
	case stopped:
		name = meter.MemUsed
	case cpuBusy:
		name = meter.CPU
	default:
		if own != nil && own.Condition != onEvent && own.Condition != onLog {
			name = own.Value
		}
	}
	x, ok := m.curves()
	if !ok || name == "" || (d.Object.Project == "" && !c.MayAll("metrics.read")) {
		return
	}
	until := m.now()
	if e := d.ended(); e != "" {
		until = core.ParseTime(e).Add(10 * time.Minute)
	}
	l, err := x.Past(c, name, began.Add(-time.Hour), until, 300)
	if err != nil {
		return
	}
	for _, q := range l {
		d.Curve = append(d.Curve, [2]float64{float64(q.At), q.Avg})
	}
}

type stepIn struct {
	ID   string `json:"id"`
	Step string `json:"step"`
}

// tookStep notes that a person took a step, so that the page can say later
// whether it helped, and the next person does not repeat it.
func (m *Module) tookStep(c *core.Ctx, in stepIn) (*Alert, error) {
	own := (*Own)(nil)
	return m.respond(c, in.ID, func(a *Alert) error {
		if !a.active() {
			return fault.New(409, "ALR-STATE", "This alert is already over.", "Nothing is left to do.")
		}
		if r := m.rule(a.Rule); r != nil {
			own = r.Own
		}
		l := stepsFor(a.Rule, own, a.Object)
		i := slices.IndexFunc(l, func(s Step) bool { return s.ID == in.Step })
		if i < 0 {
			return fault.Invalid("step", "This alert has no such step.")
		}
		t := &Tried{Step: in.Step, Text: l[i].Text, At: core.FormatTime(m.now()), By: c.Person.Name}
		if a.Tried != nil {
			t.Before = a.Tried.Before
			if !slices.Contains(t.Before, a.Tried.Step) {
				t.Before = append(slices.Clone(t.Before), a.Tried.Step)
			}
		}
		a.Tried, a.Reminded = t, core.FormatTime(m.now())
		m.save(c, a)
		m.write(c, a, a.State, a.State, c.Person.Name, "Step: "+l[i].Text+".")
		c.Note("step", in.Step)
		m.changed()
		return nil
	})
}

// Needs is the permission for a place that a step opens.
func (s Step) Needs() string { return s.need }

// EveryStep lists all steps of all rules, for the test that looks whether
// what they name exists.
func EveryStep() map[string][]Step {
	out := map[string][]Step{}
	ids := catalogIDs()
	for _, r := range rules { // a few are not in the catalogue
		if !slices.Contains(ids, r.ID) {
			ids = append(ids, r.ID)
		}
	}
	for _, r := range ids {
		for _, kind := range []string{"", "service", "container"} {
			out[r] = append(out[r], stepsFor(r, nil, core.Object{Kind: kind, ID: "x", Name: "x", Project: "x"})...)
		}
	}
	out["own"] = append(stepsFor("own-x", &Own{Condition: above}, core.Object{}), stepsFor("own-x", &Own{Condition: onEvent}, core.Object{})...)
	out["own"] = append(out["own"], stepsFor("own-x", &Own{Condition: onLog}, core.Object{})...)
	return out
}
