// Package run holds the operations of the Session Worker for language versions
// and dependencies.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/cal"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/run/weak"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module is the part of the worker that knows versions and dependencies.
type Module struct {
	Store *rt.Store
	Units *unit.Units
	State string // folder for what NOVA remembers
	Cache string // folder for what can be fetched again
	// Source of the weakness data, replaced by tests.
	Source   *weak.Source
	Calendar *cal.Source
	once     sync.Once
}

// Default is the module for the account of this process.
func Default() *Module {
	state := filepath.Dir(unit.Root())
	home, _ := os.UserHomeDir()
	m := &Module{State: state, Cache: filepath.Join(home, ".cache", "nova"), Units: &unit.Units{Root: unit.Root()}}
	root := filepath.Join(home, ".local", "share", "nova", "runtimes")
	if dev := os.Getenv("NOVA_DEV_ROOT"); dev != "" {
		m.Cache, root = filepath.Join(dev, "cache"), filepath.Join(dev, "runtimes")
	}
	if self, err := os.Executable(); err == nil {
		m.Units.Program = []string{self, "part"}
	}
	m.Store = rt.New(root)
	return m
}

type None struct{}

// Offer is a version of the catalogue as it stands on this server.
type Offer struct {
	Lang        string `json:"lang"`
	Version     string `json:"version"`
	Name        string `json:"name,omitempty"`
	LTS         bool   `json:"lts"`
	Recommended bool   `json:"recommended"`
	Supported   bool   `json:"supported"`
	End         string `json:"end"`
	Size        int64  `json:"size"`
	Installed   bool   `json:"installed"`
	NoBuild     bool   `json:"noBuild"`           // nothing for this processor
	Missing     string `json:"missing,omitempty"` // a library of the system
}

type Language struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Source string  `json:"source"`
	Offers []Offer `json:"offers"`
}

type Overview struct {
	Installed []Version  `json:"installed"`
	Languages []Language `json:"languages"`
	Checked   string     `json:"checked"`
	Free      int64      `json:"free"`
	StoreSize int64      `json:"storeSize"`
}

type Version struct {
	rt.Installed
	End       string `json:"end,omitempty"`
	Supported bool   `json:"supported"`
}

type VersionIn struct {
	Lang    string `json:"lang"`
	Version string `json:"version"`
}

type InstallMsg struct {
	Step      *Step         `json:"step,omitempty"`
	Installed *rt.Installed `json:"installed,omitempty"`
	Already   bool          `json:"already,omitempty"`
}

type DepsMsg struct {
	Step *Step    `json:"step,omitempty"`
	Out  *DepsOut `json:"out,omitempty"`
}

type DirIn struct {
	Dir     safefs.Name `json:"dir"`
	Project string      `json:"project"`
	// Chosen are the versions that were resolved before, by language.
	Chosen map[string]string `json:"chosen,omitempty"`
	Place  string            `json:"place,omitempty"` // of the environment for Python
}

// Need is what a project needs of one language.
type Need struct {
	Lang  string    `json:"lang"`
	Name  string    `json:"name"`
	Wish  string    `json:"wish"`           // as the project says it, "" if nothing
	File  string    `json:"file,omitempty"` // that decides
	Files []rt.Want `json:"files"`          // all files that say something
	Clash bool      `json:"clash"`          // they disagree
	Use   string    `json:"use,omitempty"`  // installed version
	Bin   string    `json:"bin,omitempty"`
	Get   string    `json:"get,omitempty"`   // to be installed
	Newer string    `json:"newer,omitempty"` // a later installed one fits too
}

type NeedsOut struct {
	Needs []Need `json:"needs"`
	Sets  []Set  `json:"sets"`
	// Confined: scripts of packages reach only the project while they run.
	Confined bool `json:"confined"`
	Env      *Env `json:"env,omitempty"` // of a project with Python
}

type SetIn struct {
	Dir     safefs.Name `json:"dir"`
	Lang    string      `json:"lang"`
	Version string      `json:"version"`
	// Undo puts back what the files held before Version was written.
	Undo []rt.Want `json:"undo,omitempty"`
}

type SetOut struct {
	Before []rt.Want `json:"before"`
}

type RemoveOut struct {
	Freed int64 `json:"freed"`
}

