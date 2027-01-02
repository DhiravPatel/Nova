package alr

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
)

// fullMon also knows curves and events, for own rules.
type fullMon struct {
	*fakeMon
	value   float64
	known   mon.Known
	past    []history.Point
	times   []time.Time
	trouble []mon.Trouble

	near      []mon.Near
	blind     bool
	undecided []string
}

func (f *fullMon) Curves() []mon.Curve {
	return []mon.Curve{{Name: "cpu", Title: "The use of the processor", Unit: "percent", Group: "server", Object: core.Object{Kind: "server", ID: "server"}},
		{Name: "unit:container/shop-web/memory", Title: "The memory of shop-web", Unit: "bytes", Group: "container", Coarse: true, Object: core.Object{Kind: "container", ID: "container:1", Name: "shop-web", Project: "shop"}}}
}
func (f *fullMon) Value(string) (float64, mon.Known) { return f.value, f.known }
func (f *fullMon) Past(context.Context, string, time.Time, time.Time, int) ([]history.Point, error) {
	return f.past, nil
}
func (f *fullMon) Events() map[string]string {
	return map[string]string{"process.ended": "processes.read", "login.unusual": "security.read"}
}
func (f *fullMon) Times(context.Context, string, string, time.Time) ([]time.Time, error) {
	return f.times, nil
}
func (f *fullMon) Troubles() []mon.Trouble { return f.trouble }

func full(t testing.TB) (*bench, *fullMon) {
	b := setup(t)
	f := &fullMon{fakeMon: b.mon, value: 10}
	b.m.mon = f
	return b, f
}

func box(i int) core.Object {
	return core.Object{Kind: "container", ID: fmt.Sprintf("c%04d", i), Name: fmt.Sprintf("web-%d", i), Project: "p"}
}

// Thousands of events of one rule are a few alerts, one message on the
// desktop and one message outside.
func TestALR08_T01_ThousandsOfEvents(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	before := len(b.notes())
	at := time.Now()
	for range 3 {
		for i := range 3000 {
			b.m.Raise(unhealthy, box(i), 0, "")
		}
	}
	b.run(6 * time.Minute)
	if d := time.Since(at); d > 10*time.Second {
		t.Fatalf("took %s", d)
	}
	o := b.overview()
	if len(o.Open) > most+1 {
		t.Fatalf("%d alerts", len(o.Open))
	}
	i := slices.IndexFunc(o.Open, func(a *Alert) bool { return a.Many > 0 })
	if i < 0 || o.Open[i].Many < 100 {
		t.Fatalf("nothing stands for the others: %+v", o.Open)
	}
	if n := len(b.notes()) - before; n < 1 || n > 2 {
		t.Fatalf("%d messages on the desktop", n)
	}
	if n := len(b.sent()); n < 1 || n > 2 {
		t.Fatalf("%d messages outside", n)
	}
	b.m.mu.Lock()
	held := len(b.m.held)
	b.m.mu.Unlock()
	if held > mostHeld+1 {
		t.Fatalf("%d conditions in memory", held)
	}
	// All of them end together and nothing stays behind.
	for i := range 3000 {
		b.m.Clear(unhealthy, box(i))
	}
	b.m.Clear(unhealthy, core.Object{Kind: "server", ID: "more"})
	b.run(3 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatalf("%d alerts stay", len(o.Open))
	}
	if n := len(b.sent()); n > 5 {
		t.Fatalf("%d messages outside after the end", n)
	}
}

// The same event thousands of times, over the real way of events.
func TestALR08_OneThingAgainAndAgain(t *testing.T) {
	b := setup(t)
	for range 4000 {
		b.Emit("container.unhealthy", box(1), core.Data{})
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		b.m.mu.Lock()
		h := b.m.held[key(unhealthy, box(1))]
		n := 0
		if h != nil {
			n = h.count
		}
		b.m.mu.Unlock()
		if n > 100 {
			break
		}
	}
	b.run(6 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].Count < 100 {
		t.Fatalf("%+v", o.Open)
	}
}

