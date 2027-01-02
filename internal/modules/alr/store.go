package alr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

var steps = []string{`
CREATE TABLE alr_alert (
  id TEXT PRIMARY KEY, rule TEXT NOT NULL, state TEXT NOT NULL CHECK (state IN ('open','taken','postponed','resolved','closed')),
  severity TEXT NOT NULL, opened_at TEXT NOT NULL, resolved_at TEXT NOT NULL, told_at TEXT NOT NULL, postponed_at_value REAL NOT NULL, info TEXT NOT NULL
) STRICT;
CREATE INDEX alr_alert_state ON alr_alert(state, opened_at);
CREATE TABLE alr_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT, alert TEXT NOT NULL REFERENCES alr_alert(id) ON DELETE CASCADE, at TEXT NOT NULL,
  before TEXT NOT NULL, after TEXT NOT NULL, person TEXT NOT NULL, note TEXT NOT NULL
) STRICT;
CREATE INDEX alr_history_alert ON alr_history(alert, id);
CREATE TABLE alr_rule (id TEXT PRIMARY KEY, off INTEGER NOT NULL, threshold REAL NOT NULL, changed_at TEXT NOT NULL, changed_by TEXT NOT NULL) STRICT;
CREATE TABLE alr_channel (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, severity TEXT NOT NULL CHECK (severity IN ('notice','warning','critical')),
  config TEXT NOT NULL, secret BLOB NOT NULL, person TEXT NOT NULL, created_at TEXT NOT NULL,
  proven_at TEXT NOT NULL, code TEXT NOT NULL, tested_at TEXT NOT NULL, good_at TEXT NOT NULL, bad_at TEXT NOT NULL, reason TEXT NOT NULL, removed_at TEXT NOT NULL
) STRICT;
CREATE TABLE alr_delivery (
  id TEXT PRIMARY KEY, channel TEXT NOT NULL REFERENCES alr_channel(id) ON DELETE CASCADE, at TEXT NOT NULL, kind TEXT NOT NULL,
  severity TEXT NOT NULL, state TEXT NOT NULL CHECK (state IN ('waiting','sent','failed','combined')), title TEXT NOT NULL, message TEXT NOT NULL,
  attempts INTEGER NOT NULL, next_at TEXT NOT NULL, sent_at TEXT NOT NULL, error TEXT NOT NULL
) STRICT;
CREATE INDEX alr_delivery_channel ON alr_delivery(channel, at);
CREATE INDEX alr_delivery_waiting ON alr_delivery(next_at) WHERE state = 'waiting';
CREATE TABLE alr_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
`, `
CREATE TABLE alr_own (
  id TEXT NOT NULL, version INTEGER NOT NULL, info TEXT NOT NULL, at TEXT NOT NULL, by TEXT NOT NULL, removed INTEGER NOT NULL,
  PRIMARY KEY (id, version)
) STRICT, WITHOUT ROWID;
CREATE TABLE alr_window (id TEXT PRIMARY KEY, info TEXT NOT NULL, ends_at TEXT NOT NULL) STRICT;
CREATE INDEX alr_window_end ON alr_window(ends_at);
CREATE INDEX alr_alert_rule ON alr_alert(rule, opened_at);
`}

func (m *Module) save(ctx context.Context, a *Alert) {
	a.saved = m.now()
	b, _ := json.Marshal(a)
	_, err := m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO alr_alert VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, severity=excluded.severity, resolved_at=excluded.resolved_at, told_at=excluded.told_at, postponed_at_value=excluded.postponed_at_value, info=excluded.info`,
		a.ID, a.Rule, a.State, a.Severity, a.Opened, a.Resolved, a.Told, a.postponedA, string(b))
	if err != nil {
		m.k.Log.Error("alert was not stored", "err", err)
	}
}

func (m *Module) write(ctx context.Context, a *Alert, before, after, person, note string) {
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO alr_history (alert,at,before,after,person,note) VALUES (?,?,?,?,?,?)`,
		a.ID, core.FormatTime(m.now()), before, after, person, note); err != nil {
		m.k.Log.Error("history of an alert was not stored", "err", err)
	}
}

