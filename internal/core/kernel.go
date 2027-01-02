// Package core decides. It knows people, rights, records and rules, and hands
// signed tickets to the parts that act. It never opens a network port and
// never acts as another account.
package core

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// testingMode turns mistakes of programmers into panics. Set by coretest.
var testingMode atomic.Bool

func SetTesting() { testingMode.Store(true) }

type entry struct {
	Action
	run    func(*Ctx, []byte, *rpc.Stream) (any, error)
	object func([]byte) (Object, error)
	input  reflect.Type
	output reflect.Type // nil for a stream
}

// Allowance is what is left of the requests of a program (API-05).
type Allowance struct {
	Limit int `json:"limit"` // in a minute
	Left  int `json:"left"`
	Reset int `json:"reset"` // seconds until everything is free again
}

type Kernel struct {
	Log      *slog.Logger
	Dirs     paths.Dirs
	Version  string
	Records  *Store // identities, settings, audit, modules
	Volatile *Store // events, jobs, measurements: may be lost
	Audit    *Audit
	Events   *Events
	Settings *Settings
	Jobs     *Jobs
	IDs      Identities
	// Closed names features that a signed warning about a hole has closed for
	// now (UPD-04). It is set before the start and may be nil.
	Closed func(feature string) error
	// Switched refuses the actions of modules that a person has switched off or
	// to looking only (SET-06). It is set before the start and may be nil.
	Switched func(*Action) error
	// Doors refuses addresses before anything else is looked at. Safe mode
	// uses it (UPD-06). It is set before the start and may be nil.
	Doors func(Meta) error
	parts partition
	// Programs is asked before every wish of an access token and counts it
	// (API-05). done is called when the wish is over. It is set before the
	// start and may be nil.
	Programs func(c *Ctx) (done func(), a *Allowance, err error)

	issuer *ticket.Issuer
	dials  Dials

	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
	ready   chan struct{} // closed when every module has started
	onStart []func(context.Context) error
	onEnd   []func(session string)
	onClose []func() error

	actions  map[string]*entry
	internal map[string]func(context.Context, []byte, *rpc.Stream) (any, error)
	evPerm   map[string]string
	evSee    map[string]func(*Person, Event) bool
	places   map[string]Locator // by kind of object
	lists    map[string]func(context.Context) []Object
	works    []Work
	reach    map[string]Reach // by action
	retired  map[string]Ending

	idem     idemCache
	single   keyLock
	provided provided

	smu     sync.Mutex
	streams map[*openStream]struct{}
	looks   map[string]time.Time // refused looks that are in the audit log already
}

type openStream struct {
	session, person string
	e               *entry
	input           []byte
	shown           bool // in the page, see LockSession
	live            *atomic.Pointer[[]Grant]
	who             *Person
	cancel          context.CancelCauseFunc
	timer           *time.Timer // the next end of a right

	mu    sync.Mutex
	needs []need // what the action asked for with While
}

// Dials tells how the other parts are reached.
type Dials struct {
	Worker func(account string) rpc.Dialer
	Helper rpc.Dialer
	Broker rpc.Dialer
}

type Options struct {
	Dirs    paths.Dirs
	Log     *slog.Logger
	Version string
	Key     ed25519.PrivateKey
	Dials   Dials
}

func New(ctx context.Context, o Options) (*Kernel, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	rec, err := OpenStore(o.Dirs.Records())
	if err != nil {
		return nil, err
	}
	// Events and measurements may be lost; the records may not.
	vol, err := OpenSpare(o.Dirs.EventsDB(), o.Log)
	if err != nil {
		rec.Close()
		return nil, err
	}
	k := &Kernel{Log: o.Log, Dirs: o.Dirs, Version: o.Version, Records: rec, Volatile: vol,
		issuer: ticket.NewIssuer(o.Key), dials: o.Dials,
		actions: map[string]*entry{}, internal: map[string]func(context.Context, []byte, *rpc.Stream) (any, error){},
		evPerm: map[string]string{}, evSee: map[string]func(*Person, Event) bool{}, places: map[string]Locator{}, lists: map[string]func(context.Context) []Object{}, streams: map[*openStream]struct{}{}}
	k.ctx, k.cancel = context.WithCancel(ctx)
	k.ready = make(chan struct{})
	k.Audit = OpenAudit(rec, o.Dirs.MasterKey())
	k.Events = &Events{s: vol, log: o.Log, watchers: map[chan struct{}]struct{}{}}
	k.Settings = &Settings{s: rec, defs: map[string]*SettingDef{}, vals: map[string]any{}}
	k.Jobs = newJobs(k)
	err = errors.Join(vol.Migrate(ctx, "marks", markSteps), rec.Migrate(ctx, "audit", auditSteps), rec.Migrate(ctx, "settings", settingSteps),
		vol.Migrate(ctx, "events", eventSteps), vol.Migrate(ctx, "jobs", jobSteps))
	if err != nil {
		k.Close()
		return nil, err
	}
	k.registerOwn()
	return k, nil
}

