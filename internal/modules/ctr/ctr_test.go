package ctr

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

func id(c string) string { return strings.Repeat(c, 64) }

// sim is the Engine Broker of the tests.
type sim struct {
	mu     sync.Mutex
	state  string
	rows   map[string]*api.Container
	listen map[chan api.Event]bool
	acts   []string
	past   []api.Event // that the engine still knows
	lists  int
	onAct  func(x *api.Container, verb string) error
	down   *fault.Fault
}

func (s *sim) add(c, name, project, service string, needs ...string) *api.Container {
	x := &api.Container{Engine: api.Docker, ID: id(c), Name: name, Image: "busybox", Project: project, Service: service, DependsOn: needs, Status: "running", StartedAt: core.FormatTime(time.Now().Add(-time.Hour)), CreatedAt: core.Now(), LogDriver: "json-file", StopTimeout: 10, Ports: []api.Port{}, Findings: []guard.Finding{}, Mark: "m0"}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[x.ID] = x
	return x
}

func (s *sim) fail(f *fault.Fault) { s.mu.Lock(); defer s.mu.Unlock(); s.down = f }

func (s *sim) done() []string { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.acts) }

func (s *sim) tell(id, action string) {
	e := api.Event{ID: id, Action: action, At: time.Now().UnixNano()}
	s.past = append(s.past, e)
	for ch := range s.listen {
		ch <- e
	}
}

func (s *sim) change(id, action string, fn func(x *api.Container)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.rows[id])
	s.tell(id, action)
}

func (s *sim) register(r *ops.Registry) {
	ops.Handle(r, api.OpLook, func(*ops.Call, struct{}) ([]api.Engine, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return []api.Engine{{Kind: api.Docker, Name: "Docker", State: s.state, Version: "29.1.3", API: "1.52", Weak: []string{"no-log-limit"}, Missing: []string{}}, {Kind: api.Podman, Name: "Podman", State: api.Absent, Weak: []string{}, Missing: []string{}}}, nil
	})
	ops.Handle(r, api.OpList, func(_ *ops.Call, in api.ListIn) (out api.ListOut, err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.down != nil {
			return out, s.down
		}
		s.lists++
		out.Containers = []api.Container{}
		for id, x := range s.rows {
			if in.IDs == nil || slices.Contains(in.IDs, id) {
				out.Containers = append(out.Containers, *x)
			}
		}
		return out, nil
	})
	ops.Stream(r, api.OpEvents, func(c *ops.Call, in api.EventsIn, st *rpc.Stream) error {
		if in.Since > 0 {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, e := range s.past {
				if e.At >= in.Since {
					_ = st.Send(e)
				}
			}
			return nil
		}
		ch := make(chan api.Event, 100)
		s.mu.Lock()
		if s.down != nil {
			defer s.mu.Unlock()
			return s.down
		}
		s.listen[ch] = true
		s.mu.Unlock()
		defer func() { s.mu.Lock(); delete(s.listen, ch); s.mu.Unlock() }()
		_ = st.Send(api.Event{Action: "connected"})
		for {
			select {
			case e := <-ch:
				if e.Action == "end" {
					return fault.Spec("CTR-01-E1")
				}
				_ = st.Send(e)
			case <-c.Done():
				return nil
			}
		}
	})
	ops.Handle(r, api.OpAct, func(_ *ops.Call, in api.ActIn) (out api.ActOut, err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		x := s.rows[in.ID]
		if x == nil {
			return out, fault.Spec("CTR-06-E1")
		}
		if in.Verb != "stop" && in.Verb != "pause" {
			if out.Findings, err = api.Ask(x.Findings, x.Mark, in); err != nil {
				return out, err
			}
		}
		if s.onAct != nil {
			if err := s.onAct(x, in.Verb); err != nil {
				return out, err
			}
		}
		s.acts = append(s.acts, in.Verb+" "+x.Name)
		switch in.Verb {
		case "stop":
			x.Status, x.ExitCode, x.FinishedAt = "exited", 143, core.Now()
			s.tell(x.ID, "stop")
		case "pause":
			x.Status = "paused"
		default:
			if x.Status = "running"; s.onAct == nil {
				x.StartedAt = core.Now()
			}
		}
		s.tell(x.ID, in.Verb)
		return out, nil
	})
	ops.Handle(r, api.OpInspect, func(_ *ops.Call, in api.InspectIn) (api.Details, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if x := s.rows[in.ID]; x != nil {
			return api.Details{Container: *x, Variables: []api.Variable{{Name: "DB_PASSWORD", Secret: true}}}, nil
		}
		return api.Details{}, fault.Spec("CTR-06-E1").WithStatus(404)
	})
	ops.Handle(r, api.OpReveal, func(*ops.Call, api.RevealIn) (api.RevealOut, error) { return api.RevealOut{Value: "s3cret-value"}, nil })
	ops.Handle(r, api.OpChanges, func(*ops.Call, api.Ref) (api.ChangesOut, error) { return api.ChangesOut{}, nil })
	ops.Stream(r, api.OpLogs, func(_ *ops.Call, in api.LogsIn, st *rpc.Stream) error {
		p := redact.NewPrints()
		p.Add("DB_PASSWORD", "blue horse 77")
		if err := st.Send(api.LogsHead{Driver: "json-file", Secrets: *p}); err != nil {
			return err
		}
		n := map[string]int64{id("a"): 0, id("b"): 1}[in.ID]
		at := time.Now().Add(-time.Minute).UnixNano()
		return st.Send(logline.Batch{Live: true, Lines: []logline.Raw{{At: at + n, Text: "first of " + in.Name}, {At: at + 10 + n, Text: fmt.Sprintf("login with blue horse 77 since %v", in.Since > 0), Err: true}}})
	})
}

