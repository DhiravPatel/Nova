package run

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/updater"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/cal"
)

var errNone = sql.ErrNoRows

// calendarDays: an older calendar is called old (RUN-05-E1).
const calendarDays = 60

// stored is the calendar that this server uses instead of the one of NOVA.
type stored struct {
	cal.Calendar
	Origin string `json:"origin"` // official, file, signed
}

// Changed is a date that somebody has set for this server.
type Changed struct {
	Day    string `json:"day"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     string `json:"at"`
}

// Postponed is a warning that waits.
type Postponed struct {
	Until  string `json:"until"`
	Reason string `json:"reason"`
	By     string `json:"by"`
}

// Affected is a project that uses a line.
type Affected struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Version string     `json:"version"`
	Days    int        `json:"days"` // lead time of this project
	OwnDays bool       `json:"ownDays"`
	Stage   string     `json:"stage"`
	Later   *Postponed `json:"later,omitempty"`
	// Mine: in the folders of this person's own account, so a trial can run.
	Mine bool `json:"mine"`
}

// Next is the line that NOVA suggests, with everything on the way there.
type Next struct {
	Line    string `json:"line"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"` // that can be installed here
	End     string `json:"end"`
	Changes []Step `json:"changes"`
}

// Step is what usually has to change for one line.
type Step struct {
	Line    string   `json:"line"`
	Changes []string `json:"changes"`
	Link    string   `json:"link,omitempty"`
}

// UsedLine is a line that something on this server uses.
type UsedLine struct {
	Lang     string     `json:"lang"`
	Language string     `json:"language"`
	Line     string     `json:"line"`
	Name     string     `json:"name,omitempty"`
	End      string     `json:"end"` // with the date of this server
	Official string     `json:"official"`
	Changed  *Changed   `json:"changed,omitempty"`
	Left     int        `json:"left"`  // days, negative when it is over
	Stage    string     `json:"stage"` // fine, soon, month, over, unknown
	Versions []string   `json:"versions"`
	Projects []Affected `json:"projects"`
	Services []run.Use  `json:"services"`
	Next     *Next      `json:"next,omitempty"`
}

// Support is the page about the end of support.
type Support struct {
	Checked   string         `json:"checked"`
	Origin    string         `json:"origin"` // nova, official, file, signed
	Languages []cal.Language `json:"languages"`
	Days      int            `json:"days"` // lead time of the server
	Warning   *fault.Fault   `json:"warning,omitempty"`
	Lines     []UsedLine     `json:"lines"`
}

// Stages, the worst last.
const (
	fine    = "fine"
	unknown = "unknown"
	soon    = "soon"
	month   = "month"
	over    = "over"
)

var stages = []string{fine, unknown, soon, month, over}

func stageOf(end string, now time.Time, lead int) (string, int) {
	t, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return unknown, 0
	}
	left := int(t.Sub(now.UTC().Truncate(24*time.Hour)).Hours() / 24)
	switch {
	case left < 0:
		return over, left
	case left <= 30:
		return month, left
	case left <= lead:
		return soon, left
	}
	return fine, left
}

func (m *Module) calendar(ctx context.Context) stored {
	s := stored{cal.Built(), "nova"}
	var b string
	if m.k.DB().QueryRowContext(ctx, `SELECT value FROM run_calendar WHERE id=1`).Scan(&b) != nil {
		return s
	}
	var own stored
	if json.Unmarshal([]byte(b), &own) != nil || own.Check() != nil {
		return s
	}
	// A new NOVA may bring a later one along.
	for _, l := range own.Languages {
		if was, ok := s.Language(l.ID); ok && l.Checked >= was.Checked {
			s.Calendar, s.Origin = s.With(cal.Calendar{Languages: []cal.Language{l}}), own.Origin
		}
	}
	return s
}