// Migrate adds tables of a module to the records.
func (k *Kernel) Migrate(module string, steps []string) error {
	return k.Records.Migrate(k.ctx, module, steps)
}

// MigrateVolatile adds tables whose loss does no harm, such as measurements.
func (k *Kernel) MigrateVolatile(module string, steps []string) error {
	return k.Volatile.Migrate(k.ctx, module, steps)
}

func (k *Kernel) DB() *sql.DB { return k.Records.Read() }
func (k *Kernel) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	return k.Records.Tx(ctx, fn)
}

func (k *Kernel) Setting(d SettingDef) error { return k.Settings.define(d) }

// EventsNeed names the permission that lets people see the events of a
// module. Without it, only the acting person sees them.
func (k *Kernel) EventsNeed(module, permission string) { k.evPerm[module] = permission }

// EventsSee narrows EventsNeed further: fn decides for each person and event,
// for modules whose objects belong to projects that not everybody sees.
func (k *Kernel) EventsSee(module string, fn func(*Person, Event) bool) { k.evSee[module] = fn }

// On runs fn for every matching event, one after the other. fn must cope with
// an event that arrives twice.
func (k *Kernel) On(pattern string, fn func(context.Context, Event)) {
	k.Events.on(k.ctx, &k.wg, k.ready, pattern, k.parts.handler(fn))
}

// Emit announces an event without a person.
func (k *Kernel) Emit(name string, o Object, d Data) {
	k.Events.emit(k.ctx, Event{Name: name, Object: o, Data: d})
}

// EmitTo announces an event that only one person may see.
func (k *Kernel) EmitTo(person, name string, o Object, d Data) {
	k.Events.emit(k.ctx, Event{Name: name, Object: o, Data: d, Person: person})
}

// OnStart runs when all modules are registered.
func (k *Kernel) OnStart(fn func(context.Context) error) {
	k.onStart = append(k.onStart, k.start(fn))
}

// waitReady holds background work back until every module has started, so that
// no module is used while it is still being set up. False means that the
// kernel ends.
func (k *Kernel) waitReady() bool {
	select {
	case <-k.ready:
		return true
	case <-k.ctx.Done():
		return false
	}
}

// Go runs background work until the kernel ends. It begins when all modules
// have started; a function for OnStart must not wait for it.
func (k *Kernel) Go(fn func(context.Context)) {
	fn = k.parts.work(fn)
	k.wg.Go(func() {
		defer func() {
			if v := recover(); v != nil {
				k.Log.Error("background work failed", "panic", v)
			}
		}()
		if k.waitReady() {
			fn(k.ctx)
		}
	})
}

// Every runs fn at an interval until the kernel ends.
func (k *Kernel) Every(d time.Duration, fn func(context.Context)) {
	k.Go(func(ctx context.Context) {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				func() {
					defer func() {
						if v := recover(); v != nil {
							k.Log.Error("repeated work failed", "panic", v)
						}
					}()
					fn(ctx)
				}()
			}
		}
	})
}

// Start loads the settings, looks after unfinished jobs and begins.
func (k *Kernel) Start() error {
	if k.IDs == nil {
		return errors.New("core: no module provides identities")
	}
	if err := k.Settings.load(k.ctx); err != nil {
		return err
	}
	if err := k.Jobs.recover(k.ctx); err != nil {
		return err
	}
	k.started = true
	for _, fn := range k.onStart {
		if err := fn(k.ctx); err != nil {
			return err
		}
	}
	k.Every(10*time.Minute, func(ctx context.Context) {
		if err := errors.Join(k.Events.clean(ctx), k.Jobs.clean(ctx), k.cleanMarks(ctx)); err != nil {
			k.Log.Warn("cleaning failed", "err", err)
		}
	})
	close(k.ready)
	return nil
}

// OnClose runs fn when all background work is over, for files that a module
// keeps open.
func (k *Kernel) OnClose(fn func() error) { k.onClose = append(k.onClose, fn) }

func (k *Kernel) Close() error {
	k.cancel()
	k.wg.Wait()
	errs := []error{}
	for _, fn := range k.onClose {
		errs = append(errs, fn())
	}
	return joinErr(append(errs, k.Records.Close(), k.Volatile.Close())...)
}