func (m *Module) alerts(ctx context.Context, where string, args ...any) ([]*Alert, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT info,told_at,postponed_at_value FROM alr_alert `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Alert{}
	for rows.Next() {
		var s string
		var a Alert
		if err := rows.Scan(&s, &a.Told, &a.postponedA); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(s), &a); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// load continues after a restart: open alerts stay open, and conditions
// without a measurement are held again.
func (m *Module) load(ctx context.Context) error {
	l, err := m.alerts(ctx, `WHERE state IN ('open','taken','postponed') OR state='resolved' AND resolved_at > ?1
		OR state='closed' AND (json_extract(info,'$.causeLeft')=1 OR json_extract(info,'$.closed') > ?1) ORDER BY opened_at`, core.FormatTime(m.now().Add(-returns)))
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := errors.Join(m.loadOwn(ctx), m.loadWindows(ctx), m.loadLife(ctx)); err != nil {
		return err
	}
	if s := m.meta(ctx, "floods"); s != "" {
		_ = json.Unmarshal([]byte(s), &m.floods)
	}
	for _, a := range l {
		r := m.rule(a.Rule)
		if r == nil {
			continue
		}
		m.live[a.key()] = a
		if len(a.Untold) > 0 { // it ended before the channels were told
			m.groupAt = m.now()
			for _, what := range a.Untold {
				m.group = append(m.group, told{*a, what})
			}
		}
		if (a.active() || a.CauseLeft) && r.Unit != "percent" && r.ID != noAnswer && r.ID != burst && a.Many == 0 && (r.Own == nil || r.Own.Condition == onEvent) {
			m.held[a.key()] = &held{Condition: Condition{Rule: a.Rule, Object: a.Object, Value: a.Value, Detail: a.Detail, count: a.Count, need: a.Need}, last: core.ParseTime(a.Told)}
		}
	}
	return m.loadRules(ctx)
}

type override struct {
	off       bool
	threshold float64
}

func (m *Module) loadRules(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,off,threshold FROM alr_rule`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m.over = map[string]override{}
	for rows.Next() {
		var id string
		var o override
		if err := rows.Scan(&id, &o.off, &o.threshold); err != nil {
			return err
		}
		m.over[id] = o
	}
	return rows.Err()
}

func (m *Module) meta(ctx context.Context, key string) (v string) {
	_ = m.k.DB().QueryRowContext(ctx, `SELECT value FROM alr_meta WHERE key=?`, key).Scan(&v)
	return v
}

func (m *Module) setMeta(ctx context.Context, key, v string) {
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO alr_meta VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, v); err != nil {
		m.k.Log.Warn("note was not stored", "err", err)
	}
}

// clean closes what was resolved a day ago and forgets what is very old.
func (m *Module) clean(ctx context.Context) {
	now := m.now()
	l, err := m.alerts(ctx, `WHERE state='resolved' AND resolved_at < ?`, core.FormatTime(now.Add(-closes)))
	if err == nil {
		m.mu.Lock()
		for _, a := range l {
			a.Closed = core.FormatTime(now)
			_ = m.change(ctx, a, Closed, "", "One day has passed.")
		}
		m.mu.Unlock()
		err = m.k.Tx(ctx, func(tx *sql.Tx) error {
			for q, t := range map[string]time.Duration{
				`DELETE FROM alr_alert WHERE state='closed' AND opened_at < ?`:    keep,
				`DELETE FROM alr_delivery WHERE state<>'waiting' AND at < ?`:      90 * 24 * time.Hour,
				`DELETE FROM alr_channel WHERE removed_at<>'' AND removed_at < ?`: 24 * time.Hour,
			} {
				if _, err := tx.Exec(q, core.FormatTime(now.Add(-t))); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil && ctx.Err() == nil {
		m.k.Log.Warn("alerts were not cleaned", "err", err)
	}
}
