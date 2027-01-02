// Package run is the RUN module of Core: language versions in the person's own
// folder, the version of each project, and its dependencies.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Project is what this module has to know about a project.
type Project struct {
	ID, Name string
	Dir      safefs.Name
	Account  string
	Trusted  bool
}

func (p Project) object() core.Object {
	return core.Object{Kind: "project", ID: p.ID, Name: p.Name, Project: p.ID}
}

// Projects is offered by the PRJ module as "run.projects".
type Projects interface {
	// ProjectOf returns a project that the person may see. With write it must
	// also belong to the person's Linux account.
	ProjectOf(c *core.Ctx, id string, write bool) (Project, error)
	// ByFolder finds the project of a folder, among those the person may see.
	ByFolder(c *core.Ctx, dir safefs.Name) (Project, bool)
	// OfAccount lists the projects in the folders of a Linux account.
	OfAccount(ctx context.Context, account string) ([]Project, error)
}

const (
	setEnd     = "run.warn-before-end-of-support"
	setScripts = "run.install-scripts-of-packages"
	setStore   = "run.shared-package-store"
	setLevel   = "run.weakness-level"
	long       = 5 * time.Minute
)

var steps = []string{`
CREATE TABLE run_choices (
  project TEXT NOT NULL, lang TEXT NOT NULL, version TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (project, lang)
) STRICT, WITHOUT ROWID;
CREATE TABLE run_findings (
  project TEXT NOT NULL, manager TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,
  PRIMARY KEY (project, manager)
) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE run_projects (project TEXT NOT NULL PRIMARY KEY, value TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE run_weak (
  project TEXT NOT NULL PRIMARY KEY, at TEXT NOT NULL, tried TEXT NOT NULL, problem TEXT NOT NULL, result TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE run_accepted (
  project TEXT NOT NULL, weakness TEXT NOT NULL, package TEXT NOT NULL, kind TEXT NOT NULL,
  reason TEXT NOT NULL, until TEXT NOT NULL, person TEXT NOT NULL, name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (project, weakness, package)
) STRICT, WITHOUT ROWID;
CREATE TABLE run_calendar (id INTEGER NOT NULL PRIMARY KEY CHECK (id=1), value TEXT NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE run_dates (
  lang TEXT NOT NULL, line TEXT NOT NULL, day TEXT NOT NULL, reason TEXT NOT NULL, person TEXT NOT NULL, name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (lang, line)
) STRICT, WITHOUT ROWID;
CREATE TABLE run_later (
  project TEXT NOT NULL, lang TEXT NOT NULL, line TEXT NOT NULL, until TEXT NOT NULL, reason TEXT NOT NULL,
  person TEXT NOT NULL, name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (project, lang)
) STRICT, WITHOUT ROWID;
CREATE TABLE run_told (project TEXT NOT NULL, what TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (project, what)) STRICT, WITHOUT ROWID;
CREATE TABLE run_trash (account TEXT NOT NULL PRIMARY KEY, until TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

// tables hold something for each project.
var tables = []string{"run_choices", "run_findings", "run_projects", "run_weak", "run_accepted", "run_later", "run_told"}

// Module is offered as "run".
type Module struct{ k *core.Kernel }

// ---- inputs and answers ----------------------------------------------------

type VersionIn struct {
	Lang    string `json:"lang"`
	Version string `json:"version"`
}

func (in VersionIn) Object() core.Object {
	return core.Object{Kind: "runtime", ID: in.Lang + " " + in.Version, Name: name(in.Lang) + " " + in.Version}
}

func name(lang string) string {
	if l, ok := rt.Built().Language(lang); ok {
		return l.Name
	}
	return lang
}

type ProjectIn struct {
	Project string `json:"project"`
}

func (in ProjectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type User struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Lang    string `json:"lang"`
	Version string `json:"version"`
}

type Installed struct {
	run.Version
	EndsSoon bool   `json:"endsSoon"`
	Users    []User `json:"users"`
}

type ListOut struct {
	Installed []Installed    `json:"installed"`
	Languages []run.Language `json:"languages"`
	Checked   string         `json:"checked"`
	Free      int64          `json:"free"`
	StoreSize int64          `json:"storeSize"`
}

type SetIn struct {
	Project string    `json:"project"`
	Lang    string    `json:"lang"`
	Version string    `json:"version"`
	Undo    []rt.Want `json:"undo,omitempty"`
}

func (in SetIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type LangIn struct {
	Project string `json:"project"`
	Lang    string `json:"lang"`
}

func (in LangIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type DepsIn struct {
	Project string `json:"project"`
	Manager string `json:"manager"`
	// Mode: locked (exactly as locked) or update, which needs Plan.
	Mode    string   `json:"mode,omitempty"`
	Plan    string   `json:"plan,omitempty"`
	Scripts string   `json:"scripts,omitempty"`
	Allow   []string `json:"allow,omitempty"`
	Gentle  bool     `json:"gentle,omitempty"`
	Build   bool     `json:"build,omitempty"`

	fresh bool // the environment for Python is made anew first
}

func (in DepsIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type NeedsOut struct {
	run.NeedsOut
	Last map[string]run.DepsOut `json:"last"` // result of the last installation by manager
}

// ---- actions ---------------------------------------------------------------

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	err := errors.Join(
		k.Migrate("RUN", steps),
		k.Setting(core.SettingDef{Key: setEnd, Kind: core.Int, Default: 180, Min: 30, Max: 365, Unit: "days"}),
		k.Setting(core.SettingDef{Key: setScripts, Kind: core.Choice, Default: "ask", Options: []string{"allow", "ask", "never"}}),
		k.Setting(core.SettingDef{Key: setStore, Kind: core.Int, Default: 5, Min: 0, Max: 100, Unit: "GB"}),
		k.Setting(core.SettingDef{Key: setLevel, Kind: core.Choice, Default: "high", Options: []string{"low", "moderate", "high", "critical"}}),
	)
	if err != nil {
		return err
	}
	m := &Module{k}
	k.Provide("run", m)
	k.Provide("run.weaknesses", Weaknesses(offered{m}))
	k.Provide("run.support", Supports(offered{m}))
	k.EventsNeed("RUN", "runtimes.read")
	// What is about a project is only for those who may see it.
	k.EventsSee("RUN", func(p *core.Person, e core.Event) bool {
		return e.Object.Project == "" || k.MayIn(p, "projects.read", e.Object.Project)
	})
	m.environments(k)
	m.support(k)
	m.unused(k)
	m.weaknesses(k)
	m.upgrades(k)
	k.OnStart(func(context.Context) error {
		k.Every(time.Hour, m.daily)
		return nil
	})

	core.Handle(k, core.Action{Name: "runtimes.list", Feature: "RUN-01", Permission: "runtimes.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) (ListOut, error) { return m.list(c) })
	core.Handle(k, core.Action{Name: "runtimes.refresh", Feature: "RUN-01", Quiet: true, Timeout: long}, func(c *core.Ctx, _ struct{}) (map[string]int, error) {
		return core.Call[map[string]int](c, c.Worker(), "run.refresh", struct{}{})
	})
	core.Handle(k, core.Action{Name: "runtimes.install", Feature: "RUN-01"}, func(c *core.Ctx, in VersionIn) (core.JobInfo, error) {
		if in.Lang == "" || in.Version == "" || len(in.Version) > 32 {
			return core.JobInfo{}, fault.Invalid("version", "Choose a version from the list.")
		}
		return k.Jobs.Start(c, core.JobSpec{Kind: "runtimes.install", Title: "Install " + in.Object().Name, Object: in.Object(), CanStop: true,
			StopEffect: "Nothing is left behind."}, func(j *core.Job) (any, error) {
			i, err := m.InstallVersion(j, in.Lang, in.Version)
			if err != nil {
				return nil, err
			}
			return i, nil
		})
	})
	core.Handle(k, core.Action{Name: "runtimes.remove", Feature: "RUN-01", Timeout: long}, func(c *core.Ctx, in VersionIn) (run.RemoveOut, error) {
		// It goes to the trash for a week (RUN-06), unless somebody uses it.
		t, err := m.discard(c, ItemIn{run.KindVersion, in.Lang + " " + in.Version})
		if err == nil {
			c.Note("language", in.Lang)
			c.Note("version", in.Version)
			c.Note("size", t.Size)
		}
		return run.RemoveOut{Freed: t.Size}, err
	})
	core.Handle(k, core.Action{Name: "runtimes.store.clear", Feature: "RUN-03", Permission: "runtimes.install", Timeout: long}, func(c *core.Ctx, _ struct{}) (run.RemoveOut, error) {
		return core.Call[run.RemoveOut](c, c.Worker(), "run.store-clear", struct{}{})
	})

	core.Handle(k, core.Action{Name: "projects.runtimes", Feature: "RUN-02", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, in ProjectIn) (NeedsOut, error) {
		p, err := m.project(c, in.Project, false)
		if err != nil {
			return NeedsOut{}, err
		}
		n, err := m.Needs(c, p)
		return NeedsOut{n, m.last(c, p.ID)}, err
	})
	core.Handle(k, core.Action{Name: "projects.runtimes.set", Feature: "RUN-02"}, func(c *core.Ctx, in SetIn) (run.SetOut, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return run.SetOut{}, err
		}
		c.Target = p.object()
		out, err := core.Call[run.SetOut](c, c.Worker(), "run.set-version", run.SetIn{Dir: p.Dir, Lang: in.Lang, Version: in.Version, Undo: in.Undo})
		if err != nil {
			return out, err
		}
		old := ""
		for _, w := range out.Before {
			old = w.Text
			break
		}
		version := in.Version
		if len(in.Undo) > 0 {
			old, version = in.Version, in.Undo[0].Text
		}
		c.Note("old", old)
		c.Note("new", version)
		m.forgetChoice(c, p.ID, in.Lang)
		follow.Tell(c, "project.runtime-changed", c.Target, core.Data{"language": in.Lang, "version": version})
		return out, nil
	})
	core.Handle(k, core.Action{Name: "projects.runtimes.newer", Feature: "RUN-02"}, func(c *core.Ctx, in LangIn) (run.NeedsOut, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return run.NeedsOut{}, err
		}
		c.Target = p.object()
		before, err := m.Needs(c, p)
		if err != nil {
			return before, err
		}
		m.forgetChoice(c, p.ID, in.Lang)
		after, err := m.Needs(c, p)
		for i, n := range after.Needs {
			if n.Lang == in.Lang && i < len(before.Needs) {
				c.Note("old", before.Needs[i].Use)
				c.Note("new", n.Use)
				follow.Tell(c, "project.runtime-changed", c.Target, core.Data{"language": in.Lang, "version": n.Use})
			}
		}
		return after, err
	})

	core.Handle(k, core.Action{Name: "projects.dependencies.plan", Feature: "RUN-03", Risk: core.View, Timeout: long}, func(c *core.Ctx, in DepsIn) (run.PlanOut, error) {
		_, w, err := m.depsIn(c, in)
		if err != nil {
			return run.PlanOut{}, err
		}
		return core.Call[run.PlanOut](c, c.Worker(), "run.deps-plan", w)
	})
	core.Handle(k, core.Action{Name: "projects.dependencies.install", Feature: "RUN-03"}, func(c *core.Ctx, in DepsIn) (core.JobInfo, error) {
		p, _, err := m.depsIn(c, in)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object()
		return k.Jobs.Start(c, core.JobSpec{Kind: "projects.dependencies", Title: fmt.Sprintf("Install dependencies of “%s”", p.Name), Object: p.object(), CanStop: true, Heavy: true,
			StopEffect: "The dependencies stay incomplete until you install them again.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
			o, err := m.InstallDeps(j, p, in)
			if err != nil {
				return nil, err
			}
			return o, nil
		})
	})
	core.Handle(k, core.Action{Name: "projects.dependencies.restore", Feature: "RUN-03"}, func(c *core.Ctx, in ProjectIn) (struct{}, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return struct{}{}, err
		}
		c.Target = p.object()
		return core.Call[struct{}](c, c.Worker(), "run.deps-restore", run.DepsIn{Project: p.ID, Dir: p.Dir, Manager: "npm"})
	})
	k.On("project.deleted", func(ctx context.Context, e core.Event) {
		for _, t := range tables {
			_, _ = k.Records.Exec(ctx, "DELETE FROM "+t+" WHERE project=?", e.Object.ID)
		}
	})
	return nil
}

func (m *Module) projects() (Projects, error) {
	p, ok := core.Use[Projects](m.k, "run.projects")
	if !ok {
		return nil, fault.Unavailable("projects")
	}
	return p, nil
}

func (m *Module) project(c *core.Ctx, id string, write bool) (Project, error) {
	ps, err := m.projects()
	if err != nil {
		return Project{}, err
	}
	return ps.ProjectOf(c, id, write)
}

func (m *Module) list(c *core.Ctx) (ListOut, error) {
	o, err := core.Call[run.Overview](c, c.Worker(), "run.overview", struct{}{})
	if err != nil {
		return ListOut{}, err
	}
	users, err := m.users(c, c.Person.Account)
	if err != nil {
		return ListOut{}, err
	}
	out := ListOut{Installed: []Installed{}, Languages: o.Languages, Checked: o.Checked, Free: o.Free, StoreSize: o.StoreSize}
	dates, err := m.dates(c)
	if err != nil {
		return ListOut{}, err
	}
	calendar, now, lead := m.calendar(c), time.Now(), m.k.Settings.Int(setEnd)
	for _, i := range o.Installed {
		// The calendar may be later than the list of downloads.
		if u := use(&[]UsedLine{}, calendar, dates, i.Lang, i.Version, now, lead); u.End != "" {
			i.End = u.End
		}
		stage, _ := stageOf(i.End, now, lead)
		x := Installed{Version: i, EndsSoon: stage != fine && stage != unknown, Users: []User{}}
		for _, u := range users {
			if u.Lang == i.Lang && u.Version == i.Version {
				x.Users = append(x.Users, u)
			}
		}
		out.Installed = append(out.Installed, x)
	}
	return out, nil
}

// users lists which project of an account uses which version.
func (m *Module) users(ctx context.Context, account string) ([]User, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, nil // without the module there are no projects
	}
	list, err := ps.OfAccount(ctx, account)
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT project, lang, version FROM run_choices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Lang, &u.Version); err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(list, func(p Project) bool { return p.ID == u.ID }); i >= 0 {
			u.Name = list[i].Name
			out = append(out, u)
		}
	}
	return out, rows.Err()
}

func (m *Module) forgetChoice(ctx context.Context, project, lang string) {
	_, _ = m.k.Records.Exec(ctx, `DELETE FROM run_choices WHERE project=? AND lang=?`, project, lang)
}

// Needs tells which versions a project needs and which one it gets. The choice
// is remembered, so that a later installation changes nothing by itself.
func (m *Module) Needs(c *core.Ctx, p Project) (run.NeedsOut, error) {
	return m.needs(c, c.Worker(), p)
}

// needsOf asks the worker of the account that the project belongs to.
func (m *Module) needsOf(c *core.Ctx, p Project) (run.NeedsOut, error) {
	return m.needs(c, c.WorkerOf(p.Account), p)
}

func (m *Module) needs(c *core.Ctx, w core.Part, p Project) (run.NeedsOut, error) {
	chosen := map[string]string{}
	rows, err := m.k.DB().QueryContext(c, `SELECT lang, version FROM run_choices WHERE project=?`, p.ID)
	if err != nil {
		return run.NeedsOut{}, err
	}
	for rows.Next() {
		var l, v string
		if err := rows.Scan(&l, &v); err != nil {
			rows.Close()
			return run.NeedsOut{}, err
		}
		chosen[l] = v
	}
	rows.Close()
	out, err := core.Call[run.NeedsOut](c, w, "run.needs", run.DirIn{Dir: p.Dir, Project: p.ID, Chosen: chosen, Place: m.place(c, p.ID)})
	if err != nil {
		return out, err
	}
	// Somebody who looks from another account has other versions.
	if c.Person == nil || c.Person.Account == p.Account {
		for _, n := range out.Needs {
			if n.Use != "" && chosen[n.Lang] != n.Use {
				_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO run_choices VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET version=excluded.version, at=excluded.at`, p.ID, n.Lang, n.Use, core.Now())
			}
		}
	}
	return out, err
}

