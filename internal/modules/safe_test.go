package modules

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/safemode"
)

func has(k *coretest.Kit, action string) bool {
	return slices.ContainsFunc(k.Actions(), func(a core.Action) bool { return a.Name == action })
}

// broken replaces a module of the list for one test.
func broken(t *testing.T, code string, fn func(*core.Kernel) error) {
	t.Helper()
	i := slices.IndexFunc(all, func(m struct {
		code     string
		register func(*core.Kernel) error
	}) bool {
		return m.code == code
	})
	old := all[i].register
	all[i].register = fn
	t.Cleanup(func() { all[i].register = old })
}

func TestUPD06_T01_SmallestSet(t *testing.T) {
	begin := time.Now()
	k := coretest.New(t, func(k *core.Kernel) error { return RegisterFor(k, safemode.Mark{Active: true}) })
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("the start took %s", d)
	}
	if b := k.BrokenModules(); len(b) != 0 {
		t.Fatalf("the smallest set does not stand by itself: %+v", b)
	}
	for _, m := range smallest {
		if !slices.ContainsFunc(k.Actions(), func(a core.Action) bool { return strings.HasPrefix(a.Feature, m+"-") }) {
			t.Errorf("%s has no action", m)
		}
	}
	if has(k, "containers.list") || has(k, "projects.list") {
		t.Error("containers or projects are registered")
	}
	left, _ := core.Use[[]string](k.Kernel, "modules.left-out")
	if !slices.Contains(left, "CTR") || len(left)+len(smallest) != len(Codes()) {
		t.Errorf("%v", left)
	}
	_, err := k.Kernel.Do(t.Context(), core.Wish{Action: "ins.hello", Meta: core.Meta{IP: netip.MustParseAddr("192.0.2.1"), Host: "nova.example"}})
	if fault.From(err).Code != "SAFE-MODE" {
		t.Errorf("from outside: %v", err)
	}
	if _, err := k.Kernel.Do(t.Context(), core.Wish{Action: "ins.hello", Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "localhost:8443"}}); err != nil {
		t.Errorf("through the tunnel: %v", err)
	}
}

func TestUPD06_StartsWhenModulesAreBroken(t *testing.T) {
	for _, code := range smallest {
		if slices.Contains(needed, code) {
			continue
		}
		t.Run(code, func(t *testing.T) {
			broken(t, code, func(*core.Kernel) error { panic("broken") })
			k := coretest.New(t, func(k *core.Kernel) error { return RegisterFor(k, safemode.Mark{Active: true}) })
			if !k.BrokenModule(code) || !has(k, "upd.status") {
				t.Fatalf("%+v", k.BrokenModules())
			}
		})
	}
}

func TestUPD06_EverythingOneByOne(t *testing.T) {
	broken(t, "CTR", func(*core.Kernel) error { return errors.New("the cause") })
	k := coretest.New(t, func(k *core.Kernel) error { return RegisterFor(k, safemode.Mark{Active: true, On: []string{"CTR"}}) })
	if !k.BrokenModule("CTR") {
		t.Fatal("the cause does not show itself")
	}
}

func TestUPD06_TheCauseStaysOffInNormalOperation(t *testing.T) {
	broken(t, "CTR", func(*core.Kernel) error { panic("must not be asked") })
	k := coretest.New(t, func(k *core.Kernel) error {
		return RegisterFor(k, safemode.Mark{Off: []safemode.Off{{Module: "CTR"}, {Module: "IAM"}}})
	})
	if k.BrokenModule("CTR") || has(k, "containers.list") || !has(k, "projects.list") || k.Doors != nil {
		t.Fatalf("%+v", k.BrokenModules())
	}
	if CanBeOff("IAM") || CanBeOff("../x") || !CanBeOff("CTR") {
		t.Error("what can be off")
	}
}