func setup(t *testing.T) (*coretest.Kit, *Module, *sim) {
	t.Helper()
	oldS, oldH, oldE := stayAlive, healthTime, askEvery
	stayAlive, healthTime, askEvery = 60*time.Millisecond, 200*time.Millisecond, 20*time.Millisecond
	var m *Module
	k := coretest.New(t, logs.Register, func(k *core.Kernel) error {
		m = &Module{k: k, cloud: func() bool { return false }, engines: map[string]*engine{}, subs: map[chan struct{}]struct{}{}, acts: map[string]string{}, plans: map[string]plan{},
			readers: accounts.Reader{FS: fstest.MapFS{
				"etc/passwd": {Data: []byte("root:x:0:0::/root:/bin/sh\nbob:x:1000:1000::/home/bob:/bin/sh\nnova-engine:x:990:990::/:/bin/false\n")},
				"etc/group":  {Data: []byte("docker:x:111:bob,nova-engine\nbob:x:1000:\n")}}}}
		return m.register()
	})
	t.Cleanup(func() { stayAlive, healthTime, askEvery = oldS, oldH, oldE })
	s := &sim{state: api.Works, rows: map[string]*api.Container{}, listen: map[chan api.Event]bool{}}
	s.register(k.Broker)
	current = s
	return k, m, s
}

// current is the simulator of the running test; its lock orders what the test
// has written before the first look.
var current *sim

func connect(k *coretest.Kit, use string) {
	current.fail(nil)
	k.As("Owner").Confirmed().Do("containers.connect", ConnectIn{Engine: api.Docker, Use: use}, "Docker", nil)
}

type watcher struct {
	t    *testing.T
	c    *rpc.Call
	rows map[string]Row
	last []EngineState
}

func watch(t *testing.T, k *coretest.Kit) *watcher {
	return &watcher{t, k.As("Viewer").Stream("containers.live", struct{}{}), map[string]Row{}, nil}
}