// Overview tells what is installed and what can be.
func (m *Module) Overview(ctx context.Context) Overview {
	now := time.Now()
	cat := m.Store.Catalogue
	o := Overview{Installed: []Version{}, Languages: []Language{}, Checked: cat.Checked, Free: freeSpace(existing(m.Store.Root)), StoreSize: size(filepath.Join(m.Cache, "packages"))}
	have := map[string]bool{}
	for _, i := range m.Store.List(ctx) {
		v := Version{Installed: i, Supported: true}
		if l, ok := cat.Language(i.Lang); ok {
			if r, ok := l.Find(i.Version); ok {
				v.End, v.Supported = r.End, r.Supported(now)
			} else if want, err := rt.ParseVersion(i.Version); err == nil {
				for _, r := range l.Versions { // the same line ends on the same day
					if x, err := rt.ParseVersion(r.Version); err == nil && x[0] == want[0] && (i.Lang == "node" || x[1] == want[1]) {
						v.End, v.Supported = r.End, r.Supported(now)
						break
					}
				}
			}
		}
		if !i.System {
			have[i.Lang+i.Version] = true
		}
		o.Installed = append(o.Installed, v)
	}
	for _, l := range cat.Languages {
		x := Language{ID: l.ID, Name: l.Name, Source: l.Source}
		for _, r := range l.Versions {
			f, ok := r.Files["linux/"+runtime.GOARCH]
			x.Offers = append(x.Offers, Offer{l.ID, r.Version, r.Name, r.LTS, r.Recommended, r.Supported(now), r.End, f.Size, have[l.ID+r.Version], !ok, r.Missing()})
		}
		recommend(x.Offers)
		o.Languages = append(o.Languages, x)
	}
	return o
}

// recommend moves the mark away from a version that does not work here to the
// best one that does: first with long support, then any other.
func recommend(l []Offer) {
	works := func(o Offer) bool { return o.Supported && !o.NoBuild && o.Missing == "" }
	i := slices.IndexFunc(l, func(o Offer) bool { return o.Recommended })
	if i < 0 || works(l[i]) {
		return
	}
	l[i].Recommended = false
	j := slices.IndexFunc(l, func(o Offer) bool { return works(o) && o.LTS })
	if j < 0 {
		j = slices.IndexFunc(l, works)
	}
	if j >= 0 {
		l[j].Recommended = true
	}
}

func existing(p string) string {
	for p != "/" {
		if _, err := os.Stat(p); err == nil {
			break
		}
		p = filepath.Dir(p)
	}
	return p
}

