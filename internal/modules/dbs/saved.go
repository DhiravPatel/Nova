package dbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	savedMax     = 5000
	versionsKept = 20
	keepMinMax   = 60
	keptBytes    = 1 << 20 // of a result that is kept for some minutes
	keptResults  = 50
)

func (m *Module) savedActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.saved", Feature: "DBS-09", Permission: "databases.read", Risk: core.View}, m.savedList)
	core.Handle(k, core.Action{Name: "databases.saved.set", Feature: "DBS-09"}, m.savedSet)
	core.Handle(k, core.Action{Name: "databases.saved.remove", Feature: "DBS-09"}, m.savedRemove)
	core.Handle(k, core.Action{Name: "databases.saved.remove.back", Feature: "DBS-09"}, m.savedRemoveBack)
	core.Handle(k, core.Action{Name: "databases.saved.versions", Feature: "DBS-09", Risk: core.View}, m.savedVersions)
	core.Handle(k, core.Action{Name: "databases.saved.versions.back", Feature: "DBS-09"}, m.savedVersionBack)
	// Pressing a button that somebody else has written needs only the right to
	// read: what it may do beyond that is asked for in safe mode.
	core.Stream(k, core.Action{Name: "databases.saved.run", Feature: "DBS-09", Permission: "databases.read"}, m.savedRun)
}

type InputFrom struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Column string `json:"column"`
	Show   string `json:"show,omitempty"`
}

type InputDef struct {
	Name    string     `json:"name"`
	Title   string     `json:"title"`
	Kind    string     `json:"kind"` // text, number, date, choice, row
	Options []string   `json:"options"`
	Example string     `json:"example,omitempty"`
	From    *InputFrom `json:"from,omitempty"`
}

type ChartDef struct {
	Kind string   `json:"kind"` // line, bar
	X    string   `json:"x"`
	Y    []string `json:"y"`
}

// savedDetail is what a version holds.
type savedDetail struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Text        string     `json:"text,omitempty"`
	Inputs      []InputDef `json:"inputs"`
	RunsAs      string     `json:"runsAs"` // viewer, author
	Show        string     `json:"show"`   // table, number, chart
	Chart       *ChartDef  `json:"chart,omitempty"`
	KeepMin     int        `json:"keepMin"`
}

type Saved struct {
	ID         string `json:"id"`
	Connection string `json:"connection"`
	Project    string `json:"project"`
	Visible    string `json:"visible"` // me, project, everyone
	savedDetail
	By        string `json:"by"`
	Mine      bool   `json:"mine"`
	Version   int    `json:"version"`
	Broken    string `json:"broken,omitempty"` // what the database said about it
	ChangedAt string `json:"changedAt"`

	person string
	home   string // the project of its connection
}

const savedColumns = `id, connection, project, visible, person, version, detail, broken, at, COALESCE((SELECT c.project FROM dbs_connections c WHERE c.id=dbs_saved.connection), '')`

