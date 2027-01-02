package logs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// States of an error group (LOG-05).
const (
	stateOpen   = "open"
	stateSeen   = "seen"
	stateSolved = "solved"
)

const (
	mostGroups    = 5000 // of one project
	keptSamples   = 5
	firstLook     = 24 * time.Hour
	perRun        = 64 << 20 // bytes of one source in one run
	collectFor    = 50       // seconds
	manyInMinute  = 1000
	newAtOnce     = 5 // more new groups than this become one message
	solvedPause   = time.Minute
	hoursKept     = 31 * 24 * time.Hour
	releaseWithin = 24 * time.Hour
)

// ErrorGroup are entries that differ only in details.
type ErrorGroup struct {
	ID          string       `json:"id"`
	Project     string       `json:"project,omitempty"`
	ProjectName string       `json:"projectName,omitempty"`
	Title       string       `json:"title"`
	Level       string       `json:"level"`
	Spot        *fields.Spot `json:"spot,omitempty"`
	Source      string       `json:"source"` // where it appeared last
	SourceName  string       `json:"sourceName"`
	State       string       `json:"state"`
	FirstAt     string       `json:"firstAt"`
	LastAt      string       `json:"lastAt"`
	Count       int64        `json:"count"`
	Release     *Release     `json:"release,omitempty"` // went live shortly before it began
	Returned    bool         `json:"returned,omitempty"`
	Split       bool         `json:"split,omitempty"`
	By          string       `json:"by,omitempty"` // who has set the state
	ByAt        string       `json:"byAt,omitempty"`
	Hours       []int64      `json:"hours"` // the last 24 hours, the newest at the end

	key, solvedAt string
}

const groupColumns = `id,project,key,title,level,spot,source,source_name,state,first_at,last_at,count,release,solved_at,returned,split,changed_by,changed_at`

func scanGroup(scan func(...any) error) (*ErrorGroup, error) {
	g := &ErrorGroup{}
	var spot, rel string
	if err := scan(&g.ID, &g.Project, &g.key, &g.Title, &g.Level, &spot, &g.Source, &g.SourceName, &g.State, &g.FirstAt, &g.LastAt, &g.Count, &rel, &g.solvedAt, &g.Returned, &g.Split, &g.By, &g.ByAt); err != nil {
		return nil, err
	}
	if spot != "" {
		_ = json.Unmarshal([]byte(spot), &g.Spot)
	}
	if rel != "" {
		_ = json.Unmarshal([]byte(rel), &g.Release)
	}
	return g, nil
}

func (m *Module) groupsWhere(ctx context.Context, tail string, args ...any) ([]*ErrorGroup, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+groupColumns+` FROM log_group `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ErrorGroup{}
	for rows.Next() {
		g, err := scanGroup(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func groupID(project, key string) string {
	h := sha256.Sum256([]byte(project + "\x00" + key))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:15]))
}

// ---- collecting --------------------------------------------------------------

// system are the sources that the helper reads for the whole server.
func (m *Module) system(c *core.Ctx) []*from {
	out := []*from{}
	if x, err := m.known(c, keyJournal); err == nil {
		out = append(out, x)
	}
	l, err := core.Call[[]logapi.Source](c, c.Helper(), logapi.OpSources, struct{}{})
	if err != nil {
		return nil
	}
	for _, s := range l {
		if s.Kind != logapi.File {
			continue
		}
		if x, err := m.known(c, logapi.File+":"+s.Name); err == nil {
			out = append(out, x)
		}
	}
	return out
}

// gathered is what one source had since the last run.
type gathered struct {
	x      *from
	groups []scan.Group
	mark   string
	read   int64
	looked int64
	failed bool
	first  bool
}

