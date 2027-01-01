package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/redact"
)

// Audit writes the record of what people and NOVA did. The intention is
// written before an action and the result after it. Every row carries the
// fingerprint of the row before, so that a removed or changed row is noticed.
// The database refuses to change or delete rows. The kept time is applied by
// Remove in audit_chain.go, which leaves a sealed anchor behind.
type Audit struct {
	s   *Store
	key string // path of the master key, for the seal of the anchors

	mu    sync.Mutex
	queue []*auditWish
	busy  bool // somebody is writing; others wait and are written together

	open sync.Map // identities whose intention has no result yet

	silent atomic.Bool  // no network addresses in new rows (AUD-06)
	simple atomic.Int32 // 1: the file has the newest form; 2: it is an older copy
}

// auditWish is one row that waits for the disk. Its answer comes when the row
// is written safely, or tells the waiting one to write the next group.
type auditWish struct {
	e    AuditEntry
	done chan auditAnswer
}

type auditAnswer struct {
	err  error
	lead bool
}

// auditGroup is the largest number of rows in one group. It bounds the time
// that one entry waits for others.
const auditGroup = 256

var auditSteps = []string{`
CREATE TABLE audit (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL,            -- the same for intention and result
  phase TEXT NOT NULL CHECK (phase IN ('intent','done','refused','failed')),
  at TEXT NOT NULL,
  person TEXT NOT NULL, person_name TEXT NOT NULL, session TEXT NOT NULL, ip TEXT NOT NULL,
  action TEXT NOT NULL, feature TEXT NOT NULL, risk TEXT NOT NULL,
  object_kind TEXT NOT NULL, object_id TEXT NOT NULL, object_name TEXT NOT NULL, project TEXT NOT NULL,
  detail TEXT NOT NULL,
  prev TEXT NOT NULL, hash TEXT NOT NULL
) STRICT;
CREATE INDEX audit_at ON audit(at);
CREATE INDEX audit_id ON audit(id);
CREATE INDEX audit_person ON audit(person, seq);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
`, `
-- Two writers can never continue the same row, and nobody replaces one.
CREATE TRIGGER audit_chain BEFORE INSERT ON audit
WHEN NEW.prev IS NOT coalesce((SELECT hash FROM audit ORDER BY seq DESC LIMIT 1), '') OR EXISTS (SELECT 1 FROM audit WHERE seq = NEW.seq)
BEGIN SELECT RAISE(ABORT, 'the audit log went on meanwhile'); END;
-- What the kept time has removed: the last removed row, sealed with the master key.
CREATE TABLE audit_anchor (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, upto INTEGER NOT NULL, hash TEXT NOT NULL,
  count INTEGER NOT NULL,      -- all rows removed so far
  first_at TEXT NOT NULL, last_at TEXT NOT NULL, seal BLOB NOT NULL
) STRICT;
CREATE TRIGGER audit_anchor_no_update BEFORE UPDATE ON audit_anchor BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
CREATE TRIGGER audit_anchor_no_delete BEFORE DELETE ON audit_anchor BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
`, `
-- The history of one thing and of one project (AUD-03).
CREATE INDEX audit_object ON audit(object_kind, object_id, seq);
CREATE INDEX audit_project ON audit(project, seq) WHERE project <> '';
-- A random part of the fingerprint. It goes away together with the network
-- address, so that nobody can find the address again by trying all of them.
ALTER TABLE audit ADD COLUMN salt TEXT NOT NULL DEFAULT '';
-- Ranges of rows whose network addresses were shortened; see audit_shorten.go.
CREATE TABLE audit_shortened (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, first INTEGER NOT NULL, last INTEGER NOT NULL,
  level INTEGER NOT NULL, digest TEXT NOT NULL, seal BLOB NOT NULL
) STRICT;
CREATE INDEX audit_shortened_last ON audit_shortened(last);
CREATE TRIGGER audit_shortened_no_update BEFORE UPDATE ON audit_shortened BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
CREATE TRIGGER audit_shortened_no_delete BEFORE DELETE ON audit_shortened BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END;
`}