func (m *Module) dates(ctx context.Context) (map[string]Changed, error) {
	out := map[string]Changed{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT lang, line, day, reason, name, at FROM run_dates`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var lang, line string
		var x Changed
		if err := rows.Scan(&lang, &line, &x.Day, &x.Reason, &x.By, &x.At); err != nil {
			return nil, err
		}
		out[lang+" "+line] = x
	}
	return out, rows.Err()
}

func (m *Module) laters(ctx context.Context) (map[string]Postponed, error) {
	out := map[string]Postponed{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT project, lang, line, until, reason, name FROM run_later WHERE until >= ?`, today())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, lang, line string
		var x Postponed
		if err := rows.Scan(&p, &lang, &line, &x.Until, &x.Reason, &x.By); err != nil {
			return nil, err
		}
		out[p+" "+lang+" "+line] = x
	}
	return out, rows.Err()
}

// chosenBy are the versions of all projects, as they were resolved last.
func (m *Module) chosenBy(ctx context.Context) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT project, lang, version FROM run_choices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, l, v string
		if err := rows.Scan(&p, &l, &v); err != nil {
			return nil, err
		}
		if out[p] == nil {
			out[p] = map[string]string{}
		}
		out[p][l] = v
	}
	return out, rows.Err()
}

// lines compares the versions in use with the calendar. see limits the
// projects to those that somebody may know about.
func (m *Module) lines(ctx context.Context, c stored, see func(Project) bool) ([]UsedLine, error) {
	projects, err := m.every(ctx)
	if err != nil {
		return nil, err
	}
	chosen, err1 := m.chosenBy(ctx)
	dates, err2 := m.dates(ctx)
	laters, err3 := m.laters(ctx)
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, err
	}
	now := time.Now()
	lead := m.k.Settings.Int(setEnd)
	out := []UsedLine{}
	for _, p := range projects {
		if !see(p) {
			continue
		}
		for lang, version := range chosen[p.ID] {
			u := use(&out, c, dates, lang, version, now, lead)
			a := Affected{ID: p.ID, Name: p.Name, Version: version, Days: lead}
			if d := m.choices(ctx, p.ID).Warn; d > 0 {
				a.Days, a.OwnDays = d, true
			}
			a.Stage, _ = stageOf(u.End, now, a.Days)
			if x, ok := laters[p.ID+" "+lang+" "+u.Line]; ok {
				a.Later = &x
			}
			u.Projects = append(u.Projects, a)
			if slices.Index(stages, a.Stage) > slices.Index(stages, u.Stage) {
				u.Stage = a.Stage
			}
		}
	}
	return out, nil
}

// use finds or adds the line of a version.
func use(l *[]UsedLine, c stored, dates map[string]Changed, lang, version string, now time.Time, lead int) *UsedLine {
	line := cal.LineOf(lang, version)
	i := slices.IndexFunc(*l, func(u UsedLine) bool { return u.Lang == lang && u.Line == line })
	if i < 0 {
		u := UsedLine{Lang: lang, Language: name(lang), Line: line, Versions: []string{}, Projects: []Affected{}, Services: []run.Use{}}
		lg, _ := c.Language(lang)
		if x, ok := lg.Find(line); ok {
			u.Name, u.End, u.Official = x.Name, x.End, x.End
		}
		if d, ok := dates[lang+" "+line]; ok {
			u.Changed, u.End = &d, d.Day
		}
		u.Stage, u.Left = stageOf(u.End, now, lead)
		*l = append(*l, u)
		i = len(*l) - 1
	}
	u := &(*l)[i]
	if !slices.Contains(u.Versions, version) {
		u.Versions = append(u.Versions, version)
	}
	return u
}