// collect reads what was written since the last run, counts errors in groups,
// and notes how much each source writes.
func (m *Module) collect(ctx context.Context) {
	if !m.collecting.TryLock() {
		return
	}
	defer m.collecting.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := m.k.System(ctx, "logs.collect", "LOG-05")
	src, err := m.all(c, "*")
	if err != nil {
		m.k.Log.Error("sources of logs could not be listed", "err", err)
		return
	}
	// What does not run writes nothing, and its account may be away.
	src = slices.DeleteFunc(src, func(x *from) bool { return (x.Kind == "program" || x.Kind == "release") && !x.Running })
	src = append(m.system(c), src...)
	if len(src) == 0 {
		return
	}
	marks, err := m.marks(c)
	if err != nil {
		m.k.Log.Error("marks of logs could not be read", "err", err)
		return
	}
	fine, err := m.splits(c)
	if err != nil {
		return
	}
	got := make([]gathered, len(src))
	for i, x := range src {
		got[i].x, got[i].first = x, marks[x.Key] == ""
	}
	now := time.Now()
	q := scan.Query{Levels: []string{logline.Error}, Group: true, Fine: fine, Bytes: perRun, From: now.Add(-firstLook).UnixNano()}
	done := make(chan struct{})
	parts := make(chan func(), 16)
	go func() { // one after the other, whoever sends
		defer close(done)
		for f := range parts {
			f()
		}
	}()
	m.each(c, src, q, func(i int) string { return marks[src[i].Key] }, func(i int, p scan.Part) {
		parts <- func() {
			g := &got[i]
			g.groups = append(g.groups, p.Groups...)
			g.read += p.Read
			g.looked += p.Looked
			if p.Done {
				g.mark, g.failed = p.Mark, p.Fault != nil
			}
		}
	}, collectFor)
	close(parts)
	<-done
	m.keep(c, got, now)
	m.seen.Store(now.UnixMilli())
}

