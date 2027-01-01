package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// This file makes containers from what people choose (CTR-05). What everything
// around a container needs to know about those that NOVA made is loaded here,
// too. change.go, limits.go, health.go, remove.go and shell.go follow.

const (
	setKeep  = "ctr.keep-replaced-containers"
	setLog   = "ctr.log-size-for-each-container"
	standard = "production" // secrets of this environment, if nobody chose
)

func (m *Module) registerMaking(read func(name, feature string) core.Action) {
	k := m.k
	look := func(name, feature, permission string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: permission, Risk: core.View, Fresh: core.No}
	}
	// The form asks these while somebody fills it in. They change nothing.
	core.Handle(k, look("containers.describe", "CTR-05", "containers.create"), m.describe)
	core.Handle(k, look("containers.judge", "CTR-05", "containers.create"), m.judgeWish)
	core.Handle(k, core.Action{Name: "containers.create", Feature: "CTR-05"}, m.create)

	core.Handle(k, look("containers.plan", "CTR-10", "containers.create"), m.planOf)
	core.Handle(k, core.Action{Name: "containers.change", Feature: "CTR-10", Timeout: 3 * time.Minute}, m.change)
	core.Handle(k, core.Action{Name: "containers.change.back", Feature: "CTR-10"}, m.changeBack)
	core.Handle(k, read("containers.kept", "CTR-10"), m.keptList)

	core.Handle(k, read("containers.needs", "CTR-09"), m.needs)
	core.Handle(k, core.Action{Name: "containers.limits", Feature: "CTR-09"}, m.setLimits)
	core.Handle(k, core.Action{Name: "containers.limits.back", Feature: "CTR-09"}, m.limitsBack)

	core.Handle(k, read("containers.health", "CTR-25"), m.healthOf)
	core.Handle(k, core.Action{Name: "containers.health.set", Feature: "CTR-25", Timeout: 3 * time.Minute}, m.setHealth)
	// Trying a check interrupts nothing.
	core.Stream(k, core.Action{Name: "containers.health.try", Feature: "CTR-25", Risk: core.Change}, m.tryCheck)

	core.Handle(k, core.Action{Name: "containers.holds", Feature: "CTR-11", Permission: "containers.read", Risk: core.View, Fresh: core.No, Timeout: 3 * time.Minute}, m.holds)
	core.Handle(k, core.Action{Name: "containers.remove", Feature: "CTR-11", Timeout: 3 * time.Minute}, m.remove)
	core.Handle(k, read("containers.removed", "CTR-11"), m.removedList)
	// The archive holds everything that the program wrote, secrets too.
	core.Stream(k, core.Action{Name: "containers.save", Feature: "CTR-11", Permission: "containers.exec", Risk: core.View, Fresh: core.No, Sensitive: true}, m.saveInside)

	core.Handle(k, core.Action{Name: "containers.shell.open", Feature: "CTR-08", Timeout: 3 * time.Minute}, m.openShell)
	// The door that openShell gave is the permission; it opens once.
	core.Stream(k, core.Action{Name: "containers.shell", Feature: "CTR-08", Risk: core.View, Fresh: core.No}, m.shell)

	m.registerInstall()
	for _, d := range []core.SettingDef{
		{Key: setKeep, Kind: core.Int, Default: 24, Min: 0, Max: 168, Unit: "h"},
		{Key: setLog, Kind: core.Int, Default: 10, Min: 1, Max: 500, Unit: "MB"},
	} {
		if err := k.Setting(d); err != nil {
			panic(err) // a mistake in these lines
		}
	}
}

func (m *Module) loadMade(ctx context.Context) error {
	own, err := pairs(ctx, m.k.DB(), `SELECT container, project FROM ctr_own`)
	if err != nil {
		return err
	}
	rules, err := m.readRules(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.own, m.health = own, rules
	m.mu.Unlock()
	return nil
}

func pairs(ctx context.Context, db *sql.DB, q string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = b
	}
	return out, rows.Err()
}

// startMaking goes on with what a restart of NOVA interrupted.
func (m *Module) startMaking() {
	m.k.Go(m.resumeTrials)
	m.k.Every(10*time.Minute, m.sweep)
	m.k.Every(measureEvery, m.measure)
}