// suggest names the next line: the one that NOVA recommends if it is later,
// otherwise the latest that still gets corrections.
func suggest(c stored, u UsedLine, offers []run.Offer, now time.Time) *Next {
	lg, ok := c.Language(u.Lang)
	if !ok {
		return nil
	}
	var best *cal.Line
	version := ""
	for _, o := range offers {
		line := cal.LineOf(u.Lang, o.Version)
		x, ok := lg.Find(line)
		if !ok || cal.Order(line, u.Line) <= 0 || x.End <= u.End || x.End < now.Format(time.DateOnly) || o.NoBuild || o.Missing != "" {
			continue
		}
		if best == nil || o.Recommended {
			best, version = &x, o.Version
			if o.Recommended {
				break
			}
		}
	}
	if best == nil {
		return nil
	}
	n := &Next{Line: best.Line, Name: best.Name, Version: version, End: best.End, Changes: []Step{}}
	for _, x := range slices.Backward(lg.Lines) {
		if cal.Order(x.Line, u.Line) > 0 && cal.Order(x.Line, best.Line) <= 0 && len(x.Changes) > 0 {
			n.Changes = append(n.Changes, Step{x.Line, x.Changes, x.Link})
		}
	}
	return n
}

func calendarWarning(checked string) *fault.Fault {
	t, err := time.Parse(time.DateOnly, checked)
	if err != nil {
		return nil //nolint:nilerr // without languages there is no day; every other calendar was checked (cal.Check)
	}
	n := int(time.Since(t).Hours() / 24)
	if n <= calendarDays {
		return nil
	}
	return fault.Spec("RUN-05-E1").With("days", n)
}

func (m *Module) supported(c *core.Ctx) (Support, error) {
	x := m.calendar(c)
	out := Support{Checked: x.Checked(), Origin: x.Origin, Languages: x.Languages, Days: m.k.Settings.Int(setEnd), Warning: calendarWarning(x.Checked())}
	mine := map[string]bool{}
	l, err := m.lines(c, x, func(p Project) bool {
		mine[p.ID] = p.Account == c.Person.Account
		return c.MayIn("projects.read", p.ID)
	})
	if err != nil {
		return out, err
	}
	now := time.Now()
	dates, err := m.dates(c)
	if err != nil {
		return out, err
	}
	offers := map[string][]run.Offer{}
	// What is installed for this account, and its services. Without a worker
	// the page still shows the projects.
	if o, err := core.Call[run.Overview](c, c.Worker(), "run.overview", struct{}{}); err == nil {
		for _, g := range o.Languages {
			offers[g.ID] = g.Offers
		}
		for _, i := range o.Installed {
			if !i.System {
				use(&l, x, dates, i.Lang, i.Version, now, out.Days)
			}
		}
		if w, err := m.usage(c); err == nil {
			for _, i := range w.Items {
				for _, s := range i.Users {
					if i.Kind != run.KindVersion || s.Kind != "service" && s.Kind != "schedule" {
						continue
					}
					if u := use(&l, x, dates, i.Lang, i.Version, now, out.Days); !slices.Contains(u.Services, s) {
						u.Services = append(u.Services, s)
					}
				}
			}
		}
	}
	for i := range l {
		u := &l[i]
		for j := range u.Projects {
			u.Projects[j].Mine = mine[u.Projects[j].ID]
		}
		slices.SortFunc(u.Projects, func(a, b Affected) int { return strings.Compare(a.Name, b.Name) })
		slices.Sort(u.Versions)
		u.Next = suggest(x, *u, offers[u.Lang], now)
	}
	slices.SortFunc(l, func(a, b UsedLine) int {
		return cmp.Or(cmp.Compare(slices.Index(stages, b.Stage), slices.Index(stages, a.Stage)), strings.Compare(a.End, b.End), strings.Compare(a.Lang, b.Lang), cal.Order(b.Line, a.Line))
	})
	out.Lines = l
	return out, nil
}

// ---- actions -----------------------------------------------------------------

type CalendarIn struct {
	Text string `json:"text"`
}

type DateIn struct {
	Lang   string `json:"lang"`
	Line   string `json:"line"`
	Day    string `json:"day"` // empty: the official one again
	Reason string `json:"reason"`
}

func (in DateIn) Object() core.Object {
	return core.Object{Kind: "runtime", ID: in.Lang + " " + in.Line, Name: name(in.Lang) + " " + in.Line}
}

