package aut

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	scan "github.com/nova-desktop/nova/internal/worker/ins"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

type M = map[string]any

// The test program is its own keeper.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "part" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		if err := unit.Run(ctx, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	again = 50 * time.Millisecond
	os.Exit(m.Run())
}

const fakeCrontab = `#!/bin/sh
T="%s"
case "$1" in
-l) [ -e "$T" ] || { echo "no crontab for x" >&2; exit 1; }; cat "$T";;
-) cat > "$T.new"; if [ -e "$T.refuse" ]; then echo "errors in crontab file" >&2; exit 1; fi; mv "$T.new" "$T";;
esac
`

type bed struct {
	*coretest.Kit
	m     *Module
	dir   string
	work  *worker.Module
	shift atomic.Int64
	boot  atomic.Value
}

type shop struct{ dir string }

func (s *shop) Get(id string) (prj.ReleasePlace, bool) {
	return prj.ReleasePlace{ID: id, Name: "Shop " + id, Account: coretest.Account}, id == "a" || id == "b"
}
func (s *shop) Sees(p *core.Person, id string) bool {
	if _, ok := s.Get(id); !ok {
		return false
	}
	return len(p.Roles) > 0 || slices.ContainsFunc(p.Grants, func(g core.Grant) bool { return g.Scope.ID == id })
}
func (s *shop) Hand(_ context.Context, project, env string, programs []string, _ *prj.Settings) (*unit.Hand, prj.Settings, []string, error) {
	return &unit.Hand{Env: map[string]string{"COLOUR": "green", "TOKEN": "s3cr3t-" + project}, Hide: []string{"s3cr3t-" + project}}, prj.Settings{Secrets: map[string]int{"TOKEN": 1}}, nil, nil
}

// early knows the people of these tests before they call something.
type early struct{ core.Identities }

func (e early) Person(ctx context.Context, id string) (*core.Person, error) {
	p, err := e.Identities.Person(ctx, id)
	if err != nil && (id == "Developer" || id == "Administrator") {
		return &core.Person{ID: id, Name: id, Account: coretest.Account, State: "active", Roles: []string{id}}, nil
	}
	return p, err
}

func start(t *testing.T) *bed { return startIn(t, t.TempDir()) }

func startIn(t *testing.T, dir string) *bed {
	t.Helper()
	exe, _ := os.Executable()
	b := &bed{dir: dir}
	b.boot.Store("one")
	b.Kit = coretest.NewIn(t, filepath.Join(dir, "core"), func(k *core.Kernel) error {
		k.Provide("prj.releases", &shop{dir})
		k.IDs = early{k.IDs}
		reach := map[string]core.Reach{}
		for _, n := range []string{"list", "get", "save"} { // the real table is tested with all modules
			reach["automation."+n] = core.Reach{Mode: core.ReachItself}
		}
		k.Reaches(reach)
		m, err := register(k)
		if err != nil {
			return err
		}
		b.m = m
		m.now = func() time.Time { return time.Now().Add(time.Duration(b.shift.Load())) }
		m.boot = func() string { return b.boot.Load().(string) }
		return nil
	})
	b.work = &worker.Module{Home: dir, Self: exe, Crontab: filepath.Join(dir, "crontab"), Etc: filepath.Join(dir, "etc"), Copies: filepath.Join(dir, "state"),
		Units: &unit.Units{Root: filepath.Join(dir, "runs"), Program: []string{exe, "part"}, Plain: true}}
	if err := os.WriteFile(b.work.Crontab, fmt.Appendf(nil, fakeCrontab, filepath.Join(dir, "table")), 0o755); err != nil {
		t.Fatal(err)
	}
	b.work.Register(b.Worker)
	t.Cleanup(func() {
		for _, id := range b.work.Units.List("aut-") {
			_, _ = b.work.Units.Stop(context.Background(), id)
		}
	})
	return b
}

func draft(name, cmd string) M {
	return M{"name": name, "what": M{"kind": "command", "command": cmd}, "when": "every day at 03:00", "zone": "Europe/Berlin", "missed": "once",
		"limits": M{"seconds": 60, "overlap": "skip", "priority": "normal", "keepDays": 90, "keepMb": 50}}
}

func with(d M, more M) M {
	out := M{}
	for k, v := range d {
		out[k] = v
	}
	for k, v := range more {
		if in, ok := v.(M); ok && out[k] != nil {
			v = with(out[k].(M), in)
		}
		out[k] = v
	}
	return out
}

func (b *bed) save(t *testing.T, who coretest.Caller, d M) View {
	t.Helper()
	var v View
	who.Do("automation.save", d, "", &v)
	return v
}

// due lets the next time of a schedule come now, or some time ago.
func (b *bed) due(id string, ago time.Duration) {
	b.m.mu.Lock()
	b.m.all[id].next = b.m.now().Add(-ago).Truncate(time.Second)
	b.m.mu.Unlock()
	b.m.poke()
}

func (b *bed) runs(t *testing.T, id string) []Run {
	t.Helper()
	l, err := b.m.runs(t.Context(), `WHERE schedule=? ORDER BY planned, began, id`, id)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (b *bed) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("it did not happen: " + what)
}

// over waits until n runs are over and returns them.
func (b *bed) over(t *testing.T, id string, n int) []Run {
	t.Helper()
	var l []Run
	b.until(t, fmt.Sprint(n, " runs are over"), func() bool {
		l = b.runs(t, id)
		return len(l) >= n && !slices.ContainsFunc(l, func(r Run) bool { return !r.over() }) && b.quiet(id)
	})
	return l
}

func (b *bed) quiet(id string) bool {
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	return b.m.all[id].live == nil
}