// Missing is the message for a version that has to be installed first.
func Missing(n run.Need) error {
	wish := n.Wish
	if wish == "" {
		wish = n.Get
	}
	f := fault.Spec("RUN-02-E1").With("lang", n.Lang).With("version", n.Get)
	f.Message = "This project needs " + strings.TrimSpace(n.Name+" "+wish) + ", which is not installed here."
	if n.Get == "" {
		f.Next = "NOVA has no version that fits. Choose another one for this project."
	}
	return f
}

var stepText = map[string]string{"downloading": "Downloading", "signature": "Checking the signature", "unpacking": "Unpacking", "testing": "Trying it out",
	"installing": "Installing packages", "scripts": "Running the allowed scripts", "weaknesses": "Looking for known weaknesses", "environment": "Preparing the environment",
	"locking": "Writing the lock file anew", "check": "Running the check of the project", "copying": "Copying the project", "reading": "Reading the lock files", "asking": "Comparing with the weakness data", "details": "Reading the details", "before": "Trying the present version for comparison"}

func say(j *core.Job, s *run.Step) {
	t := stepText[s.Step]
	if t == "" {
		t = s.Step
	}
	j.Step(t)
	if s.Total > 0 {
		j.Progress(s.Done, s.Total, "bytes")
	}
}