type LaterIn struct {
	Project string `json:"project"`
	Lang    string `json:"lang"`
	Line    string `json:"line"`
	Until   string `json:"until"` // empty: warn again
	Reason  string `json:"reason"`
}

func (in LaterIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type WarnIn struct {
	Project string `json:"project"`
	Days    int    `json:"days"` // 0: as on the server
}

func (in WarnIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type TrialIn struct {
	Project string `json:"project"`
	Lang    string `json:"lang"`
	Version string `json:"version"`
}

func (in TrialIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

const calendarMax = 1 << 20

func (m *Module) support(k *core.Kernel) {
	core.Handle(k, core.Action{Name: "runtimes.support", Feature: "RUN-05", Timeout: time.Minute}, func(c *core.Ctx, _ struct{}) (Support, error) { return m.supported(c) })

	// The lines of one project, also for people who see only this one.
	core.Handle(k, core.Action{Name: "projects.support", Feature: "RUN-05", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, in ProjectIn) (Support, error) {
		p, err := m.seen(c, in.Project, "projects.read")
		if err != nil {
			return Support{}, err
		}
		x := m.calendar(c)
		l, err := m.lines(c, x, func(o Project) bool { return o.ID == p.ID })
		return Support{Checked: x.Checked(), Origin: x.Origin, Languages: []cal.Language{}, Days: k.Settings.Int(setEnd), Warning: calendarWarning(x.Checked()), Lines: l}, err
	})

	// The calendar counts for everybody here, so only those who change the
	// settings of the server replace it.
	core.Handle(k, core.Action{Name: "runtimes.calendar.update", Feature: "RUN-05", Permission: "server.settings", Risk: core.Change, Timeout: time.Minute}, func(c *core.Ctx, _ struct{}) (map[string]string, error) {
		l, err := core.Call[[]json.RawMessage](c, c.Worker(), "run.calendar", struct{}{})
		if err != nil {
			return nil, err
		}
		now := m.calendar(c)
		for _, b := range l {
			o, err := cal.Official(b, today())
			if err != nil || !now.Newer(o) {
				return nil, fault.New(502, "RUN-CALENDAR", "The official lists could not be read.", "The calendar stays as it is. Try again later, or update NOVA.")
			}
			now.Calendar = now.With(o)
		}
		now.Origin = "official"
		return m.replace(c, now)
	})
	core.Handle(k, core.Action{Name: "runtimes.calendar.import", Feature: "RUN-05", Permission: "server.settings", Risk: core.Change}, func(c *core.Ctx, in CalendarIn) (map[string]string, error) {
		if len(in.Text) > calendarMax {
			return nil, fault.Invalid("text", "This file is too large for a calendar.")
		}
		now := m.calendar(c)
		next, origin, err := m.read([]byte(in.Text))
		if err != nil {
			return nil, err
		}
		if !now.Newer(next) {
			return nil, fault.New(409, "RUN-CALENDAR-OLD", "This file is older than the calendar here.", "Fetch the present file and bring it in again.")
		}
		now.Calendar, now.Origin = now.With(next), origin
		return m.replace(c, now)
	})
	core.Handle(k, core.Action{Name: "runtimes.calendar.date", Feature: "RUN-05", Permission: "server.settings", Risk: core.Change}, func(c *core.Ctx, in DateIn) (struct{}, error) {
		lg, _ := m.calendar(c).Language(in.Lang)
		x, ok := lg.Find(in.Line)
		if !ok {
			return struct{}{}, fault.NotFound()
		}
		if in.Reason = strings.TrimSpace(in.Reason); in.Day == "" {
			_, err := k.Records.Exec(c, `DELETE FROM run_dates WHERE lang=? AND line=?`, in.Lang, in.Line)
			c.Note("day", x.End)
			return struct{}{}, err
		}
		if !cal.Day(in.Day) {
			return struct{}{}, fault.Invalid("day", "Choose a day.")
		}
		if in.Reason == "" || len(in.Reason) > 500 {
			return struct{}{}, fault.Invalid("reason", "Write why another date counts here, in up to 500 characters.")
		}
		c.Note("day", in.Day)
		c.Note("reason", in.Reason)
		_, err := k.Records.Exec(c, `INSERT INTO run_dates VALUES (?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET day=excluded.day, reason=excluded.reason, person=excluded.person, name=excluded.name, at=excluded.at`,
			in.Lang, in.Line, in.Day, in.Reason, c.Person.ID, c.Person.Name, core.Now())
		if err == nil { // the stages begin anew with another date
			_, err = k.Records.Exec(c, `DELETE FROM run_told WHERE what LIKE ?`, "support "+in.Lang+" "+in.Line+" %")
		}
		return struct{}{}, err
	})
	core.Handle(k, core.Action{Name: "projects.support.later", Feature: "RUN-05", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in LaterIn) (struct{}, error) {
		if _, err := m.seen(c, in.Project, "projects.edit"); err != nil {
			return struct{}{}, err
		}
		if in.Until == "" {
			_, err := k.Records.Exec(c, `DELETE FROM run_later WHERE project=? AND lang=?`, in.Project, in.Lang)
			return struct{}{}, err
		}
		chosen, err := m.chosenBy(c)
		if err != nil {
			return struct{}{}, err
		}
		if v := chosen[in.Project][in.Lang]; v == "" || cal.LineOf(in.Lang, v) != in.Line {
			return struct{}{}, fault.NotFound()
		}
		if t, err := time.Parse(time.DateOnly, in.Until); err != nil || in.Until <= today() || t.After(time.Now().AddDate(1, 0, 1)) {
			return struct{}{}, fault.Invalid("until", "Choose a day within the next year.")
		}
		if in.Reason = strings.TrimSpace(in.Reason); in.Reason == "" || len(in.Reason) > 500 {
			return struct{}{}, fault.Invalid("reason", "Write why it can wait, in up to 500 characters.")
		}
		c.Note("until", in.Until)
		c.Note("reason", in.Reason)
		_, err = k.Records.Exec(c, `INSERT INTO run_later VALUES (?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET line=excluded.line, until=excluded.until, reason=excluded.reason, person=excluded.person, name=excluded.name, at=excluded.at`,
			in.Project, in.Lang, in.Line, in.Until, in.Reason, c.Person.ID, c.Person.Name, core.Now())
		return struct{}{}, err
	})
	core.Handle(k, core.Action{Name: "projects.support.warn", Feature: "RUN-05", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in WarnIn) (struct{}, error) {
		if in.Days != 0 && (in.Days < 30 || in.Days > 365) {
			return struct{}{}, fault.Invalid("days", "Choose between 30 and 365 days.")
		}
		if _, err := m.seen(c, in.Project, "projects.edit"); err != nil {
			return struct{}{}, err
		}
		x := m.choices(c, in.Project)
		x.Warn = in.Days
		c.Note("days", in.Days)
		return struct{}{}, m.choose(c, in.Project, x)
	})
	core.Handle(k, core.Action{Name: "projects.runtimes.trial", Feature: "RUN-05", Permission: "projects.run", Risk: core.Change}, m.trial)
}

// read takes a signed calendar of NOVA or one of the official lists.
func (m *Module) read(b []byte) (cal.Calendar, string, error) {
	bad := fault.New(409, "RUN-CALENDAR", "This file is no calendar that NOVA knows.", "Take the signed calendar of NOVA, schedule.json of Node.js or release-cycle.json of Python.")
	var e struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(b, &e) == nil && e.Kind != "" {
		var c cal.Calendar
		rel, err := install.LoadRelease(m.k.Dirs)
		if err != nil {
			return c, "", bad.WithDetail("This installation has no key for signed lists.")
		}
		key, err := updater.ParseKey(rel.NoticesKey)
		if err != nil {
			return c, "", bad.WithDetail(err.Error())
		}
		if err := updater.OpenCalendar(b, key, &c); err != nil {
			return c, "", fault.New(409, "RUN-CALENDAR-SIGNATURE", "The signature of this calendar is not right.", "Nothing was taken over. Fetch the file again from the page of NOVA.").WithDetail(err.Error())
		}
		if c.Check() != nil || slices.ContainsFunc(c.Languages, func(l cal.Language) bool { return l.Checked > today() }) {
			return c, "", bad
		}
		return c, "signed", nil
	}
	c, err := cal.Official(b, today())
	if err != nil {
		return c, "", bad
	}
	return c, "file", nil
}

func (m *Module) replace(c *core.Ctx, s stored) (map[string]string, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	c.Note("origin", s.Origin)
	c.Note("day", s.Checked())
	_, err = m.k.Records.Exec(c, `INSERT INTO run_calendar VALUES (1,?,?,?) ON CONFLICT DO UPDATE SET value=excluded.value, person=excluded.person, at=excluded.at`, string(b), c.Person.ID, core.Now())
	return map[string]string{"checked": s.Checked()}, err
}

// trial runs the project in a copy with another version.
func (m *Module) trial(c *core.Ctx, in TrialIn) (core.JobInfo, error) {
	p, err := m.project(c, in.Project, true)
	if err != nil {
		return core.JobInfo{}, err
	}
	c.Target = p.object()
	if !p.Trusted {
		return core.JobInfo{}, notTrusted()
	}
	n, err := m.Needs(c, p)
	if err != nil {
		return core.JobInfo{}, err
	}
	now := using(n)
	if now[in.Lang] == "" {
		return core.JobInfo{}, fault.Invalid("lang", "This project does not use this language.")
	}
	o, err := core.Call[run.Overview](c, c.Worker(), "run.overview", struct{}{})
	if err != nil {
		return core.JobInfo{}, err
	}
	here := slices.ContainsFunc(o.Installed, func(v run.Version) bool { return v.Lang == in.Lang && v.Version == in.Version })
	offered := slices.ContainsFunc(o.Languages, func(l run.Language) bool {
		return l.ID == in.Lang && slices.ContainsFunc(l.Offers, func(x run.Offer) bool { return x.Version == in.Version })
	})
	if !here && !offered {
		return core.JobInfo{}, fault.Invalid("version", "Choose a version from the list.")
	}
	if !here && !c.Can("runtimes.install") {
		return core.JobInfo{}, Missing(run.Need{Lang: in.Lang, Name: name(in.Lang), Wish: in.Version, Get: in.Version})
	}
	c.Note("language", in.Lang)
	c.Note("version", in.Version)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.trial", Title: fmt.Sprintf("Try “%s” with %s %s", p.Name, name(in.Lang), in.Version), Object: p.object(), CanStop: true, Heavy: true,
		StopEffect: "The copy is deleted. The project itself is not touched.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		if !here {
			if _, err := m.InstallVersion(j, in.Lang, in.Version); err != nil {
				return nil, err
			}
		}
		w := run.TrialIn{CheckIn: run.CheckIn{Project: p.ID, Dir: p.Dir, Use: now}, Lang: in.Lang, Version: in.Version, Scripts: m.k.Settings.String(setScripts), StoreMB: m.storeMB()}
		for _, s := range n.Sets {
			if s.Lang == in.Lang && s.Works {
				w.Manager = s.Manager
				w.Allow = m.last(j.Ctx, p.ID)[s.Manager].Ran
			}
		}
		if w.Scripts == "never" {
			w.Allow = nil
		}
		var out *run.TrialOut
		err := follow.Each(j.Ctx, j.Worker(), "run.trial", w, func(x run.TrialMsg) {
			if x.Step != nil {
				say(j, x.Step)
			}
			if x.Out != nil {
				out = x.Out
			}
		})
		if err == nil && out == nil {
			err = errors.New("the worker gave no result")
		}
		if err != nil {
			return nil, err
		}
		return out, nil
	})
}

