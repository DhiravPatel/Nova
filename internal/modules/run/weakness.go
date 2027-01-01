package run

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/weak"
)

// staleDays: older weakness data are called old (RUN-08-E1).
const staleDays = 7

// How urgent a weakness is.
const (
	Now   = "now"
	Soon  = "soon"
	Later = "later"
)

// Weakness is one entry of the list of a project.
type Weakness struct {
	weak.Finding
	Urgency string `json:"urgency"`
	// Branch: NOVA can prepare the upgrade on a branch of its own.
	Branch  bool  `json:"branch"`
	Watched *Kept `json:"watched,omitempty"`
}

// Kept is a decision about an entry: put aside until a day, or watched until
// a correction exists.
type Kept struct {
	Weakness string `json:"weakness"`
	Package  string `json:"package"`
	Kind     string `json:"kind"` // aside, watch
	Reason   string `json:"reason"`
	Until    string `json:"until,omitempty"` // day
	By       string `json:"by"`
	At       string `json:"at"`
	Title    string `json:"title,omitempty"`
}

// Report is everything that is known about the packages of a project.
type Report struct {
	Project string `json:"project"`
	Checked bool   `json:"checked"`
	// At is the age of the weakness data, Tried the last attempt.
	At    string `json:"at,omitempty"`
	Tried string `json:"tried,omitempty"`
	// Warning is RUN-08-E1 when the data are old, Problem why the last
	// attempt failed.
	Warning *fault.Fault `json:"warning,omitempty"`
	Problem string       `json:"problem,omitempty"`
	// Reachable: names under which visitors reach the project.
	Reachable []string    `json:"reachable"`
	Level     string      `json:"level"`
	Dev       string      `json:"dev"` // development tools: apart, yes, no
	Own       bool        `json:"own"` // the project has settings of its own
	Locks     []weak.Lock `json:"locks"`
	Total     int         `json:"total"`
	Private   int         `json:"private"`
	Unknown   int         `json:"unknown"`
	Attacks   string      `json:"attacks,omitempty"`
	List      []Weakness  `json:"list"`
	DevList   []Weakness  `json:"devList"` // if development tools are shown apart
	Below     int         `json:"below"`   // less severe than the chosen level
	Aside     []Kept      `json:"aside"`
}

