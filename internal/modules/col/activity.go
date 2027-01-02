package col

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// The activity (COL-06) tells events as a story. Which ones, and in which
// words, stands in one table. Rights are asked when somebody reads, never when
// something is written down.

const activityDays = 90

// telling is how one kind of event is told. {o} is the object.
type telling struct {
	need  string // the right to see it
	done  string // after the name of a person: "released {o}"
	by    string // without a person: "{o} went live"
	minor bool   // only under "all"
}

var story = map[string]telling{
	"project.created":           {"projects.read", "created the project {o}", "The project {o} was created", false},
	"project.imported":          {"projects.read", "brought in the project {o}", "The project {o} was brought in", false},
	"project.started":           {"projects.read", "started {o}", "{o} started", true},
	"project.stopped":           {"projects.read", "stopped {o}", "{o} stopped", true},
	"project.archived":          {"projects.read", "", "", false}, // see words
	"project.member-changed":    {comment, "", "", false},
	"project.variables-changed": {"projects.edit", "changed variables of {o}", "Variables of {o} changed", true},
	"project.readiness-changed": {"projects.read", "", "The readiness of {o} changed", true},
	"deployment.switched":       {"apps.read", "released {o}", "A new release of {o} went live", false},
	"deployment.rolled-back":    {"apps.read", "went back to an earlier release of {o}", "{o} went back to an earlier release", false},
	"deployment.reversed":       {"apps.read", "", "NOVA took a release of {o} back", false},
	"app.maintenance":           {"apps.read", "switched the maintenance page of {o}", "The maintenance page of {o} was switched", true},
	"app.installed":             {"projects.read", "installed {o}", "{o} was installed", false},
	"app.removed":               {"projects.read", "removed {o}", "{o} was removed", false},
	"domain.connected":          {"domains.read", "connected the address {o}", "The address {o} was connected", false},
	"route.changed":             {"domains.read", "changed the address {o}", "The address {o} changed", true},
	"certificate.failing":       {"domains.read", "", "The certificate of {o} could not be renewed", false},
	"database.created":          {"databases.read", "created the database {o}", "The database {o} was created", false},
	"database.restored":         {"databases.read", "restored the database {o}", "The database {o} was restored", false},
	"database.upgraded":         {"databases.read", "upgraded the database {o}", "The database {o} was upgraded", false},
	"backup.restored":           {"backups.read", "restored {o} from a backup", "{o} was restored from a backup", false},
	"backup.finished":           {"backups.read", "made a backup of {o}", "{o} was backed up", true},
	"schedule.changed":          {"automation.read", "changed the schedule {o}", "The schedule {o} changed", true},
	"service.failed":            {"services.read", "", "The service {o} failed", false},
	"container.created":         {"containers.read", "created the container {o}", "The container {o} was created", true},
	"container.removed":         {"containers.read", "removed the container {o}", "The container {o} was removed", true},
	"comment.added":             {comment, "commented on {o}", "", false},
	"guest.joined":              {comment, "", "{o} has a guest", false},
	"access.requested":          {"people.manage", "asked for more access", "Somebody asked for more access", false},
	"person.joined":             {"people.manage", "", "{o} joined", false},
	"update.finished":           {"packages.read", "installed updates", "Updates were installed", false},
	"nova.updated":              {"metrics.read", "updated NOVA", "NOVA was updated", false},
}

type ActivityIn struct {
	Project string `json:"project,omitempty"`
	Person  string `json:"person,omitempty"` // the name, as the entries show it
	Days    int    `json:"days,omitempty"`   // 7 if absent
	All     bool   `json:"all,omitempty"`
	People  bool   `json:"people,omitempty"` // without what machines did
}

// Entry is one line of the story. Equal ones of a day are one line.
type Entry struct {
	At     string      `json:"at"`
	Name   string      `json:"name"`
	Says   string      `json:"says"`
	By     string      `json:"by,omitempty"`
	Object core.Object `json:"object"`
	Count  int         `json:"count"`
	Times  []string    `json:"times"` // of the joined ones, at most 50
}

type ActivityOut struct {
	Entries []Entry  `json:"entries"`
	People  []string `json:"people"`
	More    bool     `json:"more"` // there is more than is shown
	// Nothing happened: COL-06-E1, with the next longer period.
	Empty  *fault.Fault `json:"empty,omitempty"`
	Longer int          `json:"longer,omitempty"`
	Weekly bool         `json:"weekly"`
}

type WeeklyIn struct {
	On bool `json:"on"`
}

