package ins

import (
	"slices"
	"testing"
)

func TestPRV_R1_OwnHosts(t *testing.T) {
	b := lay(t)
	if l := b.r.m.OwnHosts(); len(l) != 0 {
		t.Fatal(l)
	}
	b.critical(b.own, "ins.reach.begin", M{"mode": "domain", "name": wanted}, wanted, nil)
	if l := b.r.m.OwnHosts(); !slices.Equal(l, []string{wanted}) {
		t.Fatal(l)
	}
	b.own.Do(t, "ins.reach.stop", nil, nil)
	if l := b.r.m.OwnHosts(); len(l) != 0 {
		t.Fatal(l)
	}
}