func (w *watcher) until(what string, fn func() bool) {
	w.t.Helper()
	end := time.AfterFunc(10*time.Second, w.c.Close)
	defer end.Stop()
	for !fn() {
		f, err := w.c.Recv()
		if err != nil {
			w.t.Fatalf("%s: %v; %+v", what, err, w.rows)
		}
		var l Live
		if err := json.Unmarshal(f.Message, &l); err != nil {
			w.t.Fatal(err)
		}
		for _, r := range l.Rows {
			w.rows[r.Name] = r
		}
		for n, r := range w.rows {
			if slices.Contains(l.Gone, r.ID) {
				delete(w.rows, n)
			}
		}
		if l.Engines != nil {
			w.last = l.Engines
		}
	}
}

func (w *watcher) state(name, state string) {
	w.t.Helper()
	w.until(name+" is "+state, func() bool { return w.rows[name].State == state })
}

func TestCTR01_T01_Connect(t *testing.T) {
	k, _, s := setup(t)
	o := k.As("Owner")
	in := ConnectIn{Engine: api.Docker, Use: "full"}
	k.As("Developer").Refused("containers.connect", in, "Docker", "NO-PERMISSION")
	o.Refused("containers.connect", in, "", "CONFIRM")
	o.Refused("containers.connect", in, "Docker", "IDENTITY")
	o.Confirmed().Refused("containers.connect", ConnectIn{Engine: "lxc"}, "Lxc", "INVALID")
	o.Confirmed().Refused("containers.connect", ConnectIn{Engine: api.Docker, Use: "half"}, "Docker", "INVALID")
	s.fail(fault.Spec("CTR-01-E1"))
	o.Confirmed().Refused("containers.connect", in, "Docker", "CTR-01-E1")
	s.fail(nil)
	s.add("a", "web", "shop", "web")
	connect(k, "full")
	var out enginesOut
	o.Do("containers.engines", struct{}{}, "", &out)
	if out.Engines[0].Use != "full" || out.Engines[1].Use != "" || !slices.Equal(out.Accounts, []string{"bob"}) {
		t.Errorf("%+v", out)
	}
	out = enginesOut{}
	k.As("Viewer").Do("containers.engines", struct{}{}, "", &out)
	if len(out.Accounts) != 0 {
		t.Error("everybody sees the accounts")
	}
	l, err := k.Audit.Query(context.Background(), `WHERE action='containers.connect' AND phase='done'`)
	if err != nil || len(l) != 1 || !strings.Contains(string(l[0].Detail), `"bob"`) || !strings.Contains(string(l[0].Detail), "29.1.3") {
		t.Errorf("%+v %v", l, err)
	}
	// Disconnecting leaves everything running.
	o.Confirmed().Do("containers.disconnect", in, "Docker", nil)
	if len(s.done()) != 0 {
		t.Error(s.done())
	}
	k.As("Developer").Refused("containers.start", ActIn{Targets: []api.Ref{{Engine: api.Docker, ID: id("a"), Name: "web"}}}, "", "CTR-NOT-CONNECTED")
}