func (m *Module) registerActivity() {
	k := m.k
	for name := range story {
		k.On(name, m.note)
	}
	core.Handle(k, core.Action{Name: "activity.list", Feature: "COL-06", Permission: "projects.read", Risk: core.View}, m.activity)
	core.Handle(k, core.Action{Name: "activity.weekly", Feature: "COL-06", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, func(c *core.Ctx, in WeeklyIn) (WeeklyIn, error) {
		_, err := k.Records.Exec(c, `INSERT INTO col_person VALUES (?,?,?) ON CONFLICT DO UPDATE SET weekly=excluded.weekly`, c.Person.ID, present, in.On)
		return in, err
	})
	k.Every(time.Hour, func(ctx context.Context) {
		old := core.FormatTime(m.now().AddDate(0, 0, -activityDays))
		if _, err := k.Records.Exec(ctx, `DELETE FROM col_activity WHERE at < ?`, old); err != nil && ctx.Err() == nil {
			k.Log.Warn("old activity was not removed", "err", err)
		}
		if now := m.now(); now.Weekday() == time.Monday && now.Hour() >= 8 {
			m.week(ctx)
		}
	})
}

func (m *Module) note(ctx context.Context, e core.Event) {
	if e.Person != "" {
		return // for one person only
	}
	by, _ := e.Data["by"].(string)
	detail := ""
	switch e.Name {
	case "project.member-changed":
		name, _ := e.Data["name"].(string)
		role, _ := e.Data["role"].(string)
		detail = role + "\n" + name
	case "project.archived":
		detail, _ = e.Data["state"].(string)
	case "comment.added":
		if e.Data["change"] != "added" {
			return
		}
	case "route.changed":
		if by == "" {
			return // follows from something else that is told
		}
	}
	project := e.Object.Project
	if project == "" && e.Object.Kind == "project" {
		project = e.Object.ID
	}
	if _, err := m.k.Records.Exec(ctx, `INSERT OR IGNORE INTO col_activity VALUES (?,?,?,?,?,?,?,?,?)`, e.ID, e.At, e.Name, e.Object.Kind, e.Object.ID, clean(e.Object.Name), project, clean(by), clean(detail)); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("an activity was not written down", "event", e.Name, "err", err)
	}
}

// words makes the sentence. Names of people and things are quoted or stand
// alone; the interface shows all of it as plain text.
func words(name, by, label, detail string, n int) string {
	o := "“" + label + "”"
	t := story[name]
	done, alone := t.done, t.by
	switch name {
	case "project.archived":
		if detail == "awake" {
			done, alone = "woke {o} up", "{o} woke up"
		} else {
			done, alone = "put {o} to rest", "{o} was put to rest"
		}
	case "project.member-changed":
		role, who, _ := strings.Cut(detail, "\n")
		if role == "" {
			done, alone = "removed "+who+" from {o}", who+" left {o}"
		} else {
			done, alone = "added "+who+" to {o} as "+role, who+" is now "+role+" in {o}"
		}
	}
	s := by + " " + done
	if by == "" || done == "" {
		s = alone
	}
	s = strings.ReplaceAll(s, "{o}", o)
	switch {
	case n == 2:
		s += " twice"
	case n > 2:
		s += " " + number(n) + " times"
	}
	return s
}

func number(n int) string {
	l := []string{"three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve"}
	if n-3 < len(l) {
		return l[n-3]
	}
	return fmt.Sprint(n)
}

