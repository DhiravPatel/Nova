package plans

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Values, not columns, hold what only this code reads.
var schema = []string{`
CREATE TABLE bkp_targets (
  id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, body TEXT NOT NULL, secret TEXT NOT NULL, person TEXT NOT NULL, added_at TEXT NOT NULL
) STRICT;
CREATE TABLE bkp_keys (
  id TEXT PRIMARY KEY, secret TEXT NOT NULL, words TEXT NOT NULL, object BLOB NOT NULL, password INTEGER NOT NULL,
  created_at TEXT NOT NULL, confirmed_at TEXT NOT NULL, tried_at TEXT NOT NULL, retired_at TEXT NOT NULL, why TEXT NOT NULL
) STRICT;
CREATE TABLE bkp_plans (
  id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, body TEXT NOT NULL, person TEXT NOT NULL,
  created_at TEXT NOT NULL, next_at TEXT NOT NULL, next_test TEXT NOT NULL, told_at TEXT NOT NULL
) STRICT;
CREATE TABLE bkp_copies (
  id TEXT PRIMARY KEY, plan TEXT NOT NULL, state TEXT NOT NULL, at TEXT NOT NULL, body TEXT NOT NULL
) STRICT;
CREATE INDEX bkp_copies_plan ON bkp_copies (plan, at);
CREATE TABLE bkp_held (
  copy TEXT NOT NULL REFERENCES bkp_copies(id) ON DELETE CASCADE, target TEXT NOT NULL, state TEXT NOT NULL, checked_at TEXT NOT NULL, error TEXT NOT NULL,
  PRIMARY KEY (copy, target)
) STRICT, WITHOUT ROWID;
CREATE TABLE bkp_tests (
  id TEXT PRIMARY KEY, plan TEXT NOT NULL, copy TEXT NOT NULL, at TEXT NOT NULL, body TEXT NOT NULL
) STRICT;
CREATE INDEX bkp_tests_plan ON bkp_tests (plan, at);
`}

// Target is a place for copies. Access data lie in SCR and only their identity here.
type Target struct {
	ID    string      `json:"id"`
	Name  string      `json:"name"`
	Place carry.Place `json:"place"` // without access data
	// Expires: the storage deletes objects by itself after this many days; 0 = never.
	Expires int         `json:"expires"`
	Look    *carry.Look `json:"look,omitempty"`
	LookAt  string      `json:"lookAt,omitempty"`
	Rating  Rating      `json:"rating"`
	AddedAt string      `json:"addedAt"`
	// Error of the last visit; empty after a good one.
	Error   *fault.Fault `json:"error,omitempty"`
	ErrorAt string       `json:"errorAt,omitempty"`
	Bytes   int64        `json:"bytes"`  // of NOVA's objects there
	Copies  int          `json:"copies"` // that can be restored from there

	secret string
	person string
}

func (t *Target) object() core.Object {
	return core.Object{Kind: "backup-target", ID: t.ID, Name: t.Name}
}

// Keep says which copies stay (BKP-06).
type Keep struct {
	Hourly  int `json:"hourly,omitempty"`
	Daily   int `json:"daily,omitempty"`
	Weekly  int `json:"weekly,omitempty"`
	Monthly int `json:"monthly,omitempty"`
	Yearly  int `json:"yearly,omitempty"`
	AtLeast int `json:"atLeast"`
}

// Folder is a chosen folder of an account.
type Folder struct {
	Account string        `json:"account"`
	Dir     safefs.Name   `json:"dir"`
	Skip    []safefs.Name `json:"skip,omitempty"`
	All     bool          `json:"all,omitempty"` // also what could be created again
}

// Plan is what, where to, when and how long (BKP-01).
type Plan struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Everything: all projects, also those that are created later.
	Everything bool     `json:"everything"`
	Projects   []string `json:"projects"`
	Folders    []Folder `json:"folders"`
	// Databases without a project. Those of a project belong to it.
	Databases []string `json:"databases"`
	Records   bool     `json:"records"` // NOVA's own records and the key of its secrets
	Targets   []string `json:"targets"`
	// Every: hour, day or week. At: minutes after midnight in the time of the
	// server. Weekday: 0 = Sunday.
	Every   string `json:"every"`
	At      int    `json:"at"`
	Weekday int    `json:"weekday"`
	Keep    Keep   `json:"keep"`
	// Test: week, month, quarter or never.
	Test    string `json:"test"`
	Missing int    `json:"missing"` // hours after which a missing copy is reported
	Unusual int    `json:"unusual"` // percent
	Paused  bool   `json:"paused"`

	Person    string `json:"-"`
	CreatedAt string `json:"createdAt"`
	NextAt    string `json:"nextAt"`
	NextTest  string `json:"nextTest"`
	toldAt    string
}

func (p *Plan) object() core.Object { return core.Object{Kind: "backup-plan", ID: p.ID, Name: p.Name} }

