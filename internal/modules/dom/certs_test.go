package dom

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

func (b *bed) ordered() (n int) {
	b.w.do(func() {
		for _, o := range b.w.orders {
			if !o.Rehearse {
				n++
			}
		}
	})
	return n
}

func (b *bed) renew(id string) core.JobInfo {
	b.T.Helper()
	var j core.JobInfo
	b.own.Do("domains.certificate.renew", M{"id": id}, "", &j)
	return b.WaitJob(j.ID)
}

func TestDOM03_LifeCycle(t *testing.T) {
	all := []string{requested, valid, due, failed, expired, replaced}
	may := "requested>valid requested>failing valid>due due>replaced due>failing failing>replaced failing>expired expired>replaced replaced>valid"
	for _, x := range all {
		for _, y := range all {
			q := &cert{State: x}
			if err := q.become(y); (err == nil) != (x == y || slices.Contains(strings.Fields(may), x+">"+y)) {
				t.Errorf("%s to %s: %v", x, y, err)
			}
		}
	}
}

func TestDOM03_T02_T03_T04_Failures(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", ownV4)
	again := b.w.clock().Add(50 * time.Hour).UTC().Format(time.RFC3339)
	b.w.do(func() {
		b.w.fail["shop.example"] = fault.New(409, names.FaultProof, "x", "y").With("name", "shop.example").With("cause", "closed")
	})
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	id := out.Address.ID
	b.until("fails", func() bool { return b.state(id) == failing })
	a := b.address(id)
	if a.Problem.Code != "DOM-03-E1" || !strings.Contains(a.Problem.Next, "Port 80") || a.Certificate.State != failed || a.Certificate.Attempts != 1 || b.ordered() != 0 {
		t.Fatalf("%+v %+v", a.Problem, a.Certificate)
	}
	b.w.do(func() {
		b.w.fail["shop.example"] = fault.New(429, names.FaultLimit, "x", "y").With("again", again)
	})
	if j := b.renew(id); j.State != "failed" || j.Error.Code != "DOM-03-E2" || j.Error.Data["again"] != core.FormatTime(core.ParseTime(again)) {
		t.Fatalf("%+v", j.Error)
	}
	if q := b.address(id).Certificate; q.Next != core.FormatTime(core.ParseTime(again)) {
		t.Fatalf("%+v", q)
	}
	// Asking again would only make it longer.
	b.own.Refused("domains.certificate.renew", M{"id": id}, "", "DOM-03-E2")
	b.w.pass(51 * time.Hour)
	b.w.do(func() {
		b.w.fail["shop.example"] = fault.New(409, names.FaultForbids, "x", "y").With("name", "shop.example").With("allowed", []string{"letsencrypt.org"})
	})
	if j := b.renew(id); j.Error == nil || j.Error.Code != "DOM-03-E3" || !strings.Contains(j.Error.Next, "letsencrypt.org") {
		t.Fatalf("%+v", j.Error)
	}
	b.w.do(func() { delete(b.w.fail, "shop.example") })
	if j := b.renew(id); j.State != "succeeded" || b.state(id) != works {
		t.Fatalf("%+v", j)
	}
}

func TestDOM03_T09_RenewalInTime(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, life := range []time.Duration{time.Hour, 24 * time.Hour, 6 * 24 * time.Hour, 45 * 24 * time.Hour, 90 * 24 * time.Hour, 398 * 24 * time.Hour} {
		end := start.Add(life)
		at := latest(start, end)
		if at.Sub(start) > life*2/3 {
			t.Errorf("%v: later than two thirds", life)
		}
		// DOM-R2: three attempts fit before the end.
		n := 0
		for x := at; x.Before(end); n++ {
			x = x.Add(pause(n+1, end.Sub(x)))
		}
		if n < 3 {
			t.Errorf("%v: %d attempts", life, n)
		}
	}
	for i, want := range []int{1, 2, 4, 8, 12, 24, 24} {
		if p := pause(i+1, 0); p != time.Duration(want)*time.Hour {
			t.Error(i, p)
		}
	}
}