func TestAUT01_T01_RunsAtItsTimeAndReports(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	v := b.save(t, dev, draft("Backup", "echo done; pwd"))
	if v.Words != "Every day at 03:00" || v.Next == "" || v.OwnerName != "Developer" || !v.Mine || v.Account != coretest.Account {
		t.Fatalf("%+v", v)
	}
	b.due(v.ID, 0)
	r := b.over(t, v.ID, 1)[0]
	if r.State != Succeeded || r.Code != 0 || r.Account != coretest.Account || r.Owner != "Developer" || len(r.Last) != 2 || r.Last[0] != "done" || r.Began == "" || r.Ended == "" {
		t.Fatalf("%+v %q", r, r.Last)
	}
	var d Detail
	dev.Do("automation.get", M{"id": v.ID}, "", &d)
	if len(d.Times) != 5 || len(d.Chart) != 1 || d.Last == nil || d.Last.State != Succeeded {
		t.Fatalf("%+v", d)
	}
	if l, _ := b.m.conditions(t.Context()); len(l) != 0 {
		t.Fatal(l)
	}
	// It reports when it fails.
	v = b.save(t, dev, with(draft("Backup", "echo no; exit 3"), M{"id": v.ID, "seen": v.Changed}))
	b.due(v.ID, 0)
	l := b.over(t, v.ID, 2)
	if r := l[1]; r.State != Failed || r.Code != 3 || r.Error.Code != "AUT-FAILED" {
		t.Fatalf("%+v", r)
	}
	if l, _ := b.m.conditions(t.Context()); len(l) != 1 || l[0].Object.ID != v.ID {
		t.Fatal(l)
	}
	ev, _, _ := b.Events.Since(t.Context(), 0, 100)
	names := []string{}
	for _, e := range ev {
		names = append(names, e.Name)
	}
	if strings.Join(names, " ") != "schedule.changed run.finished schedule.changed run.finished" {
		t.Fatal(names)
	}
}

func TestAUT01_T05_UnfittingValues(t *testing.T) {
	b := start(t)
	dev, d := b.As("Developer"), draft("x", "true")
	for what, x := range map[string]struct {
		in   M
		code string
	}{
		"kind":       {M{"what": M{"kind": "workflow"}}, "INVALID"},
		"time":       {M{"when": "every day at 25:00"}, "AUT-TIME"},
		"zone":       {M{"zone": "Europe/Nowhere"}, "INVALID"},
		"no name":    {M{"name": " "}, "INVALID"},
		"two lines":  {M{"name": "a\nb"}, "INVALID"},
		"no command": {M{"what": M{"command": " "}}, "INVALID"},
		"limit":      {M{"limits": M{"seconds": 0}}, "INVALID"},
		"week":       {M{"limits": M{"seconds": 7*24*3600 + 1}}, "INVALID"},
		"retries":    {M{"limits": M{"retries": 11, "repeatable": true}}, "INVALID"},
		"harmful":    {M{"limits": M{"retries": 1}}, "INVALID"},
		"overlap":    {M{"limits": M{"overlap": "both"}}, "INVALID"},
		"priority":   {M{"limits": M{"priority": "highest"}}, "INVALID"},
		"missed":     {M{"missed": "twice"}, "INVALID"},
		"loader":     {M{"what": M{"vars": []M{{"name": "LD_PRELOAD", "value": "/x"}}}}, "INVALID"},
		"path asked": {M{"what": M{"vars": []M{{"name": "PATH", "value": "/x", "ask": true}}}}, "INVALID"},
		"password":   {M{"what": M{"command": "mysqldump --password=Xk29fjQ8z1mm shop"}}, "AUT-SECRET"},
		"secret var": {M{"what": M{"vars": []M{{"name": "DB_PASSWORD", "value": "Xk29fjQ8z1"}}}}, "AUT-SECRET"},
		"header":     {M{"what": M{"kind": "request", "request": M{"method": "GET", "url": "https://example.org", "headers": M{"Authorization": "Bearer abcdefgh"}}}}, "AUT-SECRET"},
		"file":       {M{"what": M{"kind": "request", "request": M{"method": "GET", "url": "file:///etc/passwd"}}}, "INVALID"},
		"spread":     {M{"when": "*/5 * * * *", "spread": 600}, "INVALID"},
		"project":    {M{"project": "other"}, "INVALID"},
		"folder":     {M{"what": M{"dir": "../x"}}, "INVALID"},
	} {
		if _, err := dev.Try("automation.save", with(d, x.in), ""); err == nil || !strings.Contains(err.Error(), x.code) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// What takes its secret by name is fine.
	b.save(t, dev, with(d, M{"project": "a", "what": M{"kind": "request", "command": "", "request": M{"method": "get", "url": "https://example.org/a", "headers": M{"Authorization": "Bearer ${TOKEN}"}}}}))
}

func TestAUT01_T06_Rights(t *testing.T) {
	b := start(t)
	v := b.save(t, b.As("Developer"), draft("x", "echo one"))
	for _, a := range []struct {
		role, action string
		in           M
	}{
		{"Operator", "automation.save", draft("y", "true")}, {"Operator", "automation.pause", M{"id": v.ID, "paused": true}}, {"Operator", "automation.remove", M{"id": v.ID}},
		{"Operator", "automation.tables", M{}}, {"Operator", "automation.try", draft("y", "true")}, {"Viewer", "automation.run", M{"id": v.ID, "name": "x", "as": "real"}}, {"Guest", "automation.list", M{}}, {"Guest", "automation.runs", M{"show": "all"}},
	} {
		b.As(a.role).Refused(a.action, a.in, "x", "NO-PERMISSION")
	}
	// Somebody who holds the right for one project sees and makes nothing else.
	one := b.Person(core.Person{ID: "mia", Name: "Mia", Account: coretest.Account, Grants: []core.Grant{{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: "a"}}}})
	var l ListOut
	one.Do("automation.list", M{}, "", &l)
	if len(l.Schedules) != 0 {
		t.Fatal(l)
	}
	one.Refused("automation.get", M{"id": v.ID}, "", "NOT-FOUND")
	if _, err := one.Try("automation.save", draft("z", "true"), ""); err == nil {
		t.Fatal("a schedule for the whole server was accepted")
	}
	w := b.save(t, one, with(draft("z", "true"), M{"project": "a"}))
	if _, err := one.Try("automation.save", with(draft("z", "true"), M{"id": w.ID, "project": "b"}), ""); err == nil {
		t.Fatal("it was moved into a foreign project")
	}
}