// A full disk explains why a service fails: one message with the cause.
func TestALR08_T03_CauseAndConsequence(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.disk = 97
	b.run(70 * time.Second)
	b.m.Raise(svcFailed, core.Object{Kind: "service", ID: "a.service", Name: "a.service"}, 0, "")
	b.run(2 * time.Minute)
	o := b.overview()
	if len(o.Open) != 2 || len(b.sent()) != 1 {
		t.Fatalf("%d alerts, %d messages: %s", len(o.Open), len(b.sent()), b.sent())
	}
	i := slices.IndexFunc(o.Open, func(a *Alert) bool { return a.Rule == svcFailed })
	a, c := o.Open[i], o.Open[1-i]
	if a.Cause != c.ID || !a.Quiet {
		t.Fatalf("%+v", a)
	}
	var d struct {
		Above *brief
		Below []brief
	}
	b.As("Owner").Do("alerts.get", getIn{ID: a.ID}, "", &d)
	if d.Above == nil || d.Above.ID != c.ID {
		t.Fatalf("%+v", d)
	}
	b.As("Owner").Do("alerts.get", getIn{ID: c.ID}, "", &d)
	if len(d.Below) != 1 {
		t.Fatalf("%+v", d)
	}
	// The cause goes, the consequence stays: now it speaks for itself.
	b.disk = 20
	b.run(3 * time.Minute)
	if s := b.sent(); len(s) < 2 || !strings.Contains(string(s[len(s)-1].Body)+string(s[len(s)-2].Body), `service \"a\"`) {
		t.Fatalf("%d messages, the last: %s", len(s), s[len(s)-1].Body)
	}
}

func TestALR08_T05_UnfittingValues(t *testing.T) {
	b := setup(t)
	for _, in := range []floodsIn{{By: "moon", Repeat: "never"}, {By: "cause", Repeat: "always"}, {By: "cause", Repeat: "often", Minutes: 1}} {
		b.As("Owner").Refused("alerts.floods.set", in, "", "INVALID")
	}
	b.As("Viewer").Refused("alerts.floods.set", floodsIn{By: "off", Repeat: "never"}, "", "NO-PERMISSION")
	b.As("Owner").Do("alerts.floods.set", floodsIn{By: "off", Repeat: "never"}, "", nil)
}

func TestALR06_T01_QuietTime(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	f := b.As("Owner").Refused("alerts.window.set", windowIn{For: forServer, Reason: "Work on the disks"}, "", "ALR-06-E1")
	if f.Data["suggest"] == nil {
		t.Fatalf("%+v", f)
	}
	var w Window
	b.As("Owner").Do("alerts.window.set", windowIn{For: forServer, Minutes: 60, Reason: "Work on the disks"}, "", &w)
	b.step()
	b.mem, b.disk = 30, 96 // one warning, one critical
	b.run(10 * time.Minute)
	if s := b.sent(); len(s) != 1 || !strings.Contains(string(s[0].Body), "96 percent") {
		t.Fatalf("%d messages", len(s)) // ALR-R3
	}
	var l []windowOut
	b.As("Viewer").Do("alerts.windows", nil, "", &l)
	if len(l) != 1 || !l[0].Open || len(l[0].Kept) != 1 || l[0].Still != 1 || l[0].Change {
		t.Fatalf("%+v", l)
	}
	b.run(55 * time.Minute)
	n := b.notes()
	if !slices.ContainsFunc(n, func(x struct{ Title, Body, Severity string }) bool {
		return strings.Contains(x.Title, "has ended") && strings.Contains(x.Body, "Still there")
	}) {
		t.Fatalf("%+v", n)
	}
	if s := b.sent(); len(s) != 2 {
		t.Fatalf("what is still broken was not reported: %d", len(s))
	}
}

func TestALR06_OnlyWhatItNames(t *testing.T) {
	b := setup(t)
	now := b.m.now()
	end := b.m.Pause(context.Background(), Work{Key: "x", Objects: []core.Object{{Kind: "service", ID: "a.service"}}, For: time.Hour, Reason: "the update"})
	in, out := &Alert{Rule: svcFailed, Severity: Critical, Object: core.Object{Kind: "service", ID: "a.service"}}, &Alert{Rule: svcFailed, Severity: Critical, Object: core.Object{Kind: "service", ID: "b.service"}}
	ask := func(a *Alert) bool { b.m.mu.Lock(); defer b.m.mu.Unlock(); return b.m.silenced(a, now) }
	if !ask(in) || ask(out) {
		t.Fatal("a small window covers the wrong things")
	}
	if ask(&Alert{Rule: auditFails, Severity: Critical, Object: in.Object}) {
		t.Fatal("the audit log is never silent")
	}
	end()
	if ask(in) {
		t.Fatal("still quiet")
	}
}

