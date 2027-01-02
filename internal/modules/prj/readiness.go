package prj

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/redact"
)

// The readiness list (PRJ-13): small checks that other modules answer, which
// of them count for this project, and what people decided about them.

const (
	setLevel = "prj.readiness-level"
	byLabel  = "label"

	isOK      = "ok"
	isOpen    = "open"
	isUnknown = "unknown"

	testAge   = 40 * 24 * time.Hour
	backupAge = 8 * 24 * time.Hour
)

var levels = []string{"personal", "public", "important"}

// points in their order, with the lowest level from which each one counts.
var points = []struct{ id, from string }{
	{"backup", "personal"}, {"secrets", "personal"}, {"updates", "personal"}, {"logs", "personal"},
	{"backup-test", "public"}, {"address", "public"}, {"certificate", "public"}, {"health", "public"}, {"alerts", "public"}, {"factors", "public"}, {"weaknesses", "public"},
	{"limits", "important"}, {"server", "important"},
}

// ReadyPoint is one line of the list.
type ReadyPoint struct {
	ID    string    `json:"id"`
	State string    `json:"state"` // ok, open, unknown
	Data  core.Data `json:"data,omitempty"`
	// Reason why it could not be checked (PRJ-13-E1).
	Reason  *fault.Fault `json:"reason,omitempty"`
	Decided *Decided     `json:"decided,omitempty"`
}

// Decided is what somebody said about a point: it is met in another way, or it
// is not needed here. All members see it.
type Decided struct {
	As   string `json:"as"` // elsewhere, not-needed
	Note string `json:"note"`
	By   string `json:"by"`
	At   string `json:"at"`
}

func (p ReadyPoint) done() bool { return p.State == isOK || p.Decided != nil }

type ReadinessOut struct {
	Level string `json:"level"`
	// Own: the level was chosen for this project, and not by the server.
	Own    bool         `json:"own"`
	Ready  bool         `json:"ready"`
	Points []ReadyPoint `json:"points"`
	// Brief: this person only learns whether the project is ready.
	Brief bool `json:"brief,omitempty"`
}

type LevelIn struct {
	Project string `json:"project"`
	Level   string `json:"level"` // empty: as the server says
}

func (in LevelIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type DecideIn struct {
	Project string `json:"project"`
	Point   string `json:"point"`
	As      string `json:"as,omitempty"` // empty takes the decision back
	Note    string `json:"note,omitempty"`
}

func (in DecideIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

func (m *Module) registerReadiness() error {
	k := m.k
	if err := k.Setting(core.SettingDef{Key: setLevel, Kind: core.Choice, Default: byLabel, Options: append([]string{byLabel}, levels...)}); err != nil {
		return err
	}
	core.Handle(k, core.Action{Name: "projects.readiness", Feature: "PRJ-13", Timeout: time.Minute}, m.readiness)
	edit := func(name string) core.Action {
		return core.Action{Name: name, Feature: "PRJ-13", Permission: "projects.edit", Risk: core.Change}
	}
	core.Handle(k, edit("projects.readiness.level"), func(c *core.Ctx, in LevelIn) (ReadinessOut, error) {
		p, err := m.find(c, in.Project)
		if err != nil {
			return ReadinessOut{}, err
		}
		if in.Level != "" && !slices.Contains(levels, in.Level) {
			return ReadinessOut{}, fault.Invalid("level", "Choose personal, public or important.")
		}
		before, _ := m.level(c, p.ID)
		c.Note("before", before)
		c.Note("after", in.Level)
		if _, err := k.Records.Exec(c, `INSERT INTO prj_ready (project,point,said,note,by_name,at) VALUES (?,'',?,'',?,?) ON CONFLICT DO UPDATE SET said=excluded.said, by_name=excluded.by_name, at=excluded.at`, p.ID, in.Level, c.Person.Name, core.Now()); err != nil {
			return ReadinessOut{}, err
		}
		return m.readiness(c, ProjectIn{p.ID})
	})
	core.Handle(k, edit("projects.readiness.decide"), func(c *core.Ctx, in DecideIn) (ReadinessOut, error) {
		p, err := m.find(c, in.Project)
		if err != nil {
			return ReadinessOut{}, err
		}
		if !known(in.Point) {
			return ReadinessOut{}, fault.Invalid("point", "There is no such point.")
		}
		note := strings.TrimSpace(in.Note)
		c.Note("point", in.Point)
		c.Note("as", in.As)
		switch in.As {
		case "":
			_, err = k.Records.Exec(c, `UPDATE prj_ready SET said='', note='' WHERE project=? AND point=?`, p.ID, in.Point)
		case "elsewhere", "not-needed":
			if n := len([]rune(note)); n < 3 || n > 300 || strings.ContainsFunc(note, unicode.IsControl) {
				return ReadinessOut{}, fault.Invalid("note", "Say why in a few words, so that the others understand it.")
			}
			_, err = k.Records.Exec(c, `INSERT INTO prj_ready (project,point,said,note,by_name,at) VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET said=excluded.said, note=excluded.note, by_name=excluded.by_name, at=excluded.at`, p.ID, in.Point, in.As, note, c.Person.Name, core.Now())
		default:
			err = fault.Invalid("as", "Choose one of the two.")
		}
		if err != nil {
			return ReadinessOut{}, err
		}
		return m.readiness(c, ProjectIn{p.ID})
	})
	// Offered to the Deployment Center: what is still open before a release.
	k.Provide("prj.readiness", func(ctx context.Context, project string) (level string, open []string, err error) {
		p := m.get(project)
		if p == nil {
			return "", nil, fault.NotFound()
		}
		r, err := m.assess(ctx, p)
		return r.Level, openOf(r.Points), err
	})
	// Once a day, and a moment after something changed that it depends on.
	k.Every(24*time.Hour, func(ctx context.Context) {
		for _, p := range m.list(func(*Project) bool { return true }) {
			m.review(ctx, p.ID)
		}
	})
	again := func(ctx context.Context, e core.Event) {
		id := e.Object.Project
		if id == "" && e.Object.Kind == "project" {
			id = e.Object.ID
		}
		m.soon(id)
	}
	for _, e := range []string{"project.started", "project.variables-changed", "project.member-changed", "backup.*", "domain.*", "certificate.*", "secret.*"} {
		k.On(e, again)
	}
	return nil
}

func known(point string) bool {
	return slices.ContainsFunc(points, func(p struct{ id, from string }) bool { return p.id == point })
}

// soon looks again at a project, once for many changes together.
func (m *Module) soon(id string) {
	if id == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.due[id] {
		return
	}
	m.due[id] = true
	m.k.Go(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(readySoon):
		}
		m.mu.Lock()
		delete(m.due, id)
		m.mu.Unlock()
		m.review(ctx, id)
	})
}

