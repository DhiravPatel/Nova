package mon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/mon/ask"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

// What a container uses is compared with its own limit (CTR-09), and not with
// that of the service that started it.
func TestMON05_ContainersNearTheirLimit(t *testing.T) {
	b := setup(t)
	if l, ok := b.m.Limited(0); ok || len(l) != 0 {
		t.Fatal("something is known before the first look")
	}
	full, calm, free := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	b.sim.Units = []meter.Group{
		{Path: "/system.slice/docker-" + full + ".scope", Memory: 460 << 20, Limit: 500 << 20},
		{Path: "/machine.slice/libpod-conmon-" + full + ".scope", Memory: 300 << 20},
		{Path: "/system.slice/docker-" + calm + ".scope", Memory: 100 << 20, Limit: 500 << 20},
		{Path: "/system.slice/docker-" + free + ".scope", Memory: 900 << 20},
		{Path: "/system.slice/nginx.service", Memory: 900 << 20, Limit: 1},
	}
	b.run(2 * time.Minute)
	l, ok := b.m.Limited(85)
	if !ok || len(l) != 1 || l[0].Object.Kind != "container" || l[0].Object.ID != full || l[0].Percent != 92 || l[0].Limit != 500<<20 {
		t.Fatalf("%v %+v", ok, l)
	}
	// It is gone: nothing to say any more, but that is known.
	b.sim.Units = b.sim.Units[2:]
	b.run(2 * time.Minute)
	if l, ok := b.m.Limited(85); !ok || len(l) != 0 {
		t.Fatalf("%v %+v", ok, l)
	}
}

// After a start nobody knows whether the allowance is used up. An alert about
// it must not end just because of that.
func TestMON09_UndecidedAfterAStart(t *testing.T) {
	b := setup(t)
	b.run(time.Minute)
	if !slices.Contains(b.m.Undecided(), burstRule) {
		t.Fatal("decided without a look")
	}
	b.m.lookAtCloud(context.Background())
	if len(b.m.Undecided()) != 0 {
		t.Fatal("still undecided")
	}
}

// A key in the address of a check leaves the server with no alert and no event.
func TestMON13_KeysInAddressesStayInside(t *testing.T) {
	w := newWorld(t)
	var c Check
	w.As("Developer").Do("mon.check.save", Check{Target: "https://shop.example.org/health?token=SECRETPART#x"}, "", &c)
	if c.Name != "https://shop.example.org/health" || !strings.Contains(c.Target, "SECRETPART") {
		t.Fatalf("%+v", c)
	}
	w.ask(time.Minute)
	w.answer(ask.Out{Reason: ask.Timeout})
	w.ask(time.Minute)
	if l := w.m.Troubles(); len(l) != 1 || strings.Contains(l[0].Object.Name+l[0].Detail, "SECRET") {
		t.Fatalf("%+v", l)
	}
	l, _, _ := w.Events.Since(context.Background(), 0, 1000)
	found := false
	for _, e := range l {
		if e.Name == "check.failed" {
			found = true
			if s, _ := e.Data["address"].(string); s != "https://shop.example.org/health" {
				t.Errorf("%+v", e)
			}
		}
	}
	if !found {
		t.Fatal("not announced")
	}
}