func TestALR06_NightsAcrossTheClockChange(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	w := &Window{From: core.FormatTime(time.Date(2026, 3, 1, 22, 0, 0, 0, berlin)), Until: core.FormatTime(time.Date(2026, 3, 2, 6, 0, 0, 0, berlin)), Repeat: daily, Zone: "Europe/Berlin", End: core.FormatTime(time.Date(2026, 12, 1, 0, 0, 0, 0, berlin))}
	for at, want := range map[time.Time]bool{
		time.Date(2026, 3, 1, 21, 59, 0, 0, berlin): false, time.Date(2026, 3, 1, 23, 0, 0, 0, berlin): true, time.Date(2026, 3, 10, 5, 59, 0, 0, berlin): true, time.Date(2026, 3, 10, 6, 1, 0, 0, berlin): false,
		time.Date(2026, 7, 10, 22, 1, 0, 0, berlin): true, time.Date(2026, 7, 10, 21, 59, 0, 0, berlin): false, time.Date(2026, 12, 2, 23, 0, 0, 0, berlin): false,
	} {
		if w.open(at) != want {
			t.Errorf("%s: %v", at, !want)
		}
	}
}

func TestALR06_T05_UnfittingValues(t *testing.T) {
	b := setup(t)
	ok := windowIn{For: forServer, Minutes: 60, Reason: "x"}
	for name, change := range map[string]func(*windowIn){
		"for": func(w *windowIn) { w.For = "world" }, "short": func(w *windowIn) { w.Minutes = 1 }, "long": func(w *windowIn) { w.Minutes = 50_000 }, "no reason": func(w *windowIn) { w.Reason = " " },
		"past": func(w *windowIn) { w.From = "2001-01-01T00:00:00Z" }, "rule": func(w *windowIn) { w.For, w.Target = forRule, "nothing" }, "person": func(w *windowIn) { w.For, w.Target = forPerson, "nobody" },
		"zone": func(w *windowIn) {
			w.Repeat, w.Zone, w.End = daily, "Moon/Crater", core.FormatTime(b.now.Add(99*time.Hour))
		}, "days": func(w *windowIn) { w.Repeat, w.Zone, w.End = weekly, "UTC", core.FormatTime(b.now.Add(99*time.Hour)) },
	} {
		w := ok
		change(&w)
		b.As("Owner").Refused("alerts.window.set", w, "", "INVALID")
		_ = name
	}
	b.As("Viewer").Refused("alerts.window.set", ok, "", "NO-PERMISSION")
}

// An open quiet time keeps its beginning when a person changes it. The form
// knows the beginning only to the minute.
func TestALR06_ChangeWhileOpen(t *testing.T) {
	b := setup(t)
	var w, x Window
	b.As("Owner").Do("alerts.window.set", windowIn{For: forServer, Minutes: 300, Reason: "Work on the disks"}, "", &w)
	b.run(3 * time.Hour)
	from := core.FormatTime(core.ParseTime(w.From).Truncate(time.Minute))
	b.As("Owner").Do("alerts.window.set", windowIn{ID: w.ID, For: forServer, From: from, Minutes: 300, Reason: "Work on the disks and the network"}, "", &x)
	if x.From != w.From || x.Until != w.Until || x.Reason == w.Reason {
		t.Fatalf("%+v", x)
	}
	b.As("Owner").Refused("alerts.window.set", windowIn{For: forServer, From: from, Minutes: 300, Reason: "A new one in the past"}, "", "INVALID")
}

func curve(now time.Time, v func(i int) float64) []history.Point {
	out := []history.Point{}
	for i := range 2880 {
		x := v(i)
		out = append(out, history.Point{At: now.Add(time.Duration(i-2880) * 15 * time.Minute).UnixMilli(), Min: x, Avg: x, Max: x})
	}
	return out
}

