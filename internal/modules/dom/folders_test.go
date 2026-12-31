package dom

import (
	"testing"
)

// A folder of a present Caddy that becomes writable for others is closed
// without anybody changing a route, and comes back.
func TestDOM10_FolderBecomesOpen(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.setRoutes(a, M{"id": a.Routes[0].ID, "path": "/", "strip": false, "target": M{"kind": "folder", "folder": "/srv/www"}})
	b.w.do(func() { b.w.server.Installed = false; b.w.server.Kind = "caddy" })
	b.m.forgetEntrance()
	look := func() Seen {
		t.Helper()
		var d details
		b.own.Do("domains.get", M{"id": a.ID}, "", &d)
		return d.Address.Routes[0].Seen
	}
	turn := func() (states int) {
		t.Helper()
		if err := b.m.watchFolders(t.Context()); err != nil {
			t.Fatal(err)
		}
		b.w.do(func() { states = b.w.states })
		return states
	}
	n := turn()
	if s := look(); s.Shut != nil || turn() != n {
		t.Fatalf("%+v", s)
	}
	b.w.do(func() { b.w.open = map[string]string{"/srv/www": "writable"} })
	if got := turn(); got != n+1 {
		t.Fatal("no exchange", got, n)
	}
	if s := look(); s.State != silent || s.Shut == nil || s.Shut.Why != "writable" {
		t.Fatalf("%+v", s)
	}
	if turn() != n+1 {
		t.Fatal("exchanged again without a reason")
	}
	b.w.do(func() { b.w.open = nil })
	if got := turn(); got != n+2 {
		t.Fatal("it did not come back", got)
	}
	if s := look(); s.Shut != nil {
		t.Fatalf("%+v", s)
	}
}