// InstallVersion adds a version inside of a job.
func (m *Module) InstallVersion(j *core.Job, lang, version string) (rt.Installed, error) {
	var out *rt.Installed
	already := false
	err := follow.Each(j.Ctx, j.Worker(), "run.install", run.VersionIn{Lang: lang, Version: version}, func(x run.InstallMsg) {
		if x.Step != nil {
			say(j, x.Step)
		}
		if x.Installed != nil {
			out, already = x.Installed, x.Already
		}
	})
	if err != nil {
		return rt.Installed{}, err
	}
	if out == nil {
		return rt.Installed{}, errors.New("the worker gave no result")
	}
	d := core.Data{"language": lang, "version": version, "source": out.Source, "checksum": out.SHA256}
	_ = j.Record("done", d)
	if !already {
		j.EmitFor("runtime.installed", VersionIn{lang, version}.Object(), core.Data{"language": lang, "version": version, "size": out.Size})
	}
	return *out, nil
}

func (m *Module) depsIn(c *core.Ctx, in DepsIn) (Project, run.DepsIn, error) {
	var w run.DepsIn
	if in.Mode != "" && in.Mode != "locked" && in.Mode != "update" {
		return Project{}, w, fault.Invalid("mode", "Choose “exactly as locked” or “update”.")
	}
	p, err := m.project(c, in.Project, true)
	if err != nil {
		return p, w, err
	}
	if !p.Trusted {
		return p, w, fault.New(409, "PRJ-NOT-TRUSTED", "Installing dependencies runs code of this project, and it is not trusted yet.", "Look at it, then trust the project if you know where it comes from.")
	}
	set := m.k.Settings.String(setScripts)
	switch in.Scripts {
	case "":
		in.Scripts = set
	case "allow", "ask":
		if set == "never" {
			return p, w, fault.New(403, "RUN-SCRIPTS-OFF", "Scripts of packages are switched off on this server.", "An administrator can change this in the settings.")
		}
	case "never":
	default:
		return p, w, fault.Invalid("scripts", "Choose to allow known packages, to be asked, or never.")
	}
	if in.Scripts == "never" && len(in.Allow) > 0 {
		return p, w, fault.New(403, "RUN-SCRIPTS-OFF", "Scripts of packages are switched off on this server.", "An administrator can change this in the settings.")
	}
	needs, err := m.Needs(c, p)
	if err != nil {
		return p, w, err
	}
	i := slices.IndexFunc(needs.Sets, func(s run.Set) bool { return s.Manager == in.Manager })
	if i < 0 {
		return p, w, fault.Invalid("manager", "This project has no such list of dependencies.")
	}
	s := needs.Sets[i]
	if !s.Works {
		return p, w, run.NoManager(s.Manager)
	}
	for _, n := range needs.Needs {
		if n.Lang == s.Lang {
			if n.Use == "" {
				return p, w, Missing(n)
			}
			w.Runtime = n.Use
		}
	}
	w.Project, w.Dir, w.Manager, w.Scripts, w.Allow, w.Plan, w.Gentle, w.Build = p.ID, p.Dir, in.Manager, in.Scripts, in.Allow, in.Plan, in.Gentle, in.Build
	w.Level, w.StoreMB = m.k.Settings.String(setLevel), int64(m.k.Settings.Int(setStore))<<10
	w.Place, w.Fresh = m.place(c, p.ID), in.fresh
	if in.Mode != "update" {
		w.Plan = ""
	}
	return p, w, nil
}

