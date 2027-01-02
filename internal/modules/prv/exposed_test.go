package prv

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/sec"
	"github.com/nova-desktop/nova/internal/ops"
)

type wall struct {
	mu    *sync.Mutex
	world map[int]string
	fail  error
}

func (w *wall) Reach(_ context.Context, _ string, port int) (sec.Reach, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.world[port]
	if s == "" {
		s = "yes"
	}
	return sec.Reach{World: s}, w.fail
}
func (w *wall) Set(*core.Ctx, sec.DoorIn) (sec.Applied, error) { return sec.Applied{}, nil }

type sky struct {
	mu       *sync.Mutex
	who      map[int]string
	provider string
}

func (s *sky) Reach(_ context.Context, _ string, port int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.who[port]; w != "" {
		return w
	}
	return "unknown"
}
func (s *sky) Facts() (cld.Facts, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cld.Facts{Provider: s.provider}, s.provider != ""
}

type watchBench struct {
	*coretest.Kit
	mu    sync.Mutex // the watcher of the module looks at the same time
	m     *Module
	doors []ports.Entry
	wall  *wall
	sky   *sky
	now   time.Time
	told  chan core.Event
}

func door(port int, program, reach string) ports.Entry {
	return ports.Entry{Port: port, Addresses: []string{"0.0.0.0"}, UID: 70, Account: "svc", ID: port, Start: 1, Program: program, Certain: true, Reach: reach, Unit: procs.Unit{Kind: "service", ID: "service:x"}, Inodes: []uint64{uint64(port)}}
}

func watching(t *testing.T) *watchBench {
	t.Helper()
	b := &watchBench{wall: &wall{world: map[int]string{}}, sky: &sky{who: map[int]string{}}, now: time.Now(), told: make(chan core.Event, 20)}
	b.wall.mu, b.sky.mu = &b.mu, &b.mu
	b.Kit = coretest.New(t, func(k *core.Kernel) (err error) {
		if b.m, err = register(k); err != nil {
			return err
		}
		k.On("port.exposed", func(_ context.Context, e core.Event) { b.told <- e })
		b.m.now = func() time.Time { return b.now }
		b.m.table = func() ([]ports.Listener, error) {
			var l []ports.Listener
			for _, e := range b.there() {
				l = append(l, ports.Listener{Address: netip.IPv4Unspecified(), Port: e.Port, UID: e.UID, Inode: e.Inodes[0]})
			}
			return l, nil
		}
		return nil
	})
	ops.Handle(b.Helper, "prv.ports", func(*ops.Call, struct{}) ([]ports.Entry, error) { return b.there(), nil })
	ops.Handle(b.Worker, "prv.ports", func(*ops.Call, struct{}) (workerList, error) { return workerList{UID: 1000, Entries: b.there()}, nil })
	b.Provide("sec.doors", sec.Doors(b.wall))
	b.Provide("cld", b.sky)
	return b
}

func (b *watchBench) there() []ports.Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.doors)
}

func (b *watchBench) set(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn()
}

func (b *watchBench) list(t *testing.T) (out exposedOut) {
	t.Helper()
	b.As("Owner").Do("ports.exposed", struct{}{}, "", &out)
	return out
}

