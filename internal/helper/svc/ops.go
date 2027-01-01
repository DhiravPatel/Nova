// Package svc holds the actions on services of the closed list of the
// Privileged Helper (chapter 3.5 of the specification): start, stop, restart
// or reload a service that exists, vital ones only with the safety timer;
// switch its start on or off; write an addition beside its definition; create
// and remove services with NOVA's mark; load changed definitions; restart the
// machine or switch it off.
//
// Every request is examined here again, whatever Core has said: the name must
// belong to an existing unit, aliases are resolved, and everything that stops
// together with it is looked at.
package svc

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
)

type actor struct {
	keep  *safety.Keeper
	list  string // the file with the chosen protection
	self  string // NOVA's own program
	mu    sync.Mutex
	after time.Duration // how long a restarted vital service is looked at
	watch time.Duration // how long a service is watched after a change of its settings

	writing sync.Mutex // one change of definitions at a time
	locks   []string   // of the package manager
	last    func(ctx context.Context, action string) error
}

// Register adds the operations.
func Register(r *ops.Registry) {
	register(r, safety.Here(), filepath.Join(paths.FromEnv().State, "helper", "protected.json"), last)
}

// RegisterFor does the same with another keeper and another list, for tests.
// The machine is never restarted by it: power is told instead.
func RegisterFor(r *ops.Registry, k *safety.Keeper, list string, power ...func(action string)) {
	register(r, k, list, func(_ context.Context, action string) error {
		for _, f := range power {
			f(action)
		}
		return nil
	})
}

func register(r *ops.Registry, k *safety.Keeper, list string, last func(context.Context, string) error) {
	self, _ := os.Executable()
	(&actor{keep: k, list: list, self: self, after: time.Second, watch: 30 * time.Second, locks: packageLocks, last: last}).register(r)
}

func (a *actor) register(r *ops.Registry) {
	ops.Handle(r, "svc.control", func(c *ops.Call, in Control) (Done, error) { return a.control(c, in) })
	ops.Handle(r, "svc.restart-vital", func(c *ops.Call, in Vital) (safety.Change, error) { return a.vital(c, c.Claims.Person, in) })
	ops.Handle(r, "svc.protected", func(*ops.Call, struct{}) ([]string, error) { return a.chosen() })
	ops.Handle(r, "svc.protect", func(c *ops.Call, in Protect) ([]string, error) { return a.protect(c, in) })
	ops.Handle(r, "safety.list", func(*ops.Call, struct{}) ([]safety.Change, error) {
		l, err := a.keep.List()
		for i := range l {
			l[i] = l[i].Public()
		}
		if len(l) > 0 {
			err = nil // a damaged record must not hide a change that waits; the next change reports it
		}
		return l, err
	})
	ops.Handle(r, "svc.enable", func(c *ops.Call, in Enable) (Enabled, error) { return a.enable(c, in) })
	ops.Handle(r, "svc.load", func(c *ops.Call, _ struct{}) (struct{}, error) { return struct{}{}, reload(c) })
	ops.Handle(r, "svc.addition", func(c *ops.Call, in Named) (Addition, error) { return a.addition(c, in.Unit) })
	ops.Handle(r, "svc.write", func(c *ops.Call, in Write) (Written, error) { return a.change(c, c.Claims.Person, in) })
	ops.Handle(r, "svc.clock", func(c *ops.Call, in Clock) (Written, error) { return a.clock(c, c.Claims.Person, in) })
	ops.Handle(r, "svc.create", func(c *ops.Call, in Create) (Created, error) { return a.create(c, in) })
	ops.Handle(r, "svc.remove", func(c *ops.Call, in Named) (struct{}, error) { return struct{}{}, a.remove(c, in.Unit) })
	ops.Handle(r, "svc.power", func(c *ops.Call, in Power) (Powered, error) { return a.power(c, in) })
	type which struct {
		ID string `json:"id"`
	}
	ops.Handle(r, "safety.confirm", func(c *ops.Call, in which) (safety.Change, error) {
		x, err := a.keep.Confirm(c, in.ID, c.Claims.Person)
		return x.Public(), err
	})
	ops.Handle(r, "safety.return", func(c *ops.Call, in which) (safety.Change, error) {
		x, err := a.keep.Return(c, in.ID, c.Claims.Person, "person")
		return x.Public(), err
	})
}

// Control asks for one action.
type Control struct {
	Unit   string `json:"unit"`
	Action string `json:"action"`
	// Also are triggers of the unit (a socket, a timer) that are stopped too.
	Also []string `json:"also,omitempty"`
}

// Done tells what systemd did.
type Done struct {
	Unit   string `json:"unit"`   // the real name
	Result string `json:"result"` // done, failed, timeout, canceled, dependency, ...
	Tested bool   `json:"tested"` // its settings were tested before
	Reset  bool   `json:"reset"`  // it had failed; its count of starts begins anew
}