func TestCTR03_T01_LiveListWithOneConnection(t *testing.T) {
	k, m, s := setup(t)
	s.add("a", "web", "shop", "web").Health = "healthy"
	s.add("b", "db", "shop", "db")
	connect(k, "full")
	w := watch(t, k)
	w2 := watch(t, k)
	w.state("web", Healthy)
	w.state("db", Running)
	w2.state("db", Running)
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	if len(s.listen) != 1 {
		t.Errorf("%d connections for two browsers", len(s.listen))
	}
	s.mu.Unlock()
	start := time.Now()
	s.change(id("a"), "health_status", func(x *api.Container) { x.Health = "unhealthy" })
	w.state("web", Unhealthy)
	if d := time.Since(start); d > time.Second {
		t.Errorf("%v", d) // CTR-03-T07
	}
	if c, err := m.conditions(context.Background()); err != nil || len(c) != 1 || c[0].Rule != "container-unhealthy" {
		t.Errorf("%+v %v", c, err)
	}
	// Ends with their reasons.
	s.change(id("a"), "die", func(x *api.Container) { x.Status, x.ExitCode, x.OOM, x.FinishedAt = "exited", 137, true, core.Now() })
	w.state("web", Crashed)
	if w.rows["web"].Reason != "memory" {
		t.Error(w.rows["web"].Reason)
	}
	for i := range 3 {
		s.change(id("b"), "die", func(x *api.Container) {
			x.Status, x.ExitCode, x.Restarts, x.FinishedAt = "restarting", 1, i+1, core.Now()
		})
		w.until("restart", func() bool { return w.rows["db"].Restarts == i+1 })
	}
	w.state("db", Looping)
	if n, p, _, ok := m.Label(procs.Unit{ID: "container:" + id("b")}); !ok || n != "db" || p != "shop" {
		t.Error(n, p, ok)
	}
	// Removed, and what NOVA remembers of it.
	s.mu.Lock()
	delete(s.rows, id("a"))
	s.mu.Unlock()
	s.add("c", "web", "shop", "web")
	s.mu.Lock()
	s.tell(id("a"), "destroy")
	s.tell(id("c"), "create")
	s.mu.Unlock()
	w.until("successor", func() bool { return w.rows["web"].ID == id("c") })
	f := k.As("Viewer").Refused("containers.inspect", InspectIn{Ref: api.Ref{Engine: api.Docker, ID: id("a"), Name: "web"}}, "", "CTR-06-E1")
	if f.Message != "This container was removed 1 second ago." || f.Data["successor"] == nil {
		t.Errorf("%+v", f)
	}
	var h []Moment
	k.As("Viewer").Do("containers.history", api.Ref{Engine: api.Docker, ID: id("a")}, "", &h)
	if len(h) != 5 && len(h) != 4 || h[0].State != Removed || h[1].Reason != "memory" || h[1].ExitCode != 137 {
		t.Errorf("%+v", h)
	}
	k.As("Guest").Refused("containers.list", struct{}{}, "", "NO-PERMISSION")
}

func TestCTR03_T02_OldStateStaysAndReturns(t *testing.T) {
	k, m, s := setup(t)
	s.add("a", "web", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.state("web", Running)
	s.mu.Lock()
	s.down = fault.Spec("CTR-03-E1")
	s.tell(id("a"), "end")
	s.mu.Unlock()
	w.until("fault", func() bool { return w.last[0].Fault != nil && w.last[0].Fault.Code == "CTR-03-E1" })
	if len(w.rows) != 1 {
		t.Error("the last known state is gone")
	}
	if _, err := m.conditions(context.Background()); err == nil {
		t.Error("alerts would end although nothing is known")
	}
	s.mu.Lock()
	s.down = nil
	s.mu.Unlock()
	start := time.Now()
	w.until("back", func() bool { return w.last[0].Fault == nil })
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("%v", d) // CTR-01-T09
	}
}

func ref(c, name string) api.Ref { return api.Ref{Engine: api.Docker, ID: id(c), Name: name} }

func job(k *coretest.Kit, role, verb string, in ActIn, confirm string) core.JobInfo {
	k.T.Helper()
	var j core.JobInfo
	k.As(role).Do("containers."+verb, in, confirm, &j)
	return k.WaitJob(j.ID)
}