// projectNames are the names of all projects by identity.
func (m *Module) projectNames() map[string]string {
	out := map[string]string{}
	if w, ok := core.Use[where](m.k, "prj.where"); ok {
		for _, o := range w.All() {
			out[o.Project] = o.Name
		}
	}
	return out
}

func (m *Module) who(c *core.Ctx, reason string, critical bool) api.Who {
	admin := c.MayAll("engine.manage")
	return api.Who{Admin: admin, Reason: admin && reason != "", Critical: admin && critical}
}

// ---- The form -----------------------------------------------------------------

type DescribeIn struct {
	Engine  string `json:"engine"`
	Image   string `json:"image"`
	Project string `json:"project,omitempty"`
}

func (m *Module) describe(c *core.Ctx, in DescribeIn) (api.ImageFacts, error) {
	if _, err := m.known(in.Engine); err != nil {
		return api.ImageFacts{}, err
	}
	return core.Call[api.ImageFacts](c, c.Broker(), api.OpDescribe, api.DescribeIn{Engine: in.Engine, Image: in.Image, Rules: m.facts(c)})
}

// CreateIn is the form of a new container.
type CreateIn struct {
	Engine  string   `json:"engine"`
	Plan    api.Plan `json:"plan"`
	Project string   `json:"project,omitempty"` // identity
	// Env chooses the values of secrets; production if empty.
	Env string `json:"env,omitempty"`
	// Reason of an administrator for what the guard asks about.
	Reason string `json:"reason,omitempty"`
	// Lose: folders of the image with data are not connected, on purpose.
	Lose bool `json:"lose,omitempty"`
	// Unlimited: no limit for memory on a small server, on purpose.
	Unlimited bool `json:"unlimited,omitempty"`
}

func (i CreateIn) Object() core.Object {
	return core.Object{Kind: "container", Name: i.Plan.Name, Project: i.Project}
}

// JudgeIn is the form while it is filled in. With Of it changes a container.
type JudgeIn struct {
	CreateIn
	ID string `json:"id,omitempty"`
}

// Judged is what the form shows before anything happens.
type Judged struct {
	Verdict  string          `json:"verdict"` // "", asks, refused
	Critical bool            `json:"critical"`
	Findings []guard.Finding `json:"findings"`
	Lost     []string        `json:"lost"`
	// Taken: the name is used; Free is one that is not.
	Taken bool   `json:"taken"`
	Free  string `json:"free,omitempty"`
	// Small: this server has little memory, so a limit matters.
	Small bool       `json:"small"`
	Diffs []api.Diff `json:"diffs"`
	// Compose is the same as a file.
	Compose string `json:"compose"`
}

func (m *Module) judgeWish(c *core.Ctx, in JudgeIn) (out Judged, err error) {
	if err := m.usable(in.Engine); err != nil {
		return out, err
	}
	if in.ID != "" { // its differences tell how it is set up now
		if r, _, ok := m.row(in.Engine, in.ID); c.Person != nil && (ok && !m.may(c, "containers.create", &r) || !ok && !c.MayAll("containers.create")) {
			return out, fault.NotFound()
		}
	} else if err := m.mayProject(c, in.Project); err != nil {
		return out, err
	}
	out = Judged{Diffs: []api.Diff{}, Small: m.server().LowMemory}
	p := in.Plan
	for i := range p.Variables { // the values are not needed for this
		if v := &p.Variables[i]; v.From != "" {
			v.Value = "x"
		}
	}
	w := m.who(c, "", true)
	var made api.MakeOut
	if in.ID != "" {
		r, err := m.rowFor(c, api.Ref{Engine: in.Engine, ID: in.ID, Name: p.Name})
		if err != nil {
			return out, err
		}
		w.Except = m.excepted(r.ID)
		x, err := core.Call[api.ReplaceOut](c, c.Broker(), api.OpReplace, api.ReplaceIn{Ref: r.ref(), Plan: p, Project: m.place(&r).Project, Rules: m.facts(c), Who: w, Watched: true, Dry: true})
		if err != nil {
			return out, err
		}
		made, out.Diffs = x.MakeOut, x.Diffs
	} else if made, err = core.Call[api.MakeOut](c, c.Broker(), api.OpMake, api.MakeIn{Engine: in.Engine, Plan: p, Project: in.Project, Rules: m.facts(c), Who: w, Watched: true, Dry: true}); err != nil {
		return out, err
	}
	out.Verdict, out.Critical, out.Findings, out.Lost, out.Taken = made.Verdict, made.Critical, made.Findings, made.Lost, made.NameTaken
	if out.Taken {
		out.Free = m.free(c, in)
	}
	out.Compose = composeText(in.Plan)
	return out, nil
}