// Vital asks for a restart with the safety timer.
type Vital struct {
	Unit    string `json:"unit"`
	Action  string `json:"action"` // restart or reload
	Minutes int    `json:"minutes"`
}

type Protect struct {
	Unit string `json:"unit"`
	On   bool   `json:"on"`
}

var methods = map[string]string{"start": "StartUnit", "stop": "StopUnit", "restart": "RestartUnit", "reload": "ReloadUnit"}

// Refused explains why a protected service is left alone.
func Refused(class, what string) *fault.Fault {
	f := fault.Spec("SVC-02-E3").With("class", class).With("unit", what)
	switch class {
	case units.SSH:
	case units.Network:
		f.Message = "Changing " + what + " could cut this server off from the network."
	case units.Names:
		f.Message = "Without " + what + " this server finds no other server by its name."
	case units.Time:
		f.Message = "Without " + what + " the clock of this server goes wrong, and sign-ins and certificates fail."
	case units.Chosen:
		f.Message = what + " is protected on this server."
	default: // core, nova
		f.Message = what + " is a part that everything else rests on. NOVA does not change it."
		f.Next = "Restart the whole server if this part has to start again."
	}
	return f
}

func gone(err error) error {
	if errors.Is(err, units.ErrNoUnit) {
		return fault.New(404, "SVC-GONE", "This service does not exist on this server.", "Look at the list again.")
	}
	return units.Silent(err)
}

// examine finds the unit and everything that an action on it concerns.
func (a *actor) examine(ctx context.Context, b *units.Bus, name, action string) (*units.Unit, units.Effect, error) {
	var none units.Effect
	if methods[action] == "" {
		return nil, none, fault.Invalid("action", "Choose start, stop, restart or reload.")
	}
	u, err := b.Resolve(ctx, name)
	if err != nil {
		return nil, none, gone(err)
	}
	if u.Load != "loaded" {
		return nil, none, fault.New(409, "SVC-NOT-USABLE", "The definition of this service cannot be used: it is "+u.Load+".", "Open its definition and correct it.").With("load", u.Load)
	}
	chosen, err := a.chosen()
	if err != nil {
		return nil, none, err
	}
	l := b.Lookup(ctx)
	e := units.EffectOf(u, action, l.Unit, units.Judged(l.Unit, func(x *units.Unit) string { return a.class(x, chosen) }))
	if l.Err != nil {
		return nil, none, units.Silent(l.Err)
	}
	if e.Machine {
		return nil, none, fault.New(409, "SVC-MACHINE", "This would stop or restart the whole server.", "Use the actions for the server itself.")
	}
	return u, e, nil
}

func (a *actor) class(u *units.Unit, chosen []string) string {
	if c := units.Vital(u, units.Inside(u), a.self); c != "" {
		return c
	}
	if slices.Contains(chosen, u.Name) || slices.ContainsFunc(u.Names, func(n string) bool { return slices.Contains(chosen, n) }) {
		return units.Chosen
	}
	return ""
}

func (a *actor) control(ctx context.Context, in Control) (Done, error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return Done{}, err
	}
	defer b.Close()
	u, e, err := a.examine(ctx, b, in.Unit, in.Action)
	if err != nil {
		return Done{}, err
	}
	out := Done{Unit: u.Name}
	// Starting a service that is off takes nothing away, except for parts of
	// the network: a firewall that starts can close every way in.
	if e.Class != "" && (in.Action != "start" || units.Never(e.Class) || e.Class == units.Network || e.By != u.Name) {
		return out, Refused(e.Class, e.By)
	}
	if len(in.Also) > 0 && in.Action != "stop" {
		return out, fault.Invalid("also", "Triggers can only be stopped together with the service.")
	}
	for _, n := range in.Also {
		if !slices.Contains(u.TriggeredBy, n) {
			return out, fault.Invalid("also", "Choose only triggers of this service.")
		}
		if _, e, err := a.examine(ctx, b, n, "stop"); err != nil {
			return out, err
		} else if e.Class != "" {
			return out, Refused(e.Class, e.By)
		}
	}
	if in.Action == "reload" && !u.CanReload {
		return out, fault.New(409, "SVC-NO-RELOAD", "This service cannot read its settings while it runs.", "Restart it.")
	}
	if in.Action != "stop" {
		if out.Tested, err = check(ctx, b, u); err != nil {
			return out, err
		}
	}
	for _, n := range in.Also { // first, or they would wake it again
		if _, err := b.Act(ctx, "StopUnit", n); err != nil {
			return out, gone(err)
		}
	}
	if u.Active == "failed" && (in.Action == "start" || in.Action == "restart") {
		out.Reset = true
		if err := b.ResetFailed(ctx, u.Name); err != nil && !units.Missing(err) {
			return out, gone(err)
		}
	}
	out.Result, err = b.Act(ctx, methods[in.Action], u.Name)
	return out, gone(err)
}