func TestCTR04_T01_RisksAndOrder(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "shop-web", "shop", "web", "api")
	s.add("b", "shop-api", "shop", "api", "db")
	s.add("c", "shop-db", "shop", "db")
	s.add("d", "other", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.until("all", func() bool { return len(w.rows) == 4 })
	in := ActIn{Targets: []api.Ref{ref("c", "shop-db")}}
	k.As("Viewer").Refused("containers.stop", in, "shop-db", "NO-PERMISSION")
	if f := k.As("Developer").Refused("containers.stop", in, "", "CONFIRM"); f.Data["object"] != "shop-db" || f.Data["typed"] == true {
		t.Errorf("%+v", f.Data)
	}
	k.As("Developer").Refused("containers.stop", in, "other", "CONFIRM")
	bad := 601
	k.As("Developer").Refused("containers.stop", ActIn{Targets: in.Targets, TimeoutSec: &bad}, "shop-db", "INVALID")
	k.As("Developer").Refused("containers.stop", ActIn{Targets: []api.Ref{ref("c", "shop-db"), ref("d", "other")}, Project: "shop"}, "shop", "INVALID")
	k.As("Developer").Refused("containers.stop", ActIn{Targets: []api.Ref{ref("c", "other")}}, "other", "CTR-RENAMED")

	in.Include = true
	if j := job(k, "Developer", "stop", in, "shop-db"); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	w.state("shop-db", Stopped)
	if w.rows["shop-db"].Reason != "asked" {
		t.Error(w.rows["shop-db"].Reason)
	}
	all := ActIn{Project: "shop", Targets: []api.Ref{ref("a", "shop-web"), ref("b", "shop-api"), ref("c", "shop-db")}}
	if j := job(k, "Developer", "start", all, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	want := []string{"stop shop-web", "stop shop-api", "stop shop-db", "start shop-db", "start shop-api", "start shop-web"}
	if !slices.Equal(s.done(), want) {
		t.Errorf("%q", s.done())
	}
	var h []Moment
	k.As("Viewer").Do("containers.history", ref("c", "shop-db"), "", &h)
	if len(h) < 2 || h[1].State != Stopped || h[1].By != "Developer" {
		t.Errorf("%+v", h)
	}
	l, _ := k.Audit.Query(context.Background(), `WHERE action='containers.stop' AND phase='done'`)
	if len(l) != 1 || !strings.Contains(string(l[0].Detail), "shop-api") {
		t.Errorf("%+v", l)
	}
}

func TestCTR04_T02_T03_T04_Failures(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "web", "", "").Health = "starting"
	s.add("b", "db", "", "").Ports = []api.Port{{Port: 5432, Inside: 5432, Protocol: "tcp"}}
	connect(k, "full")
	w := watch(t, k)
	w.until("all", func() bool { return len(w.rows) == 2 })
	in := ActIn{Targets: []api.Ref{ref("a", "web")}}
	s.mu.Lock()
	s.onAct = func(x *api.Container, _ string) error { x.Health = "unhealthy"; return nil }
	s.mu.Unlock()
	if j := job(k, "Developer", "restart", in, "web"); j.Error == nil || j.Error.Code != "CTR-04-E1" {
		t.Errorf("%+v", j.Error)
	}
	s.mu.Lock()
	s.onAct = func(x *api.Container, _ string) error {
		x.Health, x.ExitCode, x.Restarts = "", 1, 1
		x.StartedAt, x.FinishedAt = "2026-01-01T00:00:00.000Z", "2026-01-01T00:00:01.500Z"
		return nil
	}
	s.mu.Unlock()
	j := job(k, "Developer", "start", in, "")
	if j.Error == nil || j.Error.Message != "It stopped after 2 seconds with code 1." || j.Error.Data["cause"] != "program-error" {
		t.Fatalf("%+v", j.Error)
	}
	if b, _ := json.Marshal(j.Error.Data["lines"]); !strings.Contains(string(b), "first of web") || strings.Contains(string(b), "blue horse") {
		t.Errorf("%s", b)
	}
	s.mu.Lock()
	s.onAct = func(x *api.Container, _ string) error {
		return fault.New(502, "CTR-ENGINE-REFUSED", "Docker did not carry this out.", "").WithDetail("bind")
	}
	s.mu.Unlock()
	s.mu.Lock()
	s.rows[id("a")].Ports = []api.Port{{Port: 5432, Inside: 80, Protocol: "tcp"}}
	s.rows[id("a")].Restarts, s.rows[id("a")].Status = 0, "exited"
	s.tell(id("a"), "die")
	s.mu.Unlock()
	w.until("port", func() bool { return len(w.rows["web"].Ports) == 1 })
	if j := job(k, "Developer", "start", in, ""); j.Error == nil || j.Error.Message != "Port 5432 is used by the container db." {
		t.Errorf("%+v", j.Error)
	}
}

