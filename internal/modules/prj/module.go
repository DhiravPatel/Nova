// Package prj is the PRJ module of Core: the records of projects, their life
// cycle, their ports, and who may see them. Everything that touches files or
// programs happens in the Session Worker (internal/worker/prj).
package prj

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/git"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	setFolder = "prj.projects-folder"
	setRange  = "prj.port-range-for-projects"
	setBoot   = "prj.start-with-the-server"
	long      = 5 * time.Minute
)

// Module keeps all records in memory as well, see store.go.
type Module struct {
	k       *core.Kernel
	gallery []Template

	write    sync.Mutex // one change of the records after the other
	mu       sync.RWMutex
	all      map[string]*Project
	followed map[string]bool // accounts whose parts are watched
	starting map[string]*attempt
	ears     map[chan struct{}]bool
	due      map[string]bool // whose readiness is looked at again in a moment
}

type attempt struct{ cancel context.CancelFunc }

// ---- inputs and answers ----------------------------------------------------

type ProjectIn struct {
	Project string `json:"project"`
}

func (in ProjectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

// NamedIn is for actions that interrupt or remove: the person confirms the
// name, and the name must be the one of the project.
type NamedIn struct {
	Project string   `json:"project"`
	Name    string   `json:"name"`
	Parts   []string `json:"parts,omitempty"`
}

func (in NamedIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Name: in.Name, Project: in.Project}
}

// View is a project as the browser gets it.
type View struct {
	*Project
	Owner string  `json:"owner"`
	Mine  bool    `json:"mine"` // same Linux account, so everything works
	Busy  bool    `json:"busy"` // is being started
	Runs  bool    `json:"runs"` // may start and stop it, also from another account (PRJ-07)
	Ports []Entry `json:"ports"`
}

type ListOut struct {
	Projects []View `json:"projects"`
}

type EditIn struct {
	Project   string      `json:"project"`
	Name      *string     `json:"name,omitempty"`
	Language  *string     `json:"language,omitempty"`
	Framework *string     `json:"framework,omitempty"`
	Parts     *[]prj.Part `json:"parts,omitempty"`
	AutoStart *bool       `json:"autoStart,omitempty"`
	// Detected gives up the person's own values.
	Detected bool `json:"detected,omitempty"`
}