func TestDOM03_T01_T10_RenewAndBack(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	first := a.Certificate
	w.pass(61 * 24 * time.Hour)
	b.m.hurry()
	b.until("renewed by itself", func() bool { return b.address(a.ID).Certificate.ID != first.ID })
	b.w.do(func() {
		if o := b.w.orders[len(b.w.orders)-1]; o.Rehearse || o.Replaces == "" {
			t.Errorf("%+v", o)
		}
	})
	q := b.address(a.ID).Certificate
	if q.State != valid || q.Former == nil || q.Former.ID != first.ID {
		t.Fatalf("%+v", q)
	}
	b.own.Do("domains.certificate.back", M{"id": a.ID}, "", nil)
	if b.site(a.ID).Certificate != first.ID {
		t.Fatal("not back")
	}
	_ = b.Close()
	b = startIn(t, dir, w)
	b.m.hurry()
	time.Sleep(50 * time.Millisecond)
	if x := b.address(a.ID).Certificate; x.ID != first.ID || x.State != valid || x.Former == nil || x.Former.ID != q.ID {
		t.Fatalf("%+v", x) // it would be renewed at once if the plan did not know that this was a choice
	}
	b.own.Do("domains.certificate.back", M{"id": a.ID}, "", nil)
	if b.site(a.ID).Certificate != q.ID {
		t.Fatal("not forth")
	}
	w.pass(30 * 24 * time.Hour) // the first one has ended now
	b.own.Refused("domains.certificate.back", M{"id": a.ID}, "", "DOM-NO-FORMER")
}

// From agent B: a certificate counts only after Kept, and a refused exchange
// costs no second order.
func TestDOM03_RefusedExchangeKeepsTheChain(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	n := b.ordered()
	w.do(func() { w.deaf = true })
	if j := b.renew(a.ID); j.State != "failed" || j.Error.Code != "DOM-UNHEALTHY" {
		t.Fatalf("%+v", j)
	}
	q := b.address(a.ID)
	if q.Certificate.ID != a.Certificate.ID || q.Certificate.State != failed || q.State != works || b.site(a.ID).Certificate != a.Certificate.ID {
		t.Fatalf("%+v %+v", q, q.Certificate)
	}
	_ = b.Close()
	w.do(func() { w.deaf = false })
	b = startIn(t, dir, w)
	if j := b.renew(a.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if got := b.ordered(); got != n+1 {
		t.Fatalf("%d orders instead of 1", got-n)
	}
	if x := b.address(a.ID).Certificate; x.ID == a.Certificate.ID || x.State != valid || x.Former.ID != a.Certificate.ID {
		t.Fatalf("%+v", x)
	}
}

func TestDOM03_T05_OffForWeeks(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	quiet, busy := b.connected("quiet.example"), b.connected("busy.example")
	w.pass(20 * 24 * time.Hour)
	young := b.connected("young.example")
	w.pass(75 * 24 * time.Hour) // the first two have ended, the third is due
	at := w.clock().Unix()
	if _, err := b.Volatile.Exec(t.Context(), `INSERT INTO dom_traffic VALUES (?,?,?,100,0,0,0,0,0,'[0,0,0,0,0,0,0,0,0,0,0,0]')`, dayStep, busy.ID, at-at%dayStep); err != nil {
		t.Fatal(err)
	}
	if l := b.m.dueNow(t.Context()); !slices.Equal(l, []string{busy.ID, quiet.ID, young.ID}) {
		t.Fatal(l, busy.ID, quiet.ID, young.ID)
	}
	b.m.hurry()
	b.until("all renewed", func() bool { return len(b.m.dueNow(t.Context())) == 0 })
}

func TestDOM03_Advice(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	now := b.w.clock()
	from, to := now.Add(48*time.Hour), now.Add(72*time.Hour)
	b.w.do(func() {
		b.w.advice = names.Advice{Known: true, Start: from.UTC().Format(time.RFC3339), End: to.UTC().Format(time.RFC3339), Again: now.Add(6 * time.Hour).UTC().Format(time.RFC3339)}
	})
	b.w.pass(25 * time.Hour)
	b.m.hurry()
	b.until("taken over", func() bool {
		x := core.ParseTime(b.address(a.ID).Certificate.Next)
		return !x.Before(from) && x.Before(to)
	})
	b.w.pass(48 * time.Hour)
	b.m.hurry()
	b.until("exchanged early", func() bool { return b.address(a.ID).Certificate.ID != a.Certificate.ID })
}

// An authority whose advice has always passed already must not get one order
// after the other.
func TestDOM03_AdviceInThePast(t *testing.T) {
	b := start(t)
	now := b.w.clock()
	b.w.do(func() {
		b.w.advice = names.Advice{Known: true, Start: now.Add(-48 * time.Hour).UTC().Format(time.RFC3339), End: now.Add(-24 * time.Hour).UTC().Format(time.RFC3339)}
	})
	a := b.connected("shop.example")
	b.until("advised", func() bool {
		b.m.hurry()
		q := b.m.certOf(b.m.get(a.ID))
		return q.Advised != ""
	})
	first := b.m.certOf(b.m.get(a.ID))
	if n := core.ParseTime(first.Next).Sub(core.ParseTime(first.Start)); n != 24*time.Hour || first.ID != a.Certificate.ID {
		t.Fatal(n, first.ID)
	}
	if len(b.m.dueNow(t.Context())) != 0 {
		t.Fatal("the next order is due at once")
	}
}

func TestDOM03_T12_Alert(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() {
		b.w.fail["shop.example"] = fault.New(503, names.FaultAway, "The certificate authority does not answer properly.", "x")
	})
	step := func(d time.Duration) (float64, string) {
		b.w.pass(d)
		b.m.hurry()
		b.until("tried", func() bool { return len(b.m.dueNow(t.Context())) == 0 })
		l, _ := b.m.conditions(t.Context())
		if len(l) == 0 {
			return 0, b.address(a.ID).Certificate.State
		}
		return l[0].Value, b.address(a.ID).Certificate.State
	}
	if v, s := step(50 * 24 * time.Hour); v != 0 || s != valid {
		t.Fatal(v, s)
	}
	if v, s := step(11 * 24 * time.Hour); v < 66 || v > 70 || s != failed || b.state(a.ID) != works {
		t.Fatal(v, s)
	}
	if v, s := step(30 * 24 * time.Hour); v != 100 || s != expired || b.state(a.ID) != failing {
		t.Fatal(v, s)
	}
	b.w.do(func() { clear(b.w.fail) })
	if v, s := step(25 * time.Hour); v != 0 || s != valid || b.state(a.ID) != works {
		t.Fatal(v, s)
	}
}

