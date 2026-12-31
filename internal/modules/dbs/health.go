package dbs

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
)

const (
	sampleEvery = 5 * time.Minute
	sampleLife  = 90 * 24 * time.Hour
	usualTime   = 7 * 24 * time.Hour
	usualLeast  = 50        // samples without which nothing is called unusual
	smallBytes  = 100 << 20 // only the essentials are shown of such a database
)

var samples = []string{`
CREATE TABLE dbs_samples (
	connection TEXT NOT NULL, at INTEGER NOT NULL, connections INTEGER NOT NULL, hit REAL NOT NULL, bytes INTEGER NOT NULL,
	per_second REAL NOT NULL, waiting INTEGER NOT NULL, dead REAL NOT NULL, PRIMARY KEY (connection, at)
) STRICT, WITHOUT ROWID;
`}

func (m *Module) healthActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.health", Feature: "DBS-15"}, m.health)
	core.Handle(k, core.Action{Name: "databases.activity", Feature: "DBS-16", Permission: "databases.read", Risk: core.View}, m.activityOut)
	core.Handle(k, core.Action{Name: "databases.end", Feature: "DBS-16"}, m.end)
}

// watched is the last look at a database.
type watched struct {
	mu   sync.Mutex
	last map[string]looked
	told map[string]map[string]bool // connection, sign
}

type looked struct {
	at    time.Time
	count int64
	start string
}

// Sign is one thing worth saying.
type Sign struct {
	Sign  string        `json:"sign"`
	Level string        `json:"level"` // watch, bad
	Value float64       `json:"value"`
	Usual *float64      `json:"usual,omitempty"`
	Limit *float64      `json:"limit,omitempty"`
	Table *dialect.Name `json:"table,omitempty"`
	Name  string        `json:"name,omitempty"`
}

type Sample struct {
	At          string  `json:"at"`
	Connections int     `json:"connections"`
	Hit         float64 `json:"hit"`
	Bytes       int64   `json:"bytes"`
	PerSecond   float64 `json:"perSecond"`
	Waiting     int     `json:"waiting"`
	Dead        float64 `json:"dead"`
}

type HealthIn struct {
	Connection string `json:"connection"`
	Hours      int    `json:"hours"`
}