type WeaknessIn struct {
	Project  string `json:"project"`
	Weakness string `json:"weakness"`
	Package  string `json:"package"`
	Kind     string `json:"kind,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Until    string `json:"until,omitempty"`
}

func (in WeaknessIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type LevelIn struct {
	Project string `json:"project"`
	Level   string `json:"level,omitempty"` // empty: as on the server
	Dev     string `json:"dev,omitempty"`
}

func (in LevelIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

// every returns all projects, for what does not begin with a person.
func (m *Module) every(ctx context.Context) ([]Project, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	all, ok := ps.(interface {
		All(ctx context.Context) ([]Project, error)
	})
	if !ok {
		return nil, fault.Unavailable("projects")
	}
	return all.All(ctx)
}

// seen finds a project that the person may see, also one that belongs to
// another account: only what NOVA knows about it is shown then.
func (m *Module) seen(c *core.Ctx, id, permission string) (Project, error) {
	l, err := m.every(c)
	if err != nil {
		return Project{}, err
	}
	i := slices.IndexFunc(l, func(p Project) bool { return p.ID == id })
	if i < 0 || !c.MayIn(permission, id) {
		return Project{}, fault.NotFound()
	}
	c.Target = l[i].object()
	return l[i], nil
}

func (m *Module) weaknesses(k *core.Kernel) {
	core.Handle(k, core.Action{Name: "projects.weaknesses", Feature: "RUN-08"}, func(c *core.Ctx, in ProjectIn) (Report, error) {
		p, err := m.seen(c, in.Project, "projects.read")
		if err != nil {
			return Report{}, err
		}
		return m.report(c, p)
	})
	core.Handle(k, core.Action{Name: "projects.weaknesses.check", Feature: "RUN-08"}, func(c *core.Ctx, in ProjectIn) (core.JobInfo, error) {
		p, err := m.seen(c, in.Project, "projects.read")
		if err != nil {
			return core.JobInfo{}, err
		}
		return k.Jobs.Start(c, core.JobSpec{Kind: "projects.weaknesses", Title: "Look for weaknesses in “" + p.Name + "”", Object: p.object(), CanStop: true,
			StopEffect: "The result of the last check stays."}, func(j *core.Job) (any, error) {
			if err := m.compare(j.Ctx, p, func(s *run.Step) { say(j, s) }); err != nil {
				return nil, err
			}
			r, err := m.report(j.Ctx, p)
			if err == nil {
				m.announce(j.Ctx, p, r, false)
			}
			return map[string]int{"count": len(r.List)}, err
		})
	})
	core.Handle(k, core.Action{Name: "projects.weaknesses.keep", Feature: "RUN-08", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in WeaknessIn) (struct{}, error) {
		return struct{}{}, m.keep(c, in)
	})
	core.Handle(k, core.Action{Name: "projects.weaknesses.return", Feature: "RUN-08", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in WeaknessIn) (struct{}, error) {
		if _, err := m.seen(c, in.Project, "projects.edit"); err != nil {
			return struct{}{}, err
		}
		r, err := k.Records.Exec(c, `DELETE FROM run_accepted WHERE project=? AND weakness=? AND package=?`, in.Project, in.Weakness, in.Package)
		if err != nil {
			return struct{}{}, err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return struct{}{}, fault.NotFound()
		}
		c.Note("weakness", in.Weakness)
		c.Note("package", in.Package)
		return struct{}{}, nil
	})
	core.Handle(k, core.Action{Name: "projects.weaknesses.level", Feature: "RUN-08", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in LevelIn) (struct{}, error) {
		if in.Level != "" && !slices.Contains(weak.Severities, in.Level) {
			return struct{}{}, fault.Invalid("level", "Choose low, moderate, high or critical.")
		}
		if !slices.Contains([]string{"", "apart", "yes", "no"}, in.Dev) {
			return struct{}{}, fault.Invalid("dev", "Choose apart, yes or no.")
		}
		if _, err := m.seen(c, in.Project, "projects.edit"); err != nil {
			return struct{}{}, err
		}
		x := m.choices(c, in.Project)
		x.Level, x.Dev = in.Level, in.Dev
		c.Note("level", in.Level)
		return struct{}{}, m.choose(c, in.Project, x)
	})
}

// compare asks the worker and keeps the result. A failure is kept too, beside
// the last good result.
func (m *Module) compare(c *core.Ctx, p Project, step func(*run.Step)) error {
	var out *run.WeakOut
	err := follow.Each(c, c.WorkerOf(p.Account), "run.weak", run.DirIn{Dir: p.Dir, Project: p.ID}, func(x run.WeakMsg) {
		if x.Step != nil {
			step(x.Step)
		}
		if x.Out != nil {
			out = x.Out
		}
	})
	if err == nil && out == nil {
		err = errors.New("the worker gave no result")
	}
	if err != nil {
		if c.Err() == nil {
			_, _ = m.k.Records.Exec(c, `UPDATE run_weak SET tried=?, problem=? WHERE project=?`, core.Now(), fault.From(err).Message, p.ID)
		}
		return err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(c, `INSERT INTO run_weak VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at, tried=excluded.tried, problem=excluded.problem, result=excluded.result`,
		p.ID, core.FormatTime(out.Result.At), core.Now(), "", string(b))
	return err
}

func (m *Module) kept(ctx context.Context, project string) ([]Kept, error) {
	out := []Kept{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT weakness, package, kind, reason, until, name, at FROM run_accepted WHERE project=? ORDER BY at DESC, weakness`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Kept
		if err := rows.Scan(&x.Weakness, &x.Package, &x.Kind, &x.Reason, &x.Until, &x.By, &x.At); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func today() string { return time.Now().UTC().Format(time.DateOnly) }

// rank decides what is urgent: attacks that are known, the severity, whether
// it reaches visitors, and whether it is only a tool for development.
func rank(f weak.Finding, reachable bool) string {
	level := weak.Rank(f.Severity)
	switch {
	case f.Malicious:
		return Now // it may have done its harm while it was installed
	case f.Dev:
		if f.Attacked != "" {
			return Soon
		}
		return Later
	case f.Attacked != "", level >= 3 && reachable:
		return Now
	case level >= 2:
		return Soon
	}
	return Later
}

var order = []string{Now, Soon, Later}

func sortWeak(l []Weakness) {
	slices.SortStableFunc(l, func(a, b Weakness) int {
		attacked := func(w Weakness) int {
			if w.Attacked != "" || w.Malicious {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(slices.Index(order, a.Urgency), slices.Index(order, b.Urgency)), cmp.Compare(attacked(a), attacked(b)),
			cmp.Compare(weak.Rank(b.Severity), weak.Rank(a.Severity)), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
}

// report puts the stored result, the decisions and the settings together.
func (m *Module) report(ctx context.Context, p Project) (Report, error) {
	x := m.choices(ctx, p.ID)
	r := Report{Project: p.ID, Reachable: []string{}, Level: cmp.Or(x.Level, m.k.Settings.String(setLevel)), Dev: cmp.Or(x.Dev, "apart"), Own: x.Level != "" || x.Dev != "",
		Locks: []weak.Lock{}, List: []Weakness{}, DevList: []Weakness{}, Aside: []Kept{}}
	if d, ok := core.Use[interface {
		NamesOf(project, part string) []string
	}](m.k, "dom.names"); ok {
		r.Reachable = append(r.Reachable, d.NamesOf(p.ID, "")...)
	}
	var stored run.WeakOut
	var b string
	err := m.k.DB().QueryRowContext(ctx, `SELECT at, tried, problem, result FROM run_weak WHERE project=?`, p.ID).Scan(&r.At, &r.Tried, &r.Problem, &b)
	if errors.Is(err, errNone) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(b), &stored)
	}
	if err != nil {
		return r, err
	}
	r.Checked, r.Total, r.Private, r.Unknown, r.Attacks = true, stored.Total, stored.Result.Private, stored.Result.Unknown, stored.Result.Attacks
	if stored.Locks != nil {
		r.Locks = stored.Locks
	}
	if r.Problem == "" {
		r.Problem = stored.Result.Offline
	}
	if t, err := time.Parse(time.RFC3339Nano, r.At); err == nil {
		if n := int(time.Since(t).Hours() / 24); n > staleDays {
			f := fault.Spec("RUN-08-E1")
			f.Message = fmt.Sprintf("The weakness data are %d days old.", n)
			r.Warning = f.With("days", n)
		}
	}
	kept, err := m.kept(ctx, p.ID)
	if err != nil {
		return r, err
	}
	day := today()
	for _, f := range stored.Result.Findings {
		w := Weakness{Finding: f, Urgency: rank(f, len(r.Reachable) > 0), Branch: f.To != "" && (f.Manager == "npm" || f.Manager == "pip")}
		i := slices.IndexFunc(kept, func(x Kept) bool { return x.Weakness == f.ID && x.Package == f.Name })
		if i >= 0 && kept[i].Kind == "aside" && kept[i].Until >= day {
			x := kept[i]
			x.Title = f.Title
			if !slices.ContainsFunc(r.Aside, func(y Kept) bool { return y.Weakness == x.Weakness && y.Package == x.Package }) {
				r.Aside = append(r.Aside, x)
			}
			continue
		}
		if i >= 0 && kept[i].Kind == "watch" {
			w.Watched = &kept[i]
		}
		if f.Severity != weak.Unknown && weak.Rank(f.Severity) < weak.Rank(r.Level) && f.Attacked == "" {
			r.Below++
			continue
		}
		switch {
		case !f.Dev || r.Dev == "yes":
			r.List = append(r.List, w)
		case r.Dev == "apart":
			r.DevList = append(r.DevList, w)
		}
	}
	sortWeak(r.List)
	sortWeak(r.DevList)
	return r, nil
}

func (m *Module) keep(c *core.Ctx, in WeaknessIn) error {
	p, err := m.seen(c, in.Project, "projects.edit")
	if err != nil {
		return err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	switch in.Kind {
	case "aside":
		if in.Reason == "" || len(in.Reason) > 500 {
			return fault.Invalid("reason", "Write why this entry does not apply, in up to 500 characters.")
		}
		t, err := time.Parse(time.DateOnly, in.Until)
		if err != nil || in.Until <= today() || t.After(time.Now().AddDate(1, 0, 1)) {
			return fault.Invalid("until", "Choose a day within the next year.")
		}
	case "watch":
		if len(in.Reason) > 500 {
			return fault.Invalid("reason", "Write up to 500 characters.")
		}
		in.Until = ""
	default:
		return fault.Invalid("kind", "Put it aside or watch it.")
	}
	r, err := m.report(c, p)
	if err != nil {
		return err
	}
	is := func(w Weakness) bool { return w.ID == in.Weakness && w.Name == in.Package }
	if !slices.ContainsFunc(r.List, is) && !slices.ContainsFunc(r.DevList, is) {
		return fault.NotFound()
	}
	c.Note("weakness", in.Weakness)
	c.Note("package", in.Package)
	c.Note("reason", in.Reason)
	c.Note("until", in.Until)
	_, err = m.k.Records.Exec(c, `INSERT INTO run_accepted VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET kind=excluded.kind, reason=excluded.reason, until=excluded.until, person=excluded.person, name=excluded.name, at=excluded.at`,
		p.ID, in.Weakness, in.Package, in.Kind, in.Reason, in.Until, c.Person.ID, c.Person.Name, core.Now())
	return err
}

// once reports whether something is said for the first time.
func (m *Module) once(ctx context.Context, project, what string) bool {
	r, err := m.k.Records.Exec(ctx, `INSERT INTO run_told VALUES (?,?,?) ON CONFLICT DO NOTHING`, project, what, core.Now())
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

func (m *Module) tell(ctx context.Context, n dsk.Note) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	n.Kind, n.Module = dsk.KindNews, "RUN"
	if err := d.TellAll(ctx, n); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("a message about versions or packages was not told", "err", err)
	}
}

// announce says what is new, each weakness once. Only the daily check also
// sends a message; who checks by hand sees the list.
func (m *Module) announce(c *core.Ctx, p Project, r Report, message bool) {
	fresh, here, fixed := []string{}, map[string]bool{}, []string{}
	urgent := false
	for _, w := range r.List {
		k := "weak " + w.ID + " " + w.Name
		here[k] = true
		if m.once(c, p.ID, k) {
			fresh = append(fresh, w.Name)
			urgent = urgent || w.Urgency == Now
			m.k.Emit("project.weakness-found", p.object(), core.Data{"project": p.ID, "package": w.Name, "severity": w.Severity, "fixed": w.To})
		}
		if w.Watched != nil && w.To != "" && m.once(c, p.ID, "fixed "+w.ID+" "+w.Name) {
			fixed = append(fixed, w.Name+" "+w.To)
		}
	}
	// What is gone and comes back is told again.
	rows, err := m.k.DB().QueryContext(c, `SELECT what FROM run_told WHERE project=? AND what LIKE 'weak %'`, p.ID)
	if err == nil {
		old := []string{}
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil && !here[s] {
				old = append(old, s)
			}
		}
		rows.Close()
		for _, s := range old {
			_, _ = m.k.Records.Exec(c, `DELETE FROM run_told WHERE project=? AND what=?`, p.ID, s)
		}
	}
	if !message {
		return
	}
	about := dsk.Project{ID: p.ID, Name: p.Name}
	if len(fresh) > 0 {
		slices.Sort(fresh)
		fresh = slices.Compact(fresh)
		sev := dsk.Info
		if urgent {
			sev = dsk.Warning
		}
		m.tell(c, dsk.Note{Cause: "weakness:" + p.ID, Need: "projects.read", Severity: sev, Object: p.object(), Project: about,
			Title: fmt.Sprintf("“%s” uses packages with known weaknesses", p.Name), Body: "New: " + some(fresh) + "."})
	}
	if len(fixed) > 0 {
		m.tell(c, dsk.Note{Cause: "weakness-fixed:" + p.ID, Need: "projects.read", Severity: dsk.Info, Object: p.object(), Project: about,
			Title: fmt.Sprintf("A correction for “%s” is there", p.Name), Body: "You watch these packages: " + some(fixed) + "."})
	}
}

// some names the first few.
func some(l []string) string {
	if len(l) > 4 {
		return strings.Join(l[:4], ", ") + fmt.Sprintf(" and %d more", len(l)-4)
	}
	return strings.Join(l, ", ")
}

// Summary is what other modules learn about the weaknesses of a project.
type Summary struct {
	At      time.Time      // age of the data
	Old     bool           // older than a week
	Count   map[string]int // by severity, without development tools, from the chosen level on
	Urgent  int            // those that should be solved now
	Unknown int            // packages that could not be compared
	List    []Weakness     // the most urgent first
}

// Weaknesses is offered as "run.weaknesses" for SEC and DEP.
type Weaknesses interface {
	// Weaknesses gives the last result; false if the project was never
	// checked. Nothing is asked for it.
	Weaknesses(ctx context.Context, project string) (Summary, bool, error)
	// Compare checks a project now, for example before a release.
	Compare(c *core.Ctx, project string) (Summary, error)
}

type offered struct{ m *Module }

func (o offered) Weaknesses(ctx context.Context, project string) (Summary, bool, error) {
	r, err := o.m.report(ctx, Project{ID: project})
	if err != nil || !r.Checked {
		return Summary{}, false, err
	}
	s := Summary{Old: r.Warning != nil, Count: map[string]int{}, Unknown: r.Unknown, List: r.List}
	s.At, _ = time.Parse(time.RFC3339Nano, r.At)
	for _, w := range r.List {
		s.Count[w.Severity]++
		if w.Urgency == Now {
			s.Urgent++
		}
	}
	return s, true, nil
}

func (o offered) Compare(c *core.Ctx, project string) (Summary, error) {
	l, err := o.m.every(c)
	if err != nil {
		return Summary{}, err
	}
	i := slices.IndexFunc(l, func(p Project) bool { return p.ID == project })
	if i < 0 {
		return Summary{}, fault.NotFound()
	}
	if err := o.m.compare(c, l[i], func(*run.Step) {}); err != nil {
		return Summary{}, err
	}
	s, _, err := o.Weaknesses(c, project)
	return s, err
}
