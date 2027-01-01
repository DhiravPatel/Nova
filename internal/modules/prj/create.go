package prj

import (
	"database/sql"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/git"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	wgit "github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/prj"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

var stackWord = regexp.MustCompile(`^[a-z0-9.+#-]{0,30}$`)

// CreateIn makes a project from a template.
type CreateIn struct {
	Template string            `json:"template"`
	Name     string            `json:"name"`
	Answers  map[string]string `json:"answers,omitempty"`
	Git      *bool             `json:"git,omitempty"` // yes if missing
	// Anyway goes on although memory is short.
	Anyway bool `json:"anyway,omitempty"`
}

func (in CreateIn) Object() core.Object { return core.Object{Kind: "project", Name: in.Name} }

// Made names the new project; the job does the slow part.
type Made struct {
	Project string       `json:"project"`
	Job     core.JobInfo `json:"job"`
}

// Started is the result of the job that creates or starts a project.
type Started struct {
	Project string `json:"project"`
	Port    int    `json:"port,omitempty"`
	// Repository: made, without-commit (the person has no name for commits
	// yet), or empty.
	Repository string `json:"repository,omitempty"`
	// Asks are packages whose scripts wait for a decision.
	Asks int `json:"asks,omitempty"`
}

func size(n int64) string {
	if n >= 1<<30 {
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".0", "", 1)
	}
	return fmt.Sprintf("%d MB", n>>20)
}

func (m *Module) create(c *core.Ctx, in CreateIn) (Made, error) {
	t, err := m.template(in.Template)
	if err != nil {
		return Made{}, err
	}
	if !prj.NameRule.MatchString(in.Name) {
		return Made{}, fault.Invalid("name", "Use letters, digits and dashes.")
	}
	files, answers, err := t.fill(in.Name, in.Answers)
	if err != nil {
		return Made{}, err
	}
	delete(answers, "name")
	c.Note("template", t.ID)
	c.Note("version", t.Version)
	c.Note("answers", answers)
	parent := m.parent(c)
	room, err := core.Call[prj.Room](c, c.Worker(), "prj.room", prj.PlaceIn{Parent: parent})
	if err != nil {
		return Made{}, err
	}
	if need := int64(max(t.MemoryMB, t.BuildMB)) << 20; !in.Anyway && room.Memory >= 0 && room.Memory < need {
		f := fault.Spec("PRJ-01-E3").With("needs", need).With("free", room.Memory)
		f.Message = fmt.Sprintf("This template needs %s while building, and %s are free.", size(need), size(room.Memory))
		f.Next = "Choose a lighter template, stop something else, or build it on another machine. You can also try it anyway."
		return Made{}, f
	}
	folder, err := core.Call[prj.Folder](c, c.Worker(), "prj.create", prj.CreateIn{Parent: parent, Name: in.Name, Files: files})
	if err != nil {
		return Made{}, err
	}
	c.Note("folder", folder.Path)
	p := &Project{ID: core.NewID(), Name: in.Name, Dir: folder.Path, Account: c.Person.Account, Person: c.Person.ID, Source: "template", Origin: t.ID,
		Language: t.Stack.Language, Framework: t.Stack.Framework, State: creating, Missing: "dependencies", Trusted: true, CreatedAt: core.Now(), ActiveAt: core.Now()}
	if err := m.add(c, p, t.Parts); err != nil {
		return Made{}, err
	}
	c.Target = p.object()
	follow.Tell(c, "project.created", p.object(), core.Data{"language": p.Language, "framework": p.Framework, "template": t.ID, "folder": p.Dir})
	withGit := in.Git == nil || *in.Git
	job, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.create", Title: "Create “" + p.Name + "”", Object: p.object(), CanStop: true,
		StopEffect: "What exists so far stays, and you can keep or remove it.", Locks: []string{"project:" + p.ID}, Heavy: len(t.Dependencies) > 0}, func(j *core.Job) (any, error) {
		out := Started{Project: p.ID}
		if g, ok := m.gits(); ok && withGit {
			j.Step("Making the repository")
			if _, named, err := g.Init(j.Ctx, p.Dir); err != nil {
				j.Logf("The repository could not be made: %s", fault.From(err).Message)
			} else if named {
				out.Repository = "made"
			} else {
				out.Repository = "without-commit"
			}
		}
		asks, err := m.prepare(j, p.ID)
		out.Asks = asks
		if err != nil {
			return nil, about(err, p.ID)
		}
		if len(p.Parts) == 0 && len(t.Parts) == 0 {
			return out, nil
		}
		out.Port, err = m.launch(j.Ctx, m.get(p.ID), how{say: j.Step})
		if err != nil {
			return nil, about(err, p.ID)
		}
		return out, nil
	})
	if err != nil {
		_ = m.become(c, p.ID, incomplete, "dependencies")
	}
	return Made{p.ID, job}, err
}