func TestCTR04_T06_TheSecondClickJoins(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "web", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.state("web", Running)
	stayAlive = 500 * time.Millisecond
	in := ActIn{Targets: []api.Ref{ref("a", "web")}}
	var one, two core.JobInfo
	start := time.Now()
	k.As("Developer").Do("containers.restart", in, "web", &one)
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("accepted after %v", d) // CTR-04-T09
	}
	k.As("Operator").Do("containers.restart", in, "web", &two)
	k.As("Operator").Refused("containers.stop", in, "web", "BUSY")
	if one.ID != two.ID {
		t.Error("two jobs")
	}
	k.WaitJob(one.ID)
	if len(s.done()) != 1 {
		t.Error(s.done())
	}
}

type names struct{}

func (names) AppName(app string) string {
	return map[string]string{"shopshopshop": "Web shop"}[app]
}

func TestCTR04_ReleasesBelongToTheDeploymentCenter(t *testing.T) {
	k, _, s := setup(t)
	k.Provide("dep", names{})
	s.add("a", "nova-shopshopshop-production-r1r1r1r1", "", "").Release = &api.Release{App: "shopshopshop", Env: "production", Release: "r1r1r1r1"}
	s.add("b", "web", "", "")
	connect(k, "full")
	r := ref("a", "nova-shopshopshop-production-r1r1r1r1")
	for _, verb := range []string{"start", "stop", "restart", "pause", "unpause"} {
		f := k.As("Owner").Refused("containers."+verb, ActIn{Targets: []api.Ref{r}, Reason: "because I want it"}, r.Name, "CTR-RELEASE")
		if f.Data["app"] != "shopshopshop" || f.Data["env"] != "production" || f.Data["application"] != "Web shop" {
			t.Error(f.Data)
		}
	}
	if len(s.done()) != 0 {
		t.Error(s.done())
	}
	var l struct{ Rows []Row }
	k.As("Developer").Do("containers.list", struct{}{}, "", &l)
	for _, x := range l.Rows {
		if want := map[string]string{id("a"): "Web shop"}[x.ID]; x.Application != want {
			t.Errorf("%s: %q", x.Name, x.Application)
		}
	}
}

func TestCTR01_T03_ViewOnlyAndForeignTools(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "web", "", "").Tool = "Coolify"
	connect(k, "full")
	in := ActIn{Targets: []api.Ref{ref("a", "web")}}
	k.As("Developer").Refused("containers.stop", in, "web", "CTR-OTHER-TOOL")
	connect(k, "view")
	k.As("Developer").Refused("containers.stop", in, "web", "CTR-VIEW-ONLY")
}