// free suggests a name with the project before it (CTR-05-E3).
func (m *Module) free(_ *core.Ctx, in JudgeIn) string {
	used := map[string]bool{}
	m.every(func(r *Row) { used[r.Name] = true })
	base := in.Plan.Name
	if p := plainName(m.projectNames()[in.Project]); p != "" && !strings.HasPrefix(base, p+"-") {
		base = p + "-" + base
	}
	for n, i := base, 2; ; i++ {
		if n != in.Plan.Name && !used[n] {
			return n
		}
		n = fmt.Sprintf("%s-%d", base, i)
	}
}

func plainName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 32
		}
		return '-'
	}, s)
	return strings.Trim(s, "-")
}

// mayProject checks that the container may get into the project. Without one
// it belongs to the whole server.
func (m *Module) mayProject(c *core.Ctx, project string) error {
	if project == "" {
		if c.Person != nil && !c.MayAll("containers.create") {
			return fault.Invalid("project", "Choose the project to which this container belongs.")
		}
		return nil
	}
	if m.projectNames()[project] == "" || c.Person != nil && !c.MayIn("containers.create", project) {
		return fault.NotFound()
	}
	return nil
}

func (m *Module) rowFor(c *core.Ctx, r api.Ref) (Row, error) {
	l, err := m.targets(c, &ActIn{Targets: []api.Ref{r}}, "start")
	if err != nil {
		return Row{}, err
	}
	return l[0], nil
}

func (m *Module) excepted(id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x, ok := m.rules.exceptions[id]; ok {
		return []string{x.mark}
	}
	return nil
}

// ---- Secrets ----------------------------------------------------------------------

// fill puts the values of secrets into a plan (SCR). It returns the names of
// those variables, which are hidden wherever the container is shown.
func (m *Module) fill(ctx context.Context, p *api.Plan, project, env string) (hidden []string, err error) {
	hidden = []string{}
	if !slices.ContainsFunc(p.Variables, func(v api.PlanVariable) bool { return v.From != "" }) {
		return hidden, nil
	}
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("Secrets")
	}
	if project == "" {
		return nil, fault.Invalid("variables", "Only a container of a project can use its secrets.")
	}
	if env == "" {
		env = standard
	}
	h, err := s.Hand(ctx, project, env, p.Name)
	if err != nil {
		return nil, err
	}
	p.Variables = slices.Clone(p.Variables)
	for i := range p.Variables {
		v := &p.Variables[i]
		if v.From == "" {
			continue
		}
		x, ok := h.Env[v.From]
		if !ok {
			f := fault.New(422, "CTR-SECRET", "The secret "+v.From+" is not meant for this container.", "Assign it to the whole project, or to the part "+p.Name+", in Secrets.")
			return nil, f.With("name", v.From).With("field", "variables")
		}
		v.Value, v.Secret, v.Keep = x, true, false
		hidden = append(hidden, v.Name)
	}
	return hidden, nil
}

// bare is a plan for the record: no values of variables at all.
func bare(p api.Plan) api.Plan {
	p.Variables = slices.Clone(p.Variables)
	for i := range p.Variables {
		p.Variables[i].Value = ""
	}
	return p
}

// job starts a job whose end is recorded, too: what really came of the wish is
// only known then. fn puts facts into note, never a secret.
func (m *Module) job(c *core.Ctx, spec core.JobSpec, fn func(j *core.Job, note core.Data) (any, error)) (core.JobInfo, error) {
	return m.k.Jobs.Start(c, spec, func(j *core.Job) (any, error) {
		note := core.Data{}
		out, err := fn(j, note)
		phase := "done"
		if err != nil {
			phase, note["error"] = "failed", fault.From(err).Code
		}
		if lost := j.Ctx.With(context.WithoutCancel(j.Ctx)).Record(phase, note); err == nil {
			err = lost
		}
		return out, err
	})
}

