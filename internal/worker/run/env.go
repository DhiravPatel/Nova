package run

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Places of an environment.
const (
	Inside  = "inside"  // .venv in the project, where every other tool looks
	Central = "central" // a folder of NOVA, with a link in the project
)

// States of an environment.
const (
	EnvNone    = "none"
	EnvOK      = "ok"
	EnvBroken  = "broken"  // points to a version that is gone
	EnvForeign = "foreign" // was made for another folder or machine
	EnvOther   = "other"   // works, with another version than the project wants
)

// Env is the environment of a Python project: its own folder for packages.
type Env struct {
	State string `json:"state"`
	Place string `json:"place"` // where it is, or where it would be made
	Path  string `json:"path"`  // the folder, as the project sees it
	Name  string `json:"name"`  // of the folder in the project
	// Yours: the person made it under another name. NOVA uses it and makes
	// it anew only when it is asked to.
	Yours   bool   `json:"yours"`
	Version string `json:"version,omitempty"` // of the Python in it
	Bin     string `json:"bin,omitempty"`     // only if it can be used
	// Home is the folder of the Python that it was made with.
	Home string `json:"home,omitempty"`
}

// Usable: programs can run in it, also with another version.
func (e Env) Usable() bool { return e.State == EnvOK || e.State == EnvOther }

const (
	venv    = ".venv"
	venvCfg = "pyvenv.cfg"
)

// envs is the central folder, beside the versions themselves.
func (m *Module) envs() string { return filepath.Join(filepath.Dir(m.Store.Root), "envs") }

// central is the folder of one project in it.
func (m *Module) central(project string) string { return filepath.Join(m.envs(), project) }

var (
	cfgVersion = regexp.MustCompile(`^(\d{1,3}\.\d{1,3}(?:\.\d{1,3})?)`)
	activated  = regexp.MustCompile(`VIRTUAL_ENV=(?:\$\(cygpath )?["']?(/[^"'\r\n)]+)`)
)

func small(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil || !i.Mode().IsRegular() {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return ""
	}
	return string(b)
}

func sameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// examine reads what an environment says about itself. Nothing in it is run.
// bin and version are those that the project wants; empty means any.
func examine(path, bin, version string) (e Env, there bool) {
	e = Env{State: EnvNone, Path: path, Name: filepath.Base(path)}
	cfg := small(filepath.Join(path, venvCfg), 64<<10)
	if cfg == "" {
		if _, err := os.Lstat(path); err != nil {
			return e, false
		}
		// A link into a folder that is gone is an environment that broke; any
		// other folder of this name is none.
		if t, err := os.Readlink(path); err == nil && t != "" {
			e.State = EnvBroken
			return e, true
		}
		return e, false
	}
	made := ""
	for l := range strings.Lines(cfg) {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "home":
			e.Home = v
		case "version", "version_info":
			e.Version = cfgVersion.FindString(v)
		case "command":
			if i := strings.LastIndex(v, " /"); i >= 0 {
				made = v[i+1:]
			}
		}
	}
	// The scripts in it hold the folder that it was made for.
	if x := activated.FindStringSubmatch(small(filepath.Join(path, "bin", "activate"), 64<<10)); x != nil {
		made = strings.TrimSpace(x[1])
	}
	if made != "" && !sameFolder(made, path) {
		e.State = EnvForeign
		return e, true
	}
	python := filepath.Join(path, "bin", "python")
	if i, err := os.Stat(python); err != nil || !i.Mode().IsRegular() || i.Mode()&0o111 == 0 {
		e.State = EnvBroken
		return e, true
	}
	// An update of the system may have replaced 3.11 by 3.12 under the same
	// name; the packages then lie where the new one does not look.
	if real, err := filepath.EvalSymlinks(python); err == nil {
		if have := regexp.MustCompile(`^python(\d+\.\d+)$`).FindStringSubmatch(filepath.Base(real)); have != nil {
			if _, err := os.Stat(filepath.Join(path, "lib", "python"+have[1])); err != nil {
				e.State = EnvBroken
				return e, true
			}
		}
	}
	e.State, e.Bin = EnvOK, filepath.Join(path, "bin")
	if version != "" && e.Version != version && !sameFolder(e.Home, bin) {
		e.State = EnvOther
	}
	return e, true
}

