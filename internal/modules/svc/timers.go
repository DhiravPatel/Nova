package svc

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/aut/when"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Timer is one timer of the system.
type Timer struct {
	Unit    string `json:"unit"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	Known   string `json:"known,omitempty"`
	Group   string `json:"group"`
	Service string `json:"service"` // what it starts
	On      bool   `json:"on"`
	Mode    string `json:"mode"`
	// Words say when, one line for each rule; Written can be changed and sent
	// back.
	Words   []Words  `json:"words"`
	Written string   `json:"written"`
	Next    []string `json:"next"` // five runs, or the one that systemd knows
	Last    string   `json:"last,omitempty"`
	Result  string   `json:"result"`
	CatchUp bool     `json:"catchUp"`
	Spread  int      `json:"spread"` // seconds
	Changed bool     `json:"changed"`
	// Vital: nobody changes it here. System: it came with the system.
	Vital string `json:"vital,omitempty"`
	// May is what this person can do with it.
	May []string `json:"may"`
	// Near are heavy timers that begin at nearly the same time.
	Near []string `json:"near"`

	object core.Object
}

// Words is one rule. Kind is text, boot, every, start or calendar.
type Words struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	Minutes int    `json:"minutes,omitempty"`
}

// heavy timers use the disk or the processor for minutes.
var heavy = []string{"apt-daily-upgrade", "apt-daily", "dnf-automatic", "fstrim", "e2scrub_all", "man-db", "mdcheck_start", "mdmonitor-oneshot", "plocate-updatedb", "updatedb", "mlocate-updatedb", "btrfs-scrub@", "aide", "logrotate", "restic", "borgmatic", "clamav-freshclam", "pg_dump", "backup"}

func isHeavy(name string) bool {
	s := strings.TrimSuffix(name, ".timer")
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i+1]
	}
	return slices.Contains(heavy, s) || strings.Contains(s, "backup")
}

func calendarWords(s string) (Words, string) {
	k, err := unitfile.ParseCalendar(s)
	if err != nil {
		return Words{Kind: "calendar", Text: s}, s
	}
	if c, ok := k.Classic(); ok {
		if e, err := when.Classic(c); err == nil {
			if w := e.Words(); w != "" {
				return Words{Kind: "text", Text: w}, e.Written()
			}
		}
	}
	return Words{Kind: "calendar", Text: k.String()}, k.String()
}

func upcoming(rules []string, n int) []string {
	out := []string{}
	var l []time.Time
	for _, r := range rules {
		k, err := unitfile.ParseCalendar(r)
		if err != nil {
			return out
		}
		t := time.Now()
		for range n {
			if t = k.Next(t, time.Local); t.IsZero() { //nolint:gosmopolitan // timers follow the server's clock
				break
			}
			l = append(l, t)
		}
	}
	slices.SortFunc(l, time.Time.Compare)
	l = slices.CompactFunc(l, time.Time.Equal)
	for _, t := range l[:min(n, len(l))] {
		out = append(out, core.FormatTime(t))
	}
	return out
}

func (m *Module) timer(c *core.Ctx, b *units.Bus, u *units.Unit, l *look) (Timer, error) {
	t := Timer{Unit: u.Name, Name: strings.TrimSuffix(u.Name, ".timer"), Title: u.Description, Known: u.Known(), Group: u.GroupOf(), On: u.Active == "active", Mode: helper.ModeOf(u), Words: []Words{}, Next: []string{}, May: []string{}, Near: []string{}}
	if t.Title == u.Name {
		t.Title = ""
	}
	for _, x := range u.Triggers {
		if t.Service == "" {
			t.Service = x
		}
	}
	if t.Service == "" {
		t.Service = t.Name + ".service"
	}
	t.object = core.Object{Kind: "service", ID: u.Name, Name: u.Name}
	if s := l.units[t.Service]; s != nil {
		t.object.Project = m.object(s).Project
		if t.Title == "" {
			t.Title = s.Description
		}
	}
	t.Vital = m.vital(u)
	t.Changed = slices.ContainsFunc(u.DropIns, func(p string) bool { return filepath.Base(p) == helper.AdditionName })
	k, err := b.Timer(c, u.Name)
	if err != nil {
		return t, err
	}
	t.CatchUp, t.Spread, t.Result = k.Persistent, int(k.Spread/time.Second), k.Result
	var written []string
	for _, x := range k.Calendar {
		w, s := calendarWords(x)
		t.Words = append(t.Words, w)
		written = append(written, s)
	}
	if len(written) == 1 {
		t.Written = written[0]
	}
	for _, x := range k.After {
		n := max(1, int(x.Time.Round(time.Minute)/time.Minute))
		kind := map[string]string{"OnBootUSec": "boot", "OnStartupUSec": "boot", "OnUnitActiveUSec": "every", "OnUnitInactiveUSec": "every", "OnActiveUSec": "start"}[x.Base]
		if kind != "" {
			t.Words = append(t.Words, Words{Kind: kind, Minutes: n})
		}
	}
	if len(k.After) == 0 {
		t.Next = upcoming(k.Calendar, 5)
	}
	if len(t.Next) == 0 && t.On && !k.Next.IsZero() {
		t.Next = []string{core.FormatTime(k.Next)}
	}
	if !k.Last.IsZero() {
		t.Last = core.FormatTime(k.Last)
	}
	if t.Vital == "" && c.MayAt("services.control", t.object) {
		t.May = append(t.May, "run")
		// The ones of the system are protected: without them the server gets
		// no updates, or its logs fill the disk.
		if t.Group != units.System || c.MayAt("services.edit", t.object) {
			t.May = append(t.May, "pause", "change")
		}
	}
	return t, nil
}

func (m *Module) timers(c *core.Ctx, _ struct{}) ([]Timer, error) {
	out := []Timer{}
	l, err := m.present(c)
	if err != nil {
		return out, err
	}
	b, err := m.open(c)
	if err != nil {
		return out, err
	}
	defer b.Close()
	loaded, err := b.Find(c, nil, []string{"*.timer"})
	if err != nil {
		return out, err
	}
	files, err := b.Files(c, []string{"*.timer"})
	if err != nil {
		return out, err
	}
	names := map[string]bool{}
	for _, s := range loaded {
		names[s.Name] = s.Load != "not-found"
	}
	for n := range files {
		if units.Controllable(n) { // not the pattern of instances
			names[n] = true
		}
	}
	for n, ok := range names {
		if !ok {
			continue
		}
		u, err := b.Get(c, n, true)
		if errors.Is(err, units.ErrNoUnit) || err == nil && (u.Load == "not-found" || u.Name != n) {
			continue
		}
		if err != nil {
			return out, err
		}
		t, err := m.timer(c, b, u, l)
		if errors.Is(err, units.ErrNoUnit) {
			continue
		}
		if err != nil {
			return out, err
		}
		if c.MayAt("services.read", t.object) {
			out = append(out, t)
		}
	}
	markNear(out)
	slices.SortFunc(out, func(a, b Timer) int {
		x, y := "~", "~"
		if a.On && len(a.Next) > 0 {
			x = a.Next[0]
		}
		if b.On && len(b.Next) > 0 {
			y = b.Next[0]
		}
		if d := strings.Compare(x, y); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// markNear marks heavy timers that begin within a quarter of an hour.
func markNear(l []Timer) {
	at := func(t *Timer) (time.Time, bool) {
		if !t.On || !isHeavy(t.Unit) || len(t.Next) == 0 {
			return time.Time{}, false
		}
		x := core.ParseTime(t.Next[0])
		return x, !x.IsZero()
	}
	for i := range l {
		a, ok := at(&l[i])
		for j := range l {
			if b, ok2 := at(&l[j]); ok && ok2 && i != j && a.Sub(b).Abs() < 15*time.Minute {
				l[i].Near = append(l[i].Near, l[j].Name)
			}
		}
		slices.Sort(l[i].Near)
	}
}

// ClockIn is when a timer begins: a time in words, in the classic form or in
// systemd's notation, an interval, or a time after the start of the server.
type ClockIn struct {
	Unit      string `json:"unit"`
	When      string `json:"when,omitempty"`
	Every     int    `json:"every,omitempty"`     // minutes
	AfterBoot int    `json:"afterBoot,omitempty"` // minutes
	CatchUp   *bool  `json:"catchUp,omitempty"`
	Reset     bool   `json:"reset,omitempty"` // the original times
}

func (in ClockIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: in.Unit}
}

// rules reads a time in any of the three forms.
func rules(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	// The classic form first: systemd reads "0 3 * * *" in no way at all.
	e, err := when.Parse(s)
	if err == nil && !e.Start {
		return e.Calendar(), nil
	}
	if k, kerr := unitfile.ParseCalendar(s); kerr == nil {
		return []string{k.String()}, nil
	}
	f := fault.Spec("SVC-09-E1").With("field", "when")
	word, example := s, "every day at 3:00"
	if len(word) > 100 {
		word = strings.ToValidUTF8(word[:100], "") + "…"
	}
	f.Message = "“" + word + "” is not a time."
	var w *when.Wrong
	if errors.As(err, &w) {
		f = f.WithDetail(w.Text)
	}
	f.Next = "Write for example “" + example + "”, “monday at 5:30” or “0 3 * * *”."
	return nil, f
}

type clockOut struct {
	Words []Words  `json:"words"`
	Next  []string `json:"next"`
}

type whenIn struct {
	When string `json:"when"`
}

func (m *Module) registerTimers() {
	core.Handle(m.k, core.Action{Name: "services.timers", Feature: "SVC-09", Permission: "services.read", Risk: core.View, Timeout: 20 * time.Second}, m.timers)
	core.Handle(m.k, core.Action{Name: "services.timers.preview", Feature: "SVC-09", Permission: "services.read", Risk: core.View}, func(_ *core.Ctx, in whenIn) (clockOut, error) {
		out := clockOut{Words: []Words{}, Next: []string{}}
		l, err := rules(in.When)
		if err != nil {
			return out, err
		}
		for _, r := range l {
			w, _ := calendarWords(r)
			out.Words = append(out.Words, w)
		}
		if e, err := when.Parse(in.When); err == nil && e.Words() != "" {
			out.Words = []Words{{Kind: "text", Text: e.Words()}}
		}
		out.Next = upcoming(l, 5)
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "services.timers.set", Feature: "SVC-09", Timeout: time.Minute}, func(c *core.Ctx, in ClockIn) (Timer, error) {
		var none Timer
		now, err := m.changeable(c, in.Unit)
		if err != nil {
			return none, err
		}
		l, err := rules(in.When)
		if err != nil {
			return none, err
		}
		c.Note("unit", now.Unit)
		c.Note("before", now.Words)
		c.Note("when", map[string]any{"times": l, "every": in.Every, "afterBoot": in.AfterBoot, "catchUp": in.CatchUp, "original": in.Reset})
		if _, err := core.Call[helper.Written](c, c.Helper(), "svc.clock", helper.Clock{Unit: now.Unit, Calendar: l, Every: in.Every, AfterBoot: in.AfterBoot, CatchUp: in.CatchUp, Reset: in.Reset}); err != nil {
			return none, err
		}
		c.EmitFor("service.settings-changed", now.object, core.Data{"settings": []string{"times"}})
		return m.oneTimer(c, now.Unit)
	})
	core.Handle(m.k, core.Action{Name: "services.timers.pause", Feature: "SVC-09", Timeout: time.Minute}, func(c *core.Ctx, in pauseIn) (Timer, error) {
		var none Timer
		now, err := m.changeable(c, in.Unit)
		if err != nil {
			return none, err
		}
		c.Note("unit", now.Unit)
		c.Note("on", in.On)
		mode, action := helper.WhenNeeded, "stop"
		if in.On {
			mode, action = helper.WithServer, "start"
		}
		// A timer without a start of its own is only stopped or started.
		if _, err := core.Call[helper.Enabled](c, c.Helper(), "svc.enable", helper.Enable{Unit: now.Unit, Mode: mode}); err != nil && fault.From(err).Code != "SVC-03-E1" {
			return none, err
		}
		if _, err := core.Call[helper.Done](c, c.Helper(), "svc.control", helper.Control{Unit: now.Unit, Action: action}); err != nil {
			// Both or nothing.
			_, back := core.Call[helper.Enabled](c, c.Helper(), "svc.enable", helper.Enable{Unit: now.Unit, Mode: now.Mode})
			return none, errors.Join(err, back)
		}
		c.EmitFor("service.settings-changed", now.object, core.Data{"settings": []string{"start"}, "on": in.On})
		return m.oneTimer(c, now.Unit)
	})
}

type pauseIn struct {
	Unit string `json:"unit"`
	On   bool   `json:"on"`
}

func (in pauseIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: in.Unit}
}

// changeable is a timer that this person may change.
func (m *Module) changeable(c *core.Ctx, name string) (Timer, error) {
	t, err := m.oneTimer(c, name)
	switch {
	case err != nil:
		return t, err
	case !c.MayAt("services.read", t.object):
		return t, fault.NotFound()
	case t.Vital != "":
		return t, helper.Refused(t.Vital, t.Unit)
	case !c.MayAt("services.control", t.object):
		return t, fault.Forbidden("services.control")
	case !slices.Contains(t.May, "change"):
		return t, fault.New(403, "SVC-TIMER-SYSTEM", "This timer belongs to the system. Changing it needs the right to edit services.", "Ask an administrator.").With("permission", "services.edit")
	}
	return t, nil
}

func (m *Module) oneTimer(c *core.Ctx, name string) (Timer, error) {
	if !strings.HasSuffix(name, ".timer") {
		return Timer{}, fault.Invalid("unit", "Choose a timer.")
	}
	ctx, cancel := context.WithTimeout(c, patient)
	defer cancel()
	l, err := m.present(ctx)
	if err != nil {
		return Timer{}, err
	}
	b, err := m.open(ctx)
	if err != nil {
		return Timer{}, err
	}
	defer b.Close()
	u, err := b.Resolve(ctx, name)
	if errors.Is(err, units.ErrNoUnit) || err == nil && !strings.HasSuffix(u.Name, ".timer") {
		return Timer{}, errGone
	}
	if err != nil {
		return Timer{}, err
	}
	return m.timer(c, b, u, l)
}