// Streams tells whether the action keeps a stream open.
func (a Action) Streams() bool { return a.stream }

// Actions lists what is registered, for tests, help and the interface for
// programs.
func (k *Kernel) Actions() []Action {
	out := make([]Action, 0, len(k.actions))
	for _, e := range k.actions {
		out = append(out, e.Action)
	}
	slices.SortFunc(out, func(a, b Action) int {
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return out
}

// Inputs gives the form of every input, for tests that go through all actions.
func (k *Kernel) Inputs() map[string]reflect.Type {
	out := make(map[string]reflect.Type, len(k.actions))
	for n, e := range k.actions {
		out[n] = e.input
	}
	return out
}

// Outputs gives the form of every answer. Streams are left out.
func (k *Kernel) Outputs() map[string]reflect.Type {
	out := make(map[string]reflect.Type, len(k.actions))
	for n, e := range k.actions {
		if e.output != nil {
			out[n] = e.output
		}
	}
	return out
}

// Retire names an action that existed once, so that an old program learns what
// took its place (API-07-E1).
func (k *Kernel) Retire(name string, e Ending) {
	if k.retired == nil {
		k.retired = map[string]Ending{}
	}
	k.retired[name] = e
}

// Retired lists the functions that existed once.
func (k *Kernel) Retired() map[string]Ending { return maps.Clone(k.retired) }

func errRetired(e Ending) *fault.Fault {
	f := fault.New(410, "API-07-E1", "This function ended with version "+e.Version+".", "Look at the reference of the interface.")
	if e.Use != "" {
		f.Message += " Use “" + e.Use + "” instead."
		f = f.With("use", e.Use)
	}
	return f
}

func (k *Kernel) add(a Action, e *entry) {
	if k.started {
		panic("actions are registered before the start: " + a.Name)
	}
	if _, dup := k.actions[a.Name]; dup {
		panic("action registered twice: " + a.Name)
	}
	f, ok := catalog.Features[a.Feature]
	if !ok {
		panic("action " + a.Name + " names no feature of the specification: " + a.Feature)
	}
	if a.Permission == "" {
		if len(f.Permissions) == 0 {
			panic("action " + a.Name + ": the feature has no permission, name one (core.SignedIn, ...)")
		}
		a.Permission = f.Permissions[0]
	}
	if _, ok := catalog.Permissions[a.Permission]; !ok && a.Permission[0] != '*' {
		panic("action " + a.Name + ": unknown permission " + a.Permission)
	}
	if a.Risk == 0 {
		if a.Risk = riskNames[f.Risk]; a.Risk == 0 {
			panic("action " + a.Name + ": the feature has no risk class")
		}
	}
	if a.Fresh == FromFeature {
		a.Fresh = No
		if (f.Fresh && a.Risk >= Disrupt) || a.Risk >= Destroy {
			a.Fresh = Yes
		}
	}
	if a.Timeout == 0 {
		a.Timeout = 30 * time.Second
	}
	e.Action = a
	k.actions[a.Name] = e
}

func objectOf[In any](raw []byte) (Object, error) {
	var in In
	if err := ops.Decode(raw, &in); err != nil {
		return Object{}, err
	}
	if t, ok := any(in).(Targeted); ok {
		return t.Object(), nil
	}
	if t, ok := any(&in).(Targeted); ok {
		return t.Object(), nil
	}
	return Object{}, nil
}

// Handle registers a wish with one answer.
func Handle[In, Out any](k *Kernel, a Action, fn func(*Ctx, In) (Out, error)) {
	k.add(a, &entry{input: reflect.TypeFor[In](), output: reflect.TypeFor[Out](), object: objectOf[In], run: func(c *Ctx, raw []byte, _ *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(raw, &in); err != nil {
			return nil, err
		}
		return fn(c, in)
	}})
}

// Stream registers a wish that keeps a stream open. Its context ends when the
// browser leaves, the session ends or the right is withdrawn.
func Stream[In any](k *Kernel, a Action, fn func(*Ctx, In, *rpc.Stream) error) {
	a.stream = true
	k.add(a, &entry{input: reflect.TypeFor[In](), object: objectOf[In], run: func(c *Ctx, raw []byte, s *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(raw, &in); err != nil {
			return nil, err
		}
		return nil, fn(c, in, s)
	}})
}

// Internal registers a question that only NOVA's own web parts may ask. It is
// never reachable from a browser.
func Internal[In, Out any](k *Kernel, name string, fn func(context.Context, In) (Out, error)) {
	k.addInternal(name, func(ctx context.Context, raw []byte, _ *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(raw, &in); err != nil {
			return nil, err
		}
		return fn(ctx, in)
	})
}

// InternalStream is Internal with an open stream. Its context ends when the
// other part goes away.
func InternalStream[In any](k *Kernel, name string, fn func(context.Context, In, *rpc.Stream) error) {
	k.addInternal(name, func(ctx context.Context, raw []byte, s *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(raw, &in); err != nil {
			return nil, err
		}
		return nil, fn(ctx, in, s)
	})
}

func (k *Kernel) addInternal(name string, fn func(context.Context, []byte, *rpc.Stream) (any, error)) {
	if _, dup := k.internal[name]; dup {
		panic("internal question registered twice: " + name)
	}
	k.internal[name] = fn
}

// Wish is what the Front Door passes on.
type Wish struct {
	Token   string          `json:"token,omitempty"`
	Action  string          `json:"action"`
	Input   json.RawMessage `json:"input,omitempty"`
	Confirm Confirm         `json:"confirm"`
	Idem    string          `json:"idem,omitempty"`
	After   *int64          `json:"after,omitempty"`
	Meta    Meta            `json:"meta"`

	local bool // root on the server, confirmed by the kernel of the system
}

// Names of the questions on Core's socket.
const (
	OpWish     = "wish"
	OpStream   = "stream"
	OpInternal = "internal." // + name
	OpLocal    = "local"     // nova ctl
)

// Handler answers the socket of Core. web is the account of the Front Door.
func (k *Kernel) Handler(web uint32) rpc.Handler {
	return func(ctx context.Context, p rpc.Peer, req rpc.Request, s *rpc.Stream) (any, error) {
		local := req.Op == OpLocal
		if local && p.UID != 0 && !(k.Dirs.Dev && p.UID == web) {
			return nil, fault.New(403, "ROOT-ONLY", "This works only with root rights on the server itself.", "Run it again with sudo.")
		}
		if !local && p.UID != web {
			return nil, fault.New(403, "FOREIGN-CALLER", "Only NOVA's own parts may ask this.", "Use the interface in the browser.")
		}
		if n, ok := cutPrefix(req.Op, OpInternal); ok {
			fn := k.internal[n]
			if fn == nil {
				return nil, fault.NotFound()
			}
			if m, _, ok := strings.Cut(n, "."); ok && k.Closed != nil {
				if err := k.Closed(strings.ToUpper(m)); err != nil {
					return nil, err
				}
			}
			if m, _, ok := strings.Cut(n, "."); ok && k.Switched != nil {
				if err := k.Switched(&Action{Name: n, Feature: strings.ToUpper(m), Permission: Public}); err != nil {
					return nil, err
				}
			}
			return fn(ctx, req.Params, s)
		}
		var w Wish
		if err := ops.Decode(req.Params, &w); err != nil {
			return nil, err
		}
		w.local = local
		switch req.Op {
		case OpWish, OpLocal:
			res, c, err := k.do(ctx, w)
			if err != nil {
				return nil, err
			}
			return Reply{Data: res, Session: c.newSession, Clear: c.clear, Device: c.device, Allowance: c.allowance, Ends: c.Action.Ends}, nil
		case OpStream:
			return nil, k.DoStream(ctx, w, s)
		}
		return nil, fault.NotFound()
	}
}

func cutPrefix(s, p string) (string, bool) {
	if len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):], true
	}
	return "", false
}