// EnvOf finds the environment of a project. One that the person made under
// another name counts when there is none in the usual place.
func (m *Module) EnvOf(d *safefs.Dir, project, place, bin, version string) Env {
	if place != Central {
		place = Inside
	}
	p, err := d.Path()
	if err != nil {
		return Env{State: EnvNone, Place: place, Name: venv}
	}
	e, there := examine(filepath.Join(string(p), venv), bin, version)
	e.Place = place
	if there {
		if t, err := os.Readlink(e.Path); err != nil {
			e.Place = Inside
		} else if idRule.MatchString(project) && filepath.Clean(t) == m.central(project) {
			e.Place = Central
		} else {
			e.Place, e.Yours = Inside, true // a link of the person
		}
		return e
	}
	var own []string
	_ = d.Each(func(x safefs.Entry) error {
		if x.Kind == safefs.Folder && x.Name != venv && !strings.HasPrefix(string(x.Name), safefs.TempPrefix) {
			if i, err := os.Lstat(filepath.Join(string(p), string(x.Name), venvCfg)); err == nil && i.Mode().IsRegular() {
				own = append(own, string(x.Name))
			}
		}
		return nil
	})
	slices.Sort(own)
	for _, n := range own {
		if x, ok := examine(filepath.Join(string(p), n), bin, version); ok {
			x.Place, x.Yours = Inside, true
			return x
		}
	}
	return e
}

func envFault(e Env) error {
	f := fault.Spec("RUN-04-E1")
	if e.State == EnvForeign {
		f.Message = "This environment was made for another folder or another machine."
	}
	return f.With("state", e.State).With("path", e.Path)
}

//go:embed environment.py
var maker string

// makeEnv creates the environment anew. The earlier one is only deleted when
// the new one is there.
func (t *task) makeEnv(ctx context.Context, d *safefs.Dir) (Env, error) {
	none := Env{}
	p, err := d.Path()
	if err != nil {
		return none, err
	}
	link := filepath.Join(string(p), venv)
	target := link
	if t.in.Place != Central {
		t.in.Place = Inside
	} else {
		target = t.m.central(t.in.Project)
		if err := os.MkdirAll(t.m.envs(), 0o700); err != nil {
			return none, err
		}
	}
	// Only an environment is ever replaced, never another folder that happens
	// to have this name.
	if i, err := os.Lstat(link); err == nil && i.Mode()&fs.ModeSymlink == 0 {
		if _, err := os.Lstat(filepath.Join(link, venvCfg)); err != nil || !i.IsDir() {
			if f, err := os.ReadDir(link); err != nil || len(f) > 0 {
				return none, fault.New(409, "RUN-NAME-TAKEN", "“.venv” in this project is no environment of Python.", "Rename it, then try again.")
			}
		}
	}
	kept := map[string]string{}
	back := func() {
		for to, from := range kept {
			_ = os.RemoveAll(to)
			_ = os.Rename(from, to)
		}
	}
	for _, x := range slices.Compact([]string{link, target}) {
		if _, err := os.Lstat(x); err != nil {
			continue
		}
		aside := filepath.Join(filepath.Dir(x), string(safefs.TempName()))
		if err := os.Rename(x, aside); err != nil {
			back()
			return none, err
		}
		kept[x] = aside
	}
	write := []string{string(p)}
	if target != link {
		if err := os.Mkdir(target, 0o700); err != nil {
			back()
			return none, err
		}
		write = []string{target}
	}
	r, err := t.run(ctx, string(p), nil, []string{string(p)}, write, filepath.Join(t.bin, "python3"), "-I", "-c", maker, target)
	if err == nil && r.state.Reason != unit.ByExit {
		err = fault.New(409, "RUN-FAILED", "The environment for Python could not be made.", "Open the details; the last lines name the reason.").WithDetail(last(r.out+r.bad, 20))
	}
	if err == nil {
		// Kept out of every version control, without touching a file of the
		// person. Newer versions of Python do this themselves.
		err = os.WriteFile(filepath.Join(target, ".gitignore"), []byte("*\n"), 0o600)
	}
	if err == nil && target != link {
		if err = os.Symlink(target, link); err == nil {
			exclude(d)
		}
	}
	if err != nil {
		back()
		if target != link && kept[target] == "" {
			_ = os.RemoveAll(target)
		}
		if target == link && kept[link] == "" {
			_ = os.RemoveAll(link)
		}
		return none, err
	}
	for _, x := range kept {
		_ = os.RemoveAll(x)
	}
	if target == link {
		_ = os.RemoveAll(t.m.central(t.in.Project)) // it was there before
	}
	e, _ := examine(link, t.bin, t.in.Runtime)
	e.Place = t.in.Place
	if !e.Usable() {
		return e, envFault(e)
	}
	return e, nil
}