func (m *Module) marks(ctx context.Context) (map[string]string, error) {
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT key,mark FROM log_mark`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (m *Module) splits(ctx context.Context) (out []string, err error) {
	l, err := m.groupsWhere(ctx, `WHERE split=1 ORDER BY last_at DESC LIMIT 1000`)
	for _, g := range l {
		if !slices.Contains(out, g.key) {
			out = append(out, g.key)
		}
	}
	return out, err
}

// news is a group that people may want to hear of.
type news struct {
	g    *ErrorGroup
	why  string // new, returned, many
	many int64
}

func (m *Module) keep(c *core.Ctx, got []gathered, now time.Time) {
	hour := now.UTC().Truncate(time.Hour)
	var tell []news
	for _, s := range got {
		if s.mark == "" && s.failed {
			continue
		}
		m.flow(c, s, hour)
		for _, g := range s.groups {
			if g.Count == 0 {
				continue
			}
			x, why, err := m.count(c, s.x, g)
			if err != nil {
				m.k.Log.Error("an error group was not stored", "err", err)
				continue
			}
			if x != nil && !s.first && why != "" {
				tell = append(tell, news{x, why, g.Count})
			}
		}
		if s.mark != "" {
			if _, err := m.k.Volatile.Exec(c, `INSERT INTO log_mark VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET mark=excluded.mark, at=excluded.at`, s.x.Key, s.mark, core.FormatTime(now)); err != nil {
				m.k.Log.Error("the place in a log was not stored", "err", err)
			}
		}
	}
	m.report(c, tell)
}

// count adds equal entries to their group. why is set if it is new, if it was
// solved, or if it is a flood.
func (m *Module) count(c *core.Ctx, x *from, g scan.Group) (out *ErrorGroup, why string, err error) {
	project, source, name := x.Project, x.Key, x.Name
	if x.Kind == keyJournal && g.Unit != "" {
		name = g.Unit
		if strings.HasSuffix(g.Unit, ".service") {
			source = logapi.Service + ":" + g.Unit
		}
	}
	hide := m.hide.Load()
	g.Title = hide.Text(logline.Clean(g.Title))
	first, last := time.Unix(0, g.First), time.Unix(0, g.Last)
	if g.First == 0 || last.After(time.Now().Add(5*time.Minute)) {
		first, last = time.Now(), time.Now()
	}
	id := groupID(project, g.Key)
	spot := ""
	if g.Spot != nil {
		b, _ := json.Marshal(g.Spot)
		spot = string(b)
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		out, err = scanGroup(tx.QueryRow(`SELECT `+groupColumns+` FROM log_group WHERE id=?`, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			out = &ErrorGroup{ID: id, Project: project, Title: cut(g.Title, 500), Level: cmp.Or(g.Level, logline.Error), Spot: g.Spot, Source: source, SourceName: name, State: stateOpen, FirstAt: core.FormatTime(first), LastAt: core.FormatTime(last), Count: g.Count, key: g.Key}
			why = "new"
			rel := ""
			if r, ok := m.releaseBefore(c, project, first); ok {
				out.Release = &r
				b, _ := json.Marshal(r)
				rel = string(b)
			}
			if _, err := tx.Exec(`INSERT INTO log_group VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,'',0,0,'','')`, id, project, g.Key, out.Title, out.Level, spot, source, name, out.State, out.FirstAt, out.LastAt, out.Count, rel); err != nil {
				return err
			}
			// What was solved long ago goes first when there are too many.
			_, err := tx.Exec(`DELETE FROM log_group WHERE id IN (SELECT id FROM log_group WHERE project=?1 AND id<>?2 ORDER BY state='solved', last_at LIMIT max(0, (SELECT count(*) FROM log_group WHERE project=?1)-?3))`, project, id, mostGroups)
			return err
		}
		if err != nil {
			return err
		}
		out.Count += g.Count
		out.LastAt = max(out.LastAt, core.FormatTime(last))
		out.FirstAt = min(out.FirstAt, core.FormatTime(first))
		if out.State == stateSolved && last.Sub(core.ParseTime(out.solvedAt)) > solvedPause {
			out.State, out.Returned, why = stateOpen, true, "returned"
		} else if g.Count >= manyInMinute {
			why = "many"
		}
		_, err := tx.Exec(`UPDATE log_group SET count=?, first_at=?, last_at=?, state=?, returned=?, source=?, source_name=? WHERE id=?`, out.Count, out.FirstAt, out.LastAt, out.State, out.Returned, source, name, id)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	out.Source, out.SourceName = source, name
	return out, why, m.k.Volatile.Tx(c, func(tx *sql.Tx) error {
		// All of one run are counted in the hour of the last one; a run is a
		// minute long.
		if _, err := tx.Exec(`INSERT INTO log_hour VALUES (?,?,?) ON CONFLICT DO UPDATE SET count=count+excluded.count`, id, core.FormatTime(last.UTC().Truncate(time.Hour)), g.Count); err != nil {
			return err
		}
		for _, s := range g.Samples {
			text := hide.Text(logline.Clean(s.Text))
			if _, err := tx.Exec(`INSERT INTO log_sample SELECT ?1, coalesce(max(n),0)+1, ?2, ?3, ?4, ?5 FROM log_sample WHERE grp=?1`, id, core.FormatTime(time.Unix(0, cmp.Or(s.At, g.Last))), source, s.Pos, cut(text, 4000)); err != nil {
				return err
			}
		}
		// The first one and the newest stay.
		_, err := tx.Exec(`DELETE FROM log_sample WHERE grp=?1 AND n>(SELECT min(n) FROM log_sample WHERE grp=?1) AND n<=(SELECT max(n) FROM log_sample WHERE grp=?1)-?2`, id, keptSamples-1)
		return err
	})
}

func (m *Module) releaseBefore(ctx context.Context, project string, at time.Time) (Release, bool) {
	if project == "" {
		return Release{}, false
	}
	o, ok := core.Use[interface {
		WentLive(ctx context.Context, project string, before time.Time) (Release, bool)
	}](m.k, "logs.releases")
	if !ok {
		return Release{}, false
	}
	return o.WentLive(ctx, project, at)
}

// ---- telling people ----------------------------------------------------------

type Tell struct {
	New      bool `json:"new"`
	Returned bool `json:"returned"`
	Many     bool `json:"many"`
}

func (m *Module) tells(ctx context.Context, person string) (t Tell, err error) {
	t = Tell{New: true, Returned: true}
	err = m.k.DB().QueryRowContext(ctx, `SELECT new,returned,many FROM log_tell WHERE person=?`, person).Scan(&t.New, &t.Returned, &t.Many)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return t, err
}

func (m *Module) tell(c *core.Ctx, _ struct{}) (Tell, error) { return m.tells(c, c.Person.ID) }

func (m *Module) tellSet(c *core.Ctx, in Tell) (Tell, error) {
	return in, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO log_tell VALUES (?,?,?,?) ON CONFLICT (person) DO UPDATE SET new=excluded.new, returned=excluded.returned, many=excluded.many`, c.Person.ID, in.New, in.Returned, in.Many)
		return err
	})
}

