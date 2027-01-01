package dep

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
)

type StartOut struct {
	Run string `json:"run"`
	Job string `json:"job"`
}

func started(r *Run, err error) (StartOut, error) {
	if err != nil {
		return StartOut{}, err
	}
	return StartOut{r.ID, r.Job}, nil
}

type VersionsIn struct {
	App   string `json:"app"`
	Fetch bool   `json:"fetch,omitempty"`
}

func (in VersionsIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type Versions struct {
	Refs     []release.Ref        `json:"refs"`
	Commits  []release.CommitInfo `json:"commits"`
	Releases []*ReleaseView       `json:"releases"`
}

type PreviewIn struct {
	App     string  `json:"app"`
	Env     string  `json:"env"`
	Version Version `json:"version"`
}

func (in PreviewIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

type Variables struct {
	Missing []miss   `json:"missing"`
	Changed []string `json:"changed"`
	Shared  []string `json:"shared"`
}

type Preview struct {
	Commit    string          `json:"commit"`
	Commits   release.Commits `json:"commits"`
	Plan      []string        `json:"plan"`
	Variables Variables       `json:"variables"`
	Database  release.Changes `json:"database"`
	Points    []Point         `json:"points"`
	Warnings  []string        `json:"warnings"`
	Built     string          `json:"built,omitempty"`
	Room      Room            `json:"room"`
	Running   *RunView        `json:"running,omitempty"`
	Frozen    *Frozen         `json:"frozen,omitempty"`
}

type StartIn struct {
	App     string   `json:"app"`
	Name    string   `json:"name"`
	Env     string   `json:"env"`
	Version Version  `json:"version"`
	Anyway  []string `json:"anyway,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Short   bool     `json:"short,omitempty"`
	// Group also releases the applications of the same group, one after the
	// other in their order; the first failure ends the row.
	Group bool `json:"group,omitempty"`
}

func (in StartIn) Object() core.Object { return EnvIn{in.App, in.Name, in.Env}.Object() }

type PromoteIn struct {
	App    string   `json:"app"`
	Name   string   `json:"name"`
	From   string   `json:"from"`
	To     string   `json:"to"`
	Anyway []string `json:"anyway,omitempty"`
}

func (in PromoteIn) Object() core.Object { return EnvIn{in.App, in.Name, in.To}.Object() }

type BackPlanIn struct {
	App     string `json:"app"`
	Env     string `json:"env"`
	Release string `json:"release,omitempty"`
}

func (in BackPlanIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

type SettingChange struct {
	Name   string `json:"name"`
	Change string `json:"change"` // value, added, removed, gone
}

type BackPlan struct {
	Release  *ReleaseView         `json:"release,omitempty"`
	Back     []*ReleaseView       `json:"back"`
	Lost     []release.CommitInfo `json:"lost"`
	Database []release.Change     `json:"database"`
	Settings []SettingChange      `json:"settings"`
	Nearest  *ReleaseView         `json:"nearest,omitempty"`
}

type BackIn struct {
	App      string `json:"app"`
	Name     string `json:"name"`
	Env      string `json:"env"`
	Release  string `json:"release,omitempty"`
	Settings string `json:"settings,omitempty"` // then, today
	Group    bool   `json:"group,omitempty"`
}

func (in BackIn) Object() core.Object { return EnvIn{in.App, in.Name, in.Env}.Object() }

type RunIn struct {
	Run string `json:"run"`
}

func (in RunIn) Object() core.Object { return core.Object{Kind: "run", ID: in.Run} }

type ReasonIn struct {
	Run    string `json:"run"`
	Reason string `json:"reason"`
}

func (in ReasonIn) Object() core.Object { return core.Object{Kind: "run", ID: in.Run} }

func (m *Module) startActions() {
	k := m.k
	k.Locate("run", func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		r, err := m.run(ctx, o.ID)
		if err != nil {
			return nil, false
		}
		if a := m.get(r.App); a != nil {
			return []core.Object{m.object(a, r.Env)}, true
		}
		return nil, false
	})
	core.Handle(k, core.Action{Name: "releases.versions", Feature: "DEP-04", Permission: "apps.read", Risk: core.View, Fresh: core.No, Timeout: 2 * time.Minute}, m.versions)
	core.Handle(k, core.Action{Name: "releases.preview", Feature: "DEP-04", Permission: "apps.deploy", Risk: core.View, Fresh: core.No, Timeout: 2 * time.Minute}, m.preview)
	core.Handle(k, core.Action{Name: "releases.start", Feature: "DEP-04", Permission: "apps.deploy"}, m.start)
	core.Handle(k, core.Action{Name: "releases.promote", Feature: "DEP-04", Permission: "apps.deploy"}, m.promote)
	core.Handle(k, core.Action{Name: "releases.back.plan", Feature: "DEP-10", Permission: "apps.deploy", Risk: core.View}, m.backPlan)
	core.Handle(k, core.Action{Name: "releases.back", Feature: "DEP-10", Permission: "apps.deploy"}, m.back)
	core.Handle(k, core.Action{Name: "releases.reason", Feature: "DEP-10", Permission: "apps.deploy", Risk: core.Change}, func(c *core.Ctx, in ReasonIn) (struct{}, error) {
		r, err := m.seenRun(c, in.Run)
		if err == nil {
			_, err = m.mine(c, "apps.deploy", r.App, r.Env)
		}
		if err != nil {
			return struct{}{}, err
		}
		if in.Reason = strings.TrimSpace(in.Reason); in.Reason == "" || len(in.Reason) > 2000 {
			return struct{}{}, fault.Invalid("reason", "Write a sentence or two.")
		}
		if !r.over() && r.State != runWatching {
			return struct{}{}, fault.New(409, "DEP-NOT-OVER", "This release is still being prepared.", "Write the reason when it is over.")
		}
		r.Reason, r.AsksReason = in.Reason, false
		c.Note("reason", in.Reason)
		return struct{}{}, m.saveRun(c, r)
	})
	core.Handle(k, core.Action{Name: "releases.stop", Feature: "DEP-04", Permission: "apps.deploy", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in RunIn) (struct{}, error) {
		r, err := m.seenRun(c, in.Run)
		if err == nil {
			_, err = m.mine(c, "apps.deploy", r.App, r.Env)
		}
		if err != nil {
			return struct{}{}, err
		}
		if r.over() || r.SwitchedAt != "" {
			return struct{}{}, fault.New(409, "DEP-SWITCHED", "This release cannot be stopped any more.", "If something is wrong with it, go back to the former one.")
		}
		return struct{}{}, k.Jobs.Stop(r.Job)
	})
}

func (v Version) check() error {
	ok := map[string]bool{"commit": release.Commit(v.Value), "release": release.IDRule.MatchString(v.Value), "image": v.Value != "" && !strings.ContainsAny(v.Value, " \t\r\n\x00"),
		"tag": refOK(v.Value), "branch": refOK(v.Value)}[v.Kind]
	if !ok || len(v.Value) > 400 {
		return fault.Invalid("version", "Choose a commit, a tag, a branch, an image or an earlier release.")
	}
	return nil
}

func refOK(s string) bool {
	return s != "" && !strings.HasPrefix(s, "-") && !strings.Contains(s, "..") && !strings.ContainsAny(s, " ~^:?*[\\\x00\r\n\t")
}

func (m *Module) versions(c *core.Ctx, in VersionsIn) (out Versions, err error) {
	a, err := m.mine(c, "apps.read", in.App, "")
	if err != nil {
		return out, err
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return out, err
	}
	out = Versions{[]release.Ref{}, []release.CommitInfo{}, []*ReleaseView{}}
	l, err := m.releases(c, `WHERE app=? AND state='stored' ORDER BY created_at DESC LIMIT 100`, a.ID)
	if err != nil {
		return out, err
	}
	for _, r := range l {
		out.Releases = append(out.Releases, m.showRelease(r, ""))
	}
	if a.Plan.Method == release.Image {
		return out, nil
	}
	w := c.WorkerOf(at.Account)
	refs := release.RefsIn{Dir: at.Dir, Host: in.Fetch}
	if in.Fetch {
		refs.Access = m.access(c, a)
	}
	r, err := core.Call[release.Refs](c, w, release.OpRefs, refs)
	if err != nil {
		return out, err
	}
	out.Refs = some(r.Refs)
	cs, err := core.Call[release.Commits](c, w, release.OpCommits, release.CommitsIn{Dir: at.Dir, To: "HEAD", Limit: 50})
	out.Commits = some(cs.Commits)
	return out, err
}

// resolve finds the exact commit, for the comparison and for the release in the
// same way, so that both mean the same one. A commit that is here needs no
// host. For a branch or a tag the state of the host counts, and that of this
// server only if the repository has no host.
func (m *Module) resolve(c *core.Ctx, a *App, at prj.ReleasePlace, v Version) (string, error) {
	w := c.WorkerOf(at.Account)
	in := release.FetchIn{Dir: at.Dir, Ref: v.Value, Tag: v.Kind == "tag"}
	here := func() (string, error) {
		in.Offer, in.Access = false, nil
		x, err := core.Call[release.Commits](c, w, release.OpFetch, in)
		return x.Commit, err
	}
	if v.Kind == "commit" {
		if id, err := here(); err == nil {
			return id, nil
		}
	}
	in.Offer, in.Access = true, m.access(c, a)
	x, err := core.Call[release.Commits](c, w, release.OpFetch, in)
	if err != nil && fault.From(err).Code == "GIT-NO-REMOTE" {
		return here()
	}
	return x.Commit, err
}

func (m *Module) preview(c *core.Ctx, in PreviewIn) (out Preview, err error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return out, err
	}
	if err := in.Version.check(); err != nil {
		return out, err
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return out, err
	}
	e := *a.env(in.Env)
	out = Preview{Plan: []string{}, Warnings: []string{}, Variables: Variables{[]miss{}, []string{}, []string{}}, Database: release.Changes{New: []release.Change{}, Gone: []release.Change{}},
		Commits: release.Commits{Commits: []release.CommitInfo{}, Files: []string{}}, Frozen: e.Frozen}
	var target, now *Release
	plan := filled(a.Plan)
	switch in.Version.Kind {
	case "release":
		if target, err = m.release(c, in.Version.Value); err != nil || target.App != a.ID {
			return out, fault.NotFound()
		}
		out.Commit, plan = target.Commit, filled(target.Plan)
	case "image":
	default:
		if out.Commit, err = m.resolve(c, a, at, in.Version); err != nil {
			return out, err
		}
		if l, err := m.releases(c, `WHERE app=? AND commit_id=? AND state='stored' ORDER BY created_at DESC`, a.ID, out.Commit); err == nil {
			for _, r := range l {
				if planPrint(r.Plan) == planPrint(a.Plan) {
					target, out.Built = r, r.ID
					break
				}
			}
		}
	}
	p := m.place(a.ID, in.Env, live)
	if p != nil {
		if now, err = m.release(c, p.Release); err != nil {
			return out, err
		}
		out.Plan = planDiffers(now.Plan, plan)
	}
	if out.Commit != "" {
		from := ""
		if now != nil {
			from = now.Commit
		}
		limit := 200
		if from == "" {
			limit = 20
		}
		x, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpCommits, release.CommitsIn{Dir: at.Dir, From: from, To: out.Commit, Limit: limit})
		if err != nil {
			return out, err
		}
		x.Commits, x.Files = some(x.Commits), some(x.Files)
		out.Commits = x
		if x.Back {
			out.Warnings = append(out.Warnings, "older")
		}
		if x.Jump || x.Gone {
			out.Warnings = append(out.Warnings, "jump")
		}
	}
	// Database steps: exactly, if the result is there already, otherwise as
	// the names of the changed files tell.
	if target != nil {
		former := ""
		if now != nil {
			former = now.ID
		}
		if out.Database, err = m.changesOf(c, a, at.Account, target, former); err != nil {
			return out, err
		}
	} else if now != nil {
		for _, f := range out.Commits.Files {
			if isStep(f) {
				out.Database.New = append(out.Database.New, release.Change{Name: path.Base(f), File: f, Dangers: []string{}, Unread: true})
			}
		}
	}
	if len(out.Database.New) > 0 {
		if a.Database == nil {
			out.Warnings = append(out.Warnings, "no-database-step")
		}
		if slices.ContainsFunc(out.Database.New, func(x release.Change) bool { return len(x.Dangers) > 0 }) {
			out.Warnings = append(out.Warnings, "dangerous")
		}
	}
	if a.Plan.Style != release.Static {
		if out.Variables.Missing, err = m.missing(c, a, e); err != nil {
			return out, err
		}
		if p != nil {
			l, err := m.settingsDiffer(c, a, e, p.Settings, false)
			if err != nil {
				return out, err
			}
			for _, x := range l {
				out.Variables.Changed = append(out.Variables.Changed, x.Name)
			}
		}
	}
	if e.Data == "shared" {
		out.Warnings = append(out.Warnings, "shared")
		for _, o := range a.Envs {
			if o.Name != e.Name && o.Gone == "" && (o.Values == e.Values || o.Strict) {
				out.Variables.Shared = append(out.Variables.Shared, o.Label)
			}
		}
	}
	if out.Points, err = m.points(c, a, e); err != nil {
		return out, err
	}
	out.Room = m.roomFor(c, a, e.Name, at)
	if r := m.running(a.ID, e.Name); r != nil {
		out.Running = m.showRun(c, cached{}, r)
	}
	return out, nil
}

// isStep recognises files of database steps by their usual places.
func isStep(f string) bool {
	d, b := path.Split(f)
	in := strings.Contains("/"+d, "/migrations/") || strings.Contains("/"+d, "/migrate/") || strings.Contains("/"+d, "/alembic/versions/")
	return in && b != "__init__.py" && slices.Contains([]string{".sql", ".py", ".js", ".ts", ".mjs", ".cjs", ".rb"}, path.Ext(b))
}

// settingsDiffer compares the settings of an earlier start with today's. gone
// also looks whether each secret of that time still has its value.
func (m *Module) settingsDiffer(ctx context.Context, a *App, e Env, then prj.Settings, gone bool) ([]SettingChange, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	now, err := ps.Now(ctx, a.Project, e.Values, a.programs())
	if err != nil {
		return nil, err
	}
	out := []SettingChange{}
	for n, v := range now.Values {
		if old, ok := then.Values[n]; !ok {
			out = append(out, SettingChange{n, "added"})
		} else if old != v {
			out = append(out, SettingChange{n, "value"})
		}
	}
	for n, v := range now.Secrets {
		if old, ok := then.Secrets[n]; !ok {
			out = append(out, SettingChange{n, "added"})
		} else if old != v {
			out = append(out, SettingChange{n, "value"})
		}
	}
	for n := range then.Values {
		if _, ok := now.Values[n]; !ok {
			out = append(out, SettingChange{n, "removed"})
		}
	}
	for n := range then.Secrets {
		if _, ok := now.Secrets[n]; !ok {
			out = append(out, SettingChange{n, "removed"})
		}
	}
	if gone {
		_, _, lost, err := ps.Hand(ctx, a.Project, e.Values, a.programs(), &then)
		if err != nil {
			return nil, err
		}
		for _, n := range lost {
			out = slices.DeleteFunc(out, func(x SettingChange) bool { return x.Name == n })
			out = append(out, SettingChange{n, "gone"})
		}
	}
	slices.SortFunc(out, func(a, b SettingChange) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// may refuses a release that is known to be wrong before anything begins.
func (m *Module) may(c *core.Ctx, a *App, e Env, anyway []string, short bool) error {
	if _, err := m.trusted(c, a); err != nil {
		return err
	}
	if e.Strict && a.Plan.Style != release.Static && len(a.Checks) == 0 {
		return fault.New(409, "DEP-NO-CHECK", "“"+e.Label+"” needs a health check.", "Say under Checks how NOVA sees that this application works.")
	}
	if a.Plan.Style != release.Static && !slices.Contains(anyway, "variables") {
		l, err := m.missing(c, a, e)
		if err != nil {
			return err
		}
		if len(l) > 0 {
			return missingFault(l, e)
		}
	}
	if need, free, known := m.needed(a, e.Name); known && !short && e.Strategy == "beside" && m.place(a.ID, e.Name, live) != nil && need > free && !slices.Contains(anyway, "memory") {
		return fault.Spec("DEP-07-E1").With("need", need).With("free", free)
	}
	return nil
}

func (m *Module) start(c *core.Ctx, in StartIn) (StartOut, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return StartOut{}, err
	}
	if err := named(a, in.Name); err != nil {
		return StartOut{}, err
	}
	if err := in.Version.check(); err != nil {
		return StartOut{}, err
	}
	if len(in.Reason) > 2000 {
		return StartOut{}, fault.Invalid("reason", "Write a sentence or two.")
	}
	if (a.Plan.Method == release.Image) != (in.Version.Kind == "image") && in.Version.Kind != "release" {
		return StartOut{}, fault.Invalid("version", "This application is made from "+map[bool]string{true: "an image", false: "commits"}[a.Plan.Method == release.Image]+".")
	}
	if r := m.running(a.ID, in.Env); r != nil {
		return StartOut{}, busy(r)
	}
	e := *a.env(in.Env)
	if f := e.Frozen; f != nil && f.Why == "person" {
		x := fault.Spec("DEP-04-E2").With("env", e.Label).With("until", f.Until)
		x.Message = "“" + e.Label + "” is frozen."
		return StartOut{}, x
	}
	if err := m.may(c, a, e, in.Anyway, in.Short); err != nil {
		return StartOut{}, err
	}
	q := asked{kind: kindRelease, origin: "person", reason: strings.TrimSpace(in.Reason), want: wanted{Version: in.Version, Anyway: in.Anyway, Short: in.Short}}
	if in.Version.Kind == "release" {
		r, err := m.release(c, in.Version.Value)
		if err != nil || r.App != a.ID {
			return StartOut{}, fault.NotFound()
		}
		if r.State != stored {
			return StartOut{}, fault.Spec("DEP-10-E1")
		}
		if q.kind, q.want.Today = kindPromote, true; m.isLive(a.ID, in.Env, r.ID) {
			q.kind = kindRestart
		}
	}
	if in.Group && a.Group != "" {
		q.want.Next = m.group(c, a, in.Env, false)
	}
	c.Note("version", in.Version.Kind+" "+in.Version.Value)
	c.Note("env", in.Env)
	if len(in.Anyway) > 0 {
		c.Note("anyway", in.Anyway)
	}
	return started(m.begin(c, a, in.Env, q))
}

func (m *Module) isLive(app, env, rel string) bool {
	p := m.place(app, env, live)
	return p != nil && p.Release == rel
}

// group lists the applications that follow in a row, in their order; for going
// back it is turned around.
func (m *Module) group(c *core.Ctx, a *App, env string, back bool) []string {
	l := m.list(func(o *App) bool {
		return o.Project == a.Project && o.Group == a.Group && o.ID != a.ID && o.env(env) != nil && c.May("apps.deploy", m.object(o, env))
	})
	slices.SortStableFunc(l, func(x, y *App) int { return x.Order - y.Order })
	if back {
		slices.Reverse(l)
	}
	out := []string{}
	for _, o := range l {
		out = append(out, o.ID)
	}
	return out
}

// follow starts the next application of a row with the rights of the person
// who began it.
func (m *Module) follow(ctx context.Context, r *Run) {
	for i, id := range r.Want.Next {
		a := m.get(id)
		if a == nil || a.env(r.Env) == nil {
			continue
		}
		c, err := m.k.ForPerson(ctx, r.PersonID, "releases.start", "DEP-04")
		if err != nil {
			return
		}
		if _, err = m.mine(c, "apps.deploy", id, r.Env); err != nil {
			continue
		}
		q := asked{kind: r.Kind, origin: "person", reason: r.Reason, want: r.Want}
		q.want.Next, q.want.Commit = r.Want.Next[i+1:], ""
		if r.Kind == kindBack {
			t := m.backTo(ctx, a, r.Env)
			if t == nil {
				continue
			}
			q.want.Version = Version{"release", t.ID}
		} else if a.Plan.Method == release.Image {
			q.want.Version = Version{"image", a.Plan.Image}
		} else if q.want.Commit = r.Commit(); q.want.Commit != "" {
			q.want.Version = Version{"commit", q.want.Commit}
		}
		if _, err := m.begin(c, a, r.Env, q); err != nil {
			m.k.Log.Warn("the next application of a group was not started", "app", a.Name, "err", err)
			continue
		}
		return
	}
}

func (m *Module) promote(c *core.Ctx, in PromoteIn) (StartOut, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.To)
	if err != nil {
		return StartOut{}, err
	}
	if _, err := m.mine(c, "apps.read", in.App, in.From); err != nil {
		return StartOut{}, err
	}
	if err := named(a, in.Name); err != nil {
		return StartOut{}, err
	}
	p := m.place(a.ID, in.From, live)
	switch {
	case in.From == in.To:
		return StartOut{}, fault.Invalid("to", "Choose another environment.")
	case p == nil:
		return StartOut{}, fault.New(409, "DEP-NOTHING-LIVE", "Nothing is live there yet.", "Release a version there first.")
	case m.isLive(a.ID, in.To, p.Release):
		return StartOut{}, fault.New(409, "DEP-SAME", "Both environments already have this release.", "Nothing has to be done.")
	}
	if err := m.may(c, a, *a.env(in.To), in.Anyway, false); err != nil {
		return StartOut{}, err
	}
	c.Note("version", "release "+p.Release)
	c.Note("from", in.From)
	c.Note("env", in.To)
	return started(m.begin(c, a, in.To, asked{kind: kindPromote, origin: "person", want: wanted{Version: Version{"release", p.Release}, Anyway: in.Anyway, Today: true, From: in.From}}))
}

// backTo is the release that a person would choose: the one that waits, or the
// last one that worked here.
func (m *Module) backTo(ctx context.Context, a *App, env string) *Release {
	now := m.place(a.ID, env, live)
	if p := m.place(a.ID, env, standby); p != nil {
		if r, err := m.release(ctx, p.Release); err == nil && r.State == stored {
			return r
		}
	}
	for _, r := range m.workedIn(ctx, a, env) {
		if now == nil || r.ID != now.Release {
			return r
		}
	}
	return nil
}

// workedIn are the stored releases that were live in an environment, the last
// one first.
func (m *Module) workedIn(ctx context.Context, a *App, env string) []*Release {
	runs, err := m.runsWhere(ctx, `WHERE app=? AND env=? AND release<>'' AND state IN ('done','watching') AND kind<>'trial' ORDER BY started_at DESC LIMIT 500`, a.ID, env)
	if err != nil {
		return nil
	}
	out, seen := []*Release{}, map[string]bool{}
	for _, r := range runs {
		if seen[r.Release] || r.SwitchedAt == "" {
			continue
		}
		seen[r.Release] = true
		if x, err := m.release(ctx, r.Release); err == nil && x.State == stored && x.Worked {
			out = append(out, x)
		}
	}
	return out
}

func (m *Module) backPlan(c *core.Ctx, in BackPlanIn) (out BackPlan, err error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return out, err
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return out, err
	}
	e := *a.env(in.Env)
	out = BackPlan{Back: []*ReleaseView{}, Lost: []release.CommitInfo{}, Database: []release.Change{}, Settings: []SettingChange{}}
	now := m.place(a.ID, in.Env, live)
	for _, r := range m.workedIn(c, a, in.Env) {
		if now == nil || r.ID != now.Release {
			out.Back = append(out.Back, m.showRelease(r, in.Env))
		}
	}
	t := m.backTo(c, a, in.Env)
	if in.Release != "" {
		r, err := m.release(c, in.Release)
		if err != nil || r.App != a.ID {
			return out, fault.NotFound()
		}
		if r.State != stored {
			// The nearest one that is still here.
			out.Release = m.showRelease(r, in.Env)
			best := time.Duration(1 << 62)
			for _, x := range out.Back {
				if d := core.ParseTime(x.CreatedAt).Sub(core.ParseTime(r.CreatedAt)).Abs(); d < best {
					best, out.Nearest = d, x
				}
			}
			return out, nil
		}
		t = r
	}
	if t == nil {
		return out, nil
	}
	out.Release = m.showRelease(t, in.Env)
	if now != nil {
		n, err := m.release(c, now.Release)
		if err != nil {
			return out, err
		}
		if n.Commit != "" && t.Commit != "" && n.Commit != t.Commit {
			// The host may be away and commits may be gone; going back needs neither.
			if x, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpCommits, release.CommitsIn{Dir: at.Dir, From: t.Commit, To: n.Commit, Limit: 100}); err == nil {
				out.Lost = some(x.Commits)
			}
		}
		if ch, err := m.changesOf(c, a, at.Account, n, t.ID); err == nil {
			out.Database = ch.New
		}
	}
	if then, ok := t.Then[in.Env]; ok && t.Plan.Style != release.Static {
		if out.Settings, err = m.settingsDiffer(c, a, e, then, true); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (m *Module) back(c *core.Ctx, in BackIn) (StartOut, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return StartOut{}, err
	}
	if err := named(a, in.Name); err != nil {
		return StartOut{}, err
	}
	if in.Settings != "" && in.Settings != "then" && in.Settings != "today" {
		return StartOut{}, fault.Invalid("settings", "Choose the settings of that time or today's.")
	}
	t := m.backTo(c, a, in.Env)
	if in.Release != "" {
		if t, err = m.release(c, in.Release); err != nil || t.App != a.ID {
			return StartOut{}, fault.NotFound()
		}
	}
	if t == nil {
		return StartOut{}, fault.New(409, "DEP-NOTHING-BEFORE", "There is no former release to go back to.", "Release a repaired version.")
	}
	if t.State != stored {
		f := fault.Spec("DEP-10-E1")
		if l := m.workedIn(c, a, in.Env); len(l) > 0 {
			f = f.With("nearest", l[0].ID)
		}
		return StartOut{}, f
	}
	if m.isLive(a.ID, in.Env, t.ID) {
		return StartOut{}, fault.New(409, "DEP-SAME", "This release is already live.", "Nothing has to be done.")
	}
	q := asked{kind: kindBack, origin: "person", want: wanted{Version: Version{"release", t.ID}, Today: in.Settings == "today", Commit: t.Commit}}
	if p := m.place(a.ID, in.Env, standby); q.want.Today && p != nil && p.Release == t.ID {
		// The waiting program has the settings of its own start.
		at, err := m.placeFor(a.Project)
		if err != nil {
			return StartOut{}, err
		}
		if _, err := m.stopUnit(c, a, at.Account, in.Env, t.ID, 0); err != nil {
			return StartOut{}, err
		}
		if err := m.unplace(c, a.ID, in.Env, t.ID); err != nil {
			return StartOut{}, err
		}
	}
	if in.Group && a.Group != "" {
		q.want.Next = m.group(c, a, in.Env, true)
	}
	if now := m.place(a.ID, in.Env, live); now != nil {
		c.Note("former", now.Release)
	}
	c.Note("release", t.ID)
	c.Note("settings", or(in.Settings, "then"))
	return started(m.begin(c, a, in.Env, q))
}