// exclude names the link in the list of this copy of the repository that is
// never committed. A link cannot carry a .gitignore of its own.
func exclude(d *safefs.Dir) {
	g, err := d.Sub(".git", true)
	if err != nil {
		return
	}
	defer g.Close()
	if _, err := g.Lstat("info"); errors.Is(err, fs.ErrNotExist) {
		_ = g.Mkdir("info", 0o755)
	}
	i, err := g.Sub("info", true)
	if err != nil {
		return
	}
	defer i.Close()
	b, err := rt.ReadFile(i, "exclude", 1<<20)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	s := string(b)
	for l := range strings.Lines(s) {
		if strings.TrimSpace(l) == "/"+venv {
			return
		}
	}
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	_, _ = i.WriteFile("exclude", strings.NewReader(s+"/"+venv+"\n"), safefs.WriteOptions{})
}

// environment returns the one to install into, made first if that is needed.
func (t *task) environment(ctx context.Context, d *safefs.Dir, step func(Step)) (Env, error) {
	e := t.m.EnvOf(d, t.in.Project, t.in.Place, t.bin, t.in.Runtime)
	moved := e.State != EnvNone && !e.Yours && t.in.Place != "" && e.Place != t.in.Place
	switch {
	case t.in.Fresh || moved:
	case e.Yours && e.Usable():
		return e, nil // the person decides about it
	case e.Yours && e.State != EnvNone:
		return e, envFault(e)
	case e.State == EnvOK:
		return e, nil
	}
	step(Step{Step: "environment"})
	return t.makeEnv(ctx, d)
}

// MakeEnv makes the environment of a project, without packages.
func (m *Module) MakeEnv(ctx context.Context, in DepsIn, step func(Step)) (Env, error) {
	in.Manager = "env"
	if in.Memory <= 0 {
		in.Memory = Limit()
	}
	if err := in.place(); err != nil {
		return Env{}, err
	}
	t, err := m.begin(in, "python")
	if err != nil {
		return Env{}, err
	}
	defer t.close()
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return Env{}, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	return t.environment(ctx, d, step)
}

func (in DepsIn) place() error {
	if in.Place != "" && in.Place != Inside && in.Place != Central {
		return fault.Invalid("place", "Choose inside the project or the central folder.")
	}
	return nil
}

// RemoveEnv deletes the environment that NOVA made for a project.
func (m *Module) RemoveEnv(in DirIn) (RemoveOut, error) {
	if !idRule.MatchString(in.Project) {
		return RemoveOut{}, fault.NotFound()
	}
	return inDir(in.Dir, func(d *safefs.Dir) (RemoveOut, error) {
		e := m.EnvOf(d, in.Project, in.Place, "", "")
		if e.State == EnvNone {
			return RemoveOut{}, fault.NotFound()
		}
		if e.Yours {
			return RemoveOut{}, fault.New(409, "RUN-ENV-YOURS", "You made this environment yourself.", "Delete it in the files if you no longer need it.")
		}
		n := size(m.central(in.Project))
		if e.Place == Inside {
			n += size(e.Path)
		}
		err := os.RemoveAll(e.Path)
		if e.Place == Central {
			err = errors.Join(err, os.RemoveAll(m.central(in.Project)))
		}
		_ = os.Remove(m.noteFile(in.Project, "pip"))
		return RemoveOut{n}, err
	})
}
