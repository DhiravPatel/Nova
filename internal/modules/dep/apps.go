package dep

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type AppIn struct {
	App  string `json:"app"`
	Name string `json:"name,omitempty"`
}

func (in AppIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Name: in.Name} }

type EnvIn struct {
	App  string `json:"app"`
	Name string `json:"name,omitempty"`
	Env  string `json:"env"`
}

func (in EnvIn) Object() core.Object {
	return core.Object{Kind: "app", ID: in.App, Name: in.Name, Env: in.Env}
}

type LookIn struct {
	Project string `json:"project"`
	Dir     string `json:"dir,omitempty"`
}

func (in LookIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

// Need is a variable and where it has a value.
type Need struct {
	Name   string            `json:"name"`
	Needed bool              `json:"needed"`
	Asked  bool              `json:"asked"`
	Envs   map[string]string `json:"envs"` // set, secret, missing
}

type Looked struct {
	Look      release.Look `json:"look"`
	Engine    bool         `json:"engine"`
	Room      Room         `json:"room"`
	Variables []Need       `json:"variables"`
	Names     []string     `json:"names"`
}

type EnvNew struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Colour string `json:"colour"`
}

type CreateIn struct {
	Project  string          `json:"project"`
	Name     string          `json:"name"`
	Plan     release.Plan    `json:"plan"`
	Checks   []release.Check `json:"checks"`
	Health   *Health         `json:"health,omitempty"`
	Env      EnvNew          `json:"env"`
	Database *Database       `json:"database,omitempty"`
	Test     *release.Step   `json:"test,omitempty"`
}

