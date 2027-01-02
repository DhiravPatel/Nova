// Package mon is the MON module of Core: it measures the machine, keeps the
// history, judges the health and shows the running programs.
package mon

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/aud"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// Module is what other modules may use: core.Use[*mon.Module](k, "mon").
type Module struct {
	k     *core.Kernel
	src   meter.Source // nil where measuring is not possible
	why   error        // the reason for that
	scan  scanner
	store *history.Store
	now   func() time.Time
	wake  chan struct{}

	mu       sync.RWMutex
	reading  Reading
	recent   []meter.Sample // the last minute
	subs     map[chan struct{}]struct{}
	readers  []func(Reading)
	findings []func(context.Context) []Finding
	judge    judge
	units    usage
	cards    cardUse
	usual    map[string]usualValue

	watch   watch
	ledger  ledger
	nets    accounting
	live    live // guarded by mu
	outside outside
	cloud   cloud
	checks  checks

	spacing sync.Mutex // held while the space of projects is counted

	manual bool // tests take the steps themselves
}

// Reading is the present state of the machine.
type Reading struct {
	Sample      meter.Sample
	Machine     meter.Machine
	FileSystems []meter.FileSystem
	Interval    time.Duration
}

type scanner interface {
	Scan() ([]procs.Program, map[string]procs.Unit, error)
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	src, err := meter.New()
	if err != nil && k.Dirs.Dev {
		// Only for development on computers without a Linux kernel. The
		// interface shows a mark that nobody can overlook.
		sim := meter.NewSim(nil)
		return register(k, sim, nil, &simPrograms{src: sim}, time.Now)
	}
	return register(k, src, err, procs.NewScanner(), time.Now)
}

// RegisterWith uses a given machine, for tests of other modules.
func RegisterWith(src meter.Source, now func() time.Time) func(*core.Kernel) error {
	return func(k *core.Kernel) error {
		return register(k, src, nil, &simPrograms{src: src}, now)
	}
}

func register(k *core.Kernel, src meter.Source, why error, scan scanner, now func() time.Time) error {
	return (&Module{k: k, src: src, why: why, scan: scan, now: now, wake: make(chan struct{}, 1), subs: map[chan struct{}]struct{}{}, usual: map[string]usualValue{}}).register()
}

func (m *Module) register() (err error) {
	k, src := m.k, m.src
	changed := func(context.Context) { m.poke() }
	err = errors.Join(
		k.Setting(core.SettingDef{Key: "mon.measuring-interval", Kind: core.Int, Default: 5, Min: 1, Max: 60, Unit: "s", Changed: changed}),
		k.Setting(core.SettingDef{Key: "mon.history", Kind: core.Int, Default: 365, Min: 7, Max: 3 * 365, Unit: "d", Changed: changed}),
		k.Setting(core.SettingDef{Key: "mon.space-for-history", Kind: core.Int, Default: 500, Min: 50, Max: 20 << 10, Unit: "MB", Changed: changed}),
		k.MigrateVolatile("MON", slices.Concat(markSteps, ledgerSteps, resultSteps, spaceSteps)),
		k.Migrate("MON", checkSteps),
	)
	if err != nil {
		return err
	}
	k.EventsNeed("MON", "metrics.read")
	k.Provide("mon", m)
	k.Provide("history.events", aud.Happenings(m.forHistory))
	m.registerHealth()
	m.registerHistory()
	m.registerPrograms()
	m.registerExplain()
	m.registerUse()
	m.registerSpace()
	m.registerChanges()
	m.registerCloud()
	m.registerChecks()
	m.listen()
	k.OnStart(func(ctx context.Context) error {
		if err := m.checks.load(ctx); err != nil {
			return err
		}
		if !m.manual {
			k.Go(m.checks.run)
		}
		k.Every(flushEvery, func(ctx context.Context) {
			if err := m.checks.flush(ctx); err != nil && ctx.Err() == nil {
				k.Log.Error("the results of checks were not stored", "err", err)
			}
		})
		k.Every(6*time.Hour, func(ctx context.Context) {
			if err := errors.Join(m.checks.tidy(ctx), m.ledger.tidy(ctx, k, m.now())); err != nil && ctx.Err() == nil {
				k.Log.Warn("old values were not tidied up", "err", err)
			}
		})
		if !m.manual {
			k.Every(time.Hour, m.countDue)
		}
		if src == nil {
			return nil
		}
		m.loadCloud(ctx)
		m.ledger.load(ctx, k)
		o := m.options()
		if m.store, err = history.Open(o); err != nil {
			// The server is worth more than its curves.
			k.Log.Error("the history cannot be opened, values are only shown live", "err", err)
		}
		if !m.manual {
			k.Go(m.run)
			k.Every(time.Minute, m.lookAtCloud)
		}
		return nil
	})
	return nil
}

func (m *Module) options() history.Options {
	return history.Options{Dir: filepath.Join(m.k.Dirs.Core(), "history"), Interval: m.interval(),
		Keep: time.Duration(m.k.Settings.Int("mon.history")) * 24 * time.Hour, MaxBytes: int64(m.k.Settings.Int("mon.space-for-history")) << 20}
}

func (m *Module) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

const smallMachine = 1536 << 20

// lowMemory follows SET-08. Without that module the size decides.
func (m *Module) lowMemory() bool {
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if v, ok := look()["lowMemory"].(bool); ok {
			return v
		}
	}
	if _, ok := m.k.Settings.Def("set.low-memory-mode"); ok {
		switch v, _ := m.k.Settings.Get("", "set.low-memory-mode"); v {
		case "on", true:
			return true
		case "off", false:
			return false
		}
	}
	return m.src != nil && m.src.Machine().Memory < smallMachine
}

// interval is every 5 seconds, or every 15 on small machines, unless a person
// has chosen something else.
func (m *Module) interval() time.Duration {
	v, chosen := m.k.Settings.Get("", "mon.measuring-interval")
	if !chosen && m.lowMemory() {
		return 15 * time.Second
	}
	return time.Duration(v.(int)) * time.Second
}

// Now returns the last look at the machine. ok is false if there is none.
func (m *Module) Now() (Reading, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.reading, !m.reading.Sample.At.IsZero()
}

// OnReading calls fn after every measurement, in the goroutine that measures.
// fn must be quick. Register before the start.
func (m *Module) OnReading(fn func(Reading)) { m.readers = append(m.readers, fn) }

// Finding is a trouble that another module knows about and that belongs into
// the sentence about the health.
type Finding struct {
	State  string // warning or critical
	Reason string // service-failed, container-unhealthy, ...
	Object core.Object
	Since  time.Time
}

// AddFindings lets another module take part in the judgement.
func (m *Module) AddFindings(fn func(context.Context) []Finding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.findings = append(m.findings, fn)
}
