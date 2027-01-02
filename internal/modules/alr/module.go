// Package alr is the ALR module of Core: it turns values and events into
// alerts and brings them to people on ways that are proven to work.
package alr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/seal"
)

// Module is what other modules may use: core.Use[*alr.Module](k, "alerts").
type Module struct {
	k    *core.Kernel
	box  *seal.Box
	now  func() time.Time
	dial rpc.Dialer
	wake chan struct{}
	post chan struct{}
	mon  monitor // nil without the System Monitor
	// manual lets tests take the steps themselves.
	manual bool

	mu      sync.Mutex
	sources []source
	held    map[string]*held  // conditions from events
	pending map[string]*Alert // nobody was told yet
	live    map[string]*Alert // open ones, and those that ended within the hour
	quick   map[string]bool
	over    map[string]override
	days    map[string]forecast
	crashes map[string][]time.Time
	group   []told
	news    []told            // what the desktop has to learn after this look
	after   []func()          // to be run without the lock
	own     map[string]*Rule  // rules that people have written
	watches map[string]*watch // searches in the logs for own rules
	floods  floods
	windows []*Window
	was     map[string]bool // windows that were open at the last look
	life    life
	groupAt time.Time

	wmu      sync.Mutex
	watchers map[chan struct{}]struct{}
}

// monitor is what the rules need from the System Monitor.
type monitor interface {
	Now() (mon.Reading, bool)
	Usual(name string) (float64, bool)
	Day(mount string, window time.Duration) (time.Duration, bool)
	Cause(reason string) *mon.Use
	OnReading(func(mon.Reading))
	AddFindings(func(context.Context) []mon.Finding)
}

// calmly is the shortest time between two looks at the rules.
const calmly = 400 * time.Millisecond

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	m := &Module{now: time.Now, dial: rpc.Unix(sender.Socket(k.Dirs))}
	if x, ok := core.Use[*mon.Module](k, "mon"); ok {
		m.mon = x
	}
	return m.register(k)
}

func (m *Module) register(k *core.Kernel) error {
	box, err := seal.Load(k.Dirs.MasterKey(), "alr.channel")
	if errors.Is(err, os.ErrNotExist) && k.Dirs.Dev {
		// Tests have no master key and get one that is the same every time.
		box, err = seal.New(make([]byte, seal.KeySize), "alr.channel")
	}
	if err != nil {
		return err
	}
	m.k, m.box, m.wake, m.post = k, box, make(chan struct{}, 1), make(chan struct{}, 1)
	m.held, m.pending, m.live, m.quick = map[string]*held{}, map[string]*Alert{}, map[string]*Alert{}, map[string]bool{}
	m.watches = map[string]*watch{}
	m.own, m.was, m.floods = map[string]*Rule{}, map[string]bool{}, floods{By: byCause, Repeat: repeatOften}
	m.over, m.days, m.crashes, m.watchers = map[string]override{}, map[string]forecast{}, map[string][]time.Time{}, map[chan struct{}]struct{}{}
	changed := func(context.Context) { m.poke() }
	err = errors.Join(
		k.Migrate("ALR", steps),
		k.Setting(core.SettingDef{Key: "alr.rule-set", Kind: core.Choice, Default: "by-label", Options: []string{"by-label", Calm, Normal, Strict}, Changed: changed}),
		k.Setting(core.SettingDef{Key: "alr.repeat-critical-alerts", Kind: core.Int, Default: 240, Min: 15, Max: 24 * 60, Unit: "min"}),
		k.Setting(core.SettingDef{Key: "alr.test-channels", Kind: core.Choice, Default: "monthly", Options: []string{"weekly", "monthly"}}),
		k.Setting(core.SettingDef{Key: "alr.messages-per-hour-and-channel", Kind: core.Int, Default: 10, Min: 1, Max: 100}),
		k.Setting(core.SettingDef{Key: "alr.sign-of-life", Kind: core.Int, Default: 5, Min: 0, Max: 60, Unit: "min"}),
	)
	if err != nil {
		return err
	}
	k.EventsNeed("ALR", "alerts.read")
	k.Provide("alerts", m)
	k.Provide("changes.alerts", mon.Lines(m.lines))
	m.actions()
	m.listen()
	if m.mon != nil {
		m.mon.OnReading(func(mon.Reading) { m.poke() })
		m.mon.AddFindings(m.findings)
	}
	k.OnStart(func(ctx context.Context) error {
		if err := m.load(ctx); err != nil {
			return err
		}
		if m.manual {
			return nil
		}
		k.Go(func(ctx context.Context) {
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-m.wake:
				case <-t.C:
				}
				m.evaluate(ctx)
				// Thousands of events are one look, not thousands of them.
				select {
				case <-ctx.Done():
					return
				case <-time.After(calmly):
				}
			}
		})
		k.Go(m.deliver)
		k.Every(lookAtLogs, m.lookLogs)
		k.Go(m.signs)
		k.Every(time.Hour, func(ctx context.Context) { m.clean(ctx); m.regular(ctx); m.weekly(ctx) })
		return nil
	})
	return nil
}

