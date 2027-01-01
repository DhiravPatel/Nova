package core_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
)

func look(k *core.Kernel, name string) {
	core.Handle(k, core.Action{Name: name, Feature: "PRV-01", Permission: core.SignedIn, Risk: core.View}, func(*core.Ctx, struct{}) (string, error) { return "yes", nil })
}

func TestUPD06_BrokenModulesStayAlone(t *testing.T) {
	ran := false
	k := coretest.New(t, func(k *core.Kernel) error {
		_ = k.Isolate("GOOD", func(k *core.Kernel) error { look(k, "good.list"); return nil })
		_ = k.Isolate("PANIC", func(k *core.Kernel) error {
			look(k, "panic.list")
			k.Provide("panic.thing", 1)
			k.Go(func(context.Context) { ran = true })
			panic("nil map")
		})
		_ = k.Isolate("ERROR", func(k *core.Kernel) error { look(k, "error.list"); return errors.New("records") })
		_ = k.Isolate("LATE", func(k *core.Kernel) error {
			look(k, "late.list")
			k.OnStart(func(context.Context) error { panic("late") })
			return nil
		})
		return nil
	})
	k.As("Viewer").Do("good.list", struct{}{}, "", nil)
	for _, n := range []string{"panic.list", "error.list", "late.list"} {
		k.As("Viewer").Refused(n, struct{}{}, "", fault.NotFound().Code)
	}
	if l := k.BrokenModules(); len(l) != 3 || !k.BrokenModule("LATE") || k.BrokenModule("GOOD") {
		t.Fatalf("%+v", l)
	}
	if _, ok := core.Use[int](k.Kernel, "panic.thing"); ok || ran {
		t.Fatal("something of a broken module is still there")
	}
}

func TestUPD06_DoorsCloseBeforeEverything(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		look(k, "good.list")
		k.Doors = func(m core.Meta) error {
			if !m.IP.IsLoopback() {
				return fault.New(403, "SAFE-MODE", "x", "y")
			}
			return nil
		}
		return nil
	})
	_, err := k.Kernel.Do(t.Context(), core.Wish{Action: "good.list", Meta: core.Meta{IP: netip.MustParseAddr("192.0.2.1")}})
	if fault.From(err).Code != "SAFE-MODE" {
		t.Fatal(err)
	}
}
