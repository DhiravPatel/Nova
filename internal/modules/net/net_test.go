package nets

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/net/cards"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/ops"
	worker "github.com/nova-desktop/nova/internal/worker/net"
)

type bench struct {
	*coretest.Kit
	mu    sync.Mutex // the module looks in the background as well
	m     *Module
	facts cards.Facts
	way   cards.Out
	self  names.Self
	talks ports.Talks
	test  func(chain.In) (chain.Out, error)
	there api.NetWayOut
	asked []chain.In
	named int
}

type fakeCloud struct{ f cld.Facts }

func (f fakeCloud) Facts() (cld.Facts, bool) { return f.f, true }

type fakeContainers []api.Place

func (f fakeContainers) Places() []api.Place { return f }

func start(t *testing.T) *bench {
	t.Helper()
	b := &bench{
		facts: cards.Facts{Host: "box", Servers: []string{"10.0.0.2"}, Search: []string{}, Cards: []cards.More{
			{Name: "docker0", State: "up", Addresses: []cards.Address{{Address: "172.17.0.1", Bits: 16}}},
			{Name: "eth0", State: "up", Gateway4: "10.0.0.1", Addresses: []cards.Address{{Address: "10.0.0.5", Bits: 24, Given: true}}},
		}},
		way:  cards.Out{V4: cards.Path{State: "works", Ms: 4, From: "10.0.0.5"}, V6: cards.Path{State: "no-way"}},
		self: names.Self{V4: []string{"203.0.113.7"}, V6: []string{}, Behind: true},
	}
	b.Kit = coretest.New(t, func(k *core.Kernel) error {
		m, err := register(k)
		b.m = m
		if err != nil {
			return err
		}
		b.m.cards = func(context.Context) (names.Cards, error) {
			return names.Cards{Cards: []names.Card{{Name: "docker0", Kind: "containers", Up: true, Addresses: []string{"172.17.0.1"}, Devices: []string{}},
				{Name: "eth0", Kind: "network", Up: true, Internet: true, Addresses: []string{"10.0.0.5"}, Devices: []string{}}}}, nil
		}
		b.m.self = func(context.Context) (names.Self, error) { return locked(b, &b.self), nil }
		return nil
	})
	ops.Handle(b.Worker, worker.OpFacts, func(*ops.Call, struct{}) (cards.Facts, error) { return locked(b, &b.facts), nil })
	ops.Handle(b.Worker, worker.OpWay, func(*ops.Call, struct{}) (cards.Out, error) { return locked(b, &b.way), nil })
	ops.Handle(b.Worker, worker.OpTalks, func(*ops.Call, ports.Search) (ports.Talks, error) { return locked(b, &b.talks), nil })
	ops.Handle(b.Worker, worker.OpNames, func(_ *ops.Call, in worker.NamesIn) (worker.NamesOut, error) {
		b.set(func() { b.named++ })
		out := worker.NamesOut{Names: map[string]string{}}
		for _, a := range in.Addresses {
			out.Names[a] = "host.example"
		}
		return out, nil
	})
	ops.Handle(b.Worker, worker.OpTest, func(_ *ops.Call, in chain.In) (chain.Out, error) {
		b.set(func() { b.asked = append(b.asked, in) })
		return locked(b, &b.test)(in)
	})
	ops.Handle(b.Broker, api.OpNetworkWay, func(*ops.Call, api.NetWayIn) (api.NetWayOut, error) { return locked(b, &b.there), nil })
	return b
}

func (b *bench) set(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn()
}

func locked[T any](b *bench, v *T) T {
	b.mu.Lock()
	defer b.mu.Unlock()
	return *v
}

func put[T any](b *bench, at *T, v T) { b.set(func() { *at = v }) }

func hints(o Overview) map[string]Hint {
	out := map[string]Hint{}
	for _, h := range o.Hints {
		out[h.ID] = h
	}
	return out
}

