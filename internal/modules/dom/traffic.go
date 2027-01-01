package dom

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/preview/gate"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Numbers of the web server (DOM-12). The gate counts, Core adds: minutes stay
// 2 days, hours 30 days, days as long as dom.traffic-keeping-time says. A batch is
// one write. Single requests are never kept.

var trafficSchema = []string{`
CREATE TABLE dom_traffic (step INTEGER NOT NULL, site TEXT NOT NULL, at INTEGER NOT NULL, people INTEGER NOT NULL, robots INTEGER NOT NULL, visitors INTEGER NOT NULL,
  missing INTEGER NOT NULL, failed INTEGER NOT NULL, bytes INTEGER NOT NULL, times TEXT NOT NULL, PRIMARY KEY (step, site, at)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_page (step INTEGER NOT NULL, site TEXT NOT NULL, at INTEGER NOT NULL, path TEXT NOT NULL, count INTEGER NOT NULL, missing INTEGER NOT NULL, failed INTEGER NOT NULL,
  total INTEGER NOT NULL, slowest INTEGER NOT NULL, PRIMARY KEY (step, site, at, path)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_origin (step INTEGER NOT NULL, site TEXT NOT NULL, at INTEGER NOT NULL, host TEXT NOT NULL, count INTEGER NOT NULL, PRIMARY KEY (step, site, at, host)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_mark (site TEXT NOT NULL, at INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY (site, at)) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE dom_way (site TEXT NOT NULL, at INTEGER NOT NULL, port INTEGER NOT NULL, requests INTEGER NOT NULL, failed INTEGER NOT NULL, times TEXT NOT NULL,
  PRIMARY KEY (site, at, port)) STRICT, WITHOUT ROWID;
`}

const (
	minuteStep = 60
	hourStep   = 3600
	dayStep    = 86400

	minutesKept = 2 * 24 * time.Hour
	hoursKept   = 30 * 24 * time.Hour

	// Different pages and origins of one address that are kept for each step.
	// Those beyond are counted together under "".
	hourPages = 300
	dayPages  = 1000
	batchMax  = 20_000 // entries
	shownMax  = 50
)

// counting knows how many different pages a step has, so that a flood of
// invented paths cannot fill the disk.
type counting struct {
	mu   sync.Mutex
	seen map[string]map[string]bool // step, site and time -> paths
}

func newCounting() counting { return counting{seen: map[string]map[string]bool{}} }

type trafficIn struct {
	ID     string `json:"id"`
	Period string `json:"period"`
}
type Point struct {
	At     string  `json:"at"`
	People int64   `json:"people"`
	Robots int64   `json:"robots"`
	Failed int64   `json:"failed"`
	Bytes  int64   `json:"bytes"`
	P50    float64 `json:"p50"`
	P95    float64 `json:"p95"`
}
type Total struct {
	Requests int64   `json:"requests"`
	People   int64   `json:"people"`
	Robots   int64   `json:"robots"`
	Visitors int64   `json:"visitors"`
	Failed   int64   `json:"failed"`
	Bytes    int64   `json:"bytes"`
	P50      float64 `json:"p50"`
	P95      float64 `json:"p95"`
}
type Page struct {
	Path    string `json:"path"`
	Count   int64  `json:"count"`
	Missing int64  `json:"missing"`
	Failed  int64  `json:"failed"`
	MeanMs  int64  `json:"meanMs"`
	MaxMs   int64  `json:"maxMs"`
}
type Origin struct {
	Host  string `json:"host"`
	Count int64  `json:"count"`
}
type Mark struct {
	At   string `json:"at"`
	Name string `json:"name"`
}
type Traffic struct {
	From     string   `json:"from"`
	Step     int64    `json:"step"` // ms
	Points   []Point  `json:"points"`
	Total    Total    `json:"total"`
	Pages    []Page   `json:"pages"`
	Slow     []Page   `json:"slow"`
	Missing  []Page   `json:"missing"`
	Origins  []Origin `json:"origins"`
	Releases []Mark   `json:"releases"`
	Shield   string   `json:"shield"`
	Visitors string   `json:"visitors"`
}
type recordIn struct {
	ID string `json:"id"`
	On bool   `json:"on"`
}