func (in EditIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type TrustIn struct {
	Project string `json:"project"`
	Trusted bool   `json:"trusted"`
}

func (in TrustIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

// LogIn follows the output of one part. Its answers have the shape that the
// log view of the interface knows (logs.Message).
type LogIn struct {
	Project string `json:"project"`
	Part    string `json:"part"`
	logs.UnitAsk
}

func (in LogIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type PortIn struct {
	Project string `json:"project"`
	Part    string `json:"part"`
	Port    int    `json:"port,omitempty"` // 0: a free one
}

func (in PortIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type PortOut struct {
	Port int `json:"port"`
	// Restart: the running program still uses the old one.
	Restart bool `json:"restart"`
}

type PortRow struct {
	Entry
	Project string `json:"project"`
	Of      string `json:"projectName"`
	// Addresses under which visitors reach it (DOM).
	Addresses []string `json:"addresses,omitempty"`
}

type TemplateIn struct {
	Template string            `json:"template"`
	Name     string            `json:"name,omitempty"`
	Answers  map[string]string `json:"answers,omitempty"`
}

type RoomIn struct {
	Template string `json:"template,omitempty"`
}

type RoomOut struct {
	prj.Room
	Suggested string `json:"suggested,omitempty"` // template used last
}

type LookIn struct {
	Dir safefs.Name `json:"dir"`
}

type LookOut struct {
	prj.Folder
	Existing string `json:"existing,omitempty"` // project of this folder
	Within   string `json:"within,omitempty"`   // name of the project around it
	prj.Detection
}

// ---- actions ---------------------------------------------------------------

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	gallery, err := loadTemplates()
	if err != nil {
		return err
	}
	err = errors.Join(
		k.Migrate("PRJ", steps),
		k.Setting(core.SettingDef{Key: setFolder, Kind: core.Text, Default: "projects", Personal: true, Check: func(v any) error {
			s, _ := v.(string)
			if s = strings.TrimSpace(s); s == "" || len(s) > 500 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' }) || slices.Contains(strings.Split(s, "/"), "..") {
				return fault.Invalid("value", "Write a folder, for example projects.")
			}
			return nil
		}}),
		k.Setting(core.SettingDef{Key: setRange, Kind: core.Text, Default: "3000 to 3999", Check: func(v any) error {
			s, _ := v.(string)
			_, _, err := parseRange(s)
			return err
		}}),
		k.Setting(core.SettingDef{Key: setBoot, Kind: core.Bool, Default: false}),
	)
	if err != nil {
		return err
	}
	m := &Module{k: k, gallery: gallery, all: map[string]*Project{}, followed: map[string]bool{}, starting: map[string]*attempt{}, ears: map[chan struct{}]bool{}, due: map[string]bool{}}
	k.Provide("run.projects", forRun{m})
	k.Provide("prj", m) // ForApp, for the App store
	k.Provide("prj.ports", Ports{m})
	k.Provide("prj.labels", Labels{m})
	k.Provide("prj.folders", folders{m})
	k.Provide("prj.where", Where{m})
	k.Provide("logs.programs", logs.Origin(forLogs{m}))
	k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		p := m.get(o.ID)
		if p == nil {
			return nil, false
		}
		return []core.Object{p.object()}, true
	})
	k.Works(core.Work{Kind: "project", Read: m.load,
		Of: func(_ context.Context, person string) (out []core.Object, _ error) {
			for _, p := range m.list(func(p *Project) bool { return p.Person == person }) {
				out = append(out, p.object())
			}
			return out, nil
		},
		Give: func(tx *sql.Tx, from, to string) error {
			_, err := tx.Exec(`UPDATE prj_projects SET person = ? WHERE person = ?`, to, from)
			return err
		}})
	k.Provide("prj.shell", Shell{m})
	k.Provide("prj.releases", ForReleases{m})
	k.Provide("bkp.projects", plans.Projects(forCopies{m}))
	k.Provide("scr.projects", scr.Projects(forSecrets{m}))
	k.Provide("dbs.projects", dbs.Projects(forDatabases{m}))
	k.OnStart(func(ctx context.Context) error {
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "PRJ", Kinds: []string{"project"}, Permission: "projects.read", Find: m.search})
		}
		return m.resume(ctx)
	})

	read := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "projects.read", Risk: core.View}
	}
	core.Handle(k, read("projects.list", "PRJ-03"), func(c *core.Ctx, _ struct{}) (ListOut, error) { return m.views(c), nil })
	core.Handle(k, read("projects.get", "PRJ-03"), func(c *core.Ctx, in ProjectIn) (View, error) {
		p, err := m.find(c, in.Project)
		if err != nil {
			return View{}, err
		}
		return m.view(c, p), nil
	})
	core.Stream(k, read("projects.watch", "PRJ-03"), func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
		ch, stop := m.listen()
		defer stop()
		for {
			if err := s.Send(m.views(c)); err != nil {
				return err
			}
			select {
			case <-c.Done():
				return nil
			case <-ch:
			}
			// Many small changes are one message.
			select {
			case <-c.Done():
				return nil
			case <-time.After(150 * time.Millisecond):
			}
		}
	})

	core.Handle(k, core.Action{Name: "projects.templates", Feature: "PRJ-01", Risk: core.View}, func(*core.Ctx, struct{}) ([]Template, error) { return m.gallery, nil })
	core.Handle(k, core.Action{Name: "projects.template", Feature: "PRJ-01", Risk: core.View}, func(_ *core.Ctx, in TemplateIn) (Template, error) {
		t, err := m.template(in.Template)
		if err != nil {
			return t, err
		}
		if in.Name == "" {
			in.Name = "my-project"
		}
		files, _, err := t.fill(in.Name, in.Answers)
		for _, f := range files {
			t.Files = append(t.Files, SeenFile{f.Path, f.Content})
		}
		return t, err
	})
	core.Handle(k, core.Action{Name: "projects.room", Feature: "PRJ-01", Risk: core.View}, func(c *core.Ctx, _ RoomIn) (RoomOut, error) {
		r, err := core.Call[prj.Room](c, c.Worker(), "prj.room", prj.PlaceIn{Parent: m.parent(c)})
		out := RoomOut{Room: r}
		if l := m.list(func(p *Project) bool { return p.Person == c.Person.ID && p.Source == "template" }); len(l) > 0 {
			slices.SortFunc(l, func(a, b *Project) int { return strings.Compare(b.CreatedAt, a.CreatedAt) })
			out.Suggested = l[0].Origin
		}
		return out, err
	})
	core.Handle(k, core.Action{Name: "projects.create", Feature: "PRJ-01", Timeout: time.Minute}, m.create)
	core.Handle(k, core.Action{Name: "projects.undo", Feature: "PRJ-01", Timeout: long}, m.undo)

	core.Handle(k, core.Action{Name: "projects.look", Feature: "PRJ-02", Risk: core.View, Timeout: time.Minute}, m.look)
	core.Handle(k, core.Action{Name: "projects.import", Feature: "PRJ-02", Timeout: time.Minute}, m.bringIn)
	core.Handle(k, core.Action{Name: "projects.forget", Feature: "PRJ-02"}, m.forget)
	core.Handle(k, core.Action{Name: "projects.trust", Feature: "PRJ-02", Permission: "projects.edit"}, func(c *core.Ctx, in TrustIn) (View, error) {
		p, err := m.own(c, in.Project)
		if err != nil {
			return View{}, err
		}
		if !in.Trusted && p.live() {
			return View{}, stopFirst()
		}
		c.Note("trusted", in.Trusted)
		err = m.change(c, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE prj_projects SET trusted=? WHERE id=?`, in.Trusted, p.ID)
			return err
		})
		if err != nil {
			return View{}, err
		}
		return m.assessed(c, p.ID)
	})
	core.Handle(k, read("projects.detect", "PRJ-05"), func(c *core.Ctx, in ProjectIn) (prj.Detection, error) {
		p, err := m.reach(c, in.Project)
		if err != nil {
			return prj.Detection{}, err
		}
		return core.Call[prj.Detection](c, c.Worker(), "prj.detect", prj.DirIn{Dir: p.Dir})
	})
	core.Handle(k, core.Action{Name: "projects.edit", Feature: "PRJ-05", Permission: "projects.edit", Risk: core.Change}, m.edit)
	core.Handle(k, read("projects.variables", "PRJ-02"), func(c *core.Ctx, in ProjectIn) ([]prj.Variable, error) {
		p, err := m.reach(c, in.Project)
		if err != nil {
			return nil, err
		}
		return core.Call[[]prj.Variable](c, c.Worker(), "prj.variables", prj.DirIn{Dir: p.Dir})
	})
	core.Handle(k, read("projects.environment", "PRJ-06"), m.environment)
	core.Handle(k, core.Action{Name: "projects.variables.set", Feature: "PRJ-06"}, m.setVariable)
	core.Handle(k, core.Action{Name: "projects.variables.earlier", Feature: "PRJ-06", Permission: "projects.edit", Risk: core.View}, m.earlier)
	core.Handle(k, core.Action{Name: "projects.variables.file", Feature: "PRJ-06"}, m.variablesFile)

	core.Handle(k, core.Action{Name: "projects.continue", Feature: "PRJ-01", Permission: "projects.run", Risk: core.Change}, m.start)
	core.Handle(k, core.Action{Name: "projects.start", Feature: "PRJ-04", Risk: core.Change}, m.start)
	core.Handle(k, core.Action{Name: "projects.stop", Feature: "PRJ-04", Timeout: 2 * time.Minute}, m.stop)
	core.Handle(k, core.Action{Name: "projects.restart", Feature: "PRJ-04"}, m.restart)
	core.Stream(k, core.Action{Name: "projects.log", Feature: "PRJ-04", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, in LogIn, s *rpc.Stream) error {
		p, err := m.reach(c, in.Project)
		w := c
		if err != nil {
			// A member with another account reads what the programs write.
			if p, w, err = m.running(c, in.Project); err != nil {
				return err
			}
		}
		if p.part(in.Part) == nil {
			return fault.NotFound()
		}
		return m.log(w, p, in, s)
	})

	core.Handle(k, read("projects.ports", "PRJ-14"), func(c *core.Ctx, _ struct{}) ([]PortRow, error) {
		out := []PortRow{}
		for _, p := range m.list(func(p *Project) bool { return m.sees(c.Person, p) }) {
			for _, e := range (Ports{m}).Of(p.ID) {
				out = append(out, PortRow{e, p.ID, p.Name, m.addresses(p.ID, e.Part)})
			}
		}
		slices.SortFunc(out, func(a, b PortRow) int { return a.Port - b.Port })
		return out, nil
	})
	core.Handle(k, core.Action{Name: "projects.ports.set", Feature: "PRJ-14"}, func(c *core.Ctx, in PortIn) (PortOut, error) {
		p, x, err := m.portPart(c, in)
		if err != nil {
			return PortOut{}, err
		}
		c.Note("part", x.ID)
		c.Note("old", x.Number)
		n, err := m.give(c, p.ID, x.ID, in.Port)
		c.Note("new", n)
		return PortOut{n, x.Now != nil && x.Now.Running() && n != x.Number}, err
	})
	core.Handle(k, core.Action{Name: "projects.ports.release", Feature: "PRJ-14"}, func(c *core.Ctx, in PortIn) (struct{}, error) {
		p, x, err := m.portPart(c, in)
		if err != nil {
			return struct{}{}, err
		}
		if x.Now != nil && x.Now.Running() {
			return struct{}{}, stopFirst()
		}
		c.Note("part", x.ID)
		c.Note("port", x.Number)
		return struct{}{}, m.change(c, func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM prj_ports WHERE project=? AND part=?`, p.ID, x.ID)
			return errors.Join(err, func() error {
				_, err := tx.Exec(`UPDATE prj_parts SET real_port=0 WHERE project=? AND id=?`, p.ID, x.ID)
				return err
			}())
		})
	})

	core.Handle(k, core.Action{Name: "projects.delete.plan", Feature: "PRJ-12", Risk: core.View, Timeout: time.Minute}, func(c *core.Ctx, in ProjectIn) (Plan, error) {
		p, err := m.find(c, in.Project)
		if err != nil {
			return Plan{}, err
		}
		return m.plan(c, p), nil
	})
	core.Handle(k, core.Action{Name: "projects.delete", Feature: "PRJ-12"}, m.remove)
	m.registerMembers()
	m.registerRest()
	return m.registerReadiness()
}

