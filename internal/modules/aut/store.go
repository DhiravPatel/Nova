package aut

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

var steps = []string{`
CREATE TABLE aut_schedules (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, owner TEXT NOT NULL, removed TEXT NOT NULL,
  next_at TEXT NOT NULL, data TEXT NOT NULL
) STRICT;
CREATE INDEX aut_schedules_owner ON aut_schedules(owner);
CREATE TABLE aut_runs (
  id TEXT PRIMARY KEY, schedule TEXT NOT NULL REFERENCES aut_schedules(id) ON DELETE CASCADE,
  planned TEXT NOT NULL, began TEXT NOT NULL, ended TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('planned','running','retrying','succeeded','failed','stopped','interrupted','skipped','missed')),
  ms INTEGER NOT NULL, slow INTEGER NOT NULL, data TEXT NOT NULL
) STRICT;
CREATE INDEX aut_runs_schedule ON aut_runs(schedule, planned);
CREATE INDEX aut_runs_planned ON aut_runs(planned);
CREATE INDEX aut_runs_open ON aut_runs(state) WHERE ended = '';
CREATE TABLE aut_known (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

// States of a run. Stopped was ended by a person, interrupted by the machine.
const (
	Planned     = "planned"
	Running     = "running"
	Retrying    = "retrying"
	Succeeded   = "succeeded"
	Failed      = "failed"
	Stopped     = "stopped"
	Interrupted = "interrupted"
	Skipped     = "skipped"
	Missed      = "missed"
)

// Attempt is one start of the work in a run.
type Attempt struct {
	Began string `json:"began"`
	Ended string `json:"ended,omitempty"`
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

// Run is the record of one execution (AUT-R1).
type Run struct {
	ID       string `json:"id"`
	Schedule string `json:"schedule"`
	State    string `json:"state"`
	Planned  string `json:"planned"`
	Began    string `json:"began,omitempty"`
	Ended    string `json:"ended,omitempty"`
	Ms       int64  `json:"ms"`
	Slow     bool   `json:"slow,omitempty"`
	// Account and Owner are the identity that it ran under. By is the person
	// who started it by hand.
	Account string `json:"account,omitempty"`
	Owner   string `json:"owner"`
	By      string `json:"by,omitempty"`
	ByName  string `json:"byName,omitempty"`
	// Counts: it stands for a planned one.
	Counts bool `json:"counts"`
	// Late: it makes up for times at which the server was off. Times says how
	// many such times one record stands for.
	Late     bool              `json:"late,omitempty"`
	Times    int               `json:"times,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	Attempts []Attempt         `json:"attempts"`
	Waits    string            `json:"waits,omitempty"` // for: overlap, room, load, retry
	Until    string            `json:"until,omitempty"` // the next attempt
	Code     int               `json:"code"`
	Error    *fault.Fault      `json:"error,omitempty"`
	CPUMs    int64             `json:"cpuMs"`
	Peak     int64             `json:"peak"`
	Size     int64             `json:"size"`
	Cut      bool              `json:"cut,omitempty"`
	// Left: programs of it had gone into the background and were ended.
	Left int      `json:"left,omitempty"`
	Last []string `json:"last"`
	// Gone: the output was removed, the numbers stay.
	Gone bool `json:"gone,omitempty"`
	// What it ran, kept so that a change during an attempt has no effect.
	draft *Draft
}

func (r *Run) over() bool { return r.Ended != "" }

type storedRun struct {
	Run
	Draft *Draft `json:"draft,omitempty"`
}

func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only own types
	}
	return string(b)
}

func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return strconv.Itoa(n) + " " + thing + "s"
}

func (m *Module) load(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT next_at, data FROM aut_schedules`)
	if err != nil {
		return err
	}
	defer rows.Close()
	all := map[string]*item{}
	for rows.Next() {
		var next, data string
		var s stored
		if err := rows.Scan(&next, &data); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &s); err != nil {
			return err
		}
		if s.Origin != nil {
			s.Origin.Text = s.Line
		}
		x := &item{s: s.Schedule}
		if x.rule, x.zone, err = times(s.When, s.Zone); err != nil {
			m.k.Log.Error("a schedule cannot be read and rests", "schedule", s.ID, "err", err)
			x.s.Paused = true
		}
		x.next = core.ParseTime(next)
		all[s.ID] = x
	}
	if err := rows.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all = all
	return nil
}

func at(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return core.FormatTime(t)
}

func write(s *Schedule) string {
	x := stored{Schedule: *s}
	if s.Origin != nil {
		x.Line = s.Origin.Text
	}
	return text(x)
}

func put(tx *sql.Tx, s *Schedule, next time.Time) error {
	_, err := tx.Exec(`INSERT INTO aut_schedules (id,project,owner,removed,next_at,data) VALUES (?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET project=excluded.project, owner=excluded.owner, removed=excluded.removed, next_at=excluded.next_at, data=excluded.data`,
		s.ID, s.Project, s.Owner, s.Removed, at(next), write(s))
	return err
}

func putRun(tx *sql.Tx, r *Run) error {
	x := storedRun{Run: *r}
	if !r.over() {
		x.Draft = r.draft
	}
	_, err := tx.Exec(`INSERT INTO aut_runs (id,schedule,planned,began,ended,state,ms,slow,data) VALUES (?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET began=excluded.began, ended=excluded.ended, state=excluded.state, ms=excluded.ms, slow=excluded.slow, data=excluded.data`,
		r.ID, r.Schedule, r.Planned, r.Began, r.Ended, r.State, r.Ms, r.Slow, text(x))
	return err
}

func (m *Module) saveRun(ctx context.Context, r *Run) error {
	return m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error { return putRun(tx, r) })
}

func (m *Module) runs(ctx context.Context, tail string, args ...any) ([]Run, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT data FROM aut_runs `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var b string
		var x storedRun
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(b), &x); err != nil {
			return nil, err
		}
		x.Run.draft = x.Draft
		if x.Last == nil {
			x.Last = []string{}
		}
		if x.Attempts == nil {
			x.Attempts = []Attempt{}
		}
		out = append(out, x.Run)
	}
	return out, rows.Err()
}

// numbers are the durations of the last good runs, the newest first.
func (m *Module) numbers(ctx context.Context, schedule string, n int) ([]int64, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT ms FROM aut_runs WHERE schedule=? AND state='succeeded' ORDER BY planned DESC LIMIT ?`, schedule, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var x int64
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (m *Module) known(ctx context.Context, key string) (v string, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT value FROM aut_known WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows { //nolint:errorlint // database/sql returns it as it is
		err = nil
	}
	return v, err
}

func (m *Module) note(ctx context.Context, key, value string) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO aut_known VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