func TestNET01_T01_TheRightAddress(t *testing.T) {
	b := start(t)
	who := b.As("Operator")
	var p Path
	who.Do("network.path", struct{}{}, "", &p)
	if !p.Behind || p.V4.State != "works" || p.Problem != nil || p.Inward6 != "unknown" {
		t.Fatalf("%+v", p)
	}
	var o Overview
	who.Do("network.get", showIn{}, "", &o)
	if len(o.Cards) != 1 || o.Folded != 1 || o.Cards[0].Kind != "network" || !o.Cards[0].Internet {
		t.Fatalf("%+v", o.Cards)
	}
	if len(o.Addresses) != 2 || o.Addresses[0].Use != useOutside || o.Addresses[0].Inner != "10.0.0.5" || o.Addresses[1].Use != usePrivate {
		t.Fatalf("%+v", o.Addresses)
	}
	if _, ok := hints(o)["behind"]; !ok {
		t.Fatalf("%+v", o.Hints)
	}
	who.Do("network.get", showIn{Show: "all"}, "", &o)
	if len(o.Cards) != 2 || o.Folded != 0 || len(o.Addresses) != 3 {
		t.Fatalf("%+v", o)
	}
}

func TestNET01_T02_NoWay(t *testing.T) {
	b := start(t)
	b.set(func() { b.way.V4.State, b.self = "silent", names.Self{V4: []string{}, V6: []string{}} })
	var p Path
	b.As("Owner").Do("network.path", struct{}{}, "", &p)
	if p.Problem == nil || p.Problem.Code != "NET-01-E1" || p.Problem.Message != "This server has no way to the internet." {
		t.Fatalf("%+v", p.Problem)
	}
	var o Overview
	b.As("Owner").Do("network.get", showIn{}, "", &o)
	if len(o.Addresses) != 1 || hints(o)["no-internet"].ID == "" {
		t.Fatalf("what still works has to be shown: %+v", o)
	}
}

func TestNET01_T03_OnlyTheNewerFamily(t *testing.T) {
	b := start(t)
	b.set(func() { b.way = cards.Out{V4: cards.Path{State: "no-way"}, V6: cards.Path{State: "works"}} })
	b.set(func() { b.self = names.Self{V4: []string{}, V6: []string{"2001:db8::7"}} })
	b.set(func() {
		b.talks.Streams = []ports.Stream{{Direction: ports.In, Other: "2606:4700::1", Open: 1, Count: 1}}
	})
	var p Path
	b.As("Owner").Do("network.path", struct{}{}, "", &p)
	if p.Inward6 != "yes" {
		t.Errorf("somebody from outside is connected: %+v", p)
	}
	var o Overview
	b.As("Owner").Do("network.get", showIn{}, "", &o)
	if hints(o)["only-newer"].ID == "" {
		t.Fatalf("%+v", o.Hints)
	}
	// A way that swallows everything is worse than none.
	b.m.mu.Lock()
	b.m.path = nil
	b.m.mu.Unlock()
	b.set(func() { b.way = cards.Out{V4: cards.Path{State: "works"}, V6: cards.Path{State: "silent"}} })
	b.As("Owner").Do("network.path", struct{}{}, "", nil)
	b.As("Owner").Do("network.get", showIn{}, "", &o)
	if hints(o)["newer-half"].ID == "" {
		t.Fatalf("%+v", o.Hints)
	}
}

func TestNET01_T04_T08_T09_ChangingAddress(t *testing.T) {
	b := start(t)
	b.Provide("cld", fakeCloud{cld.Facts{Provider: "aws", Name: "Amazon Web Services", Self: cloud.Self{Public: []netip.Addr{netip.MustParseAddr("203.0.113.7")}}}})
	b.Provide("ins.address", func(*core.Ctx) (string, int) { return "203.0.113.99", 22 })
	var o Overview
	b.As("Owner").Do("network.get", showIn{}, "", &o)
	h := hints(o)
	if o.Addresses[0].Changes != "maybe" || h["address-changes"].Data["provider"] != "Amazon Web Services" || h["other-address"].Data["address"] != "203.0.113.99" {
		t.Fatalf("%+v", o)
	}
	b.As("Owner").Do("network.path", struct{}{}, "", nil)
	b.set(func() { b.self.V4 = []string{"198.51.100.1"} })
	b.m.mu.Lock()
	b.m.path = nil
	b.m.mu.Unlock()
	b.As("Owner").Do("network.path", struct{}{}, "", nil)
	b.As("Owner").Do("network.get", showIn{}, "", &o)
	if hints(o)["provider-differs"].ID == "" {
		t.Fatalf("%+v", o.Hints)
	}
}