func TestCTR27_T01_BorderReasonsAndExceptions(t *testing.T) {
	k, m, s := setup(t)
	x := s.add("a", "agent", "", "")
	x.Findings = []guard.Finding{{Rule: guard.Devices, Setting: "HostConfig.Devices", Value: "/dev/kmsg", Others: guard.Refused, Admins: guard.Asks}}
	x.Mark = "m1"
	connect(k, "full")
	w := watch(t, k)
	w.state("agent", Running)
	in := ActIn{Targets: []api.Ref{ref("a", "agent")}}
	var refusals []core.Event
	var mu sync.Mutex
	k.On("engine.guard-refused", func(_ context.Context, e core.Event) { mu.Lock(); refusals = append(refusals, e); mu.Unlock() })
	f := k.As("Developer").Refused("containers.restart", in, "agent", "CTR-GUARD-REFUSED")
	if f.Data["mark"] != "m1" {
		t.Errorf("%+v", f.Data)
	}
	in.Reason = "I want this" // a reason of somebody without the right changes nothing
	k.As("Developer").Refused("containers.restart", in, "agent", "CTR-GUARD-REFUSED")
	in.Reason = ""
	k.As("Administrator").Refused("containers.restart", in, "agent", "CTR-GUARD-ASKS")
	in.Reason = "hm"
	k.As("Administrator").Refused("containers.restart", in, "agent", "INVALID")
	in.Reason = "Reads the kernel log"
	if j := job(k, "Administrator", "restart", in, "agent"); j.State != "succeeded" {
		t.Errorf("%+v", j.Error)
	}
	for range 100 {
		mu.Lock()
		n := len(refusals)
		mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(refusals) != 2 || refusals[0].Data["rule"] != "devices" && fmt.Sprint(refusals[0].Data["rule"]) != "devices" || refusals[0].Data["by"] != "Developer" {
		t.Errorf("%+v", refusals)
	}

	// Critical findings need an exception, even from the owner.
	s.change(id("a"), "update", func(x *api.Container) {
		x.Findings = []guard.Finding{{Rule: guard.Privileged, Setting: "HostConfig.Privileged", Value: "true", Others: guard.Refused, Admins: guard.Asks, Critical: true}}
		x.Mark = "m2"
	})
	w.until("critical", func() bool { return w.rows["agent"].Mark == "m2" })
	if f := k.As("Owner").Refused("containers.restart", in, "agent", "CTR-GUARD-ASKS"); f.Data["critical"] != true {
		t.Errorf("%+v", f.Data)
	}
	allow := AllowIn{Ref: ref("a", "agent"), Reason: "Watches the server", Mark: "m2"}
	k.As("Developer").Refused("containers.guard.allow", allow, "agent", "NO-PERMISSION")
	k.As("Owner").Refused("containers.guard.allow", allow, "agent", "IDENTITY")
	allow.Mark = "m1"
	k.As("Owner").Confirmed().Refused("containers.guard.allow", allow, "agent", "CTR-CHANGED")
	allow.Mark = "m2"
	var g guardOut
	k.As("Owner").Confirmed().Do("containers.guard.allow", allow, "agent", &g)
	if len(g.Exceptions) != 1 || g.Exceptions[0].By != "Owner" || len(g.Risky) != 1 {
		t.Errorf("%+v", g)
	}
	in.Reason = ""
	if j := job(k, "Developer", "restart", in, "agent"); j.State != "succeeded" {
		t.Errorf("%+v", j.Error)
	}
	// With another setting the exception no longer counts.
	s.change(id("a"), "update", func(x *api.Container) { x.Mark = "m3" })
	w.until("other mark", func() bool { return w.rows["agent"].Mark == "m3" && !w.rows["agent"].Allowed })
	k.As("Developer").Refused("containers.restart", in, "agent", "CTR-GUARD-REFUSED")
	k.As("Owner").Do("containers.guard.withdraw", withdrawIn{Container: id("a")}, "", &g)
	if len(g.Exceptions) != 0 {
		t.Error(g.Exceptions)
	}
	// Stopping it was always possible.
	if j := job(k, "Developer", "stop", in, "agent"); j.State != "succeeded" {
		t.Errorf("%+v", j.Error)
	}

	// The rules themselves (CTR-27-T06, T07, T09, T10).
	set := func(p guard.Policy) GuardIn { return GuardIn{p} }
	name := GuardIn{}.Object().Name
	p := guard.Strict()
	p.Others, p.Own = "own", []string{"ports"}
	k.As("Developer").Refused("containers.guard.set", set(p), name, "NO-PERMISSION")
	k.As("Owner").Confirmed().Do("containers.guard.set", set(p), name, &g)
	if g.Policy.Others != "own" || m.facts(context.Background()).Policy.Others != "own" {
		t.Errorf("%+v", g.Policy)
	}
	for _, q := range []guard.Policy{{Others: "off", Admins: "ask"}, {Others: "strict", Admins: "never"}, {Others: "own", Admins: "ask", Own: []string{"privileged"}}, {Others: "strict", Admins: "ask", Registries: []string{"a b"}}} {
		k.As("Owner").Confirmed().Refused("containers.guard.set", set(q), name, "INVALID")
	}
	k.As("Owner").Confirmed().Do("containers.guard.set", set(guard.Strict()), name, &g)
	if g.Policy.Others != "strict" {
		t.Error(g.Policy)
	}
}

func TestCTR06_T04_RevealIsRecorded(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "web", "", "")
	connect(k, "full")
	in := RevealIn{Ref: ref("a", "web"), Variable: "DB_PASSWORD"}
	k.As("Developer").Refused("containers.reveal", in, "", "NO-PERMISSION")
	k.As("Owner").Refused("containers.reveal", in, "", "IDENTITY")
	var out api.RevealOut
	k.As("Owner").Confirmed().Do("containers.reveal", in, "", &out)
	if out.Value != "s3cret-value" {
		t.Error(out)
	}
	l, _ := k.Audit.Query(context.Background(), `WHERE action='containers.reveal'`)
	b, _ := json.Marshal(l)
	if !strings.Contains(string(b), "DB_PASSWORD") || strings.Contains(string(b), "s3cret") {
		t.Errorf("%s", b)
	}
	k.As("Viewer").Refused("containers.inspect", InspectIn{Ref: ref("a", "web"), View: "x"}, "", "INVALID")
}

