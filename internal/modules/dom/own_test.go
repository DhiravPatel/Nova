package dom

import (
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/names"
)

func (b *bed) system() *core.Ctx { return b.Kernel.System(b.T.Context(), "ins.reach.begin", "INS-06") }

func (b *bed) opened(port int, l ...string) string {
	b.T.Helper()
	id, err := b.m.OwnOpen(b.system(), l, port)
	if err != nil {
		b.T.Fatal(err)
	}
	return id
}

func TestINS08_OwnNameSharesTheEngine(t *testing.T) {
	b := start(t)
	site := b.connected("shop.example.com")
	const name = "nova.example.com"
	id := b.opened(443, name)
	o, _ := b.m.OwnSee(t.Context(), id)
	if o.State != waiting || o.Good || o.Port != 443 {
		t.Fatalf("%+v", o)
	}
	// INS-08-E1: the record leads elsewhere, then it is corrected.
	b.w.leads(name, otherV4)
	b.w.pass(time.Minute)
	b.until("the wrong record is seen", func() bool {
		o, _ = b.m.OwnSee(t.Context(), id)
		return o.Problem != nil && o.Problem.Code == "DOM-01-E1"
	})
	b.w.leads(name, ownV4)
	b.w.pass(time.Minute)
	b.until("it works", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Good })
	if o.Fingerprint == "" || o.Certificate.Next == "" {
		t.Errorf("no renewal is planned: %+v", o)
	}
	x := b.site(id)
	if x == nil || x.Record || x.Gate != nil || x.Routes[0].Target.Kind != entrance.Door || x.Certificate == "" {
		t.Fatalf("%+v", x)
	}
	if b.site(site.ID) == nil {
		t.Error("the website is gone")
	}
	// Opening again changes nothing.
	n := len(b.w.orders)
	if again := b.opened(443, name); again != id {
		t.Error("a second record")
	}
	// Nobody changes it in the list of addresses, and nobody takes its name.
	b.own.Refused("domains.disconnect", M{"id": id}, "", "DOM-NOVA")
	b.own.Refused("domains.connect", M{"name": name, "www": "none", "move": true, "target": M{"kind": "port", "port": 3000}}, "", "DOM-USED")
	// Closing takes it away at once; opening it later needs no new certificate.
	if err := b.m.OwnClose(b.system(), id); err != nil || b.site(id) != nil {
		t.Fatal(err, b.site(id))
	}
	if again := b.opened(443, name); again != id {
		t.Error("the former certificate is not used")
	}
	if o, _ = b.m.OwnSee(t.Context(), id); !o.Good || len(b.w.orders) != n {
		t.Errorf("good %v, orders %d to %d", o.Good, n, len(b.w.orders))
	}
	// Without a web server it can still be closed.
	b.w.do(func() { b.w.server = nil })
	b.m.forgetEntrance()
	if err := b.m.OwnClose(b.system(), id); err != nil {
		t.Error(err)
	}
}

func TestINS09_BareAddress(t *testing.T) {
	w := newWorld(t)
	w.life = 160 * time.Hour
	b := startIn(t, dirWithKey(t), w)
	for _, l := range [][]string{{otherV4}, {"127.0.0.1"}, {ownV4, "x.example.com"}, {"10.0.0.1"}, {}, {"*.example.com"}, {"a b"}} {
		if _, err := b.m.OwnNames(t.Context(), l); err == nil {
			t.Errorf("%v was accepted", l)
		}
	}
	l, err := b.m.OwnNames(t.Context(), []string{ownV4})
	if err != nil {
		t.Fatal(err)
	}
	id := b.opened(9443, l...)
	var o Own
	b.until("it works", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Good })
	if x := b.site(id); x.Port != 9443 || x.Names[0] != ownV4 {
		t.Errorf("%+v", x)
	}
	// Renewed after two to three days of six.
	in := core.ParseTime(o.Certificate.Next).Sub(b.w.clock())
	if in < 48*time.Hour || in > 72*time.Hour {
		t.Errorf("renewed after %v", in)
	}
	first := o.Certificate.ID
	b.w.pass(in + time.Minute)
	b.m.hurry()
	b.until("renewed", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Certificate.ID != first && o.Good })

	// INS-09-E2: the second failure in a row is an alarm, the first is not.
	b.w.do(func() {
		b.w.fail[ownV4] = fault.New(409, names.FaultProof, "x", "y").With("name", ownV4).With("cause", "closed")
	})
	b.w.pass(64*time.Hour + time.Minute)
	b.m.hurry()
	b.until("one failure", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Certificate.Attempts == 1 })
	if l, _ := b.m.conditions(t.Context()); len(l) != 0 {
		t.Errorf("an alarm after one failure: %+v", l)
	}
	b.w.pass(2 * time.Hour)
	b.m.hurry()
	b.until("two failures", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Certificate.Attempts == 2 })
	if l, _ := b.m.conditions(t.Context()); len(l) != 1 {
		t.Errorf("no alarm after two failures: %+v", l)
	}
	if !o.Good || o.Problem == nil {
		t.Errorf("%+v", o)
	}
	// Switched off for a week: the old certificate counts no more, and the new one comes first.
	b.w.do(func() { delete(b.w.fail, ownV4) })
	b.w.pass(7 * 24 * time.Hour)
	if o, _ = b.m.OwnSee(t.Context(), id); o.Good {
		t.Error("an expired certificate is good")
	}
	b.m.hurry()
	b.until("a new one", func() bool { o, _ = b.m.OwnSee(t.Context(), id); return o.Good })
}

func TestINS08_E4_LookBefore(t *testing.T) {
	b := start(t)
	b.w.leads("nova.example.com", ownV4)
	l, err := b.m.OwnLookAt(b.system(), []string{"nova.example.com"}, 443)
	if err != nil || l.Server != "nginx" || !l.Alone || l.DNS.State != right {
		t.Fatalf("%+v %v", l, err)
	}
	b.w.do(func() {
		b.w.files = []entrance.FoundSite{{File: "/etc/nginx/sites-enabled/old", Names: []string{"old.example.com"}, Ports: []int{443}}}
	})
	if l, _ = b.m.OwnLookAt(b.system(), []string{"nova.example.com"}, 3000); l.Alone || l.PortUsed == "" {
		t.Errorf("%+v", l)
	}
	if _, err := b.m.OwnOpen(b.system(), []string{"nova.example.com"}, 3000); fault.From(err).Code != "DOM-PORT" {
		t.Error(err)
	}
	if l, _ = b.m.OwnLookAt(b.system(), []string{"old.example.com"}, 443); l.Used == nil {
		t.Error("the name of another site is free")
	}
	b.w.do(func() {
		b.w.server.Role = entry.Watch
	})
	if l, _ = b.m.OwnLookAt(b.system(), []string{"nova.example.com"}, 443); l.Server != "" {
		t.Error(l.Server)
	}
}
