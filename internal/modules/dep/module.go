// Package dep is the Deployment Center: applications, environments, releases
// and the runs that bring them to life (docs/decisions/releases.md).
//
// Only this module decides. Files, programs and images are the work of the
// Session Worker, the Builder and the Engine Broker; visitors are led by DOM.
package dep

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/dom"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

const (
	setKeep   = "dep.working-releases-kept"
	setWatch  = "dep.watch-after-a-release"
	setBack   = "dep.go-back-automatically"
	setBuilds = "dep.builds-at-the-same-time"
	setMemory = "dep.memory-for-a-build"
	setLimit  = "dep.time-limit-for-a-build"

	alertRule = "release-failed-or-was-taken-back"

	envsMax = 10
	jobKind = "releases.run"
)

// projects is offered by PRJ as "prj.releases".
type projects interface {
	Get(id string) (prj.ReleasePlace, bool)
	Find(c *core.Ctx, id string) (prj.ReleasePlace, error)
	Sees(person *core.Person, id string) bool
	Now(ctx context.Context, project, env string, programs []string) (prj.Settings, error)
	Hand(ctx context.Context, project, env string, programs []string, then *prj.Settings) (h *unit.Hand, now prj.Settings, gone []string, err error)
	Asked(c *core.Ctx, project string) (needed, asked []string, err error)
}

// entrance is what this module needs of DOM.
type entrance interface {
	Lead(c *core.Ctx, app, env string, s dom.Served) error
	AddressesOf(app, env string) []dom.Of
	Numbers(ctx context.Context, app, env string, port int, from, to time.Time) (dom.Numbers, error)
	// NoPass names addresses where people of NOVA see a notice as well.
	NoPass(c *core.Ctx, app, env string) []string
}

// Both sides are looked up by name at run time; the compiler proves them here.
var (
	_ entrance     = (*dom.Module)(nil)
	_ lastWord     = (*dom.Module)(nil)
	_ dom.Releases = (*Module)(nil)
)

// Module is offered as "dep".
type Module struct {
	k     *core.Kernel
	now   func() time.Time
	build rpc.Dialer
	// tick is the rhythm of watching; tests make it faster.
	tick time.Duration
	// trialTime is how long a trial with some visitors lasts at most.
	trialTime time.Duration
	standby   time.Duration

	// measure replaces the look at the memory of the machine in tests.
	measure func() (total, free int, known bool)

	firstPort int

	life context.Context // of Core

	wmu sync.Mutex // one change of the records at a time

	startMu sync.Mutex // choosing whether a run may begin
	portMu  sync.Mutex

	mu     sync.RWMutex
	apps   map[string]*App
	places map[string][]Place
	runs   map[string]*Run // that are not over
	books  map[string]*book
	pauses map[string]int        // notices for some seconds, by whoever exchanges data
	over   map[string]dom.Served // where visitors go during a switch, before it is recorded
	states map[string]release.State
	known  map[string]bool // accounts and the engine whose states are complete
	eyes   map[string]*eye
	subs   map[chan struct{}]struct{}
	turns  map[string]*asking
	ports  map[int]bool // given out and not yet in the records

	buildMu sync.Mutex
	builds  int
	freed   chan struct{}
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := New(k, builder.Dial(k.Dirs))
	return err
}

