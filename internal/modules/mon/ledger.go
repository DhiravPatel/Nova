package mon

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// The ledger adds up what every service, container and session has used. It
// follows the counters of the kernel and keeps the last ones that it has seen
// together with the sums, in one step. So nothing is lost or counted twice
// when NOVA is restarted (MON-07), and a container that is made anew goes on
// under its name.
var ledgerSteps = []string{`
CREATE TABLE mon_use (
  span INTEGER NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, title TEXT NOT NULL,
  secs REAL NOT NULL, cpu REAL NOT NULL, mem REAL NOT NULL, read REAL NOT NULL, write REAL NOT NULL, rin REAL NOT NULL, rout REAL NOT NULL,
  PRIMARY KEY (span, at, kind, name, project)
) STRICT, WITHOUT ROWID;
CREATE TABLE mon_state (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
`}

const (
	hourly     = 3600
	daily      = 86_400
	hoursKept  = 62 * 24 * time.Hour // two whole months
	daysKept   = 3 * 366 * 24 * time.Hour
	flushEvery = 5 * time.Minute
	// Longer silence is no use of memory that anybody has seen.
	longestLook = 3 * time.Minute
	// Kinds of rows beside those of procs.Unit.
	kindServer = "server"
	kindCard   = "network"
)

// amounts are sums. Secs is the time in which the unit was seen, CPU is in
// seconds of a core, Mem in bytes times seconds, the rest in bytes.
type amounts struct{ Secs, CPU, Mem, Read, Write, In, Out float64 }

func (a *amounts) add(b amounts) {
	a.Secs += b.Secs
	a.CPU += b.CPU
	a.Mem += b.Mem
	a.Read += b.Read
	a.Write += b.Write
	a.In += b.In
	a.Out += b.Out
}

type useKey struct {
	At                  int64 // beginning of the hour, in seconds
	Kind, Name, Project string
}

// counters are the last ones of a group or card.
type counters struct {
	CPU   int64  `json:"c,omitempty"`
	Read  uint64 `json:"r,omitempty"`
	Write uint64 `json:"w,omitempty"`
	In    uint64 `json:"i,omitempty"`
	Out   uint64 `json:"o,omitempty"`
	Net   bool   `json:"n,omitempty"`
}

type ledger struct {
	mu      sync.Mutex
	rows    map[useKey]*amounts
	titles  map[string]string // names of projects
	last    map[string]counters
	boot    string
	began   bool // last is known; before that the counters are only a beginning
	at      time.Duration
	flushed time.Time
}

type ledgerState struct {
	Boot string              `json:"boot"`
	Last map[string]counters `json:"last"`
}

func (l *ledger) load(ctx context.Context, k *core.Kernel) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows, l.titles, l.last = map[useKey]*amounts{}, map[string]string{}, map[string]counters{}
	var s string
	var st ledgerState
	if k.Volatile.Read().QueryRowContext(ctx, `SELECT value FROM mon_state WHERE key='counters'`).Scan(&s) != nil || json.Unmarshal([]byte(s), &st) != nil {
		return
	}
	l.boot, l.began = st.Boot, true
	if st.Last != nil {
		l.last = st.Last
	}
}

func (l *ledger) row(k useKey) *amounts {
	r := l.rows[k]
	if r == nil {
		r = &amounts{}
		l.rows[k] = r
	}
	return r
}

func hourOf(t time.Time) int64 { return t.Unix() / hourly * hourly }

