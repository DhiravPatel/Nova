// Package prjtest is the bench for tests of projects: Core with the modules
// PRJ, GIT, RUN and FIL, and a real worker on a folder of its own. Only the
// downloads are played, unless a test asks for the real ones.
package prjtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/fil"
	"github.com/nova-desktop/nova/internal/modules/git"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	wbkp "github.com/nova-desktop/nova/internal/worker/bkp"
	wfil "github.com/nova-desktop/nova/internal/worker/fil"
	wgit "github.com/nova-desktop/nova/internal/worker/git"
	wprj "github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/prj/static"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	wscr "github.com/nova-desktop/nova/internal/worker/scr"
)

// M is a JSON object.
type M = map[string]any

// Main lets the test program be its own keeper, static server and askpass.
func Main(m *testing.M) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if len(os.Args) == 3 && (os.Args[1] == "part" || os.Args[1] == "static") {
		var err error
		if os.Args[1] == "part" {
			err = unit.Run(ctx, os.Args[2])
		} else {
			p, _ := strconv.Atoi(os.Getenv("PORT"))
			err = static.Serve(ctx, os.Args[2], p)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "git-askpass" {
		if wgit.Askpass(os.Args[2], os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Bed is one bench.
type Bed struct {
	*coretest.Kit
	T         testing.TB
	Home      string
	Dev       coretest.Caller
	Units     *unit.Units
	WorkerPrj *wprj.Module

	mu    sync.Mutex
	needs func(wrun.DirIn) (wrun.NeedsOut, error)
	deps  func(context.Context, wrun.DepsIn, func(wrun.DepsMsg) error) error
	Calls []string // of the played worker
}

// Options of a bench.
type Options struct {
	State, Home, Units string                     // folders of an earlier bench, for a restart
	Real               bool                       // real runtimes and downloads, real supervision
	Also               []func(*core.Kernel) error // further modules
}

// Start makes a bench.
func Start(t testing.TB, o Options) *Bed {
	t.Helper()
	for _, d := range []*string{&o.State, &o.Home, &o.Units} {
		if *d == "" {
			*d = t.TempDir()
		}
	}
	home, err := filepath.EvalSymlinks(o.Home)
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	b := &Bed{T: t, Home: home, Units: &unit.Units{Root: o.Units, Program: []string{exe, "part"}, Plain: !o.Real}}
	b.Kit = coretest.NewIn(t, o.State, append([]func(*core.Kernel) error{run.Register, git.Register, scr.Register, prj.Register, fil.Register}, o.Also...)...)
	b.Dev = b.As("Developer")
	b.WorkerPrj = &wprj.Module{Home: home, Self: exe, Units: b.Units}
	b.WorkerPrj.Register(b.Worker)
	gitPath, _ := exec.LookPath("git")
	(&wgit.Module{Git: gitPath, Self: exe, Home: home, State: filepath.Join(o.Units, "git"), Allow: "https:ssh", Env: []string{"GIT_CONFIG_NOSYSTEM=1"}}).Register(b.Worker)
	wscr.Register(b.Worker)
	files := wfil.NewFor(safefs.Name(home))
	files.Register(b.Worker)
	wbkp.RegisterFor(b.Worker, files)
	if o.Real {
		r := wrun.Default()
		r.State, r.Units = o.Units, b.Units
		r.Register(b.Worker)
	} else {
		b.play()
	}
	return b
}

// StopAll ends all programs, for the end of a test.
func (b *Bed) StopAll() {
	for _, id := range b.Units.List("") {
		_, _ = b.Units.Stop(context.Background(), id)
	}
}

// Needs sets what the played worker says about a project.
func (b *Bed) Needs(fn func(wrun.DirIn) (wrun.NeedsOut, error)) {
	b.mu.Lock()
	b.needs = fn
	b.mu.Unlock()
}

// Deps sets what the played installation does.
func (b *Bed) Deps(fn func(context.Context, wrun.DepsIn, func(wrun.DepsMsg) error) error) {
	b.mu.Lock()
	b.deps = fn
	b.mu.Unlock()
}

func (b *Bed) called(s string) {
	b.mu.Lock()
	b.Calls = append(b.Calls, s)
	b.mu.Unlock()
}

// Called returns the calls so far.
func (b *Bed) Called() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.Calls...)
}

func (b *Bed) play() {
	r := b.Worker
	ops.Handle(r, "run.needs", func(_ *ops.Call, in wrun.DirIn) (wrun.NeedsOut, error) {
		b.mu.Lock()
		fn := b.needs
		b.mu.Unlock()
		if fn == nil {
			return wrun.NeedsOut{Needs: []wrun.Need{}, Sets: []wrun.Set{}}, nil
		}
		return fn(in)
	})
	ops.Handle(r, "run.refresh", func(*ops.Call, struct{}) (map[string]int, error) { b.called("refresh"); return map[string]int{}, nil })
	ops.Handle(r, "run.set-version", func(_ *ops.Call, in wrun.SetIn) (wrun.SetOut, error) {
		b.called("set " + in.Lang + " " + in.Version)
		return wrun.SetOut{}, nil
	})
	ops.Stream(r, "run.deps", func(c *ops.Call, in wrun.DepsIn, s *rpc.Stream) error {
		b.called("deps " + in.Manager)
		b.mu.Lock()
		fn := b.deps
		b.mu.Unlock()
		if fn == nil {
			return errors.New("no installation was expected")
		}
		return fn(c, in, func(m wrun.DepsMsg) error { return s.Send(m) })
	})
}

// Put writes a file below the home folder.
func (b *Bed) Put(rel, text string) string {
	b.T.Helper()
	p := filepath.Join(b.Home, rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
		b.T.Fatal(err)
	}
	return p
}

// Job sends a wish that starts a job and waits for its end.
func (b *Bed) Job(who coretest.Caller, action string, in any, confirm string) core.JobInfo {
	b.T.Helper()
	var j core.JobInfo
	who.Do(action, in, confirm, &j)
	return b.End(j.ID)
}

// End waits for a job, longer than the one of the kit.
func (b *Bed) End(id string) core.JobInfo {
	b.T.Helper()
	for end := time.Now().Add(6 * time.Minute); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if i, err := b.Jobs.Get(context.Background(), id); err == nil && i.EndedAt != "" {
			return i
		}
	}
	b.T.Fatal("the job did not end")
	return core.JobInfo{}
}