// vital restarts a service on which the ways in depend. Before that, the
// return is on the disk and the timer runs.
func (a *actor) vital(ctx context.Context, person string, in Vital) (safety.Change, error) {
	var none safety.Change
	if in.Action != "restart" && in.Action != "reload" {
		return none, fault.Invalid("action", "Choose restart or reload. Stopping a vital service is not offered.")
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return none, err
	}
	defer b.Close()
	u, e, err := a.examine(ctx, b, in.Unit, in.Action)
	if err != nil {
		return none, err
	}
	switch {
	case e.Class == "":
		return none, fault.New(409, "SVC-NOT-VITAL", "This service is not protected.", "Restart it in the usual way.")
	case units.Never(e.Class):
		return none, Refused(e.Class, e.By)
	case u.Active != "active":
		return none, fault.New(409, "SVC-NOT-RUNNING", "This service does not run, so there is no state to return to.", "Start it.")
	case in.Action == "reload" && !u.CanReload:
		return none, fault.New(409, "SVC-NO-RELOAD", "This service cannot read its settings while it runs.", "Restart it.")
	}
	if _, err := check(ctx, b, u); err != nil {
		return none, err
	}
	steps := []safety.Step{safety.Runs(u.Name)}
	for _, n := range e.Others {
		steps = append(steps, safety.Runs(n))
	}
	c, err := a.keep.Begin(ctx, safety.Change{What: "service." + in.Action, Object: u.Name, Person: person, After: time.Duration(in.Minutes) * time.Minute, Steps: steps})
	if err != nil {
		return none, err
	}
	// From here on the caller may be gone: the network itself may restart.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Second)
	defer cancel()
	res, err := b.Act(ctx, methods[in.Action], u.Name)
	if err == nil && res == "done" {
		time.Sleep(a.after) // some die right after they were ready
		var now *units.Unit
		if now, err = b.Get(ctx, u.Name, false); err == nil && now.Active != "active" {
			res = "failed"
		}
	}
	if err != nil || res != "done" {
		x, back := a.keep.Return(ctx, c.ID, "", "failed")
		f := fault.New(409, "SVC-VITAL-FAILED", u.Name+" did not come back after the "+in.Action+", so the old state was restored at once.", "Look at its log before you try again.").With("id", c.ID)
		if back != nil || x.State == safety.Broken {
			f = fault.New(500, "SVC-VITAL-BROKEN", u.Name+" did not come back, and restoring it failed.", "Do not close your present connections. Open the provider's console.").With("id", c.ID)
		}
		return x.Public(), f.WithDetail(strings.TrimSpace(res + " " + text(err, back)))
	}
	c, err = a.keep.Took(c.ID)
	return c.Public(), err
}

func text(l ...error) string {
	if err := errors.Join(l...); err != nil {
		return err.Error()
	}
	return ""
}

// Named is a request about one unit.
type Named struct {
	Unit string `json:"unit"`
}

func (a *actor) chosen() ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readChosen()
}

func (a *actor) readChosen() ([]string, error) {
	b, err := os.ReadFile(a.list)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	l := []string{}
	return l, json.Unmarshal(b, &l)
}

const mostChosen = 200

// protect extends the list of vital services. What is vital by nature cannot
// be taken off.
func (a *actor) protect(ctx context.Context, in Protect) ([]string, error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	a.mu.Lock()
	defer a.mu.Unlock()
	l, err := a.readChosen()
	if err != nil {
		return nil, err
	}
	u, err := b.Resolve(ctx, in.Unit)
	name := in.Unit
	switch {
	case err == nil:
		name = u.Name
	case in.On || !errors.Is(err, units.ErrNoUnit): // one that was removed can still leave the list
		return nil, gone(err)
	}
	i := slices.Index(l, name)
	if !in.On {
		if i < 0 {
			return nil, fault.New(409, "SVC-MINIMUM", "This service belongs to the ones that are always protected.", "The protection can be extended, but not reduced below them.")
		}
		l = slices.Delete(l, i, i+1)
	} else if i < 0 {
		if len(l) >= mostChosen {
			return nil, fault.New(409, "SVC-TOO-MANY", "Too many services are protected.", "Take one off first.")
		}
		if units.Vital(u, units.Inside(u), a.self) != "" {
			return l, nil // protected by nature
		}
		l = append(l, name)
		slices.Sort(l)
	}
	return l, a.write(l)
}

func (a *actor) write(l []string) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.list), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(a.list), ".protected-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.list)
}