// States of a copy (specification 6.7).
const (
	running  = "running"
	complete = "complete"
	tested   = "tested"
	damaged  = "damaged"
	removed  = "removed"
)

// allowed changes. Locked is no state here but a date, since a locked copy can
// be tested, too.
var allowed = map[[2]string]bool{
	{running, complete}: true, {running, damaged}: true, {complete, tested}: true, {complete, damaged}: true, {tested, damaged}: true, {tested, tested}: true,
	{complete, removed}: true, {tested, removed}: true, {damaged, removed}: true,
}

// Part of a copy, for lists.
type Part struct {
	Kind    string      `json:"kind"` // project, folder, records, database
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Dir     safefs.Name `json:"dir,omitempty"`
	Account string      `json:"account,omitempty"`
	Files   int         `json:"files"`
	Bytes   int64       `json:"bytes"`
	New     int64       `json:"new"`
	// Changed files kept changing while they were copied; Failed are not in the copy.
	Changed   int          `json:"changed"`
	Failed    int          `json:"failed"`
	Databases int          `json:"databases"`
	Error     *fault.Fault `json:"error,omitempty"` // the whole part is missing
	// Of a database with a server of its own.
	Version string `json:"version,omitempty"`
	Project string `json:"project,omitempty"`
}

// Held says how a copy lies at a target.
type Held struct {
	Target    string `json:"target"`
	State     string `json:"state"` // there, absent, gone, kept
	CheckedAt string `json:"checkedAt,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Copy is one run and what came of it.
type Copy struct {
	ID    string `json:"id"`
	Name  string `json:"name"` // the moment in the time of the server; it is what a person confirms
	Plan  string `json:"plan,omitempty"`
	State string `json:"state"`
	At    string `json:"at"`
	Ended string `json:"ended,omitempty"`
	Why   string `json:"why"` // schedule, person, before, failed-test
	Note  string `json:"note,omitempty"`
	// Until: this copy has its own keeping time.
	Until string `json:"until,omitempty"`
	// Protect: a person, or NOVA after an attack, wants it to stay, and why.
	Protect string       `json:"protect,omitempty"`
	Parts   []Part       `json:"parts"`
	Files   int          `json:"files"`
	Raw     int64        `json:"raw"`
	New     int64        `json:"new"`
	Known   int          `json:"known"`   // files that the copy before had, too
	Changed int          `json:"changed"` // of these, how many have another content
	Unusual string       `json:"unusual,omitempty"`
	Seen    bool         `json:"seen,omitempty"` // a person says that this was expected
	Error   *fault.Fault `json:"error,omitempty"`
	Tested  string       `json:"tested,omitempty"`
	Held    []Held       `json:"held"`

	key    string
	person string
}

type copyBody struct {
	Copy
	Key    string `json:"key"`
	Person string `json:"person"`
}

func (c *Copy) object() core.Object {
	return core.Object{Kind: "backup-copy", ID: c.ID, Name: c.name()}
}

// name is what a person confirms: the time of the copy.
func (c *Copy) name() string { return core.ParseTime(c.At).Local().Format("2006-01-02 15:04") }

func (c *Copy) good() bool { return c.State == complete || c.State == tested }

func (c *Copy) at(target string) *Held {
	for i := range c.Held {
		if c.Held[i].Target == target {
			return &c.Held[i]
		}
	}
	return nil
}

func (m *Module) targets(ctx context.Context, where string, args ...any) ([]*Target, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name, body, secret, person, added_at FROM bkp_targets `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Target{}
	for rows.Next() {
		t := &Target{}
		var id, name, body, at string
		if err := rows.Scan(&id, &name, &body, &t.secret, &t.person, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), t); err != nil {
			return nil, err
		}
		t.ID, t.Name, t.AddedAt = id, name, at
		out = append(out, t)
	}
	return out, rows.Err()
}

