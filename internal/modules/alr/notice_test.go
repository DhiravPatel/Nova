package alr

import (
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// A message to one person uses only the channels of that person that work
// (IAM-15).
func TestPersonalMessages(t *testing.T) {
	b := setup(t)
	ctx := t.Context()
	owner := "Owner"
	if ids, err := b.m.Personal(ctx, owner, "New sign-in", "Firefox", Warning); err != nil || len(ids) != 0 {
		t.Fatalf("%v %v", ids, err)
	}
	b.proven("ntfy", Critical, Config{Target: "my-topic"}, Secret{})
	if n, err := b.m.ChannelsOf(ctx, owner); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ids, err := b.m.Personal(ctx, "somebody-else", "New sign-in", "Firefox", Warning); err != nil || len(ids) != 0 {
		t.Fatalf("%v %v", ids, err)
	}
	ids, err := b.m.Personal(ctx, owner, "New sign-in", "Firefox, macOS", Warning)
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v %v", ids, err)
	}
	if ok, err := b.m.Arrived(ctx, ids); err != nil || ok {
		t.Fatal("it cannot have arrived yet", err)
	}
	b.run(10 * time.Second)
	if ok, err := b.m.Arrived(ctx, ids); err != nil || !ok || len(b.sent()) != 1 || !strings.Contains(string(b.sent()[0].Body), "Firefox, macOS") {
		t.Fatalf("%v %v %+v", ok, err, b.sent())
	}
}

func TestOpenForCountsWhatThePersonMaySee(t *testing.T) {
	b := setup(t)
	b.disk = 96
	b.run(70 * time.Second)
	o, n := &core.Person{ID: "o", State: "active", Roles: []string{"Owner"}}, &core.Person{ID: "g", State: "active"}
	if b.m.OpenFor(t.Context(), o) != len(b.overview().Open) || b.m.OpenFor(t.Context(), o) == 0 {
		t.Error("the Owner sees no alert")
	}
	if b.m.OpenFor(t.Context(), n) != 0 {
		t.Error("a Guest learns of alerts")
	}
}