var readySoon = 20 * time.Second

func (m *Module) readiness(c *core.Ctx, in ProjectIn) (ReadinessOut, error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return ReadinessOut{}, err
	}
	out, err := m.assess(c, p)
	if err != nil {
		return out, err
	}
	if !c.MayIn("collab.comment", p.ID) {
		// A guest does not learn where the project is weak.
		out.Points, out.Brief = []ReadyPoint{}, true
	}
	if !c.MayAll("security.read") {
		for i := range out.Points {
			if out.Points[i].ID == "server" {
				out.Points[i].Data = nil
			}
		}
	}
	return out, nil
}

// level is what was chosen for the project, or what the server says.
func (m *Module) level(ctx context.Context, project string) (level string, own bool) {
	var s string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT said FROM prj_ready WHERE project=? AND point=''`, project).Scan(&s)
	if s != "" {
		return s, true
	}
	if s = m.k.Settings.String(setLevel); s != byLabel && slices.Contains(levels, s) {
		return s, false
	}
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		d := look()
		if label, _ := d["label"].(string); label != "" && d["production"] != true {
			return "personal", false // a server for trying things
		}
	}
	return "public", false
}

func openOf(l []ReadyPoint) []string {
	out := []string{}
	for _, p := range l {
		if !p.done() {
			out = append(out, p.ID)
		}
	}
	return out
}

// assess makes all checks that count for the level of the project.
func (m *Module) assess(ctx context.Context, p *Project) (out ReadinessOut, err error) {
	out.Points = []ReadyPoint{}
	out.Level, out.Own = m.level(ctx, p.ID)
	decided := map[string]*Decided{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT point, said, note, by_name, at FROM prj_ready WHERE project=? AND point<>'' AND said<>''`, p.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var d Decided
		if err := rows.Scan(&id, &d.As, &d.Note, &d.By, &d.At); err != nil {
			return out, err
		}
		decided[id] = &d
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	_ = rows.Close()
	rank := slices.Index(levels, out.Level)
	backup := m.backup(ctx, p.ID)
	for _, x := range points {
		if slices.Index(levels, x.from) > rank {
			continue
		}
		q := ReadyPoint{ID: x.id, State: isOpen}
		switch x.id {
		case "backup", "backup-test":
			q = backup[x.id]
		default:
			state, data, err := m.check(ctx, p, x.id)
			if state == "" {
				continue // nothing of this kind exists here
			}
			q.State, q.Data = state, data
			if err != nil {
				q.State, q.Reason = isUnknown, unchecked(x.id, err)
			}
		}
		if q.ID == "" {
			continue
		}
		if q.State != isOK {
			q.Decided = decided[x.id]
		}
		out.Points = append(out.Points, q)
	}
	out.Ready = len(openOf(out.Points)) == 0
	return out, nil
}

