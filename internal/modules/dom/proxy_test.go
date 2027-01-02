package dom

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/ctr"
)

const oldFile = "/etc/nginx/sites-enabled/old"

// present is a web server with one site that somebody set up by hand.
func present(t *testing.T, w *world) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w.do(func() {
		w.listen[4000] = true
		if w.oldCert, err = w.issue(&key.PublicKey, []string{"old.example"}); err != nil {
			t.Fatal(err)
		}
		as := &entrance.Site{Names: []string{"old.example"}, Routes: []entrance.Route{{ID: "r", Path: "/", Target: entrance.Target{Kind: entrance.Ports, Ports: []entrance.Backend{{Address: "127.0.0.1", Port: 3000, Weight: 3}, {Address: "127.0.0.1", Port: 4000, Weight: 1}}}}}, Redirects: []entrance.Redirect{{From: "/x", To: "/y", Permanent: true}}}
		w.files = []entrance.FoundSite{{File: oldFile, Line: 3, Names: []string{"old.example"}, Ports: []int{443}, Targets: []string{"http://127.0.0.1:3000"}, As: as}}
	})
}

func (b *bed) job(action string, in M, name string) core.JobInfo {
	b.T.Helper()
	b.own.Confirmed()
	var j core.JobInfo
	b.own.Do(action, in, name, &j)
	return b.WaitJob(j.ID)
}