// tale reads the entries that a person may know, newest first and joined.
func (m *Module) tale(ctx context.Context, p *core.Person, in ActivityIn) (out []Entry, people []string, more bool, err error) {
	const most = 300
	rows, err := m.k.DB().QueryContext(ctx, `SELECT at, name, kind, object, label, project, by_name, detail FROM col_activity WHERE at >= ? AND (?='' OR project=?) AND (?='' OR by_name=?) ORDER BY event DESC LIMIT 20000`,
		core.FormatTime(m.now().AddDate(0, 0, -in.Days)), in.Project, in.Project, in.Person, in.Person)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()
	out, people = []Entry{}, []string{}
	type group struct {
		i                       int
		by, label, name, detail string
	}
	groups, may := map[string]*group{}, map[string]bool{}
	for rows.Next() {
		var at, name, kind, object, label, project, by, detail string
		if err := rows.Scan(&at, &name, &kind, &object, &label, &project, &by, &detail); err != nil {
			return nil, nil, false, err
		}
		t, ok := story[name]
		if !ok || t.minor && !in.All || in.People && by == "" {
			continue
		}
		q := t.need + "\x00" + project + "\x00" + kind + "\x00" + object
		allowed, asked := may[q]
		if !asked {
			allowed = m.mayKnow(ctx, p, t.need, core.Object{Kind: kind, ID: object, Name: label, Project: project})
			may[q] = allowed
		}
		if !allowed {
			continue
		}
		if by != "" && !m.k.MayIn(p, comment, project) {
			// A guest does not learn who works here.
			if by = ""; in.Person != "" {
				continue
			}
		}
		if by != "" && !slices.Contains(people, by) {
			people = append(people, by)
		}
		g := strings.Join([]string{at[:min(10, len(at))], name, kind, object, by, detail}, "\x00")
		if x := groups[g]; x != nil {
			e := &out[x.i]
			if e.Count++; len(e.Times) < 50 {
				e.Times = append(e.Times, at)
			}
			continue
		}
		if len(out) == most {
			more = true
			break
		}
		groups[g] = &group{len(out), by, label, name, detail}
		out = append(out, Entry{At: at, Name: name, By: by, Object: core.Object{Kind: kind, ID: object, Name: label, Project: project}, Count: 1, Times: []string{at}})
	}
	for _, x := range groups {
		out[x.i].Says = words(x.name, x.by, x.label, x.detail, out[x.i].Count)
	}
	slices.Sort(people)
	return out, people, more, rows.Err()
}

// mayKnow asks for the right of the entry where the object is now, and where
// it was when it happened. What belongs to no project is for people whose
// right covers the whole server.
func (m *Module) mayKnow(ctx context.Context, p *core.Person, need string, o core.Object) bool {
	if !m.k.MayIn(p, need, o.Project) {
		return false
	}
	if l, ok := m.k.Places(ctx, p, core.Object{Kind: o.Kind, ID: o.ID}); ok && placeable[o.Kind] && len(l) > 0 {
		return slices.ContainsFunc(l, func(x core.Object) bool { return m.k.Decide(p, need, x).Allowed })
	}
	return true
}

func (m *Module) activity(c *core.Ctx, in ActivityIn) (out ActivityOut, err error) {
	if in.Days == 0 {
		in.Days = 7
	}
	if in.Days < 1 || in.Days > activityDays {
		return out, fault.Invalid("days", "Choose 1 to 90 days.")
	}
	if in.Project != "" && !c.MayIn("projects.read", in.Project) {
		return out, fault.NotFound()
	}
	if out.Entries, out.People, out.More, err = m.tale(c, c.Person, in); err != nil {
		return out, err
	}
	if len(out.Entries) == 0 {
		out.Empty = fault.Spec("COL-06-E1")
		for _, d := range []int{7, 30, activityDays} {
			if d > in.Days {
				out.Longer = d
				break
			}
		}
	}
	_, out.Weekly, err = m.choices(c, c.Person.ID)
	return out, err
}

// week sends the summary to everybody who wants it. What it holds is decided
// with their rights of this moment.
func (m *Module) week(ctx context.Context) {
	people, err := dsk.People(ctx, m.k)
	if err != nil {
		m.k.Log.Warn("the weekly message was not made", "err", err)
		return
	}
	year, week := m.now().ISOWeek()
	this := year*100 + week
	for _, p := range people {
		// Written down before it is sent: one that is lost is better than two.
		r, err := m.k.Records.Exec(ctx, `UPDATE col_person SET weekly=? WHERE person=? AND weekly<>0 AND weekly<>?`, this, p.ID, this)
		if err != nil {
			continue
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue
		}
		l, _, _, err := m.tale(ctx, p, ActivityIn{Days: 7})
		if err != nil {
			m.k.Log.Warn("the weekly message was not made", "err", err)
			continue
		}
		title, lines := "Your week in NOVA", []string{}
		for _, e := range l {
			if len(lines) == 12 {
				lines = append(lines, fmt.Sprintf("And %d more in the activity.", len(l)-12))
				break
			}
			lines = append(lines, e.Says+".")
		}
		if len(lines) == 0 {
			lines = append(lines, "Nothing happened this week.")
		}
		text := strings.Join(lines, "\n")
		m.tell(ctx, p.ID, dsk.Note{Cause: fmt.Sprintf("week:%d-%d", year, week), Same: true, Kind: dsk.KindNews, Severity: dsk.Info, Title: title, Body: text})
		if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
			if _, err := a.Personal(ctx, p.ID, title, text, "info"); err != nil {
				m.k.Log.Warn("the weekly message did not reach a channel", "err", err)
			}
		}
	}
}
