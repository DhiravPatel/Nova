package dom

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/names"
)

func to(port, weight int) M { return M{"target": M{"kind": "port", "port": port}, "weight": weight} }

func (b *bed) backends(id string) (out []string) {
	for _, x := range b.site(id).Routes[0].Target.Ports {
		out = append(out, fmt.Sprintf("%d*%d", x.Port, x.Weight))
	}
	return out
}

// Step 1 of DOM-02: "Several with weights are possible".
func TestDOM02_Weights(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	if a.Routes[0].Weight != 1 || a.Routes[0].More == nil {
		t.Fatalf("%+v", a.Routes[0])
	}
	b.w.do(func() {
		b.w.listen[4000], b.w.listen[4100] = true, true
		b.w.projects = []dbs.Project{{ID: "p1", Name: "shop", Dir: "/home/x/shop"}}
		b.w.entries["p1"] = []prj.Entry{{Port: 4000, Live: 4000, Part: "web", Name: "web", Running: true}}
	})
	r := route(a.Routes[0].ID, "/", 3000)
	r["weight"] = 3
	in := M{"id": a.ID, "name": a.Name, "routes": []M{r}}
	many := []M{}
	for i := range 10 {
		many = append(many, to(5000+i, 1))
	}
	for what, more := range map[string][]M{
		"folder":     {{"target": M{"kind": "folder", "folder": "/srv/a"}, "weight": 1}},
		"redirect":   {{"target": M{"kind": "redirect", "to": "https://x.example/"}, "weight": 1}},
		"twice":      {to(3000, 1)},
		"same place": {to(4000, 1), {"target": M{"kind": "app", "project": "p1", "service": "web"}, "weight": 1}},
		"weight":     {to(4000, 101)},
		"negative":   {to(4000, -1)},
		"too many":   many,
	} {
		r["more"] = more
		if _, err := b.own.Try("domains.routes.set", in, a.Name); fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", what, err)
		}
	}
	r["more"] = []M{{"target": M{"kind": "app", "project": "p1", "service": "web"}}, to(4001, 2)}
	if f := b.own.Refused("domains.routes.set", in, a.Name, "DOM-02-E1"); f.Message != "Nothing answers on port 4001." {
		t.Fatalf("%+v", f)
	}
	in["anyway"] = true
	var out routesOut
	b.own.Do("domains.routes.set", in, a.Name, &out)
	if l := b.backends(a.ID); !slices.Equal(l, []string{"3000*3", "4000*1", "4001*2"}) {
		t.Fatal(l)
	}
	q := out.Address.Routes[0]
	if q.More[0].Seen.State != answers || q.More[1].Seen.State != silent || out.Address.Target != "Port 3000 and 2 more" {
		t.Fatalf("%+v %s", q, out.Address.Target)
	}
	var v versionsOut
	b.own.Do("domains.versions", M{"id": a.ID}, "", &v)
	if w := v.Versions[0].What; !strings.HasSuffix(w, "to / → Port 3000 (weight 3), shop (weight 1), Port 4001 (weight 2)") {
		t.Fatal(w)
	}
	// A release moves only its own one.
	c := b.System(t.Context(), "deployments.switch", "DOM-02")
	if err := b.m.Retarget(c, "p1", "web", 4100); err != nil {
		t.Fatal(err)
	}
	if l := b.backends(a.ID); !slices.Equal(l, []string{"3000*3", "4100*1", "4001*2"}) {
		t.Fatal(l)
	}
	if err := b.m.Retarget(c, "p1", "web", 4999); fault.From(err).Code != "DOM-02-E1" {
		t.Fatal(err)
	}
	if l := (namesOf{b.m}).NamesOf("p1", "web"); len(l) != 1 {
		t.Fatal(l)
	}
	// A person who may not see one of them sends it back empty, and it stays.
	b.w.do(func() { b.w.hidden["Administrator/p1"] = true })
	adm := b.As("Administrator")
	var d details
	adm.Do("domains.get", M{"id": a.ID}, "", &d)
	if w := d.Address.Routes[0].More[0]; w.Target.Project != "" || w.Seen.Label != "another project" {
		t.Fatalf("%+v", w)
	}
	d.Address.Routes[0].More[1].Weight = 5
	adm.Do("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": d.Address.Routes}, a.Name, nil)
	if l := b.backends(a.ID); !slices.Equal(l, []string{"3000*3", "4100*1", "4001*5"}) {
		t.Fatal(l)
	}
	b.own.Do("domains.versions.back", M{"id": a.ID, "name": a.Name, "version": v.Versions[len(v.Versions)-1].Version}, a.Name, nil)
	if l := b.backends(a.ID); !slices.Equal(l, []string{"3000*1"}) {
		t.Fatal(l)
	}
}