// Whoever switches the question off asks nobody outside.
func TestNET01_AskingIsASetting(t *testing.T) {
	b := start(t)
	if _, err := b.Settings.Set(t.Context(), "Owner", "", setAsk, askOff); err != nil {
		t.Fatal(err)
	}
	b.m.self = func(context.Context) (names.Self, error) { t.Error("somebody was asked"); return names.Self{}, nil }
	var p Path
	b.As("Owner").Do("network.path", struct{}{}, "", &p)
	if p.Asked {
		t.Fatalf("%+v", p)
	}
}

func TestNET_T05_T06_ValuesAndRights(t *testing.T) {
	b := start(t)
	o := b.As("Owner")
	o.Refused("network.get", map[string]any{"show": "some"}, "", "INVALID")
	o.Refused("network.talks", map[string]any{"group": "colour"}, "", "INVALID")
	o.Refused("network.talks", map[string]any{"show": "sideways"}, "", "INVALID")
	o.Refused("network.test", map[string]any{"target": "a.example", "from": "moon"}, "", "INVALID")
	o.Refused("network.test", map[string]any{"target": "a.example", "from": "container"}, "", "INVALID")
	o.Refused("network.test", map[string]any{"target": "a.example", "port": 70000}, "", "INVALID")
	o.Refused("network.test", map[string]any{"target": "-c evil"}, "", "INVALID")
	o.Refused("network.test.long", map[string]any{"target": "a.example", "from": "project", "project": "x"}, "", "INVALID")
	for _, a := range []string{"network.get", "network.path", "network.places", "network.talks"} {
		if _, err := b.As("Viewer").Try(a, struct{}{}, ""); fault.From(err).Status != 403 {
			t.Errorf("%s: %v", a, err)
		}
	}
	if _, err := b.As("Viewer").Try("network.test", testIn{Target: "a.example"}, ""); fault.From(err).Status != 403 {
		t.Error(err)
	}
	if len(locked(b, &b.asked)) > 0 {
		t.Errorf("a refused test was made: %+v", b.asked)
	}
}

func good(in chain.In) chain.Out {
	return chain.Out{Host: in.Host, Port: in.Port, Servers: []chain.Said{}, Addresses: []chain.Tried{{Address: "203.0.113.9", Door: "open"}},
		Links: []chain.Link{{Step: chain.Name, State: chain.Good}, {Step: chain.Way, State: chain.Note, Why: chain.NoEcho}, {Step: chain.Door, State: chain.Good, TookMs: 7}}}
}

func TestNET02_T01_T02_Test(t *testing.T) {
	b := start(t)
	b.set(func() { b.test = func(in chain.In) (chain.Out, error) { return good(in), nil } })
	var o Tested
	b.As("Developer").Do("network.test", testIn{Target: "https://me:pw@shop.example/secret?x=1"}, "", &o)
	if !o.Server.Works || o.Notice == nil || o.Notice.Code != "NET-02-E1" || o.Left != 9 {
		t.Fatalf("%+v", o)
	}
	if in := locked(b, &b.asked)[0]; in.Host != "shop.example" || in.Port != 443 || in.Speak != "webs" || len(in.Spare) < 6 {
		t.Fatalf("%+v", in)
	}
	put(b, &b.test, func(in chain.In) (chain.Out, error) {
		x := good(in)
		x.Links[2] = chain.Link{Step: chain.Door, State: chain.Bad, Why: chain.Silent}
		return x, nil
	})
	b.As("Developer").Do("network.test", testIn{Target: "shop.example"}, "", &o)
	if o.Server.Works || o.Server.Step != chain.Door || o.Server.Why != chain.Silent || !o.Again {
		t.Fatalf("%+v", o)
	}
}

