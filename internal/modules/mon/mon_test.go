package mon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/ops"
)

type bench struct {
	*coretest.Kit
	m   *Module
	sim *meter.Sim
	sp  *simPrograms
	now time.Time
	c   collector
}

func setup(t testing.TB) *bench {
	b := &bench{now: time.Now().Add(-3 * time.Hour).Truncate(time.Hour)}
	b.sim = meter.NewSim(func() time.Time { return b.now })
	b.sp = &simPrograms{src: b.sim}
	calm(b.sim)
	b.Kit = coretest.New(t, func(k *core.Kernel) error {
		b.m = &Module{k: k, src: b.sim, scan: b.sp, now: func() time.Time { return b.now }, wake: make(chan struct{}, 1), subs: map[chan struct{}]struct{}{}, usual: map[string]usualValue{}, manual: true}
		return b.m.register()
	})
	t.Cleanup(func() { b.m.store.Close() })
	return b
}

func calm(s *meter.Sim) {
	for _, n := range []string{meter.PressCPU, meter.PressMem, meter.PressMemF, meter.PressIO, meter.PressIOF, meter.CPUSteal} {
		s.Set(n, 0)
	}
	s.Set(meter.CPU, 20)
}

func (b *bench) run(d time.Duration) {
	for end := b.now.Add(d); b.now.Before(end); b.now = b.now.Add(5 * time.Second) {
		b.m.step(context.Background(), &b.c)
	}
}

func (b *bench) health() (h struct {
	State, Reason, At string
	Object            core.Object
	Cause             *Use
	Learning          int
	Values            map[string]*float64
	Problem           *struct{ Code, Message string }
	Machine           meter.Machine
}) {
	b.T.Helper()
	b.As("Viewer").Do("mon.health", nil, "", &h)
	return h
}

func TestMON01_T01_FineOrOneHint(t *testing.T) {
	b := setup(t)
	if h := b.health(); h.State != Waiting {
		t.Fatalf("%+v", h)
	}
	b.run(2 * time.Minute)
	h := b.health()
	if h.State != OK || h.Values["cpu"] == nil || *h.Values["cpu"] != 20 || !h.Machine.Simulated || h.Learning != 7 {
		t.Fatalf("%+v", h)
	}
	// A processor at 98 percent without anybody waiting is well used.
	b.sim.Set(meter.CPU, 98)
	b.run(3 * time.Minute)
	if h := b.health(); h.State != OK {
		t.Fatalf("%+v", h)
	}
	b.sim.Set(meter.PressMem, 35)
	b.sim.Set(meter.PressMemF, 4)
	b.run(20 * time.Second)
	b.run(2 * time.Minute)
	h = b.health()
	if h.State != Warning || h.Reason != "memory" || h.Cause == nil || h.Cause.Name != "postgresql.service" {
		t.Fatalf("%+v", h)
	}
	b.sim.Set(meter.PressMem, 0)
	b.run(30 * time.Second)
	if h := b.health(); h.State != Warning {
		t.Fatal("the sentence jumps")
	}
	b.run(3 * time.Minute)
	if h := b.health(); h.State != OK {
		t.Fatalf("%+v", h)
	}
	l, _, _ := b.Events.Since(context.Background(), 0, 100)
	n := 0
	for _, e := range l {
		if e.Name == "health.changed" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d changes were announced", n)
	}
}

func TestMON01_T02_MeasuringStandsStill(t *testing.T) {
	b := setup(t)
	b.run(time.Minute)
	b.now = b.now.Add(50 * time.Second)
	h := b.health()
	if h.State != Silent || h.Problem == nil || h.Problem.Code != "MON-01-E1" || h.Problem.Message != "No new values for 40 seconds." {
		t.Fatalf("%+v", h)
	}
}

func TestMON01_T04_JustStarted(t *testing.T) {
	b := setup(t)
	b.now = b.now.Add(-59 * time.Minute) // the simulated machine began an hour ago
	b.sim.Set(meter.PressMem, 90)
	b.sim.Set(meter.PressMemF, 90)
	b.run(3 * time.Minute)
	if h := b.health(); h.State != Starting {
		t.Fatalf("%+v", h)
	}
	b.run(4 * time.Minute)
	if h := b.health(); h.State != Critical {
		t.Fatalf("%+v", h)
	}
}