func (b *watchBench) event(t *testing.T) *core.Event {
	t.Helper()
	select {
	case e := <-b.told:
		return &e
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}

func TestPRV08_T01_NoticesANewDatabase(t *testing.T) {
	b := watching(t)
	b.set(func() {
		b.doors = []ports.Entry{door(443, "nginx", ports.Public), door(22, "sshd", ports.Public), door(3000, "node", ports.Public), door(6379, "redis-server", ports.Inside)}
	})
	b.m.watch(t.Context(), false)
	if l := b.list(t); len(l.Ports) != 0 || !l.Judged || l.At == "" {
		t.Fatalf("%+v", l)
	}
	b.set(func() { b.doors = append(b.doors, door(5432, "postgres", ports.Public)) })
	b.m.watch(t.Context(), false) // the change is seen without force
	e := b.event(t)
	if e == nil || e.Object.ID != "5432" || e.Data["reach"] != "everyone" || e.Data["program"] != "postgres" {
		t.Fatalf("%+v", e)
	}
	l := b.list(t)
	if len(l.Ports) != 1 || !l.Ports[0].Delicate || l.Ports[0].State != worldOpen || l.Notice != nil {
		t.Fatalf("%+v", l)
	}
	b.m.watch(t.Context(), true)
	if e := b.event(t); e != nil {
		t.Fatalf("told twice: %+v", e)
	}
	// Closed in the firewall.
	b.set(func() { b.wall.world[5432] = "no" })
	b.m.watch(t.Context(), true)
	if l := b.list(t); len(l.Ports) != 0 {
		t.Fatalf("%+v", l)
	}
}

// What was there before NOVA looked for the first time is shown and not
// announced as new; the alert tells about it.
func TestPRV08_FirstLook(t *testing.T) {
	b := watching(t)
	b.set(func() {
		b.doors = []ports.Entry{door(3001, "grafana", ports.Public), door(27017, "mongod", ports.Public)}
	})
	if _, err := b.m.alarms(t.Context()); err == nil {
		t.Error("nothing is known before the first look")
	}
	b.m.watch(t.Context(), false)
	if e := b.event(t); e != nil {
		t.Errorf("%+v", e)
	}
	l, err := b.m.alarms(t.Context())
	if err != nil || len(l) != 1 || l[0].Value != 3001 {
		t.Errorf("databases belong to the Security Center: %+v %v", l, err)
	}
}

func TestPRV08_T02_CloudFirewallUnknown(t *testing.T) {
	b := watching(t)
	b.set(func() { b.sky.provider = "aws" })
	b.set(func() { b.doors = []ports.Entry{door(5432, "postgres", ports.Public)} })
	l := b.list(t)
	if len(l.Ports) != 1 || l.Ports[0].State != worldUnsure || l.Notice == nil || l.Notice.Code != "PRV-08-E1" ||
		l.Notice.Message != "The server's firewall is open, but the cloud firewall is unknown." {
		t.Fatalf("%+v", l)
	}
	for who, n := range map[string]int{"everyone": 1, "list": 0, "nobody": 0} {
		b.set(func() { b.sky.who[5432] = who })
		b.m.watch(t.Context(), true)
		if l := b.list(t); len(l.Ports) != n || n == 1 && l.Ports[0].State != worldOpen {
			t.Errorf("%s: %+v", who, l)
		}
	}
	if e := b.event(t); e == nil || e.Data["reach"] != "everyone" {
		t.Errorf("unsure has become sure: %+v", e)
	}
}

func TestPRV08_T03_Expected(t *testing.T) {
	b := watching(t)
	b.set(func() { b.doors = []ports.Entry{door(5432, "postgres", ports.Public)} })
	b.list(t)
	o := b.As("Owner")
	o.Refused("ports.expected.set", expectIn{Port: 5432, On: true}, "", "INVALID")
	o.Refused("ports.expected.set", expectIn{Port: 5432, On: true, Reason: "a\nb"}, "", "INVALID")
	o.Refused("ports.expected.set", expectIn{Port: 0, On: true, Reason: "x"}, "", "INVALID")
	o.Refused("ports.expected.set", expectIn{Port: 5433, On: true, Reason: "x"}, "", "PRV-NOT-EXPOSED")
	o.Do("ports.expected.set", expectIn{Port: 5432, On: true, Reason: "For the partner, until spring"}, "", nil)
	l := b.list(t)
	if l.Ports[0].Expected == nil || l.Ports[0].Expected.Reason != "For the partner, until spring" || !b.m.Expected(5432) {
		t.Fatalf("%+v", l)
	}
	// Another program on the same port is not covered.
	b.set(func() { b.doors = []ports.Entry{door(5432, "redis-server", ports.Public)} })
	b.m.watch(t.Context(), true)
	if l := b.list(t); l.Ports[0].Expected != nil || b.m.Expected(5432) || b.event(t) == nil {
		t.Fatalf("%+v", l)
	}
	b.set(func() { b.doors = []ports.Entry{door(5432, "postgres", ports.Public)} })
	o.Do("ports.expected.set", expectIn{Port: 5432}, "", nil)
	if l := b.list(t); l.Ports[0].Expected != nil {
		t.Fatalf("%+v", l)
	}
}

func TestPRV08_T05_T06_ModesAndRights(t *testing.T) {
	b := watching(t)
	in := door(15432, "docker-proxy", ports.Public)
	in.Forwards = 5432
	b.set(func() {
		b.doors = []ports.Entry{door(443, "nginx", ports.Public), door(22, "sshd", ports.Public), door(8000, "python3", ports.Public), in}
	})
	if l := b.list(t); len(l.Ports) != 1 || l.Ports[0].Port.Port != 15432 || l.Ports[0].Kind.ID != "postgres" {
		t.Fatalf("%+v", l.Ports)
	}
	if _, err := b.Settings.Set(t.Context(), "Owner", "", setWarn, "nothing"); err == nil {
		t.Error("an unknown choice was taken")
	}
	if _, err := b.Settings.Set(t.Context(), "Owner", "", setWarn, warnAll); err != nil {
		t.Fatal(err)
	}
	b.m.watch(t.Context(), true)
	if l := b.list(t); len(l.Ports) != 2 || l.Ports[1].Port.Port != 8000 || l.Ports[1].Delicate {
		t.Fatalf("%+v", l.Ports)
	}
	if _, err := b.As("Viewer").Try("ports.exposed", struct{}{}, ""); fault.From(err).Status != 403 {
		t.Error(err)
	}
	if _, err := b.As("Developer").Try("ports.expected.set", expectIn{Port: 15432, On: true, Reason: "x"}, ""); fault.From(err).Status != 403 {
		t.Error(err)
	}
	// The name of a program of another person stays hidden.
	p := door(6379, "redis-server", ports.Public)
	p.Unit = procs.Unit{Kind: "session", ID: "session:1"}
	b.set(func() { b.doors = []ports.Entry{p} })
	b.m.watch(t.Context(), true)
	for e := b.event(t); e != nil; e = b.event(t) {
		if e.Object.ID == "6379" && e.Data["program"] != nil {
			t.Errorf("%+v", e)
		}
	}
	var l exposedOut
	b.As("Developer").Do("ports.exposed", struct{}{}, "", &l)
	if len(l.Ports) != 1 || !l.Ports[0].Hidden || l.Ports[0].Program != "" || strings.Contains(l.Ports[0].Kind.ID, "redis") {
		t.Errorf("%+v", l.Ports)
	}
}

// If the firewall cannot be read, the last answer stays and nothing is called
// closed.
func TestPRV08_FirewallCannotBeRead(t *testing.T) {
	b := watching(t)
	b.set(func() { b.doors = []ports.Entry{door(5432, "postgres", ports.Public)} })
	b.list(t)
	b.set(func() { b.wall.fail = fault.New(503, "X", "x", "") })
	b.m.watch(t.Context(), true)
	if l := b.list(t); len(l.Ports) != 1 {
		t.Fatalf("%+v", l)
	}
}

// hand closes ports, as the Security Center does.
type hand struct {
	on     bool
	fail   error
	closed []int
}

func (h *hand) Agreed(context.Context) sec.Consent { return sec.Consent{On: h.on, By: "Robin"} }
func (h *hand) CloseNew(_ context.Context, port int, _ string) (sec.Applied, error) {
	h.closed = append(h.closed, port)
	return sec.Applied{}, h.fail
}

func TestPRV08_ClosesNewPorts(t *testing.T) {
	b := watching(t)
	h := &hand{}
	b.Provide("sec.closer", sec.Closer(h))
	look := func() { t.Helper(); b.m.watch(t.Context(), true) }
	sees := func(want ...int) {
		t.Helper()
		b.m.world.look.Lock()
		defer b.m.world.look.Unlock()
		if !slices.Equal(h.closed, want) {
			t.Fatalf("closed %v, want %v", h.closed, want)
		}
		h.closed = nil
	}
	on := func(v bool, err error) {
		b.m.world.look.Lock()
		defer b.m.world.look.Unlock()
		h.on, h.fail = v, err
	}
	old, redis, mongo := door(5432, "postgres", ports.Public), door(6379, "redis-server", ports.Public), door(27017, "mongod", ports.Public)
	on(true, nil)
	b.set(func() { b.doors = []ports.Entry{old} })
	look()
	sees() // it was open before
	if l := b.list(t); l.Closes == nil || !l.Closes.On || l.Closes.By != "Robin" {
		t.Fatalf("%+v", l)
	}
	on(false, nil)
	b.set(func() { b.doors = []ports.Entry{old, redis} })
	look()
	on(true, nil)
	look()
	sees() // nobody had agreed when it opened
	// Another change waits for its confirmation: it is tried again.
	on(true, fault.New(409, "SAFETY-BUSY", "x", "y"))
	b.set(func() { b.doors = []ports.Entry{old, redis, mongo} })
	look()
	sees(27017)
	on(true, nil)
	look()
	sees(27017)
	// Nobody confirmed, so it is open again. It is not closed in a circle.
	b.set(func() { b.wall.world[27017] = "no" })
	look()
	b.set(func() { b.wall.world[27017] = "yes" })
	look()
	sees()
}