// InstallDeps installs dependencies inside of a job.
func (m *Module) InstallDeps(j *core.Job, p Project, in DepsIn) (run.DepsOut, error) {
	_, w, err := m.depsIn(j.Ctx, in)
	if err != nil {
		return run.DepsOut{}, err
	}
	if in.Mode == "update" && in.Plan == "" {
		return run.DepsOut{}, fault.Invalid("plan", "Look at the changes first.")
	}
	var out *run.DepsOut
	err = follow.Each(j.Ctx, j.Worker(), "run.deps", w, func(x run.DepsMsg) {
		if x.Step != nil {
			say(j, x.Step)
		}
		if x.Out != nil {
			out = x.Out
		}
	})
	if err != nil {
		return run.DepsOut{}, err
	}
	if out == nil {
		return run.DepsOut{}, errors.New("the worker gave no result")
	}
	mode := in.Mode
	if mode == "" {
		mode = "locked"
	}
	_ = j.Record("done", core.Data{"project": p.ID, "mode": mode, "packages": out.Changed, "scripts": out.Ran})
	m.remember(j.Ctx, p.ID, *out)
	follow.Tell(j.Ctx, "project.dependencies-installed", p.object(), core.Data{"manager": out.Manager, "count": out.Changed, "weaknesses": len(out.Weaknesses)})
	return *out, nil
}