func size(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if i, err := e.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

func (m *Module) offered(in VersionIn) error {
	l, ok := m.Store.Catalogue.Language(in.Lang)
	if ok {
		_, ok = l.Find(in.Version)
	}
	if !ok {
		return fault.Invalid("version", "NOVA does not know this version.")
	}
	return nil
}

func (m *Module) Install(ctx context.Context, in VersionIn, step func(Step)) (rt.Installed, bool, error) {
	if err := m.offered(in); err != nil {
		return rt.Installed{}, false, err
	}
	for _, i := range m.Store.List(ctx) {
		if i.Lang == in.Lang && i.Version == in.Version && !i.System {
			return i, true, nil
		}
	}
	i, err := m.Store.Install(ctx, in.Lang, in.Version, func(n string, d, t int64) { step(Step{n, d, t}) })
	var lib rt.LibraryError
	switch {
	case errors.Is(err, rt.ErrChecksum), errors.Is(err, rt.ErrSignature):
		return i, false, fault.Spec("RUN-01-E1").WithDetail(err.Error())
	case errors.As(err, &lib):
		return i, false, fault.Spec("RUN-01-E2").With("library", lib.Library).WithDetail(lib.Library)
	case errors.Is(err, rt.ErrNoBuild):
		f := fault.Spec("RUN-01-E3")
		if l, _ := m.Store.Catalogue.Language(in.Lang); l.ID != "" {
			for _, r := range l.Versions {
				if _, ok := r.Files["linux/"+runtime.GOARCH]; ok {
					f = f.With("nearest", r.Version)
					break
				}
			}
		}
		return i, false, f
	case errors.Is(err, rt.ErrNoSpace):
		return i, false, fault.New(507, "RUN-NO-SPACE", "The disk is full.", "Free some space and try again.")
	case errors.Is(err, rt.ErrNetwork):
		return i, false, fault.New(502, "RUN-NETWORK", "The version could not be downloaded.", "Look at the connection of the server and try again.").WithDetail(err.Error())
	}
	return i, false, err
}

// Needs reads what a project says about versions and finds what fits here.
func (m *Module) Needs(ctx context.Context, d *safefs.Dir, in DirIn) NeedsOut {
	out := NeedsOut{Needs: []Need{}, Sets: m.Sets(d, in.Project), Confined: unit.CanConfine()}
	wants := rt.Wants(d)
	langs := []string{}
	for _, w := range wants {
		if !has(langs, w.Lang) {
			langs = append(langs, w.Lang)
		}
	}
	for _, s := range out.Sets {
		if !has(langs, s.Lang) {
			langs = append(langs, s.Lang)
		}
	}
	for n, lang := range map[string]string{"package.json": "node", "pyproject.toml": "python", "requirements.txt": "python"} {
		if i, err := d.Lstat(safefs.Name(n)); err == nil && i.Kind == safefs.File && !has(langs, lang) {
			langs = append(langs, lang)
		}
	}
	for _, lang := range langs {
		l, ok := m.Store.Catalogue.Language(lang)
		if !ok {
			continue
		}
		n := Need{Lang: lang, Name: l.Name, Files: []rt.Want{}}
		for _, w := range wants {
			if w.Lang == lang {
				n.Files = append(n.Files, w)
			}
		}
		var r rt.Range
		if len(n.Files) > 0 {
			n.Wish, n.File = n.Files[0].Text, n.Files[0].File
			var err error
			if r, err = rt.ParseRange(lang, n.Wish); err != nil {
				// Not understood is said, not guessed around.
				n.Get = ""
				out.Needs = append(out.Needs, n)
				continue
			}
		}
		have, get := m.Store.Resolve(ctx, lang, r)
		if have != nil {
			n.Use, n.Bin = have.Version, have.Path
			// What ran before keeps running; a newer one is only offered.
			if c := in.Chosen[lang]; c != "" && c != have.Version && l.Fits(r, c) {
				for _, i := range m.Store.List(ctx) {
					if i.Lang == lang && i.Version == c {
						n.Newer, n.Use, n.Bin = have.Version, c, i.Path
						break
					}
				}
			}
		} else if get != nil {
			n.Get = get.Version
		}
		n.Clash = clash(l, n)
		out.Needs = append(out.Needs, n)
	}
	for _, n := range out.Needs {
		if n.Lang != "python" {
			continue
		}
		e := m.EnvOf(d, in.Project, in.Place, n.Bin, n.Use)
		out.Env = &e
		for i, s := range out.Sets {
			// What was installed into an environment that is gone, broken or
			// of another version is not there for this project.
			if s.Lang == "python" && s.Works {
				switch {
				case !e.Usable() || e.State == EnvOther && !e.Yours:
					out.Sets[i].State = "missing"
				case s.State == "missing":
					out.Sets[i].State = "ok" // in a folder with another name
				}
			}
		}
	}
	return out
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// clash reports whether another file excludes the version that is used.
func clash(l rt.Language, n Need) bool {
	v := n.Use
	if v == "" {
		v = n.Get
	}
	for _, f := range n.Files {
		r, err := rt.ParseRange(l.ID, f.Text)
		if err == nil && v != "" && !l.Fits(r, v) {
			return true
		}
	}
	return false
}

// SetVersion writes the version file, or puts back what it held.
func (m *Module) SetVersion(d *safefs.Dir, in SetIn) (SetOut, error) {
	out := SetOut{Before: []rt.Want{}}
	if len(in.Undo) > 0 {
		err := rt.Restore(d, in.Lang, in.Version, in.Undo)
		if errors.Is(err, safefs.ErrChanged) {
			return out, fault.New(409, "RUN-CHANGED", "The version file was changed in the meantime.", "Choose the version again.")
		}
		return out, err
	}
	if _, ok := m.Store.Catalogue.Language(in.Lang); !ok {
		return out, fault.Invalid("lang", "NOVA does not know this language.")
	}
	if _, err := rt.ParseRange(in.Lang, in.Version); err != nil || in.Version == "" || strings.ContainsAny(in.Version, "\r\n\t") {
		return out, fault.Invalid("version", "Write a version such as 24.24.0, or a range such as >=22.")
	}
	b, err := rt.SetWant(d, in.Lang, in.Version)
	if b != nil {
		out.Before = b
	}
	return out, err
}

// Deps installs the dependencies of a project.
func (m *Module) Deps(ctx context.Context, in DepsIn, step func(Step)) (DepsOut, error) {
	if in.Memory <= 0 {
		in.Memory = Limit()
	}
	if err := in.place(); err != nil {
		return DepsOut{}, err
	}
	for _, a := range in.Allow {
		if i := lastAt(a); i < 1 || !packageRule.MatchString(a[:i]) {
			return DepsOut{}, fault.Invalid("allow", "This is not the name of a package.")
		}
	}
	switch in.Manager {
	case "npm":
		return m.installNPM(ctx, in, step)
	case "pip":
		return m.installPip(ctx, in, step)
	}
	return DepsOut{}, NoManager(in.Manager)
}

func lastAt(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '@' {
			return i
		}
	}
	return -1
}

// NoManager names a package manager that NOVA does not run.
func NoManager(n string) error {
	return fault.New(409, "RUN-NO-MANAGER", fmt.Sprintf("NOVA cannot install with “%s” yet.", n), "Install the dependencies in a terminal of the project. Everything else works as usual.").With("manager", n)
}

func inDir[Out any](n safefs.Name, fn func(*safefs.Dir) (Out, error)) (out Out, err error) {
	if err := n.CheckPath(); err != nil {
		return out, fault.Invalid("dir", "This is not a path.")
	}
	d, err := safefs.Open(n)
	if err != nil {
		return out, safefs.Fault(err, n)
	}
	defer d.Close()
	return fn(d)
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	m.registerWeak(r)
	m.registerUsage(r)
	ops.Handle(r, "run.calendar", func(c *ops.Call, _ None) ([]json.RawMessage, error) {
		l, err := m.calendar().Load(c)
		if err != nil {
			return nil, fault.New(502, "RUN-NETWORK", "The calendar of the languages could not be loaded.", "Look at the connection of the server, or bring it in from a file.").WithDetail(err.Error())
		}
		return l, nil
	})
	ops.Stream(r, "run.trial", func(c *ops.Call, in TrialIn, s *rpc.Stream) error {
		o, err := m.Trial(c, in, func(x Step) { _ = s.Send(TrialMsg{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(TrialMsg{Out: &o})
	})
	ops.Handle(r, "run.overview", func(c *ops.Call, _ None) (Overview, error) { return m.Overview(c), nil })
	ops.Handle(r, "run.refresh", func(c *ops.Call, _ None) (map[string]int, error) {
		n, err := m.Store.Refresh(c)
		if err != nil {
			return nil, fault.New(502, "RUN-NETWORK", "The list of versions could not be loaded.", "The versions that NOVA knows already can still be installed.").WithDetail(err.Error())
		}
		return map[string]int{"added": n}, nil
	})
	ops.Stream(r, "run.install", func(c *ops.Call, in VersionIn, s *rpc.Stream) error {
		i, already, err := m.Install(c, in, func(x Step) { _ = s.Send(InstallMsg{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(InstallMsg{Installed: &i, Already: already})
	})
	ops.Handle(r, "run.remove", func(c *ops.Call, in VersionIn) (RemoveOut, error) {
		n, err := m.Store.Remove(in.Lang, in.Version)
		if errors.Is(err, fs.ErrNotExist) {
			return RemoveOut{}, fault.NotFound()
		}
		return RemoveOut{n}, err
	})
	ops.Handle(r, "run.needs", func(c *ops.Call, in DirIn) (NeedsOut, error) {
		return inDir(in.Dir, func(d *safefs.Dir) (NeedsOut, error) { return m.Needs(c, d, in), nil })
	})
	ops.Handle(r, "run.set-version", func(c *ops.Call, in SetIn) (SetOut, error) {
		return inDir(in.Dir, func(d *safefs.Dir) (SetOut, error) { return m.SetVersion(d, in) })
	})
	ops.Stream(r, "run.deps", func(c *ops.Call, in DepsIn, s *rpc.Stream) error {
		o, err := m.Deps(c, in, func(x Step) { _ = s.Send(DepsMsg{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(DepsMsg{Out: &o})
	})
	ops.Stream(r, "run.env-make", func(c *ops.Call, in DepsIn, s *rpc.Stream) error {
		e, err := m.MakeEnv(c, in, func(x Step) { _ = s.Send(EnvMsg{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(EnvMsg{Env: &e})
	})
	ops.Handle(r, "run.env-remove", func(c *ops.Call, in DirIn) (RemoveOut, error) { return m.RemoveEnv(in) })
	ops.Stream(r, "run.check", func(c *ops.Call, in CheckIn, s *rpc.Stream) error {
		o, err := m.Check(c, in, func(x Step) { _ = s.Send(CheckMsg{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(CheckMsg{Out: &o})
	})
	ops.Stream(r, "run.relock", func(c *ops.Call, in DepsIn, s *rpc.Stream) error {
		return m.Relock(c, in, func(x Step) { _ = s.Send(DepsMsg{Step: &x}) })
	})
	ops.Handle(r, "run.deps-plan", func(c *ops.Call, in DepsIn) (PlanOut, error) {
		if in.Memory <= 0 {
			in.Memory = Limit()
		}
		return m.Plan(c, in)
	})
	ops.Handle(r, "run.deps-restore", func(c *ops.Call, in DepsIn) (None, error) { return None{}, m.Restore(in) })
	ops.Handle(r, "run.store-clear", func(c *ops.Call, _ None) (RemoveOut, error) {
		p := filepath.Join(m.Cache, "packages")
		n := size(p)
		return RemoveOut{n}, os.RemoveAll(p)
	})
}
