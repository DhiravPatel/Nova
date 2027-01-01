package mon

import (
	"context"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
)

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

const (
	markLife = 366 * 24 * time.Hour
	markMax  = 20_000
)

// Marks have their own place, because events are only kept for a day.
var markSteps = []string{`
CREATE TABLE mon_mark (
  id INTEGER PRIMARY KEY AUTOINCREMENT, event INTEGER NOT NULL UNIQUE, at TEXT NOT NULL, name TEXT NOT NULL, need TEXT NOT NULL,
  object_kind TEXT NOT NULL, object_id TEXT NOT NULL, object_name TEXT NOT NULL, person TEXT NOT NULL, detail TEXT NOT NULL
) STRICT;
CREATE INDEX mon_mark_at ON mon_mark(at);
`}

// marked events and the permission for seeing them.
var marked = map[string]string{
	"server.started": "metrics.read", "memory.emergency-stop": "metrics.read", "health.changed": "",
	"nova.updated": "metrics.read", "disk.emergency": "metrics.read", "disk.cleaned": "metrics.read",
	"service.state-changed": "services.read", "service.failed": "services.read", "service.settings-changed": "services.read",
	"container.state-changed": "containers.read", "container.created": "containers.read", "container.removed": "containers.read", "container.updated": "containers.read",
	"project.started": "projects.read", "project.stopped": "projects.read", "project.runtime-changed": "projects.read", "project.dependencies-installed": "projects.read",
	"setting.changed": "server.settings", "process.ended": "processes.read",
}

// Mark is a moment on the time line.
type Mark struct {
	At     string      `json:"at"`
	Name   string      `json:"name"`
	Object core.Object `json:"object"`
	By     string      `json:"by,omitempty"`
	Detail string      `json:"detail,omitempty"`
}

func (m *Module) listen() {
	for name, need := range marked {
		if need == "" {
			continue
		}
		m.k.On(name, func(ctx context.Context, e core.Event) {
			if e.Person != "" {
				return
			}
			by, _ := e.Data["by"].(string)
			detail := ""
			for _, f := range []string{"to", "state", "new"} {
				if v, ok := e.Data[f].(string); ok && detail == "" {
					detail = v
				}
			}
			_, err := m.k.Volatile.Exec(ctx, `INSERT OR IGNORE INTO mon_mark (event,at,name,need,object_kind,object_id,object_name,person,detail) VALUES (?,?,?,?,?,?,?,?,?)`,
				e.ID, e.At, e.Name, need, e.Object.Kind, e.Object.ID, e.Object.Name, by, detail)
			if err != nil && ctx.Err() == nil {
				m.k.Log.Warn("mark was not stored", "err", err)
			}
		})
	}
	m.k.Every(6*time.Hour, func(ctx context.Context) {
		_, err := m.k.Volatile.Exec(ctx, `DELETE FROM mon_mark WHERE at < ? OR id <= (SELECT max(id) FROM mon_mark) - ?`, core.FormatTime(time.Now().Add(-markLife)), markMax)
		if err != nil && ctx.Err() == nil {
			m.k.Log.Warn("marks were not cleaned", "err", err)
		}
	})
}

func (m *Module) marks(c *core.Ctx, from, to time.Time, limit int) ([]Mark, error) {
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,name,need,object_kind,object_id,object_name,person,detail FROM mon_mark WHERE at >= ? AND at < ? ORDER BY at DESC`,
		core.FormatTime(from), core.FormatTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mark{}
	for rows.Next() && len(out) < limit {
		var x Mark
		var need string
		if err := rows.Scan(&x.At, &x.Name, &need, &x.Object.Kind, &x.Object.ID, &x.Object.Name, &x.By, &x.Detail); err != nil {
			return nil, err
		}
		if c.MayAll(need) {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

type historyIn struct {
	Series  []string `json:"series"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Points  int      `json:"points"`
	Compare bool     `json:"compare"`
}

// Row is [time in milliseconds, lowest, average, highest].
type Row [4]Value

type historyOut struct {
	StepMs int64            `json:"stepMs"`
	Began  string           `json:"began"`
	Series map[string][]Row `json:"series"`
	// Before holds the period before, moved to the present one.
	Before map[string][]Row `json:"before,omitempty"`
	Marks  []Mark           `json:"marks"`
	Notice *fault.Fault     `json:"notice,omitempty"`
}

const (
	shortest = time.Minute
	longest  = 366 * 24 * time.Hour
)