// ---- Creating ------------------------------------------------------------------------

type createOut struct {
	api.Ref
	State string `json:"state"`
	Image string `json:"image"`
}

func (m *Module) create(c *core.Ctx, in CreateIn) (job core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return job, err
	}
	if err := m.mayProject(c, in.Project); err != nil {
		return job, err
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return job, err
		}
		c.Note("reason", in.Reason)
	}
	p := in.Plan
	if p.LogMB == 0 {
		p.LogMB = m.k.Settings.Int(setLog)
	}
	hidden, err := m.fill(c, &p, in.Project, in.Env)
	if err != nil {
		return job, err
	}
	wish := api.MakeIn{Engine: in.Engine, Plan: p, Project: in.Project, Rules: m.facts(c), Who: m.who(c, in.Reason, true), Hidden: hidden, Watched: true, Dry: true}
	// Everything that can be refused is refused before the job begins. Of an
	// image that is not here yet the guard sees only the name.
	dry, err := core.Call[api.MakeOut](c, c.Broker(), api.OpMake, wish)
	if err != nil {
		return job, err
	}
	if dry.NameTaken {
		return job, m.taken(c, JudgeIn{CreateIn: in})
	}
	c.Note("settings", bare(in.Plan))
	c.Note("guard", brief(dry.Findings))
	if err := m.verdict(c, dry, p.Name); err != nil {
		return job, err
	}
	if p.Memory == 0 && !in.Unlimited && m.server().LowMemory {
		return job, fault.New(409, "CTR-NO-LIMIT", "This server has little memory, and the container has no limit.", "Choose a limit, or confirm that it may use everything.").With("field", "memory")
	}
	if len(dry.Lost) > 0 && !in.Lose {
		return job, lost(dry.Lost)
	}
	wish.Dry = false
	object := core.Object{Kind: "container", ID: in.Engine + "/" + p.Name, Name: p.Name, Project: in.Project}
	return m.job(c, core.JobSpec{Kind: "containers.create", Title: "Create " + p.Name, Object: object, CanStop: true, Locks: []string{"container-name:" + p.Name}}, func(j *core.Job, note core.Data) (any, error) {
		img, err := m.fetch(j, in.Engine, p.Image)
		if err != nil {
			return nil, err
		}
		if l := unconnected(img.Folders, p.Mounts); len(l) > 0 && !in.Lose {
			return nil, lost(l) // only known since the image is here
		}
		j.Step("Creating the container")
		out, err := core.Call[api.MakeOut](j.Ctx, j.Ctx.Broker(), api.OpMake, wish)
		if err != nil {
			return nil, err
		}
		note["image"] = img.Digest
		note["imageId"] = out.Image
		note["container"] = out.ID
		if err := m.made(j.Ctx, out.Ref, in.Project, in.Reason, out); err != nil {
			return nil, err
		}
		if err := m.guardRestarts(j.Ctx, out.Ref, p); err != nil {
			return nil, err
		}
		j.Step("Waiting until it works")
		x, err := m.settle(j.Ctx, &Row{Container: api.Container{Engine: out.Engine, ID: out.ID, Name: out.Name}}, "start")
		if err != nil {
			return createOut{Ref: out.Ref, Image: out.Image, State: x.State}, err // it stays, with its log
		}
		return createOut{Ref: out.Ref, Image: out.Image, State: x.State}, nil
	})
}

func (m *Module) taken(c *core.Ctx, in JudgeIn) error {
	f := fault.Spec("CTR-05-E3").With("name", in.Plan.Name).With("field", "name")
	return f.With("free", m.free(c, in))
}

func lost(l []string) error {
	return fault.Spec("CTR-05-E2").With("folders", l).With("field", "mounts")
}

func unconnected(folders []string, l []api.PlanMount) []string {
	return slices.DeleteFunc(slices.Clone(folders), func(f string) bool {
		return slices.ContainsFunc(l, func(x api.PlanMount) bool {
			return x.Kind != "memory" && (x.Target == f || strings.HasPrefix(f, x.Target+"/"))
		})
	})
}