func (m *Module) savedQuery(ctx context.Context, where string, args ...any) ([]*Saved, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+savedColumns+` FROM dbs_saved `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Saved{}
	for rows.Next() {
		s, detail := &Saved{}, ""
		if err := rows.Scan(&s.ID, &s.Connection, &s.Project, &s.Visible, &s.person, &s.Version, &detail, &s.Broken, &s.ChangedAt, &s.home); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(detail), &s.savedDetail); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// savedSeen are the queries that the person may use: its own, those of
// projects that it sees, and those for everyone. The connection has to be
// visible too, except when it runs as the author.
func (m *Module) savedSeen(c *core.Ctx, where string, args ...any) ([]*Saved, error) {
	l, err := m.savedQuery(c, where, args...)
	if err != nil {
		return nil, err
	}
	cons, err := m.seen(c, c.Person)
	if err != nil {
		return nil, err
	}
	projects := map[string]bool{}
	if ps, ok := m.projects(); ok {
		for _, p := range ps.Seen(c.Person) {
			projects[p.ID] = true
		}
	}
	return slices.DeleteFunc(l, func(s *Saved) bool {
		s.Mine = s.person == c.Person.ID
		if p, err := m.k.IDs.Person(c, s.person); err == nil {
			s.By = p.Name
		}
		if !c.MayAt("databases.read", s.place()) {
			return true
		}
		if s.Mine {
			return false
		}
		if s.Visible == "me" || s.Visible == "project" && !projects[s.Project] {
			return true
		}
		return s.RunsAs != "author" && !slices.ContainsFunc(cons, func(x *Connection) bool { return x.ID == s.Connection })
	}), nil
}

func (m *Module) savedOne(c *core.Ctx, id string, own bool) (*Saved, error) {
	l, err := m.savedSeen(c, `WHERE id=? AND removed_at=''`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	if own && !l[0].Mine && !m.heir(c, l[0]) {
		return nil, fault.New(403, "DBS-NOT-YOURS", "Only its author can change this query.", "Save it under a new name.")
	}
	c.Target = l[0].object()
	return l[0], nil
}

// heir may change a query of the project whose author has left.
func (m *Module) heir(c *core.Ctx, s *Saved) bool {
	if s.Project == "" {
		return false
	}
	p, err := m.k.IDs.Person(c, s.person)
	if err == nil && p.State == "active" {
		return false
	}
	_, err = m.project(c.Person, s.Project)
	return err == nil
}

// place is where the rights on a query are decided: its project, or else the
// connection on which it runs.
func (s *Saved) place() core.Object {
	if s.Project != "" {
		return core.Object{Kind: "query", ID: s.ID, Name: s.Name, Project: s.Project}
	}
	return core.Object{Kind: core.ScopeDatabase, ID: s.Connection, Name: s.Name, Project: s.home}
}

func (s *Saved) object() core.Object {
	return core.Object{Kind: "query", ID: s.ID, Name: s.Name, Project: s.Project}
}

type SavedIn struct {
	Project string `json:"project,omitempty"`
}

type SavedOut struct {
	Queries []*Saved `json:"queries"`
}

func (m *Module) savedList(c *core.Ctx, in SavedIn) (SavedOut, error) {
	l, err := m.savedSeen(c, `WHERE removed_at='' AND (?1='' OR project=?1) ORDER BY at DESC, id`, in.Project)
	if err != nil {
		return SavedOut{Queries: []*Saved{}}, err
	}
	for _, s := range l {
		if !s.Mine && !c.MayAt("databases.query", s.place()) {
			s.Text = ""
		}
	}
	return SavedOut{l}, nil
}

type SavedSetIn struct {
	Query      string `json:"query,omitempty"`
	Connection string `json:"connection"`
	Project    string `json:"project,omitempty"`
	Visible    string `json:"visible"`
	savedDetail
}

func (in SavedSetIn) Object() core.Object {
	return core.Object{Kind: "query", ID: in.Query, Name: in.Name, Project: in.Project}
}

type SavedSetOut struct {
	Query *Saved `json:"query"`
}

var inputRule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

func (in *SavedSetIn) check(kind string) error {
	if err := checkName("name", in.Name); err != nil {
		return err
	}
	switch {
	case len(in.Description) > 2000:
		return fault.Invalid("description", "This text is too long.")
	case strings.TrimSpace(in.Text) == "" || len(in.Text) > 100_000:
		return fault.Invalid("text", "Write a query first.")
	case !slices.Contains([]string{"me", "project", "everyone"}, in.Visible):
		return fault.Invalid("visible", "Choose who sees this query.")
	case in.Visible == "project" && in.Project == "":
		return fault.Invalid("project", "Choose the project.")
	case in.RunsAs != "viewer" && in.RunsAs != "author":
		return fault.Invalid("runsAs", "Choose whose connection is used.")
	case !slices.Contains([]string{"table", "number", "chart"}, in.Show):
		return fault.Invalid("show", "Choose a table, a number or a chart.")
	case in.Show == "chart" && (in.Chart == nil || in.Chart.X == "" || len(in.Chart.Y) == 0 || len(in.Chart.Y) > 8 || in.Chart.Kind != "line" && in.Chart.Kind != "bar"):
		return fault.Invalid("chart", "Choose the columns for the chart.")
	case in.KeepMin < 0 || in.KeepMin > keepMinMax:
		return fault.Invalid("keepMin", "A result is kept for up to 60 minutes.")
	}
	if in.Show != "chart" {
		in.Chart = nil
	}
	l, err := split(&Connection{settled: settled{Kind: kind}}, in.Text)
	if err != nil {
		return err
	}
	if (in.RunsAs == "author" || in.KeepMin > 0) && slices.ContainsFunc(l, func(s judge.Statement) bool { return !s.Reads }) {
		return fault.Invalid("runsAs", "Only a query that reads can run with your rights or keep its result.")
	}
	names, err := judge.Inputs(kind, in.Text)
	if err != nil {
		return unread(err)
	}
	given := map[string]InputDef{}
	for _, d := range in.Inputs {
		given[d.Name] = d
	}
	in.Inputs = []InputDef{}
	for _, n := range names {
		d, ok := given[n]
		if !ok {
			d = InputDef{Name: n, Title: n, Kind: "text"}
		}
		if d.Options == nil {
			d.Options = []string{}
		}
		if !inputRule.MatchString(n) || !slices.Contains([]string{"text", "number", "date", "choice", "row"}, d.Kind) || len(d.Title) > 200 || len(d.Example) > 500 || len(d.Options) > 200 ||
			d.Kind == "choice" && len(d.Options) == 0 || d.Kind == "row" && (d.From == nil || d.From.Table == "" || d.From.Column == "") {
			return fault.Invalid("inputs", "The input “"+n+"” is not described completely.")
		}
		in.Inputs = append(in.Inputs, d)
	}
	return nil
}

func (m *Module) savedSet(c *core.Ctx, in SavedSetIn) (SavedSetOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return SavedSetOut{}, err
	}
	if x.File != "" {
		return SavedSetOut{}, fault.New(422, "DBS-SAVED-FILE", "Queries for a single file are not saved.", "Connect the database of a project instead.")
	}
	if in.Project != "" {
		if _, err := m.project(c.Person, in.Project); err != nil {
			return SavedSetOut{}, err
		}
	}
	if err := in.check(x.Kind); err != nil {
		return SavedSetOut{}, err
	}
	s := &Saved{ID: core.NewID(), person: c.Person.ID, By: c.Person.Name, Mine: true}
	if in.Query != "" {
		if s, err = m.savedOne(c, in.Query, true); err != nil {
			return SavedSetOut{}, err
		}
		if s.person != c.Person.ID {
			s.person, s.By, s.Mine = c.Person.ID, c.Person.Name, true // it changes hands
		}
	}
	c.Note("visible", in.Visible)
	c.Note("runsAs", in.RunsAs)
	s.Connection, s.Project, s.Visible, s.savedDetail, s.Broken = in.Connection, in.Project, in.Visible, in.savedDetail, ""
	if err := m.saveSaved(c, s); err != nil {
		return SavedSetOut{}, err
	}
	c.Target = s.object()
	return SavedSetOut{s}, nil
}

func (m *Module) saveSaved(c *core.Ctx, s *Saved) error {
	b, err := json.Marshal(s.savedDetail)
	if err != nil {
		return err
	}
	s.Version, s.ChangedAt = s.Version+1, core.Now()
	m.forgetResults(s.ID)
	return m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM dbs_saved WHERE removed_at=''`).Scan(&n); err != nil {
			return err
		}
		if s.Version == 1 && n >= savedMax {
			return fault.New(409, "DBS-SAVED-MANY", "There are already 5,000 saved queries.", "Remove some that nobody uses.")
		}
		if _, err := tx.Exec(`INSERT INTO dbs_saved (id, connection, project, visible, person, version, detail, broken, at) VALUES (?1,?2,?3,?4,?5,?6,?7,'',?8)
			ON CONFLICT(id) DO UPDATE SET connection=?2, project=?3, visible=?4, person=?5, version=?6, detail=?7, broken='', at=?8`, s.ID, s.Connection, s.Project, s.Visible, s.person, s.Version, string(b), s.ChangedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO dbs_saved_versions VALUES (?,?,?,?,?)`, s.ID, s.Version, string(b), c.Person.ID, s.ChangedAt); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM dbs_saved_versions WHERE query=? AND version<=?`, s.ID, s.Version-versionsKept)
		return err
	})
}

type SavedOneIn struct {
	Query   string `json:"query"`
	Version int    `json:"version,omitempty"`
}

func (in SavedOneIn) Object() core.Object { return core.Object{Kind: "query", ID: in.Query} }

func (m *Module) savedRemove(c *core.Ctx, in SavedOneIn) (struct{}, error) {
	s, err := m.savedOne(c, in.Query, true)
	if err != nil {
		return struct{}{}, err
	}
	m.forgetResults(s.ID)
	_, err = m.k.Records.Exec(c, `UPDATE dbs_saved SET removed_at=? WHERE id=?`, core.Now(), s.ID)
	return struct{}{}, err
}

func (m *Module) savedRemoveBack(c *core.Ctx, in SavedOneIn) (struct{}, error) {
	l, err := m.savedSeen(c, `WHERE id=? AND removed_at<>''`, in.Query)
	if err != nil {
		return struct{}{}, err
	}
	if len(l) == 0 || !l[0].Mine && !m.heir(c, l[0]) {
		return struct{}{}, fault.NotFound()
	}
	c.Target = l[0].object()
	_, err = m.k.Records.Exec(c, `UPDATE dbs_saved SET removed_at='' WHERE id=?`, in.Query)
	return struct{}{}, err
}

type SavedVersion struct {
	Version int    `json:"version"`
	At      string `json:"at"`
	By      string `json:"by"`
	Name    string `json:"name"`
	Text    string `json:"text"`
}

type SavedVersionsOut struct {
	Versions []SavedVersion `json:"versions"`
}

func (m *Module) savedVersions(c *core.Ctx, in SavedOneIn) (SavedVersionsOut, error) {
	out := SavedVersionsOut{Versions: []SavedVersion{}}
	s, err := m.savedOne(c, in.Query, false)
	if err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT version, at, person, detail FROM dbs_saved_versions WHERE query=? ORDER BY version DESC`, s.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v SavedVersion
		var detail string
		var d savedDetail
		if err := rows.Scan(&v.Version, &v.At, &v.By, &detail); err != nil {
			return out, err
		}
		if err := json.Unmarshal([]byte(detail), &d); err != nil {
			return out, err
		}
		v.Name, v.Text = d.Name, d.Text
		out.Versions = append(out.Versions, v)
	}
	for i, v := range out.Versions {
		out.Versions[i].By = ""
		if p, err := m.k.IDs.Person(c, v.By); err == nil {
			out.Versions[i].By = p.Name
		}
	}
	return out, rows.Err()
}

