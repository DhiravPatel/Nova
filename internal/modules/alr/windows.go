package alr

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// What a quiet time covers.
const (
	forServer  = "server"
	forProject = "project"
	forRule    = "rule"
	forPerson  = "person"

	daily  = "daily"
	weekly = "weekly"
)

const (
	shortWindow = 5 * time.Minute
	longWindow  = 30 * 24 * time.Hour
	farWindow   = 366 * 24 * time.Hour
	mostWindows = 200
	mostKept    = 200 // alerts that one quiet time remembers
	// What NOVA opens by itself ends by itself, even if nobody says so.
	longestAuto = 2 * time.Hour
)

// Window is a quiet time (ALR-06): what it covers, from when to when, and why.
type Window struct {
	ID  string `json:"id"`
	For string `json:"for"`
	// Target is the project, rule or person; empty for the server.
	Target core.Object `json:"target"`
	From   string      `json:"from"`
	Until  string      `json:"until"` // end of the first turn
	// Repeat is empty, daily or weekly. The turns are counted in Zone, so that
	// ten in the evening stays ten in the evening.
	Repeat string `json:"repeat,omitempty"`
	Days   []int  `json:"days,omitempty"` // 0 is Sunday; for weekly ones
	Zone   string `json:"zone,omitempty"`
	End    string `json:"end"` // of all turns
	// Hold also holds back critical alerts.
	Hold   bool   `json:"hold"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	// Auto: NOVA opened it for planned work, for these things only.
	Auto    bool          `json:"auto,omitempty"`
	Objects []core.Object `json:"objects,omitempty"`
	// Key lets the work that opened it close it again.
	Key string `json:"key,omitempty"`
	// Kept are the alerts that it held back in the present turn.
	Kept []Kept `json:"kept"`
	// Closed is when the last turn ended, for the summary.
	Closed string `json:"closed,omitempty"`
}

// Kept is one alert that nobody was told about.
type Kept struct {
	At       string      `json:"at"`
	Rule     string      `json:"rule"`
	Title    string      `json:"title"`
	Severity string      `json:"severity"`
	Object   core.Object `json:"object"`
}

func (w *Window) zone() *time.Location {
	if l, err := time.LoadLocation(w.Zone); err == nil {
		return l
	}
	return time.UTC
}

// turn returns the turn in which now lies, or the next one. ok is false when
// there is none any more.
func (w *Window) turn(now time.Time) (from, until time.Time, ok bool) {
	a, b, end := core.ParseTime(w.From), core.ParseTime(w.Until), core.ParseTime(w.End)
	if w.Repeat == "" {
		return a, b, now.Before(b)
	}
	z := w.zone()
	a, b = a.In(z), b.In(z)
	length := b.Sub(a)
	day := now.In(z).AddDate(0, 0, -1-int(length/(24*time.Hour))) // one from yesterday may still run
	if day.Before(a) {
		day = a
	}
	for range 40 {
		f := time.Date(day.Year(), day.Month(), day.Day(), a.Hour(), a.Minute(), 0, 0, z)
		u := f.Add(length)
		if !f.Before(a) && !f.After(end) && u.After(now) && (w.Repeat == daily || slices.Contains(w.Days, int(f.Weekday()))) {
			if u.After(end) {
				u = end
			}
			return f, u, u.After(now)
		}
		if f.After(end) {
			break
		}
		day = day.AddDate(0, 0, 1)
	}
	return a, b, false
}

func (w *Window) open(now time.Time) bool {
	f, u, ok := w.turn(now)
	return ok && !now.Before(f) && now.Before(u)
}

// covers tells whether an alert lies within what the window names. Things
// beside it are reported as always.
func (w *Window) covers(a *Alert) bool {
	if len(w.Objects) > 0 {
		return slices.ContainsFunc(w.Objects, func(o core.Object) bool {
			if o.Kind == "project" {
				return o.ID == a.Object.Project && planned(a.Rule)
			}
			return o.Kind == a.Object.Kind && (o.ID == a.Object.ID || o.Name != "" && o.Name == a.Object.Name) || o.ID == "" && o.Kind == "server" && planned(a.Rule)
		})
	}
	switch w.For {
	case forServer:
		return true
	case forProject:
		return a.Object.Project == w.Target.ID
	case forRule:
		return a.Rule == w.Target.ID
	}
	return false
}

// planned are the rules that a restart or a release sets off.
func planned(rule string) bool {
	return slices.Contains([]string{svcFailed, unhealthy, restarting, noAnswer, cpuBusy, memPress, schedule}, rule)
}

// silenced tells whether a quiet time holds an alert back, and notes it there.
// A channel that does not work is never silenced: without it nobody would
// learn of anything.
func (m *Module) silenced(a *Alert, now time.Time) bool {
	if a.Rule == channelBad || a.Rule == auditFails {
		return false
	}
	// A project at rest is meant to be silent (PRJ-11). What is still wrong is
	// reported when it wakes up.
	if r, ok := core.Use[interface{ Resting(project string) bool }](m.k, "prj.where"); ok && a.Object.Project != "" && planned(a.Rule) && r.Resting(a.Object.Project) {
		return true
	}
	for _, w := range m.windows {
		if w.For == forPerson || !w.open(now) || !w.covers(a) || a.Severity == Critical && !w.Hold && !w.Auto {
			continue
		}
		if a.State == Pending && !slices.ContainsFunc(w.Kept, func(k Kept) bool {
			return k.Rule == a.Rule && k.Object.Kind == a.Object.Kind && k.Object.ID == a.Object.ID
		}) && len(w.Kept) < mostKept {
			w.Kept = append(w.Kept, Kept{core.FormatTime(now), a.Rule, a.Title, a.Severity, a.Object})
			m.saveWindow(context.Background(), w)
		}
		return true
	}
	return false
}

// quietFor tells whether the owner of a channel has a quiet time now.
func (m *Module) quietFor(person, severity string, now time.Time) *Window {
	for _, w := range m.windows {
		if w.For == forPerson && w.Target.ID == person && (severity != Critical || w.Hold) && w.open(now) {
			return w
		}
	}
	return nil
}

func (m *Module) saveWindow(ctx context.Context, w *Window) {
	b, _ := json.Marshal(w)
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO alr_window VALUES (?,?,?) ON CONFLICT DO UPDATE SET info=excluded.info, ends_at=excluded.ends_at`, w.ID, string(b), w.End); err != nil {
		m.k.Log.Error("quiet time was not stored", "err", err)
	}
}