func (m *Module) trafficActions() {
	core.Handle(m.k, core.Action{Name: "domains.traffic", Feature: "DOM-12"}, m.traffic)
	core.Handle(m.k, core.Action{Name: "domains.record.set", Feature: "DOM-12", Permission: "domains.manage", Risk: core.Change, Timeout: time.Minute}, func(c *core.Ctx, in recordIn) (struct{}, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return struct{}{}, err
		}
		if r.State == off {
			return struct{}{}, isOff()
		}
		if err := m.exchange(c, func(d *draft) error {
			x, err := d.edit(in.ID)
			if err == nil {
				x.Record = in.On
			}
			return err
		}); err != nil {
			return struct{}{}, err
		}
		c.Note("record", in.On)
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, r), "record": in.On})
		return struct{}{}, nil
	})
	core.InternalStream(m.k, gate.OpTraffic, func(ctx context.Context, _ struct{}, s *rpc.Stream) error {
		for {
			f, err := s.Recv()
			if err != nil {
				return nil //nolint:nilerr // the gate went away
			}
			var b gate.Batch
			if err := json.Unmarshal(f.Message, &b); err != nil {
				return err
			}
			if err := m.add(ctx, &b); err != nil {
				m.k.Log.Warn("numbers of visitors were not stored", "err", err)
			}
		}
	})
}