func (m *Module) savedVersionBack(c *core.Ctx, in SavedOneIn) (SavedSetOut, error) {
	s, err := m.savedOne(c, in.Query, true)
	if err != nil {
		return SavedSetOut{}, err
	}
	var detail string
	err = m.k.DB().QueryRowContext(c, `SELECT detail FROM dbs_saved_versions WHERE query=? AND version=?`, s.ID, in.Version).Scan(&detail)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedSetOut{}, fault.NotFound()
	}
	if err != nil {
		return SavedSetOut{}, err
	}
	var d savedDetail
	if err := json.Unmarshal([]byte(detail), &d); err != nil {
		return SavedSetOut{}, err
	}
	// Sharing one's own rights is released on purpose, never by going back.
	if s.RunsAs == "viewer" {
		d.RunsAs = "viewer"
	}
	s.savedDetail, s.Broken = d, ""
	return SavedSetOut{s}, m.saveSaved(c, s)
}

// ---- running ---------------------------------------------------------------

// results are kept for some minutes, if the author wants that.
type results struct {
	mu sync.Mutex
	m  map[string]keptResult
}

type keptResult struct {
	at    time.Time
	until time.Time
	msgs  []QueryMsg
}

func (m *Module) forgetResults(id string) {
	m.results.mu.Lock()
	defer m.results.mu.Unlock()
	for k := range m.results.m {
		if strings.HasPrefix(k, id+"\x00") {
			delete(m.results.m, k)
		}
	}
}