var spoken = map[string]string{"backup": "The backup", "backup-test": "The test of the backup", "secrets": "The variables", "updates": "The language version", "certificate": "The certificate", "alerts": "The alerts", "factors": "The sign-in of the members", "weaknesses": "The packages", "server": "The server"}

func unchecked(point string, err error) *fault.Fault {
	f := fault.Spec("PRJ-13-E1")
	why := strings.TrimSuffix(fault.From(err).Message, ".")
	f.Message = spoken[point] + " could not be checked: " + why + "."
	return f
}

func (m *Module) backup(ctx context.Context, project string) map[string]ReadyPoint {
	out := map[string]ReadyPoint{}
	b, ok := core.Use[*plans.Module](m.k, "backups")
	if !ok {
		return out
	}
	last, test, covered, err := b.Last(ctx, project)
	copied, tested := ReadyPoint{ID: "backup", State: isOpen, Data: core.Data{"last": last, "covered": covered}}, ReadyPoint{ID: "backup-test", State: isOpen, Data: core.Data{"last": test}}
	if err != nil {
		for _, p := range []ReadyPoint{copied, tested} {
			p.State, p.Reason, p.Data = isUnknown, unchecked(p.ID, err), nil
			out[p.ID] = p
		}
		return out
	}
	if covered && last != "" && time.Since(core.ParseTime(last)) < backupAge {
		copied.State = isOK
	}
	if test != "" && time.Since(core.ParseTime(test)) < testAge {
		tested.State = isOK
	}
	out["backup"], out["backup-test"] = copied, tested
	return out
}

func when(ok bool) string {
	if ok {
		return isOK
	}
	return isOpen
}

// check answers one point. An empty state means that it does not concern this
// project or that the module is not there.
func (m *Module) check(ctx context.Context, p *Project, point string) (string, core.Data, error) {
	switch point {
	case "secrets":
		open := map[string]bool{}
		for _, e := range environments {
			v, _, err := m.plain(ctx, p.ID, e)
			if err != nil {
				return isUnknown, nil, err
			}
			for n, x := range v {
				if x != "" && redact.SecretName(n) {
					open[n] = true
				}
			}
		}
		return when(len(open) == 0), core.Data{"names": append([]string{}, slices.Sorted(maps.Keys(open))...)}, nil
	case "updates":
		r, ok := core.Use[run.Supports](m.k, "run.support")
		if !ok {
			return "", nil, nil
		}
		l, err := r.EndingOf(ctx, p.ID)
		old := []string{}
		for _, x := range l {
			if x.Stage == "over" || x.Stage == "month" {
				old = append(old, x.Name+" "+x.Version)
			}
		}
		return when(len(old) == 0), core.Data{"names": old}, err
	case "logs":
		// The worker limits every log of a part by its size.
		return isOK, nil, nil
	case "address":
		l := m.addresses(p.ID, "")
		return when(len(l) > 0), core.Data{"names": append([]string{}, l...)}, nil
	case "certificate":
		d, ok := core.Use[interface{ Unproven(project string) []string }](m.k, "dom")
		if !ok || len(m.addresses(p.ID, "")) == 0 {
			return "", nil, nil
		}
		l := d.Unproven(p.ID)
		return when(len(l) == 0), core.Data{"names": append([]string{}, l...)}, nil
	case "health":
		none, n := []string{}, 0
		for _, x := range p.Parts {
			if x.Port {
				if n++; x.Health == "" && x.Kind != "static" {
					none = append(none, x.Name)
				}
			}
		}
		if n == 0 {
			return "", nil, nil
		}
		return when(len(none) == 0), core.Data{"names": none}, nil
	case "limits":
		none := []string{}
		for _, x := range p.Parts {
			if x.MemoryMB == 0 && x.Kind != "static" {
				none = append(none, x.Name)
			}
		}
		if len(p.Parts) == 0 {
			return "", nil, nil
		}
		return when(len(none) == 0), core.Data{"names": none}, nil
	case "alerts", "factors":
		return m.people(ctx, p, point)
	case "weaknesses":
		w, ok := core.Use[run.Weaknesses](m.k, "run.weaknesses")
		if !ok {
			return "", nil, nil
		}
		s, checked, err := w.Weaknesses(ctx, p.ID)
		return when(checked && s.Urgent == 0 && !s.Old), core.Data{"checked": checked, "urgent": s.Urgent, "old": s.Old}, err
	case "server":
		f, ok := core.Use[func(context.Context) (int, bool)](m.k, "sec.critical")
		if !ok {
			return "", nil, nil
		}
		n, sure := f(ctx)
		if !sure {
			return isUnknown, nil, fault.New(503, "SEC-NOT-YET", "the security check has not run yet", "")
		}
		return when(n == 0), core.Data{"count": n}, nil
	}
	return "", nil, nil
}

