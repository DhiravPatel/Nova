package dom

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDOM01_T01_ConnectWithEverythingAsItStarts(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", ownV4)
	b.w.leads("www.shop.example", ownV4)
	var out addressOut
	b.own.Do("domains.connect", M{"name": "https://Shop.example/", "www": "redirect", "target": M{"kind": "port", "port": 3000}}, "", &out)
	if a := out.Address; a.State != waiting || a.Name != "shop.example" || !slices.Equal(a.Names, []string{"shop.example", "www.shop.example"}) || !a.ToMain {
		t.Fatalf("%+v", a)
	}
	id := out.Address.ID
	b.until("works", func() bool { return b.state(id) == works })
	a := b.address(id)
	if a.Certificate == nil || a.Certificate.State != valid || a.Certificate.Authority != "Let’s Encrypt" || a.Problem != nil {
		t.Fatalf("%+v %+v", a, a.Certificate)
	}
	s := b.site(id)
	if s.Certificate != a.Certificate.ID || !s.ToMain || s.Routes[0].Target.Ports[0].Port != 3000 {
		t.Fatalf("%+v", s)
	}
	// The test authority came first, with the same names.
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	if o := b.w.orders; len(o) != 2 || !o[0].Rehearse || o[1].Rehearse || o[0].Directory != b.m.rehearsal || o[1].Directory != b.m.standard || !slices.Equal(o[1].Expect, []string{ownV4}) {
		t.Fatalf("%+v", o)
	}
}

func TestDOM01_T02_T03_T04_RecordsAreNotRight(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", otherV4)
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	id := out.Address.ID
	dns := func() (d DNS) {
		b.w.pass(16 * time.Second)
		b.own.Do("domains.dns", M{"id": id}, "", &d)
		return d
	}
	d := dns()
	if d.State != wrong || d.Problem.Code != "DOM-01-E1" || d.Problem.Message != `"shop.example" leads to 203.0.113.9, but this server is 198.51.100.4.` {
		t.Fatalf("%+v %v", d, d.Problem)
	}
	if r := d.Records[0]; r.Value != ownV4 || r.Is[0] != otherV4 || d.Provider.Name != "Hetzner" {
		t.Fatalf("%+v %+v", d.Records, d.Provider)
	}
	b.w.leads("shop.example", ownV4, "2001:db8::9")
	if d = dns(); d.State != wrong || d.Problem.Code != "DOM-01-E2" || d.Records[1].State != extra || !strings.Contains(d.Problem.Next, "Remove") {
		t.Fatalf("%+v %v", d, d.Problem)
	}
	b.w.do(func() {
		l := b.w.records["shop.example"]
		l.Real[0], l.World[0] = answer("", 3600, ownV4), answer("Google", 2400, otherV4)
	})
	if d = dns(); d.State != spreading || d.Problem.Code != "DOM-01-E3" || !strings.Contains(d.Problem.Message, "40 minutes") || d.ReadyAt == "" {
		t.Fatalf("%+v %v", d, d.Problem)
	}
	if b.state(id) != waiting {
		t.Fatal(b.state(id))
	}
	b.w.leads("shop.example", ownV4)
	b.w.pass(time.Minute)
	b.until("works by itself", func() bool { return b.state(id) == works })
}

func TestDOM01_T05_Shield(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", "192.0.2.200")
	b.w.do(func() { l := b.w.records["shop.example"]; l.Shield = "Cloudflare"; b.w.records["shop.example"] = l })
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	b.until("works", func() bool { return b.state(out.Address.ID) == works })
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	if len(b.w.orders[0].Expect) != 0 {
		t.Fatal("the names lead to the service and not here")
	}
}

