package dom

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/prj"
)

func route(id, path string, port int) M {
	return M{"id": id, "path": path, "strip": false, "target": M{"kind": "port", "port": port}}
}

func (b *bed) setRoutes(a Address, l ...M) routesOut {
	b.T.Helper()
	var out routesOut
	b.own.Do("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": l}, a.Name, &out)
	return out
}

func (b *bed) version() int64 { b.w.mu.Lock(); defer b.w.mu.Unlock(); return b.w.state.Version }

func TestDOM02_T01_T10_RoutesLongestFirst(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() { b.w.listen[4000] = true })
	out := b.setRoutes(a, route(a.Routes[0].ID, "/", 3000), route("new", "/api", 4000))
	if len(out.Address.Routes) != 2 || out.Address.Routes[1].ID == "new" || out.Address.Routes[1].Seen.State != answers {
		t.Fatalf("%+v", out)
	}
	var l looked
	b.own.Do("domains.routes.look", M{"id": a.ID, "routes": out.Address.Routes, "url": "https://shop.example/api/x?y=1"}, "", &l)
	if l.Order[0] != out.Address.Routes[1].ID || len(l.Problems) != 0 || l.Answer.Rule != "/api" || l.Answer.Target != "Port 4000" || l.Answer.Passed.URL != "http://127.0.0.1:4000/api/x?y=1" || l.Answer.Passed.Fields["X-Forwarded-Proto"] != "https" {
		t.Fatalf("%+v %+v", l, l.Answer)
	}
	var v versionsOut
	b.own.Do("domains.versions", M{"id": a.ID}, "", &v)
	if v.Versions[0].What != "added /api → Port 4000" || v.Versions[0].By != "Owner" {
		t.Fatalf("%+v", v)
	}
	b.own.Refused("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{}}, "", "CONFIRM")
}

func TestDOM02_T02_NothingAnswers(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() {
		b.w.projects = []dbs.Project{{ID: "p1", Name: "billing", Dir: "/home/x/billing"}}
		b.w.entries["p1"] = []prj.Entry{{Port: 4000, Part: "web", Name: "web"}}
	})
	in := M{"id": a.ID, "name": a.Name, "routes": []M{route(a.Routes[0].ID, "/", 4000)}}
	f := b.own.Refused("domains.routes.set", in, a.Name, "DOM-02-E1")
	if f.Message != "Nothing answers on port 4000." || f.Data["project"] != "p1" || !strings.Contains(f.Next, "billing") {
		t.Fatalf("%+v", f)
	}
	in["anyway"] = true
	b.own.Do("domains.routes.set", in, a.Name, nil)
	if b.site(a.ID).Routes[0].Target.Ports[0].Port != 4000 {
		t.Fatal("not set")
	}
}

func TestDOM02_T03_TwoRulesForTheSame(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	l := []M{route("a", "/", 3000), route("b", "/api", 3000), route("c", "/api/", 3000)}
	f := b.own.Refused("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": l}, a.Name, "DOM-02-E2")
	if f.Data["wins"] != "b" || !strings.HasPrefix(f.Message, "These two rules match the same addresses.") {
		t.Fatalf("%+v", f)
	}
	var k looked
	b.own.Do("domains.routes.look", M{"id": a.ID, "routes": l}, "", &k)
	if len(k.Problems) != 1 || !slices.Equal(k.Problems[0].IDs, []string{"b", "c"}) {
		t.Fatalf("%+v", k)
	}
}

