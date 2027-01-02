package core

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// partition keeps modules apart when NOVA starts although something is
// broken (UPD-06). Without Isolate nothing here has an effect.
type partition struct {
	now    atomic.Pointer[part] // the module that is being registered or started
	all    []*part
	broken []Broken
}

type part struct {
	name    string
	strict  bool // its failure is the failure of NOVA
	failed  atomic.Bool
	actions []string

	mu     sync.Mutex
	off    bool          // switched off by a person (SET-06)
	change chan struct{} // closed when off changes
	run    context.Context
	end    context.CancelFunc
}

func (s *partition) add(name string, strict bool) *part {
	p := &part{name: name, strict: strict, change: make(chan struct{})}
	s.all = append(s.all, p)
	return p
}

func (p *part) isOff() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.off }

// period gives the context that lasts until the module is switched off, or nil
// and the signal of the next change.
func (p *part) period(ctx context.Context) (context.Context, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.off {
		return nil, p.change
	}
	if p.run == nil {
		p.run, p.end = context.WithCancel(ctx)
	}
	return p.run, p.change
}

// Part registers a module under its code, so that Pause can reach what it does
// in the background.
func (k *Kernel) Part(name string, register func(*Kernel) error) error {
	k.parts.now.Store(k.parts.add(name, true))
	defer k.parts.now.Store(nil)
	return register(k)
}

// Pause stops the background work that a module has registered at its start,
// and begins it again: its functions for Go and Every end with their context
// and are called anew. Only a module whose functions can be called twice may
// be paused. Events other than the end of an object are not passed on.
func (k *Kernel) Pause(name string, off bool) {
	for _, p := range k.parts.all {
		if p.name != name {
			continue
		}
		p.mu.Lock()
		if p.off != off {
			if p.off = off; off && p.end != nil {
				p.end()
				p.run, p.end = nil, nil
			}
			close(p.change)
			p.change = make(chan struct{})
		}
		p.mu.Unlock()
	}
}

// EndStreams ends the open streams of all actions that match.
func (k *Kernel) EndStreams(match func(*Action) bool, why error) {
	k.smu.Lock()
	defer k.smu.Unlock()
	for o := range k.streams {
		if match(&o.e.Action) {
			o.cancel(why)
		}
	}
}

// supervise calls fn while the module is on.
func (p *part) supervise(ctx context.Context, fn func(context.Context)) {
	for ctx.Err() == nil {
		on, change := p.period(ctx)
		if on == nil {
			select {
			case <-ctx.Done():
			case <-change:
			}
			continue
		}
		if fn(on); on.Err() == nil {
			return // it was done by itself
		}
	}
}

// ending tells whether an event is the end of an object or of a person. Also a
// paused module has to hear of it, because its own records depend on it.
func ending(e Event) bool {
	return strings.HasSuffix(e.Name, ".deleted") || strings.HasSuffix(e.Name, ".removed") || strings.HasPrefix(e.Name, "person.")
}

// Broken is a module that did not start, and why.
type Broken struct {
	Module string `json:"module"`
	Reason string `json:"reason"`
}

// Isolate registers a module so that its failure stays its own: a panic or an
// error takes back its actions and keeps its background work from starting.
func (k *Kernel) Isolate(name string, register func(*Kernel) error) error {
	p := k.parts.add(name, false)
	actions, internal := maps.Clone(k.actions), maps.Clone(k.internal)
	k.provided.mu.RLock()
	offered := maps.Clone(k.provided.m)
	k.provided.mu.RUnlock()
	k.parts.now.Store(p)
	err := caught(func() error { return register(k) })
	k.parts.now.Store(nil)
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
	p := k.parts.now.Load()
	if p == nil {
		return fn
	}
	return func(ctx context.Context) error {
		if p.failed.Load() {
			return nil
		}
		k.parts.now.Store(p)
		defer k.parts.now.Store(nil)
		if p.strict {
			return fn(ctx)
		}
		if err := caught(func() error { return fn(ctx) }); err != nil {
			k.fail(p, err)
		}
		return nil
	}
}

func (s *partition) work(fn func(context.Context)) func(context.Context) {
	p := s.now.Load()
	if p == nil {
		return fn
	}
	return func(ctx context.Context) {
		if !p.failed.Load() {
			p.supervise(ctx, fn)
		}
	}
}

func (s *partition) handler(fn func(context.Context, Event)) func(context.Context, Event) {
	p := s.now.Load()
	if p == nil {
		return fn
	}
	return func(ctx context.Context, e Event) {
		if !p.failed.Load() && (!p.isOff() || ending(e)) {
			fn(ctx, e)
		}
	}
}