// New is Register for tests, which bring their own builder.
func New(k *core.Kernel, build rpc.Dialer) (*Module, error) {
	m := &Module{k: k, now: time.Now, build: build, tick: 5 * time.Second, trialTime: 5 * time.Minute, standby: time.Hour, firstPort: 20000,
		apps: map[string]*App{}, places: map[string][]Place{}, runs: map[string]*Run{}, books: map[string]*book{}, over: map[string]dom.Served{}, pauses: map[string]int{},
		states: map[string]release.State{}, known: map[string]bool{}, eyes: map[string]*eye{}, subs: map[chan struct{}]struct{}{}, turns: map[string]*asking{},
		ports: map[int]bool{}, freed: make(chan struct{})}
	if err := errors.Join(
		k.Migrate("DEP", steps),
		k.Setting(core.SettingDef{Key: setKeep, Kind: core.Int, Default: 5, Min: 3, Max: 50}),
		k.Setting(core.SettingDef{Key: setWatch, Kind: core.Int, Default: 10, Min: 1, Max: 60, Unit: "min"}),
		k.Setting(core.SettingDef{Key: setBack, Kind: core.Choice, Default: "production", Options: []string{"on", "production", "off"}}),
		// 0 decides by the size of the machine.
		k.Setting(core.SettingDef{Key: setBuilds, Kind: core.Int, Default: 0, Min: 0, Max: runtime.NumCPU()}),
		k.Setting(core.SettingDef{Key: setMemory, Kind: core.Int, Default: 0, Min: 0, Max: 1 << 20, Unit: "MB", Check: func(v any) error {
			if n, ok := v.(int); ok && n != 0 && n < 128 {
				return fault.Invalid("value", "Give a build at least 128 MB, or 0 for half of the free memory.")
			}
			return nil
		}}),
		k.Setting(core.SettingDef{Key: setLimit, Kind: core.Int, Default: 20, Min: 1, Max: 120, Unit: "min"}),
	); err != nil {
		return nil, err
	}
	k.EventsNeed("DEP", "apps.read")
	k.EventsSee("DEP", func(p *core.Person, e core.Event) bool { return m.sees(p, e.Object.Project) })
	k.Locate("app", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		a := m.get(o.ID)
		if a == nil {
			return nil, false
		}
		x := a.object()
		x.Env = o.Env
		return []core.Object{x}, true
	})
	k.Lists("app", func(context.Context) (out []core.Object) { // once for each environment
		for _, a := range m.list(nil) {
			for _, e := range a.Envs {
				x := a.object()
				x.Env = e.Name
				out = append(out, x)
			}
		}
		return out
	})
	k.Works(core.Work{Kind: "app", Read: m.load,
		Of: func(_ context.Context, person string) (out []core.Object, _ error) {
			for _, a := range m.list(func(a *App) bool { return a.Person == person }) {
				out = append(out, a.object())
			}
			return out, nil
		},
		Give: func(tx *sql.Tx, from, to string) error {
			_, err := tx.Exec(`UPDATE dep_apps SET spec = json_set(spec, '$.person', ?) WHERE json_extract(spec, '$.person') = ?`, to, from)
			return err
		}})
	k.Provide("dep", m)
	k.Provide("logs.releases", logs.Origin(forLogs{m}))
	m.pausesInEmergencies()
	k.Provide("dep.programs", programs{m})
	k.Provide("git.released", forGit{m})
	k.Provide("dep.labels", mon.Labeller(labels{m}))
	m.appActions()
	m.envActions()
	m.startActions()
	m.historyActions()
	m.triggerActions()
	m.cleanActions()
	m.endActions()
	k.Jobs.Resumable(jobKind, m.resumed)
	k.On("project.deleted", func(ctx context.Context, e core.Event) { m.projectGone(ctx, e.Object.ID) })
	k.OnStart(func(ctx context.Context) error {
		m.life = ctx
		if err := m.load(ctx); err != nil {
			return err
		}
		open, err := m.runsWhere(ctx, `WHERE ended_at=''`)
		if err != nil {
			return err
		}
		m.mu.Lock()
		for _, r := range open {
			m.runs[r.ID] = r
		}
		m.mu.Unlock()
		k.Go(func(ctx context.Context) {
			for _, r := range open {
				if r.State != runWatching {
					m.recover(ctx, r)
				}
			}
			m.watchStates(ctx)
		})
		k.Every(m.tick, m.lookAfter)
		k.Every(min(m.tick, 5*time.Second), m.askHosts)
		k.Every(time.Hour, m.tidy)
		return nil
	})
	return m, nil
}

// ---- other modules -----------------------------------------------------------------

func (m *Module) projects() (projects, error) {
	x, ok := core.Use[projects](m.k, "prj.releases")
	if !ok {
		return nil, fault.Unavailable("the projects")
	}
	return x, nil
}

func (m *Module) placeFor(project string) (prj.ReleasePlace, error) {
	x, err := m.projects()
	if err != nil {
		return prj.ReleasePlace{}, err
	}
	p, ok := x.Get(project)
	if !ok {
		return p, fault.New(409, "DEP-NO-PROJECT", "The project of this application does not exist any more.", "Delete the application, or restore the project from a copy.")
	}
	return p, nil
}

func (m *Module) entrance() (entrance, bool)    { return core.Use[entrance](m.k, "dom") }
func (m *Module) alerts() (*alr.Module, bool)   { return core.Use[*alr.Module](m.k, "alerts") }
func (m *Module) copies() (*plans.Module, bool) { return core.Use[*plans.Module](m.k, "backups") }
func (m *Module) secrets() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("the store for secrets")
	}
	return s, nil
}