func parseRange(from, to string, now time.Time) (a, b time.Time, err error) {
	b = now
	if to != "" {
		if b, err = time.Parse(time.RFC3339, to); err != nil {
			return a, b, fault.Invalid("to", "This is not a time.")
		}
	}
	if a, err = time.Parse(time.RFC3339, from); err != nil {
		return a, b, fault.Invalid("from", "This is not a time.")
	}
	if d := b.Sub(a); d < shortest || d > longest || b.After(now.Add(time.Hour)) {
		return a, b, fault.Invalid("from", "Choose a period between one minute and one year that has already begun.")
	}
	return a, b, nil
}

func rows(s history.Series, shift time.Duration) map[string][]Row {
	out := make(map[string][]Row, len(s.Points))
	for n, l := range s.Points {
		r := make([]Row, len(l))
		for i, p := range l {
			r[i] = Row{Value(p.At + shift.Milliseconds()), Value(p.Min), Value(p.Avg), Value(p.Max)}
		}
		out[n] = r
	}
	return out
}

func (m *Module) registerHistory() {
	core.Handle(m.k, core.Action{Name: "mon.history", Feature: "MON-02"}, func(c *core.Ctx, in historyIn) (historyOut, error) {
		var out historyOut
		if err := m.unsupported(); err != nil {
			return out, err
		}
		if m.store == nil {
			return out, fault.New(503, "MON-NO-HISTORY", "The history cannot be opened right now.", "Look at the space on the disk and restart NOVA.")
		}
		if len(in.Series) == 0 || len(in.Series) > 12 {
			return out, fault.Invalid("series", "Choose between 1 and 12 curves.")
		}
		from, to, err := parseRange(in.From, in.To, m.now())
		if err != nil {
			return out, err
		}
		if in.Points <= 0 || in.Points > 2000 {
			in.Points = 400
		}
		began := m.store.Began()
		if !began.IsZero() {
			out.Began = core.FormatTime(began)
			if to.Before(began) {
				out.Notice = fault.Spec("MON-02-E1")
			}
		}
		s, err := m.store.Query(in.Series, from, to, in.Points)
		if err != nil {
			return out, err
		}
		out.StepMs, out.Series = s.Step.Milliseconds(), rows(s, 0)
		if in.Compare {
			d := to.Sub(from)
			b, err := m.store.Query(in.Series, from.Add(-d), from, in.Points)
			if err != nil {
				return out, err
			}
			out.Before = rows(b, d)
		}
		out.Marks, err = m.marks(c, from, to, 200)
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "mon.series", Feature: "MON-02"}, func(c *core.Ctx, _ struct{}) (map[string]any, error) {
		if err := m.unsupported(); err != nil {
			return nil, err
		}
		out := map[string]any{"series": []string{}, "used": 0, "limit": 0}
		if m.store != nil {
			used, limit := m.store.Size()
			out["series"], out["used"], out["limit"] = m.store.Names(), used, limit
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "mon.marks", Feature: "MON-02"}, func(c *core.Ctx, in struct {
		Limit int `json:"limit"`
	}) ([]Mark, error) {
		return m.marks(c, m.now().Add(-7*24*time.Hour), m.now().Add(time.Minute), min(max(in.Limit, 1), 100))
	})
}

// Day tells when a file system is full, from the steady growth of the last
// days. Single jumps such as an imported database are left out. ok is false
// if it does not grow or too little is known.
func (m *Module) Day(mount string, window time.Duration) (left time.Duration, ok bool) {
	if m.store == nil {
		return 0, false
	}
	now := m.now()
	name := FileSystemSeries(mount)
	s, err := m.store.Query([]string{name}, now.Add(-window), now, int(window/time.Hour))
	if err != nil {
		return 0, false
	}
	return fullIn(s.Points[name])
}

func fullIn(p []history.Point) (time.Duration, bool) {
	const day = 86_400_000
	if len(p) < 48 || p[len(p)-1].At-p[0].At < 3*day {
		return 0, false
	}
	// The middle of the steps is blind to jumps in both directions.
	type step struct{ v, ms float64 }
	var steps []step
	total := 0.0
	per := max(1, len(p)/48)
	for i := per; i < len(p); i += per {
		s := step{p[i].Avg - p[i-per].Avg, float64(p[i].At - p[i-per].At)}
		steps = append(steps, s)
	}
	rates := make([]float64, len(steps))
	for i, s := range steps {
		rates[i] = s.v / s.ms
	}
	sortFloats(rates)
	// The outer tenth on both sides is left out, the rest is averaged.
	cut := max(1, len(rates)/10)
	rates = rates[cut : len(rates)-cut]
	for _, r := range rates {
		total += r
	}
	r := total / float64(len(rates)) // percent for each millisecond
	if r*day < 0.02 {
		return 0, false
	}
	return time.Duration((100-p[len(p)-1].Avg)/r) * time.Millisecond, true
}