type SavedRunIn struct {
	Query  string             `json:"query"`
	Values map[string]db.Cell `json:"values,omitempty"`
	Window string             `json:"window"`
}

func (in SavedRunIn) Object() core.Object { return core.Object{Kind: "query", ID: in.Query} }

func (m *Module) savedRun(c *core.Ctx, in SavedRunIn, s *rpc.Stream) error {
	q, err := m.savedOne(c, in.Query, false)
	if err != nil {
		return err
	}
	send := func(x QueryMsg) error { return s.Send(x) }
	var x *Connection
	who := c.Person.ID
	if q.RunsAs == "author" {
		// The author has opened this window into the data on purpose. If the
		// author left or lost the right, it closes.
		p, err := m.k.IDs.Person(c, q.person)
		if err != nil || p.State != "active" || !m.k.Allowed(p, "databases.query") {
			return fault.New(403, "DBS-AUTHOR", "The author of this query has no access any more.", "Somebody from the project can take it over by saving it anew.")
		}
		l, err := m.seen(c, p)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l, func(o *Connection) bool { return o.ID == q.Connection })
		if i < 0 {
			return fault.NotFound()
		}
		if x, who = l[i], q.person; !m.k.MayAt(p, "databases.query", x.object()) {
			return fault.New(403, "DBS-AUTHOR", "The author of this query has no access any more.", "Somebody from the project can take it over by saving it anew.")
		}
	} else if x, err = m.find(c, q.Connection); err != nil {
		return err
	}
	c.Target = q.object()
	values, err := json.Marshal(in.Values)
	if err != nil {
		return err
	}
	key := q.ID + "\x00" + who + "\x00" + digest(string(values))
	if q.KeepMin > 0 {
		m.results.mu.Lock()
		k, ok := m.results.m[key]
		m.results.mu.Unlock()
		if ok && m.now().Before(k.until) {
			for _, x := range k.msgs {
				if err := send(x); err != nil {
					return err
				}
			}
			return nil
		}
	}
	var msgs []QueryMsg
	size, whole := 0, false
	r := &run{m: m, c: c, x: x, readOnly: q.RunsAs == "author" || !c.MayAt("databases.query", x.place()), in: QueryIn{Connection: x.ID, Window: in.Window, Text: q.Text, Values: in.Values}, send: func(x QueryMsg) error {
		if q.KeepMin > 0 {
			for _, row := range x.Rows {
				for _, v := range row {
					size += len(v.Text) + 16
				}
			}
			if whole = x.Done != nil; size <= keptBytes {
				msgs = append(msgs, x)
			}
		}
		return send(x)
	}}
	// The connection of the author is not shown to those who only press the
	// button, so the window is found by the query and not by them.
	err = r.do()
	if err == nil && whole && size <= keptBytes {
		m.results.mu.Lock()
		now := m.now()
		for k, v := range m.results.m {
			if now.After(v.until) || len(m.results.m) >= keptResults {
				delete(m.results.m, k)
			}
		}
		m.results.m[key] = keptResult{now, now.Add(time.Duration(q.KeepMin) * time.Minute), msgs}
		m.results.mu.Unlock()
	}
	return err
}