func TestDOM02_T06_UnfittingValues(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	was := b.version()
	for _, p := range []string{"", "api", "/a\nb", "/a;b", "/a?x", "/..", "/a//b", "/{x}", "/a\"b", "/$uri", "/.nova-gate/x", "/.well-known/acme-challenge/x"} {
		if _, err := b.own.Try("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{route("a", "/", 3000), route("b", p, 3000)}}, a.Name); err == nil {
			t.Errorf("%q was accepted", p)
		}
	}
	r := route("b", "/x*", 3000)
	r["strip"] = true
	b.own.Refused("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{r}}, a.Name, "INVALID")
	if b.version() != was {
		t.Fatal("something was changed")
	}
}

// Many wishes at once are few exchanges, each within a second.
func TestDOM02_T08_FastAndCombined(t *testing.T) {
	b := start(t)
	var l []Address
	for i := range 12 {
		l = append(l, b.connected(fmt.Sprintf("s%d.example", i)))
	}
	b.w.do(func() { b.w.listen[4000], b.w.tried = true, 0 })
	var wg sync.WaitGroup
	for _, a := range l {
		wg.Go(func() {
			var out routesOut
			b.own.Do("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{route(a.Routes[0].ID, "/", 4000)}}, a.Name, &out)
			if out.TookMs > 1000 {
				t.Errorf("%d ms", out.TookMs)
			}
		})
	}
	wg.Wait()
	for _, a := range l {
		if b.site(a.ID).Routes[0].Target.Ports[0].Port != 4000 {
			t.Error(a.Name)
		}
	}
	b.w.do(func() {
		t.Log(b.w.tried, "exchanges for 12 wishes")
		if b.w.tried > 6 {
			t.Error("not combined")
		}
	})
}

// One bad wish in a batch does not take the others with it.
func TestDOM02_BadNeighbour(t *testing.T) {
	b := start(t)
	good, bad := b.connected("good.example"), b.connected("bad.example")
	b.w.do(func() { b.w.listen[4000], b.w.listen[5000], b.w.breaks[5000] = true, true, true })
	c := b.System(t.Context(), "domains.routes.set", "DOM-02")
	set := func(a Address, n int) *wish {
		return &wish{fn: func(d *draft) error {
			x, err := d.edit(a.ID)
			if err == nil {
				x.Routes[0].Target.Port = n
			}
			return err
		}}
	}
	x, y := set(bad, 5000), set(good, 4000)
	b.m.qmu.Lock()
	b.m.queue = append(b.m.queue, x, y)
	b.m.qmu.Unlock()
	if err := b.m.exchange(c, func(*draft) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if y.err != nil || fault.From(x.err).Code != "DOM-UNHEALTHY" {
		t.Fatal(x.err, y.err)
	}
	if b.site(good.ID).Routes[0].Target.Ports[0].Port != 4000 || b.site(bad.ID).Routes[0].Target.Ports[0].Port != 3000 {
		t.Fatal("wrong state")
	}
}

func TestDOM02_T09_AnyVersionBack(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	w.do(func() { w.listen[4000] = true })
	b.setRoutes(a, route(a.Routes[0].ID, "/", 4000))
	b.own.Do("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{{"from": "/old", "to": "/new", "permanent": false}}, "remove": []string{}}, a.Name, nil)
	for range 2 {
		var v versionsOut
		b.own.Do("domains.versions", M{"id": a.ID}, "", &v)
		first := v.Versions[len(v.Versions)-1]
		if first.What != "Connected" {
			t.Fatalf("%+v", v)
		}
		b.own.Do("domains.versions.back", M{"id": a.ID, "name": a.Name, "version": first.Version}, a.Name, nil)
		if s := b.site(a.ID); s.Routes[0].Target.Ports[0].Port != 3000 || len(s.Redirects) != 0 {
			t.Fatalf("%+v", s)
		}
		b.own.Do("domains.versions.back", M{"id": a.ID, "name": a.Name, "version": v.Versions[0].Version}, a.Name, nil)
		if s := b.site(a.ID); s.Routes[0].Target.Ports[0].Port != 4000 || len(s.Redirects) != 1 {
			t.Fatalf("%+v", s)
		}
		_ = b.Close()
		b = startIn(t, dir, w)
	}
	b.own.Refused("domains.versions.back", M{"id": a.ID, "name": a.Name, "version": 999}, a.Name, "NOT-FOUND")
}

// DOM-R1: whatever goes wrong in an exchange, visitors and records keep the
// former state, or both have the new one after a moment.
func TestDOM_R1_CrashPoints(t *testing.T) {
	refuse := fault.New(409, "DOM-UNHEALTHY", "no", "")
	for name, x := range map[string]struct {
		set  func(*world)
		code string
	}{
		"the helper refuses":             {func(w *world) { w.refuse = refuse }, "DOM-UNHEALTHY"},
		"the live mark stays old":        {func(w *world) { w.deaf = true }, "DOM-UNHEALTHY"},
		"the new target breaks":          {func(w *world) { w.breaks[4000] = true }, "DOM-UNHEALTHY"},
		"no eyes":                        {func(w *world) { w.blind = true }, "PART-UNAVAILABLE"},
		"the helper dies before the yes": {func(w *world) { w.die = "before" }, ""},
		"the helper dies after the yes":  {func(w *world) { w.die = "after" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := start(t)
			a := b.connected("shop.example")
			b.w.do(func() { b.w.listen[4000] = true; x.set(b.w) })
			_, err := b.own.Try("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{route(a.Routes[0].ID, "/", 4000)}}, a.Name)
			if err == nil || x.code != "" && fault.From(err).Code != x.code {
				t.Fatal(err)
			}
			if b.address(a.ID).Routes[0].Target.Port != 3000 {
				t.Fatal("the records tell of what was refused")
			}
			b.w.do(func() { b.w.refuse, b.w.deaf, b.w.blind, b.w.die = nil, false, false, "" })
			b.until("both sides are equal", func() bool {
				b.m.mu.RLock()
				v := b.m.version
				b.m.mu.RUnlock()
				return b.site(a.ID).Routes[0].Target.Ports[0].Port == 3000 && b.version() == v
			})
		})
	}
}

func TestDOM_R1_RestartComparesBothSides(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	_ = b.Close()
	// The yes arrived, but Core ended before it stored its records.
	w.do(func() { w.state.Version += 3; w.state.Sites = nil })
	b = startIn(t, dir, w)
	b.until("corrected", func() bool { return b.site(a.ID) != nil })
}

func TestDOM02_T11_ContainersMove(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() {
		b.w.listen[5001], b.w.listen[5002], b.w.listen[9000] = true, true, true
		b.w.doors = []ctr.Door{{Engine: "docker", ID: "1", Name: "web", Running: true, Ports: []api.Port{{Address: "0.0.0.0", Port: 5001, Inside: 80, Protocol: "tcp"}}}}
	})
	var ts Targets
	b.own.Do("domains.targets", M{}, "", &ts)
	if len(ts.Containers) != 1 || !slices.Equal(ts.Containers[0].Ports, []int{80}) {
		t.Fatalf("%+v", ts)
	}
	out := b.setRoutes(a, M{"id": a.Routes[0].ID, "path": "/", "strip": false, "target": M{"kind": "container", "container": "web", "port": 80}})
	if d := out.Address.Routes[0].Seen.SideDoor; d == nil || d.Port != 5001 || d.Why != "container" {
		t.Fatalf("%+v", out.Address.Routes[0].Seen)
	}
	b.w.do(func() { b.w.doors[0].Ports[0].Port = 5002 })
	b.Emit("container.recreated", core.Object{Kind: "container", ID: "1"}, nil)
	b.until("follows", func() bool { return b.site(a.ID).Routes[0].Target.Ports[0].Port == 5002 })
	b.w.do(func() { b.w.doors[0].Ports, b.w.inner["web"] = nil, "172.17.0.2"; b.w.listen[80] = true })
	b.Emit("container.recreated", core.Object{Kind: "container", ID: "1"}, nil)
	b.until("inner address", func() bool { return b.site(a.ID).Routes[0].Target.Ports[0].Address == "172.17.0.2" })
	b.w.do(func() { b.w.doors = nil })
	b.Emit("container.removed", core.Object{Kind: "container", ID: "1"}, nil)
	b.until("nobody else gets the visitors", func() bool { return b.site(a.ID).Routes[0].Target.Ports[0].Port == nowhere.Port })
	if s := b.address(a.ID).Routes[0].Seen.State; s != silent {
		t.Fatal(s)
	}
}

func TestDOM02_T12_T13_ProjectsAndReleases(t *testing.T) {
	b := start(t)
	b.w.leads("shop.example", ownV4)
	b.w.do(func() {
		b.w.projects = []dbs.Project{{ID: "p1", Name: "shop", Dir: "/home/x/shop"}, {ID: "p2", Name: "secret", Dir: "/home/x/s"}}
		b.w.entries["p1"] = []prj.Entry{{Port: 3000, Live: 3000, Part: "web", Name: "web", Running: true}}
		b.w.listen[4100], b.w.listen[4200], b.w.breaks[4200] = true, true, true
	})
	var out addressOut
	b.own.Do("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "app", "project": "p1", "service": "web"}}, "", &out)
	id := out.Address.ID
	b.until("works", func() bool { return b.state(id) == works })
	if out.Address.Project != "p1" || out.Address.Target != "shop" {
		t.Fatalf("%+v", out.Address)
	}
	if l := (namesOf{b.m}).NamesOf("p1", "web"); !slices.Equal(l, []string{"shop.example"}) {
		t.Fatal(l)
	}
	at := func() int { return b.site(id).Routes[0].Target.Ports[0].Port }
	c := b.System(t.Context(), "deployments.switch", "DOM-02")
	if err := b.m.Retarget(c, "p1", "web", 4100); err != nil || at() != 4100 {
		t.Fatal(err, at())
	}
	// A release that does not answer never gets a visitor.
	if err := b.m.Retarget(c, "p1", "web", 4200); fault.From(err).Code != "DOM-UNHEALTHY" || at() != 4100 {
		t.Fatal(err, at())
	}
	if err := b.m.Retarget(c, "p1", "web", 0); err != nil || at() != 3000 {
		t.Fatal(err, at())
	}
	if err := b.m.Notice(c, "p1", Resting, ""); err != nil || b.site(id).Notice == nil {
		t.Fatal(err)
	}
	if err := b.m.Notice(c, "p1", none, ""); err != nil || b.site(id).Notice != nil {
		t.Fatal(err)
	}
	// Whoever may not see the project does not see the address.
	b.w.do(func() { b.w.hidden["Viewer/p1"] = true })
	b.As("Viewer").Refused("domains.get", M{"id": id}, "", "NOT-FOUND")
	var o Overview
	b.As("Viewer").Do("domains.overview", M{}, "", &o)
	if len(o.Addresses) != 0 || len(o.Projects) != 1 {
		t.Fatalf("%+v", o)
	}
	b.w.do(func() { b.w.projects = b.w.projects[1:]; delete(b.w.entries, "p1") })
	b.Emit("project.deleted", core.Object{Kind: "project", ID: "p1"}, nil)
	b.until("released", func() bool { return b.state(id) == off && b.site(id) == nil })
}

func TestDOM02_Maintenance(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.own.Do("domains.notice.set", M{"id": a.ID, "name": a.Name, "notice": "maintenance", "text": "Back at 8"}, a.Name, nil)
	if n := b.site(a.ID).Notice; n == nil || n.Text != "Back at 8" {
		t.Fatalf("%+v", n)
	}
	b.own.Refused("domains.notice.set", M{"id": a.ID, "name": a.Name, "notice": "resting"}, a.Name, "INVALID")
}

func TestDOM02_NoWebServer(t *testing.T) {
	w := newWorld(t)
	w.server = nil
	b := startIn(t, dirWithKey(t), w)
	b.own.Refused("domains.connect", M{"name": "a.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", "DOM-NO-ENTRANCE")
	var o Overview
	b.own.Do("domains.overview", M{}, "", &o)
	if o.Entrance.Kind != "" || o.Entrance.Role != "watch" {
		t.Fatalf("%+v", o.Entrance)
	}
}
