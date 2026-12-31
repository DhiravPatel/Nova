package dom

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/preview/gate"
)

func (b *bed) traffic(id, period string) (out Traffic) {
	b.T.Helper()
	b.own.Do("domains.traffic", M{"id": id, "period": period}, "", &out)
	return out
}

func TestDOM12_T01_T04_Numbers(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	at := b.w.clock().Unix()
	at -= at % 60
	secret := "tok9f8A7b6C5d4E3f2G1h0Zz91"
	x := gate.Batch{Minutes: []gate.Minute{{Site: a.ID, At: at, People: 90, Robots: 10, Visitors: 7, Status: [5]int64{0, 80, 0, 15, 5}, Bytes: 1000, Times: [12]int64{0, 0, 0, 90, 0, 0, 10}},
		{Site: "unknown", At: at, People: 5}, {Site: a.ID, At: at + 86400, People: 5}, {Site: a.ID, At: at, People: -5}},
		Pages:   []gate.Page{{Site: a.ID, Path: "/a", Count: 50, TotalMs: 500, MaxMs: 40}, {Site: a.ID, Path: "/slow", Count: 2, TotalMs: 3000, MaxMs: 2000}, {Site: a.ID, Path: "/gone", Count: 15, Missing: 15}, {Site: a.ID, Path: "/reset/" + secret + "?t=1", Count: 1}},
		Origins: []gate.Origin{{Site: a.ID, Host: "search.example", Count: 4}}}
	for range 2 { // a minute may come in several parts
		if err := b.m.add(t.Context(), &x); err != nil {
			t.Fatal(err)
		}
	}
	for p, step := range map[string]int64{"hour": 60, "day": 900, "week": 7200, "month": 28800, "quarter": 86400} {
		out := b.traffic(a.ID, p)
		s := out.Total
		if s.Requests != 200 || s.People != 180 || s.Failed != 10 || s.Visitors != 7 || s.P50 < 25 || s.P50 > 50 || s.P95 < 250 || s.P95 > 500 || out.Step != step*1000 {
			t.Errorf("%s: %+v", p, s)
		}
		if out.Pages[0].Path != "/a" || out.Slow[0].Path != "/slow" || out.Missing[0].Path != "/gone" || out.Origins[0].Count != 8 {
			t.Errorf("%s: %+v", p, out)
		}
		for _, q := range out.Pages {
			if strings.Contains(q.Path, secret) {
				t.Error(q.Path)
			}
		}
	}
	b.own.Refused("domains.traffic", M{"id": a.ID, "period": "year"}, "", "INVALID")
	b.own.Do("domains.record.set", M{"id": a.ID, "on": false}, "", nil)
	b.own.Refused("domains.traffic", M{"id": a.ID, "period": "day"}, "", "DOM-12-E1")
	if b.site(a.ID).Record {
		t.Fatal("still recorded")
	}
	b.PlantValue("token", secret)
	b.NoLeaks()
}

func TestDOM12_T04_Cover(t *testing.T) {
	for in, hide := range map[string]bool{
		"/reset/9f8A7b6C5d4E3f2G1h0Zz91": true, "/u/me@x.example": true, "/v/eyJhbGciOi1.eyJzdWIiOi12.SflKxwRJ1sMeKK": true, "/a/550e8400-e29b-41d4-a716-446655440000": true,
		"/blog/how-to-configure-a-web-server": false, "/assets/index-B7x9Kq2f.js": false, "/2027/01/05": false, "/": false,
	} {
		if got := cover(in); strings.Contains(got, hidden) != hide {
			t.Errorf("%s: %s", in, got)
		}
	}
	if s := cover("/a?token=abc"); s != "/a" {
		t.Error(s)
	}
}

func TestDOM12_BoundedAndKept(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	for i := range 3 {
		var x gate.Batch
		for j := range 500 {
			x.Pages = append(x.Pages, gate.Page{Site: a.ID, Path: fmt.Sprintf("/flood/%d", i*500+j), Count: 1})
		}
		if err := b.m.add(t.Context(), &x); err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string, step int) (n int) {
		if err := b.Volatile.Read().QueryRow(`SELECT count(*) FROM `+table+` WHERE step=?`, step).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if h, d := count("dom_page", hourStep), count("dom_page", dayStep); h != hourPages+1 || d != dayPages+1 {
		t.Fatal(h, d)
	}
	if err := b.m.add(t.Context(), &gate.Batch{Pages: make([]gate.Page, batchMax+1)}); err == nil {
		t.Fatal("too large")
	}
	at := b.w.clock().Unix()
	_ = b.m.add(t.Context(), &gate.Batch{Minutes: []gate.Minute{{Site: a.ID, At: at - at%60, People: 1}}})
	for _, x := range []struct {
		pass       time.Duration
		m, h, d, p int
	}{{49 * time.Hour, 0, 1, 1, 0}, {30 * 24 * time.Hour, 0, 0, 1, 0}, {90 * 24 * time.Hour, 0, 0, 0, 0}} {
		b.w.pass(x.pass)
		b.m.tidyTraffic(t.Context())
		if m, h, d, p := count("dom_traffic", minuteStep), count("dom_traffic", hourStep), count("dom_traffic", dayStep), count("dom_page", hourStep); m != x.m || h != x.h || d != x.d || p != x.p {
			t.Fatal(x, m, h, d, p)
		}
	}
}

func TestDOM12_T03_T09_ShieldAndReleases(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", ownV4)
	b.w.do(func() {
		b.w.projects = []dbs.Project{{ID: "p1", Name: "shop", Dir: "/home/x/shop"}}
		b.w.entries["p1"] = []prj.Entry{{Port: 3000, Live: 3000, Part: "web", Name: "web"}}
	})
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "app", "project": "p1", "service": "web"}}, "", &out)
	id := out.Address.ID
	b.until("works", func() bool { return b.state(id) == works })
	b.Emit("deployment.switched", core.Object{Kind: "release", ID: "7", Name: "r7", Project: "p1"}, nil)
	b.until("marked", func() bool {
		b.w.do(func() { b.w.now = time.Now().UTC() })
		l := b.traffic(id, "hour").Releases
		return len(l) == 1 && l[0].Name == "r7"
	})
	if err := b.m.remember(b.System(t.Context(), "domains.settle", "DOM-01"), func(d *draft) error {
		r, err := d.edit(id)
		if err == nil {
			r.Shield = "Cloudflare"
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if b.traffic(id, "hour").Shield != "Cloudflare" {
		t.Fatal("not said")
	}
}

// BenchmarkBatch is DOM-12-T07 for Core: 100 requests per second are one batch
// every ten seconds with 1,000 requests.
func BenchmarkBatch(b *testing.B) {
	k := start(b)
	a := k.connected("shop.example")
	at := k.w.clock().Unix()
	at -= at % 60
	x := gate.Batch{Minutes: []gate.Minute{{Site: a.ID, At: at, People: 1000, Status: [5]int64{0, 1000}, Times: [12]int64{1000}}}}
	for i := range 200 {
		x.Pages = append(x.Pages, gate.Page{Site: a.ID, Path: fmt.Sprintf("/p/%d", i), Count: 5, TotalMs: 50, MaxMs: 20})
	}
	for i := range 20 {
		x.Origins = append(x.Origins, gate.Origin{Site: a.ID, Host: fmt.Sprintf("h%d.example", i), Count: 5})
	}
	for b.Loop() {
		if err := k.m.add(b.Context(), &x); err != nil {
			b.Fatal(err)
		}
	}
}