func (in HealthIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type HealthOut struct {
	State       string         `json:"state"` // healthy, watch, bad
	Says        []Sign         `json:"says"`
	Now         dialect.Health `json:"now"`
	Series      []Sample       `json:"series"`
	Slow        []dialect.Slow `json:"slow"`
	SlowKnown   bool           `json:"slowKnown"`
	Small       bool           `json:"small"`
	GrowsPerDay float64        `json:"growsPerDay"`
}

func (m *Module) health(c *core.Ctx, in HealthIn) (HealthOut, error) {
	out := HealthOut{Says: []Sign{}, Series: []Sample{}, Slow: []dialect.Slow{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if in.Hours < 1 || in.Hours > 90*24 {
		return out, fault.Invalid("hours", "Choose a period from one hour to 90 days.")
	}
	h, err := m.measure(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		l, err := d.SlowQueries(ctx, s, 20)
		if err != nil {
			return nil //nolint:nilerr // the statistics are switched off or not readable
		}
		for _, q := range l {
			q.Text = short(judge.Cover(x.Kind, q.Text), 2000)
			out.Slow = append(out.Slow, q)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Now, out.SlowKnown, out.Small = h, h.SlowKnown, h.Bytes >= 0 && h.Bytes < smallBytes
	if out.Series, err = m.series(c, x.ID, time.Duration(in.Hours)*time.Hour); err != nil {
		return out, err
	}
	if n := len(out.Series); n > 1 {
		a, b := out.Series[0], out.Series[n-1]
		if d := core.ParseTime(b.At).Sub(core.ParseTime(a.At)).Hours() / 24; d > 0.5 && a.Bytes >= 0 && b.Bytes >= 0 {
			out.GrowsPerDay = float64(b.Bytes-a.Bytes) / d
		}
	}
	week, err := m.series(c, x.ID, usualTime)
	if err != nil {
		return out, err
	}
	out.Says = says(h, week)
	out.State = stateOf(out.Says)
	return out, nil
}

// measure looks once. more asks further things in the same session.
func (m *Module) measure(c *core.Ctx, x *Connection, more func(context.Context, *db.Session, dialect.Dialect) error) (h dialect.Health, err error) {
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		if h, err = d.Health(ctx, s); err != nil {
			return err
		}
		if more != nil {
			return more(ctx, s, d)
		}
		return nil
	})
	if err != nil {
		return h, err
	}
	m.pool(x.ID).note(func(s *seen) {
		s.bytes, s.load = h.Bytes, nil
		if h.ConnectionsMax > 0 && h.Connections >= 0 {
			s.load = &Load{int64(h.Connections), int64(h.ConnectionsMax)}
		}
	})
	return h, nil
}

// says compares one look with limits and with the past of the same database,
// because a number that is alarming in one place is normal in another.
func says(h dialect.Health, past []Sample) []Sign {
	out := []Sign{}
	add := func(sign, level string, v float64, usual, limit *float64) *Sign {
		out = append(out, Sign{Sign: sign, Level: level, Value: v, Usual: usual, Limit: limit})
		return &out[len(out)-1]
	}
	at := func(v float64) *float64 { return &v }
	usual := func(of func(Sample) float64) *float64 {
		l := []float64{}
		for _, s := range past {
			if v := of(s); v >= 0 {
				l = append(l, v)
			}
		}
		if len(l) < usualLeast {
			return nil
		}
		sort.Float64s(l)
		return &l[len(l)/2]
	}
	con := usual(func(s Sample) float64 { return float64(s.Connections) })
	if h.ConnectionsMax > 0 && h.Connections >= 0 {
		part, limit := float64(h.Connections)/float64(h.ConnectionsMax), at(float64(h.ConnectionsMax))
		switch {
		case part >= 0.95:
			add("connections", "bad", float64(h.Connections), con, limit)
		case part >= 0.8:
			add("connections", "watch", float64(h.Connections), con, limit)
		case con != nil && h.Connections >= 20 && float64(h.Connections) > 3**con:
			add("connections-unusual", "watch", float64(h.Connections), con, limit)
		}
	}
	if hit := usual(func(s Sample) float64 { return s.Hit }); h.Hit >= 0 && hit != nil && h.Hit < 0.9 && h.Hit < *hit-0.1 {
		add("memory", "watch", h.Hit, hit, nil)
	}
	switch {
	case h.Waiting >= 10:
		add("waiting", "bad", float64(h.Waiting), nil, nil)
	case h.Waiting > 0:
		add("waiting", "watch", float64(h.Waiting), nil, nil)
	}
	switch {
	case h.OldestOpenSec >= 6*3600:
		add("open-step", "bad", float64(h.OldestOpenSec), nil, nil)
	case h.OldestOpenSec >= 15*60:
		add("open-step", "watch", float64(h.OldestOpenSec), nil, nil)
	}
	if h.Dead >= 0.3 {
		s := add("dead-rows", "watch", h.Dead, nil, nil)
		s.Table = h.DeadTable
	}
	for _, n := range h.Counters {
		// Reported when a third of the way is still left.
		if n.Used >= 2.0/3 {
			level := "watch"
			if n.Used >= 0.9 {
				level = "bad"
			}
			add("runs-out", level, n.Used, nil, at(1)).Name = n.Name
		}
	}
	for _, f := range h.Followers {
		if f.DelaySec >= 60 {
			add("follower", "watch", float64(f.DelaySec), nil, nil).Name = f.Name
		}
	}
	if h.Follows && h.DelaySec >= 60 {
		add("behind", "watch", float64(h.DelaySec), nil, nil)
	}
	slices.SortStableFunc(out, func(a, b Sign) int { return cmp.Compare(rank(b.Level), rank(a.Level)) })
	return out
}

func rank(level string) int { return map[string]int{"watch": 1, "bad": 2}[level] }

func stateOf(l []Sign) string {
	if len(l) == 0 {
		return "healthy"
	}
	return l[0].Level
}

// seriesMax points are enough for every width of a drawing.
const seriesMax = 400

func (m *Module) series(ctx context.Context, id string, back time.Duration) ([]Sample, error) {
	out := []Sample{}
	from := m.now().Add(-back).Unix()
	step := max(int64(back.Seconds())/seriesMax, 1)
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT max(at), max(connections), avg(hit), max(bytes), avg(per_second), max(waiting), max(dead)
		FROM dbs_samples WHERE connection=? AND at>=? GROUP BY at/? ORDER BY at/?`, id, from, step, step)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Sample
		var at int64
		if err := rows.Scan(&at, &s.Connections, &s.Hit, &s.Bytes, &s.PerSecond, &s.Waiting, &s.Dead); err != nil {
			return out, err
		}
		s.At = core.FormatTime(time.Unix(at, 0))
		out = append(out, s)
	}
	return out, rows.Err()
}

// sample measures every connection that worked last time, one by one.
func (m *Module) sample(ctx context.Context) {
	l, err := m.query(ctx, `WHERE removed_at=''`)
	if err != nil {
		m.k.Log.Warn("databases were not measured", "err", err)
		return
	}
	for _, x := range l {
		if ctx.Err() != nil {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		c := m.k.System(cctx, "databases.watch", "DBS-15")
		c.Target = x.object()
		if h, err := m.measure(c, x, nil); err == nil {
			if err := m.saveSample(c, x, h); err != nil {
				m.k.Log.Warn("a measurement was not stored", "err", err)
			}
		}
		cancel()
	}
	if _, err := m.k.Volatile.Exec(ctx, `DELETE FROM dbs_samples WHERE at<?`, m.now().Add(-sampleLife).Unix()); err != nil {
		m.k.Log.Warn("old measurements were not removed", "err", err)
	}
}

func (m *Module) saveSample(c *core.Ctx, x *Connection, h dialect.Health) error {
	now, count, speed := m.now(), h.Commits+h.Rollbacks, -1.0
	m.eye.mu.Lock()
	if old, ok := m.eye.last[x.ID]; ok && old.start == h.StartedAt && count >= old.count {
		if d := now.Sub(old.at).Seconds(); d > 0 {
			speed = float64(count-old.count) / d
		}
	}
	m.eye.last[x.ID] = looked{now, count, h.StartedAt}
	m.eye.mu.Unlock()
	if _, err := m.k.Volatile.Exec(c, `INSERT OR REPLACE INTO dbs_samples VALUES (?,?,?,?,?,?,?,?)`, x.ID, now.Unix(), h.Connections, h.Hit, h.Bytes, speed, h.Waiting, h.Dead); err != nil {
		return err
	}
	week, err := m.series(c, x.ID, usualTime)
	if err != nil {
		return err
	}
	bad := map[string]bool{}
	m.eye.mu.Lock()
	before := m.eye.told[x.ID]
	m.eye.mu.Unlock()
	for _, s := range says(h, week) {
		if s.Level != "bad" && s.Sign != "runs-out" {
			continue
		}
		k := s.Sign + " " + s.Name
		if bad[k] = true; !before[k] {
			c.EmitFor("database.unhealthy", x.object(), core.Data{"database": x.Name, "sign": s.Sign, "value": s.Value})
		}
	}
	m.eye.mu.Lock()
	m.eye.told[x.ID] = bad
	m.eye.mu.Unlock()
	return nil
}

// ---- who is connected ------------------------------------------------------

type ActivityView struct {
	dialect.Activity
	Nova bool `json:"nova"` // of NOVA itself
	Mine bool `json:"mine"` // of a query window of this person
}

type Chain struct {
	Head    int64   `json:"head"`
	Waiting []int64 `json:"waiting"` // all that wait for it, also through others
}

type ActivityOut struct {
	List   []ActivityView `json:"list"`
	Chains []Chain        `json:"chains"`
}

func (m *Module) activityOut(c *core.Ctx, in OneIn) (ActivityOut, error) {
	out := ActivityOut{List: []ActivityView{}, Chains: []Chain{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	l, err := m.activity(c, x)
	if err != nil {
		return out, err
	}
	mine := map[int64]bool{}
	m.mu.Lock()
	for _, w := range m.wins {
		if w.connection == x.ID && w.person == c.Person.ID {
			mine[w.s.Hello.Session] = true
		}
	}
	m.mu.Unlock()
	for _, a := range l {
		a.Text = short(judge.Cover(x.Kind, a.Text), 5000)
		if a.BlockedBy == nil {
			a.BlockedBy = []int64{}
		}
		out.List = append(out.List, ActivityView{a, a.Program == "NOVA" || mine[a.ID], mine[a.ID]})
	}
	out.Chains = append(out.Chains, chains(l)...)
	return out, nil
}

// chains finds those that wait for nobody and make others wait. Ending the
// head frees the rest; ending the first of a list may free nobody.
func chains(l []dialect.Activity) []Chain {
	behind := map[int64][]int64{}
	waits := map[int64]bool{}
	for _, a := range l {
		for _, b := range a.BlockedBy {
			behind[b] = append(behind[b], a.ID)
			waits[a.ID] = true
		}
	}
	out := []Chain{}
	for head := range behind {
		if waits[head] {
			continue
		}
		met, queue, all := map[int64]bool{head: true}, []int64{head}, []int64{}
		for len(queue) > 0 {
			for _, n := range behind[queue[0]] {
				if !met[n] {
					met[n] = true
					all, queue = append(all, n), append(queue, n)
				}
			}
			queue = queue[1:]
		}
		slices.Sort(all)
		out = append(out, Chain{head, all})
	}
	slices.SortFunc(out, func(a, b Chain) int {
		return cmp.Or(cmp.Compare(len(b.Waiting), len(a.Waiting)), cmp.Compare(a.Head, b.Head))
	})
	return out
}

type EndIn struct {
	Connection string `json:"connection"`
	ID         int64  `json:"id"`
	// OpenMs and Text are not needed: numbers are not used again quickly, and
	// User protects against meeting somebody else.
	User string `json:"user"`
	How  string `json:"how"` // query, connection
}

func (in EndIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Connection, Name: fmt.Sprintf("#%d", in.ID)}
}

type EndOut struct {
	Ended   bool `json:"ended"`
	Undoing bool `json:"undoing"` // it takes its work back, which can last
	Waiting int  `json:"waiting"` // connections that still wait for others
}

func (m *Module) end(c *core.Ctx, in EndIn) (out EndOut, err error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if in.How != "query" && in.How != "connection" {
		return out, fault.Invalid("how", "Choose the query or the connection.")
	}
	l, err := m.activity(c, x)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l, func(a dialect.Activity) bool { return a.ID == in.ID })
	if i < 0 || l[i].User != in.User {
		return out, fault.New(404, "DBS-GONE", "This connection has ended already.", "Look at the list again.")
	}
	a := l[i]
	kind, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(a.Text)), " ")
	c.Note("statement", short(kind, 20))
	c.Note("ageMs", a.SinceMs)
	c.Note("how", in.How)
	// A session for looking may not end others in every database, so this one
	// is its own. It changes no content, so the safety level is not asked.
	s, err := m.open(c, x, false)
	if err != nil {
		return out, err
	}
	defer s.Close()
	d, err := dialect.For(s.Hello)
	if err != nil {
		return out, err
	}
	q, err := d.End(in.ID, in.How == "connection")
	if err != nil {
		return out, err
	}
	if _, err := s.All(c, db.Query{SQL: q.SQL, Args: q.Args, Rows: 1, TimeoutMs: 10_000}); err != nil {
		return out, explain(err, x)
	}
	c.Emit("database.query-ended", core.Data{"database": x.Name, "age": a.SinceMs})
	for range 10 { // whether the jam clears
		select {
		case <-c.Done():
			return out, c.Err()
		case <-time.After(300 * time.Millisecond):
		}
		if l, err = d.Activity(c, s); err != nil {
			return out, explain(err, x)
		}
		out = EndOut{Ended: true}
		for _, b := range l {
			if len(b.BlockedBy) > 0 {
				out.Waiting++
			}
			if b.ID == in.ID && (in.How == "connection" || b.State == "running" && b.Text == a.Text || b.State == "undoing") {
				out.Ended, out.Undoing = false, b.State == "undoing"
			}
		}
		if out.Ended {
			return out, nil
		}
	}
	return out, nil // the person sees that it still works
}