func (m *Module) loadWindows(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT info FROM alr_window`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m.windows = nil
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		w := &Window{}
		if err := json.Unmarshal([]byte(s), w); err != nil {
			return err
		}
		m.windows = append(m.windows, w)
		// One that ended while NOVA was off still gets its summary.
		if f, _, _ := w.turn(m.now()); w.Closed == "" && !m.now().Before(f) {
			m.was[w.ID] = true
		}
	}
	return rows.Err()
}

// windowsTurn notices beginnings and ends.
func (m *Module) windowsTurn(ctx context.Context, now time.Time) {
	m.windows = slices.DeleteFunc(m.windows, func(w *Window) bool {
		open := w.open(now)
		switch was := m.was[w.ID]; {
		case open && !was:
			w.Closed = ""
			w.Kept = nil
			m.was[w.ID] = true
			m.saveWindow(ctx, w)
			_, u, _ := w.turn(now)
			m.k.Emit("alert.window-started", core.Object{Kind: "alert-window", ID: w.ID, Name: w.title()}, core.Data{"scope": w.For, "target": w.Target.Name, "until": core.FormatTime(u), "auto": w.Auto, "hold": w.Hold})
			m.changed()
		case !open && was:
			delete(m.was, w.ID)
			w.Closed = core.FormatTime(now)
			m.saveWindow(ctx, w)
			m.summary(ctx, w, now)
			m.changed()
		}
		// Kept for a day, so that the page can show what happened in it.
		if _, _, again := w.turn(now); !again && w.Closed != "" && now.Sub(core.ParseTime(w.Closed)) > 24*time.Hour {
			if _, err := m.k.Records.Exec(ctx, `DELETE FROM alr_window WHERE id=?`, w.ID); err == nil {
				return true
			}
		}
		return false
	})
}

func (w *Window) title() string {
	switch {
	case w.Auto:
		return w.Reason
	case w.For == forServer:
		return "the whole server"
	case w.Target.Name != "":
		return w.Target.Name
	}
	return w.Target.ID
}

// broken are the things held back that are still there.
func (m *Module) broken(w *Window, now time.Time) (out []string) {
	for _, k := range w.Kept {
		p := m.pending[key(k.Rule, k.Object)]
		if a := m.live[key(k.Rule, k.Object)]; p != nil && p.clearSince.IsZero() || a != nil && a.active() {
			out = append(out, k.Title)
		}
	}
	return out
}

// summary tells at the end what was held back and what is still broken; that
// last part is the valuable one.
func (m *Module) summary(ctx context.Context, w *Window, now time.Time) {
	if len(w.Kept) == 0 {
		return
	}
	still := m.broken(w, now)
	sev, body := dsk.Info, plural(len(w.Kept), "alert was held back.", "alerts were held back.")
	if len(still) > 0 {
		sev = dsk.Warning
		body += " Still there: " + strings.Join(still[:min(3, len(still))], " ")
		if len(still) > 3 {
			body += fmt.Sprintf(" And %d more.", len(still)-3)
		}
	} else {
		body += " All of them are over."
	}
	title := fmt.Sprintf("The quiet time for %s has ended.", w.title())
	if w.For == forPerson {
		l, err := m.channels(ctx, `WHERE removed_at='' AND proven_at<>'' AND person=?`, w.Target.ID)
		if err == nil {
			for _, ch := range l {
				msg := m.message("summary", nil)
				msg.Title, msg.Note = "Your quiet time has ended.", body
				_ = m.enqueue(ctx, ch.ID, msg)
			}
		}
		return
	}
	d, ok := deskOf(m.k)
	if !ok {
		return
	}
	n := dsk.Note{Cause: "alr.window:" + w.ID, Need: "alerts.read", Severity: sev, Kind: dsk.KindNews, Module: "ALR", Title: title, Body: body,
		Object: core.Object{Kind: "alert-window", ID: w.ID, Name: w.title()}}
	if p := w.project(); p != "" {
		n.Project = dsk.Project{ID: p}
	}
	if !w.Auto && w.Repeat == "" {
		n.Actions = []dsk.NoteAction{{Label: "One hour more", Action: "alerts.window.extend", Input: map[string]any{"id": w.ID, "minutes": 60}}}
	}
	m.after = append(m.after, func() { m.told(d.TellAll(ctx, n)) })
}

func (w *Window) project() string {
	if w.For == forProject {
		return w.Target.ID
	}
	for _, o := range w.Objects {
		if o.Kind == "project" {
			return o.ID
		}
		if o.Project != "" {
			return o.Project
		}
	}
	return ""
}

type windowIn struct {
	ID     string `json:"id"` // empty for a new one
	For    string `json:"for"`
	Target string `json:"target"`
	// From is empty for "from now".
	From    string `json:"from"`
	Minutes int    `json:"minutes"`
	Repeat  string `json:"repeat"`
	Days    []int  `json:"days"`
	Zone    string `json:"zone"`
	End     string `json:"end"`
	Hold    bool   `json:"hold"`
	Reason  string `json:"reason"`
}

func (m *Module) noEnd() error {
	return fault.Spec("ALR-06-E1").With("field", "minutes").With("suggest", 120)
}

// plan checks a wish and turns it into a window.
func (m *Module) plan(c *core.Ctx, in windowIn) (*Window, error) {
	now := m.now().Truncate(time.Second)
	w := &Window{ID: in.ID, For: in.For, Hold: in.Hold, Reason: strings.TrimSpace(in.Reason), By: c.Person.Name, Repeat: in.Repeat, Zone: in.Zone, Kept: []Kept{}}
	if n := utf8.RuneCountInString(w.Reason); n == 0 || n > 300 {
		return nil, fault.Invalid("reason", "Say in a few words why it is quiet, so that others understand it.")
	}
	if in.Minutes <= 0 {
		return nil, m.noEnd()
	}
	length := time.Duration(in.Minutes) * time.Minute
	if length < shortWindow || length > longWindow {
		return nil, fault.Invalid("minutes", "Choose between 5 minutes and 30 days.")
	}
	from, kept := now, false
	if in.From != "" {
		t, err := time.Parse(time.RFC3339, in.From)
		if err == nil && in.ID != "" { // a change may keep the beginning, also a past one
			m.mu.Lock()
			if old := m.window(in.ID); old != nil {
				if b := core.ParseTime(old.From); b.Truncate(time.Minute).Equal(t.Truncate(time.Minute)) {
					t, kept = b, true
				}
			}
			m.mu.Unlock()
		}
		if err != nil || !kept && t.Before(now.Add(-time.Hour)) || t.Add(length).After(now.Add(farWindow)) {
			return nil, fault.Invalid("from", "Choose a time from now up to a year ahead.")
		}
		from = t
	}
	w.From, w.Until = core.FormatTime(from), core.FormatTime(from.Add(length))
	w.End = w.Until
	switch in.Repeat {
	case "":
		if in.End != "" || len(in.Days) > 0 {
			return nil, fault.Invalid("repeat", "Choose how it repeats.")
		}
	case daily, weekly:
		if _, err := time.LoadLocation(in.Zone); err != nil || in.Zone == "" || in.Zone == "Local" {
			return nil, fault.Invalid("zone", "This time zone is not known.")
		}
		if in.End == "" {
			return nil, m.noEnd()
		}
		t, err := time.Parse(time.RFC3339, in.End)
		if err != nil || !t.After(from) || t.After(now.Add(farWindow)) {
			return nil, fault.Invalid("end", "Choose an end within a year.")
		}
		w.End = core.FormatTime(t)
		if length > 24*time.Hour || in.Repeat == weekly && length > 7*24*time.Hour {
			return nil, fault.Invalid("minutes", "A repeated quiet time lasts at most a day.")
		}
		if in.Repeat == weekly {
			if len(in.Days) == 0 || len(in.Days) > 7 || slices.ContainsFunc(in.Days, func(d int) bool { return d < 0 || d > 6 }) {
				return nil, fault.Invalid("days", "Choose the days of the week.")
			}
			w.Days = slices.Compact(slices.Sorted(slices.Values(in.Days)))
		}
	default:
		return nil, fault.Invalid("repeat", "Choose once, daily or weekly.")
	}
	var err error
	if w.Target, err = m.target(c, in); err != nil {
		return nil, err
	}
	return w, nil
}

// target finds what a window is about and asks whether the person may silence
// it. Everything that reaches beyond one project needs the right on the whole
// server.
func (m *Module) target(c *core.Ctx, in windowIn) (core.Object, error) {
	whole := func() error {
		if !c.MayAll("alerts.manage") {
			return fault.New(403, "NO-PERMISSION", "You may only plan quiet times for your projects.", "Choose a project, or ask an administrator.")
		}
		return nil
	}
	switch in.For {
	case forServer:
		if in.Target != "" {
			return core.Object{}, fault.Invalid("target", "The server needs no name.")
		}
		return core.Object{Kind: "server"}, whole()
	case forProject:
		for _, p := range m.projects() {
			if p.ID == in.Target && c.MayIn("alerts.manage", p.ID) {
				return p, nil
			}
		}
		return core.Object{}, fault.Invalid("target", "This project does not exist.")
	case forRule:
		m.mu.Lock()
		r := m.rule(in.Target)
		m.mu.Unlock()
		if r == nil {
			return core.Object{}, fault.Invalid("target", "This rule does not exist.")
		}
		return core.Object{Kind: "alert-rule", ID: r.ID, Name: r.Name}, whole()
	case forPerson:
		if in.Target != c.Person.ID {
			if err := whole(); err != nil {
				return core.Object{}, err
			}
		}
		p, err := m.k.IDs.Person(c, in.Target)
		if err != nil {
			return core.Object{}, fault.Invalid("target", "This person does not exist.")
		}
		return core.Object{Kind: "person", ID: p.ID, Name: p.Name}, nil
	}
	return core.Object{}, fault.Invalid("for", "Choose server, project, rule or person.")
}

func (m *Module) projects() []core.Object {
	if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
		return w.All()
	}
	return nil
}

// maySee and mayChange hold a window within the limits of a person.
func (w *Window) maySee(c *core.Ctx) bool {
	if w.For == forPerson && w.Target.ID == c.Person.ID {
		return true
	}
	if p := w.project(); p != "" {
		return c.MayIn("alerts.read", p)
	}
	return c.MayAll("alerts.read")
}

func (w *Window) mayChange(c *core.Ctx) bool {
	if w.For == forPerson && w.Target.ID == c.Person.ID {
		return true
	}
	if p := w.project(); p != "" {
		return c.MayIn("alerts.manage", p)
	}
	return c.MayAll("alerts.manage")
}

type windowOut struct {
	*Window
	Open      bool   `json:"open"`
	Next      string `json:"next,omitempty"` // beginning of the present or next turn
	NextUntil string `json:"nextUntil,omitempty"`
	Still     int    `json:"still"`
	Change    bool   `json:"change"`
}

func (m *Module) windowsNow(c *core.Ctx) []windowOut {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := []windowOut{}
	for _, w := range m.windows {
		if !w.maySee(c) {
			continue
		}
		x := *w
		x.Kept = slices.DeleteFunc(slices.Clone(w.Kept), func(k Kept) bool { return !c.MayAt("alerts.read", k.Object) })
		if x.Kept == nil {
			x.Kept = []Kept{}
		}
		f, u, ok := w.turn(now)
		o := windowOut{Window: &x, Open: w.open(now), Still: len(m.broken(&x, now)), Change: w.mayChange(c)}
		if ok {
			o.Next, o.NextUntil = core.FormatTime(f), core.FormatTime(u)
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b windowOut) int {
		if a.Open != b.Open {
			return map[bool]int{true: -1, false: 1}[a.Open]
		}
		return strings.Compare(a.Next, b.Next)
	})
	return out
}

func (m *Module) window(id string) *Window {
	for _, w := range m.windows {
		if w.ID == id {
			return w
		}
	}
	return nil
}

func (m *Module) windowActions() {
	act := func(name string, risk core.Risk) core.Action {
		return core.Action{Name: name, Feature: "ALR-06", Permission: "alerts.manage", Risk: risk}
	}
	core.Handle(m.k, core.Action{Name: "alerts.windows", Feature: "ALR-06", Permission: "alerts.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]windowOut, error) {
		return m.windowsNow(c), nil
	})
	core.Handle(m.k, act("alerts.window.set", core.Change), func(c *core.Ctx, in windowIn) (*Window, error) {
		w, err := m.plan(c, in)
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if in.ID != "" {
			old := m.window(in.ID)
			if old == nil || !old.maySee(c) {
				return nil, fault.NotFound()
			}
			if !old.mayChange(c) || old.Auto {
				return nil, fault.New(403, "NO-PERMISSION", "You may not change this quiet time.", "Ask the person who planned it.")
			}
			w.Kept = old.Kept
			c.Note("before", old.brief())
			*old = *w
			w = old
		} else {
			n := 0
			for _, x := range m.windows {
				if !x.Auto {
					n++
				}
			}
			if n >= mostWindows {
				return nil, fault.New(409, "ALR-TOO-MANY", "There are already 200 quiet times.", "Remove some that are over.")
			}
			w.ID = core.NewID()
			m.windows = append(m.windows, w)
		}
		c.Target = core.Object{Kind: "alert-window", ID: w.ID, Name: w.title(), Project: w.project()}
		c.Note("window", w.brief())
		m.saveWindow(c, w)
		m.poke()
		m.changed()
		x := *w
		x.Kept = []Kept{}
		return &x, nil
	})
	core.Handle(m.k, act("alerts.window.extend", core.Change), func(c *core.Ctx, in struct {
		ID      string `json:"id"`
		Minutes int    `json:"minutes"`
	}) (*Window, error) {
		if in.Minutes < 5 || in.Minutes > 7*24*60 {
			return nil, fault.Invalid("minutes", "Choose between 5 minutes and 7 days.")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		w, err := m.changeable(c, in.ID)
		if err != nil {
			return nil, err
		}
		if w.Repeat != "" {
			return nil, fault.New(409, "ALR-REPEATED", "A repeated quiet time cannot be extended.", "Change it, or plan a new one from now.")
		}
		now := m.now()
		base := core.ParseTime(w.Until)
		if base.Before(now) { // its end was announced; it goes on from now
			base = now
			w.From = core.FormatTime(now)
		}
		until := base.Add(time.Duration(in.Minutes) * time.Minute)
		if until.Sub(core.ParseTime(w.From)) > longWindow {
			return nil, fault.Invalid("minutes", "A quiet time lasts at most 30 days.")
		}
		w.Until, w.End, w.Closed = core.FormatTime(until), core.FormatTime(until), ""
		c.Note("until", w.Until)
		m.saveWindow(c, w)
		m.poke()
		m.changed()
		if d, ok := deskOf(m.k); ok {
			_ = d.Settle(c, "alr.window:"+w.ID, c.Person.Name)
		}
		x := *w
		x.Kept = []Kept{}
		return &x, nil
	})
	core.Handle(m.k, act("alerts.window.end", core.Change), func(c *core.Ctx, in alertRef) (struct{}, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		w, err := m.changeable(c, in.ID)
		if err != nil {
			return struct{}{}, err
		}
		m.closeWindow(c, w)
		return struct{}{}, nil
	})
}

// brief is what the audit log keeps: window, person and reason.
func (w *Window) brief() map[string]any {
	return map[string]any{"for": w.For, "target": w.Target.Name, "from": w.From, "until": w.Until, "repeat": w.Repeat, "end": w.End, "hold": w.Hold, "reason": w.Reason}
}

func (m *Module) changeable(c *core.Ctx, id string) (*Window, error) {
	w := m.window(id)
	if w == nil || !w.maySee(c) {
		return nil, fault.NotFound()
	}
	c.Target = core.Object{Kind: "alert-window", ID: w.ID, Name: w.title(), Project: w.project()}
	if !w.mayChange(c) {
		return nil, fault.New(403, "NO-PERMISSION", "You may not change this quiet time.", "Ask the person who planned it.")
	}
	c.Note("window", w.brief())
	return w, nil
}

// closeWindow ends a window now. One that has not begun simply goes.
func (m *Module) closeWindow(ctx context.Context, w *Window) {
	now := m.now()
	if !m.was[w.ID] {
		if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `DELETE FROM alr_window WHERE id=?`, w.ID); err != nil {
			m.k.Log.Error("quiet time was not removed", "err", err)
			return
		}
		m.windows = slices.DeleteFunc(m.windows, func(x *Window) bool { return x == w })
	} else {
		w.Repeat, w.Days = "", nil
		w.Until, w.End = core.FormatTime(now), core.FormatTime(now)
		if core.ParseTime(w.From).After(now) {
			w.From = w.Until
		}
		m.saveWindow(ctx, w)
	}
	m.poke()
	m.changed()
}

// Work is planned work of another module, such as a release or an update.
type Work struct {
	// Key names the work, so that a second call replaces the first.
	Key string
	// Objects are exactly the things concerned. A project stands for what
	// failing parts of it would report, a server without an ID for the same on
	// the whole machine.
	Objects []core.Object
	For     time.Duration // the longest time; at most two hours
	Reason  string        // a whole phrase such as "the release of shop"
	By      string
}

// Pause opens a small quiet time for planned work. The function that it
// returns ends it. Critical alerts about these things wait as well, because a
// restarted service is meant to be away; whatever is still broken at the end is
// reported then.
func (m *Module) Pause(ctx context.Context, w Work) (end func()) {
	if len(w.Objects) == 0 || w.Key == "" {
		return func() {}
	}
	now := m.now()
	x := &Window{For: forProject, From: core.FormatTime(now), Reason: w.Reason, By: w.By, Auto: true, Objects: w.Objects, Key: w.Key, Kept: []Kept{}}
	x.Until = core.FormatTime(now.Add(min(max(w.For, time.Minute), longestAuto)))
	x.End = x.Until
	if w.Objects[0].Kind == "server" {
		x.For = forServer
	} else {
		x.Target = w.Objects[0]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.windows, func(o *Window) bool { return o.Key == w.Key && o.open(now) }); i >= 0 {
		x.ID, x.Kept = m.windows[i].ID, m.windows[i].Kept
		*m.windows[i] = *x
	} else { // the limit is for what people plan; these end by themselves
		x.ID = core.NewID()
		m.windows = append(m.windows, x)
	}
	m.saveWindow(ctx, x)
	m.poke()
	return func() { m.Resume(context.WithoutCancel(ctx), w.Key) }
}

// Resume ends the quiet time of a work.
func (m *Module) Resume(ctx context.Context, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range slices.Clone(m.windows) {
		if w.Key == key && key != "" && w.open(m.now()) {
			m.closeWindow(ctx, w)
		}
	}
}

// listenWindows opens windows for what other modules announce.
func (m *Module) listenWindows() {
	rest := func(o core.Object) core.Object {
		if o.Project != "" {
			return core.Object{Kind: "project", ID: o.Project}
		}
		return o
	}
	m.k.On("deployment.started", func(ctx context.Context, e core.Event) {
		m.Pause(ctx, Work{Key: "release:" + e.Object.ID + "@" + e.Object.Env, Objects: []core.Object{rest(e.Object)}, For: 30 * time.Minute, Reason: "the release of " + e.Object.Name, By: text(e.Data, "person")})
	})
	// A release that failed has no event of its own; its window ends with its
	// job, or after half an hour.
	m.k.Jobs.OnEnd(func(j core.JobInfo) {
		if j.Object.Kind == "app" && strings.HasPrefix(j.Kind, "releases.") {
			m.Resume(context.Background(), "release:"+j.Object.ID+"@"+j.Object.Env)
		}
	})
	for _, n := range []string{"deployment.switched", "deployment.rolled-back", "deployment.reversed"} {
		m.k.On(n, func(ctx context.Context, e core.Event) { m.Resume(ctx, "release:"+e.Object.ID+"@"+e.Object.Env) })
	}
	m.k.On("server.restarting", func(ctx context.Context, e core.Event) {
		m.Pause(ctx, Work{Key: "restart", Objects: []core.Object{{Kind: "server"}}, For: 15 * time.Minute, Reason: "the restart of the server", By: text(e.Data, "person", "by")})
		m.away(ctx, 15*time.Minute)
	})
	m.k.On("server.started", func(ctx context.Context, _ core.Event) { m.Resume(ctx, "restart"); m.back() })
}