// remember keeps the summary, so that it can be read again later.
func (m *Module) remember(ctx context.Context, project string, o run.DepsOut) {
	b, _ := json.Marshal(o)
	_, err := m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO run_findings VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at, result=excluded.result`, project, o.Manager, core.Now(), string(b))
	if err != nil {
		m.k.Log.Error("result of an installation could not be stored", "err", err)
	}
}

func (m *Module) last(ctx context.Context, project string) map[string]run.DepsOut {
	out := map[string]run.DepsOut{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT manager, result FROM run_findings WHERE project=?`, project)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n, r string
		var o run.DepsOut
		if rows.Scan(&n, &r) == nil && json.Unmarshal([]byte(r), &o) == nil {
			out[n] = o
		}
	}
	return out
}

// Bins are the folders that come first in the search path of a project.
func (m *Module) Bins(c *core.Ctx, p Project) []string {
	out := []string{}
	n, err := m.Needs(c, p)
	if err != nil {
		return out
	}
	// Programs of an environment come before those of the version itself, as
	// if it had been activated.
	if n.Env != nil && n.Env.Usable() && n.Env.Bin != "" {
		out = append(out, n.Env.Bin)
	}
	for _, x := range n.Needs {
		if x.Bin != "" {
			out = append(out, x.Bin)
		}
	}
	return out
}