func stopFirst() error {
	return fault.New(409, "PRJ-RUNNING", "The project is running.", "Stop it first.")
}

// parent is the folder for new projects.
func (m *Module) parent(c *core.Ctx) string {
	v, _ := m.k.Settings.Get(c.Person.ID, setFolder)
	if v, ok := v.(string); ok && v != "" {
		return strings.TrimPrefix(v, "~/")
	}
	return "projects"
}

func (m *Module) runs() (*run.Module, error) {
	r, ok := core.Use[*run.Module](m.k, "run")
	if !ok {
		return nil, fault.Unavailable("runtimes")
	}
	return r, nil
}

func (m *Module) gits() (*git.Module, bool) { return core.Use[*git.Module](m.k, "git") }

// reach is find for reading files: that needs the account of the project, but
// a folder that may only be read is enough.
func (m *Module) reach(c *core.Ctx, id string) (*Project, error) {
	p, err := m.find(c, id)
	if err == nil && c.Person.Account != p.Account {
		return nil, otherAccount(p)
	}
	return p, err
}

func (m *Module) portPart(c *core.Ctx, in PortIn) (*Project, *Part, error) {
	p, err := m.own(c, in.Project)
	if err != nil {
		return nil, nil, err
	}
	x := p.part(in.Part)
	if x == nil || !x.Port {
		return nil, nil, fault.Invalid("part", "This part has no port.")
	}
	return p, x, nil
}

