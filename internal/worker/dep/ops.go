// Package dep holds the operations of the Session Worker for releases: getting
// commits, storing results, running and checking them. Design and reasons:
// docs/decisions/releases.md.
//
// Everything of an application lies in one folder:
//
//	<root>/<app>/<release>/          the files, read-only
//	<root>/<app>/<release>-<env>/    a second view of them with hard links, only
//	                                 for releases with kept folders that run in
//	                                 more than one environment
//	<root>/<app>/kept/<env>/         what outlives the releases
//	<root>/<app>/.at/<view>          link that leads a view to its kept folders
//	<root>/<app>/.notes/<release>    what the worker knows about a release
//	<root>/<app>/store/              the kept store of packages, as one archive
//
// The worker remembers nothing that is not in these folders or in those of the
// units, so it may be restarted at any time.
package dep

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module runs the releases of one account.
type Module struct {
	Root     string // folder of all applications
	Home     string
	Units    *unit.Units
	Git      *git.Module
	Runtimes *rt.Store
	// Services are folders with service files of systemd, for signs of another
	// way of deployment.
	Services []string
	Now      func() time.Time

	mu      sync.Mutex
	busy    map[string]*sync.Mutex
	proved  map[string]time.Time // releases whose files were compared
	leaving atomic.Bool          // the worker itself is being ended
}

// Default is the module for the account of this process.
func Default() *Module {
	home, _ := os.UserHomeDir()
	m := &Module{Home: home, Units: &unit.Units{Root: unit.Root()}, Git: git.Default(), Runtimes: run.Default().Store, Now: time.Now,
		Root:     filepath.Join(home, ".local", "share", "nova", "releases"),
		Services: []string{"/etc/systemd/system", filepath.Join(home, ".config", "systemd", "user")}}
	if dev := os.Getenv("NOVA_DEV_ROOT"); dev != "" {
		m.Root = filepath.Join(dev, "releases")
	}
	// A caller who goes away ends a step that runs once, the end of the worker
	// does not. Both look the same from inside of a call.
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM, syscall.SIGINT)
	go func() { <-c; m.leaving.Store(true) }()
	return m
}

type None struct{}

