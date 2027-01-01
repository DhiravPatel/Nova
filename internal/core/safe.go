package core

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
)

// partition keeps modules apart when NOVA starts although something is
// broken (UPD-06). Without Isolate nothing here has an effect.
type partition struct {
	now    *part // the module that is being registered
	broken []Broken
}

type part struct {
	name    string
	failed  atomic.Bool
	actions []string
}

// Broken is a module that did not start, and why.
type Broken struct {
	Module string `json:"module"`
	Reason string `json:"reason"`
}

// Isolate registers a module so that its failure stays its own: a panic or an
// error takes back its actions and keeps its background work from starting.
func (k *Kernel) Isolate(name string, register func(*Kernel) error) error {
	p := &part{name: name}
	actions, internal := maps.Clone(k.actions), maps.Clone(k.internal)
	k.provided.mu.RLock()
	offered := maps.Clone(k.provided.m)
	k.provided.mu.RUnlock()
	k.parts.now = p
	err := caught(func() error { return register(k) })
	k.parts.now = nil
	for n := range k.actions {
		if actions[n] == nil {
			p.actions = append(p.actions, n)
		}
	}
	if err != nil {
		k.internal = internal
		k.provided.mu.Lock()
		k.provided.m = offered
		k.provided.mu.Unlock()
		k.fail(p, err)
	}
	return err
}

func caught(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("it broke off: %v", v)
		}
	}()
	return fn()
}

func (k *Kernel) fail(p *part, err error) {
	if p.failed.Swap(true) {
		return
	}
	for _, n := range p.actions {
		delete(k.actions, n)
	}
	k.parts.broken = append(k.parts.broken, Broken{p.name, err.Error()})
	k.Log.Error("a module was left out, because it does not start", "module", p.name, "err", err)
}

// BrokenModules lists what Isolate has caught.
func (k *Kernel) BrokenModules() []Broken { return append([]Broken{}, k.parts.broken...) }

// BrokenModule tells whether a module was left out.
func (k *Kernel) BrokenModule(name string) bool {
	return slices.ContainsFunc(k.parts.broken, func(b Broken) bool { return b.Module == name })
}

func (k *Kernel) start(fn func(context.Context) error) func(context.Context) error {
	p := k.parts.now
	if p == nil {
		return fn
	}
	return func(ctx context.Context) error {
		if p.failed.Load() {
			return nil
		}
		if err := caught(func() error { return fn(ctx) }); err != nil {
			k.fail(p, err)
		}
		return nil
	}
}

func (s *partition) work(fn func(context.Context)) func(context.Context) {
	p := s.now
	if p == nil {
		return fn
	}
	return func(ctx context.Context) {
		if !p.failed.Load() {
			fn(ctx)
		}
	}
}

func (s *partition) handler(fn func(context.Context, Event)) func(context.Context, Event) {
	p := s.now
	if p == nil {
		return fn
	}
	return func(ctx context.Context, e Event) {
		if !p.failed.Load() {
			fn(ctx, e)
		}
	}
}
