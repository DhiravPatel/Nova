package core_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

// AUD-01 promises less than two milliseconds for each action, in 95 of 100
// measurements on the reference server. The numbers are printed; the limit is
// only enforced where NOVA_MEASURE=1 says that the machine is quiet.
func TestAUD01_T08_Speed(t *testing.T) {
	k := coretest.New(t)
	o := core.Object{Kind: "file", ID: "/srv/shop/readme.md", Name: "readme.md"}
	one := func() time.Duration {
		at := time.Now()
		if err := k.Audit.System(context.Background(), "files.trash", "FIL-08", o, core.Data{"count": 3}); err != nil {
			t.Error(err)
		}
		return time.Since(at)
	}
	show := func(name string, l []time.Duration, all time.Duration) (p95 time.Duration) {
		slices.Sort(l)
		p95 = l[len(l)*95/100]
		t.Logf("%-22s middle %v, 95 of 100 below %v, longest %v, %v for each entry", name, l[len(l)/2], p95, l[len(l)-1], all/time.Duration(len(l)))
		return p95
	}
	for range 20 {
		one()
	}
	var l []time.Duration
	at := time.Now()
	for range 300 {
		l = append(l, one())
	}
	alone := show("one after the other", l, time.Since(at))

	const together, each = 50, 20
	var mu sync.Mutex
	var wg sync.WaitGroup
	l, at = nil, time.Now()
	for range together {
		wg.Go(func() {
			for range each {
				d := one()
				mu.Lock()
				l = append(l, d)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	whole := time.Since(at)
	show("50 at the same time", l, whole)
	if quiet() && (alone > time.Millisecond || whole/(together*each) > 2*time.Millisecond) {
		t.Error("too slow")
	}
	if broken, n, err := k.Audit.Verify(t.Context()); broken != 0 || n != 20+300+together*each || err != nil {
		t.Fatal(broken, n, err)
	}
}