// testSaved tries the queries of a connection in the background after its
// structure has changed, so that the author hears about a missing column
// before its users do. The database only plans them; nothing is run.
func (m *Module) testSaved(ctx context.Context, id string) error {
	l, err := m.savedQuery(ctx, `WHERE connection=? AND removed_at=''`, id)
	if err != nil || len(l) == 0 {
		return err
	}
	cons, err := m.query(ctx, `WHERE id=? AND removed_at=''`, id)
	if err != nil || len(cons) == 0 {
		return err
	}
	x := cons[0]
	c := m.k.System(ctx, "databases.saved.test", "DBS-09")
	c.Target = x.object()
	return m.look(c, x, func(ctx context.Context, s *db.Session, _ dialect.Dialect) error {
		for _, q := range l {
			list, err := judge.Split(x.Kind, q.Text)
			if err != nil {
				continue
			}
			broken := ""
			for _, one := range list {
				if !one.Reads {
					continue
				}
				empty := map[string]db.Cell{}
				for _, d := range q.Inputs {
					empty[d.Name] = db.Null()
				}
				text, args, err := judge.Bind(x.Kind, one.Text, empty)
				if err != nil {
					continue
				}
				_, err = s.All(ctx, db.Query{SQL: "EXPLAIN " + text, Args: args, Rows: 100, TimeoutMs: 5000})
				if db.Is(err, db.FailColumn, db.FailTable) {
					broken = db.Failed(err).Message
				} else if db.Is(err, db.FailConnection) {
					return err
				}
			}
			if broken == q.Broken {
				continue
			}
			if _, err := m.k.Records.Exec(ctx, `UPDATE dbs_saved SET broken=? WHERE id=?`, short(broken, 500), q.ID); err != nil {
				return err
			}
			if broken != "" {
				m.tellBroken(ctx, q)
			}
		}
		return nil
	})
}

func (m *Module) tellBroken(ctx context.Context, q *Saved) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	f := fault.Spec("DBS-09-E1")
	if err := d.Tell(ctx, q.person, dsk.Note{Cause: "dbs.broken " + q.ID, Need: "databases.query", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "DBS",
		Title: "“" + q.Name + "” no longer works", Body: f.Message, Object: q.object()}); err != nil {
		m.k.Log.Warn("the author of a query was not told", "err", err)
	}
}