// people answers whether an alert reaches somebody who can act, and whether
// everybody who can change the project signs in with a second factor.
func (m *Module) people(ctx context.Context, p *Project, point string) (string, core.Data, error) {
	a, err := m.prm()
	if err != nil {
		return "", nil, nil //nolint:nilerr // without this module there is nobody to ask for
	}
	i, _ := core.Use[*iam.Module](m.k, "iam")
	r, rings := core.Use[*alr.Module](m.k, "alerts")
	if i == nil || point == "alerts" && !rings {
		return "", nil, nil
	}
	l, err := a.Members(m.k.System(ctx, "projects.readiness", "PRJ-13"), p.ID)
	if err != nil {
		return isUnknown, nil, err
	}
	reached, weak := 0, 0
	for _, x := range l {
		if !slices.Contains([]string{"Owner", "Administrator", "Developer", "Operator"}, x.Role) {
			continue
		}
		if point == "alerts" {
			n, err := r.ChannelsOf(ctx, x.Person)
			if err != nil {
				return isUnknown, nil, err
			}
			if n > 0 {
				reached++
			}
			continue
		}
		ok, err := i.Strong(ctx, m.k.DB(), x.Person)
		if err != nil {
			return isUnknown, nil, err
		}
		if !ok {
			weak++
		}
	}
	if point == "alerts" {
		return when(reached > 0), core.Data{"count": reached}, nil
	}
	return when(weak == 0), core.Data{"count": weak}, nil
}

// review compares with the time before, tells when something was lost, and
// announces a change.
func (m *Module) review(ctx context.Context, id string) {
	p := m.get(id)
	if p == nil || p.State == creating || p.State == archived {
		return
	}
	r, err := m.assess(ctx, p)
	if err != nil {
		if ctx.Err() == nil {
			m.k.Log.Warn("the readiness of a project was not checked", "project", id, "err", err)
		}
		return
	}
	var raw string
	before := map[string]string{}
	err = m.k.DB().QueryRowContext(ctx, `SELECT points FROM prj_ready_before WHERE project=?`, id).Scan(&raw)
	first := none(err)
	if err == nil {
		_ = json.Unmarshal([]byte(raw), &before)
	}
	now, lost := map[string]string{}, []ReadyPoint{}
	desk, _ := core.Use[*dsk.Desk](m.k, "desk")
	for _, x := range r.Points {
		now[x.ID] = x.State
		if x.Decided != nil {
			now[x.ID] = isOK
		}
		switch {
		case before[x.ID] == isOK && now[x.ID] == isOpen:
			lost = append(lost, x)
		case now[x.ID] == isUnknown && before[x.ID] != "":
			now[x.ID] = before[x.ID] // not knowing is no change
		case now[x.ID] == isOK && before[x.ID] == isOpen && desk != nil:
			_ = desk.Settle(ctx, "ready:"+id+":"+x.ID, "")
		}
	}
	if maps.Equal(before, now) {
		return
	}
	b, _ := json.Marshal(now)
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO prj_ready_before SELECT ?1, ?2 WHERE EXISTS (SELECT 1 FROM prj_projects WHERE id=?1) ON CONFLICT DO UPDATE SET points=excluded.points`, id, string(b))
		return err
	})
	if err != nil {
		m.k.Log.Warn("the readiness of a project was not stored", "err", err)
		return
	}
	m.k.Emit("project.readiness-changed", p.object(), core.Data{"level": r.Level, "open": openOf(r.Points), "ready": r.Ready})
	if first || desk == nil {
		return
	}
	for _, x := range lost {
		n := dsk.Note{Cause: "ready:" + id + ":" + x.ID, Need: "projects.read", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "PRJ", Object: p.object(), Project: dsk.Project{ID: p.ID, Name: p.Name},
			Title: "“" + p.Name + "” is no longer ready: " + said[x.ID], Body: "The readiness list of the project shows what to do."}
		if err := desk.Tell(ctx, p.Person, n); err != nil {
			m.k.Log.Warn("a message about readiness was not told", "err", err)
		}
	}
}

var said = map[string]string{"backup": "the last backup is too old", "backup-test": "no backup was tested for 40 days", "secrets": "a secret stands among the plain variables", "updates": "a language version is no longer supported",
	"address": "it has no address", "certificate": "an address has no valid certificate", "health": "a part has no health check", "alerts": "alerts reach nobody", "factors": "a member signs in without a second factor",
	"weaknesses": "a package has a known weakness", "limits": "a part has no limit", "server": "the server has a critical finding"}