// Nobody can run their own text with the account of somebody else.
func TestEditorBecomesOwner(t *testing.T) {
	b := start(t)
	v := b.save(t, b.As("Developer"), draft("x", "echo one"))
	admin := b.As("Administrator")
	v = b.save(t, admin, with(draft("x", "echo one"), M{"id": v.ID, "when": "every day at 04:00"}))
	if v.OwnerName != "Developer" {
		t.Fatal("other times made a new owner")
	}
	v = b.save(t, admin, with(draft("x", "echo two"), M{"id": v.ID}))
	if v.OwnerName != "Administrator" {
		t.Fatal("other work kept the old owner")
	}
	admin.Refused("automation.save", with(draft("x", "echo two"), M{"id": v.ID, "seen": "2020-01-01T00:00:00.000Z"}), "", "AUT-CHANGED")
}

func TestAUT01_T04_MissedTimes(t *testing.T) {
	for policy, want := range map[string]string{"never": "missed", "once": "succeeded", "all": "succeeded succeeded succeeded"} {
		b := start(t)
		v := b.save(t, b.As("Developer"), with(draft(policy, "true"), M{"missed": policy}))
		b.due(v.ID, 2*24*time.Hour+time.Hour)
		n := len(strings.Fields(want))
		got := []string{}
		l := b.over(t, v.ID, n)
		for _, r := range l {
			got = append(got, r.State)
		}
		if strings.Join(got, " ") != want || policy == "once" && (!l[0].Late || l[0].Times != 3) || policy == "never" && l[0].Times != 3 {
			t.Errorf("%s: %v %+v", policy, got, l)
		}
		if x, _ := b.m.conditions(t.Context()); (len(x) == 1) != (policy == "never") {
			t.Errorf("%s: %v", policy, x)
		}
	}
}

func TestAUT01_T08_WayBack(t *testing.T) {
	dir := t.TempDir()
	b := startIn(t, dir)
	dev := b.As("Developer")
	v := b.save(t, dev, draft("x", "true"))
	v = View{Schedule: Schedule{Draft: Draft{ID: v.ID}}}
	dev.Do("automation.pause", M{"id": v.ID, "paused": true}, "", &v)
	if !v.Paused || v.Next != "" {
		t.Fatalf("%+v", v)
	}
	b.due(v.ID, 0)
	time.Sleep(200 * time.Millisecond)
	if len(b.runs(t, v.ID)) != 0 {
		t.Fatal("a paused one ran")
	}
	_ = b.Close()
	b = startIn(t, dir)
	dev = b.As("Developer")
	v = View{Schedule: Schedule{Draft: Draft{ID: v.ID}}}
	dev.Do("automation.pause", M{"id": v.ID, "paused": false}, "", &v)
	if v.Paused || v.Next == "" {
		t.Fatalf("%+v", v)
	}
	dev.Do("automation.remove", M{"id": v.ID}, "", nil)
	dev.Refused("automation.get", M{"id": v.ID}, "", "NOT-FOUND")
	dev.Do("automation.restore", M{"id": v.ID}, "", &v)
	if v.Next == "" {
		t.Fatal("it came back without a time")
	}
	dev.Do("automation.remove", M{"id": v.ID}, "", nil)
	b.shift.Store(int64(31 * 24 * time.Hour))
	b.m.prune(t.Context())
	dev.Refused("automation.restore", M{"id": v.ID}, "", "NOT-FOUND")
}

// AUT-R4, and a run that goes on for somebody who has left.
func TestOwnerLeaves(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	v := b.save(t, dev, draft("x", "sleep 60"))
	b.due(v.ID, 0)
	b.until(t, "it runs", func() bool { l := b.runs(t, v.ID); return len(l) == 1 && l[0].State == Running })
	b.Person(core.Person{ID: "Developer", Name: "Developer", Account: coretest.Account, State: "suspended", Roles: []string{"Developer"}})
	b.m.sweep(t.Context())
	if r := b.over(t, v.ID, 1)[0]; r.State != Stopped {
		t.Fatalf("%+v", r)
	}
	for range 3 {
		b.due(v.ID, 0)
		time.Sleep(150 * time.Millisecond)
	}
	l := b.runs(t, v.ID)
	if len(l) > 2 || l[len(l)-1].Began != "" && len(l) == 2 {
		t.Fatalf("%+v", l)
	}
	admin := b.As("Administrator")
	var d Detail
	admin.Do("automation.get", M{"id": v.ID}, "", &d)
	if d.Held != HeldOwner {
		t.Fatalf("%+v", d)
	}
	admin.Refused("automation.run", M{"id": v.ID, "name": "x", "as": "real"}, "x", "AUT-HELD")
	if l, _ := b.m.conditions(t.Context()); len(l) != 1 {
		t.Fatal(l)
	}
	// Less rights are the same.
	b.Person(core.Person{ID: "Developer", Name: "Developer", Account: coretest.Account, Roles: []string{"Viewer"}})
	b.m.sweep(t.Context())
	admin.Do("automation.get", M{"id": v.ID}, "", &d)
	if d.Held != HeldRights {
		t.Fatalf("%+v", d)
	}
	// It is handed over and rests until the new owner agrees.
	if err := b.Tx(t.Context(), func(tx *sql.Tx) error { return b.m.give(tx, "Developer", "Administrator") }); err != nil {
		t.Fatal(err)
	}
	if err := b.m.reread(t.Context()); err != nil {
		t.Fatal(err)
	}
	admin.Do("automation.get", M{"id": v.ID}, "", &d)
	if d.Why != WhyHanded || !d.Paused || !d.Mine {
		t.Fatalf("%+v", d)
	}
	admin.Refused("automation.run", M{"id": v.ID, "name": "x", "as": "real"}, "x", "AUT-HANDED")
}

