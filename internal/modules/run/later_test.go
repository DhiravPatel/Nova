package run_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/updater"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/cal"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/weak"
)

func day(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format(time.DateOnly) }

// python is a bench with one project that uses Python 3.11.9.
func python(t *testing.T, trusted bool) (*Bed, string) {
	b := Start(t, Options{Also: []func(*core.Kernel) error{dsk.Register}})
	t.Cleanup(b.StopAll)
	b.Needs(func(in wrun.DirIn) (wrun.NeedsOut, error) {
		return wrun.NeedsOut{Needs: []wrun.Need{{Lang: "python", Name: "Python", Use: "3.11.9", Files: []rt.Want{}}}, Sets: []wrun.Set{}, Env: &wrun.Env{State: wrun.EnvNone, Place: in.Place}}, nil
	})
	b.Put("api/main.py", "x")
	var o prj.Imported
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/api", "trusted": trusted}, "", &o)
	b.Dev.Do("projects.runtimes", M{"project": o.Projects[0]}, "", nil)
	return b, o.Projects[0]
}

func events(t *testing.T, b *Bed, name string) []core.Event {
	t.Helper()
	out := []core.Event{}
	rows, err := b.Volatile.Read().QueryContext(context.Background(), `SELECT name, data FROM events WHERE name=? ORDER BY id`, name)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e core.Event
		var d string
		if err := rows.Scan(&e.Name, &d); err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(d), &e.Data)
		out = append(out, e)
	}
	return out
}

func module(b *Bed) *run.Module {
	m, _ := core.Use[*run.Module](b.Kernel, "run")
	return m
}

func usageOf(b *Bed, l ...wrun.Item) {
	ops.Handle(b.Worker, "run.overview", func(*ops.Call, struct{}) (wrun.Overview, error) {
		return wrun.Overview{Installed: []wrun.Version{{Installed: rt.Installed{Lang: "python", Version: "3.11.9"}}}, Languages: []wrun.Language{{ID: "python", Name: "Python", Offers: []wrun.Offer{{Version: "3.14.2", Recommended: true}, {Version: "3.13.9"}}}}}, nil
	})
	ops.Handle(b.Worker, "run.usage", func(*ops.Call, wrun.UsageIn) (wrun.UsageOut, error) {
		return wrun.UsageOut{Items: l, Trash: []wrun.Trashed{}}, nil
	})
}

