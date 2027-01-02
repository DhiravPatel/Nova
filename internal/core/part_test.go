package core_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
)

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// The background work of a module that is switched off ends and begins again,
// and what was done by itself is not done twice.
func TestSET06_PauseOneModule(t *testing.T) {
	var running, begun, ticks, others, once, heard, ends atomic.Int32
	loop := func(n *atomic.Int32) func(context.Context) {
		return func(ctx context.Context) { begun.Add(1); n.Add(1); <-ctx.Done(); n.Add(-1) }
	}
	k := coretest.New(t, func(k *core.Kernel) error {
		err := k.Part("AUT", func(k *core.Kernel) error {
			k.Go(func(context.Context) { once.Add(1) })
			k.OnStart(func(context.Context) error {
				k.Go(loop(&running))
				k.Every(2*time.Millisecond, func(context.Context) { ticks.Add(1) })
				return nil
			})
			k.On("module.switched", func(context.Context, core.Event) { heard.Add(1) })
			k.On("project.deleted", func(context.Context, core.Event) { ends.Add(1) })
			return nil
		})
		if err != nil {
			return err
		}
		return k.Part("LOG", func(k *core.Kernel) error { k.Go(loop(&others)); return nil })
	})
	until(t, "nothing began", func() bool { return running.Load() == 1 && others.Load() == 1 && ticks.Load() > 0 && once.Load() == 1 })
	k.Pause("AUT", true)
	k.Pause("AUT", true)
	until(t, "it goes on", func() bool { return running.Load() == 0 })
	k.Emit("module.switched", core.Object{Kind: "module", ID: "X"}, nil)
	k.Emit("project.deleted", core.Object{Kind: "project", ID: "p"}, nil)
	until(t, "the end of a project is missed", func() bool { return ends.Load() == 1 })
	n := ticks.Load()
	time.Sleep(20 * time.Millisecond)
	if ticks.Load() > n+1 || heard.Load() != 0 || others.Load() != 1 {
		t.Fatal("still at work:", ticks.Load()-n, heard.Load(), others.Load())
	}
	k.Pause("AUT", false)
	until(t, "it does not come back", func() bool { return running.Load() == 1 && ticks.Load() > n+1 })
	if once.Load() != 1 || begun.Load() != 3 {
		t.Fatal(once.Load(), begun.Load())
	}
}

func TestSET06_SwitchedRefusesAndEndsStreams(t *testing.T) {
	var off atomic.Bool
	no := fault.New(403, "OFF", "It is off.", "")
	k := coretest.New(t, func(k *core.Kernel) error {
		k.Switched = func(a *core.Action) error {
			if off.Load() && a.Feature == "PRV-01" {
				return no
			}
			return nil
		}
		look(k, "x.list")
		return nil
	})
	k.As("Viewer").Do("x.list", struct{}{}, "", nil)
	off.Store(true)
	k.As("Viewer").Refused("x.list", struct{}{}, "", "OFF")
	k.EndStreams(func(*core.Action) bool { return true }, no)
}