// admit goes through the gates in the order of chapter 2.4.
func (k *Kernel) admit(ctx context.Context, w *Wish, stream bool) (*entry, *Ctx, error) {
	e := k.actions[w.Action]
	if x, gone := k.retired[w.Action]; gone && e == nil {
		return nil, nil, errRetired(x)
	}
	if e == nil || e.stream != stream || (e.Permission == Local) != w.local {
		return nil, nil, fault.NotFound()
	}
	if k.Doors != nil && !w.local {
		if err := k.Doors(w.Meta); err != nil {
			return nil, nil, err
		}
	}
	c := &Ctx{Context: ctx, K: k, Meta: w.Meta, Action: e.Action, After: w.After, token: w.Token, auditID: NewID(), begun: time.Now()}
	if e.Permission != Public && e.Permission != Local {
		s, p, err := k.IDs.Authenticate(ctx, w.Token, w.Meta)
		if err != nil {
			return nil, nil, err
		}
		c.Session, c.Person = s, p
		if s.Locked && !e.WhenLocked {
			return nil, nil, ErrLocked
		}
		if s.Display && e.Risk > View && !e.WhenLocked {
			return nil, nil, errDisplay
		}
		if s.Program {
			// Counting comes first, so that refused wishes count as well.
			if k.Programs != nil {
				if c.done, c.allowance, err = k.Programs(c); err != nil {
					return nil, nil, err
				}
			}
			if err := c.reaches(e); err != nil {
				c.over()
				return nil, nil, err
			}
		}
	} else if w.Meta.Program && !e.ForPrograms() {
		return nil, nil, errNotForPrograms(&e.Action)
	}
	e, c, err := k.examine(ctx, w, e, c)
	if err != nil && c != nil {
		c.over()
	}
	if err != nil {
		return nil, nil, err
	}
	return e, c, nil
}