func TestCTR07_T01_LogsOfAStack(t *testing.T) {
	k, _, s := setup(t)
	s.add("a", "web", "", "")
	s.add("b", "db", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.until("all", func() bool { return len(w.rows) == 2 })
	in := LogsIn{Targets: []api.Ref{ref("a", "web"), ref("b", "db")}, From: "start"}
	f, err := k.As("Developer").Stream("containers.logs", in).Recv()
	if err != nil {
		t.Fatal(err)
	}
	var m logs.Message
	_ = json.Unmarshal(f.Message, &m)
	if len(m.Entries) != 4 || !slices.IsSortedFunc(m.Entries, func(a, b logs.Entry) int { return strings.Compare(a.At, b.At) }) {
		t.Fatalf("%+v", m)
	}
	if e := m.Entries[3]; !e.Err || !strings.Contains(e.Text, "since true") || strings.Contains(e.Text, "blue horse") || !strings.Contains(e.Text, "[hidden: DB_PASSWORD]") {
		t.Errorf("%+v", e)
	}
	for _, x := range []LogsIn{{}, {Targets: in.Targets, From: "x"}, {Targets: in.Targets, Show: "x"}, {Targets: in.Targets, From: "time"}} {
		if _, err := k.As("Developer").Stream("containers.logs", x).Recv(); fault.From(err).Code != "INVALID" {
			t.Errorf("%+v %v", x, err)
		}
	}
	if _, err := k.As("Viewer").Stream("containers.logs", in).Recv(); fault.From(err).Code != "NO-PERMISSION" {
		t.Error(err)
	}
}

// A wanted stop that needed force is no crash, also after a restart of NOVA.
func TestCTR04_WantedStopSurvivesARestart(t *testing.T) {
	k, m, s := setup(t)
	s.add("a", "web", "", "")
	s.add("b", "other", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.state("web", Running)
	s.change(id("a"), "stop", func(x *api.Container) { x.Status, x.ExitCode, x.FinishedAt = "exited", 137, core.Now() })
	w.state("web", Stopped)
	if r := w.rows["web"]; r.Reason != "forced" {
		t.Error(r.Reason)
	}
	s.change(id("b"), "die", func(x *api.Container) { x.Status, x.ExitCode, x.FinishedAt = "exited", 137, core.Now() })
	w.state("other", Crashed)
	m.forget(api.Docker)
	s.mu.Lock()
	s.past = nil // the engine has forgotten it too
	s.mu.Unlock()
	m.mu.Lock()
	m.plans = map[string]plan{}
	m.mu.Unlock()
	m.follow(api.Docker, "full")
	n := watch(t, k)
	n.until("both are back", func() bool { return n.rows["web"].ID != "" && n.rows["other"].ID != "" })
	if a, b := n.rows["web"], n.rows["other"]; a.State != Stopped || a.Reason != "forced" || b.State != Crashed {
		t.Errorf("%s %s, %s", a.State, a.Reason, b.State)
	}
}