// about tells the browser which project a failure belongs to.
func about(err error, id string) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.With("project", id)
	}
	return err
}

func (m *Module) add(c *core.Ctx, p *Project, parts []prj.Part) error {
	return m.change(c, func(tx *sql.Tx) error {
		if err := insert(tx, p); err != nil {
			return err
		}
		if x, ok := core.Use[interface {
			Made(*core.Ctx, *sql.Tx, core.Object) error
		}](m.k, "prm"); ok {
			if err := x.Made(c, tx, p.object()); err != nil {
				return err
			}
		}
		return setParts(tx, p.ID, parts)
	})
}

// open says what stands before the first start, without changing anything.
func (m *Module) open(c *core.Ctx, p *Project) (string, error) {
	if p.Missing == "choice" && !p.Decided {
		return "choice", nil
	}
	if !p.Trusted {
		return "trust", nil
	}
	r, err := m.runs()
	if err != nil {
		return "", err
	}
	n, err := r.Needs(c, p.short())
	if err != nil {
		return "", err
	}
	for _, x := range n.Needs {
		if x.Use == "" {
			return "runtime", nil
		}
	}
	for _, s := range n.Sets {
		if s.State == "missing" && s.Works {
			return "dependencies", nil
		}
	}
	l, err := m.lacks(c, p)
	if len(l) > 0 {
		return "variables", err
	}
	return "", err
}

// lacks lists the variables without which the project cannot start.
func (m *Module) lacks(c *core.Ctx, p *Project) ([]prj.Variable, error) {
	l, err := core.Call[[]prj.Variable](c, c.Worker(), "prj.variables", prj.DirIn{Dir: p.Dir})
	if err != nil {
		return nil, err
	}
	have, _, err := m.plain(c, p.ID, scr.Development)
	if err != nil {
		return nil, err
	}
	secrets := map[string]*scr.Secret{}
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		if secrets, err = s.Have(c, p.ID, scr.Development); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(l, func(v prj.Variable) bool {
		x, stored := have[v.Name]
		return v.Set || !v.Needed || stored && x != "" || secrets[v.Name] != nil && len(secrets[v.Name].Uses) > 0
	}), nil
}

// assessed looks again after something has changed.
func (m *Module) assessed(c *core.Ctx, id string) (View, error) {
	p := m.get(id)
	if p == nil {
		return View{}, fault.NotFound()
	}
	c.Target = p.object()
	if p.State == incomplete {
		miss, err := m.open(c, p)
		if err != nil {
			return View{}, err
		}
		next := incomplete
		if miss == "" {
			next = ready
		}
		if miss != p.Missing || next != p.State {
			if err := m.become(c, id, next, miss); err != nil {
				return View{}, err
			}
		}
	}
	return m.view(c, m.get(id)), nil
}

func notTrusted() error {
	return fault.New(409, "PRJ-NOT-TRUSTED", "This project is not trusted yet, so nothing of it is run.", "Look at it, then trust the project if you know where it comes from.")
}