// add stores one batch in one write.
func (m *Module) add(ctx context.Context, b *gate.Batch) error {
	if len(b.Minutes)+len(b.Pages)+len(b.Origins)+len(b.Ways) > batchMax {
		return fault.New(413, "DOM-BATCH", "Too many entries at once.", "")
	}
	m.mu.RLock()
	keeps := func(id string) bool { r := m.all[id]; return r != nil && r.Record && r.State != off }
	minutes := slices.DeleteFunc(slices.Clone(b.Minutes), func(x gate.Minute) bool { return !keeps(x.Site) })
	pages := slices.DeleteFunc(slices.Clone(b.Pages), func(x gate.Page) bool {
		return !keeps(x.Site) || min(x.Count, x.Missing, x.Failed, x.TotalMs, x.MaxMs) < 0
	})
	origins := slices.DeleteFunc(slices.Clone(b.Origins), func(x gate.Origin) bool { return !keeps(x.Site) || x.Count < 0 })
	// Which port answered is only asked for releases.
	ways := slices.DeleteFunc(slices.Clone(b.Ways), func(x gate.Way) bool {
		return !keeps(x.Site) || !leadsToRelease(m.all[x.Site]) || min(x.Requests, x.Failed) < 0 || x.Port < 0 || x.Port > 65535
	})
	m.mu.RUnlock()
	if len(minutes)+len(pages)+len(origins)+len(ways) == 0 {
		return nil
	}
	now := m.now().Unix()
	m.count.mu.Lock()
	defer m.count.mu.Unlock()
	return m.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		read, err := tx.PrepareContext(ctx, `SELECT times FROM dom_traffic WHERE step=? AND site=? AND at=?`)
		if err != nil {
			return err
		}
		defer read.Close()
		put, err := tx.PrepareContext(ctx, `INSERT INTO dom_traffic VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET people=people+excluded.people, robots=robots+excluded.robots,
			visitors=max(visitors,excluded.visitors), missing=missing+excluded.missing, failed=failed+excluded.failed, bytes=bytes+excluded.bytes, times=excluded.times`)
		if err != nil {
			return err
		}
		defer put.Close()
		for _, x := range minutes {
			// A wrong clock must not make entries that never go away.
			if x.At > now+300 || x.At < now-int64(minutesKept/time.Second) || min(x.People, x.Robots, x.Bytes, x.Visitors, x.Status[3], x.Status[4]) < 0 {
				continue
			}
			for _, step := range []int64{minuteStep, hourStep, dayStep} {
				at := x.At - x.At%step
				var have [12]int64
				var raw string
				if err := read.QueryRow(step, x.Site, at).Scan(&raw); err == nil {
					if err := json.Unmarshal([]byte(raw), &have); err != nil {
						return err
					}
				} else if !nothing(err) {
					return err
				}
				for i, n := range x.Times {
					have[i] += max(0, n)
				}
				t, _ := json.Marshal(have)
				if _, err := put.Exec(step, x.Site, at, x.People, x.Robots, x.Visitors, x.Status[3], x.Status[4], x.Bytes, string(t)); err != nil {
					return err
				}
			}
		}
		for _, x := range ways {
			if x.At > now+300 || x.At < now-int64(minutesKept/time.Second) {
				continue
			}
			at := x.At - x.At%minuteStep
			var have [12]int64
			var raw string
			if err := tx.QueryRow(`SELECT times FROM dom_way WHERE site=? AND at=? AND port=?`, x.Site, at, x.Port).Scan(&raw); err == nil {
				if err := json.Unmarshal([]byte(raw), &have); err != nil {
					return err
				}
			} else if !nothing(err) {
				return err
			}
			for i, n := range x.Times {
				have[i] += max(0, n)
			}
			t, _ := json.Marshal(have)
			if _, err := tx.Exec(`INSERT INTO dom_way VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET requests=requests+excluded.requests, failed=failed+excluded.failed, times=excluded.times`, x.Site, at, x.Port, x.Requests, x.Failed, string(t)); err != nil {
				return err
			}
		}
		page, err := tx.PrepareContext(ctx, `INSERT INTO dom_page VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET count=count+excluded.count, missing=missing+excluded.missing, failed=failed+excluded.failed,
			total=total+excluded.total, slowest=max(slowest,excluded.slowest)`)
		if err != nil {
			return err
		}
		defer page.Close()
		origin, err := tx.PrepareContext(ctx, `INSERT INTO dom_origin VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET count=count+excluded.count`)
		if err != nil {
			return err
		}
		defer origin.Close()
		for step, most := range map[int64]int{hourStep: hourPages, dayStep: dayPages} {
			at := now - now%step
			for _, x := range pages {
				p, err := m.count.fits(ctx, tx, "dom_page", "path", step, x.Site, at, cover(x.Path), most)
				if err != nil {
					return err
				}
				if _, err := page.Exec(step, x.Site, at, p, x.Count, x.Missing, x.Failed, x.TotalMs, x.MaxMs); err != nil {
					return err
				}
			}
			for _, x := range origins {
				h, err := m.count.fits(ctx, tx, "dom_origin", "host", step, x.Site, at, clip(x.Host, 253), most)
				if err != nil {
					return err
				}
				if _, err := origin.Exec(step, x.Site, at, h, x.Count); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// fits returns the value, or "" if the step has its share of different ones.
func (n *counting) fits(ctx context.Context, tx *sql.Tx, table, column string, step int64, site string, at int64, value string, most int) (string, error) {
	k := table + "\x00" + site + "\x00" + time.Duration(step).String() + "\x00" + time.Unix(at, 0).UTC().Format(time.RFC3339)
	s := n.seen[k]
	if s == nil {
		if len(n.seen) > 4*addressesMax {
			clear(n.seen) // steps that are over; the present ones are read again
		}
		s = map[string]bool{}
		rows, err := tx.QueryContext(ctx, `SELECT `+column+` FROM `+table+` WHERE step=? AND site=? AND at=?`, step, site, at) //nolint:gosec // the names stand in this file
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return "", err
			}
			s[v] = true
		}
		if err := rows.Err(); err != nil {
			return "", err
		}
		n.seen[k] = s
	}
	if s[value] {
		return value, nil
	}
	if len(s) >= most {
		return "", nil
	}
	s[value] = true
	return value, nil
}

const hidden = "[hidden]"

// cover hides parts of a path that look like secrets (DOM-12-T04). The gate
// does the same; what is stored must not depend on it.
func cover(p string) string {
	p, _, _ = strings.Cut(p, "?")
	if len(p) > 300 {
		p = strings.ToValidUTF8(p[:300], "")
	}
	l := strings.Split(p, "/")
	for i, s := range l {
		if secretLike(s) {
			l[i] = hidden
		}
	}
	return strings.Join(l, "/")
}

// secretLike: long, and mixed as no word or name of a file is.
func secretLike(s string) bool {
	if strings.Contains(s, "@") || strings.Contains(s, "%40") {
		return true
	}
	if len(s) < 20 || strings.Contains(s, ".") && strings.Count(s, ".") != 2 {
		return false // names of files have one dot, signed tokens two
	}
	digits, letters, changes, last := 0, 0, 0, 0
	for _, c := range s {
		kind := 0
		switch {
		case c >= '0' && c <= '9':
			digits++
			kind = 1
		case c >= 'a' && c <= 'z':
			letters++
			kind = 2
		case c >= 'A' && c <= 'Z':
			letters++
			kind = 3
		}
		if kind != 0 && last != 0 && kind != last {
			changes++
		}
		if kind != 0 {
			last = kind
		}
	}
	return digits >= 3 && letters >= 3 && changes >= 5 || changes >= 8 || digits >= 20
}

// ---- answers ----------------------------------------------------------------------------

var periods = map[string]struct{ length, step, from int64 }{
	"hour":    {hourStep, 60, minuteStep},
	"day":     {dayStep, 15 * 60, minuteStep},
	"week":    {7 * dayStep, 2 * hourStep, hourStep},
	"month":   {30 * dayStep, 8 * hourStep, hourStep},
	"quarter": {90 * dayStep, dayStep, dayStep},
}

type bucket struct {
	Point
	times [12]int64
}

func (m *Module) traffic(c *core.Ctx, in trafficIn) (Traffic, error) {
	out := Traffic{Points: []Point{}, Pages: []Page{}, Slow: []Page{}, Missing: []Page{}, Origins: []Origin{}, Releases: []Mark{}}
	p, ok := periods[in.Period]
	if !ok {
		return out, fault.Invalid("period", "Choose hour, day, week, month or quarter.")
	}
	r, err := m.reach(c, in.ID)
	if err != nil {
		return out, err
	}
	if !r.Record {
		f := fault.Spec("DOM-12-E1")
		f.Next = "Switch the recording on to see numbers from then on."
		return out, f
	}
	now := m.now().Unix()
	end := now - now%p.step + p.step
	from := end - p.length
	n := int(p.length / p.step)
	l := make([]bucket, n)
	for i := range l {
		l[i].At = core.FormatTime(time.Unix(from+int64(i)*p.step, 0))
	}
	out.From, out.Step, out.Shield, out.Visitors = l[0].At, p.step*1000, r.Shield, m.k.Settings.String(setVisitors)
	var sum [12]int64
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at, people, robots, visitors, failed, bytes, times FROM dom_traffic WHERE step=? AND site=? AND at>=? AND at<?`, p.from, r.ID, from, end)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var at, people, robots, visitors, failed, bytes int64
		var raw string
		var times [12]int64
		if err := rows.Scan(&at, &people, &robots, &visitors, &failed, &bytes, &raw); err != nil {
			return out, err
		}
		if err := json.Unmarshal([]byte(raw), &times); err != nil {
			return out, err
		}
		b := &l[(at-from)/p.step]
		b.People, b.Robots, b.Failed, b.Bytes = b.People+people, b.Robots+robots, b.Failed+failed, b.Bytes+bytes
		t := &out.Total
		t.People, t.Robots, t.Failed, t.Bytes, t.Visitors = t.People+people, t.Robots+robots, t.Failed+failed, t.Bytes+bytes, max(t.Visitors, visitors)
		for i, x := range times {
			b.times[i] += x
			sum[i] += x
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for i := range l {
		l[i].P50, l[i].P95 = percentile(l[i].times, 0.5), percentile(l[i].times, 0.95)
		out.Points = append(out.Points, l[i].Point)
	}
	out.Total.Requests = out.Total.People + out.Total.Robots
	out.Total.P50, out.Total.P95 = percentile(sum, 0.5), percentile(sum, 0.95)

	// Pages are kept for hours and days only.
	step := int64(hourStep)
	if p.length > int64(minutesKept/time.Second) {
		step = dayStep
	}
	since := from - from%step
	for _, q := range []struct {
		to          *[]Page
		where, sort string
	}{
		{&out.Pages, "sum(count)>0", "sum(count) DESC"},
		{&out.Slow, "sum(total)/sum(count)>=300", "sum(total)*1.0/sum(count) DESC"},
		{&out.Missing, "sum(missing)>0", "sum(missing) DESC"},
	} {
		if *q.to, err = m.pages(c, step, r.ID, since, q.where, q.sort); err != nil {
			return out, err
		}
	}
	or, err := m.k.Volatile.Read().QueryContext(c, `SELECT host, sum(count) FROM dom_origin WHERE step=? AND site=? AND at>=? GROUP BY host ORDER BY sum(count) DESC, host LIMIT ?`, step, r.ID, since, shownMax)
	if err != nil {
		return out, err
	}
	defer or.Close()
	for or.Next() {
		var o Origin
		if err := or.Scan(&o.Host, &o.Count); err != nil {
			return out, err
		}
		out.Origins = append(out.Origins, o)
	}
	if err := or.Err(); err != nil {
		return out, err
	}
	mr, err := m.k.Volatile.Read().QueryContext(c, `SELECT at, name FROM dom_mark WHERE site=? AND at>=? ORDER BY at`, r.ID, from)
	if err != nil {
		return out, err
	}
	defer mr.Close()
	for mr.Next() {
		var at int64
		var x Mark
		if err := mr.Scan(&at, &x.Name); err != nil {
			return out, err
		}
		x.At = core.FormatTime(time.Unix(at, 0))
		out.Releases = append(out.Releases, x)
	}
	return out, mr.Err()
}

// pages: where and sort are texts of this file, never of a person.
func (m *Module) pages(ctx context.Context, step int64, site string, since int64, where, sort string) ([]Page, error) {
	out := []Page{}
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT path, sum(count), sum(missing), sum(failed), sum(total)/max(sum(count),1), max(slowest) FROM dom_page
		WHERE step=? AND site=? AND at>=? AND path<>'' GROUP BY path HAVING `+where+` ORDER BY `+sort+`, path LIMIT ?`, step, site, since, shownMax)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.Path, &p.Count, &p.Missing, &p.Failed, &p.MeanMs, &p.MaxMs); err != nil {
			return out, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// percentile estimates from the counted durations: inside of a class it goes
// evenly from one bound to the next.
func percentile(times [12]int64, part float64) float64 {
	var all int64
	for _, n := range times {
		all += n
	}
	if all == 0 {
		return 0
	}
	want, sum, low := part*float64(all), 0.0, 0.0
	for i, n := range times {
		if i == len(gate.TimeBounds) {
			return low // longer than the last bound; nobody knows by how much
		}
		high := float64(gate.TimeBounds[i])
		if sum+float64(n) >= want && n > 0 {
			return math.Round(low + (high-low)*(want-sum)/float64(n))
		}
		sum, low = sum+float64(n), high
	}
	return low
}

// lately are the last 24 hours of all addresses, for the overview.
func (m *Module) lately(ctx context.Context) map[string]*Lately {
	out := map[string]*Lately{}
	now := m.now().Unix()
	from := now - now%hourStep - 23*hourStep
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT site, at, people+robots, failed FROM dom_traffic WHERE step=? AND at>=?`, hourStep, from)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var site string
		var at, n, failed int64
		if rows.Scan(&site, &at, &n, &failed) != nil {
			break
		}
		x := out[site]
		if x == nil {
			x = &Lately{}
			out[site] = x
		}
		x.Requests, x.Failed = x.Requests+n, x.Failed+failed
		if i := (at - from) / hourStep; i >= 0 && i < 24 {
			x.Series[i] += n
		}
	}
	return out
}

// requests counts for each address, to find the important ones.
func (m *Module) requests(ctx context.Context, back time.Duration) map[string]int64 {
	out := map[string]int64{}
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT site, sum(people+robots) FROM dom_traffic WHERE step=? AND at>=? GROUP BY site`, dayStep, m.now().Add(-back).Unix())
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var site string
		var n int64
		if rows.Scan(&site, &n) == nil {
			out[site] = n
		}
	}
	return out
}