func TestALR02_T01_OwnRule(t *testing.T) {
	b, f := full(t)
	o := Own{Name: "Busy", Condition: above, Value: "cpu", Threshold: 80, Margin: 5, ForSeconds: 60, Severity: Warning, Missing: "quiet", First: "Look at the builds", On: true}
	// It would have spoken for a few hours every night.
	f.past = curve(b.now, func(i int) float64 {
		if i%40 == 0 {
			return 90
		}
		return 20
	})
	var p preview
	b.As("Owner").Do("alerts.own.preview", o, "", &p)
	if p.Times != 72 || p.Notice == nil || p.Notice.Code != "ALR-02-E1" || p.Better == nil || *p.Better < 90 {
		t.Fatalf("%d %+v %v", p.Times, p.Notice, p.Better)
	}
	if fa := b.As("Owner").Refused("alerts.own.save", saveIn{Own: o}, "", "ALR-02-E1"); fa.Data["better"] == nil {
		t.Fatalf("%+v", fa)
	}
	o.Threshold = 95
	var s Own
	b.As("Owner").Do("alerts.own.save", saveIn{Own: o}, "", &s)
	f.value = 97
	b.run(2 * time.Minute)
	l := b.overview().Open
	if len(l) != 1 || l[0].Rule != s.ID || l[0].First != "Look at the builds" || !strings.Contains(l[0].Title, "97 percent") {
		t.Fatalf("%+v", l)
	}
	f.value = 92 // inside the margin
	b.run(3 * time.Minute)
	if len(b.overview().Open) != 1 {
		t.Fatal("ended within the margin")
	}
	f.value = 20
	b.run(3 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("did not end")
	}
	// The way back.
	s.Threshold = 99
	b.As("Owner").Do("alerts.own.save", saveIn{Own: s}, "", &s)
	b.As("Owner").Do("alerts.own.restore", ownRef{ID: s.ID, Version: 1}, "", &s)
	if s.Threshold != 95 || s.Version != 3 {
		t.Fatalf("%+v", s)
	}
	b.As("Owner").Do("alerts.own.remove", alertRef{s.ID}, "", nil)
	b.As("Owner").Do("alerts.own.restore", ownRef{ID: s.ID}, "", &s)
	var r rulesOut
	b.As("Viewer").Do("alerts.rules", nil, "", &r)
	if i := slices.IndexFunc(r.Rules, func(x ruleOut) bool { return x.ID == s.ID }); i < 0 || r.Rules[i].Change {
		t.Fatal("not there, or a viewer may change it")
	}
}

func TestALR02_MissingValueAndEvent(t *testing.T) {
	b, f := full(t)
	var s Own
	b.As("Owner").Do("alerts.own.save", saveIn{Own: Own{Name: "Shop away", Condition: missing, Value: "unit:container/shop-web/memory", ForSeconds: 60, Severity: Warning, First: "Start the shop", On: true}}, "", &s)
	f.known = mon.NotKnown
	b.run(5 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("nobody knows, and still an alert")
	}
	f.known = mon.Missing
	b.run(3 * time.Minute)
	if l := b.overview().Open; len(l) != 1 || !strings.Contains(l[0].Title, "is missing") {
		t.Fatalf("%+v", l)
	}
	f.known = mon.Here
	b.As("Owner").Do("alerts.own.save", saveIn{Own: Own{Name: "Ended", Condition: onEvent, Value: "process.ended", Severity: Warning, First: "Ask who did it", On: true}}, "", &s)
	b.Emit("process.ended", core.Object{Kind: "program", ID: "7", Name: "node"}, core.Data{})
	for range 400 {
		b.step()
		b.pass(time.Second)
		if slices.ContainsFunc(b.overview().Open, func(a *Alert) bool { return a.Rule == s.ID }) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the event was not heard")
}

func TestALR02_T05_UnfittingValues(t *testing.T) {
	b, _ := full(t)
	ok := Own{Name: "x", Condition: above, Value: "cpu", Threshold: 80, Severity: Warning, Missing: "quiet", First: "Look at it", On: true}
	for name, change := range map[string]func(*Own){
		"condition": func(o *Own) { o.Condition = "sql" }, "value": func(o *Own) { o.Value = "../etc/passwd" }, "severity": func(o *Own) { o.Severity = "loud" }, "for": func(o *Own) { o.ForSeconds = -1 }, "margin": func(o *Own) { o.Margin = -3 },
		"missing": func(o *Own) { o.Missing = "" }, "name": func(o *Own) { o.Name = "" }, "first": func(o *Own) { o.First = "" }, "people": func(o *Own) { o.People = []string{"nobody"} }, "channels": func(o *Own) { o.Channels = []string{"none"} },
		"critical": func(o *Own) { o.Severity = Critical }, "event": func(o *Own) { o.Condition, o.Value = onEvent, "no.event" }, "huge": func(o *Own) { o.Threshold = 1e300 },
	} {
		o := ok
		change(&o)
		if _, err := b.As("Owner").Try("alerts.own.save", saveIn{Own: o}, ""); fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", name, err)
		}
	}
	b.As("Viewer").Refused("alerts.own.save", saveIn{Own: ok}, "", "NO-PERMISSION")
}