// reaches decides what a token can use at all, before its rights are looked at.
func (c *Ctx) reaches(e *entry) error {
	if !e.ForPrograms() {
		return errNotForPrograms(&e.Action)
	}
	if e.Permission == SignedIn && e.Programs != Yes && !slices.ContainsFunc(c.Person.Limit, func(g Grant) bool { return g.Permission == SignedIn }) {
		return fault.Forbidden(SignedIn).With("action", e.Name)
	}
	return nil
}

func errNotForPrograms(a *Action) *fault.Fault {
	return fault.New(403, "NOT-FOR-PROGRAMS", "Programs cannot do this.", "Do it in the browser.").With("action", a.Name)
}

// ErrLocked is the answer to a browser whose screen is locked (IAM-07).
var ErrLocked = fault.New(423, "LOCKED", "The screen is locked.", "Unlock it with your passkey or a code.")

var errDisplay = fault.New(403, "DISPLAY", "This browser only shows things and can change nothing.", "Sign out and sign in again to work here.")

// examine is the second half of admit.
func (k *Kernel) examine(ctx context.Context, w *Wish, e *entry, c *Ctx) (*entry, *Ctx, error) {
	o, err := e.object(w.Input)
	if err != nil {
		return nil, c, err
	}
	c.Target = o
	if c.Person != nil {
		d, err := k.within(ctx, c.Person, e, w.Input, c.begun)
		if err != nil {
			return nil, c, err
		}
		if !d.Allowed {
			if e.Risk > View || k.refusedLook(c) {
				_ = k.audit(c, "refused", Data{"permission": e.Permission, "rule": d.Rule})
			}
			return nil, c, k.refuse(c.Person, e, d, c.begun)
		}
	}
	if k.Closed != nil {
		if err := k.Closed(e.Feature); err != nil {
			return nil, c, err
		}
	}
	if k.Switched != nil {
		if err := k.Switched(&e.Action); err != nil {
			return nil, c, err
		}
	}
	if c.Person != nil && !e.NoConfirm && e.Risk >= Disrupt && o.Name == "" && reflect.PointerTo(e.input).Implements(reflect.TypeFor[Targeted]()) {
		// A question about nothing could never be answered with yes.
		return nil, c, fault.New(422, "INVALID", "The request does not say what it is about.", "Choose it again.")
	}
	if c.Person != nil && !e.NoConfirm && e.Risk >= Disrupt && w.Confirm.Object != o.Name {
		return nil, c, errConfirm(&e.Action, o)
	}
	if c.Person != nil && !e.NoConfirm && e.Risk >= Disrupt && o.Name == "" && w.Confirm.Object == "" {
		// An action without a name for its target still needs a yes.
		if testingMode.Load() {
			panic("action " + e.Name + " is " + e.Risk.String() + " but its input names no object")
		}
		return nil, c, errConfirm(&e.Action, o)
	}
	if c.Person != nil && e.Fresh == Yes && !c.Session.confirmed(e.Action) {
		return nil, c, errIdentity(&e.Action)
	}
	return e, c, nil
}

func (k *Kernel) audit(c *Ctx, phase string, d Data) error {
	e := AuditEntry{ID: c.auditID, Phase: phase, Action: c.Action.Name, Feature: c.Action.Feature, Risk: c.Action.Risk.String(), Object: c.Target}
	if c.Meta.IP.IsValid() {
		e.IP = c.Meta.IP.String()
	}
	switch {
	case c.Person != nil:
		e.Person, e.PersonName = c.Person.ID, c.Person.Name
	case c.Action.Permission == Local:
		e.PersonName = "root on the server"
	}
	if c.Session != nil {
		e.Session = c.Session.ID
	}
	if c.Person != nil && c.Person.Program != nil {
		// What a program does stands under its name and the one of its person.
		if d = maps.Clone(d); d == nil {
			d = Data{}
		}
		d["program"], d["programId"] = c.Person.Program.Name, c.Person.Program.ID
		if way := c.Meta.Way(); way != "" {
			d["way"] = way
		}
	}
	if c.Person != nil {
		// Everything that happens with raised rights stands under their reason.
		if g := c.Person.Raised(c.moment()); g != nil {
			d = maps.Clone(d)
			if d == nil {
				d = Data{}
			}
			d["raised"], d["raisedFor"] = g.ID, g.Reason
		}
	}
	return k.Audit.write(context.WithoutCancel(c.Context), e, d)
}