func (g *ErrorGroup) object() core.Object {
	return core.Object{Kind: "error-group", ID: g.ID, Name: g.Title, Project: g.Project}
}

func (m *Module) report(c *core.Ctx, l []news) {
	for _, n := range l {
		if n.why == "many" {
			continue
		}
		d := core.Data{"group": n.g.ID, "title": cut(n.g.Title, 200), "source": n.g.SourceName, "project": n.g.Project, "returned": n.why == "returned"}
		if n.g.Release != nil {
			d["release"] = n.g.Release
		}
		m.k.Emit("error.new", n.g.object(), d)
	}
	desk, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok || len(l) == 0 {
		return
	}
	people, err := dsk.People(c, m.k)
	if err != nil {
		return
	}
	for _, p := range people {
		t, err := m.tells(c, p.ID)
		if err != nil {
			continue
		}
		var mine []news
		for _, n := range l {
			if n.why == "new" && !t.New || n.why == "returned" && !t.Returned || n.why == "many" && !t.Many {
				continue
			}
			// Errors of the system itself concern those who look after it.
			if n.g.Project == "" && !m.k.Everywhere(p, "logs.manage") || !m.k.MayAt(p, "logs.read", n.g.object()) {
				continue
			}
			mine = append(mine, n)
		}
		fresh := slices.DeleteFunc(slices.Clone(mine), func(n news) bool { return n.why != "new" })
		if len(fresh) > newAtOnce {
			mine = slices.DeleteFunc(mine, func(n news) bool { return n.why == "new" })
			_ = desk.Tell(c, p.ID, dsk.Note{Cause: "log.errors", Need: "logs.read", Severity: "warning", Kind: "error.new", Module: "LOG", Title: fmt.Sprintf("%d new errors", len(fresh)), Body: cut(fresh[0].g.Title, 200)})
		}
		for _, n := range mine {
			title := map[string]string{"new": "New error in ", "returned": "A solved error is back in ", "many": "Many errors in "}[n.why] + n.g.SourceName
			severity := "warning"
			if n.why == "returned" {
				severity = "serious"
			}
			_ = desk.Tell(c, p.ID, dsk.Note{Cause: "log.error:" + n.g.ID, Need: "logs.read", Severity: severity, Kind: "error.new", Module: "LOG", Title: title, Body: cut(n.g.Title, 200), Object: n.g.object(), Project: dsk.Project{ID: n.g.Project, Name: m.projectName(n.g.Project)}})
		}
	}
}

// ---- for people --------------------------------------------------------------

// sight remembers for one wish which sources the person may read.
type sight struct {
	m *Module
	c *core.Ctx
	l map[string]bool
}

// sees judges a group by the source in which it appeared. If that is gone, the
// project decides, or the right on the whole server.
func (s *sight) sees(g *ErrorGroup) bool {
	k := g.Source + "\x00" + g.Project
	ok, known := s.l[k]
	if !known {
		if x, err := s.m.known(s.c, g.Source); err == nil {
			ok = x.may(s.c, false)
		} else {
			ok = s.c.MayIn("logs.read", g.Project)
		}
		s.l[k] = ok
	}
	return ok
}

type ErrorsIn struct {
	State   string `json:"state,omitempty"` // open, seen, solved; empty for all
	Project string `json:"project,omitempty"`
	Text    string `json:"text,omitempty"`
	Hours   int    `json:"hours,omitempty"` // that appeared within so many
}