func TestMON01_T06_Rights(t *testing.T) {
	b := setup(t)
	b.As("Guest").Refused("mon.health", nil, "", "NO-PERMISSION")
	b.As("Guest").Refused("mon.history", map[string]any{"series": []string{"cpu"}, "from": core.Now()}, "", "NO-PERMISSION")
	_, err := b.As("Viewer").Stream("mon.programs", map[string]any{}).Result()
	if err == nil || !strings.Contains(err.Error(), "NO-PERMISSION") {
		t.Fatal(err)
	}
	b.As("Viewer").Refused("mon.program.end", map[string]any{"id": 2050, "start": 2050, "name": "node", "how": "ask"}, "node", "NO-PERMISSION")
}

func TestMON01_UsualForThisHour(t *testing.T) {
	b := setup(t)
	b.m.store.Close()
	var err error
	if b.m.store, err = history.Open(b.m.options()); err != nil {
		t.Fatal(err)
	}
	// A week ago this hour was just as busy.
	week := b.now.Add(-7*24*time.Hour - 2*time.Hour)
	for i := range 3 * 60 {
		at := week.Add(time.Duration(i) * time.Minute)
		if err := b.m.store.Add("before", time.Duration(i)*time.Minute, at, []history.Value{{Name: "cpu", Min: 90, Avg: 95, Max: 99}}); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok := b.m.Usual("cpu"); !ok || math.Abs(v-95) > 0.1 || b.m.unusual("cpu", 97) || !b.m.unusual("mem.used", 5) {
		t.Fatal(v, ok)
	}
}

func TestMON02_T01_History(t *testing.T) {
	b := setup(t)
	b.run(30 * time.Minute)
	b.now = b.now.Add(time.Hour) // the server was off
	b.run(30 * time.Minute)
	b.Emit("nova.updated", core.Object{Kind: "server", Name: "NOVA"}, nil)
	time.Sleep(50 * time.Millisecond)
	var out struct {
		StepMs int64
		Began  string
		Series map[string][][4]*float64
		Before map[string][][4]*float64
		Marks  []Mark
		Notice *struct{ Code string }
	}
	ask := func(from, to time.Duration, more map[string]any) {
		t.Helper()
		in := map[string]any{"series": []string{"cpu", "mem.used", "fs:/"}, "from": b.now.Add(from), "to": b.now.Add(to), "points": 2000}
		for k, v := range more {
			in[k] = v
		}
		out.Series, out.Before, out.Marks, out.Notice = nil, nil, nil, nil
		b.As("Viewer").Do("mon.history", in, "", &out)
	}
	ask(-2*time.Hour, 0, nil)
	p := out.Series["cpu"]
	if len(p) < 700 || out.Began == "" || len(out.Series["fs:/"]) < 700 {
		t.Fatalf("%d points, began %q", len(p), out.Began)
	}
	widest := 0.0
	for i := 1; i < len(p); i++ {
		widest = max(widest, *p[i][0]-*p[i-1][0])
	}
	if widest < 3.5e6 {
		t.Fatal("the gap was bridged")
	}
	ask(-30*time.Minute, 0, map[string]any{"compare": true})
	if out.Before == nil {
		t.Fatal("no comparison")
	}
	// The marks carry the real time of the event.
	b.now = time.Now()
	for range 100 { // events arrive a moment later
		if ask(-time.Hour, 0, nil); len(out.Marks) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
		b.now = time.Now()
	}
	if len(out.Marks) != 1 || out.Marks[0].Name != "nova.updated" {
		t.Fatalf("%+v", out.Marks)
	}
	ask(-200*24*time.Hour, -100*24*time.Hour, nil)
	if out.Notice == nil || out.Notice.Code != "MON-02-E1" {
		t.Fatal("asked for a time before the installation")
	}
}

func TestMON02_T05_UnfittingValues(t *testing.T) {
	b := setup(t)
	b.run(time.Minute)
	v := b.As("Viewer")
	for _, in := range []map[string]any{
		{"series": []string{}, "from": b.now.Add(-time.Hour)}, {"series": []string{"cpu"}, "from": "yesterday"},
		{"series": []string{"cpu"}, "from": b.now.Add(-500 * 24 * time.Hour)}, {"series": []string{"cpu"}, "from": b.now.Add(time.Hour)},
		{"series": []string{"cpu"}, "from": b.now.Add(-time.Hour), "compare": "week"},
	} {
		v.Refused("mon.history", in, "", "INVALID")
	}
}

type message struct {
	Kind     string
	Programs []procs.Program
	Values   [][6]float64
	Gone     []int
	Units    []Use
	Total    int
}

func TestMON03_T01_StreamOfPrograms(t *testing.T) {
	b := setup(t)
	me := coretest.Account
	b.sp.Extra = []procs.Program{{ID: 7001, Start: 5, Name: "app", Account: me, Group: "service:a.service", CPU: 3, Read: -1, Write: -1}}
	ops.Handle(b.Worker, OpOwn, func(*ops.Call, struct{}) ([]procs.Own, error) {
		return []procs.Own{{Key: procs.Key{ID: 7001, Start: 5}, File: "/home/x/real-file", Read: 10, Write: 20, Connections: 3}}, nil
	})
	s := b.As("Operator").Stream("mon.programs", map[string]any{"show": "all"})
	read := func() (m message) {
		t.Helper()
		f, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(f.Message, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := read()
	if m.Kind != "all" || m.Total < 20 || len(m.Units) < 5 {
		t.Fatalf("%+v", m)
	}
	for _, p := range m.Programs {
		if strings.Contains(p.Line, "secret") {
			t.Fatalf("a secret in %q", p.Line)
		}
		if p.ID == 7001 && (p.File != "/home/x/real-file" || p.Write != 20 || p.Connections != 3) {
			t.Fatalf("%+v", p)
		}
	}
	b.m.watch.mu.Lock()
	b.sp.Extra = nil
	b.m.watch.mu.Unlock()
	m = read()
	if m.Kind != "change" || len(m.Gone) != 1 || m.Gone[0] != 7001 || len(m.Programs) != 0 {
		t.Fatalf("%+v", m)
	}
	// Nobody watches any more: the work ends.
	s.Close()
	for end := time.Now().Add(6 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b.m.watch.mu.Lock()
		over := b.m.watch.at.IsZero()
		b.m.watch.mu.Unlock()
		if over {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the list is still being read")
		}
	}
	_, err := b.As("Operator").Stream("mon.programs", map[string]any{"show": "mine"}).Result()
	if err == nil || !strings.Contains(err.Error(), "INVALID") {
		t.Fatal(err)
	}
}

type names map[string]string

func (n names) Label(u procs.Unit) (name, project, title string, ok bool) {
	p, ok := n[u.ID]
	return p, p, p, ok
}

// With a right on one project, people see their own programs without those of
// other projects, and nothing of other accounts.
func TestPRM05_Programs(t *testing.T) {
	b := setup(t)
	b.Reaches(map[string]core.Reach{"mon.programs": {Mode: core.ReachItself}, "mon.program.end": {Mode: core.ReachItself}})
	b.Provide("prj.labels", names{"service:a.service": "a", "service:b.service": "b"})
	for i, g := range []string{"service:a.service", "service:b.service", "service:c.service"} {
		b.sp.Extra = append(b.sp.Extra, procs.Program{ID: 7001 + i, Start: 5, Name: "mine", Account: coretest.Account, UID: 1, Group: g})
	}
	b.sp.Extra = append(b.sp.Extra, procs.Program{ID: 7004, Start: 5, Name: "theirs", Account: "other", UID: 2, Group: "service:a.service"})
	c := b.Person(core.Person{ID: "one", Name: "One", Account: coretest.Account, Grants: []core.Grant{{Role: "Administrator", Scope: core.Scope{Kind: core.ScopeProject, ID: "a"}}}})
	s := c.Stream("mon.programs", map[string]any{"show": "all"})
	f, err := s.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var m message
	if err := json.Unmarshal(f.Message, &m); err != nil {
		t.Fatal(err)
	}
	var seen []int
	for _, p := range m.Programs {
		seen = append(seen, p.ID)
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []int{7001, 7003}) {
		t.Fatal(seen)
	}
	c.Refused("mon.program.end", map[string]any{"id": 7002, "start": 5, "name": "mine", "how": "ask"}, "mine", "MON-03-E1")
	c.Refused("mon.program.end", map[string]any{"id": 7004, "start": 5, "name": "theirs", "how": "ask"}, "theirs", "NO-PERMISSION")
}

func TestMON04_WhoMayEndWhat(t *testing.T) {
	b := setup(t)
	b.sp.Extra = []procs.Program{{ID: 7001, Start: 5, Name: "mine", Account: coretest.Account, UID: 1, Group: "service:a.service"},
		{ID: 7002, Start: 6, Name: "theirs", Account: "other", UID: 2, Group: "service:b.service"}}
	called := ""
	act := func(part string) func(*ops.Call, procs.Act) (procs.Result, error) {
		return func(_ *ops.Call, a procs.Act) (procs.Result, error) {
			called = fmt.Sprint(part, " ", a.ID, " ", a.UID, " ", a.How)
			return procs.Result{State: "ended", Count: 1}, nil
		}
	}
	ops.Handle(b.Worker, OpAct, act("worker"))
	ops.Handle(b.Helper, OpAct, act("helper"))
	in := func(id int, start uint64, name, how string) map[string]any {
		return map[string]any{"id": id, "start": start, "name": name, "how": how, "children": true}
	}
	dev, own := b.As("Developer"), b.As("Owner")
	dev.Refused("mon.program.end", in(7001, 5, "mine", "ask"), "", "CONFIRM")
	dev.Do("mon.program.end", in(7001, 5, "mine", "ask"), "mine", nil)
	if called != "worker 7001 1 ask" {
		t.Fatal(called)
	}
	called = ""
	dev.Refused("mon.program.end", in(7002, 6, "theirs", "ask"), "theirs", "NO-PERMISSION")
	dev.Refused("mon.program.end", in(7001, 4, "mine", "ask"), "mine", "MON-03-E1")
	dev.Refused("mon.program.end", in(7001, 5, "other name", "ask"), "other name", "MON-03-E1")
	dev.Refused("mon.program.end", in(7001, 5, "mine", "lower"), "mine", "INVALID")
	if called != "" {
		t.Fatal(called)
	}
	own.Do("mon.program.end", in(7002, 6, "theirs", "force"), "theirs", nil)
	if called != "helper 7002 2 force" {
		t.Fatal(called)
	}
	dev.Do("mon.program.priority", in(7001, 5, "mine", "lower"), "", nil)
	if called != "worker 7001 1 lower" {
		t.Fatal(called)
	}
	dev.Do("mon.program.priority", in(7001, 5, "mine", "normal"), "", nil) // needs root
	if called != "helper 7001 1 normal" {
		t.Fatal(called)
	}
	l, _ := b.Audit.Query(context.Background(), "WHERE action='mon.program.end' AND phase='done'")
	if len(l) != 2 || !strings.Contains(string(l[0].Detail), `"account":"tester"`) {
		t.Fatalf("%+v", l)
	}
}

func TestForecast(t *testing.T) {
	line := func(n int, f func(i int) float64) []history.Point {
		p := make([]history.Point, n)
		for i := range p {
			p[i] = history.Point{At: int64(i) * 3_600_000, Avg: f(i)}
		}
		return p
	}
	d, ok := fullIn(line(30*24, func(i int) float64 { return 50 + float64(i)/24 })) // one percent a day, now at 80
	if !ok || math.Abs(d.Hours()/24-20) > 1 {
		t.Fatal(d.Hours()/24, ok)
	}
	// An imported database is a jump and no growth.
	if d, ok := fullIn(line(30*24, func(i int) float64 {
		if i > 400 {
			return 70
		}
		return 40
	})); ok {
		t.Fatal(d)
	}
	if _, ok := fullIn(line(40, func(i int) float64 { return float64(i) })); ok {
		t.Fatal("too little is known")
	}
}