// verdict turns what the guard says about a wish into an error (CTR-05-E1).
func (m *Module) verdict(c *core.Ctx, out api.MakeOut, name string) error {
	l := []guard.Finding{}
	for _, f := range out.Findings {
		v := f.Others
		if c.MayAll("engine.manage") {
			v = f.Admins
		}
		if v >= guard.Asks {
			l = append(l, f)
		}
	}
	switch out.Verdict {
	case "refused":
		for _, x := range l {
			c.EmitFor("engine.guard-refused", core.Object{Kind: "container", Name: name, Project: c.Target.Project}, core.Data{"rule": x.Rule, "setting": x.Setting})
		}
		return fault.Spec("CTR-05-E1").WithStatus(403).With("findings", l).With("name", name)
	case "asks":
		return fault.New(409, "CTR-GUARD-ASKS", "These settings give the container rights over the server.", "Read what it may do, and give a reason if it shall be like this.").With("findings", l).With("critical", out.Critical).With("name", name)
	}
	return nil
}

// fetch brings an image to the server and shows how far it is.
func (m *Module) fetch(j *core.Job, engine, image string) (img api.ImageFacts, err error) {
	j.Step("Fetching the image")
	call, err := core.Open(j.Ctx, j.Ctx.Broker(), api.OpFetch, api.DescribeIn{Engine: engine, Image: image, Rules: m.facts(j.Ctx), Login: m.loginFor(j.Ctx, engine, image)})
	if err != nil {
		return img, err
	}
	defer call.Close()
	found := false
	for {
		f, err := call.Recv()
		if err != nil {
			if _, end := call.Result(); end != nil {
				return img, end
			}
			break
		}
		var s api.FetchStep
		if err := json.Unmarshal(f.Message, &s); err != nil {
			return img, err
		}
		if s.Image != nil {
			img, found = *s.Image, true
		} else if s.Total > 0 {
			j.Progress(s.Done, s.Total, "bytes")
		}
	}
	if !found {
		return img, errors.New("the broker said nothing about the image")
	}
	return img, nil
}

// loginFor is the sign-in to a private registry, if NOVA knows one (CTR-17).
// Without one the registry itself says whether it is needed.
func (m *Module) loginFor(c *core.Ctx, _, image string) *api.Login {
	l, err := m.accessFor(c, c.Target.Project, image)
	if err != nil {
		return nil
	}
	return l
}

// made remembers for whom a container was made, and the reason of an
// administrator for settings that the guard would refuse to others.
func (m *Module) made(c *core.Ctx, r api.Ref, project, reason string, out api.MakeOut) error {
	l := slices.DeleteFunc(slices.Clone(out.Findings), func(f guard.Finding) bool { return !guard.Border(f.Rule) || f.Others != guard.Refused })
	by := "NOVA"
	if c.Person != nil {
		by = c.Person.Name
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		if project != "" {
			if _, err := tx.Exec(`INSERT INTO ctr_own VALUES (?,?,?) ON CONFLICT(container) DO UPDATE SET project=excluded.project`, r.ID, project, core.Now()); err != nil {
				return err
			}
		}
		if len(l) == 0 || reason == "" {
			return nil
		}
		b, _ := json.Marshal(l)
		_, err := tx.Exec(`INSERT INTO ctr_exception VALUES (?,?,?,?,?,?,?) ON CONFLICT(container) DO UPDATE SET name=excluded.name, mark=excluded.mark, reason=excluded.reason, findings=excluded.findings, at=excluded.at, person=excluded.person`,
			r.ID, r.Name, out.Mark, reason, string(b), core.Now(), by)
		return err
	})
	if err != nil {
		return err
	}
	if project != "" {
		m.mu.Lock()
		m.own[r.ID] = project
		m.mu.Unlock()
	}
	if len(l) > 0 && reason != "" {
		return m.loadRules(c)
	}
	return nil
}

// guardRestarts sets the limit that the guard demands for people without
// administrator rights: a program that fails again and again is stopped.
func (m *Module) guardRestarts(c *core.Ctx, r api.Ref, p api.Plan) error {
	if c.MayAll("engine.manage") || p.Restart == api.RestartNever {
		return nil
	}
	m.mu.Lock()
	_, has := m.health[ruleKey(r.Engine, r.Name)]
	m.mu.Unlock()
	if has {
		return nil
	}
	return m.putRule(c, r, Rule{Do: doLimited, Times: 5, Minutes: 10})
}