func TestALR05_TogetherAndGivenBack(t *testing.T) {
	b := setup(t)
	b.disk = 96
	b.run(2 * time.Minute)
	id := b.overview().Open[0].ID
	b.As("Developer").Do("alerts.take", alertRef{id}, "", nil)
	f := b.As("Owner").Refused("alerts.take", alertRef{id}, "", "ALR-05-E1")
	if !strings.Contains(f.Message, "took this") || f.Data["join"] != true {
		t.Fatalf("%+v", f)
	}
	var a Alert
	b.As("Owner").Do("alerts.join", alertRef{id}, "", &a)
	if len(a.With) != 1 {
		t.Fatalf("%+v", a)
	}
	// Half an hour without a sign of work.
	b.run(32 * time.Minute)
	var out struct{ Items []struct{ Title string } }
	b.As("Developer").Do("notifications.list", map[string]any{}, "", &out)
	if !slices.ContainsFunc(out.Items, func(x struct{ Title string }) bool { return strings.Contains(x.Title, "still taking care") }) {
		t.Fatalf("nobody asked: %+v", out.Items)
	}
	a = Alert{}
	b.As("Developer").Do("alerts.give-back", alertRef{id}, "", &a)
	if a.State != Open || a.By != "" || len(a.With) != 0 {
		t.Fatalf("%+v", a)
	}
	// Closed with a reason although it goes on: silence, until it is much worse.
	b.As("Owner").Do("alerts.close", map[string]string{"id": id, "note": "The disk is replaced tomorrow."}, "", nil)
	b.run(10 * time.Minute)
	if l := b.overview().Open; len(l) != 0 {
		t.Fatalf("%+v", l[0])
	}
}

func TestALR04_StepsAndTheirEffect(t *testing.T) {
	b, f := full(t)
	f.trouble = []mon.Trouble{{Rule: noAnswer, Object: core.Object{Kind: "check", ID: "c1", Name: "shop"}, Detail: "There was no answer in time."}}
	b.run(3 * time.Minute)
	l := b.overview().Open
	if len(l) != 1 {
		t.Fatalf("%d alerts", len(l))
	}
	var d detail
	b.As("Viewer").Do("alerts.get", getIn{ID: l[0].ID}, "", &d)
	if len(d.Steps) == 0 || d.Steps[0].Text == "" {
		t.Fatalf("%+v", d.Steps)
	}
	b.As("Viewer").Refused("alerts.get", getIn{ID: l[0].ID, View: "all"}, "", "INVALID")
	b.As("Developer").Refused("alerts.step", stepIn{l[0].ID, "format-disk"}, "", "INVALID")
	b.As("Developer").Do("alerts.step", stepIn{l[0].ID, "check"}, "", nil)
	b.run(3 * time.Minute)
	b.As("Developer").Do("alerts.get", getIn{ID: l[0].ID}, "", &d)
	if d.Notice == nil || d.Notice.Code != "ALR-04-E2" {
		t.Fatalf("%+v", d.Notice)
	}
	f.trouble = nil
	b.run(3 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("did not end")
	}
}

func TestALR04_EndedByItself(t *testing.T) {
	b := setup(t)
	b.disk = 96
	b.run(2 * time.Minute)
	id := b.overview().Open[0].ID
	b.disk = 10
	b.run(3 * time.Minute)
	var d detail
	b.As("Owner").Do("alerts.get", getIn{ID: id}, "", &d)
	if d.Notice == nil || d.Notice.Code != "ALR-04-E1" || !strings.Contains(d.Notice.Message, "minutes") {
		t.Fatalf("%+v", d.Notice)
	}
}