// findings gives the sentence about the health what no measurement shows.
func (m *Module) findings(context.Context) (out []mon.Finding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.live {
		if a.active() && (a.Rule == svcFailed || a.Rule == unhealthy || a.Rule == restarting || a.Rule == auditFails) {
			s := mon.Warning
			if a.Severity == Critical {
				s = mon.Critical
			}
			out = append(out, mon.Finding{State: s, Reason: a.Rule, Object: a.Object, Since: core.ParseTime(a.Began)})
		}
	}
	slices.SortFunc(out, func(a, b mon.Finding) int { return a.Since.Compare(b.Since) })
	return out
}

func (m *Module) set() string {
	s := m.k.Settings.String("alr.rule-set")
	if s != "by-label" {
		return s
	}
	if _, label := m.look(); label == "test" {
		return Calm
	}
	return Normal
}

func (m *Module) limits(r *Rule) limits {
	if o := r.Own; o != nil && o.Condition == onLog { // the time is that of the count
		return limits{on: o.On, threshold: o.Threshold}
	} else if o != nil {
		return limits{on: o.On, threshold: o.Threshold, after: time.Duration(o.ForSeconds) * time.Second}
	}
	return r.limits(m.set(), m.over[r.ID])
}

// possible tells whether anybody supplies what a rule needs.
func (m *Module) possible(r *Rule) bool {
	switch r.Needs {
	case "":
		return true
	case "MON":
		if m.mon == nil {
			return false
		}
		if r.ID == nearLimit {
			now, ok := m.mon.Now()
			_, can := m.mon.(limited)
			_, ctr := core.Use[mon.Labeller](m.k, "ctr.labels")
			return can && ctr && ok && now.Machine.Groups
		}
		if r.Sourced {
			_, ok := m.mon.(interface{ Troubles() []mon.Trouble })
			return ok
		}
		now, ok := m.mon.Now()
		return ok && (r.ID != memPress || now.Machine.Pressure)
	}
	for _, s := range m.sources {
		if slices.Contains(s.rules, r.ID) {
			return true
		}
	}
	return !r.Sourced && slices.ContainsFunc(m.k.Actions(), func(a core.Action) bool { return strings.HasPrefix(a.Feature, r.Needs+"-") })
}

func text(d core.Data, names ...string) string {
	for _, n := range names {
		if s, ok := d[n].(string); ok && s != "" {
			return strings.ToLower(s)
		}
	}
	return ""
}

// listen turns events into conditions.
func (m *Module) listen() {
	k := m.k
	on := func(name string, fn func(core.Event)) {
		k.On(name, func(_ context.Context, e core.Event) {
			if e.Person == "" {
				fn(e)
			}
		})
	}
	on("memory.emergency-stop", func(e core.Event) {
		detail := ""
		if s, ok := e.Data["largest"].(string); ok && s != "" {
			detail = "The most memory is used by " + named(core.Object{Name: s}, "a session") + "."
		}
		m.Raise(stopped, e.Object, 0, detail)
	})
	on("audit.write-failed", func(core.Event) { m.Raise(auditFails, core.Object{Kind: "server", ID: "server"}, 0, "") })
	on("signin.attack-detected", func(e core.Event) {
		if e.Object.Kind == "sign-in" { // a single network is dealt with by a block
			m.Raise(attack, core.Object{Kind: "sign-in", ID: "sign-in", Name: "Sign-in"}, 0, "")
		}
	})
	on("nova.security-notice", func(e core.Event) {
		if yes, ok := e.Data["concerned"].(bool); ok && !yes {
			m.Clear(urgent, e.Object)
			return
		}
		m.Raise(urgent, e.Object, 0, "")
	})
	on("service.failed", func(e core.Event) { m.Raise(svcFailed, e.Object, 0, "") })
	on("service.state-changed", func(e core.Event) {
		if text(e.Data, "to", "state", "new") == "failed" {
			m.Raise(svcFailed, e.Object, 0, "")
		} else {
			m.Clear(svcFailed, e.Object)
		}
	})
	on("container.unhealthy", func(e core.Event) { m.Raise(unhealthy, e.Object, 0, "") })
	on("container.removed", func(e core.Event) { m.Clear(unhealthy, e.Object); m.Clear(restarting, e.Object) })
	on("container.state-changed", m.container)
	// Who may see these things is decided more narrowly than for other alerts.
	with := func(rule, need string) func(core.Event) {
		return func(e core.Event) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.hold(rule, e.Object, 0, "", need)
		}
	}
	on("login.unusual", with(oddSignIn, "security.read"))
	on("exposure.found", with(openDoor, "security.read"))
	on("integrity.changed", with(fileEdited, "security.read"))
	on("job.missed", func(e core.Event) { m.Raise(schedule, e.Object, 0, "") })
	on("run.finished", func(e core.Event) {
		switch text(e.Data, "result", "state") {
		case "failed", "timeout", "stopped":
			m.Raise(schedule, e.Object, 0, "")
		case "":
		default:
			m.Clear(schedule, e.Object)
		}
	})
	on("secret.expiring", func(e core.Event) {
		if left, ok := e.Data["left"].(int); !ok || left <= 7 {
			with(secretEnds, "secrets.read")(e)
		}
	})
	on("secret.rotated", func(e core.Event) { m.Clear(secretEnds, e.Object) })
	m.listenOwn()
	m.listenWindows()
	k.On("person.removed", m.gone)
}