// SettingLooks names the setting that decides which reading actions leave an
// entry. The AUD module defines it.
const (
	SettingLooks   = "aud.record-looks"
	LooksNone      = "none"
	LooksSensitive = "sensitive"
	LooksAll       = "all"
)

func (k *Kernel) recorded(e *entry) bool {
	if e.Risk > View {
		return !e.Quiet || e.Sensitive
	}
	looks := LooksSensitive
	if _, ok := k.Settings.Def(SettingLooks); ok {
		looks = k.Settings.String(SettingLooks)
	}
	switch looks {
	case LooksNone:
		return false
	case LooksAll:
		// Not before the sign-in: strangers could fill the log.
		return e.Sensitive || (e.Permission != Public && e.Permission != Local)
	}
	return e.Sensitive
}

// refusedLook lets a refused look into the log at most once a minute for each
// person and action, because pages repeat their questions.
func (k *Kernel) refusedLook(c *Ctx) bool {
	key, now := c.Person.ID+"\x00"+c.Action.Name, time.Now()
	k.smu.Lock()
	defer k.smu.Unlock()
	if at, ok := k.looks[key]; ok && now.Sub(at) < time.Minute {
		return false
	}
	if len(k.looks) > 1000 || k.looks == nil {
		k.looks = map[string]time.Time{}
	}
	k.looks[key] = now
	return true
}

func (k *Kernel) unwritten(e *entry, phase string, err error) {
	k.Log.Error("audit entry could not be written", "action", e.Name, "phase", phase, "err", err)
	k.Emit("audit.write-failed", Object{Kind: "server", ID: "server"}, Data{"action": e.Name, "phase": phase, "refused": phase == "intent" && e.Risk >= Disrupt})
}

func (k *Kernel) begin(e *entry, c *Ctx) error {
	if c.recorded = k.recorded(e); !c.recorded {
		return nil
	}
	if err := k.audit(c, "intent", nil); err != nil {
		k.unwritten(e, "intent", err)
		if e.Risk >= Disrupt {
			f := fault.New(503, "AUDIT", fault.Spec("AUD-01-E1").Message, "Free some space on the disk and try again. The rescue of the application Disks helps with that.")
			return f.With("number", "AUD-01-E1")
		}
	}
	return nil
}

func (k *Kernel) finish(e *entry, c *Ctx, err error) {
	if !c.recorded {
		return
	}
	phase, d := "done", c.notes()
	if err != nil {
		phase = "failed"
		f := fault.From(err)
		d["error"] = f.Code
	}
	if err := k.audit(c, phase, d); err != nil {
		k.unwritten(e, phase, err)
	}
}

// Reply is what the Front Door receives for a wish.
type Reply struct {
	Data any `json:"data"`
	// Session is a new cookie value, only ever sent to the browser as an
	// HttpOnly cookie.
	Session *NewSession `json:"session,omitempty"`
	Clear   bool        `json:"clear,omitempty"`
	Device  string      `json:"device,omitempty"` // only ever sent as an HttpOnly cookie
	// Allowance and Ends are for programs and travel in the head of an answer.
	Allowance *Allowance `json:"allowance,omitempty"`
	Ends      *Ending    `json:"ends,omitempty"`
}

type NewSession struct {
	Token  string        `json:"token"`
	MaxAge time.Duration `json:"maxAge"`
}

// Do carries out a wish and returns its answer.
func (k *Kernel) Do(ctx context.Context, w Wish) (any, error) {
	res, _, err := k.do(ctx, w)
	return res, err
}

