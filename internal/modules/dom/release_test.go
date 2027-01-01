package dom

import (
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/preview/gate"
)

const built = "/home/x/.local/share/nova/releases/shopshop/release1"

func ways(l ...int) (s Served) {
	for i := 0; i < len(l); i += 2 {
		s.Ways = append(s.Ways, ServedWay{l[i], l[i+1]})
	}
	return s
}

// withDEP is a world with the application "shop" in two environments of which
// the first is live on port 3000.
func withDEP(t testing.TB) *world {
	w := newWorld(t)
	w.listen[4000], w.listen[4001] = true, true
	w.projects = []dbs.Project{{ID: "p1", Name: "shop project", Dir: "/home/x/shop"}}
	w.envs = map[string][]Environment{"p1": {{App: "a1", Env: "production", Name: "shop", Label: "Production", Style: "node", Live: true}, {App: "a1", Env: "test", Name: "shop", Label: "Test", Style: "node"}}}
	w.live = map[envKey]Served{{"a1", "production"}: ways(3000, 1), {"a1", "test"}: {}}
	return w
}

// lead does what DEP does: its own answer changes first.
func (b *bed) lead(env string, s Served) error {
	k := envKey{"a1", env}
	was, _ := b.w.ServedBy(k.app, k.env)
	b.w.do(func() { b.w.live[k] = s })
	err := b.m.Lead(b.m.k.System(b.T.Context(), "apps.deploy", "DEP-07"), k.app, k.env, s)
	if err != nil {
		b.w.do(func() { b.w.live[k] = was })
	}
	return err
}

func (b *bed) leads(env string, s Served) {
	b.T.Helper()
	if err := b.lead(env, s); err != nil {
		b.T.Fatalf("%+v: %v", s, err)
	}
}

func toEnv(env string) M { return M{"kind": "release", "app": "a1", "env": env} }

func (b *bed) released(name, env string) Address {
	b.T.Helper()
	b.w.leads(name, ownV4)
	var out addressOut
	if err := b.browser("Owner", "domains.connect", M{"name": name, "www": "none", "target": toEnv(env)}, "", &out); err != nil {
		b.T.Fatal(err)
	}
	b.until(name+" works", func() bool { return b.state(out.Address.ID) == works })
	return b.address(out.Address.ID)
}

func (b *bed) count() (tried, kept int) {
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	return b.w.tried, b.w.states
}

func TestDEP07_T01_AddressesLeadToReleases(t *testing.T) {
	dir, w := dirWithKey(t), withDEP(t)
	b := startIn(t, dir, w)
	var choice Targets
	b.own.Do("domains.targets", M{}, "", &choice)
	if len(choice.Releases) != 2 || choice.Releases[0].App != "a1" || choice.Releases[0].Env != "production" || choice.Releases[0].Project != "p1" || !choice.Releases[0].Live {
		t.Fatalf("%+v", choice.Releases)
	}
	a := b.released("shop.example", "production")
	see := a.Routes[0].Seen
	if a.Project != "p1" || see.Label != "shop: Production" || see.State != answers || see.Notice != "" || a.Target != "shop: Production" || !b.site(a.ID).Hooks {
		t.Fatalf("%+v", a)
	}
	if l := b.m.AddressesOf("a1", "production"); len(l) != 1 || l[0].Name != "shop.example" || len(b.m.AddressesOf("a1", "")) != 1 || len(b.m.AddressesOf("a1", "test")) != 0 {
		t.Fatalf("%+v", l)
	}

	// One exchange, and afterwards visitors are at the new one.
	tried, kept := b.count()
	b.leads("production", ways(4000, 1))
	if x, y := b.count(); x != tried+1 || y != kept+1 || !slices.Equal(b.backends(a.ID), []string{"4000*1"}) {
		t.Fatal(x-tried, y-kept, b.backends(a.ID))
	}

	// A trial spreads visitors, and each stays on one side.
	b.leads("production", ways(4000, 90, 4001, 10))
	if !slices.Equal(b.backends(a.ID), []string{"4000*90", "4001*10"}) || !b.site(a.ID).Routes[0].Target.Sticky {
		t.Fatal(b.backends(a.ID))
	}

	// One that fails through the web server is not kept.
	b.w.do(func() { b.w.breaks[4001] = true })
	if err := b.lead("production", ways(4001, 1)); fault.From(err).Code != "DOM-UNHEALTHY" || !slices.Equal(b.backends(a.ID), []string{"4000*90", "4001*10"}) {
		t.Fatal(err, b.backends(a.ID))
	}
	// Another change meanwhile does not bring it back.
	b.connected("other.example")
	if !slices.Equal(b.backends(a.ID), []string{"4000*90", "4001*10"}) {
		t.Fatal(b.backends(a.ID))
	}
	b.w.do(func() { b.w.breaks = map[int]bool{} })
	if err := b.lead("production", ways(4444, 1)); err == nil {
		t.Fatal("a port on which nobody listens")
	}

	// DEP changes its answer first. Until Lead, others leave visitors where they are.
	b.w.do(func() { b.w.live[envKey{"a1", "production"}] = ways(4001, 1) })
	b.connected("third.example")
	if !slices.Equal(b.backends(a.ID), []string{"4000*90", "4001*10"}) {
		t.Fatal("another exchange has switched", b.backends(a.ID))
	}
	b.leads("production", ways(4001, 1))

	// After a restart DEP alone knows it, even if it has changed meanwhile.
	_ = b.Close()
	w.do(func() { w.live[envKey{"a1", "production"}] = ways(4000, 1) })
	b = startIn(t, dir, w)
	b.until("what DEP says", func() bool { return slices.Equal(b.backends(a.ID), []string{"4000*1"}) })
}