func TestDOM10_T01_T09_AdoptAndReturn(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	present(t, w)
	b := startIn(t, dir, w)
	b.connected("new.example") // beside the old one, on the same port
	b.own.Refused("domains.connect", M{"name": "old.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", "DOM-USED")
	var c compared
	b.own.Do("domains.entrance.compare", M{"kind": "nginx", "file": oldFile}, "", &c)
	if len(c.Before) != 1 || len(c.After) != 1 || c.After[0].Target != "Port 3000 and 1 more" || c.After[0].Routes[0].Weight != 3 {
		t.Fatalf("%+v", c)
	}
	in := M{"kind": "nginx", "file": oldFile, "names": []string{"old.example"}}
	// What gets worse for visitors is not kept, and no key stays behind.
	w.do(func() { w.breaks[3000], w.breaks[4000] = true, true })
	if j := b.job("domains.entrance.adopt", in, "old.example"); j.State != "failed" || j.Error.Code != "DOM-UNHEALTHY" {
		t.Fatalf("%+v", j)
	}
	w.do(func() {
		if len(w.files) != 1 || len(w.parked) != 0 || len(w.forgot) != 1 {
			t.Error(w.files, w.parked, w.forgot)
		}
		clear(w.breaks)
	})
	if j := b.job("domains.entrance.adopt", in, "old.example"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	r := b.m.draft().user("old.example")
	s := b.site(r.ID)
	if s == nil || len(s.Redirects) != 1 || len(s.Routes[0].Target.Ports) != 2 || b.address(r.ID).File != oldFile || b.address(r.ID).State != works {
		t.Fatalf("%+v", s)
	}
	w.do(func() {
		if !slices.Equal(w.parked, []string{oldFile}) {
			t.Error(w.parked)
		}
	})
	_ = b.Close()
	b = startIn(t, dir, w)
	if j := b.job("domains.entrance.return", M{"address": r.ID, "name": "old.example"}, "old.example"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	w.do(func() {
		if len(w.files) != 1 || len(w.parked) != 0 {
			t.Error(w.files, w.parked)
		}
	})
	if b.m.get(r.ID) != nil {
		t.Fatal("still there")
	}
}

func TestDOM10_T02_T03_T06_NotUnderstood(t *testing.T) {
	w := newWorld(t)
	present(t, w)
	w.server.Role = entry.Watch
	b := startIn(t, dirWithKey(t), w)
	role := func(s string) (err error) {
		b.own.Confirmed()
		_, err = b.own.Try("domains.entrance.role", M{"kind": "nginx", "role": s}, "Web server")
		return err
	}
	b.own.Refused("domains.entrance.compare", M{"kind": "nginx", "file": oldFile}, "", "DOM-ONLY-WATCHING")
	for _, s := range []string{"", "replace", "king"} {
		if fault.From(role(s)).Code != "INVALID" {
			t.Error(s)
		}
	}
	w.do(func() {
		w.server.Broken = &entry.Broken{File: "/etc/nginx/nginx.conf", Line: 7, Text: "unknown directive"}
	})
	if f := fault.From(role("add")); f.Code != "DOM-10-E2" || f.Data["line"] != 7 {
		t.Fatalf("%+v", f)
	}
	w.do(func() { w.server.Broken = nil })
	if err := role("add"); err != nil {
		t.Fatal(err)
	}
	w.do(func() {
		w.files[0].As, w.files[0].Special = nil, &entrance.Unread{File: oldFile, Line: 9, Text: "lua_code"}
	})
	f := b.own.Refused("domains.entrance.compare", M{"kind": "nginx", "file": oldFile}, "", "DOM-10-E1")
	if f.Data["line"] != 9 || f.Data["text"] != "lua_code" {
		t.Fatalf("%+v", f)
	}
	b.own.Confirmed()
	b.w.do(func() {
		w.files[0].As, w.files[0].Special = &entrance.Site{Names: []string{"old.example"}, Routes: []entrance.Route{{ID: "r", Path: "/", Target: entrance.Target{Kind: entrance.Leads, To: "https://x.example/"}}}}, nil
	})
	b.own.Refused("domains.entrance.adopt", M{"kind": "nginx", "file": oldFile, "names": []string{"x.example"}}, "x.example", "CHANGED")
	b.connected("new.example")
	if fault.From(role("watch")).Code != "DOM-IN-USE" {
		t.Fatal("left with an address")
	}
}

func TestDOM10_Install(t *testing.T) {
	w := newWorld(t)
	w.server, w.offers = nil, []string{"caddy"}
	b := startIn(t, dirWithKey(t), w)
	b.own.Confirmed()
	b.own.Refused("domains.entrance.install", M{"kind": "nginx"}, "Web server", "DOM-NOT-OFFERED")
	if j := b.job("domains.entrance.install", M{"kind": "caddy"}, "Web server"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	var o Overview
	b.own.Do("domains.overview", M{}, "", &o)
	if o.Entrance.Kind != "caddy" || o.Entrance.Role != entry.Replace {
		t.Fatalf("%+v", o.Entrance)
	}
}

func TestDOM10_T05_Container(t *testing.T) {
	w := newWorld(t)
	w.server = nil
	w.doors = []ctr.Door{
		{Engine: "docker", ID: "1", Name: "proxy", Image: "docker.io/library/traefik:v3", Running: true, Ports: []api.Port{{Address: "0.0.0.0", Port: 443, Inside: 443, Protocol: "tcp"}}},
		{Engine: "docker", ID: "2", Name: "wiki", Image: "wiki", Running: true},
	}
	w.labels["wiki"] = map[string]string{"traefik.http.routers.w.rule": "Host(`wiki.example`) && PathPrefix(`/a`)", "traefik.http.routers.w.tls.certresolver": "le", "traefik.http.services.w.loadbalancer.server.port": "8080"}
	b := startIn(t, dirWithKey(t), w)
	var f foundOut
	b.own.Do("domains.find", M{}, "", &f)
	if len(f.Servers) != 1 || f.Servers[0].Role != entry.Watch || len(f.Servers[0].Sites) != 1 {
		t.Fatalf("%+v", f)
	}
	if s := f.Servers[0].Sites[0]; !slices.Equal(s.Names, []string{"wiki.example"}) || !slices.Equal(s.Targets, []string{"wiki:8080"}) || s.Special == nil || !slices.Equal(s.Ports, []int{443}) {
		t.Fatalf("%+v", s)
	}
}

type adoptedSites map[string]core.Object

func (p adoptedSites) Placed(kind, location string) (core.Object, bool) {
	o, ok := p[kind+" "+location]
	return o, ok
}

// A website of another web server that was adopted is marked (INS-13), but
// nobody learns of a project that they may not see.
func TestINS13_AdoptedWebsitesAreMarked(t *testing.T) {
	w := newWorld(t)
	w.files = []entrance.FoundSite{{File: "/etc/nginx/sites-enabled/shop", Line: 3, Names: []string{"shop.example"}, Ports: []int{80}, Targets: []string{"127.0.0.1:3000"}}}
	b := startIn(t, dirWithKey(t), w)
	var f foundOut
	b.own.Do("domains.find", M{}, "", &f)
	if len(f.Servers) == 0 || len(f.Servers[0].Sites) == 0 || f.Adopted == nil || len(f.Adopted) != 0 {
		t.Fatalf("%+v", f)
	}
	s := f.Servers[0]
	x := s.Sites[0]
	b.Provide("ins.found", adoptedSites{"websites " + entrance.SiteKey(s.Kind, x.File, x.Names, x.Ports): {Kind: "project", ID: "shop", Name: "Shop", Project: "shop"}})
	b.own.Do("domains.find", M{}, "", &f)
	if len(f.Adopted) != 1 || f.Adopted[0] != (Adopted{s.Kind, x.File, x.Line, "shop", "Shop"}) {
		t.Fatalf("%+v", f.Adopted)
	}
	var o Overview
	b.own.Do("domains.overview", M{}, "", &o)
	if len(o.Adopted) != 1 {
		t.Fatalf("%+v", o.Adopted)
	}
}
