package dom

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

// TestDOM_Recorded is the check "Record" of DOM-01, 02, 03, 06, 08 and 10: one
// success and one refusal, with what the specification wants to know.
func TestDOM_Recorded(t *testing.T) {
	b := start(t)
	present(t, b.w)
	b.m.forgetEntrance()
	b.w.do(func() { b.w.listen[4000] = true })
	a := b.connected("shop.example")
	_, _ = b.own.Try("domains.connect", M{"name": "shop.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "")
	b.setRoutes(a, route(a.Routes[0].ID, "/", 4000))
	_, _ = b.own.Try("domains.routes.set", M{"id": a.ID, "name": a.Name, "routes": []M{route(a.Routes[0].ID, "/", 4999)}}, a.Name)
	b.redirect(a, "/a", "/b")
	_, _ = b.own.Try("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{{"from": "/b", "to": "/a", "permanent": true}}, "remove": []string{}}, a.Name)
	if j := b.renew(a.ID); j.State != "succeeded" {
		t.Fatal(j.Error)
	}
	b.w.do(func() {
		b.w.fail["shop.example"] = fault.New(503, names.FaultAway, "The authority does not answer.", "x")
	})
	b.renew(a.ID)
	if err := b.protect(a, M{"kind": "people", "roles": []string{"Viewer"}, "open": []string{"/health"}}); err != nil {
		t.Fatal(err)
	}
	_ = b.protect(a, M{"kind": "people"})
	if _, err := b.comes("Viewer", a, "/"); err != nil {
		t.Fatal(err)
	}
	if j := b.job("domains.entrance.adopt", M{"kind": "nginx", "file": oldFile, "names": []string{"old.example"}}, "old.example"); j.State != "succeeded" {
		t.Fatal(j.Error)
	}
	for action, want := range map[string][]string{
		"domains.connect":           {"shop.example", "Port 3000", "DOM-USED"},
		"domains.routes.set":        {"Port 4000", "DOM-02-E1"},
		"domains.redirects.set":     {`"added":1`, `"permanent":1`, "DOM-06-E1"},
		"domains.certificate.renew": {"shop.example", "Let’s Encrypt", `"method":"web"`, names.FaultAway},
		"domains.protection.set":    {"people", "Viewer", "/health", "INVALID"},
		"domains.gate.enter":        {"entered", "Viewer", "203.0.113.1"},
		"domains.entrance.adopt":    {"nginx", oldFile, "old.example"},
	} {
		l, err := b.Audit.Query(t.Context(), `WHERE action=?`, action)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(l)
		for _, w := range want {
			w = strings.ReplaceAll(w, `"`, `\"`)
			if said := string(raw); !strings.Contains(said, w) && !strings.Contains(said, strings.ReplaceAll(w, `\"`, `"`)) {
				t.Errorf("%s: no %s in %s", action, w, said)
			}
		}
	}
}

// The helper has the new certificate in force, but its answer never came: the
// records win at first, and the second attempt uses the chain that is there.
func TestDOM03_CrashWhileInstalling(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			dir, w := dirWithKey(t), newWorld(t)
			b := startIn(t, dir, w)
			a := b.connected("shop.example")
			n := b.ordered()
			w.do(func() { w.die = when })
			if j := b.renew(a.ID); j.State != "failed" {
				t.Fatalf("%+v", j)
			}
			if q := b.address(a.ID); q.Certificate.ID != a.Certificate.ID || q.State != works {
				t.Fatalf("%+v", q.Certificate)
			}
			_ = b.Close()
			w.do(func() { w.die = "" })
			b = startIn(t, dir, w)
			b.until("both sides are equal", func() bool { return b.site(a.ID).Certificate == a.Certificate.ID })
			w.pass(2 * time.Hour) // the pause after a failed attempt
			b.m.hurry()
			b.until("in use", func() bool { return b.address(a.ID).Certificate.ID != a.Certificate.ID })
			if got := b.ordered(); got != n+1 {
				t.Fatalf("%d orders", got-n)
			}
		})
	}
}