func TestDOM01_T06_UsedAndMoved(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	var c Checked
	b.own.Do("domains.check", M{"name": "shop.example"}, "", &c)
	if c.Used == nil || c.Used.By != "address" || c.Used.ID != a.ID || c.Used.Target != "Port 3000" || !c.WWW {
		t.Fatalf("%+v", c)
	}
	in := M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 4000}}
	b.own.Refused("domains.connect", in, "", "DOM-USED")
	in["move"] = true
	b.w.do(func() { b.w.listen[4000] = true })
	var out addressOut
	b.own.Do("domains.connect", in, "", &out)
	// No gap: the certificate goes along.
	if out.Address.State != works || b.site(out.Address.ID).Certificate != a.Certificate.ID || b.site(a.ID) != nil {
		t.Fatalf("%+v", out.Address)
	}
}

func TestDOM01_T07_UnfittingValues(t *testing.T) {
	b := start(t)
	ok := M{"kind": "port", "port": 3000}
	for _, n := range []string{"", "shop", "localhost", "a.localhost", "1.2.3.4", "*.shop.example", "shop_x.example", "-a.example", "a..example", strings.Repeat("a", 64) + ".example", "nova-entrance.invalid", "shop.example;x"} {
		b.own.Refused("domains.connect", M{"name": n, "www": "none", "target": ok}, "", "DOM-NAME")
	}
	b.own.Refused("domains.connect", M{"name": "a.example", "www": "maybe", "target": ok}, "", "INVALID")
	for _, x := range []M{{}, {"kind": "file"}, {"kind": "port"}, {"kind": "port", "port": 70000}, {"kind": "container", "container": "x", "port": 1}, {"kind": "folder", "folder": "/etc"}, {"kind": "folder", "folder": "/srv/../etc"}, {"kind": "redirect", "to": "javascript:alert(1)"}} {
		b.own.Refused("domains.connect", M{"name": "a.example", "www": "none", "target": x}, "", "INVALID")
	}
	for _, p := range append(ownPorts(), 80, 443) {
		b.own.Refused("domains.connect", M{"name": "a.example", "www": "none", "target": M{"kind": "port", "port": p}}, "", "DOM-OWN")
	}
	var out addressOut
	b.own.Do("domains.connect", M{"name": "bücher.example", "www": "none", "target": ok}, "", &out)
	if out.Address.Name != "xn--bcher-kva.example" || out.Address.Shown != "bücher.example" {
		t.Fatalf("%+v", out.Address)
	}
}

func TestDOM01_T08_Rights(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	for _, x := range b.Actions() {
		if strings.HasPrefix(x.Name, "domains.") && x.Permission != "domains.read" && x.Permission[0] != '*' && x.Name != "domains.redirects.read" { // a stream, see redirects_test.go
			b.As("Developer").Refused(x.Name, M{}, "", "NO-PERMISSION")
		}
	}
	b.As("Guest").Refused("domains.get", M{"id": a.ID}, "", "NO-PERMISSION")
}

func TestDOM01_T09_LooksEvery15SecondsWhileOpen(t *testing.T) {
	if every(time.Minute, true) != 15*time.Second || every(20*24*time.Hour, false) != 0 || every(20*24*time.Hour, true) != 15*time.Second {
		t.Fatal("the rhythm")
	}
	b := start(t)
	b.w.leads("shop.example", otherV4)
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	for range 5 {
		b.own.Do("domains.dns", M{"id": out.Address.ID}, "", nil)
	}
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	if n := b.w.looks["shop.example"]; n != 1 {
		t.Fatal("asked", n, "times")
	}
}

func TestDOM01_T10_WayBack(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	b.own.Do("domains.disconnect", M{"id": a.ID}, "", nil)
	if b.site(a.ID) != nil {
		t.Fatal("still there")
	}
	b.own.Do("domains.disconnect.back", M{"id": a.ID}, "", nil)
	if b.state(a.ID) != works || b.site(a.ID).Certificate != a.Certificate.ID {
		t.Fatal(b.state(a.ID))
	}
	_ = b.Close()
	b = startIn(t, dir, w)
	b.own.Do("domains.disconnect", M{"id": a.ID}, "", nil)
	if b.site(a.ID) != nil || b.state(a.ID) != off {
		t.Fatal("not after a restart")
	}
}