func TestDOM03_T07_Authority(t *testing.T) {
	b := start(t)
	mac := b.Plant("account-binding")
	for _, in := range []M{{"authority": "x"}, {"authority": "own"}, {"authority": "own", "directory": "http://ca.example/d"}, {"authority": "own", "directory": "https://u:p@ca.example/d"}, {"authority": "own", "directory": "https://ca.example/d", "root": "x"}, {"authority": "default", "contact": "x"}, {"authority": "own", "directory": "https://ca.example/d", "keyId": "a"}} {
		if _, ok := in["contact"]; !ok {
			in["contact"] = ""
		}
		b.own.Refused("domains.authority.set", in, "", "INVALID")
	}
	var v AuthorityView
	b.own.Do("domains.authority.set", M{"authority": "own", "directory": "https://ca.example/d", "keyId": "id", "keyMac": mac, "contact": "a@b.example"}, "", &v)
	if v.Authority != "own" || v.KeyID != "id" {
		t.Fatalf("%+v", v)
	}
	// The stored key does not travel to another place.
	b.own.Refused("domains.authority.set", M{"authority": "own", "directory": "https://evil.example/d", "keyId": "id", "contact": ""}, "", "INVALID")
	a := b.connected("shop.example")
	if a.Certificate.Authority != "ca.example" || !a.Certificate.Own {
		t.Fatalf("%+v", a.Certificate)
	}
	b.w.do(func() {
		if len(b.w.orders) != 1 || b.w.orders[0].Rehearse { // only the default one has a test authority
			t.Errorf("%+v", b.w.orders)
		}
	})
	b.own.Do("domains.authority.set", M{"authority": "default", "contact": ""}, "", &v)
	b.NoLeaks()
}

// The key of the account may change with each question about it, and an order
// with another key would be refused.
func TestDOM03_AccountKeyIsAlwaysTheLast(t *testing.T) {
	b := start(t)
	b.w.do(func() { b.w.bound = true })
	mac := b.Plant("binding")
	n := 0
	look := func(directory string, in M) {
		t.Helper()
		b.own.Do("domains.authority.set", in, "", nil)
		old := b.w.key[directory]
		if n++; in["contact"] == "" { // the account is asked for with the next order
			b.connected(fmt.Sprintf("s%d.example", n))
			if b.w.key[directory] == old && in["authority"] == "default" {
				t.Fatal("the bed does not test what it should")
			}
		} else {
			b.connected(fmt.Sprintf("s%d.example", n))
		}
		b.PlantValue("account key", b.w.key[directory])
	}
	own := "https://ca.example/d"
	look(own, M{"authority": "own", "directory": own, "keyId": "id", "keyMac": mac, "contact": "a@b.example"})
	look(own, M{"authority": "own", "directory": own, "keyId": "id", "contact": ""})
	b.w.do(func() { b.w.bound = false })
	look(b.m.standard, M{"authority": "default", "contact": "a@b.example"})
	look(b.m.standard, M{"authority": "default", "contact": ""})
	b.NoLeaks()
}

// A new address does not wait until the authority has given advice for all others.
func TestDOM03_AdviceKeepsNobodyWaiting(t *testing.T) {
	b := start(t)
	for i := range 4 {
		b.connected(string(rune('a'+i)) + "x.example")
	}
	b.w.do(func() { b.w.slowGet = 700 * time.Millisecond })
	b.w.pass(25 * time.Hour)
	b.m.hurry()
	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	b.connected("new.example")
	if d := time.Since(began); d > 1800*time.Millisecond {
		t.Fatal("waited for", d)
	}
}