// ---- once a day ----------------------------------------------------------------

// daily looks at the calendar, at projects whose packages were checked
// before, and at the trash. A day is counted by its date, so that frequent
// restarts of NOVA neither repeat nor skip it.
func (m *Module) daily(ctx context.Context) {
	if !m.once(ctx, "", "day "+today()) {
		return
	}
	_, _ = m.k.Records.Exec(ctx, `DELETE FROM run_told WHERE project='' AND what LIKE 'day %' AND what<>?`, "day "+today())
	m.Daily(ctx)
}

// Daily does the work of a day. Tests call it directly.
func (m *Module) Daily(ctx context.Context) {
	c := m.k.System(ctx, "runtimes.daily", "RUN-05")
	projects, err := m.every(ctx)
	if err != nil {
		m.k.Log.Warn("the daily look at versions did not work", "err", err)
		return
	}
	for _, p := range projects {
		if ctx.Err() != nil {
			return
		}
		// The versions may have been changed with an editor.
		if _, err := m.needsOf(c, p); err != nil {
			m.k.Log.Info("the versions of a project could not be read", "project", p.ID, "err", err)
		}
	}
	m.warn(c)
	for _, p := range projects {
		var x int
		if ctx.Err() != nil || m.k.DB().QueryRowContext(ctx, `SELECT 1 FROM run_weak WHERE project=?`, p.ID).Scan(&x) != nil {
			continue // only projects that somebody has checked once
		}
		if err := m.compare(c, p, func(*run.Step) {}); err != nil {
			m.k.Log.Info("the packages of a project could not be compared", "project", p.ID, "err", err)
			continue
		}
		if r, err := m.report(ctx, p); err == nil {
			m.announce(c, p, r, true)
		}
	}
	m.sweep(c)
}