// gone: a person has left. Their quiet times end with them. Their channels
// stay, because often a whole team reads them and a missing way is worse; but
// only people can know whose mailbox it is, so they are asked.
func (m *Module) gone(ctx context.Context, e core.Event) {
	id, _ := e.Data["person"].(string)
	if id == "" {
		return
	}
	m.mu.Lock()
	for _, w := range slices.Clone(m.windows) {
		if w.For == forPerson && w.Target.ID == id {
			m.closeWindow(ctx, w)
		}
	}
	m.mu.Unlock()
	l, err := m.channels(ctx, `WHERE removed_at='' AND person=? ORDER BY name`, id)
	if err != nil {
		m.k.Log.Error("channels cannot be read", "err", err)
		return
	}
	d, ok := deskOf(m.k)
	if !ok || len(l) == 0 {
		return
	}
	names := []string{}
	for _, ch := range l[:min(len(l), 5)] {
		names = append(names, `"`+ch.Name+`"`)
	}
	body := "Alerts still go to " + strings.Join(names, ", ")
	if n := len(l) - len(names); n > 0 {
		body += fmt.Sprintf(" and %d more", n)
	}
	_ = d.TellAll(ctx, dsk.Note{Cause: "alr:left:" + id, Need: "alerts.channels", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "ALR",
		Title: named(e.Object, "Somebody") + " has left. Do their ways for alerts still lead to the right people?", Body: body + ".",
		Object: core.Object{Kind: "alert-channels", ID: "channels", Name: "Channels"}})
}

func (m *Module) container(e core.Event) {
	to := text(e.Data, "to", "state", "new")
	planned := text(e.Data, "by") != "" || strings.Contains(text(e.Data, "reason"), "person")
	switch to {
	case "unhealthy":
		m.Raise(unhealthy, e.Object, 0, "")
	case "healthy", "running", "exited", "stopped", "paused", "removed":
		m.Clear(unhealthy, e.Object)
	}
	if to != "exited" && to != "dead" && to != "restarting" || planned {
		if planned { // a wanted stop is no crash
			m.mu.Lock()
			delete(m.crashes, e.Object.ID)
			m.mu.Unlock()
		}
		return
	}
	if v, ok := e.Data["exitCode"].(float64); ok && v == 0 {
		return
	}
	if v, ok := e.Data["exitCode"].(int); ok && v == 0 {
		return
	}
	m.mu.Lock()
	at := core.ParseTime(e.At)
	l := slices.DeleteFunc(m.crashes[e.Object.ID], func(t time.Time) bool { return at.Sub(t) > 10*time.Minute || t.Equal(at) })
	l = append(l, at)
	if len(m.crashes) > 1000 {
		clear(m.crashes)
	}
	m.crashes[e.Object.ID] = l
	limit := m.limits(ruleByID(restarting)).threshold
	m.mu.Unlock()
	if float64(len(l)) >= limit {
		m.Raise(restarting, e.Object, float64(len(l)), "")
	}
}

func (m *Module) changed() {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	for ch := range m.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// search offers open alerts to the search of the desktop.
func (m *Module) search() {
	s, ok := core.Use[*dsk.Search](m.k, "search")
	if !ok {
		return
	}
	s.Add(dsk.Finder{Name: "ALR", Kinds: []string{"alert"}, Permission: "alerts.read", Find: func(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		out := []dsk.Found{}
		for _, a := range m.live {
			if a.active() && seen(c, a) {
				out = append(out, dsk.Found{Kind: "alert", ID: a.ID, Name: a.Title, State: a.State})
			}
		}
		return out, nil
	}})
}