func (m *Module) tidyTraffic(ctx context.Context) {
	now := m.now()
	days := time.Duration(m.k.Settings.Int(setKeep)) * 24 * time.Hour
	err := m.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		for _, x := range []struct {
			step int64
			keep time.Duration
		}{{minuteStep, minutesKept}, {hourStep, min(hoursKept, days)}, {dayStep, days}} {
			if _, err := tx.Exec(`DELETE FROM dom_traffic WHERE step=? AND at<?`, x.step, now.Add(-x.keep).Unix()); err != nil {
				return err
			}
			if x.step == hourStep { // pages of single hours only serve the last day
				x.keep = min(x.keep, minutesKept)
			}
			for _, t := range []string{"dom_page", "dom_origin"} {
				if _, err := tx.Exec(`DELETE FROM `+t+` WHERE step=? AND at<?`, x.step, now.Add(-x.keep).Unix()); err != nil { //nolint:gosec // the names stand in this file
					return err
				}
			}
		}
		if _, err := tx.Exec(`DELETE FROM dom_way WHERE at<?`, now.Add(-minutesKept).Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM dom_mark WHERE at<?`, now.Add(-days).Unix())
		return err
	})
	if err != nil && ctx.Err() == nil {
		m.k.Log.Warn("old numbers were not removed", "err", err)
	}
}

// releaseNews puts a mark on the curves of the addresses of a project.
func (m *Module) releaseNews(ctx context.Context, e core.Event) {
	m.stir()
	if e.Name != "deployment.switched" && e.Name != "deployment.rolled-back" {
		return
	}
	project := e.Object.Project
	if project == "" && e.Object.Kind == "project" {
		project = e.Object.ID
	}
	name, _ := e.Data["version"].(string)
	if name == "" {
		name = e.Object.Name
	}
	for _, a := range m.Addresses(project) {
		if _, err := m.k.Volatile.Exec(ctx, `INSERT OR REPLACE INTO dom_mark VALUES (?,?,?)`, a.ID, core.ParseTime(e.At).Unix(), clip(name, 100)); err != nil {
			m.k.Log.Warn("a release was not marked", "err", err)
		}
	}
}