type ErrorsOut struct {
	Groups []*ErrorGroup  `json:"groups"`
	Counts map[string]int `json:"counts"` // by state
	More   bool           `json:"more"`
	// LookedAt is when the logs were read the last time.
	LookedAt string `json:"lookedAt,omitempty"`
}

const groupsShown = 500

func (m *Module) errors(c *core.Ctx, in ErrorsIn) (out ErrorsOut, err error) {
	out.Groups, out.Counts = []*ErrorGroup{}, map[string]int{stateOpen: 0, stateSeen: 0, stateSolved: 0}
	if in.State != "" && !slices.Contains([]string{stateOpen, stateSeen, stateSolved}, in.State) || len(in.Text) > 200 || in.Hours < 0 || in.Hours > 24*400 {
		return out, fault.Invalid("state", "Choose open, seen or solved.")
	}
	if at := m.seen.Load(); at > 0 {
		out.LookedAt = core.FormatTime(time.UnixMilli(at))
	}
	where, args := `WHERE 1`, []any{}
	if in.Project != "" {
		where, args = where+` AND project=?`, append(args, in.Project)
	}
	if in.Hours > 0 {
		where, args = where+` AND last_at>=?`, append(args, core.FormatTime(time.Now().Add(-time.Duration(in.Hours)*time.Hour)))
	}
	l, err := m.groupsWhere(c, where+` ORDER BY last_at DESC`, args...)
	if err != nil {
		return out, err
	}
	s := &sight{m, c, map[string]bool{}}
	text := strings.ToLower(in.Text)
	names := map[string]string{}
	for _, g := range l {
		if !s.sees(g) || text != "" && !strings.Contains(strings.ToLower(g.Title+" "+g.SourceName), text) {
			continue
		}
		out.Counts[g.State]++
		if in.State != "" && g.State != in.State {
			continue
		}
		if len(out.Groups) >= groupsShown {
			out.More = true
			continue
		}
		if _, ok := names[g.Project]; !ok {
			names[g.Project] = m.projectName(g.Project)
		}
		g.ProjectName = names[g.Project]
		out.Groups = append(out.Groups, g)
	}
	return out, m.hours(c, out.Groups)
}

func (m *Module) hours(ctx context.Context, l []*ErrorGroup) error {
	by := map[string]*ErrorGroup{}
	for _, g := range l {
		g.Hours = make([]int64, 24)
		by[g.ID] = g
	}
	now := time.Now().UTC().Truncate(time.Hour)
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT grp,hour,count FROM log_hour WHERE hour>?`, core.FormatTime(now.Add(-24*time.Hour)))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, h string
		var n int64
		if err := rows.Scan(&id, &h, &n); err != nil {
			return err
		}
		if i := 23 - int(now.Sub(core.ParseTime(h)).Hours()); by[id] != nil && i >= 0 && i < 24 {
			by[id].Hours[i] += n
		}
	}
	return rows.Err()
}

func (m *Module) group(c *core.Ctx, id string) (*ErrorGroup, error) {
	l, err := m.groupsWhere(c, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 || !(&sight{m, c, map[string]bool{}}).sees(l[0]) {
		return nil, gone
	}
	l[0].ProjectName = m.projectName(l[0].Project)
	return l[0], m.hours(c, l)
}

// Sample is one entry of a group, with the place where it stands in the log.
type Sample struct {
	At     string `json:"at"`
	Source string `json:"source"`
	Pos    string `json:"pos,omitempty"`
	Text   string `json:"text"`
}

type ErrorOut struct {
	*ErrorGroup
	Samples []Sample `json:"samples"`
	// Mixed is LOG-05-E1: the samples look like different problems.
	Mixed *fault.Fault `json:"mixed,omitempty"`
}

func (m *Module) errorGet(c *core.Ctx, in idIn) (out ErrorOut, err error) {
	g, err := m.group(c, in.ID)
	if err != nil {
		return out, err
	}
	out.ErrorGroup, out.Samples = g, []Sample{}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,source,pos,text FROM log_sample WHERE grp=? ORDER BY n DESC`, g.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	kinds := map[string]bool{}
	s := &sight{m, c, map[string]bool{}}
	for rows.Next() {
		var x Sample
		if err := rows.Scan(&x.At, &x.Source, &x.Pos, &x.Text); err != nil {
			return out, err
		}
		if !s.sees(&ErrorGroup{Source: x.Source, Project: g.Project}) {
			continue
		}
		x.Text = m.hide.Load().Text(x.Text) // a secret may have been stored since
		kinds[fields.Group(&fields.Reader{}, x.Text, true).Key] = true
		out.Samples = append(out.Samples, x)
	}
	if len(kinds) > 1 && !g.Split {
		out.Mixed = fault.Spec("LOG-05-E1")
	}
	return out, rows.Err()
}