// prepare provides what a project needs before it can start. Every step leaves
// something usable; the next attempt continues where this one ended.
func (m *Module) prepare(j *core.Job, id string) (asks int, err error) {
	p := m.get(id)
	if p == nil {
		return 0, fault.NotFound()
	}
	missing := p.Missing
	defer func() {
		now := m.get(id)
		if now == nil || now.State != creating && now.State != incomplete {
			return
		}
		next := ready
		if err != nil {
			next = incomplete
		} else {
			missing = ""
		}
		err = errors.Join(err, m.become(j.Ctx, id, next, missing))
	}()
	if p.Missing == "choice" && !p.Decided {
		return 0, fault.New(409, "PRJ-CHOICE", "It is not clear yet what kind of project this is.", "Choose it once on the page of the project.")
	}
	if !p.Trusted {
		missing = "trust"
		return 0, notTrusted()
	}
	r, err := m.runs()
	if err != nil {
		return 0, err
	}
	missing = "runtime"
	j.Step("Looking at the versions")
	n, err := r.Needs(j.Ctx, p.short())
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(n.Needs, func(x wrun.Need) bool { return x.Use == "" && x.Get == "" }) {
		// The project may be newer than the known list of versions.
		if _, err := core.Call[map[string]int](j.Ctx, j.Worker(), "run.refresh", struct{}{}); err == nil {
			if n, err = r.Needs(j.Ctx, p.short()); err != nil {
				return 0, err
			}
		}
	}
	for _, x := range n.Needs {
		if x.Use != "" {
			continue
		}
		if x.Get == "" {
			return 0, run.Missing(x)
		}
		if !j.Can("runtimes.install") {
			return 0, run.Missing(x)
		}
		j.Logf("%s %s is installed.", x.Name, x.Get)
		if _, err := r.InstallVersion(j, x.Lang, x.Get); err != nil {
			return 0, download(err)
		}
	}
	missing = "dependencies"
	if n, err = r.Needs(j.Ctx, p.short()); err != nil {
		return 0, err
	}
	if err := r.Environment(j, p.short(), n); err != nil {
		return 0, err
	}
	for _, s := range n.Sets {
		if s.State != "missing" {
			continue
		}
		if !s.Works {
			j.Logf("The dependencies of %s have to be installed in a terminal.", s.Manager)
			continue
		}
		out, err := r.InstallDeps(j, p.short(), run.DepsIn{Project: p.ID, Manager: s.Manager})
		if err != nil {
			return asks, download(err)
		}
		asks += len(out.Asks)
	}
	missing = "variables"
	l, err := m.lacks(j.Ctx, p)
	if err != nil {
		return asks, err
	}
	if len(l) > 0 {
		names := []string{}
		for _, v := range l {
			names = append(names, v.Name)
		}
		f := fault.Spec("PRJ-04-E3").With("variables", l)
		if len(l) == 1 {
			f.Message = "“" + names[0] + "” is not set."
		} else {
			f = fault.Spec("PRJ-02-E2").With("variables", l)
			f.Message = fmt.Sprintf("%d variables are needed before this can start: %s.", len(l), strings.Join(names[:min(len(names), 10)], ", "))
		}
		f.Next = "Fill them in on the page of the project."
		return asks, f
	}
	return asks, nil
}

// download turns a broken connection into the message of the specification.
func download(err error) error {
	var f *fault.Fault
	if errors.As(err, &f) && f.Code == "RUN-NETWORK" {
		return fault.Spec("PRJ-01-E1").WithDetail(f.Message + " " + f.Detail)
	}
	return err
}

// ---- bringing in -----------------------------------------------------------

// ImportIn makes a project of something that exists.
type ImportIn struct {
	Source  string      `json:"source"`            // folder, repository, archive
	Dir     safefs.Name `json:"dir,omitempty"`     // the folder or the archive
	Address string      `json:"address,omitempty"` // of the repository
	Name    string      `json:"name,omitempty"`
	Trusted bool        `json:"trusted,omitempty"`
	Split   string      `json:"split,omitempty"` // one (project with parts) or several
	Latest  bool        `json:"latest,omitempty"`
	Access  wgit.Access `json:"access,omitzero"`
}

func (in ImportIn) Object() core.Object { return core.Object{Kind: "project", Name: in.Name} }

type Imported struct {
	Projects []string      `json:"projects"`
	Job      *core.JobInfo `json:"job,omitempty"`
}

func (m *Module) look(c *core.Ctx, in LookIn) (LookOut, error) {
	out := LookOut{}
	var err error
	if out.Folder, err = core.Call[prj.Folder](c, c.Worker(), "prj.look", prj.DirIn{Dir: in.Dir}); err != nil {
		return out, err
	}
	for _, p := range m.list(func(p *Project) bool { return m.sees(c.Person, p) }) {
		if p.Dir == out.Path {
			out.Existing = p.ID
		} else if strings.HasPrefix(string(out.Path), string(p.Dir)+"/") {
			out.Within = p.Name
		}
	}
	out.Detection, err = core.Call[prj.Detection](c, c.Worker(), "prj.detect", prj.DirIn{Dir: out.Path})
	return out, err
}