type AuditEntry struct {
	Seq        int64           `json:"seq"`
	ID         string          `json:"id"`
	Phase      string          `json:"phase"`
	At         string          `json:"at"`
	Person     string          `json:"person"`
	PersonName string          `json:"personName"`
	Session    string          `json:"session"`
	IP         string          `json:"ip"`
	Action     string          `json:"action"`
	Feature    string          `json:"feature"`
	Risk       string          `json:"risk"`
	Object     Object          `json:"object"`
	Detail     json.RawMessage `json:"detail"`
	Prev       string          `json:"-"`
	Hash       string          `json:"hash"`

	salt string
}

// digest covers every field in a fixed form.
func (e *AuditEntry) digest() string {
	l := []string{e.Prev, e.ID, e.Phase, e.At, e.Person, e.PersonName, e.Session, e.IP, e.Action, e.Feature,
		e.Risk, e.Object.Kind, e.Object.ID, e.Object.Name, e.Object.Project, string(e.Detail)}
	if e.salt != "" {
		l = append(l, e.salt)
	}
	b, _ := json.Marshal(l)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// write returns when the row is safely on the disk. Rows that arrive while
// another group is being written share the next flush.
func (a *Audit) write(_ context.Context, e AuditEntry, detail Data) error {
	b, err := cover(detail)
	if err != nil {
		return err
	}
	e.Detail, e.Object.Name = b, hide.Text(e.Object.Name)
	if a.silent.Load() {
		e.lessen(AddressNone)
	}
	if e.addressed() {
		e.salt = rand.Text()
	}
	if e.Phase == "intent" {
		a.open.Store(e.ID, true)
	}
	w := &auditWish{e: e, done: make(chan auditAnswer, 1)}
	a.mu.Lock()
	a.queue = append(a.queue, w)
	lead := !a.busy
	a.busy = true
	a.mu.Unlock()
	if !lead {
		r := <-w.done
		if !r.lead {
			return a.after(&w.e, r.err)
		}
	}
	a.mu.Lock()
	group := a.queue[:min(len(a.queue), auditGroup)]
	a.queue = a.queue[len(group):]
	a.mu.Unlock()
	// The first of the queue leads, so its own row is always in the group.
	errs := a.commit(group)
	for i, x := range group {
		if x != w {
			x.done <- auditAnswer{err: errs[i]}
		} else {
			err = errs[i]
		}
	}
	a.mu.Lock()
	if len(a.queue) > 0 {
		a.queue[0].done <- auditAnswer{lead: true}
	} else {
		a.busy = false
	}
	a.mu.Unlock()
	return a.after(&w.e, err)
}

func (a *Audit) after(e *AuditEntry, err error) error {
	if e.Phase != "intent" || err != nil {
		a.open.Delete(e.ID)
	}
	return err
}

// Open tells whether an action with this identity is being carried out now.
func (a *Audit) Open(id string) bool { _, ok := a.open.Load(id); return ok }

// commit writes a group in one transaction. If one row is refused, the others
// must not suffer: then every row is tried alone.
func (a *Audit) commit(group []*auditWish) []error {
	errs := make([]error, len(group))
	err := a.insert(group)
	if err != nil && len(group) > 1 {
		for i := range group {
			errs[i] = a.insert(group[i : i+1])
		}
		return errs
	}
	for i := range errs {
		errs[i] = err
	}
	return errs
}

func (a *Audit) insert(group []*auditWish) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// The transaction takes the right to write at its beginning, so another
	// process cannot come between the last row and the new ones.
	return a.s.Tx(ctx, func(tx *sql.Tx) error {
		prev := ""
		err := tx.QueryRow(`SELECT hash FROM audit ORDER BY seq DESC LIMIT 1`).Scan(&prev)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, w := range group {
			e := &w.e
			e.At, e.Prev = Now(), prev
			e.Hash = e.digest()
			prev = e.Hash
			if _, err = tx.Exec(`INSERT INTO audit (id,phase,at,person,person_name,session,ip,action,feature,risk,object_kind,object_id,object_name,project,detail,prev,hash,salt)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				e.ID, e.Phase, e.At, e.Person, e.PersonName, e.Session, e.IP, e.Action, e.Feature, e.Risk,
				e.Object.Kind, e.Object.ID, e.Object.Name, e.Object.Project, string(e.Detail), e.Prev, e.Hash, e.salt); err != nil {
				return err
			}
		}
		return nil
	})
}

// hide is the net below rule AUD-R3. Modules do not note secrets; if one does
// by mistake, a mark takes the place of the value.
var hide = redact.New(nil)

func cover(d Data) (json.RawMessage, error) {
	if len(d) == 0 {
		return json.RawMessage(`{}`), nil
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	v, changed := coverValue("", v)
	if !changed {
		return b, nil
	}
	return json.Marshal(v)
}

func coverValue(name string, v any) (out any, changed bool) {
	switch x := v.(type) {
	case string:
		if x != "" && name != "" && redact.SecretName(name) {
			return redact.Mark("value"), true
		}
		t := hide.Text(x)
		return t, t != x
	case []any:
		for i := range x {
			w, c := coverValue(name, x[i])
			x[i], changed = w, changed || c
		}
	case map[string]any:
		for k := range x {
			w, c := coverValue(k, x[k])
			x[k], changed = w, changed || c
		}
	}
	return v, changed
}

// System records something that NOVA did by itself.
func (a *Audit) System(ctx context.Context, action, feature string, o Object, d Data) error {
	return a.write(ctx, AuditEntry{ID: NewID(), Phase: "done", PersonName: "NOVA", Action: action, Feature: feature, Risk: Change.String(), Object: o}, d)
}

// Unknown closes an action that was cut off, after somebody has looked. The
// entry says honestly that the result is not known (AUD-01-E2).
func (a *Audit) Unknown(ctx context.Context, e AuditEntry) error {
	e.Phase = "failed"
	return a.write(ctx, e, Data{"error": "AUD-01-E2"})
}

const auditColumns = `seq,id,phase,at,person,person_name,session,ip,action,feature,risk,object_kind,object_id,object_name,project,detail,prev,hash,salt`

func scanAudit(r *sql.Rows) (e AuditEntry, err error) {
	var d string
	err = r.Scan(&e.Seq, &e.ID, &e.Phase, &e.At, &e.Person, &e.PersonName, &e.Session, &e.IP, &e.Action, &e.Feature, &e.Risk,
		&e.Object.Kind, &e.Object.ID, &e.Object.Name, &e.Object.Project, &d, &e.Prev, &e.Hash, &e.salt)
	e.Detail = json.RawMessage(d)
	return e, err
}

// Query returns rows for a condition that the AUD module builds with
// placeholders only.
func (a *Audit) Query(ctx context.Context, tail string, args ...any) ([]AuditEntry, error) {
	return a.query(ctx, a.s.Read(), tail, args...)
}

type rowsQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	rowQuery
}

// older tells whether this is a copy from a version without shortened rows.
func (a *Audit) older(ctx context.Context, q rowQuery) bool {
	if a.simple.Load() == 0 {
		var n int
		if q.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('audit') WHERE name='salt'`).Scan(&n) != nil {
			return false
		}
		a.simple.Store(int32(2 - min(n, 1))) //nolint:gosec // 1 or 2
	}
	return a.simple.Load() == 2
}

func (a *Audit) columns(ctx context.Context, q rowQuery) string {
	if a.older(ctx, q) {
		return strings.TrimSuffix(auditColumns, "salt") + "''"
	}
	return auditColumns
}

func (a *Audit) query(ctx context.Context, q rowsQuery, tail string, args ...any) ([]AuditEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+a.columns(ctx, q)+` FROM audit `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Verify walks through the chain and returns the first broken row, or 0.
// Examine tells more.
func (a *Audit) Verify(ctx context.Context) (broken int64, checked int, err error) {
	r, err := a.Examine(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	if len(r.Breaks) > 0 {
		return r.Breaks[0].Seq, r.Checked, nil
	}
	return 0, r.Checked, nil
}