type ErrorSetIn struct {
	IDs   []string `json:"ids"`
	State string   `json:"state"`
}

func (m *Module) errorSet(c *core.Ctx, in ErrorSetIn) (out []*ErrorGroup, err error) {
	if !slices.Contains([]string{stateOpen, stateSeen, stateSolved}, in.State) {
		return nil, fault.Invalid("state", "Choose open, seen or solved.")
	}
	if len(in.IDs) == 0 || len(in.IDs) > groupsShown {
		return nil, fault.Invalid("ids", "Choose at least one error.")
	}
	for _, id := range in.IDs {
		g, err := m.group(c, id)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	c.Note("state", in.State)
	c.Note("count", len(out))
	c.Note("error", cut(out[0].Title, 200))
	if len(out) == 1 {
		c.Target = out[0].object()
	}
	now := core.Now()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		for _, g := range out {
			g.State, g.By, g.ByAt, g.Returned = in.State, c.Person.Name, now, g.Returned && in.State == stateOpen
			if g.solvedAt = ""; in.State == stateSolved {
				g.solvedAt = now
			}
			if _, err := tx.Exec(`UPDATE log_group SET state=?, solved_at=?, returned=?, changed_by=?, changed_at=? WHERE id=?`, g.State, g.solvedAt, g.Returned, g.By, g.ByAt, g.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok && in.State != stateOpen {
			for _, g := range out {
				_ = d.Settle(c, "log.error:"+g.ID, c.Person.Name)
			}
		}
	}
	return out, err
}

type SplitIn struct {
	ID    string `json:"id"`
	Split bool   `json:"split"`
}

// errorSplit divides a group that is too coarse: from now on, its entries are
// compared with their names and quoted parts.
func (m *Module) errorSplit(c *core.Ctx, in SplitIn) (*ErrorGroup, error) {
	g, err := m.group(c, in.ID)
	if err != nil {
		return nil, err
	}
	c.Note("error", cut(g.Title, 200))
	c.Note("split", in.Split)
	g.Split = in.Split
	return g, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE log_group SET split=?, changed_by=?, changed_at=? WHERE id=?`, in.Split, c.Person.Name, core.Now(), g.ID)
		return err
	})
}

func (m *Module) tidy(ctx context.Context) {
	old := core.FormatTime(time.Now().Add(-hoursKept))
	days := time.Duration(m.k.Settings.Int(setKeep)) * 24 * time.Hour
	kept := core.FormatTime(time.Now().Add(-days))
	err := m.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		_, e1 := tx.Exec(`DELETE FROM log_hour WHERE hour<?`, old)
		_, e2 := tx.Exec(`DELETE FROM log_flow WHERE hour<?`, old)
		_, e3 := tx.Exec(`DELETE FROM log_sample WHERE at<?`, kept)
		return errors.Join(e1, e2, e3)
	})
	if err != nil {
		m.k.Log.Error("old samples of logs were not removed", "err", err)
	}
	// Solved ones that did not come back for a long time are forgotten.
	if err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM log_group WHERE state='solved' AND last_at<?`, core.FormatTime(time.Now().Add(-max(90*24*time.Hour, days))))
		return err
	}); err != nil {
		m.k.Log.Error("old error groups were not removed", "err", err)
	}
}
