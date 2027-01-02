package alr

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
)

// fakeLogs counts what the test says.
type fakeLogs struct {
	n       int64
	known   bool
	past    map[int64]int64
	since   time.Time
	watched int
	gone    bool
}

func (f *fakeLogs) MayWatch(_ *core.Ctx, w logs.Wanted) (core.Object, error) {
	if f.gone || len(w.Sources) == 0 {
		return core.Object{}, fault.Invalid("sources", "No.")
	}
	return core.Object{Kind: "project", ID: "shop", Name: "shop", Project: "shop"}, nil
}
func (f *fakeLogs) Past(*core.Ctx, logs.Wanted, time.Time) (logs.Times, error) {
	return logs.Times{Counts: f.past, Since: f.since}, nil
}
func (f *fakeLogs) Watch(logs.Wanted, time.Duration) (func(context.Context) (int64, bool), error) {
	f.watched++
	return func(context.Context) (int64, bool) { return f.n, f.known }, nil
}

func TestALR02_T11_ASearchInTheLogs(t *testing.T) {
	b, _ := full(t)
	f := &fakeLogs{known: true, past: map[int64]int64{}, since: b.now.Add(-30 * 24 * time.Hour)}
	b.Provide("log", f)
	for i := range 60 { // every twelve hours a burst of five within two minutes
		at := f.since.Add(time.Duration(i) * 12 * time.Hour).Truncate(time.Minute).UnixMilli()
		f.past[at+120_000], f.past[at+180_000] = 2, 3
	}
	o := Own{Name: "Cards", Condition: onLog, Search: &logs.Wanted{Sources: []string{"project:shop"}, Text: "no card"}, Threshold: 5, ForSeconds: 300, Severity: Warning, First: "Ask the bank", On: true}
	var p preview
	b.As("Owner").Do("alerts.own.preview", o, "", &p)
	if p.Times != 60 || p.Notice == nil || p.Better == nil || *p.Better < 6 || p.TotalMs == 0 || len(p.Curve) < 500 {
		t.Fatalf("%d %+v %v %d", p.Times, p.Notice, p.Better, len(p.Curve))
	}
	b.As("Owner").Refused("alerts.own.save", saveIn{Own: o}, "", "ALR-02-E1")
	o.Threshold = 6
	var s Own
	b.As("Owner").Do("alerts.own.save", saveIn{Own: o}, "", &s)
	if s.Object.Project != "shop" || s.Need != "logs.read" || s.Unit != entries {
		t.Fatalf("%+v", s)
	}
	look := func() { b.m.lookLogs(t.Context()); b.run(2 * time.Minute) }
	f.n = 5
	look()
	if l := b.overview().Open; len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	f.n = 7
	look()
	l := b.overview().Open
	if len(l) != 1 || l[0].Rule != s.ID || l[0].Object.Project != "shop" || !strings.Contains(l[0].Title, "7 entries fit the search within 5 minutes") || l[0].Need != "logs.read" {
		t.Fatalf("%+v", l)
	}
	var d detail
	b.As("Owner").Do("alerts.get", map[string]string{"id": l[0].ID}, "", &d)
	if d.Steps[0].App != "logs" || d.Steps[0].Params["text"] != "no card" {
		t.Fatalf("%+v", d.Steps)
	}
	// Nobody knows: the alert neither ends nor does another begin.
	f.n, f.known = 0, false
	look()
	if len(b.overview().Open) != 1 {
		t.Fatal("ended although nobody could look")
	}
	f.known = true
	look()
	if len(b.overview().Open) != 0 {
		t.Fatal("did not end")
	}
	if f.watched != 1 {
		t.Fatalf("began %d times", f.watched)
	}
	// The log is gone: the rule can still be switched off, but not changed.
	f.gone, s.On = true, false
	b.As("Owner").Do("alerts.own.save", saveIn{Own: s}, "", &s)
	s.Search = &logs.Wanted{Sources: []string{"journal"}, Text: "x"}
	b.As("Owner").Refused("alerts.own.save", saveIn{Own: s}, "", "INVALID")
	b.m.lookLogs(t.Context())
	if len(b.m.watches) != 0 {
		t.Fatal("still looks")
	}
}

func TestALR02_T05_UnfittingSearches(t *testing.T) {
	b, _ := full(t)
	ok := Own{Name: "x", Condition: onLog, Search: &logs.Wanted{Sources: []string{"journal"}, Text: "x"}, Threshold: 1, ForSeconds: 60, Severity: Warning, First: "Look at it", On: true}
	b.As("Owner").Refused("alerts.own.save", saveIn{Own: ok}, "", "PART-UNAVAILABLE")
	b.Provide("log", &fakeLogs{known: true})
	for name, change := range map[string]func(*Own){
		"none": func(o *Own) { o.Search = nil }, "half": func(o *Own) { o.Threshold = 1.5 }, "zero": func(o *Own) { o.Threshold = 0 }, "much": func(o *Own) { o.Threshold = 2e6 }, "short": func(o *Own) { o.ForSeconds = 0 }, "sources": func(o *Own) { o.Search = &logs.Wanted{} },
	} {
		o := ok
		change(&o)
		if _, err := b.As("Owner").Try("alerts.own.save", saveIn{Own: o}, ""); fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