func TestRUN04_EnvironmentOfAProject(t *testing.T) {
	b, id := python(t, false)
	b.Dev.Refused("projects.environment.make", M{"project": id}, "", "PRJ-NOT-TRUSTED")
	b.Dev.Do("projects.trust", M{"project": id, "trusted": true}, "", nil)
	b.Dev.Refused("projects.environment.make", M{"project": id, "place": "/tmp"}, "", "INVALID")
	b.As("Operator").Refused("projects.environment.make", M{"project": id}, "", "NO-PERMISSION")
	var got []wrun.DepsIn
	ops.Stream(b.Worker, "run.env-make", func(_ *ops.Call, in wrun.DepsIn, s *rpc.Stream) error {
		got = append(got, in)
		return s.Send(wrun.EnvMsg{Env: &wrun.Env{State: wrun.EnvOK, Place: in.Place, Version: in.Runtime}})
	})
	if j := b.Job(b.Dev, "projects.environment.make", M{"project": id, "place": "central"}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	// The place is remembered.
	b.Job(b.Dev, "projects.environment.make", M{"project": id}, "")
	if len(got) != 2 || got[0].Place != "central" || got[1].Place != "central" || !got[1].Fresh || got[1].Runtime != "3.11.9" {
		t.Errorf("%+v", got)
	}
	var n run.NeedsOut
	b.Dev.Do("projects.runtimes", M{"project": id}, "", &n)
	if n.Env == nil || n.Env.Place != "central" {
		t.Errorf("%+v", n.Env)
	}
	if len(events(t, b, "project.runtime-changed")) != 2 {
		t.Error("nobody was told")
	}
}

func TestRUN05_SupportAndItsDates(t *testing.T) {
	b, id := python(t, true)
	usageOf(b, wrun.Item{Kind: "version", ID: "python 3.11.9", Lang: "python", Version: "3.11.9", Users: []wrun.Use{{Kind: "service", ID: "reports.service", Name: "reports"}}})
	var s run.Support
	b.Dev.Do("runtimes.support", M{}, "", &s)
	if s.Origin != "nova" || s.Checked != cal.Built().Checked() || len(s.Lines) != 1 {
		t.Fatalf("%+v", s)
	}
	l := s.Lines[0]
	if l.Line != "3.11" || l.End != "2027-10-31" || len(l.Projects) != 1 || !l.Projects[0].Mine || len(l.Services) != 1 || l.Next == nil || l.Next.Line != "3.14" || l.Next.Version != "3.14.2" || len(l.Next.Changes) < 2 {
		t.Fatalf("%+v %+v", l, l.Next)
	}

	// Only the settings of the server move a date, and with a reason.
	in := M{"lang": "python", "line": "3.11", "day": day(20), "reason": ""}
	b.Dev.Refused("runtimes.calendar.date", in, "", "NO-PERMISSION")
	boss := b.As("Owner").Confirmed()
	boss.Refused("runtimes.calendar.date", in, "", "INVALID")
	in["reason"] = "The distribution ends earlier"
	boss.Do("runtimes.calendar.date", in, "", nil)
	b.Dev.Do("runtimes.support", M{}, "", &s)
	if l = s.Lines[0]; l.End != day(20) || l.Official != "2027-10-31" || l.Stage != "month" || l.Changed == nil || l.Changed.Reason == "" {
		t.Errorf("%+v", l)
	}

	// Once for each project and stage.
	module(b).Daily(context.Background())
	module(b).Daily(context.Background())
	if e := events(t, b, "runtime.support-ending"); len(e) != 1 || e[0].Data["version"] != "Python 3.11" || e[0].Data["date"] != day(20) {
		t.Errorf("%+v", e)
	}
	in["day"] = day(-1)
	boss.Do("runtimes.calendar.date", in, "", nil)
	later := M{"project": id, "lang": "python", "line": "3.11", "until": day(30), "reason": "We move in spring"}
	b.Dev.Refused("projects.support.later", M{"project": id, "lang": "python", "line": "3.12", "until": day(30), "reason": "x"}, "", "NOT-FOUND")
	b.Dev.Refused("projects.support.later", M{"project": id, "lang": "python", "line": "3.11", "until": day(800), "reason": "x"}, "", "INVALID")
	b.As("Viewer").Refused("projects.support.later", later, "", "NO-PERMISSION")
	b.Dev.Do("projects.support.later", later, "", nil)
	module(b).Daily(context.Background())
	if e := events(t, b, "runtime.support-ending"); len(e) != 1 {
		t.Error("told although it was postponed")
	}
	later["until"] = ""
	b.Dev.Do("projects.support.later", later, "", nil)
	module(b).Daily(context.Background())
	if e := events(t, b, "runtime.support-ending"); len(e) != 2 {
		t.Error("the next stage was not told", len(e))
	}
	// The official date again, and a lead time of its own.
	in["day"] = ""
	boss.Do("runtimes.calendar.date", in, "", nil)
	b.Dev.Refused("projects.support.warn", M{"project": id, "days": 20}, "", "INVALID")
	b.Dev.Do("projects.support.warn", M{"project": id, "days": 30}, "", nil)
	b.Dev.Do("runtimes.support", M{}, "", &s)
	if l = s.Lines[0]; l.End != "2027-10-31" || l.Projects[0].Days != 30 || !l.Projects[0].OwnDays {
		t.Errorf("%+v", l)
	}
}

func TestRUN05_CalendarFromAFileAndTheInternet(t *testing.T) {
	b, _ := python(t, true)
	boss := b.As("Owner").Confirmed()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	if err := os.MkdirAll(b.Dirs.Lib, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dirs.Lib, "release.json"), []byte(`{"noticesKey":"`+base64.StdEncoding.EncodeToString(pub)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	next := cal.Built()
	for i := range next.Languages {
		next.Languages[i].Checked = day(0)
	}
	py := &next.Languages[1]
	if py.ID != "python" {
		py = &next.Languages[0]
	}
	py.Lines[0].End = "2035-01-01"
	line := py.Lines[0].Line
	body, _ := json.Marshal(next)
	good, _ := json.Marshal(updater.Sign(updater.KindCalendar, body, key))
	b.Dev.Refused("runtimes.calendar.import", M{"text": string(good)}, "", "NO-PERMISSION")
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	wrong, _ := json.Marshal(updater.Sign(updater.KindCalendar, body, other))
	boss.Refused("runtimes.calendar.import", M{"text": string(wrong)}, "", "RUN-CALENDAR-SIGNATURE")
	// A list of another kind, signed with the right key, is no calendar.
	notice, _ := json.Marshal(updater.Sign(updater.KindNotices, body, key))
	boss.Refused("runtimes.calendar.import", M{"text": string(notice)}, "", "RUN-CALENDAR-SIGNATURE")
	for _, x := range []string{"", "{}", "no", `{"v22":{"end":"2027-04-30"}}`} {
		boss.Refused("runtimes.calendar.import", M{"text": x}, "", "RUN-CALENDAR")
	}
	boss.Do("runtimes.calendar.import", M{"text": string(good)}, "", nil)
	var s run.Support
	usageOf(b)
	b.Dev.Do("runtimes.support", M{}, "", &s)
	got := cal.Calendar{Languages: s.Languages}
	l, _ := got.Language("python")
	if x, _ := l.Find(line); s.Origin != "signed" || s.Checked != day(0) || x.End != "2035-01-01" {
		t.Errorf("%s %s %+v", s.Origin, s.Checked, x)
	}
	// An older one does not replace it.
	old, _ := json.Marshal(updater.Sign(updater.KindCalendar, mustJSON(older()), key))
	boss.Refused("runtimes.calendar.import", M{"text": string(old)}, "", "RUN-CALENDAR-OLD")
	// A fetch that fails leaves everything as it is.
	lists, lost := []json.RawMessage{json.RawMessage(`{"v1":{}}`)}, errors.New("no network")
	ops.Handle(b.Worker, "run.calendar", func(*ops.Call, struct{}) ([]json.RawMessage, error) { return lists, lost })
	if _, err := boss.Try("runtimes.calendar.update", M{}, ""); err == nil {
		t.Error("the failure was not told")
	}
	lost = nil
	boss.Refused("runtimes.calendar.update", M{}, "", "RUN-CALENDAR")
	b.Dev.Do("runtimes.support", M{}, "", &s)
	if s.Origin != "signed" {
		t.Error("the calendar was changed by a failure")
	}
}

func older() cal.Calendar {
	c := cal.Built()
	for i := range c.Languages {
		c.Languages[i].Checked = "2026-01-01"
	}
	return c
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestRUN05_Trial(t *testing.T) {
	b, id := python(t, true)
	usageOf(b)
	var got wrun.TrialIn
	ops.Stream(b.Worker, "run.trial", func(_ *ops.Call, in wrun.TrialIn, s *rpc.Stream) error {
		got = in
		return s.Send(wrun.TrialMsg{Out: &wrun.TrialOut{Version: in.Version, Stage: "check", Check: wrun.CheckOut{OK: true, Command: "pytest"}}})
	})
	ops.Handle(b.Worker, "run.install", func(*ops.Call, wrun.VersionIn) (rt.Installed, error) { return rt.Installed{}, nil })
	b.Dev.Refused("projects.runtimes.trial", M{"project": id, "lang": "python", "version": "3.99.1"}, "", "INVALID")
	b.Dev.Refused("projects.runtimes.trial", M{"project": id, "lang": "node", "version": "24.1.0"}, "", "INVALID")
	b.As("Viewer").Refused("projects.runtimes.trial", M{"project": id, "lang": "python", "version": "3.11.9"}, "", "NO-PERMISSION")
	j := b.Job(b.Dev, "projects.runtimes.trial", M{"project": id, "lang": "python", "version": "3.11.9"}, "")
	var o wrun.TrialOut
	_ = json.Unmarshal(j.Result, &o)
	if j.State != "succeeded" || !o.Check.OK || got.Version != "3.11.9" || got.Use["python"] != "3.11.9" {
		t.Errorf("%+v %+v", j.Error, got)
	}
}

func TestRUN06_TrashAndRights(t *testing.T) {
	b, _ := python(t, true)
	usageOf(b, wrun.Item{Kind: "version", ID: "python 3.11.9", Lang: "python", Version: "3.11.9", Name: "Python 3.11.9", Users: []wrun.Use{{Kind: "service", Name: "reports"}}},
		wrun.Item{Kind: "version", ID: "python 3.12.1", Lang: "python", Version: "3.12.1", Name: "Python 3.12.1", Users: []wrun.Use{}})
	discarded := 0
	ops.Handle(b.Worker, "run.discard", func(_ *ops.Call, in wrun.DiscardIn) (wrun.Trashed, error) {
		discarded++
		return wrun.Trashed{ID: "abcdefgh", Kind: "version", Lang: "python", Version: "3.12.1", Name: "Python 3.12.1", Size: 7, Until: "2020-01-01T00:00:00Z"}, nil
	})
	emptied := []wrun.TrashIn{}
	ops.Handle(b.Worker, "run.trash-empty", func(_ *ops.Call, in wrun.TrashIn) (wrun.RemoveOut, error) {
		emptied = append(emptied, in)
		return wrun.RemoveOut{Freed: 7}, nil
	})
	both := M{"items": []M{{"kind": "version", "id": "python 3.12.1"}, {"kind": "version", "id": "python 3.11.9"}}}
	f := b.Dev.Refused("runtimes.unused.remove", both, "", "RUN-06-E1")
	if !strings.Contains(f.Message, "reports") || discarded != 0 {
		t.Error(f.Message, discarded)
	}
	one := M{"items": []M{{"kind": "version", "id": "python 3.12.1"}}}
	b.As("Viewer").Refused("runtimes.unused.remove", one, "", "NO-PERMISSION")
	var o run.Discarded
	b.Dev.Do("runtimes.unused.remove", one, "", &o)
	if o.Size != 7 || o.Freed != 0 || len(o.Items) != 1 || len(events(t, b, "runtime.removed")) != 1 {
		t.Errorf("%+v", o)
	}
	module(b).Daily(context.Background())
	module(b).Daily(context.Background())
	if len(emptied) != 1 || !emptied[0].Old {
		t.Errorf("%+v", emptied)
	}
	b.Dev.Do("runtimes.trash.empty", M{}, "", nil)
	if len(emptied) != 2 || emptied[1].Old {
		t.Errorf("%+v", emptied)
	}
}

func finding(id, name, severity, to string) weak.Finding {
	f := weak.Finding{ID: id, Title: "A hole in " + name, Severity: severity, Fixed: to, To: to}
	f.Name, f.Manager, f.Names = name, "npm", []string{}
	return f
}

func TestRUN08_ListDecisionsAndDailyCheck(t *testing.T) {
	b, id := python(t, true)
	attacked, dev := finding("GHSA-1", "left", "moderate", "1.2.3"), finding("GHSA-2", "tool", "critical", "")
	attacked.Attacked, dev.Dev = "2026-12-01", true
	l, at, asked := []weak.Finding{finding("GHSA-3", "deep", "high", ""), finding("GHSA-4", "small", "low", "2.0.0"), dev, attacked}, time.Now(), 0
	var fail error
	ops.Stream(b.Worker, "run.weak", func(_ *ops.Call, in wrun.DirIn, s *rpc.Stream) error {
		if asked++; fail != nil {
			return fail
		}
		return s.Send(wrun.WeakMsg{Out: &wrun.WeakOut{Locks: []weak.Lock{}, Total: 12, Result: weak.Result{At: at, Findings: l, Private: 2}}})
	})
	var r run.Report
	b.Dev.Do("projects.weaknesses", M{"project": id}, "", &r)
	if r.Checked || r.List == nil {
		t.Errorf("%+v", r)
	}
	// Projects that nobody has checked are left alone.
	module(b).Daily(context.Background())
	if asked != 0 {
		t.Fatal("asked without a wish")
	}
	viewer := b.As("Viewer")
	if j := b.Job(viewer, "projects.weaknesses.check", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if n := len(events(t, b, "project.weakness-found")); n != len([]string{"left", "deep"}) {
		t.Error("events", n)
	}
	b.Dev.Do("projects.weaknesses", M{"project": id}, "", &r)
	if len(r.List) != 2 || r.List[0].Name != "left" || !r.List[0].Branch || r.List[1].Branch || len(r.DevList) != 1 || r.Below != 1 || r.Private != 2 || r.Warning != nil {
		t.Fatalf("%+v", r)
	}

	// Aside with a reason and an end, watched without one.
	in := M{"project": id, "weakness": "GHSA-3", "package": "deep", "kind": "aside", "reason": "", "until": day(30)}
	viewer.Refused("projects.weaknesses.keep", in, "", "NO-PERMISSION")
	b.Dev.Refused("projects.weaknesses.keep", in, "", "INVALID")
	in["reason"] = "We never call it"
	for _, d := range []string{"", day(0), day(500), "x"} {
		in["until"] = d
		b.Dev.Refused("projects.weaknesses.keep", in, "", "INVALID")
	}
	in["until"] = day(30)
	b.Dev.Do("projects.weaknesses.keep", in, "", nil)
	b.Dev.Do("projects.weaknesses", M{"project": id}, "", &r)
	if len(r.List) != 1 || len(r.Aside) != 1 || r.Aside[0].Reason != "We never call it" || r.Aside[0].Title == "" {
		t.Errorf("%+v", r)
	}
	b.Dev.Do("projects.weaknesses.return", in, "", nil)
	b.Dev.Refused("projects.weaknesses.return", in, "", "NOT-FOUND")
	in["kind"] = "watch"
	b.Dev.Do("projects.weaknesses.keep", in, "", nil)
	b.Dev.Do("projects.weaknesses.level", M{"project": id, "level": "low", "dev": "yes"}, "", nil)
	b.Dev.Do("projects.weaknesses", M{"project": id}, "", &r)
	if len(r.List) != 4 || r.Below != 0 || !r.Own {
		t.Errorf("%+v", r)
	}
	b.Dev.Refused("projects.weaknesses.level", M{"project": id, "level": "awful"}, "", "INVALID")

	// E1: the data are old, and the last attempt did not work.
	at = time.Now().AddDate(0, 0, -9)
	module(b).Daily(context.Background())
	fail = fault.Unavailable("network")
	module(b).Daily(context.Background())
	b.Dev.Do("projects.weaknesses", M{"project": id}, "", &r)
	if r.Warning == nil || r.Warning.Code != "RUN-08-E1" || !strings.Contains(r.Warning.Message, "9 days") || r.Problem == "" || len(r.List) != 4 {
		t.Errorf("%+v %q", r.Warning, r.Problem)
	}
	w, ok := core.Use[run.Weaknesses](b.Kernel, "run.weaknesses")
	if !ok {
		t.Fatal("not offered")
	}
	if s, ok, err := w.Weaknesses(context.Background(), id); err != nil || !ok || !s.Old || s.Count["critical"] != 1 || s.Urgent != 1 {
		t.Errorf("%+v %v %v", s, ok, err)
	}
}
