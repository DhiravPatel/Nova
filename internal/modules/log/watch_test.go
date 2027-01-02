package logs_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/prm"
)

// watched is a center where tests can ask what a rule asks the Log Center for.
func watched(t *testing.T) (*center, *logs.Module) {
	m := func(k *core.Kernel) *logs.Module { x, _ := core.Use[*logs.Module](k, "log"); return x }
	act := func(name string) core.Action {
		return core.Action{Name: name, Feature: "LOG-03", Permission: "logs.read", Risk: core.View}
	}
	x := newCenter(t, func(k *core.Kernel) error {
		core.Handle(k, act("test.may"), func(c *core.Ctx, w logs.Wanted) (core.Object, error) { return m(k).MayWatch(c, w) })
		core.Handle(k, act("test.past"), func(c *core.Ctx, w logs.Wanted) (logs.Times, error) {
			return m(k).Past(c, w, time.Now().Add(-24*time.Hour))
		})
		return nil
	})
	r := maps.Clone(prm.Reach())
	r["test.may"], r["test.past"] = core.Reach{Mode: core.ReachItself}, core.Reach{Mode: core.ReachItself}
	x.Reaches(r)
	return x, m(x.Kernel)
}

func TestLOG03_T08_ASearchBecomesARule(t *testing.T) {
	x, m := watched(t)
	x.write(logapi.File, "nginx/error.log", "ERROR timeout one", "INFO timeout two", "ERROR other")
	w := logs.Wanted{Sources: []string{"file:nginx/error.log", "container:docker/shop-web"}, Text: "timeout"}
	var past logs.Times
	x.As("Owner").Do("test.past", w, "", &past)
	n := int64(0)
	for _, k := range past.Counts {
		n += k
	}
	if n != 2 {
		t.Fatalf("%d in the past: %+v", n, past)
	}
	look, err := m.Watch(w, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	see := func(want int64) {
		t.Helper()
		if n, ok := look(context.Background()); n != want || !ok {
			t.Fatalf("%d %v, not %d", n, ok, want)
		}
	}
	see(2) // what was written before the rule began, within its window
	see(2) // nothing is counted twice
	x.write(logapi.File, "nginx/error.log", "ERROR timeout three")
	x.write("container", "docker/shop-web", "ERROR Timeout at the card", "ERROR no card")
	see(4)
	see(4)
	// Only entries of the window count.
	short, _ := m.Watch(logs.Wanted{Sources: []string{"file:nginx/error.log"}, Levels: []string{"error"}}, time.Minute)
	x.write(logapi.File, "nginx/error.log", time.Now().Add(-10*time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")+" ERROR old")
	if n, ok := short(context.Background()); n != 3 || !ok {
		t.Fatalf("%d %v", n, ok)
	}
	// A log that is away writes nothing.
	away, _ := m.Watch(logs.Wanted{Sources: []string{"container:docker/gone"}, Text: "x"}, time.Minute)
	if n, ok := away(context.Background()); n != 0 || !ok {
		t.Fatalf("%d %v", n, ok)
	}
}

func TestLOG03_WhoMayWatchWhat(t *testing.T) {
	x, _ := watched(t)
	refused := func(c coretest.Caller, w logs.Wanted) {
		t.Helper()
		if _, err := c.Try("test.may", w, ""); fault.From(err).Code != "INVALID" {
			t.Errorf("%+v: %v", w, err)
		}
	}
	owner, dev := x.As("Owner"), x.limited("Developer")
	shop := logs.Wanted{Sources: []string{"project:shop"}, Text: "card"}
	var at core.Object
	dev.Do("test.may", shop, "", &at)
	if at.Kind != "project" || at.Project != "shop" {
		t.Fatalf("%+v", at)
	}
	at = core.Object{}
	owner.Do("test.may", logs.Wanted{Sources: []string{"project:shop", "container:docker/zebra-web"}, Levels: []string{"error"}}, "", &at)
	if at.Kind != "server" || at.Project != "" {
		t.Fatalf("%+v", at)
	}
	refused(dev, logs.Wanted{Sources: []string{"container:docker/zebra-web"}, Text: "x"})
	refused(dev, logs.Wanted{Sources: []string{"project:shop", "journal"}, Text: "x"})
	refused(owner, logs.Wanted{Sources: []string{"container:docker/gone"}, Text: "x"})
	refused(owner, logs.Wanted{Sources: []string{"path:" + x.dir + "/shop/x.log"}, Text: "x"})
	refused(owner, logs.Wanted{Sources: []string{"journal"}})
	refused(owner, logs.Wanted{Sources: []string{"journal"}, Text: "/(/"})
	refused(owner, logs.Wanted{Text: "x"})
}
