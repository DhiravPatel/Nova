package svc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/safety"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	workerprv "github.com/nova-desktop/nova/internal/worker/prv"
)

// Core and the helper with a real systemd in a container of its own:
// tools/vm testroot ./internal/modules/svc

const (
	mark = "nova-test-svc-m"
	dir  = "/etc/systemd/system/"
)

func TestMain(m *testing.M) {
	if d := os.Getenv("NOVA_TEST_SVC_SAFETY"); d != "" { // called by the timer
		k := &safety.Keeper{Dir: d, M: &safety.Linux{Name: mark + "safety"}, Now: time.Now}
		if err := k.Settle(context.Background(), slices.Contains(os.Args, "start")); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	alive, declared = 3*time.Second, time.Second
	os.Exit(alone.Main(m))
}

func sh(args ...string) string {
	b, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	return strings.TrimSpace(string(b))
}

type quick struct{ *safety.Linux }

func (q quick) Arm(ctx context.Context, d time.Duration) error { return q.Linux.Arm(ctx, d/20) }

type bench struct {
	*coretest.Kit
	t      *testing.T
	m      *Module
	events chan core.Event
}

func begin(t *testing.T, files map[string]string) *bench {
	t.Helper()
	alone.NeedsSystem(t)
	clean := func() {
		for _, x := range []string{"*.timer", "*.socket", "*.service"} {
			l, _ := filepath.Glob(dir + mark + x)
			for _, p := range l {
				sh("systemctl", "stop", filepath.Base(p))
				os.Remove(p)
			}
		}
		w, _ := filepath.Glob(dir + "*.wants/" + mark + "*")
		for _, p := range w {
			os.Remove(p)
		}
		sh("systemctl", "daemon-reload")
		sh("systemctl", "reset-failed", mark+"*")
	}
	clean()
	t.Cleanup(clean)
	for n, c := range files {
		if err := os.WriteFile(dir+mark+n, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh("systemctl", "daemon-reload")
	b := &bench{t: t, events: make(chan core.Event, 500)}
	b.Kit = coretest.New(t, func(k *core.Kernel) (err error) {
		b.m, err = register(k)
		k.On("service.*", func(_ context.Context, e core.Event) { b.events <- e })
		k.On("protection.*", func(_ context.Context, e core.Event) { b.events <- e })
		return err
	})
	self, _ := os.Executable()
	d := t.TempDir()
	helper.RegisterFor(b.Helper, &safety.Keeper{Dir: d, M: quick{&safety.Linux{Program: self, Name: mark + "safety", Env: []string{"NOVA_TEST_SVC_SAFETY=" + d}}}, Now: time.Now}, filepath.Join(d, "p.json"))
	workerprv.Register(b.Worker)
	return b
}

func service(run, more string) string {
	return "[Unit]\nDescription=A test of NOVA\n[Service]\nExecStart=" + run + "\n" + more
}

func (b *bench) list(in listIn) (out listOut) {
	b.t.Helper()
	b.As("Viewer").Do("services.list", in, "", &out)
	return out
}

func (l listOut) one(t *testing.T, name string) *Service {
	t.Helper()
	i := slices.IndexFunc(l.Services, func(s Service) bool { return s.Unit == mark+name })
	if i < 0 {
		t.Fatalf("%s is not in the list", name)
	}
	return &l.Services[i]
}

func (b *bench) run(action, unit, confirm string, more ...string) core.JobInfo {
	b.t.Helper()
	var j core.JobInfo
	b.As("Operator").Do("services."+action, controlIn{Unit: mark + unit, Also: more}, confirm, &j)
	return b.WaitJob(j.ID)
}

// event waits for one event about a unit.
func (b *bench) event(name, unit string, fits func(core.Data) bool) core.Event {
	b.t.Helper()
	end := time.After(15 * time.Second)
	for {
		select {
		case e := <-b.events:
			if e.Name == name && e.Object.ID == mark+unit && (fits == nil || fits(e.Data)) {
				return e
			}
		case <-end:
			b.t.Fatalf("no %s about %s", name, unit)
		}
	}
}

func TestSVC01_RealList(t *testing.T) {
	b := begin(t, map[string]string{
		"a.service": service("/bin/sleep infinity", ""), "bad.service": service("/bin/false", ""),
		"wake.service": service("/bin/cat", "StandardInput=socket\n"), "wake.socket": "[Socket]\nListenStream=/run/" + mark + "\n",
		"once.service": service("/bin/true", "Type=oneshot\nRemainAfterExit=yes\n"), "off.service": service("/bin/true", ""),
	})
	sh("systemctl", "start", mark+"a.service", mark+"wake.socket", mark+"once.service")
	sh("systemctl", "start", mark+"bad.service")
	time.Sleep(200 * time.Millisecond)
	began := time.Now()
	l := b.list(listIn{}) // T01: mine and failed
	t.Log(len(l.Services), "services", l.Counts, time.Since(began))
	for n, want := range map[string]string{"a.service": units.Running, "bad.service": units.Failed, "wake.service": units.Waits, "once.service": units.Done, "off.service": units.Off} {
		if s := l.one(t, n); s.State != want || s.Group != units.Mine || s.Title != "A test of NOVA" {
			t.Errorf("%s: %+v, expected %s", n, s, want)
		}
	}
	if s := l.one(t, "bad.service"); s.Exit == nil || s.Exit.Code != 1 || l.Services[0].State != units.Failed {
		t.Errorf("%+v", s)
	}
	if s := l.one(t, "wake.service"); !slices.Equal(s.Triggers, []Trigger{{mark + "wake.socket", true}}) {
		t.Errorf("%+v", s)
	}
	if s := l.one(t, "a.service"); s.Memory == 0 || s.Since == "" {
		t.Errorf("%+v", s)
	}
	all := b.list(listIn{Group: "all", Sort: "name"})
	vital := map[string]string{}
	for _, s := range all.Services {
		if s.Vital != "" {
			vital[s.Unit] = s.Vital
			if slices.Contains(s.Can, "stop") {
				t.Error("can be stopped:", s.Unit)
			}
		}
	}
	t.Log(len(all.Services), "in all, vital:", vital)
	for u, c := range map[string]string{"ssh.service": "ssh", "systemd-networkd.service": "network", "systemd-resolved.service": "names", "dbus.service": "core"} {
		if vital[u] != c {
			t.Errorf("%s is %q", u, vital[u])
		}
	}
	for _, in := range []listIn{{Group: "other"}, {Sort: "size"}} { // T05
		b.As("Viewer").Refused("services.list", in, "", "INVALID")
	}
	b.As("Guest").Refused("services.list", listIn{}, "", "NO-PERMISSION") // T06
	var d details
	b.As("Viewer").Do("services.get", unitIn{"ssh.service"}, "", &d)
	if d.Vital != "ssh" || d.Effects["stop"].Class != "ssh" {
		t.Errorf("%+v", d)
	}
	b.As("Viewer").Refused("services.get", unitIn{"nothing.service"}, "", "SVC-GONE")
}

func TestSVC01_T07_LiveWithinOneSecond(t *testing.T) {
	b := begin(t, map[string]string{"a.service": service("/bin/sleep infinity", "")})
	s := b.As("Viewer").Stream("services.watch", listIn{})
	next := func(want string) time.Duration {
		began := time.Now()
		for time.Since(began) < 10*time.Second {
			raw, err := s.Recv()
			if err != nil {
				t.Fatal(err)
			}
			var l listOut
			if json.Unmarshal(raw.Message, &l) == nil && l.Services != nil && l.one(t, "a.service").State == want {
				return time.Since(began)
			}
		}
		t.Fatal("never", want)
		return 0
	}
	next(units.Off)
	var took []time.Duration
	for range 10 {
		go sh("systemctl", "start", mark+"a.service")
		took = append(took, next(units.Running))
		go sh("systemctl", "stop", mark+"a.service")
		took = append(took, next(units.Off))
	}
	slices.Sort(took)
	t.Log("shown after", took[len(took)/2], "at most", took[len(took)-1])
	if took[18] > time.Second {
		t.Error("too slow", took)
	}
	// It ends by itself while somebody looks: an event and a condition.
	sh("systemctl", "start", mark+"a.service")
	next(units.Running)
	sh("systemctl", "kill", "-s", "KILL", mark+"a.service")
	if e := b.event("service.failed", "a.service", nil); e.Data["exitCode"] != 9 || e.Data["by"] != nil {
		t.Errorf("%+v", e)
	}
	if l, err := b.m.conditions(context.Background()); err != nil || len(l) != 1 || l[0].Object.ID != mark+"a.service" {
		t.Errorf("%+v %v", l, err)
	}
}

func TestSVC01_T02_NoAnswer(t *testing.T) {
	b := begin(t, nil)
	b.m.open = func(context.Context) (*units.Bus, error) { return nil, units.Silent(fmt.Errorf("no answer")) }
	b.As("Viewer").Refused("services.list", listIn{}, "", "SVC-01-E1")
	if _, err := b.As("Viewer").Stream("services.watch", listIn{}).Recv(); err == nil || !strings.Contains(err.Error(), "SVC-01-E1") {
		t.Error(err)
	}
}

func TestSVC02_Control(t *testing.T) {
	b := begin(t, map[string]string{
		"a.service":    service("/bin/sleep infinity", "ExecReload=/bin/true\n"),
		"late.service": service("/bin/sh -c 'sleep 1.2; exit 3'", ""),
		"none.service": service("/usr/bin/nova-test-nothing", ""),
		"rude.service": service("/bin/sh -c 'trap \"exit 7\" TERM; sleep 600 & wait'", ""),
		"wake.service": service("/bin/cat", "StandardInput=socket\n"), "wake.socket": "[Socket]\nListenStream=/run/" + mark + "\n",
	})
	began := time.Now()
	var j core.JobInfo
	b.As("Operator").Do("services.start", controlIn{Unit: mark + "a.service"}, "", &j)
	t.Log("accepted after", time.Since(began)) // T09
	if i := b.WaitJob(j.ID); i.State != "succeeded" || !strings.Contains(string(i.Result), `"state":"running"`) {
		t.Fatalf("%+v %s", i, i.Result)
	}
	if e := b.event("service.state-changed", "a.service", func(d core.Data) bool { return d["to"] == units.Running }); e.Data["by"] != "Operator" || e.Data["reason"] != "asked" {
		t.Errorf("%+v", e)
	}
	for _, a := range []string{"restart", "reload", "stop"} { // T01, T10
		c := map[string]string{"restart": mark + "a", "stop": mark + "a"}[a]
		if i := b.run(a, "a.service", c); i.State != "succeeded" {
			t.Fatalf("%s: %+v", a, i.Error)
		}
	}
	// T03
	i := b.run("start", "late.service", "")
	if i.Error == nil || i.Error.Code != "SVC-02-E2" || i.Error.Message != "The service ended after 1 second." {
		t.Errorf("%+v", i.Error)
	}
	i = b.run("start", "none.service", "")
	t.Log(i.Error, i.Error.Next)
	if i.Error.Next != "Its program was not found or is not executable." {
		t.Errorf("%+v", i.Error)
	}
	// T12: a stop on wish is no failure, whatever code it ends with.
	if i := b.run("start", "rude.service", ""); i.State != "succeeded" {
		t.Fatalf("%+v", i.Error)
	}
	time.Sleep(300 * time.Millisecond)
	i = b.run("stop", "rude.service", mark+"rude")
	if i.State != "succeeded" || !strings.Contains(string(i.Result), `"state":"off"`) {
		t.Errorf("%+v %s", i.Error, i.Result)
	}
	time.Sleep(time.Second)
	b.m.glance(context.Background())
	l, err := b.m.conditions(context.Background())
	l = slices.DeleteFunc(l, func(c alr.Condition) bool { return !strings.HasPrefix(c.Object.ID, mark) })
	for _, c := range l {
		if strings.Contains(c.Object.ID, "rude") {
			t.Error("the alerts call it a failure", c)
		}
	}
	if err != nil || len(l) != 2 {
		t.Errorf("%+v %v", l, err)
	}
	// T05
	sh("systemctl", "start", mark+"wake.socket")
	i = b.run("stop", "wake.service", mark+"wake")
	if !strings.Contains(string(i.Result), `"wakes":["`+mark+`wake.socket"]`) {
		t.Errorf("%s", i.Result)
	}
	i = b.run("stop", "wake.service", mark+"wake", mark+"wake.socket")
	if !strings.Contains(string(i.Result), `"wakes":[]`) || sh("systemctl", "is-active", mark+"wake.socket") != "inactive" {
		t.Errorf("%+v %s", i.Error, i.Result)
	}
	// T04, T07, T08
	b.As("Owner").Refused("services.stop", controlIn{Unit: "ssh.service"}, "ssh", "SVC-02-E3")
	b.As("Owner").Refused("services.restart", controlIn{Unit: "ssh.service"}, "ssh", "SVC-02-E3")
	b.As("Owner").Refused("services.stop", controlIn{Unit: "-.slice"}, "-.slice", "SVC-GONE")
	b.As("Viewer").Refused("services.start", controlIn{Unit: mark + "a.service"}, "", "NO-PERMISSION")
	b.As("Operator").Refused("services.stop", controlIn{Unit: mark + "a.service"}, "", "CONFIRM")
}

func TestSVC11_Vital(t *testing.T) {
	b := begin(t, map[string]string{"way.service": service("/bin/sleep infinity", "")})
	sh("systemctl", "start", mark+"way.service")
	unit := mark + "way.service"
	name := mark + "way"
	owner := b.As("Owner")
	b.As("Developer").Refused("services.protect", protectIn{unit, true}, name, "NO-PERMISSION") // T06
	owner.Confirmed().Do("services.protect", protectIn{unit, true}, name, nil)
	l := b.list(listIn{})
	if s := l.one(t, "way.service"); s.Vital != units.Chosen || slices.Contains(s.Can, "stop") {
		t.Fatalf("%+v", s)
	}
	b.As("Operator").Refused("services.stop", controlIn{Unit: unit}, name, "SVC-02-E3")
	owner.Confirmed().Refused("services.restart-vital", vitalIn{Unit: unit, Minutes: 11}, name, "INVALID") // T05
	var w Waiting
	owner.Confirmed().Do("services.restart-vital", vitalIn{Unit: unit}, name, &w)
	if w.State != safety.Waiting || w.Left < 110 || w.Left > 120 { // the setting: 2 minutes
		t.Fatalf("%+v", w)
	}
	if l := b.list(listIn{}); len(l.Changes) != 1 || l.Changes[0].ID != w.ID || l.Changes[0].Left < 100 {
		t.Fatalf("%+v", l.Changes)
	}
	owner.Refused("services.confirm", changeIn{w.ID}, "", "SAFETY-NO-PROOF")
	// T02 and T09: nobody confirms, and it is announced and recorded once.
	time.Sleep(6500 * time.Millisecond)
	b.m.askChanges(context.Background())
	b.m.askChanges(context.Background())
	e := b.event("protection.reverted", "way.service", nil)
	if e.Data["reason"] != "timer" {
		t.Errorf("%+v", e)
	}
	time.Sleep(300 * time.Millisecond)
	for len(b.events) > 0 {
		if e := <-b.events; e.Name == "protection.reverted" {
			t.Error("announced twice")
		}
	}
	owner.Refused("services.confirm", changeIn{w.ID}, "", "SVC-11-E1")
	// T08: by hand.
	owner.Confirmed().Do("services.restart-vital", vitalIn{Unit: unit, Minutes: 10}, name, &w)
	owner.Do("services.take-back", changeIn{w.ID}, "", &w)
	if w.State != safety.Returned || w.Reason != "person" {
		t.Errorf("%+v", w)
	}
}

// With a right on one service, people see and control only that one.
func TestPRM05_Services(t *testing.T) {
	b := begin(t, map[string]string{"a.service": service("/bin/sleep 600", ""), "b.service": service("/bin/sleep 600", "")})
	b.Reaches(map[string]core.Reach{"services.list": {Mode: core.ReachItself}, "services.get": {Mode: core.ReachAt, At: []string{"service:unit"}}, "services.start": {Mode: core.ReachAt, At: []string{"service:unit", "service:also"}}})
	c := b.Person(core.Person{ID: "one", Name: "One", Account: coretest.Account, Grants: []core.Grant{{Role: "Operator", Scope: core.Scope{Kind: core.ScopeService, ID: mark + "a.service"}}}})
	var l listOut
	c.Do("services.list", listIn{}, "", &l)
	if len(l.Services) != 1 || l.Services[0].Unit != mark+"a.service" {
		t.Fatalf("%d services", len(l.Services))
	}
	c.Do("services.get", map[string]string{"unit": mark + "a.service"}, "", nil)
	c.Refused("services.get", map[string]string{"unit": mark + "b.service"}, "", "NOT-FOUND")
	c.Refused("services.start", controlIn{Unit: mark + "b.service"}, "", "NOT-FOUND")
	c.Refused("services.start", controlIn{Unit: mark + "a.service", Also: []string{mark + "b.service"}}, "", "NOT-FOUND")
	var j core.JobInfo
	c.Do("services.start", controlIn{Unit: mark + "a.service"}, "", &j)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Errorf("%+v", i)
	}
}