func (m *Module) bringIn(c *core.Ctx, in ImportIn) (Imported, error) {
	switch {
	case in.Split != "" && in.Split != "one" && in.Split != "several":
		return Imported{}, fault.Invalid("split", "Choose one project or several.")
	case in.Name != "" && !prj.NameRule.MatchString(in.Name):
		return Imported{}, fault.Invalid("name", "Use letters, digits and dashes.")
	}
	c.Note("source", in.Source)
	c.Note("trusted", in.Trusted)
	job := func(title string, fn func(*core.Job) (safefs.Name, string, error)) (Imported, error) {
		i, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.import", Title: title, Object: in.Object(), CanStop: true, StopEffect: "Nothing is left behind."}, func(j *core.Job) (any, error) {
			dir, origin, err := fn(j)
			if err != nil {
				return nil, err
			}
			j.Step("Looking at the project")
			ids, err := m.adopt(j.Ctx, in, dir, origin)
			if err != nil {
				// The files are there, so the person can bring in the folder.
				return nil, withDir(err, dir)
			}
			_ = j.Record("done", core.Data{"folder": dir, "projects": ids})
			return Imported{Projects: ids}, nil
		})
		return Imported{Projects: []string{}, Job: &i}, err
	}
	switch in.Source {
	case "folder":
		c.Note("folder", in.Dir)
		ids, err := m.adopt(c, in, in.Dir, "")
		if len(ids) > 0 {
			c.Target = m.get(ids[0]).object()
		}
		return Imported{Projects: ids}, err
	case "archive":
		if in.Name == "" {
			in.Name = asName(strings.TrimSuffix(strings.TrimSuffix(string(in.Dir.Base()), path.Ext(string(in.Dir.Base()))), ".tar"))
		}
		c.Note("archive", in.Dir)
		parent := m.parent(c)
		return job("Unpack “"+in.Dir.Base().Display()+"”", func(j *core.Job) (safefs.Name, string, error) {
			j.Step("Unpacking")
			f, err := core.Call[prj.Folder](j.Ctx, j.Worker(), "prj.unpack", prj.UnpackIn{Archive: in.Dir, Parent: parent, Name: in.Name})
			return f.Path, in.Dir.Base().Display(), err
		})
	case "repository":
		a, err := wgit.ParseAddress(in.Address)
		if err != nil {
			return Imported{}, err
		}
		g, ok := m.gits()
		if !ok {
			return Imported{}, fault.Unavailable("git")
		}
		if in.Name == "" {
			in.Name = asName(a.Name)
		}
		c.Note("address", a.URL)
		parent := m.parent(c)
		return job("Get “"+a.Name+"”", func(j *core.Job) (safefs.Name, string, error) {
			o, err := g.Clone(j, git.CloneIn{Address: in.Address, Parent: parent, Name: in.Name, Latest: in.Latest, Access: in.Access})
			return o.Path, a.URL, err
		})
	}
	return Imported{}, fault.Invalid("source", "Choose a folder, a repository or an archive.")
}

func withDir(err error, dir safefs.Name) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.With("dir", dir)
	}
	return err
}

var badName = regexp.MustCompile(`[^A-Za-z0-9]+`)

// asName makes the name of a folder fit for a project.
func asName(s string) string {
	s = strings.Trim(badName.ReplaceAllString(s, "-"), "-")
	s = strings.Trim(s[:min(len(s), 63)], "-")
	if s == "" {
		return "project"
	}
	return s
}

type stack struct {
	language, framework string
	parts               []prj.Part
	unsure              bool
}

func joined(apps []prj.App) stack {
	s := stack{parts: []prj.Part{}}
	for i, a := range apps {
		if i == 0 {
			s.language, s.framework = a.Language, a.Framework
		}
		s.parts = append(s.parts, a.Parts...)
		s.unsure = s.unsure || len(a.Others) > 0
	}
	return s
}