func TestNET02_T03_FromAContainer(t *testing.T) {
	b := start(t)
	b.set(func() { b.test = func(in chain.In) (chain.Out, error) { return good(in), nil } })
	b.Provide("ctr", fakeContainers{{Ref: api.Ref{Engine: "docker", ID: "c1", Name: "web"}, Project: "shop"}})
	bad := func(step, why string) chain.Out {
		return chain.Out{Links: []chain.Link{{Step: step, State: chain.Bad, Why: why}}, Servers: []chain.Said{}, Addresses: []chain.Tried{{Address: "203.0.113.9", Door: why}}}
	}
	for want, w := range map[string]api.NetWayOut{
		"names":   {Networks: []string{"shop"}, Names: []string{}, Result: bad(chain.Name, chain.Missing)},
		"inner":   {Networks: []string{"shop"}, Names: []string{}, Inner: true, Result: bad(chain.Door, chain.Silent)},
		"way":     {Networks: []string{"shop"}, Names: []string{}, Result: bad(chain.Door, chain.Silent)},
		"network": {Networks: []string{}, Names: []string{}, Result: bad(chain.Way, chain.NoWay)},
		"shared":  {Shared: true, Networks: []string{}, Names: []string{}, Result: chain.Out{Links: []chain.Link{}, Servers: []chain.Said{}, Addresses: []chain.Tried{}}},
	} {
		b.set(func() { b.there = w })
		var o Tested
		b.As("Owner").Do("network.test", testIn{Target: "a.example", From: "container", Container: "c1"}, "", &o)
		if o.Compare != want || o.Name != "web" || !o.Server.Works {
			t.Errorf("%s: %+v", want, o)
		}
	}
	var o Tested
	b.As("Owner").Do("network.test", testIn{Target: "a.example", From: "project", Project: "shop"}, "", &o)
	if o.Name != "web" {
		t.Errorf("%+v", o)
	}
	b.As("Owner").Refused("network.test", testIn{Target: "a.example", From: "container", Container: "c9"}, "", "NET-NO-CONTAINER")
	var p placesOut
	b.As("Owner").Do("network.places", struct{}{}, "", &p)
	if len(p.Containers) != 1 {
		t.Fatal(p)
	}
}

// At most ten tests a minute for each person, and the long one counts too
// (NET-R2).
func TestNET02_T07_NoWeapon(t *testing.T) {
	b := start(t)
	b.set(func() { b.test = func(in chain.In) (chain.Out, error) { return good(in), nil } })
	now := time.Now()
	b.m.now = func() time.Time { return now }
	for range testsAMinute {
		b.As("Owner").Do("network.test", testIn{Target: "a.example"}, "", nil)
	}
	f := b.As("Owner").Refused("network.test", testIn{Target: "b.example"}, "", "NET-MANY")
	if f.Status != 429 || f.Data["afterMs"] == nil {
		t.Fatalf("%+v", f)
	}
	b.As("Owner").Refused("network.test.long", testIn{Target: "b.example"}, "", "NET-MANY")
	if len(locked(b, &b.asked)) != testsAMinute {
		t.Fatalf("%d tests were made", len(locked(b, &b.asked)))
	}
	b.As("Administrator").Do("network.test", testIn{Target: "a.example"}, "", nil)
	now = now.Add(time.Minute)
	b.As("Owner").Do("network.test", testIn{Target: "a.example"}, "", nil)
	for i := testsAMinute + 1; i < testsAnHour; i++ {
		now = now.Add(7 * time.Second)
		if _, err := b.m.take("Owner"); err != nil {
			t.Fatal(i, err)
		}
	}
	now = now.Add(time.Minute)
	if _, err := b.m.take("Owner"); fault.From(err).Code != "NET-MANY" {
		t.Fatalf("more than %d in an hour: %v", testsAnHour, err)
	}
}