func (m *Module) view(c *core.Ctx, p *Project) View {
	v := View{Project: p, Mine: c.Person.Account != "" && c.Person.Account == p.Account, Ports: Ports{m}.Of(p.ID)}
	if o, err := m.k.IDs.Person(c, p.Person); err == nil {
		v.Owner = o.Name
	}
	if _, _, err := m.running(c, p.ID); err == nil {
		v.Runs = c.MayIn("projects.run", p.ID)
	}
	m.mu.RLock()
	v.Busy = m.starting[p.ID] != nil
	m.mu.RUnlock()
	return v
}

func (m *Module) views(c *core.Ctx) ListOut {
	out := ListOut{Projects: []View{}}
	for _, p := range m.list(func(p *Project) bool { return m.sees(c.Person, p) }) {
		out.Projects = append(out.Projects, m.view(c, p))
	}
	return out
}

// edit takes over what a person decides. It is not overwritten by a later
// detection, only when the person asks for that.
func (m *Module) edit(c *core.Ctx, in EditIn) (View, error) {
	p, err := m.own(c, in.Project)
	if err != nil {
		return View{}, err
	}
	next, parts := *p, []prj.Part(nil)
	if in.Detected {
		d, err := core.Call[prj.Detection](c, c.Worker(), "prj.detect", prj.DirIn{Dir: p.Dir})
		if err != nil {
			return View{}, err
		}
		s := joined(d.Apps)
		if s.unsure {
			return View{}, unsure(d.Apps)
		}
		next.Language, next.Framework, parts, next.Decided = s.language, s.framework, s.parts, false
	}
	if in.Name != nil {
		if !prj.NameRule.MatchString(*in.Name) {
			return View{}, fault.Invalid("name", "Use letters, digits and dashes.")
		}
		next.Name = *in.Name
	}
	for _, x := range []struct {
		in  *string
		out *string
	}{{in.Language, &next.Language}, {in.Framework, &next.Framework}} {
		if x.in == nil {
			continue
		}
		if !stackWord.MatchString(*x.in) {
			return View{}, fault.Invalid("language", "Use a short word of small letters.")
		}
		*x.out, next.Decided = *x.in, true
	}
	if in.Parts != nil {
		parts, next.Decided = *in.Parts, true
		if parts == nil {
			parts = []prj.Part{}
		}
	}
	if parts != nil && p.live() {
		return View{}, stopFirst()
	}
	if in.AutoStart != nil {
		next.AutoStart = *in.AutoStart
	}
	if next.Missing == "choice" && next.Decided {
		next.Missing = ""
	}
	err = m.change(c, func(tx *sql.Tx) error {
		if parts != nil {
			if err := setParts(tx, p.ID, parts); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`UPDATE prj_projects SET name=?, language=?, framework=?, autostart=?, decided=?, missing=? WHERE id=?`, next.Name, next.Language, next.Framework, next.AutoStart, next.Decided, next.Missing, p.ID)
		return err
	})
	if err != nil {
		return View{}, err
	}
	c.Note("name", next.Name)
	c.Note("language", next.Language)
	c.Note("framework", next.Framework)
	c.Note("autoStart", next.AutoStart)
	if parts != nil {
		names := []string{}
		for _, x := range parts {
			names = append(names, x.ID)
		}
		c.Note("parts", names)
	}
	return m.assessed(c, p.ID)
}