func (k *Kernel) do(ctx context.Context, w Wish) (any, *Ctx, error) {
	e, c, err := k.admit(ctx, &w, false)
	if err != nil {
		return nil, nil, err
	}
	defer c.over()
	run := func() (any, error) {
		base := ctx
		if e.Risk > View || e.Finish {
			// A change that has begun is finished, even if the browser leaves.
			base = context.WithoutCancel(ctx)
		}
		tctx, cancel := context.WithTimeout(base, e.Timeout)
		defer cancel()
		c.Context = tctx
		if err := k.begin(e, c); err != nil {
			return nil, err
		}
		res, err := protect(k, e, func() (any, error) { return e.run(c, w.Input, nil) })
		err = ended(tctx, err)
		k.finish(e, c, err)
		if err == nil && c.Session != nil && (e.Risk == Critical || (c.Session.Once && e.Fresh == Yes)) {
			_ = k.IDs.UseConfirmation(base, c.Session.ID)
		}
		return res, err
	}
	if e.Fresh == Yes && c.Session != nil && (e.Risk == Critical || c.Session.Once) {
		// One check covers one critical action, also when two arrive together.
		unlock := k.single.lock(c.Session.ID)
		defer unlock()
		s, _, err := k.IDs.Authenticate(ctx, w.Token, w.Meta)
		if err != nil {
			return nil, nil, err
		}
		if !s.confirmed(e.Action) {
			return nil, nil, errIdentity(&e.Action)
		}
	}
	var res any
	if len(w.Idem) > longestMark {
		return nil, nil, fault.Invalid("idem", "A mark has at most 200 characters.")
	}
	if w.Idem == "" || e.Risk == View || c.Session == nil || e.Secret && !c.Session.Program {
		res, err = run()
	} else if c.Session.Program {
		// Programs ask again after hours and after a restart of NOVA.
		res, err = k.kept(ctx, c.Session.ID, e, &w, run)
	} else {
		res, err = k.idem.do(c.Session.ID+"\x00"+w.Idem, w.Action, w.Input, run)
	}
	return res, c, err
}

// ended names the true cause if work failed because its time was over or it was
// stopped. Connections and transactions that end with it only report that they
// are closed, which would reach a person as an unknown cause.
func ended(ctx context.Context, err error) error {
	why := ctx.Err()
	if err == nil || why == nil || errors.Is(err, why) || errors.As(err, new(*fault.Fault)) {
		return err
	}
	return fmt.Errorf("%w: %w", why, err)
}

func protect(k *Kernel, e *entry, fn func() (any, error)) (res any, err error) {
	defer func() {
		if v := recover(); v != nil {
			if testingMode.Load() {
				panic(v)
			}
			k.Log.Error("action failed unexpectedly", "action", e.Name, "panic", v)
			err = fmt.Errorf("unexpected failure in %s", e.Name)
		}
	}()
	return fn()
}

// useCheck takes the fresh identity check of a session for one action.
func (k *Kernel) useCheck(ctx context.Context, w *Wish, e *entry) error {
	s, _, err := k.IDs.Authenticate(ctx, w.Token, w.Meta)
	if err != nil {
		return err
	}
	unlock := k.single.lock(s.ID)
	defer unlock()
	if s, _, err = k.IDs.Authenticate(ctx, w.Token, w.Meta); err != nil {
		return err
	}
	if !s.confirmed(e.Action) {
		return errIdentity(&e.Action)
	}
	return k.IDs.UseConfirmation(context.WithoutCancel(ctx), s.ID)
}

// ErrWithdrawn ends streams whose right or session has ended.
var ErrWithdrawn = fault.New(403, "WITHDRAWN", "Your access to this has ended.", "Ask an administrator, or sign in again.")