func (m *Module) reading() (mon.Reading, bool) {
	if x, ok := core.Use[*mon.Module](m.k, "mon"); ok {
		return x.Now()
	}
	return mon.Reading{}, false
}

// ---- rights ------------------------------------------------------------------------------

func (m *Module) sees(p *core.Person, project string) bool {
	x, err := m.projects()
	return err == nil && p != nil && x.Sees(p, project)
}

// mine returns an application that the person may see and on which they hold
// the permission. What they may not see does not exist for them.
func (m *Module) mine(c *core.Ctx, permission, app, env string) (*App, error) {
	a := m.get(app)
	if a == nil {
		return nil, fault.NotFound()
	}
	o := a.object()
	if c.Person != nil {
		if !m.sees(c.Person, a.Project) && !c.May("apps.read", o) {
			return nil, fault.NotFound()
		}
		if o.Env = env; !c.May(permission, o) {
			return nil, fault.Forbidden(permission)
		}
	}
	if env != "" && a.env(env) == nil {
		return nil, fault.NotFound()
	}
	return a, nil
}

func (m *Module) seenRun(c *core.Ctx, id string) (*Run, error) {
	r, err := m.run(c, id)
	if err != nil {
		return nil, err
	}
	a := m.get(r.App)
	if a == nil {
		return nil, fault.NotFound()
	}
	if _, err := m.mine(c, "apps.read", r.App, ""); err != nil {
		// A right on one environment is enough for its own runs.
		o := a.object()
		if o.Env = r.Env; !c.May("apps.read", o) {
			return nil, err
		}
	}
	return r, nil
}

// named refuses a confirmation that was given for another name.
func named(a *App, name string) error {
	if a.Name != name {
		return fault.New(409, "DEP-RENAMED", "This application has another name by now.", "Look at it again and confirm the present name.")
	}
	return nil
}

// ---- telling the interface ------------------------------------------------------------------

func (m *Module) tell() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Module) subscribe() (ch chan struct{}, end func()) {
	ch = make(chan struct{}, 1)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() { m.mu.Lock(); delete(m.subs, ch); m.mu.Unlock() }
}

// ---- released applications as programs of a project ------------------------------------------

type programs struct{ m *Module }

// Programs are the applications of a project, so that secrets can be given to them.
func (s programs) Programs(project string) []scr.Program {
	out := []scr.Program{}
	for _, a := range s.m.list(func(a *App) bool { return a.Project == project && a.Plan.Style != release.Static }) {
		p := scr.Program{ID: a.ID, Name: a.Name}
		for _, e := range a.Envs {
			if l := s.m.place(a.ID, e.Name, live); l != nil {
				if st, ok := s.m.stateOf(a.ID, e.Name, l.Release); ok && st.Running() {
					p.Running = true
					if p.Since.IsZero() || st.Since.Before(p.Since) {
						p.Since = st.Since
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// Restart gives a live application today's values. The same release cannot run
// twice, so visitors see the notice for the moment of the start.
func (s programs) Restart(c *core.Ctx, project, app string) error {
	a, err := s.m.mine(c, "apps.deploy", app, "")
	if err != nil || a.Project != project {
		return errors.Join(err, map[bool]error{true: fault.NotFound()}[err == nil])
	}
	var all error
	for _, e := range a.Envs {
		if l := s.m.place(a.ID, e.Name, live); l != nil && e.Gone == "" && e.Stopped == "" {
			_, err := s.m.begin(c, a, e.Name, asked{kind: kindRestart, origin: "person", want: wanted{Version: Version{"release", l.Release}, Today: true}})
			all = errors.Join(all, err)
		}
	}
	return all
}

func stateKey(app, env, rel string) string { return app + "/" + env + "/" + rel }

func (m *Module) stateOf(app, env, rel string) (release.State, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.states[stateKey(app, env, rel)]
	return s, ok
}

func (m *Module) setState(s release.State) {
	m.mu.Lock()
	k := stateKey(s.App, s.Env, s.Release)
	old, had := m.states[k]
	m.states[k] = s
	m.mu.Unlock()
	if !had || old.Phase != s.Phase || old.Restarts != s.Restarts {
		m.tell()
	}
}

func contains(l []string, s string) bool { return slices.Contains(l, s) }