func TestNET02_T04_OverTenMinutes(t *testing.T) {
	b := start(t)
	n := 0
	put(b, &b.test, func(in chain.In) (chain.Out, error) {
		if !in.Short {
			return chain.Out{}, errors.New("the long test only knocks")
		}
		x := good(in)
		if n++; n == 2 {
			x.Links[2] = chain.Link{Step: chain.Door, State: chain.Bad, Why: chain.Silent}
		}
		return x, nil
	})
	c, err := b.ForPerson(t.Context(), b.person("Owner"), "network.test.long", "NET-02")
	if err != nil {
		t.Fatal(err)
	}
	job, err := b.Jobs.Start(c, core.JobSpec{Kind: "t", Title: "t"}, func(j *core.Job) (any, error) {
		return b.m.runLong(j, chain.In{Host: "a.example", Port: 443, Speak: "webs", Short: true}, 50*time.Millisecond, 10*time.Millisecond)
	})
	if err != nil {
		t.Fatal(err)
	}
	if i := b.WaitJob(job.ID); i.State != "succeeded" || n != 5 {
		t.Fatalf("%+v %d", i, n)
	}
	// Only one at a time for each person.
	block := make(chan struct{})
	b.set(func() { b.test = func(in chain.In) (chain.Out, error) { <-block; return good(in), nil } })
	defer close(block)
	b.As("Owner").Do("network.test.long", testIn{Target: "a.example"}, "", nil)
	b.As("Owner").Refused("network.test.long", testIn{Target: "a.example"}, "", "NET-LONG-RUNS")
}

func (b *bench) person(role string) string { b.As(role); return role }

func TestNET03_T01_T03_T04_Groups(t *testing.T) {
	b := start(t)
	unit := procs.Unit{ID: "service:nginx.service", Kind: "service", Name: "nginx.service"}
	put(b, &b.talks, ports.Talks{Total: 18_400, Singles: []ports.Single{}, Streams: []ports.Stream{
		{Direction: ports.In, Door: 443, Other: "104.16.0.9", Program: "nginx", Unit: unit, Count: 900, Open: 200, Closing: 700, Received: 10},
		{Direction: ports.OutTo, Door: 5432, Other: "127.0.0.1", Inner: true, Program: "node", Count: 50, Open: 50},
		{Direction: ports.OutTo, Door: 443, Other: "198.51.100.3", Program: "node", Count: 30, Left: 30},
	}})
	var o Talks
	b.As("Operator").Do("network.talks", talksIn{Group: "program"}, "", &o)
	if o.Notice == nil || o.Notice.Code != "NET-03-E1" || o.Notice.Message != "18,400 connections. They are shown in groups." {
		t.Fatalf("%+v", o.Notice)
	}
	if len(o.Groups) != 2 || o.Inner != 50 || o.Groups[0].Forgets || !o.Groups[1].Forgets || o.Closing != 700 || o.Left != 30 {
		t.Fatalf("%+v", o)
	}
	if len(o.Shields) != 1 || o.Shields[0] != "Cloudflare" || o.Groups[0].Rows[0].Name != "host.example" || !o.Groups[0].Rows[0].World {
		t.Fatalf("%+v", o.Groups[0])
	}
	b.As("Operator").Do("network.talks", talksIn{Group: "target", Show: "in", Inner: true}, "", &o)
	if len(o.Groups) != 1 || o.Groups[0].Title != "Cloudflare" {
		t.Fatalf("%+v", o.Groups)
	}
	b.As("Operator").Do("network.talks", talksIn{Group: "door", Inner: true}, "", &o)
	if len(o.Groups) != 3 || o.Groups[0].Door != 443 {
		t.Fatalf("%+v", o.Groups)
	}
	if _, err := b.Settings.Set(t.Context(), "Owner", "", setAsk, askOff); err != nil {
		t.Fatal(err)
	}
	b.set(func() { b.named = 0 })
	b.As("Operator").Do("network.talks", talksIn{}, "", &o)
	if locked(b, &b.named) != 0 {
		t.Error("names were looked up although this is switched off")
	}
}

func TestNET03_T07_Watch(t *testing.T) {
	b := start(t)
	b.set(func() { b.talks = ports.Talks{Streams: []ports.Stream{}, Singles: []ports.Single{}} })
	s := b.As("Owner").Stream("network.talks.watch", talksIn{})
	defer s.Close()
	begun := time.Now()
	for range 2 {
		if _, err := s.Recv(); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(begun); d < time.Second || d > 8*time.Second {
		t.Fatal(d)
	}
}