func (k *Kernel) DoStream(ctx context.Context, w Wish, s *rpc.Stream) error {
	e, c, err := k.admit(ctx, &w, true)
	if err != nil {
		return err
	}
	defer c.over()
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c.Context = sctx
	if c.Session != nil {
		o := &openStream{session: c.Session.ID, person: c.Person.ID, e: e, input: w.Input, shown: w.Meta.Live, cancel: cancel, live: new(atomic.Pointer[[]Grant])}
		// From here on the grants of this person are always the present ones,
		// wherever the action passes the person on.
		g := c.Person.grants()
		o.live.Store(&g)
		who := *c.Person
		who.live = o.live
		o.who, c.Person, c.begun, c.stream = &who, &who, time.Time{}, o
		k.smu.Lock()
		k.streams[o] = struct{}{}
		k.smu.Unlock()
		defer func() {
			k.smu.Lock()
			defer k.smu.Unlock()
			delete(k.streams, o)
			if o.timer != nil {
				o.timer.Stop()
			}
		}()
		// The session may have ended between the check and the entry above.
		if s, _, err := k.IDs.Authenticate(ctx, w.Token, w.Meta); err != nil {
			return err
		} else if s.Locked && !e.WhenLocked {
			return ErrLocked
		}
		if k.recheck(ctx, o); context.Cause(sctx) != nil {
			return context.Cause(sctx)
		}
	}
	if e.Fresh == Yes && c.Session != nil && (e.Risk == Critical || c.Session.Once) {
		// A stream can stay open for long, so it uses the check up when it
		// begins and not when it ends.
		if err := k.useCheck(ctx, &w, e); err != nil {
			return err
		}
	}
	if err := k.begin(e, c); err != nil {
		return err
	}
	_, err = protect(k, e, func() (any, error) { return e.run(c, w.Input, s) })
	err = ended(sctx, err)
	k.finish(e, c, err)
	if f := new(fault.Fault); errors.As(context.Cause(sctx), &f) {
		return f
	}
	if k.ctx.Err() != nil {
		return fault.CoreAway() // cut off by a stop of Core, and not at its end
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return err
}

// OnSessionEnd runs fn at the end of every session, for modules that keep
// something for a session outside of a stream. fn must return at once and be
// registered before the start.
func (k *Kernel) OnSessionEnd(fn func(session string)) { k.onEnd = append(k.onEnd, fn) }

// EndSession closes all streams of a session. IAM calls it whenever a session
// ends, for any reason.
func (k *Kernel) EndSession(session string) {
	for _, fn := range k.onEnd {
		fn(session)
	}
	k.smu.Lock()
	defer k.smu.Unlock()
	for o := range k.streams {
		if o.session == session {
			o.cancel(fault.SignedOut())
		}
	}
}

// LockSession ends what a session shows in its page. Terminals and jobs go on
// at the server, and transfers of files are finished (IAM-07).
func (k *Kernel) LockSession(session string) {
	k.smu.Lock()
	defer k.smu.Unlock()
	for o := range k.streams {
		if o.session == session && o.shown {
			o.cancel(ErrLocked)
		}
	}
}

// Recheck brings a change of rights to all open streams of a person at once
// and ends those that are no longer allowed. Whoever changes grants calls it.
func (k *Kernel) Recheck(ctx context.Context, person string) {
	k.smu.Lock()
	var list []*openStream
	for o := range k.streams {
		if o.person == person {
			list = append(list, o)
		}
	}
	k.smu.Unlock()
	for _, o := range list {
		k.recheck(ctx, o)
	}
}

// longestLook is how long a stream goes on at most before its limited rights
// are compared with the clock, which can be set or stand still for a while.
const longestLook = 30 * time.Second

func (k *Kernel) recheck(ctx context.Context, o *openStream) {
	ctx = context.WithoutCancel(ctx)
	p, err := k.personIn(ctx, o.person, o.session)
	if err == nil && p.State != "active" {
		err = ErrWithdrawn
	}
	if err != nil {
		o.cancel(ErrWithdrawn)
		return
	}
	g := p.grants()
	o.live.Store(&g)
	now := time.Now()
	if d, err := k.within(ctx, o.who, o.e, o.input, now); err != nil || !d.Allowed {
		o.cancel(ErrWithdrawn)
		return
	}
	o.mu.Lock()
	needs := slices.Clone(o.needs)
	o.mu.Unlock()
	for _, n := range needs {
		if !k.decide(ctx, o.who, n.permission, n.object, now, false).Allowed {
			o.cancel(ErrWithdrawn)
			return
		}
	}
	wait := time.Duration(0)
	for i := range g {
		if left := g[i].Until.Sub(now); !g[i].Until.IsZero() && left > 0 && (wait == 0 || left < wait) {
			wait = left
		}
	}
	if wait == 0 {
		return
	}
	k.smu.Lock()
	defer k.smu.Unlock()
	if _, open := k.streams[o]; !open {
		return
	}
	if o.timer != nil {
		o.timer.Stop()
	}
	o.timer = time.AfterFunc(min(wait+time.Millisecond, longestLook), func() { k.recheck(k.ctx, o) })
}

// personIn loads somebody with the rights of one session, which can be raised.
func (k *Kernel) personIn(ctx context.Context, person, session string) (*Person, error) {
	if x, ok := k.IDs.(interface {
		PersonIn(ctx context.Context, person, session string) (*Person, error)
	}); ok {
		return x.PersonIn(ctx, person, session)
	}
	return k.IDs.Person(ctx, person)
}

// Permissions lists all permissions of a person.
func (k *Kernel) Permissions(p *Person) []string {
	out := []string{}
	for n := range catalog.Permissions {
		if k.Allowed(p, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// LoadKey reads the signing key that `nova setup` created.
func LoadKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is damaged", filepath.Base(path))
	}
	return ed25519.NewKeyFromSeed(b), nil
}
