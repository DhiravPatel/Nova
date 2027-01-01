package dep

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

type ListIn struct {
	App    string `json:"app"`
	Env    string `json:"env,omitempty"`
	Person string `json:"person,omitempty"`
	Result string `json:"result,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Search string `json:"search,omitempty"`
	After  string `json:"after,omitempty"` // the last run that is there already
	Limit  int    `json:"limit,omitempty"`
}

func (in ListIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

// Mark is one moment on the time line.
type Mark struct {
	At    string `json:"at"`
	Kind  string `json:"kind"` // release, back, alert
	Title string `json:"title"`
	Run   string `json:"run,omitempty"`
	Alert string `json:"alert,omitempty"`
}

type Runs struct {
	Runs  []*RunView `json:"runs"`
	More  bool       `json:"more"`
	Marks []Mark     `json:"marks,omitempty"`
}

type CompareIn struct {
	App string `json:"app"`
	A   string `json:"a"`
	B   string `json:"b"`
}

func (in CompareIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type Package struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

type Language struct {
	Lang string `json:"lang"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

type Images struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

type Compared struct {
	Commits   release.Commits `json:"commits"`
	Variables []SettingChange `json:"variables"`
	Packages  []Package       `json:"packages"`
	Runtimes  []Language      `json:"runtimes"`
	Image     *Images         `json:"image,omitempty"`
	Files     []string        `json:"files"`
}

type OutputIn struct {
	App     string `json:"app"`
	Env     string `json:"env"`
	Release string `json:"release,omitempty"`
	logs.UnitAsk
}

func (in OutputIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

type CurvePoint struct {
	At       string  `json:"at"`
	Requests int     `json:"requests"`
	Errors   float64 `json:"errors"`
	Ms       float64 `json:"ms"`
	MemoryMB int     `json:"memoryMB"`
}

type Curves struct {
	Points []CurvePoint `json:"points"`
	Marks  []Mark       `json:"marks"`
}

func (in LogIn) Object() core.Object { return core.Object{Kind: "run", ID: in.Run} }

func (m *Module) historyActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "releases.list", Feature: "DEP-15", Permission: "apps.read"}, m.history)
	core.Handle(k, core.Action{Name: "releases.get", Feature: "DEP-15", Permission: "apps.read"}, func(c *core.Ctx, in RunIn) (*RunDetail, error) {
		r, err := m.seenRun(c, in.Run)
		if err != nil {
			return nil, err
		}
		return &RunDetail{RunView: *m.showRun(c, cached{}, r), Steps: r.Steps, Changes: some(r.Changes), Checks: some(r.Checks), Database: some(r.Changed)}, nil
	})
	core.Handle(k, core.Action{Name: "releases.compare", Feature: "DEP-15", Permission: "apps.read"}, m.compareReleases)
	core.Handle(k, core.Action{Name: "releases.look", Feature: "DEP-15", Permission: "apps.read"}, m.curves)
	core.Stream(k, core.Action{Name: "releases.log", Feature: "DEP-06", Permission: "apps.read"}, m.followLog)
	core.Stream(k, core.Action{Name: "releases.log.save", Feature: "DEP-06", Permission: "apps.read"}, m.saveLog)
	core.Stream(k, core.Action{Name: "releases.output", Feature: "DEP-06", Permission: "apps.read"}, func(c *core.Ctx, in OutputIn, s *rpc.Stream) error {
		a, err := m.mine(c, "apps.read", in.App, in.Env)
		if err == nil {
			err = in.Check()
		}
		if err != nil {
			return err
		}
		if in.Release == "" {
			p := m.place(a.ID, in.Env, live)
			if p == nil {
				return fault.New(409, "DEP-NOTHING-LIVE", "Nothing is live there yet.", "Release a version first.")
			}
			in.Release = p.Release
		}
		r, err := m.release(c, in.Release)
		if err != nil || r.App != a.ID {
			return fault.NotFound()
		}
		at, err := m.placeFor(a.Project)
		if err != nil {
			return err
		}
		if r.Plan.Style == release.Static {
			return fault.New(409, "DEP-NO-PROGRAM", "Static files have no program that writes something.", "Visitors are shown under Domains.")
		}
		after, first := int64(-1), true
		if c.After != nil {
			after = *c.After
		}
		resumed := after >= 0
		return m.output(c, a, at.Account, in.Env, r, after, 1000, func(l []unit.Line) error {
			x := in.Message(after, l)
			x.Live, x.Resumed = first, first && resumed
			if len(l) > 0 {
				after = x.Seq
			}
			first = false
			return s.Send(x)
		})
	})
	core.Handle(k, core.Action{Name: "releases.star", Feature: "DEP-22", Permission: "apps.manage"}, func(c *core.Ctx, in StarIn) (*ReleaseView, error) {
		r, err := m.release(c, in.Release)
		if err != nil {
			return nil, err
		}
		if _, err := m.mine(c, "apps.manage", r.App, ""); err != nil {
			return nil, err
		}
		r.Star = in.Star
		c.Note("star", in.Star)
		if err := m.saveRelease(c, r); err != nil {
			return nil, err
		}
		m.tell()
		return m.showRelease(r, ""), nil
	})
	k.Locate("release", func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		r, err := m.release(ctx, o.ID)
		if err != nil {
			return nil, false
		}
		if a := m.get(r.App); a != nil {
			return []core.Object{a.object()}, true
		}
		return nil, false
	})
}