// lock makes calls for the same thing wait for each other.
func (m *Module) lock(key string) func() {
	m.mu.Lock()
	if m.busy == nil {
		m.busy = map[string]*sync.Mutex{}
	}
	l := m.busy[key]
	if l == nil {
		l = &sync.Mutex{}
		m.busy[key] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func id(s string) error {
	if !release.IDRule.MatchString(s) {
		return fault.NotFound()
	}
	return nil
}

func checkUnit(in release.UnitIn) error {
	if id(in.App) != nil || id(in.Release) != nil || !release.EnvRule.MatchString(in.Env) {
		return fault.NotFound()
	}
	if in.Finish < 0 || in.Finish > 10*time.Minute {
		return fault.Invalid("finish", "Choose 0 to 300 seconds.")
	}
	return nil
}

// ---- Names of units ------------------------------------------------------------
//
// <app>-<kind>-<release>-<env>. A part of a project is <project>-<part> and a
// task <project>-task-<name>, so nothing of a project ever has four parts. The
// name of an environment may contain "-", which separates the parts: "0"
// becomes "00" and "-" becomes "01", which can always be read back.

const (
	running = "rel" // the program of a release
	once    = "one" // a step that runs once
	proof   = "chk" // a command that proves health
)

func envCode(env string) string { return strings.NewReplacer("0", "00", "-", "01").Replace(env) }

func envName(code string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(code); i++ {
		c := code[i]
		if c == '0' {
			if i++; i == len(code) {
				return "", false
			}
			switch code[i] {
			case '0':
			case '1':
				c = '-'
			default:
				return "", false
			}
		}
		b.WriteByte(c)
	}
	return b.String(), release.EnvRule.MatchString(b.String())
}

func unitID(kind string, in release.UnitIn) string {
	return in.App + "-" + kind + "-" + in.Release + "-" + envCode(in.Env)
}

// ParseUnit reads the name of a unit of a release back. Those of projects are
// not ok.
func ParseUnit(name string) (kind string, in release.UnitIn, ok bool) {
	p := strings.Split(name, "-")
	if len(p) != 4 || p[1] != running && p[1] != once && p[1] != proof {
		return "", in, false
	}
	env, ok := envName(p[3])
	in = release.UnitIn{App: p[0], Release: p[2], Env: env}
	return p[1], in, ok && checkUnit(in) == nil
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, release.OpLook, func(c *ops.Call, in release.LookIn) (release.Look, error) { return m.Look(c, in) })
	ops.Handle(r, release.OpRefs, func(c *ops.Call, in release.RefsIn) (release.Refs, error) { return m.Refs(c, in) })
	ops.Handle(r, release.OpFetch, func(c *ops.Call, in release.FetchIn) (release.Commits, error) { return m.Fetch(c, in) })
	ops.Handle(r, release.OpCommits, func(c *ops.Call, in release.CommitsIn) (release.Commits, error) { return m.Commits(c, in) })
	ops.Stream(r, release.OpSource, func(c *ops.Call, in release.SourceIn, s *rpc.Stream) error { return m.Source(c, in, s) })
	ops.Stream(r, release.OpRuntime, func(c *ops.Call, in release.Runtime, s *rpc.Stream) error { return m.Runtime(c, in, s) })
	ops.Stream(r, release.OpStore, func(c *ops.Call, in release.StoreIn, s *rpc.Stream) error {
		o, err := m.Store(c, in, s.Reader())
		if err != nil {
			return err
		}
		return s.Send(o)
	})
	ops.Stream(r, release.OpCache, func(c *ops.Call, in release.CacheIn, s *rpc.Stream) error {
		switch in.Do {
		case "give":
			return m.CacheGive(c, in, s)
		case "take":
			n, err := m.CacheTake(c, in, s.Reader())
			if err != nil {
				return err
			}
			return s.Send(release.Usage{Store: n, Releases: map[string]int64{}, Kept: map[string]int64{}})
		case "clear":
			return m.CacheClear(in)
		}
		return fault.Invalid("do", "Choose give, take or clear.")
	})
	ops.Handle(r, release.OpStart, func(c *ops.Call, in release.StartIn) (release.State, error) { return m.Start(c, in) })
	ops.Handle(r, release.OpStop, func(c *ops.Call, in release.UnitIn) (release.State, error) { return m.Stop(c, in) })
	ops.Handle(r, release.OpStates, func(c *ops.Call, in release.AppIn) ([]release.State, error) { return m.States(in.App) })
	ops.Stream(r, release.OpWatch, func(c *ops.Call, _ None, s *rpc.Stream) error {
		return m.Watch(c, func(l []release.State) error { return s.Send(l) })
	})
	ops.Stream(r, release.OpLog, func(c *ops.Call, in release.LogIn, s *rpc.Stream) error {
		return m.Log(c, in, func(l []unit.Line) error { return s.Send(prj.LogMsg{Lines: l}) })
	})
	ops.Stream(r, release.OpOnce, func(c *ops.Call, in release.OnceIn, s *rpc.Stream) error {
		return m.Once(c, in, func(n release.News) error { return s.Send(n) })
	})
	ops.Handle(r, release.OpCheck, func(c *ops.Call, in release.CheckIn) ([]release.Checked, error) { return m.Check(c, in) })
	ops.Handle(r, release.OpSteps, func(c *ops.Call, in release.StepsIn) (release.Changes, error) { return m.Steps(c, in) })
	ops.Handle(r, release.OpRemove, func(c *ops.Call, in release.UnitIn) (None, error) { return None{}, m.Remove(c, in) })
	ops.Handle(r, release.OpUsage, func(c *ops.Call, in release.AppIn) (release.Usage, error) { return m.Usage(c, in) })
	ops.Handle(r, release.OpKept, func(c *ops.Call, in release.KeptIn) (None, error) { return None{}, m.Kept(c, in) })
	m.registerHost(r)
}

// app opens the folder of an application. make: it is created if it is missing.
func (m *Module) app(app string, make bool) (*safefs.Dir, error) {
	if err := id(app); err != nil {
		return nil, err
	}
	p := safefs.Name(filepath.Join(m.Root, app))
	if make {
		// The entrance may pass through to a static release that it is told,
		// but nobody else can list what is here.
		if err := os.MkdirAll(string(p), 0o711); err != nil {
			return nil, safefs.Fault(err, "")
		}
	}
	d, err := safefs.Open(p)
	if err != nil {
		return nil, err
	}
	return d, nil
}

// child opens a folder of NOVA inside of another one and makes it if needed.
func child(d *safefs.Dir, n safefs.Name, mode uint32) (*safefs.Dir, error) {
	return d.Walk(n, func(p *safefs.Dir, n safefs.Name) error { return p.Mkdir(n, mode) })
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
