package svc

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

const (
	linger  = 5 * time.Second        // the watch goes on after the last look, for a reload of the page
	gather  = 100 * time.Millisecond // changes that come together are read together
	idle    = 10 * time.Second       // the look for failures while nobody watches
	planned = 3 * time.Minute        // how long a wish explains what happens to a service
	patient = 15 * time.Second
)

// look is the known state of all services. It is replaced, never changed.
type look struct {
	units map[string]*units.Unit
	armed map[string]bool // sockets, timers and paths that wait
	err   error
	ver   int64
}

func (l *look) state(u *units.Unit) string {
	return u.State(func(n string) bool { return l.armed[n] })
}

type plan struct {
	by, action string
	until      time.Time
}

func readAll(ctx context.Context, b *units.Bus) (*look, error) {
	all, err := b.Services(ctx)
	if err != nil {
		return nil, err
	}
	l := &look{units: make(map[string]*units.Unit, len(all))}
	for _, u := range all {
		l.units[u.Name] = u
	}
	l.armed, err = readArmed(ctx, b)
	return l, err
}

func readArmed(ctx context.Context, b *units.Bus) (map[string]bool, error) {
	l, err := b.Find(ctx, []string{"active"}, []string{"*.socket", "*.timer", "*.path"})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, s := range l {
		out[s.Name] = true
	}
	return out, nil
}

// hold keeps the watch alive until release is called.
func (m *Module) hold() (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users++
	if m.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		m.stop = cancel
		m.k.Go(func(k context.Context) {
			defer context.AfterFunc(k, cancel)()
			m.watch(ctx)
		})
	}
	return func() {
		time.AfterFunc(linger, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.users--; m.users == 0 && m.stop != nil {
				m.stop()
				m.stop, m.now = nil, nil
			}
		})
	}
}

// next returns the present look and a channel that closes with the next one.
func (m *Module) next() (*look, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now, m.changed
}

func (m *Module) set(ctx context.Context, l *look) {
	m.mu.Lock()
	if ctx.Err() != nil { // the watch has ended in the meantime
		m.mu.Unlock()
		return
	}
	old := m.now
	m.ver++
	l.ver = m.ver
	m.now = l
	close(m.changed)
	m.changed = make(chan struct{})
	m.mu.Unlock()
	if l.err == nil {
		if old != nil && old.err == nil {
			m.compare(old, l)
		}
		m.failures(l)
	}
}