const beacon = "https://beats.example.org/ping/SECRETSIGN"

func TestALR09_T01_SignOfLife(t *testing.T) {
	b := setup(t)
	b.PlantValue("beacon", "SECRETSIGN")
	turn := func(d time.Duration) { b.pass(d); b.m.signTurn(context.Background()) }
	b.As("Owner").Refused("alerts.life.try", nil, "", "ALR-NO-LIFE")
	for _, u := range []string{"http://x.example.org/", "https://localhost/", "https://u:p@x.example.org/", "https://nova.local/x", "ftp://x"} {
		b.As("Owner").Refused("alerts.life.set", map[string]any{"url": u, "minutes": 5}, "", "INVALID")
	}
	b.As("Owner").Refused("alerts.life.set", map[string]any{"url": beacon, "minutes": 0}, "", "INVALID")
	b.As("Viewer").Refused("alerts.life.set", map[string]any{"url": beacon, "minutes": 5}, "", "NO-PERMISSION")
	var l lifeOut
	b.As("Owner").Do("alerts.life.set", map[string]any{"url": beacon, "minutes": 5}, "", &l)
	if !l.On || l.Proof != lifeNew || b.m.Proven() || len(l.Example) > maxSign {
		t.Fatalf("%+v", l)
	}
	n := len(b.sent())
	for range 10 {
		turn(time.Minute)
	}
	if got := len(b.sent()) - n; got != 2 {
		t.Fatalf("%d signs in ten minutes", got)
	}
	// The trial: NOVA is silent until a person has seen the alarm.
	b.As("Owner").Do("alerts.life.try", nil, "", &l)
	n = len(b.sent())
	turn(11 * time.Minute)
	if len(b.sent()) != n || l.Alarm == "" {
		t.Fatal("not silent")
	}
	b.As("Owner").Do("alerts.life.confirm", map[string]bool{"arrived": false}, "", &l)
	if l.Notice == nil || l.Notice.Code != "ALR-09-E1" || b.m.Proven() {
		t.Fatalf("%+v", l)
	}
	b.As("Owner").Do("alerts.life.try", nil, "", nil)
	b.As("Owner").Do("alerts.life.confirm", map[string]bool{"arrived": true}, "", &l)
	if l.Proof != lifeProven || !b.m.Proven() {
		t.Fatalf("%+v", l)
	}
	// The connection breaks: one failure is a hiccup, two are an alert.
	b.mu.Lock()
	b.fail = fault.New(504, "ALR-TIMEOUT", "The other side does not answer.", "")
	b.mu.Unlock()
	turn(6 * time.Minute)
	b.step()
	if len(b.overview().Open) != 0 {
		t.Fatal("too early")
	}
	turn(6 * time.Minute)
	b.run(time.Minute)
	if o := b.overview().Open; len(o) != 1 || o[0].Rule != silent {
		t.Fatalf("%+v", o)
	}
	b.NoLeaks()
}

// People of one project: the desk asks where an alert lies while the rules
// are judged. That must not stand still.
func TestALR_PeopleOfOneProject(t *testing.T) {
	b := setup(t)
	p := core.Person{ID: "limited", Name: "Lou", State: "active", Grants: []core.Grant{{Role: "Viewer", Scope: core.Scope{Kind: core.ScopeProject, ID: "p"}}}}
	lou := b.Person(p)
	b.Reaches(map[string]core.Reach{"alerts.overview": {Mode: core.ReachItself}, "notifications.list": {Mode: core.ReachOwn}})
	lou.Do("notifications.list", map[string]any{}, "", nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.m.Raise(unhealthy, box(1), 0, "")
		b.m.Raise(unhealthy, core.Object{Kind: "container", ID: "other", Name: "other", Project: "q"}, 0, "")
		b.run(6 * time.Minute)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the alerts stand still")
	}
	var o overview
	lou.Do("alerts.overview", nil, "", &o)
	if len(o.Open) != 1 || o.Open[0].Object.Project != "p" {
		t.Fatalf("%+v", o.Open)
	}
}