// warn tells once for each project and stage that support ends.
func (m *Module) warn(c *core.Ctx) {
	l, err := m.lines(c, m.calendar(c), func(Project) bool { return true })
	if err != nil {
		m.k.Log.Warn("the calendar of versions could not be compared", "err", err)
		return
	}
	for _, u := range l {
		for _, a := range u.Projects {
			if a.Stage == fine || a.Stage == unknown || a.Later != nil {
				continue
			}
			if !m.once(c, a.ID, "support "+u.Lang+" "+u.Line+" "+a.Stage) {
				continue
			}
			o := core.Object{Kind: "project", ID: a.ID, Name: a.Name, Project: a.ID}
			m.k.Emit("runtime.support-ending", o, core.Data{"version": u.Language + " " + u.Line, "date": u.End, "projects": []string{a.ID}})
			title, sev := fmt.Sprintf("%s %s gets no more corrections after %s", u.Language, u.Line, u.End), dsk.Info
			switch a.Stage {
			case month:
				sev = dsk.Warning
			case over:
				title, sev = fmt.Sprintf("%s %s no longer gets corrections since %s", u.Language, u.Line, u.End), dsk.Warning
			}
			m.tell(c, dsk.Note{Cause: "support:" + a.ID + ":" + u.Lang, Need: "projects.read", Severity: sev, Title: title, Object: o, Project: dsk.Project{ID: a.ID, Name: a.Name},
				Body: "“" + a.Name + "” uses it. The page Versions shows what usually has to change and can try the next version in a copy."})
		}
	}
}

// Ending is what other modules learn about the versions of a project.
type Ending struct {
	Lang, Name, Version string
	End                 string // day
	Stage               string // fine, soon, month, over, unknown
	Later               bool   // somebody has postponed the warning
}

// Support is offered as "run.support" for SEC, PRJ and ALR.
type Supports interface {
	EndingOf(ctx context.Context, project string) ([]Ending, error)
}

func (o offered) EndingOf(ctx context.Context, project string) ([]Ending, error) {
	l, err := o.m.lines(ctx, o.m.calendar(ctx), func(p Project) bool { return p.ID == project })
	out := []Ending{}
	for _, u := range l {
		for _, a := range u.Projects {
			out = append(out, Ending{u.Lang, u.Language, a.Version, u.End, a.Stage, a.Later != nil})
		}
	}
	return out, err
}