type StarIn struct {
	Release string `json:"release"`
	Star    bool   `json:"star"`
}

func (in StarIn) Object() core.Object { return core.Object{Kind: "release", ID: in.Release} }

func (m *Module) history(c *core.Ctx, in ListIn) (out Runs, err error) {
	a, err := m.mine(c, "apps.read", in.App, in.Env)
	if err != nil {
		return out, err
	}
	results := []string{"", runDone, runFailed, runStopped, runReversed, runWatching, runRunning, runWaiting}
	if !slices.Contains(results, in.Result) {
		return out, fault.Invalid("result", "Choose one of the offered results.")
	}
	for _, t := range []string{in.From, in.To} {
		if t != "" && core.ParseTime(t).IsZero() {
			return out, fault.Invalid("from", "Choose a time.")
		}
	}
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 50
	}
	q, args := `WHERE app=?`, []any{a.ID}
	and := func(s string, v ...any) { q += " AND " + s; args = append(args, v...) }
	if in.Env != "" {
		and("env=?", in.Env)
	}
	if in.Result != "" {
		and("state=?", in.Result)
	}
	if in.Person != "" {
		and("person=?", in.Person)
	}
	if in.From != "" {
		and("started_at>=?", core.FormatTime(core.ParseTime(in.From)))
	}
	if in.To != "" {
		and("started_at<=?", core.FormatTime(core.ParseTime(in.To)))
	}
	if s := strings.TrimSpace(in.Search); s != "" {
		if len(s) > 200 {
			return out, fault.Invalid("search", "Search for fewer letters.")
		}
		e := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
		and(`(release IN (SELECT id FROM dep_releases WHERE app=? AND (commit_id LIKE ? ESCAPE '\' OR json_extract(spec,'$.subject') LIKE ? ESCAPE '\' OR json_extract(spec,'$.author') LIKE ? ESCAPE '\' OR json_extract(spec,'$.ref') LIKE ? ESCAPE '\')) OR json_extract(spec,'$.person') LIKE ? ESCAPE '\')`,
			a.ID, e+"%", "%"+e+"%", "%"+e+"%", "%"+e+"%", "%"+e+"%")
	}
	if in.After != "" {
		and("(started_at, id) < (SELECT started_at, id FROM dep_runs WHERE id=?)", in.After)
	}
	args = append(args, in.Limit+1)
	l, err := m.runsWhere(c, q+` ORDER BY started_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return out, err
	}
	if out.Runs, out.Marks = []*RunView{}, []Mark{}; len(l) > in.Limit {
		out.More, l = true, l[:in.Limit]
	}
	seen := cached{}
	for _, r := range l {
		if c.May("apps.read", m.object(a, r.Env)) {
			out.Runs = append(out.Runs, m.showRun(c, seen, r))
		}
	}
	return out, nil
}

func (m *Module) compareReleases(c *core.Ctx, in CompareIn) (out Compared, err error) {
	a, err := m.mine(c, "apps.read", in.App, "")
	if err != nil {
		return out, err
	}
	x, err1 := m.release(c, in.A)
	y, err2 := m.release(c, in.B)
	if err1 != nil || err2 != nil || x.App != a.ID || y.App != a.ID {
		return out, fault.NotFound()
	}
	out = Compared{Commits: release.Commits{Commits: []release.CommitInfo{}, Files: []string{}}, Variables: []SettingChange{}, Packages: []Package{}, Runtimes: []Language{}, Files: []string{}}
	if x.Commit != "" && y.Commit != "" {
		at, err := m.placeFor(a.Project)
		if err != nil {
			return out, err
		}
		l, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpCommits, release.CommitsIn{Dir: at.Dir, From: x.Commit, To: y.Commit, Limit: 200})
		if err != nil {
			// What is stored with the releases still says a lot (DEP-15-E1).
			l = release.Commits{Commit: y.Commit, Gone: true}
		}
		l.Commits, l.Files = some(l.Commits), some(l.Files)
		out.Commits, out.Files = l, l.Files
	}
	names := map[string]bool{}
	for _, l := range []map[string]string{x.Packages, y.Packages} {
		for n := range l {
			names[n] = true
		}
	}
	for n := range names {
		if x.Packages[n] != y.Packages[n] {
			out.Packages = append(out.Packages, Package{n, x.Packages[n], y.Packages[n]})
		}
	}
	slices.SortFunc(out.Packages, func(a, b Package) int { return strings.Compare(a.Name, b.Name) })
	langs := map[string]*Language{}
	at := func(n string) *Language {
		if langs[n] == nil {
			langs[n] = &Language{Lang: n}
		}
		return langs[n]
	}
	for _, r := range x.Tools {
		at(r.Lang).From = r.Version
	}
	for _, r := range y.Tools {
		at(r.Lang).To = r.Version
	}
	for _, l := range langs {
		if l.From != l.To {
			out.Runtimes = append(out.Runtimes, *l)
		}
	}
	slices.SortFunc(out.Runtimes, func(a, b Language) int { return strings.Compare(a.Lang, b.Lang) })
	if x.Image != y.Image {
		out.Image = &Images{x.Image, y.Image}
	}
	// Settings of the same environment, where both were started.
	for env, then := range x.Then {
		now, ok := y.Then[env]
		if !ok || a.env(env) == nil || !c.May("apps.read", m.object(a, env)) {
			continue
		}
		out.Variables = append(out.Variables, between(then.Values, now.Values)...)
		out.Variables = append(out.Variables, between(then.Secrets, now.Secrets)...)
		break
	}
	slices.SortFunc(out.Variables, func(a, b SettingChange) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// between names what changed, never a value.
func between[T comparable](a, b map[string]T) []SettingChange {
	out := []SettingChange{}
	for n, v := range b {
		if old, ok := a[n]; !ok {
			out = append(out, SettingChange{n, "added"})
		} else if old != v {
			out = append(out, SettingChange{n, "value"})
		}
	}
	for n := range a {
		if _, ok := b[n]; !ok {
			out = append(out, SettingChange{n, "removed"})
		}
	}
	return out
}

// curves are the numbers of the last day in steps of half an hour, with the
// releases of that time.
func (m *Module) curves(c *core.Ctx, in EnvIn) (out Curves, err error) {
	a, err := m.mine(c, "apps.read", in.App, in.Env)
	if err != nil {
		return out, err
	}
	out = Curves{[]CurvePoint{}, []Mark{}}
	const wide = 30 * time.Minute
	end := m.now().Truncate(wide).Add(wide)
	begin := end.Add(-24 * time.Hour)
	if d, ok := m.entrance(); ok && len(d.AddressesOf(a.ID, in.Env)) > 0 {
		for t := begin; t.Before(end); t = t.Add(wide) {
			n, err := d.Numbers(c, a.ID, in.Env, 0, t, t.Add(wide))
			if err != nil {
				break
			}
			s := signsOf(n)
			out.Points = append(out.Points, CurvePoint{At: at(t), Requests: s.Requests, Errors: math.Round(s.Errors*100) / 100, Ms: s.SlowMs})
		}
		if p := m.place(a.ID, in.Env, live); p != nil && len(out.Points) > 0 {
			if s, ok := m.stateOf(a.ID, in.Env, p.Release); ok {
				out.Points[len(out.Points)-1].MemoryMB = s.MemoryMB
			}
		}
	}
	l, err := m.runsWhere(c, `WHERE app=? AND env=? AND kind<>'trial' AND started_at>=? ORDER BY started_at`, a.ID, in.Env, at(begin))
	if err != nil {
		return out, err
	}
	seen := cached{}
	for _, r := range l {
		x := m.from(c, seen, r.Release)
		if r.SwitchedAt == "" || x == nil {
			continue
		}
		k := Mark{At: r.SwitchedAt, Kind: "release", Title: or(x.Subject, version(x)), Run: r.ID}
		if r.Kind == kindBack || r.Kind == kindAutomatic {
			k.Kind = "back"
		}
		out.Marks = append(out.Marks, k)
		if r.State == runReversed {
			out.Marks = append(out.Marks, Mark{At: r.EndedAt, Kind: "alert", Title: r.Reason, Run: r.ID})
		}
	}
	return out, nil
}