// total adds one look at the whole machine.
func (l *ledger) total(x meter.Sample, cores int) {
	if x.Span <= 0 || x.Span > longestLook {
		return
	}
	s := x.Span.Seconds()
	n := func(name string) float64 {
		if v := x.Get(name); !math.IsNaN(v) {
			return v
		}
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.row(useKey{At: hourOf(x.At), Kind: kindServer}).add(amounts{Secs: s, CPU: n(meter.CPU) / 100 * float64(cores) * s, Mem: n(meter.MemUsed) * s, Read: n(meter.DiskRead) * s, Write: n(meter.DiskWrite) * s,
		In: n(meter.NetIn) * s, Out: n(meter.NetOut) * s})
}

// grown is how much a counter has grown. A smaller one began again.
func grown(now, before uint64) float64 {
	if now < before {
		return float64(now)
	}
	return float64(now - before)
}

// take adds what has happened since the last look. label names a unit as
// people know it.
func (l *ledger) take(boot string, clock time.Duration, at time.Time, gs []meter.Group, cards []meter.Card, label func(*Use)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rows == nil {
		return
	}
	if l.boot != boot {
		// A new start of the machine: all counters began at zero. At the very
		// first look nobody knows when they were counted.
		l.boot, l.last = boot, map[string]counters{}
	}
	span := clock - l.at
	if l.at == 0 || span < 0 || span > longestLook {
		span = 0
	}
	l.at = clock
	hour := hourOf(at)
	now := make(map[string]counters, len(gs)+len(cards))
	type seen struct {
		u   Use
		row *amounts
	}
	units := map[string]seen{}
	for _, g := range gs {
		c := counters{CPU: int64(g.CPU), Read: g.Read, Write: g.Write, In: g.In, Out: g.Out, Net: g.Net}
		o, known := l.last[g.Path]
		if o.Net && !c.Net { // it is ending; what it had is counted
			c.In, c.Out, c.Net = o.In, o.Out, true
		}
		now[g.Path] = c
		id := procs.UnitOf(g.Path)
		s, ok := units[id.ID]
		if !ok {
			u := Use{Unit: id}
			label(&u)
			if u.Project != "" {
				l.titles[u.Project] = u.ProjectName
			}
			s = seen{u, l.row(useKey{hour, u.Kind, unitName(u), u.Project})}
			s.row.Secs += span.Seconds()
			units[id.ID] = s
		}
		s.row.Mem += float64(g.Memory) * span.Seconds()
		if !known && !l.began {
			continue
		}
		s.row.add(amounts{CPU: grown(uint64(c.CPU), uint64(o.CPU)) / float64(time.Second), Read: grown(c.Read, o.Read), Write: grown(c.Write, o.Write), In: grown(c.In, o.In), Out: grown(c.Out, o.Out)})
	}
	for _, x := range cards {
		c := counters{In: x.In, Out: x.Out}
		key := "card:" + x.Name
		o, known := l.last[key]
		now[key] = c
		if !known && !l.began {
			continue
		}
		r := l.row(useKey{hour, kindCard, x.Kind, ""})
		r.Secs += span.Seconds()
		r.add(amounts{In: grown(c.In, o.In), Out: grown(c.Out, o.Out)})
	}
	l.last, l.began = now, true
}

// unitName is the name that stays when a thing is made anew.
func unitName(u Use) string {
	if u.Kind == "session" {
		return strings.TrimPrefix(u.ID, "session:")
	}
	if u.Name == "" {
		return u.ID
	}
	return u.Name
}

// flush writes sums and counters in one step.
func (l *ledger) flush(ctx context.Context, k *core.Kernel) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rows == nil || !l.began {
		return nil
	}
	state, err := json.Marshal(ledgerState{l.boot, l.last})
	if err != nil {
		return err
	}
	err = k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		put, err := tx.Prepare(`INSERT INTO mon_use VALUES (3600,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET title=excluded.title, secs=secs+excluded.secs, cpu=cpu+excluded.cpu,
			mem=mem+excluded.mem, read=read+excluded.read, write=write+excluded.write, rin=rin+excluded.rin, rout=rout+excluded.rout`)
		if err != nil {
			return err
		}
		defer put.Close()
		for k, a := range l.rows {
			if *a == (amounts{}) {
				continue
			}
			if _, err := put.Exec(k.At, k.Kind, k.Name, k.Project, l.titles[k.Project], a.Secs, a.CPU, a.Mem, a.Read, a.Write, a.In, a.Out); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO mon_state VALUES ('counters',?) ON CONFLICT DO UPDATE SET value=excluded.value`, string(state))
		return err
	})
	if err == nil {
		l.rows = map[useKey]*amounts{}
	}
	return err
}

// tidy joins old hours to days and forgets very old days.
func (l *ledger) tidy(ctx context.Context, k *core.Kernel, now time.Time) error {
	before := now.Add(-hoursKept).Unix() / daily * daily
	return k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO mon_use SELECT 86400, at/86400*86400, kind, name, project, max(title), sum(secs), sum(cpu), sum(mem), sum(read), sum(write), sum(rin), sum(rout)
			FROM mon_use WHERE span=3600 AND at < ? GROUP BY 2, kind, name, project
			ON CONFLICT DO UPDATE SET secs=secs+excluded.secs, cpu=cpu+excluded.cpu, mem=mem+excluded.mem, read=read+excluded.read, write=write+excluded.write, rin=rin+excluded.rin, rout=rout+excluded.rout`, before); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM mon_use WHERE span=3600 AND at < ?`, before); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM mon_use WHERE span=86400 AND at < ?`, now.Add(-daysKept).Unix())
		return err
	})
}

// record is a sum of one unit in one hour or day.
type record struct {
	Span, At                   int64 // seconds: an hour or a day, and its beginning
	Kind, Name, Project, Title string
	amounts
}

// read returns everything in a period, also what is not written yet.
func (l *ledger) read(ctx context.Context, k *core.Kernel, from, to time.Time, kinds ...string) ([]record, error) {
	q, args := `SELECT span,at,kind,name,project,title,secs,cpu,mem,read,write,rin,rout FROM mon_use WHERE at >= ? AND at < ?`, []any{hourOf(from), to.Unix()}
	wanted := map[string]bool{}
	if len(kinds) > 0 {
		q += ` AND kind IN (?` + strings.Repeat(",?", len(kinds)-1) + `)`
		for _, x := range kinds {
			args = append(args, x)
			wanted[x] = true
		}
	}
	// Held over both, or a row would be seen twice or never while it is written.
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, err := k.Volatile.Read().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []record{}
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.Span, &r.At, &r.Kind, &r.Name, &r.Project, &r.Title, &r.Secs, &r.CPU, &r.Mem, &r.Read, &r.Write, &r.In, &r.Out); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	for x, a := range l.rows {
		if x.At >= hourOf(from) && x.At < to.Unix() && (len(kinds) == 0 || wanted[x.Kind]) {
			out = append(out, record{hourly, x.At, x.Kind, x.Name, x.Project, l.titles[x.Project], *a})
		}
	}
	return out, rows.Err()
}