func TestDOM02_WeightsWithContainers(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	door := func(id, name string, port int) ctr.Door {
		return ctr.Door{Engine: "docker", ID: id, Name: name, Running: true, Ports: []api.Port{{Address: "0.0.0.0", Port: port, Inside: 80, Protocol: "tcp"}}}
	}
	b.w.do(func() {
		b.w.listen[5001], b.w.listen[5002] = true, true
		b.w.doors = []ctr.Door{door("1", "one", 5001), door("2", "two", 5002)}
	})
	box := func(s string) M { return M{"kind": "container", "container": s, "port": 80} }
	b.setRoutes(a, M{"id": a.Routes[0].ID, "path": "/", "strip": false, "target": box("one"), "weight": 1, "more": []M{{"target": box("two"), "weight": 4}}})
	var look ProtectionLook
	b.own.Do("domains.protection.look", M{"id": a.ID, "kind": "password"}, "", &look)
	if len(look.SideDoors) != 2 {
		t.Fatalf("%+v", look.SideDoors)
	}
	b.w.do(func() { b.w.doors = b.w.doors[1:] })
	b.Emit("container.removed", core.Object{Kind: "container", ID: "1"}, nil)
	b.until("only the other one gets visitors", func() bool { return slices.Equal(b.backends(a.ID), []string{"5002*4"}) })
	if q := b.address(a.ID).Routes[0]; q.Seen.State != silent || q.More[0].Seen.State != answers {
		t.Fatalf("%+v", q)
	}
	// Both come to the same place: one backend, no refusal by the helper.
	b.w.do(func() { b.w.doors = append(b.w.doors, door("3", "one", 5002)) })
	b.Emit("container.created", core.Object{Kind: "container", ID: "3"}, nil)
	b.until("one place", func() bool { return slices.Equal(b.backends(a.ID), []string{"5002*5"}) })
}

// A network where the part for names may not look says nothing about a target.
func TestDOM02_ForbiddenIsUnknown(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() {
		b.w.far = map[int]bool{8080: true}
		b.w.doors = []ctr.Door{{Engine: "docker", ID: "1", Name: "web", Running: true}}
		b.w.inner["web"] = "10.99.0.2"
	})
	b.setRoutes(a, M{"id": a.Routes[0].ID, "path": "/", "strip": false, "target": M{"kind": "container", "container": "web", "port": 8080}})
	if b.site(a.ID).Routes[0].Target.Ports[0] != (entrance.Backend{Address: "10.99.0.2", Port: 8080, Weight: 1}) {
		t.Fatal("not set")
	}
	v := view{probe: names.Probe{Path: "/"}, before: names.Probed{Open: true, Status: 200}}
	if s := v.worse(names.Probed{Failed: names.ProbeForbidden}); s != "" {
		t.Fatal(s)
	}
	if s := v.worse(names.Probed{Failed: names.ProbeClosed}); s == "" {
		t.Fatal("a closed one passes")
	}
}

// A port that has come to somebody else's project since then does not become
// public by going back to an old version.
func TestDOM02_BackToAForeignPort(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.w.do(func() { b.w.listen[4001] = true })
	b.setRoutes(a, route(a.Routes[0].ID, "/", 4001))
	var v versionsOut
	b.own.Do("domains.versions", M{"id": a.ID}, "", &v)
	b.w.do(func() {
		b.w.projects = []dbs.Project{{ID: "p1", Name: "shop", Dir: "/home/x/shop"}}
		b.w.entries["p1"] = []prj.Entry{{Port: 3000, Live: 3000, Part: "web", Name: "web"}}
		b.w.hidden["Administrator/p1"] = true
	})
	in := M{"id": a.ID, "name": a.Name, "version": v.Versions[len(v.Versions)-1].Version}
	b.As("Administrator").Refused("domains.versions.back", in, a.Name, "DOM-FOREIGN")
	if l := b.backends(a.ID); !slices.Equal(l, []string{"4001*1"}) {
		t.Fatal(l)
	}
	b.own.Do("domains.versions.back", in, a.Name, nil)
	if l := b.backends(a.ID); !slices.Equal(l, []string{"3000*1"}) {
		t.Fatal(l)
	}
}