// present answers with the watched state, or reads it once.
func (m *Module) present(ctx context.Context) (*look, error) {
	if l, _ := m.next(); l != nil {
		return l, l.err
	}
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	b, err := m.open(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return readAll(ctx, b)
}

// watch follows systemd until nobody needs it any more.
func (m *Module) watch(ctx context.Context) {
	for ctx.Err() == nil {
		err := m.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		m.set(ctx, &look{err: units.Silent(err)})
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func (m *Module) follow(ctx context.Context) error {
	b, err := m.open(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	sig, err := b.Subscribe(ctx) // first, so that nothing is missed
	if err != nil {
		return err
	}
	limited := func(fn func(context.Context) error) error {
		c, cancel := context.WithTimeout(ctx, patient)
		defer cancel()
		return fn(c)
	}
	var cur *look
	if err := limited(func(c context.Context) (err error) { cur, err = readAll(c, b); return err }); err != nil {
		return err
	}
	m.set(ctx, cur)
	dirty, all := map[string]bool{}, false
	var due <-chan time.Time
	alive := time.NewTicker(patient)
	defer alive.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-alive.C: // a manager that hangs sends no signals either
			if err := limited(func(c context.Context) (err error) { _, err = readArmed(c, b); return err }); err != nil {
				return err
			}
			continue
		case s, ok := <-sig:
			if !ok {
				return errors.New("the connection to systemd ended")
			}
			if len(sig) > cap(sig)*3/4 {
				all = true // some may be lost
			}
			name, whole := concerns(s)
			if whole {
				all = true
			} else if name == "" {
				continue
			} else {
				dirty[name] = true
			}
			if due == nil {
				due = time.After(gather)
			}
			continue
		case <-due:
		}
		due = nil
		err := limited(func(c context.Context) error {
			if all || len(dirty) > 100 {
				l, err := readAll(c, b)
				cur = l
				return err
			}
			n := &look{units: maps.Clone(cur.units)}
			var err error
			if n.armed, err = readArmed(c, b); err != nil {
				return err
			}
			for name := range dirty {
				if !strings.HasSuffix(name, ".service") {
					continue
				}
				u, err := b.Get(c, name, false)
				switch {
				case errors.Is(err, units.ErrNoUnit):
					// Not in memory any more. It is off if its file is still
					// there, otherwise it has gone.
					o := n.units[name]
					if o == nil {
						continue
					}
					files, err := b.Files(c, []string{name})
					if err != nil {
						return err
					}
					if f, ok := files[name]; ok {
						n.units[name] = &units.Unit{Name: name, Names: []string{name}, Description: o.Description, Load: o.Load, Active: "inactive", Sub: "dead", File: f.Path, FileState: f.State,
							Type: o.Type, Result: "success", Programs: o.Programs}
					} else {
						delete(n.units, name)
					}
				case err != nil:
					return err
				case u.Load == "not-found":
					delete(n.units, u.Name)
				default:
					n.units[u.Name] = u
				}
			}
			cur = n
			return nil
		})
		if err != nil {
			return err
		}
		clear(dirty)
		all = false
		m.set(ctx, cur)
	}
}

// concerns names the unit that a signal is about, or tells that all may have
// changed.
func concerns(s *dbus.Signal) (name string, all bool) {
	switch s.Name[strings.LastIndexByte(s.Name, '.')+1:] {
	case "PropertiesChanged":
		name = units.UnitOfPath(s.Path)
	case "UnitNew", "UnitRemoved":
		if len(s.Body) > 0 {
			name, _ = s.Body[0].(string)
		}
	case "UnitFilesChanged":
		return "", true
	case "Reloading":
		if len(s.Body) > 0 {
			if on, _ := s.Body[0].(bool); !on {
				return "", true
			}
		}
	}
	for _, x := range []string{".service", ".socket", ".timer", ".path"} {
		if strings.HasSuffix(name, x) {
			return name, false
		}
	}
	return "", false
}

// plan notes that a person has asked for what happens next.
func (m *Module) plan(name, by, action string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plans[name] = plan{by, action, time.Now().Add(planned)}
}

// plannedBy tells who has asked for a change of a service just now.
func (m *Module) plannedBy(name string) (plan, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plans[name]
	if ok && time.Now().After(p.until) {
		delete(m.plans, name)
		ok = false
	}
	return p, ok
}

// stopped: the person wanted it to stop, so its end is no failure, whatever
// code it ended with.
func (m *Module) stopped(name string) bool {
	p, ok := m.plannedBy(name)
	return ok && p.action == "stop"
}

func (m *Module) object(u *units.Unit) core.Object {
	o := core.Object{Kind: "service", ID: u.Name, Name: short(u.Name)}
	if id, _ := m.project(u); id != "" {
		o.Project = id
	}
	return o
}

// told tells which changes of services are worth an event. The system's own
// ones come and go all day.
func (m *Module) told(u *units.Unit) bool {
	v := units.Vital(u, nil, "")
	return u.GroupOf() != units.System || v != "" && v != units.Core || m.object(u).Project != ""
}

// serious tells which failures are for the alerts: also the system's own
// parts, but not the sign-in at a screen that most servers do not have.
func (m *Module) serious(u *units.Unit) bool {
	return m.told(u) || units.Vital(u, nil, "") != "" && u.Known() != "console"
}

func (m *Module) compare(old, now *look) {
	names := maps.Clone(now.units)
	maps.Copy(names, old.units)
	for n := range names {
		a, b := old.units[n], now.units[n]
		from, to := units.Off, units.Off
		if a != nil {
			from = old.state(a)
		}
		u := a
		if b != nil {
			to, u = now.state(b), b
		}
		if from == to {
			continue
		}
		p, asked := m.plannedBy(n)
		if !asked && !m.told(u) {
			continue
		}
		d := core.Data{"from": from, "to": to, "reason": "itself"}
		if asked {
			d["reason"], d["by"], d["action"] = "asked", p.by, p.action
		}
		if to == units.Failed || to == units.Off || to == units.Done {
			d["exitCode"] = u.ExitCode
		}
		if to == units.Failed && m.stopped(n) {
			d["to"] = units.Off // it was meant to end
		}
		m.k.Emit("service.state-changed", m.object(u), d)
	}
}

// failures compares the failed services with the known ones and announces new
// ones.
func (m *Module) failures(l *look) {
	m.failing.Lock()
	defer m.failing.Unlock()
	now := map[string]*units.Unit{}
	for n, u := range l.units {
		if l.state(u) == units.Failed && !units.TellsItself(n) {
			now[n] = u
		}
	}
	m.mu.Lock()
	old, first := m.failed, m.failed == nil
	m.mu.Unlock()
	kept := map[string]*units.Unit{}
	var fresh []*units.Unit
	for n, u := range now {
		_, known := old[n]
		if !known && m.stopped(n) {
			continue
		}
		kept[n] = u
		if !known && !first {
			fresh = append(fresh, u)
		}
	}
	// One that ended on wish stays quiet also when the wish is long ago.
	m.mu.Lock()
	for n := range now {
		if _, ok := kept[n]; !ok {
			m.quiet[n] = now[n].Ended
		}
	}
	for n, at := range m.quiet {
		if u, ok := now[n]; !ok || !u.Ended.Equal(at) {
			delete(m.quiet, n)
		} else {
			delete(kept, n)
			fresh = slices.DeleteFunc(fresh, func(x *units.Unit) bool { return x.Name == n })
		}
	}
	m.failed = kept
	m.failedAt = time.Now()
	m.mu.Unlock()
	for _, u := range fresh {
		by := ""
		if p, ok := m.plannedBy(u.Name); ok {
			by = p.by
		}
		m.note(u.Name, "failed", diagnose(u, nil).ID, by)
		d := core.Data{"exitCode": u.ExitCode, "signal": u.ExitSignal, "cause": u.Result, "restarts": u.Restarts, "times": m.times(u.Name)}
		if p, ok := m.plannedBy(u.Name); ok {
			d["by"] = p.by
		}
		m.k.Emit("service.failed", m.object(u), d)
	}
}

// glance looks for failed services while nobody watches.
func (m *Module) glance(ctx context.Context) {
	if l, _ := m.next(); l != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	err := func() error {
		b, err := m.open(ctx)
		if err != nil {
			return err
		}
		defer b.Close()
		names, err := b.Find(ctx, []string{"failed"}, []string{"*.service"})
		if err != nil {
			return err
		}
		l := &look{units: map[string]*units.Unit{}}
		for _, s := range names {
			u, err := b.Get(ctx, s.Name, false)
			if errors.Is(err, units.ErrNoUnit) {
				continue
			}
			if err != nil {
				return err
			}
			l.units[u.Name] = u
		}
		m.failures(l)
		return nil
	}()
	if f := new(fault.Fault); err != nil && ctx.Err() == nil && !(errors.As(err, &f) && f.Code == "UNSUPPORTED") {
		m.k.Log.Warn("the services could not be read", "err", err)
	}
}