func (m *Module) target(ctx context.Context, id string) (*Target, error) {
	l, err := m.targets(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

func (m *Module) saveTarget(ctx context.Context, t *Target) error {
	x := *t
	x.Bytes, x.Copies = 0, 0
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO bkp_targets VALUES (?1,?2,?3,?4,?5,?6) ON CONFLICT (id) DO UPDATE SET name=?2, body=?3, secret=?4`, t.ID, t.Name, string(b), t.secret, t.person, t.AddedAt)
	return err
}

func (m *Module) plans(ctx context.Context, where string, args ...any) ([]*Plan, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name, body, person, created_at, next_at, next_test, told_at FROM bkp_plans `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Plan{}
	for rows.Next() {
		p := &Plan{}
		var id, name, body, created, next, test string
		if err := rows.Scan(&id, &name, &body, &p.Person, &created, &next, &test, &p.toldAt); err != nil {
			return nil, err
		}
		p.Databases = []string{} // plans from before know none
		if err := json.Unmarshal([]byte(body), p); err != nil {
			return nil, err
		}
		p.ID, p.Name, p.CreatedAt, p.NextAt, p.NextTest = id, name, created, next, test
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Module) plan(ctx context.Context, id string) (*Plan, error) {
	l, err := m.plans(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

func (m *Module) savePlan(ctx context.Context, p *Plan) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO bkp_plans VALUES (?1,?2,?3,?4,?5,?6,?7,?8) ON CONFLICT (id) DO UPDATE SET name=?2, body=?3, next_at=?6, next_test=?7, told_at=?8`,
		p.ID, p.Name, string(b), p.Person, p.CreatedAt, p.NextAt, p.NextTest, p.toldAt)
	return err
}

// The next functions write only what NOVA decides by itself, so that they never undo a
// change that a person makes to the plan at the same moment.
// Runs, tests and the clock work at the same time: each writes only its own
// column, or one would put back what the other has just decided.
func (m *Module) saveNext(ctx context.Context, p *Plan) error {
	return m.exec(ctx, `UPDATE bkp_plans SET next_at=? WHERE id=?`, p.NextAt, p.ID)
}

func (m *Module) saveNextTest(ctx context.Context, p *Plan) error {
	return m.exec(ctx, `UPDATE bkp_plans SET next_test=? WHERE id=?`, p.NextTest, p.ID)
}

func (m *Module) copies(ctx context.Context, where string, args ...any) ([]*Copy, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT c.id, c.state, c.body, coalesce((SELECT json_group_array(json_object('target',h.target,'state',h.state,'checkedAt',h.checked_at,'error',h.error)) FROM bkp_held h WHERE h.copy=c.id),'[]') FROM bkp_copies c `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Copy{}
	for rows.Next() {
		var id, state, body, held string
		if err := rows.Scan(&id, &state, &body, &held); err != nil {
			return nil, err
		}
		var b copyBody
		if err := errors.Join(json.Unmarshal([]byte(body), &b), json.Unmarshal([]byte(held), &b.Held)); err != nil {
			return nil, err
		}
		c := b.Copy
		c.ID, c.State, c.key, c.person = id, state, b.Key, b.Person
		c.Name = c.name()
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (m *Module) copyOf(ctx context.Context, id string) (*Copy, error) {
	l, err := m.copies(ctx, `WHERE c.id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

// saveCopy writes everything but the state.
func (m *Module) saveCopy(ctx context.Context, c *Copy) error {
	b, err := json.Marshal(copyBody{*c, c.key, c.person})
	if err != nil {
		return err
	}
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO bkp_copies VALUES (?1,?2,?3,?4,?5) ON CONFLICT (id) DO UPDATE SET body=?5`, c.ID, c.Plan, c.State, c.At, string(b)); err != nil {
			return err
		}
		for _, h := range c.Held {
			if _, err := tx.Exec(`INSERT INTO bkp_held VALUES (?1,?2,?3,?4,?5) ON CONFLICT DO UPDATE SET state=?3, checked_at=?4, error=?5`, c.ID, h.Target, h.State, h.CheckedAt, h.Error); err != nil {
				return err
			}
		}
		return nil
	})
}

// become changes the state of a copy; what the life cycle does not know is refused.
func (m *Module) become(ctx context.Context, c *Copy, to string) error {
	if !allowed[[2]string{c.State, to}] {
		return fault.New(409, "BKP-STATE", "This copy cannot become “"+to+"” now.", "Look at the list again.")
	}
	r, err := m.k.Records.Exec(ctx, `UPDATE bkp_copies SET state=? WHERE id=? AND state=?`, to, c.ID, c.State)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fault.New(409, "BKP-STATE", "This copy has changed meanwhile.", "Look at the list again.")
	}
	c.State = to
	return nil
}

// Test is a trial restoration (BKP-11).
type Test struct {
	ID     string `json:"id"`
	Plan   string `json:"plan"`
	Copy   string `json:"copy"`
	Target string `json:"target"`
	At     string `json:"at"`
	Ended  string `json:"ended"`
	OK     bool   `json:"ok"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	// Checks in words that the interface knows.
	Checks []Check      `json:"checks"`
	Error  *fault.Fault `json:"error,omitempty"`
	CopyAt string       `json:"copyAt"`
}

// Check is one thing that was looked at.
type Check struct {
	Part string `json:"part"`
	What string `json:"what"` // files, database, records
	Name string `json:"name,omitempty"`
	OK   bool   `json:"ok"`
	N    int64  `json:"n"` // files, or rows
	Why  string `json:"why,omitempty"`
}

func (m *Module) tests(ctx context.Context, where string, args ...any) ([]Test, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT body FROM bkp_tests `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Test{}
	for rows.Next() {
		var b string
		var t Test
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(b), &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return core.FormatTime(t)
}