// unsure asks the person to choose.
func unsure(apps []prj.App) error {
	for _, a := range apps {
		if len(a.Others) > 0 {
			f := fault.Spec("PRJ-05-E1").With("apps", apps)
			f.Message = fmt.Sprintf("This could be %s or %s.", label(a.Guess), label(a.Others[0]))
			return f
		}
	}
	return nil
}

func label(g prj.Guess) string {
	if g.Framework != "" && g.Framework != g.Language {
		return g.Framework + " (" + g.Language + ")"
	}
	return g.Language
}

// adopt writes the records for a folder. The folder itself stays as it is.
func (m *Module) adopt(c *core.Ctx, in ImportIn, dir safefs.Name, origin string) ([]string, error) {
	seen, err := m.look(c, LookIn{dir})
	if err != nil {
		return nil, err
	}
	if seen.Existing != "" {
		return nil, fault.New(409, "PRJ-EXISTS", "This folder is already a project.", "Open it in the list of projects.").With("project", seen.Existing)
	}
	name := in.Name
	if name == "" {
		name = asName(seen.Name)
	}
	type one struct {
		name string
		dir  safefs.Name
		stack
	}
	all := []one{{name, seen.Path, joined(seen.Apps)}}
	if in.Split == "several" && len(seen.Apps) > 1 {
		all = nil
		for _, a := range seen.Apps {
			d, n := seen.Path, name
			if a.Dir != "" {
				d, n = d.Join(safefs.Name(a.Dir)), asName(name+"-"+path.Base(a.Dir))
			}
			for i := range a.Parts {
				a.Parts[i].Dir = "" // it becomes the project itself
			}
			all = append(all, one{n, d, joined([]prj.App{a})})
		}
	}
	ids := []string{}
	for _, x := range all {
		p := &Project{ID: core.NewID(), Name: x.name, Dir: x.dir, Account: c.Person.Account, Person: c.Person.ID, Source: in.Source, Origin: origin, Language: x.language, Framework: x.framework,
			State: creating, Trusted: in.Trusted, ReadOnly: !seen.Mine && !seen.Writable, CreatedAt: core.Now(), ActiveAt: core.Now()}
		if x.unsure {
			p.Missing = "choice"
		}
		if err := m.add(c, p, x.parts); err != nil {
			return ids, err
		}
		ids = append(ids, p.ID)
		miss, err := m.open(c, m.get(p.ID))
		if err != nil {
			miss = "dependencies" // the next start looks again
		}
		state := incomplete
		if miss == "" {
			state = ready
		}
		if err := m.become(c, p.ID, state, miss); err != nil {
			return ids, err
		}
		c.Note("language", x.language)
		c.Note("framework", x.framework)
		follow.Tell(c, "project.imported", p.object(), core.Data{"source": in.Source, "language": x.language, "framework": x.framework, "folder": p.Dir})
	}
	return ids, nil
}

// forget removes the entry; the files are not touched.
func (m *Module) forget(c *core.Ctx, in ProjectIn) (struct{}, error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return struct{}{}, err
	}
	if p.Person != c.Person.ID && c.Person.Account != p.Account {
		return struct{}{}, otherAccount(p)
	}
	if p.live() || m.busy(p.ID) {
		return struct{}{}, stopFirst()
	}
	c.Note("folder", p.Dir)
	if err := m.erase(c, p, nil); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, nil
}

// undoFor is how long a new project can be taken back in one step. Later the
// way is to delete it, which needs more rights.
const undoFor = 24 * time.Hour

func (m *Module) undo(c *core.Ctx, in ProjectIn) (Gone, error) {
	p, err := m.own(c, in.Project)
	if err != nil {
		return Gone{}, err
	}
	at, err := time.Parse(time.RFC3339, p.CreatedAt)
	if p.Source != "template" || p.Person != c.Person.ID || err != nil || time.Since(at) > undoFor {
		return Gone{}, fault.New(409, "PRJ-UNDO", "This can only be taken back on the day on which the project was made from a template.", "Delete the project instead.")
	}
	if m.busy(p.ID) {
		return Gone{}, fault.New(409, "BUSY", "This project is being prepared right now.", "Stop that first.")
	}
	return m.away(c, c, p, true, c.Token())
}