func TestAUT07_Limits(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	old := pause
	pause = 50 * time.Millisecond
	defer func() { pause = old }()

	slow := b.save(t, dev, with(draft("slow", "echo begun; sleep 60"), M{"limits": M{"seconds": 1}}))
	b.due(slow.ID, 0)
	r := b.over(t, slow.ID, 1)[0]
	if r.State != Failed || r.Error.Code != "AUT-07-E1" || r.Error.Message != "The job was ended after 1 second." || r.Last[0] != "begun" {
		t.Fatalf("%+v %v", r, r.Error)
	}
	// Again until it is good.
	try := b.save(t, dev, with(draft("again", "echo x >> n; [ $(wc -l < n) -ge 3 ]"), M{"limits": M{"retries": 5, "repeatable": true}}))
	b.due(try.ID, 0)
	if r = b.over(t, try.ID, 1)[0]; r.State != Succeeded || len(r.Attempts) != 3 {
		t.Fatalf("%+v", r)
	}
	never := b.save(t, dev, with(draft("never", "exit 1"), M{"limits": M{"retries": 2, "repeatable": true}}))
	b.due(never.ID, 0)
	if r = b.over(t, never.ID, 1)[0]; r.State != Failed || len(r.Attempts) != 3 {
		t.Fatalf("%+v", r)
	}
	// Words decide.
	word := b.save(t, dev, with(draft("word", "echo 0 files copied; echo fertig"), M{"limits": M{"mustNot": "0 files"}}))
	b.due(word.ID, 0)
	if r = b.over(t, word.ID, 1)[0]; r.State != Failed || r.Error.Code != "AUT-WORD" {
		t.Fatalf("%+v", r)
	}
	word = b.save(t, dev, with(draft("word", "echo 0 files copied; echo fertig"), M{"id": word.ID, "limits": M{"must": "finished"}}))
	b.due(word.ID, 0)
	if r = b.over(t, word.ID, 2)[1]; r.State != Failed {
		t.Fatalf("%+v", r)
	}
}

func TestBackoffGrows(t *testing.T) {
	for n, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 4: 4 * time.Minute, 10: 30 * time.Minute, 60: 30 * time.Minute} {
		if d := backoff(n); d < want*8/10 || d > want*12/10 {
			t.Errorf("%d: %s", n, d)
		}
	}
}