func TestDEP07_LeadWithoutAnAddress(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	b.leads("production", ways(4000, 1))
	if n, _ := b.count(); n != 0 {
		t.Fatal("the web server was touched")
	}
	a := b.released("shop.example", "production")
	if !slices.Equal(b.backends(a.ID), []string{"4000*1"}) {
		t.Fatal(b.backends(a.ID))
	}
	b.leads("production", ways(4001, 1))
	b.own.Do("domains.disconnect", M{"id": a.ID}, a.Name, nil)
	// DEP does not call for an environment without an address.
	b.w.do(func() { b.w.live[envKey{"a1", "production"}] = ways(3000, 1) })
	b.own.Do("domains.disconnect.back", M{"id": a.ID}, "", nil)
	if !slices.Equal(b.backends(a.ID), []string{"3000*1"}) {
		t.Fatal("a former release is back", b.backends(a.ID))
	}
}

// DEP switches while the first address is being connected: it finds none, and
// calls nobody.
func TestDEP07_SwitchWhileConnecting(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.connected("shop.example")
	b.w.do(func() { b.w.during = func() { b.w.live[envKey{"a1", "production"}] = ways(4000, 1) } })
	b.own.Do("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{{"id": a.Routes[0].ID, "path": "/", "target": toEnv("production")}}}, a.Name, nil)
	if !slices.Equal(b.backends(a.ID), []string{"4000*1"}) {
		t.Fatal(b.backends(a.ID))
	}
}

func TestDEP07_WhoMayChooseWhat(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.connected("shop.example")
	set := func(target M, more ...M) error {
		_, err := b.own.Try("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{{"id": a.Routes[0].ID, "path": "/", "strip": false, "target": target, "weight": 1, "more": more}}}, a.Name)
		return err
	}
	for what, x := range map[string]M{"unknown": {"kind": "release", "app": "a1", "env": "none"}, "closed": {"kind": "closed"}, "last": {"kind": "last", "title": "x"}} {
		if set(x) == nil {
			t.Error(what)
		}
	}
	if set(toEnv("production"), M{"target": M{"kind": "port", "port": 4000}, "weight": 1}) == nil {
		t.Error("a release beside a port")
	}
	if err := set(toEnv("production")); err != nil {
		t.Fatal(err)
	}
	b.w.do(func() { b.w.hidden["Viewer/p1"], b.w.hidden["Administrator/p1"] = true, true })
	who := b.As("Viewer")
	// Somebody who may not see the project gets it without a name, and gives it back like that.
	admin := b.As("Administrator")
	var d details
	admin.Do("domains.get", M{"id": a.ID}, "", &d)
	if q := d.Address.Routes[0]; q.Target.App != "" || q.Target.Env != "" || q.Seen.Label != "another project" {
		t.Fatalf("%+v", q)
	}
	admin.Do("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{{"id": a.Routes[0].ID, "path": "/", "target": M{"kind": "release"}}, route("", "/x", 4000)}}, a.Name, nil)
	if q := b.m.get(a.ID).Routes[0]; q.Target.App != "a1" {
		t.Fatalf("%+v", q)
	}
	if _, err := admin.Try("domains.connect", M{"name": "more.example", "www": "none", "target": toEnv("test")}, ""); err == nil {
		t.Fatal("led to a project that this person may not see")
	}
	var l Targets
	who.Do("domains.targets", M{}, "", &l)
	if len(l.Releases) != 0 {
		t.Fatalf("%+v", l.Releases)
	}
}

func TestDEP07_WithoutDEP(t *testing.T) {
	dir, w := dirWithKey(t), withDEP(t)
	b := startIn(t, dir, w)
	a := b.released("shop.example", "production")
	_ = b.Close()
	w.do(func() { w.envs = nil })
	b = startIn(t, dir, w)
	b.until("a notice", func() bool { n := b.site(a.ID).Routes[0].Notice; return n != nil && n.Title == "Not available" })
	if x := b.address(a.ID); x.Routes[0].Seen.Notice != noticeGone {
		t.Fatalf("%+v", x.Routes[0])
	}
	var l Targets
	b.own.Do("domains.targets", M{}, "", &l)
	if l.Releases == nil || len(l.Releases) != 0 {
		t.Fatalf("%+v", l.Releases)
	}
}

func TestDEP07_NothingYetAndNoLonger(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.released("test.example", "test")
	if n := b.site(a.ID).Routes[0].Notice; n == nil || n.Title != "Nothing here yet" || a.Routes[0].Seen.Notice != noticeEmpty {
		t.Fatalf("%+v %+v", n, a.Routes[0].Seen)
	}
	b.leads("test", ways(4000, 1))
	b.leads("test", Served{}) // an environment is removed
	b.w.do(func() { delete(b.w.live, envKey{"a1", "test"}); b.w.envs["p1"] = b.w.envs["p1"][:1] })
	b.connected("other.example")
	if n := b.site(a.ID).Routes[0].Notice; n == nil || n.Title != "Not available" {
		t.Fatalf("%+v", n)
	}
	if s := b.address(a.ID).Routes[0].Seen; s.Notice != noticeGone || s.State != silent {
		t.Fatalf("%+v", s)
	}
}

func TestDEP18_StaticRelease(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.released("shop.example", "production")
	b.leads("production", Served{Folder: built, Single: true, Assets: []string{"/assets/", "a*b"}})
	q := b.site(a.ID).Routes[0].Target
	if q.Kind != entrance.Folder || q.Folder != built || !q.Release || !q.Whole || !slices.Equal(q.Assets, []string{"assets"}) {
		t.Fatalf("%+v", q)
	}
	for _, f := range []string{"/home/x/shop", "/home/x/.local/share/nova/releases/shopshop", built + "/dist", "/etc", built + "/../../../../.ssh"} {
		if err := b.lead("production", Served{Folder: f}); err == nil {
			t.Error(f)
		}
	}
	if b.site(a.ID).Routes[0].Target.Folder != built {
		t.Fatal("changed")
	}
}

// Step 6 of DEP-23, and an environment whose visitors are sent elsewhere.
func TestDEP23_SentAwayAndClosed(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.released("shop.example", "production")
	b.leads("production", Served{To: "https://new.example/hello"})
	if q := b.site(a.ID).Routes[0].Target; q.Kind != entrance.Leads || q.To != "https://new.example/hello" || q.Permanent {
		t.Fatalf("%+v", q)
	}
	notice := &ServedNotice{Title: "x"}
	for what, s := range map[string]Served{
		"access data": {To: "https://me:word@new.example/"}, "no address": {To: "/hello"}, "script": {To: "javascript:alert(1)"}, "line": {To: "https://new.example/\r\nX: y"},
		"place": {To: "https://new.example/{path}"}, "itself": {To: "https://shop.example/a"},
		"two": {To: "https://new.example/", Closed: true}, "closed port": {Closed: true, Ways: ways(4000, 1).Ways}, "folder": {To: "https://new.example/", Folder: built}, "notice": {Closed: true, Notice: notice},
	} {
		if err := b.lead("production", s); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	b.leads("production", Served{Closed: true})
	if q := b.site(a.ID).Routes[0]; q.Target.Kind != entrance.Gone || q.Notice != nil || b.address(a.ID).Routes[0].Seen.Notice != noticeShut {
		t.Fatalf("%+v", q)
	}
	b.leads("production", ways(4000, 1))
}

func TestDEP20_T01_T03_Maintenance(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.released("shop.example", "production")
	secret := b.released("inner.example", "production")
	if err := b.protect(secret, M{"kind": "password", "password": "a long word 7"}); err != nil {
		t.Fatal(err)
	}
	c := b.m.k.System(t.Context(), "apps.notice", "DEP-20")
	if l := b.m.NoPass(c, "a1", "production"); !slices.Equal(l, []string{"inner.example"}) {
		t.Fatal(l)
	}
	// The application does not run at all.
	b.w.do(func() { b.w.listen[3000] = false })
	end := b.w.clock().Add(20 * time.Minute)
	s := ways(3000, 1)
	s.Notice = &ServedNotice{Title: "Shop <b>\x00", Text: "New shelves.\r\nSoon.", Until: end, People: true}
	b.leads("production", s)
	n := b.site(a.ID).Routes[0].Notice
	if n == nil || n.Title != "Shop <b>" || n.Text != "New shelves. \nSoon." || n.Until != end.UTC().Format(time.RFC3339) || !n.People {
		t.Fatalf("%+v", n)
	}
	if n := b.site(secret.ID).Routes[0].Notice; n == nil || n.People {
		t.Fatalf("a password has no person behind it: %+v", n)
	}
	if x := b.address(a.ID).Routes[0].Seen; x.Notice != noticeWork || !x.Pass {
		t.Fatalf("%+v", x)
	}
	// The gate knows the address during that time, and who may see the project passes.
	site := func() bool {
		return slices.ContainsFunc(b.m.siteList(t.Context()).Sites, func(x gate.Site) bool { return x.ID == a.ID && x.Kind == people && x.Home == home })
	}
	if !site() {
		t.Fatalf("%+v", b.m.siteList(t.Context()))
	}
	e, err := b.comes("Developer", a, "/cart")
	if err != nil || e.To != "/cart" || !b.asks(a, e.Token, false).Pass {
		t.Fatal(e, err)
	}
	b.w.do(func() { b.w.hidden["Viewer/p1"] = true })
	if _, err := b.comes("Viewer", a, "/"); err == nil {
		t.Fatal("a person who may not see the project passes")
	}
	// An end that has passed is not told.
	b.w.pass(time.Hour)
	b.w.do(func() { b.w.listen[3000] = true })
	s.Notice.People = false
	b.leads("production", s)
	if n := b.site(a.ID).Routes[0].Notice; n.Until != "" || n.Retry != 600 || n.People {
		t.Fatalf("%+v", n)
	}
	b.leads("production", ways(3000, 1))
	if site() || b.asks(a, e.Token, false).Pass || b.site(a.ID).Routes[0].Notice != nil {
		t.Fatal("something of the maintenance is left")
	}
	if _, err := b.comes("Developer", a, "/"); err == nil {
		t.Fatal("a pass without maintenance")
	}
	// Apache cannot ask the gate.
	b.w.do(func() { b.w.server.Can = []string{} })
	b.m.forgetEntrance()
	if l := b.m.NoPass(c, "a1", "production"); len(l) != 2 {
		t.Fatal(l)
	}
}

func TestDEP07_T05_NumbersOfEachWay(t *testing.T) {
	b := startIn(t, dirWithKey(t), withDEP(t))
	a := b.released("shop.example", "production")
	b.leads("production", ways(4000, 90, 4001, 10))
	now := b.w.clock()
	at := now.Unix() - now.Unix()%60
	way := func(port int, at, n, failed int64, slot int) gate.Way {
		x := gate.Way{Site: a.ID, Port: port, At: at, Requests: n, Failed: failed}
		x.Times[slot] = n
		return x
	}
	batch := gate.Batch{Ways: []gate.Way{way(4000, at, 90, 1, 1), way(4001, at, 10, 5, 9), way(0, at, 7, 7, 0), way(4001, at-3600, 1000, 1000, 11), way(4001, at, -1, 0, 0), {Site: "unknown", Port: 4001, At: at, Requests: 9}}}
	if err := b.m.add(t.Context(), &batch); err != nil {
		t.Fatal(err)
	}
	get := func(port int) Numbers {
		n, err := b.m.Numbers(t.Context(), "a1", "production", port, time.Unix(at, 0), time.Unix(at+60, 0))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	x, y, all := get(4000), get(4001), get(0)
	if x.Requests != 90 || x.Errors != 1 || y.Requests != 10 || y.Errors != 5 || y.SlowMs <= x.SlowMs {
		t.Fatalf("%+v %+v", x, y)
	}
	if all.Requests != 107 || all.Errors != 6 {
		t.Fatalf("%+v", all)
	}
	b.own.Do("domains.record.set", M{"id": a.ID, "on": false}, "", nil)
	if _, err := b.m.Numbers(t.Context(), "a1", "production", 0, now.Add(-time.Hour), now); fault.From(err).Code != "DOM-12-E1" {
		t.Fatal(err)
	}
}

func TestDEP23_Farewell(t *testing.T) {
	dir, w := dirWithKey(t), withDEP(t)
	b := startIn(t, dir, w)
	c := b.m.k.System(t.Context(), "apps.delete", "DEP-23")
	if l, err := b.m.Farewell(c, "a1", true, Served{}); err != nil || l == nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	only, both := b.released("shop.example", "production"), b.connected("both.example")
	mixed := func(out Address) {
		t.Helper()
		b.own.Do("domains.routes.set", M{"id": out.ID, "name": out.Name, "routes": []M{route(both.Routes[0].ID, "/", 3000), {"path": "/new/", "target": toEnv("test")}}}, out.Name, nil)
	}
	mixed(both)

	l, err := b.m.Farewell(c, "a1", true, Served{})
	if err != nil || !slices.Equal(l, []string{"both.example", "shop.example"}) {
		t.Fatal(l, err)
	}
	if b.state(only.ID) != off || b.site(only.ID) != nil || len(b.site(both.ID).Routes) != 1 {
		t.Fatal("still there")
	}
	b.own.Do("domains.disconnect.back", M{"id": only.ID}, "", nil) // the way back
	if b.site(only.ID) == nil {
		t.Fatal("no way back")
	}
	mixed(both)

	for _, bad := range []Served{ways(3000, 1), {Folder: built}, {To: "https://a:b@x.example"}, {To: "https://shop.example/"}} {
		if _, err := b.m.Farewell(c, "a1", false, bad); err == nil {
			t.Errorf("%+v", bad)
		}
	}
	if l, err = b.m.Farewell(c, "a1", false, Served{Notice: &ServedNotice{Title: "Shop", Text: "This site is no longer available."}}); err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	w.do(func() { w.live, w.envs = map[envKey]Served{}, map[string][]Environment{} })
	_ = b.Close()
	b = startIn(t, dir, w)
	b.until("it stands in the records", func() bool { n := b.site(only.ID).Routes[0].Notice; return n != nil && n.Title == "Shop" })
	x := b.address(only.ID)
	if x.Certificate == nil || x.Routes[0].Seen.Notice != noticeLast || x.Routes[0].Seen.Label != "Shop" {
		t.Fatalf("%+v", x)
	}
	// Another route may be changed beside it, and then it leads elsewhere.
	y := b.address(both.ID)
	keep := M{}
	for _, q := range y.Routes {
		if q.Path != "/" {
			keep = M{"id": q.ID, "path": q.Path, "target": q.Target}
		}
	}
	b.own.Do("domains.routes.set", M{"id": y.ID, "name": y.Name, "routes": []M{route(both.Routes[0].ID, "/", 4000), keep}}, y.Name, nil)
	b.own.Do("domains.routes.set", M{"id": x.ID, "name": x.Name, "routes": []M{route(x.Routes[0].ID, "/", 4000)}}, x.Name, nil)
	if q := b.site(only.ID).Routes[0]; q.Notice != nil || q.Target.Ports[0].Port != 4000 {
		t.Fatalf("%+v", q)
	}
}