func (in CreateIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

// EditIn holds only what changes. test and database can be null.
type EditIn struct {
	App      string           `json:"app"`
	Name     *string          `json:"name,omitempty"`
	Plan     *release.Plan    `json:"plan,omitempty"`
	Checks   *[]release.Check `json:"checks,omitempty"`
	Paused   *Paused          `json:"checksPaused,omitempty"`
	Database json.RawMessage  `json:"database,omitempty"`
	Test     json.RawMessage  `json:"test,omitempty"`
	Health   *Health          `json:"health,omitempty"`
	Keep     *Keep            `json:"keep,omitempty"`
	Build    *Build           `json:"build,omitempty"`
	Group    *string          `json:"group,omitempty"`
	Order    *int             `json:"order,omitempty"`
}

func (in EditIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type DatabaseIn struct {
	App      string    `json:"app"`
	Name     string    `json:"name"`
	Database *Database `json:"database"`
}

func (in DatabaseIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Name: in.Name} }

type AppsOut struct {
	Apps []*AppView `json:"apps"`
}

func (m *Module) appActions() {
	k := m.k
	list := func(c *core.Ctx) AppsOut {
		out := AppsOut{Apps: []*AppView{}}
		for _, a := range m.list(nil) {
			if m.sees(c.Person, a.Project) && c.May("apps.read", a.object()) || slices.ContainsFunc(a.Envs, func(e Env) bool { return c.May("apps.read", m.object(a, e.Name)) }) {
				out.Apps = append(out.Apps, m.show(c, a))
			}
		}
		return out
	}
	core.Handle(k, core.Action{Name: "apps.list", Feature: "DEP-15", Permission: "apps.read"}, func(c *core.Ctx, _ struct{}) (AppsOut, error) { return list(c), nil })
	core.Stream(k, core.Action{Name: "apps.watch", Feature: "DEP-15", Permission: "apps.read"}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
		news, end := m.subscribe()
		defer end()
		var last string
		t := time.NewTicker(time.Minute) // what other modules know changes too
		defer t.Stop()
		for {
			l := list(c)
			if b, err := json.Marshal(l); err != nil {
				return err
			} else if string(b) != last {
				last = string(b)
				if err := s.Send(l); err != nil {
					return err
				}
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-news:
			case <-t.C:
			}
			select { // several changes in a row are one message
			case <-c.Done():
				return c.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	})
	core.Handle(k, core.Action{Name: "apps.get", Feature: "DEP-15", Permission: "apps.read"}, func(c *core.Ctx, in AppIn) (*AppView, error) {
		a, err := m.mine(c, "apps.read", in.App, "")
		if err != nil {
			return nil, err
		}
		return m.show(c, a), nil
	})
	core.Handle(k, core.Action{Name: "apps.look", Feature: "DEP-01", Permission: "apps.manage", Risk: core.View, Timeout: time.Minute}, m.look)
	core.Handle(k, core.Action{Name: "apps.create", Feature: "DEP-01", Permission: "apps.manage"}, m.create)
	core.Handle(k, core.Action{Name: "apps.edit", Feature: "DEP-01", Permission: "apps.manage"}, m.editApp)
	core.Handle(k, core.Action{Name: "apps.database.set", Feature: "DEP-11", Permission: "apps.manage"}, func(c *core.Ctx, in DatabaseIn) (*AppView, error) {
		a, err := m.mine(c, "apps.manage", in.App, "")
		if err != nil {
			return nil, err
		}
		if err := named(a, in.Name); err != nil {
			return nil, err
		}
		if a, err = m.edit(c, in.App, func(a *App) error { a.Database = in.Database; return nil }); err != nil {
			return nil, err
		}
		if in.Database != nil {
			c.Note("step", in.Database.Step.Command)
			c.Note("copy", in.Database.Copy)
		}
		return m.show(c, a), nil
	})
	core.Handle(k, core.Action{Name: "apps.try", Feature: "DEP-01", Permission: "apps.manage"}, func(c *core.Ctx, in AppIn) (StartOut, error) {
		a, err := m.mine(c, "apps.manage", in.App, "")
		if err != nil {
			return StartOut{}, err
		}
		at, err := m.trusted(c, a)
		if err != nil {
			return StartOut{}, err
		}
		v, err := m.present(c, a, at)
		if err != nil {
			return StartOut{}, err
		}
		i := slices.IndexFunc(a.Envs, func(e Env) bool { return e.Gone == "" && !e.Strict })
		i = max(i, slices.IndexFunc(a.Envs, func(e Env) bool { return e.Gone == "" }))
		if i < 0 {
			return StartOut{}, fault.NotFound()
		}
		r, err := m.begin(c, a, a.Envs[i].Name, asked{kind: kindTrial, origin: "person", want: wanted{Version: v, Today: true}})
		return started(r, err)
	})
	core.Handle(k, core.Action{Name: "apps.ready", Feature: "DEP-01", Permission: "apps.read", Risk: core.View}, func(c *core.Ctx, in EnvIn) (PointsOut, error) {
		a, err := m.mine(c, "apps.read", in.App, in.Env)
		if err != nil {
			return PointsOut{}, err
		}
		l, err := m.points(c, a, *a.env(in.Env))
		return PointsOut{l}, err
	})
	core.Handle(k, core.Action{Name: "apps.forget", Feature: "DEP-01", Permission: "apps.manage"}, func(c *core.Ctx, in AppIn) (struct{}, error) {
		a, err := m.mine(c, "apps.manage", in.App, "")
		if err != nil {
			return struct{}{}, err
		}
		l, err := m.runsWhere(c, `WHERE app=? AND (kind<>'trial' OR ended_at='') LIMIT 1`, a.ID)
		if err != nil {
			return struct{}{}, err
		}
		if len(l) > 0 {
			return struct{}{}, fault.New(409, "DEP-RELEASED", "This application was already released.", "Delete it instead. That also settles its addresses and releases.")
		}
		_, err = m.wipe(c, a, wipe{releases: true, kept: true})
		return struct{}{}, err
	})
}

// present is the version that the project shows now: its commit, or the image.
func (m *Module) present(c *core.Ctx, a *App, at prj.ReleasePlace) (Version, error) {
	if a.Plan.Method == release.Image {
		return Version{"image", a.Plan.Image}, nil
	}
	l, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpCommits, release.CommitsIn{Dir: at.Dir, To: "HEAD", Limit: 1})
	if err != nil {
		return Version{}, err
	}
	if len(l.Commits) == 0 {
		return Version{}, noCommit()
	}
	return Version{"commit", l.Commits[0].ID}, nil
}

func noCommit() error {
	return fault.New(409, "DEP-NO-COMMIT", "This project has no commit that could be released.", "Commit the files under Source control. A release is always made of exactly one commit.")
}

// trusted refuses to build the code of a project that nobody has trusted.
func (m *Module) trusted(_ *core.Ctx, a *App) (prj.ReleasePlace, error) {
	at, err := m.placeFor(a.Project)
	if err == nil && !at.Trusted {
		return at, fault.New(403, "DEP-NOT-TRUSTED", "The code of this project is not trusted yet.", "Look at it, and allow it to run in the project.").With("project", a.Project)
	}
	return at, err
}

func (m *Module) look(c *core.Ctx, in LookIn) (out Looked, err error) {
	ps, err := m.projects()
	if err != nil {
		return out, err
	}
	at, err := ps.Find(c, in.Project)
	if err != nil {
		return out, err
	}
	if in.Dir != "" && safefs.Name(in.Dir).CheckRelative() != nil {
		return out, fault.Invalid("dir", "The folder lies inside of the project.")
	}
	if out.Look, err = core.Call[release.Look](c, c.WorkerOf(at.Account), release.OpLook, release.LookIn{Dir: at.Dir, Sub: in.Dir}); err != nil {
		return out, err
	}
	l := &out.Look
	l.Apps, l.Deployed = some(l.Apps), some(l.Deployed)
	for i := range l.Apps {
		l.Apps[i].Choices = some(l.Apps[i].Choices)
		for j := range l.Apps[i].Choices {
			l.Apps[i].Choices[j].Plan = filled(l.Apps[i].Choices[j].Plan)
		}
	}
	ctx, stop := context.WithTimeout(c, 5*time.Second)
	defer stop()
	_, err = m.statesOf(c.With(ctx), release.Container, "", "")
	out.Engine = err == nil
	probe := &App{ID: core.NewID(), Project: in.Project}
	if len(l.Apps) > 0 && len(l.Apps[0].Choices) > 0 {
		probe.Plan = l.Apps[0].Choices[0].Plan
	}
	out.Room = m.roomFor(c, probe, "", at)
	if out.Variables, err = m.needs(c, probe, []string{"development", "test", "production"}); err != nil {
		return out, err
	}
	out.Names = []string{}
	for _, a := range m.list(func(a *App) bool { return a.Project == in.Project }) {
		out.Names = append(out.Names, a.Name)
	}
	return out, nil
}

// needs compares what the code asks for with what each environment has.
func (m *Module) needs(c *core.Ctx, a *App, envs []string) ([]Need, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	needed, asked, err := ps.Asked(c, a.Project)
	if err != nil {
		return nil, err
	}
	all := map[string]*Need{}
	at := func(n string) *Need {
		if all[n] == nil {
			all[n] = &Need{Name: n, Envs: map[string]string{}}
		}
		return all[n]
	}
	for _, n := range needed {
		at(n).Needed, at(n).Asked = true, true
	}
	for _, n := range asked {
		at(n).Asked = true
	}
	for _, e := range envs {
		s, err := ps.Now(c, a.Project, e, a.programs())
		if err != nil {
			return nil, err
		}
		for n := range s.Values {
			at(n).Envs[e] = "set"
		}
		for n := range s.Secrets {
			at(n).Envs[e] = "secret"
		}
	}
	out := []Need{}
	for _, n := range slices.Sorted(maps.Keys(all)) {
		x := all[n]
		for _, e := range envs {
			if x.Envs[e] == "" {
				x.Envs[e] = "missing"
			}
		}
		out = append(out, *x)
	}
	return out, nil
}

func (m *Module) create(c *core.Ctx, in CreateIn) (*AppView, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	at, err := ps.Find(c, in.Project)
	if err != nil {
		return nil, err
	}
	if !c.MayIn("apps.manage", in.Project) {
		return nil, fault.Forbidden("apps.manage")
	}
	a := &App{ID: core.NewID(), Name: strings.TrimSpace(in.Name), Project: in.Project, Account: at.Account, Person: c.Person.ID, Plan: filled(in.Plan), Checks: some(in.Checks), Health: Health{Row: 3, Within: 120},
		Database: in.Database, Test: in.Test, Keep: Keep{Failed: 1}, Build: Build{Variables: []string{}}, CreatedAt: core.Now()}
	if in.Health != nil {
		a.Health = *in.Health
	}
	// Secrets that were given to this part of the project belong to it as well.
	for _, p := range at.Parts {
		if len(at.Parts) == 1 || path.Clean("/"+p.Dir) == path.Clean("/"+a.Plan.Dir) {
			a.Part = p.ID
			break
		}
	}
	if in.Env.Name == "" {
		in.Env.Name = "test"
	}
	if !release.EnvRule.MatchString(in.Env.Name) || in.Env.Name == trialEnv {
		return nil, fault.Invalid("env", "Use small letters, digits and dashes, at most 20.")
	}
	a.Envs = []Env{m.newEnv(in.Env.Name, in.Env.Label, in.Env.Colour)}
	if err := a.check(); err != nil {
		return nil, err
	}
	if err := a.Envs[0].check(); err != nil {
		return nil, err
	}
	if err := m.change(c, func(tx *sql.Tx) error { return putApp(tx, a) }); err != nil {
		return nil, err
	}
	c.Note("app", a.Name)
	c.Note("style", a.Plan.Style)
	c.Note("method", a.Plan.Method)
	c.EmitFor("app.created", a.object(), core.Data{"name": a.Name, "project": a.Project, "style": a.Plan.Style})
	return m.show(c, a), nil
}

func (m *Module) editApp(c *core.Ctx, in EditIn) (*AppView, error) {
	if _, err := m.mine(c, "apps.manage", in.App, ""); err != nil {
		return nil, err
	}
	if in.Database != nil {
		// Steps of a database are a decision of their own (DEP-11).
		return nil, fault.Invalid("database", "Change the steps of the database on their own page.")
	}
	before := map[string]any{"app": in.App}
	a, err := m.edit(c, in.App, func(a *App) error {
		if in.Name != nil {
			before["name"], a.Name = a.Name, strings.TrimSpace(*in.Name)
		}
		if in.Plan != nil {
			if in.Plan.Style != a.Plan.Style {
				if l := m.livePlaces(a.ID); l > 0 {
					return fault.New(409, "DEP-STYLE", "The style cannot change while a release is live.", "Prepare the project as another application, and lead the address there when it works.")
				}
			}
			before["plan"], a.Plan = a.Plan, filled(*in.Plan)
			c.Note("method", a.Plan.Method)
			c.Note("oldMethod", before["plan"].(release.Plan).Method)
		}
		if in.Checks != nil {
			before["checks"], a.Checks = a.Checks, some(*in.Checks)
			c.Note("checks", len(a.Checks))
		}
		if in.Paused != nil {
			if before["checksPaused"] = (Paused{}); a.Paused != nil {
				before["checksPaused"] = *a.Paused
			}
			p := *in.Paused
			p.By, p.At = c.Person.Name, core.Now()
			if a.Paused = &p; !p.On {
				a.Paused = nil
			}
			c.Note("paused", p.On)
			c.Note("reason", p.Reason)
		}
		if in.Test != nil {
			before["test"] = a.Test
			var t *release.Step
			if err := json.Unmarshal(in.Test, &t); err != nil {
				return fault.Invalid("test", "Write one line with the command.")
			}
			a.Test = t
		}
		if in.Health != nil {
			before["health"], a.Health = a.Health, *in.Health
		}
		if in.Keep != nil {
			before["keep"], a.Keep = m.keep(a), *in.Keep
		}
		if in.Build != nil {
			before["build"], a.Build = a.Build, *in.Build
			a.Build.Variables = some(a.Build.Variables)
		}
		if in.Group != nil {
			before["group"], a.Group = a.Group, strings.TrimSpace(*in.Group)
		}
		if in.Order != nil {
			before["order"], a.Order = a.Order, *in.Order
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	v := m.show(c, a)
	v.Before, err = json.Marshal(before)
	return v, err
}

func (m *Module) livePlaces(app string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, l := range m.places {
		for _, p := range l {
			if p.App == app {
				n++
			}
		}
	}
	return n
}

// ---- readiness ---------------------------------------------------------------------------

// Point is one entry of the readiness list.
type Point struct {
	ID       string         `json:"id"`
	State    string         `json:"state"` // ok, open, warning
	Required bool           `json:"required"`
	Data     map[string]any `json:"data,omitempty"`
}

type PointsOut struct {
	Points []Point `json:"points"`
}

// ownAddress finds an address of the machine itself as a whole host.
var ownAddress = regexp.MustCompile(`(?i)(?:^|[/@=,\s(])(?:localhost|127\.\d{1,3}\.\d{1,3}\.\d{1,3}|\[?::1\]?)(?:$|[:/?,;\s)])`)

func (m *Module) points(c *core.Ctx, a *App, e Env) ([]Point, error) {
	at, err := m.placeFor(a.Project)
	if err != nil {
		return nil, err
	}
	out := []Point{}
	add := func(id string, good bool, or string, required bool, data map[string]any) {
		p := Point{ID: id, State: "ok", Required: required, Data: data}
		if !good {
			p.State = or
		}
		out = append(out, p)
	}
	program := a.Plan.Style != release.Static
	add("trusted", at.Trusted, "open", true, nil)
	if program {
		add("health", len(a.Checks) > 0 && (a.Paused == nil || !a.Paused.On), "open", e.Strict, nil)
	}
	if d, ok := m.entrance(); ok {
		add("address", len(d.AddressesOf(a.ID, e.Name)) > 0, "open", false, nil)
	}
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	now, err := ps.Now(c, a.Project, e.Values, a.programs())
	if err != nil {
		return nil, err
	}
	if program {
		gone := []string{}
		if l, err := m.missing(c, a, e); err != nil {
			return nil, err
		} else if len(l) > 0 {
			for _, x := range l {
				gone = append(gone, x.Name)
			}
		}
		if l, err := m.needs(c, a, []string{e.Values}); err == nil {
			for _, x := range l {
				if x.Needed && x.Envs[e.Values] == "missing" && !slices.Contains(gone, x.Name) && x.Name != "PORT" {
					gone = append(gone, x.Name)
				}
			}
		}
		add("variables", len(gone) == 0, "open", true, map[string]any{"names": gone})
		open := []string{}
		for n := range now.Values {
			if redact.SecretName(n) {
				open = append(open, n)
			}
		}
		slices.Sort(open)
		add("secrets", len(open) == 0, "warning", false, map[string]any{"names": open})
		mail := []string{}
		for n := range now.Values {
			if u := strings.ToUpper(n); strings.Contains(u, "SMTP") || strings.HasPrefix(u, "MAIL") {
				mail = append(mail, n)
			}
		}
		if slices.Sort(mail); !e.Strict && len(mail) > 0 {
			add("mail", false, "warning", false, map[string]any{"names": mail})
		}
	}
	if a.Plan.Style == release.Container {
		// Inside of a container these addresses mean the container itself.
		names := []string{}
		look := func(m map[string]string) {
			for n, v := range m {
				if ownAddress.MatchString(v) && !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		}
		look(now.Values)
		if h, _, _, err := ps.Hand(c, a.Project, e.Values, a.programs(), nil); err == nil && h != nil {
			look(h.Env)
		}
		if len(names) > 0 {
			slices.Sort(names)
			add("container-address", false, "warning", false, map[string]any{"names": names})
		}
	}
	if d := a.Database; d != nil {
		add("database", d.Copy || !e.Strict, "warning", false, nil)
	}
	if b, ok := m.copies(); ok {
		last, test, covered, err := b.Last(c, a.Project)
		if err != nil {
			return nil, err
		}
		add("backup", covered && last != "", "open", false, map[string]any{"last": last, "tested": test})
	}
	if e.Strict {
		l, err := m.releases(c, `WHERE app=? AND state='stored' ORDER BY created_at DESC LIMIT 50`, a.ID)
		if err != nil {
			return nil, err
		}
		add("tested", slices.ContainsFunc(l, func(r *Release) bool { return r.Worked }), "warning", false, nil)
	}
	// The checks of the whole server (SEC-01), for people who may see them.
	if worst, ok := core.Use[func(context.Context) (int, bool)](m.k, "sec.critical"); ok && e.Strict && c.MayAll("security.read") {
		if n, known := worst(c); known {
			add("server", n == 0, "warning", false, map[string]any{"count": n})
		}
	}
	r := m.roomFor(c, a, e.Name, at)
	if program && r.MemoryMB > 0 {
		add("memory", r.NeedMB <= r.MemoryMB, "warning", false, map[string]any{"needMB": r.NeedMB, "freeMB": r.MemoryMB})
	}
	if r.DiskMB > 0 {
		add("disk", r.DiskMB > 2*r.NeedDiskMB, "warning", false, map[string]any{"needMB": r.NeedDiskMB, "freeMB": r.DiskMB})
	}
	if l, err := m.runsWhere(c, `WHERE app=? AND ended_at<>'' ORDER BY started_at DESC LIMIT 1`, a.ID); err == nil && len(l) > 0 && slices.Contains(l[0].Warnings, "easy-check") {
		add("easy-check", false, "warning", false, nil)
	}
	return out, nil
}