// AUT-R3.
func TestOverlap(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	for way, want := range map[string]string{"skip": "succeeded skipped", "wait": "succeeded succeeded skipped", "end": "stopped succeeded"} {
		cmd := "until [ -e go ]; do sleep 0.05; done"
		_ = os.Remove(filepath.Join(b.dir, "go"))
		v := b.save(t, dev, with(draft(way, cmd), M{"limits": M{"overlap": way}}))
		b.due(v.ID, 2*time.Second)
		b.until(t, "it runs", func() bool { l := b.runs(t, v.ID); return len(l) == 1 && l[0].State == Running })
		b.due(v.ID, time.Second)
		b.until(t, "the second one is known", func() bool { return len(b.runs(t, v.ID)) == 2 })
		if way != "end" {
			b.due(v.ID, 0)
			b.until(t, "the third one is known", func() bool {
				l := b.runs(t, v.ID)
				return way == "wait" && len(l) == 3 || way == "skip" && l[1].Times == 2
			})
		}
		if way == "end" {
			b.until(t, "the first one is ended", func() bool { return b.runs(t, v.ID)[0].over() })
		}
		if err := os.WriteFile(filepath.Join(b.dir, "go"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, r := range b.over(t, v.ID, len(strings.Fields(want))) {
			got = append(got, r.State)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v", way, got)
		}
	}
}

// Core ends while something runs; it is found again and not run twice.
func TestRestartOfCore(t *testing.T) {
	dir := t.TempDir()
	b := startIn(t, dir)
	v := b.save(t, b.As("Developer"), draft("x", "echo x >> times; until [ -e go ]; do sleep 0.05; done; echo end"))
	b.due(v.ID, 0)
	b.until(t, "it runs", func() bool { _, err := os.Stat(filepath.Join(dir, "times")); return err == nil })
	_ = b.Close()
	b = startIn(t, dir)
	b.As("Developer")
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := b.over(t, v.ID, 1)
	n, _ := os.ReadFile(filepath.Join(dir, "times"))
	if len(r) != 1 || r[0].State != Succeeded || string(n) != "x\n" || r[0].Last[0] != "end" {
		t.Fatalf("%+v %q", r, n)
	}
	// The server dies instead: interrupted, not failed.
	_ = os.Remove(filepath.Join(dir, "go"))
	b.due(v.ID, 0)
	b.until(t, "it runs again", func() bool { n, _ := os.ReadFile(filepath.Join(dir, "times")); return string(n) == "x\nx\n" })
	_ = b.Close()
	for _, id := range b.work.Units.List("aut-") {
		if s := b.work.Units.State(id); s.Running() {
			// The keeper first and completely, or it would still note how the
			// program ended: on macOS its other threads go on for a moment.
			b.until(t, "the keeper knows its program", func() bool { s = b.work.Units.State(id); return s.Pid > 1 })
			_ = syscall.Kill(s.Keeper, syscall.SIGKILL)
			b.until(t, "the keeper is gone", func() bool { return !b.work.Units.State(id).Running() })
			_ = syscall.Kill(-s.Pid, syscall.SIGKILL)
		}
	}
	b = startIn(t, dir)
	b.As("Developer")
	if l := b.over(t, v.ID, 2); l[1].State != Interrupted {
		t.Fatalf("%+v", l)
	}
}

func TestAtStartOfTheServer(t *testing.T) {
	dir := t.TempDir()
	b := startIn(t, dir)
	v := b.save(t, b.As("Developer"), with(draft("x", "true"), M{"when": "@reboot"}))
	_ = b.Close()
	b = startIn(t, dir)
	b.As("Developer")
	b.m.booted(t.Context())
	if len(b.runs(t, v.ID)) != 0 {
		t.Fatal("a start of Core counted as one of the server")
	}
	b.boot.Store("two")
	b.m.booted(t.Context())
	b.m.booted(t.Context())
	if l := b.over(t, v.ID, 1); len(l) != 1 || l[0].State != Succeeded {
		t.Fatalf("%+v", l)
	}
}

func TestAUT08_RunByHand(t *testing.T) {
	b := start(t)
	dev, op := b.As("Developer"), b.As("Operator")
	v := b.save(t, dev, with(draft("Report", `echo "for $DAY"; until [ -e go ]; do sleep 0.05; done`), M{"what": M{"vars": []M{{"name": "DAY", "value": "today", "ask": true}, {"name": "FIXED", "value": "1"}}}}))
	op.Refused("automation.run", M{"id": v.ID, "name": "Report", "as": "real"}, "", "CONFIRM")
	op.Refused("automation.run", M{"id": v.ID, "name": "Report", "as": "dry"}, "Report", "INVALID")
	op.Refused("automation.run", M{"id": v.ID, "name": "Report", "as": "real", "inputs": M{"FIXED": "2"}}, "Report", "INVALID")
	op.Refused("automation.run", M{"id": v.ID, "name": "Report", "as": "real", "inputs": M{"PATH": "/tmp"}}, "Report", "INVALID")
	began := time.Now()
	var out StartOut
	op.Do("automation.run", M{"id": v.ID, "name": "Report", "as": "real", "inputs": M{"DAY": "monday"}}, "Report", &out)
	b.until(t, "it runs", func() bool { l := b.runs(t, v.ID); return l[0].State == Running })
	if d := time.Since(began); d > time.Second {
		t.Error("it began after ", d)
	}
	f := op.Refused("automation.run", M{"id": v.ID, "name": "Report", "as": "real"}, "Report", "AUT-RUNNING")
	if f.Data["run"] != out.Run {
		t.Fatal(f.Data)
	}
	s := op.Stream("automation.log", M{"id": v.ID, "run": out.Run})
	type entry struct{ Text string }
	var said []entry
	for len(said) < 2 { // the first one notes the start; they come together or one by one
		x, err := s.Recv()
		if err != nil {
			t.Fatal(err, said)
		}
		var msg struct{ Entries []entry }
		_ = json.Unmarshal(x.Message, &msg)
		said = append(said, msg.Entries...)
	}
	if said[1].Text != "for monday" {
		t.Fatal(said)
	}
	op.Do("automation.stop", M{"id": v.ID, "run": out.Run, "name": "Report"}, "Report", nil)
	if j := b.WaitJob(out.Job.ID); j.State == "running" {
		t.Fatalf("%+v", j)
	}
	r := b.over(t, v.ID, 1)[0]
	if r.State != Stopped || r.ByName != "Operator" || r.Owner != "Developer" || r.Counts || r.Inputs["DAY"] != "monday" {
		t.Fatalf("%+v", r)
	}
	// From the list of jobs it is stopped too.
	op.Do("automation.run", M{"id": v.ID, "name": "Report", "as": "real"}, "Report", &out)
	b.until(t, "it runs", func() bool { return b.runs(t, v.ID)[1].State == Running })
	if err := b.Jobs.Stop(out.Job.ID); err != nil {
		t.Fatal(err)
	}
	if j := b.WaitJob(out.Job.ID); j.State != "stopped" {
		t.Fatalf("%+v", j)
	}
	if l := b.over(t, v.ID, 2); l[1].State != Stopped {
		t.Fatalf("%+v", l)
	}
}

func TestAUT08_T02_TrialNamesWhatIsSkipped(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	v := b.save(t, dev, with(draft("x", "nothere --fast; touch done"), M{"project": "a", "what": M{"dir": b.dir}}))
	var out StartOut
	dev.Do("automation.run", M{"id": v.ID, "name": "x", "as": "trial"}, "x", &out)
	if out.Run != "" || out.Look == nil || out.Look.Note.Code != "AUT-08-E1" || len(out.Look.Steps) != 2 || out.Look.Steps[0].OK || out.Look.Steps[1].Tried || out.Look.As != coretest.Account {
		t.Fatalf("%+v", out.Look)
	}
	if s := strings.Join(out.Look.Steps[0].Says, " "); !strings.Contains(s, "“nothere” was not found") || !strings.Contains(s, "1 secret would") {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "done")); err == nil || len(b.runs(t, v.ID)) != 0 {
		t.Fatal("the trial did something")
	}
}

func TestAUT01_T02_TrialFails(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	for cmd, want := range map[string][2]string{
		"cat missing.txt": {"file not found", "home folder"},
		"nothere":         {"a program was not found", "complete path"},
		"set -u; echo $X": {"", "variable"},
	} {
		var j core.JobInfo
		dev.Do("automation.try", draft("x", cmd), "", &j)
		j = b.WaitJob(j.ID)
		if j.State != "failed" || j.Error.Code != "AUT-01-E1" || !strings.Contains(j.Error.Message, want[0]) || !strings.Contains(j.Error.Next, want[1]) {
			t.Errorf("%s: %+v %v", cmd, j, j.Error)
		}
	}
	var j core.JobInfo
	dev.Do("automation.try", draft("x", "echo fine"), "", &j)
	if j = b.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	var res Tried
	_ = json.Unmarshal(j.Result, &res)
	if res.State.Last[0] != "fine" {
		t.Fatalf("%+v", res)
	}
	b.As("Administrator").Refused("automation.pause", M{"id": res.Trial, "paused": true}, "", "NOT-FOUND")
}

func TestSecretsReachTheWorkAndNothingElse(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	v := b.save(t, dev, with(draft("x", `echo "$COLOUR $TOKEN"; [ ${#TOKEN} = 8 ]`), M{"project": "a", "what": M{"dir": b.dir}}))
	b.due(v.ID, 0)
	r := b.over(t, v.ID, 1)[0]
	if r.State != Succeeded || !strings.HasPrefix(r.Last[0], "green ") || strings.Contains(text(r), "s3cr3t") {
		t.Fatalf("%+v %v", r, r.Error)
	}
	var found []string
	_ = filepath.Walk(b.dir, func(p string, i os.FileInfo, err error) error {
		if err == nil && i.Mode().IsRegular() {
			if x, _ := os.ReadFile(p); strings.Contains(string(x), "s3cr3t-a") && !strings.Contains(p, "core/") {
				found = append(found, p)
			}
		}
		return nil
	})
	if len(found) > 0 {
		t.Fatal(found)
	}
	// Only the command itself contains the word; the value came by the hand.
	l := (programs{b.m}).Programs("a")
	if len(l) != 1 || l[0].ID != v.ID {
		t.Fatal(l)
	}
}

const table = `# jobs of the shop
PATH=/usr/local/bin:/usr/bin:/bin
MAILTO=root
0 3 * * * echo night >/dev/null 2>&1
*/5 * * * * echo often%some input
99 * * * * broken
0 4 * * * curl -H "Authorization: Bearer sk_live_abcdefghijklmnop1234" https://example.org
`

func TestAUT02_AdoptAndGiveBack(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	file := filepath.Join(b.dir, "table")
	if err := os.WriteFile(file, []byte(table), 0o600); err != nil {
		t.Fatal(err)
	}
	var out TablesOut
	dev.Do("automation.tables", M{}, "", &out)
	own := out.Tables[0]
	if len(own.Jobs) != 4 || own.Jobs[0].Words != "Every day at 03:00" || !own.Jobs[0].Silent || !own.Jobs[0].Adopt || own.Jobs[2].Odd == nil || own.Jobs[2].Odd.Code != "AUT-02-E1" || own.Jobs[2].Adopt || strings.Contains(text(own), "sk_live_") {
		t.Fatalf("%+v", own)
	}
	dev.Refused("automation.adopt", M{"print": own.Print, "line": 6}, "", "AUT-02-E1")
	dev.Refused("automation.adopt", M{"print": "other", "line": 4}, "", "AUT-TABLE-CHANGED")
	dev.Refused("automation.adopt", M{"print": own.Print, "line": 7}, "", "AUT-SECRET")
	// A table that the system refuses leaves no schedule behind.
	_ = os.WriteFile(file+".refuse", nil, 0o600)
	if _, err := dev.Try("automation.adopt", M{"print": own.Print, "line": 4}, ""); err == nil {
		t.Fatal("adopted although the table was refused")
	}
	_ = os.Remove(file + ".refuse")
	var l ListOut
	if dev.Do("automation.list", M{}, "", &l); len(l.Schedules) != 0 {
		t.Fatalf("%+v", l)
	}

	var v View
	dev.Do("automation.adopt", M{"print": own.Print, "line": 4, "collect": true}, "", &v)
	if v.What.Command != "echo night" || v.Paused || v.Next == "" || v.What.Vars[0].Value != "/usr/local/bin:/usr/bin:/bin" || len(v.What.Vars) != 1 || v.Missed != "never" {
		t.Fatalf("%+v", v)
	}
	now, _ := os.ReadFile(file)
	if strings.Contains(string(now), "\n0 3 * * *") || !strings.Contains(string(now), "#nova:"+v.ID+"# 0 3 * * * echo night >/dev/null 2>&1") {
		t.Fatal(string(now))
	}
	b.due(v.ID, 0)
	if r := b.over(t, v.ID, 1)[0]; r.State != Succeeded || r.Last[0] != "night" {
		t.Fatalf("%+v", r)
	}
	// Nobody else can make it do something else with the account of its owner.
	d := draft("x", "echo other")
	d["id"] = v.ID
	b.As("Administrator").Refused("automation.save", d, "", "AUT-ADOPTED")
	b.As("Administrator").Refused("automation.give-back", M{"id": v.ID}, "", "AUT-OTHER-TABLE")

	dev.Do("automation.give-back", M{"id": v.ID}, "", nil)
	if now, _ = os.ReadFile(file); string(now) != table {
		t.Fatalf("the table is not as it was:\n%s", now)
	}
	dev.Refused("automation.get", M{"id": v.ID}, "", "NOT-FOUND")
	dev.Do("automation.restore", M{"id": v.ID}, "", &v)
	dev.Refused("automation.pause", M{"id": v.ID, "paused": false}, "", "AUT-GIVEN")
}

// Core ends between the two halves of an adoption.
func TestUnfinishedAdoption(t *testing.T) {
	for _, line := range []bool{true, false} {
		b := start(t)
		dev := b.As("Developer")
		file := filepath.Join(b.dir, "table")
		_ = os.WriteFile(file, []byte(table), 0o600)
		v := b.save(t, dev, draft("x", "echo night"))
		if line {
			_ = os.WriteFile(file, []byte(strings.Replace(table, "0 3 * * *", "#nova:"+v.ID+"# 0 3 * * *", 1)), 0o600)
		}
		b.m.mu.Lock()
		s := b.m.all[v.ID].s
		s.Paused, s.Why = true, WhyTaking
		err := b.m.store(t.Context(), b.m.all[v.ID], s)
		b.m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		dev.Refused("automation.pause", M{"id": v.ID, "paused": false}, "", "AUT-TAKING")
		b.m.finishTaking(t.Context())
		s, known := b.m.get(v.ID)
		if known != line || line && s.Paused {
			t.Errorf("%v: %v %+v", line, known, s)
		}
	}
}

func TestLogOfTheSystem(t *testing.T) {
	for s, want := range map[string]string{
		"(root) CMD (test -x /usr/sbin/anacron || ( cd / && run-parts --report /etc/cron.daily ))": "root|test -x /usr/sbin/anacron || ( cd / && run-parts --report /etc/cron.daily )",
		"(mia) CMD (echo hi)":            "mia|echo hi",
		"(CRON) info (No MTA installed)": "|",
		"pam_unix(cron:session): opened": "|",
		"(root) CMD (never closed":       "|",
		"CRON[12]: (mia) CMD (echo hi)":  "mia|echo hi",
		"(a b) CMD (x)":                  "|",
	} {
		a, c, _ := started(s)
		if a+"|"+c != want {
			t.Errorf("%q: %q %q", s, a, c)
		}
	}
}

func TestAUT03_RunsSlowAndOld(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	v := b.save(t, dev, draft("x", "true"))
	add := func(n int, ago time.Duration, ms int64, state string) {
		for i := range n {
			r := newRun(&Schedule{Draft: v.Draft, Owner: "Developer"}, time.Now().Add(-ago-time.Duration(i)*time.Hour))
			r.Schedule, r.Ms = v.ID, ms
			if err := b.m.saveRun(t.Context(), closed(r, state, time.Now(), nil)); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(10, 70*24*time.Hour, 10_000, Succeeded)
	add(20, time.Hour, 30_000, Succeeded)
	add(2, 3*24*time.Hour, 500, Failed)
	var d Detail
	if err := b.m.lasts(t.Context()); err != nil {
		t.Fatal(err)
	}
	dev.Do("automation.get", M{"id": v.ID}, "", &d)
	if d.Trend != 3 || d.UsualMs != 30_000 || d.Suggest != 300 || len(d.Chart) != 32 {
		t.Fatalf("%v %v %v %v", d.Trend, d.UsualMs, d.Suggest, len(d.Chart))
	}
	var out RunsOut
	dev.Do("automation.runs", M{"show": "failed"}, "", &out)
	if len(out.Runs) != 2 || out.Runs[0].Name != "x" {
		t.Fatalf("%+v", out)
	}
	dev.Do("automation.runs", M{"show": "all", "id": v.ID, "limit": 30}, "", &out)
	if len(out.Runs) != 30 || !out.More {
		t.Fatalf("%v %v", len(out.Runs), out.More)
	}
	dev.Do("automation.runs", M{"show": "all", "before": out.Runs[29].Planned}, "", &out)
	if len(out.Runs) != 2 || out.More {
		t.Fatalf("%v %v", len(out.Runs), out.More)
	}
	dev.Refused("automation.runs", M{"show": "some"}, "", "INVALID")

	// Old outputs go, the numbers stay.
	b.due(v.ID, 0)
	r := b.over(t, v.ID, 33)[32]
	b.m.prune(t.Context())
	dev.Do("automation.runs.get", M{"id": v.ID, "run": r.ID}, "", nil)
	s := b.m.copyOf(b.m.all[v.ID])
	if !b.m.keep(t.Context(), &s, 0) {
		t.Fatal("not removed")
	}
	var one RunView
	dev.Do("automation.runs.get", M{"id": v.ID, "run": r.ID}, "", &one)
	if !one.Gone {
		t.Fatalf("%+v", one)
	}
	if _, err := dev.Stream("automation.log", M{"id": v.ID, "run": r.ID}).Recv(); err == nil || !strings.Contains(err.Error(), "AUT-OUTPUT-GONE") {
		t.Fatal(err)
	}
}

func TestEmergencyPauses(t *testing.T) {
	b := start(t)
	v := b.save(t, b.As("Developer"), draft("x", "true"))
	b.Emit("access.emergency-started", core.Object{}, nil)
	b.until(t, "it is paused", func() bool { s, _ := b.m.get(v.ID); return s.Paused && s.Why == WhyEmergency })
}

// AUT-01-T07: a thousand schedules, each within a second of its time.
func TestThousandSchedules(t *testing.T) {
	b := start(t)
	d := draft("x", "true")
	raw, _ := json.Marshal(d)
	b.m.mu.Lock()
	for range 1000 {
		s := Schedule{Owner: "nobody", Created: core.Now()}
		_ = json.Unmarshal(raw, &s.Draft)
		_ = s.check()
		s.ID = core.NewID()
		if err := b.m.store(t.Context(), &item{}, s); err != nil {
			t.Fatal(err)
		}
	}
	b.m.mu.Unlock()
	v := b.save(t, b.As("Developer"), d)
	planned := time.Now().Add(time.Second)
	b.m.mu.Lock()
	b.m.all[v.ID].next = planned
	b.m.mu.Unlock()
	b.m.poke()
	r := b.over(t, v.ID, 1)[0]
	if late := core.ParseTime(r.Began).Sub(planned); late > time.Second || late < -time.Millisecond {
		t.Fatal("it began late: ", late)
	}
	began := time.Now()
	var l ListOut
	b.As("Developer").Do("automation.list", M{}, "", &l)
	if len(l.Schedules) != 1001 || time.Since(began) > time.Second {
		t.Fatal(len(l.Schedules), time.Since(began))
	}
}

// clean is work of NOVA that another module offers.
type clean struct {
	may  atomic.Bool
	fail atomic.Bool
	did  atomic.Int32
}

func (x *clean) May(p *core.Person, input string) bool { return x.may.Load() && input == "seven" }
func (x *clean) Do(c *core.Ctx, _ string) ([]string, error) {
	x.did.Add(1)
	if c.Person == nil || c.Person.ID != "Developer" {
		return nil, fault.New(500, "X", "Who is it?", "")
	}
	if x.fail.Load() {
		<-c.Done()
		return nil, c.Err()
	}
	return []string{"3 images removed."}, nil
}

// CTR-24-T12: another module lets its own work run by schedule.
func TestWorkOfNova(t *testing.T) {
	b := start(t)
	x := &clean{}
	x.may.Store(true)
	b.Provide("aut.own.x.clean", Own(x))
	dev := b.As("Developer")
	dev.Do("automation.list", M{}, "", nil)
	own := Draft{Name: "Clean", When: "0 3 * * 0", Zone: "UTC", Missed: "once", What: What{Kind: Nova, Source: "x.clean", Command: "Clean up", Input: "seven"}, Limits: Limits{Seconds: 1, Repeatable: true, Overlap: "skip", Priority: "low", KeepDays: 9, KeepMB: 1}}
	// Not by hand, and not with another work afterwards.
	dev.Refused("automation.save", own, "", "AUT-OWN-WORK")
	dev.Refused("automation.try", own, "", "AUT-OWN-WORK")
	c, err := b.ForPerson(t.Context(), "Developer", "clean.schedule", "CTR-24")
	if err != nil {
		t.Fatal(err)
	}
	wrong := own
	wrong.What.Source = "y"
	if _, err := b.m.Keep(c, wrong); err == nil {
		t.Error("nobody does this work")
	}
	wrong = own
	wrong.What.Input = "six"
	if _, err := b.m.Keep(c, wrong); err == nil {
		t.Error("they may not do this")
	}
	v, err := b.m.Keep(c, own)
	if err != nil || v.Owner != "Developer" || v.Words == "" {
		t.Fatal(v, err)
	}
	d := v.Draft
	d.What.Input = "eight"
	dev.Refused("automation.save", d, "", "AUT-OWN-WORK")
	d = v.Draft
	d.When = "0 4 * * 1"
	dev.Do("automation.save", d, "", &v)
	b.due(v.ID, 0)
	if r := b.over(t, v.ID, 1)[0]; r.State != Succeeded || len(r.Last) != 1 || r.Last[0] != "3 images removed." || len(r.Attempts) != 1 {
		t.Fatalf("%+v", r)
	}
	var out StartOut
	dev.Do("automation.run", StartIn{ID: v.ID, Name: "Clean", As: "trial"}, "Clean", &out)
	if out.Look == nil || len(out.Look.Steps) != 2 || out.Look.Note == nil || x.did.Load() != 1 {
		t.Fatalf("%+v", out.Look)
	}
	// Too long.
	x.fail.Store(true)
	b.due(v.ID, 0)
	if r := b.over(t, v.ID, 2)[1]; r.State != Failed || r.Error.Code != "AUT-07-E1" {
		t.Fatalf("%+v", r)
	}
	// The owner has lost the right.
	x.may.Store(false)
	n := x.did.Load()
	b.due(v.ID, 0)
	if r := b.over(t, v.ID, 3)[2]; r.State != Skipped || r.Error.Code != "AUT-HELD" || x.did.Load() != n {
		t.Fatalf("%+v", r)
	}
}

type placed map[string]core.Object

func (p placed) Placed(kind, location string) (core.Object, bool) {
	o, ok := p[kind+" "+location]
	return o, ok
}

// A line that was adopted under "What I found" is marked, also after NOVA runs
// it. Nobody learns the name of a project that they may not see.
func TestINS13_AdoptedLinesAreMarked(t *testing.T) {
	b := start(t)
	line := "0 3 * * * echo night >/dev/null 2>&1"
	b.Provide("ins.found", placed{
		"schedules " + scan.KeyOf("crontab", line, false):                    {Kind: "project", ID: "shop", Name: "Shop", Project: "shop"},
		"schedules " + scan.KeyOf("crontab", "*/5 * * * * echo five", false): {},
	})
	if scan.KeyOf("crontab", line, false) == "" {
		t.Fatal("no key")
	}
	file := filepath.Join(b.dir, "table")
	if err := os.WriteFile(file, []byte(line+"\n*/5 * * * * echo five\n@daily echo other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	jobs := func(who coretest.Caller) []Job {
		var out TablesOut
		who.Do("automation.tables", M{}, "", &out)
		return out.Tables[0].Jobs
	}
	dev := b.As("Developer")
	l := jobs(dev)
	if !l[0].Found || l[0].ProjectName != "Shop" || !l[1].Found || l[1].Project != "" || l[2].Found {
		t.Fatalf("%+v", l)
	}
	var out TablesOut
	dev.Do("automation.tables", M{}, "", &out)
	dev.Do("automation.adopt", M{"print": out.Tables[0].Print, "line": 1}, "", nil)
	if l = jobs(dev); !l[0].Found || l[0].Schedule == "" {
		t.Fatalf("%+v", l)
	}
}
