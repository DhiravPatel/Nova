package dep

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

var steps = []string{`
CREATE TABLE dep_apps (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, name TEXT NOT NULL COLLATE NOCASE, spec TEXT NOT NULL, created_at TEXT NOT NULL,
  UNIQUE (project, name)
) STRICT, WITHOUT ROWID;
CREATE TABLE dep_envs (
  app TEXT NOT NULL REFERENCES dep_apps(id) ON DELETE CASCADE, name TEXT NOT NULL, pos INTEGER NOT NULL, spec TEXT NOT NULL,
  PRIMARY KEY (app, name)
) STRICT, WITHOUT ROWID;
CREATE TABLE dep_releases (
  id TEXT PRIMARY KEY, app TEXT NOT NULL, commit_id TEXT NOT NULL, state TEXT NOT NULL, created_at TEXT NOT NULL, spec TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX dep_releases_app ON dep_releases (app, created_at);
CREATE TABLE dep_places (
  app TEXT NOT NULL REFERENCES dep_apps(id) ON DELETE CASCADE, env TEXT NOT NULL, release TEXT NOT NULL REFERENCES dep_releases(id),
  state TEXT NOT NULL CHECK (state IN ('checking','live','standby')), port INTEGER NOT NULL, settings TEXT NOT NULL, since TEXT NOT NULL,
  PRIMARY KEY (app, env, release)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX dep_one_live ON dep_places (app, env) WHERE state='live';
CREATE UNIQUE INDEX dep_one_port ON dep_places (port) WHERE port>0;
CREATE TABLE dep_runs (
  id TEXT PRIMARY KEY, app TEXT NOT NULL, env TEXT NOT NULL, release TEXT NOT NULL, kind TEXT NOT NULL, state TEXT NOT NULL, person TEXT NOT NULL,
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL, spec TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX dep_runs_app ON dep_runs (app, started_at);
CREATE UNIQUE INDEX dep_one_run ON dep_runs (app, env) WHERE state='running' AND kind<>'trial';
`}

func (m *Module) load(ctx context.Context) error {
	apps := map[string]*App{}
	if err := m.rows(ctx, `SELECT id, spec FROM dep_apps`, nil, func(scan func(...any) error) error {
		var id, spec string
		a := &App{}
		if err := errors.Join(scan(&id, &spec), json.Unmarshal([]byte(spec), a)); err != nil {
			return err
		}
		if a.Host != nil {
			a.Host.Kept = a.HostKept
		}
		apps[id] = a
		return nil
	}); err != nil {
		return err
	}
	if err := m.rows(ctx, `SELECT app, spec FROM dep_envs ORDER BY pos, name`, nil, func(scan func(...any) error) error {
		var id, spec string
		var e Env
		if err := errors.Join(scan(&id, &spec), json.Unmarshal([]byte(spec), &e)); err != nil {
			return err
		}
		if a := apps[id]; a != nil {
			a.Envs = append(a.Envs, e)
		}
		return nil
	}); err != nil {
		return err
	}
	places := map[string][]Place{}
	if err := m.rows(ctx, `SELECT app, env, release, state, port, settings, since FROM dep_places`, nil, func(scan func(...any) error) error {
		var p Place
		var set string
		if err := scan(&p.App, &p.Env, &p.Release, &p.State, &p.Port, &set, &p.Since); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(set), &p.Settings); err != nil {
			return err
		}
		places[placeKey(p.App, p.Env)] = append(places[placeKey(p.App, p.Env)], p)
		return nil
	}); err != nil {
		return err
	}
	m.mu.Lock()
	m.apps, m.places = apps, places
	m.mu.Unlock()
	return nil
}

func (m *Module) rows(ctx context.Context, q string, args []any, fn func(scan func(...any) error) error) error {
	rows, err := m.k.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// change writes records and then reads memory anew, so that both are the same.
func (m *Module) change(ctx context.Context, fn func(tx *sql.Tx) error) error {
	ctx = context.WithoutCancel(ctx)
	m.wmu.Lock()
	defer m.wmu.Unlock()
	if err := m.k.Tx(ctx, fn); err != nil {
		return err
	}
	if err := m.load(ctx); err != nil {
		return err
	}
	m.tell()
	return nil
}

// edit changes the description of an application under the lock of all
// changes, so that two edits cannot overwrite each other.
func (m *Module) edit(ctx context.Context, id string, fn func(a *App) error) (*App, error) {
	var out *App
	err := m.change(ctx, func(tx *sql.Tx) error {
		a := m.get(id) // memory is as new as the records while wmu is held
		if a == nil {
			return fault.NotFound()
		}
		if err := fn(a); err != nil {
			return err
		}
		if err := a.check(); err != nil {
			return err
		}
		for i := range a.Envs {
			if err := a.Envs[i].check(); err != nil {
				return err
			}
		}
		out = a
		return putApp(tx, a)
	})
	return out, err
}

func (m *Module) editEnv(ctx context.Context, id, env string, fn func(e *Env) error) (*App, error) {
	return m.edit(ctx, id, func(a *App) error {
		e := a.env(env)
		if e == nil {
			return fault.NotFound()
		}
		return fn(e)
	})
}

func putApp(tx *sql.Tx, a *App) error {
	a.HostKept = ""
	if a.Host != nil {
		a.HostKept = a.Host.Kept
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO dep_apps VALUES (?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET name=excluded.name, spec=excluded.spec`, a.ID, a.Project, a.Name, string(b), a.CreatedAt); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fault.New(409, "DEP-NAME-TAKEN", "This project already has an application called “"+a.Name+"”.", "Choose another name.")
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM dep_envs WHERE app=?`, a.ID); err != nil {
		return err
	}
	for i, e := range a.Envs {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO dep_envs VALUES (?,?,?,?)`, a.ID, e.Name, i, string(b)); err != nil {
			return err
		}
	}
	return nil
}

// ---- releases ----------------------------------------------------------------------

func putRelease(tx *sql.Tx, r *Release) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO dep_releases VALUES (?,?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET state=excluded.state, spec=excluded.spec`, r.ID, r.App, r.Commit, r.State, r.CreatedAt, string(b))
	return err
}

func (m *Module) releases(ctx context.Context, tail string, args ...any) ([]*Release, error) {
	out := []*Release{}
	err := m.rows(ctx, `SELECT state, spec FROM dep_releases `+tail, args, func(scan func(...any) error) error {
		var state, spec string
		r := &Release{}
		if err := errors.Join(scan(&state, &spec), json.Unmarshal([]byte(spec), r)); err != nil {
			return err
		}
		r.State = state
		out = append(out, r)
		return nil
	})
	return out, err
}

func (m *Module) release(ctx context.Context, id string) (*Release, error) {
	l, err := m.releases(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

func (m *Module) saveRelease(ctx context.Context, r *Release) error {
	return m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error { return putRelease(tx, r) })
}

// stateIn is the state of a release as people see it: where it is live or
// waits says more than that it is stored.
func (m *Module) stateIn(r *Release, env string) string {
	if r.State != stored {
		return r.State
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	best := stored
	for _, l := range m.places {
		for _, p := range l {
			if p.Release != r.ID || env != "" && p.Env != env {
				continue
			}
			if p.State == live || best == stored || p.State == standby && best == checking {
				best = p.State
			}
		}
	}
	return best
}

// ---- runs ------------------------------------------------------------------------------

func putRun(tx *sql.Tx, r *Run) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO dep_runs VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET release=excluded.release, state=excluded.state, ended_at=excluded.ended_at, spec=excluded.spec`,
		r.ID, r.App, r.Env, r.Release, r.Kind, r.State, r.PersonID, r.StartedAt, r.EndedAt, string(b))
	return err
}

func (m *Module) saveRun(ctx context.Context, r *Run) error {
	err := m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error { return putRun(tx, r) })
	m.mu.Lock()
	if r.over() {
		delete(m.runs, r.ID)
	} else {
		m.runs[r.ID] = r.clone()
	}
	m.mu.Unlock()
	m.tell()
	return err
}

func (m *Module) runsWhere(ctx context.Context, tail string, args ...any) ([]*Run, error) {
	out := []*Run{}
	err := m.rows(ctx, `SELECT spec FROM dep_runs `+tail, args, func(scan func(...any) error) error {
		var spec string
		r := &Run{}
		if err := errors.Join(scan(&spec), json.Unmarshal([]byte(spec), r)); err != nil {
			return err
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

func (m *Module) run(ctx context.Context, id string) (*Run, error) {
	m.mu.RLock()
	r := m.runs[id]
	m.mu.RUnlock()
	if r != nil {
		return r.clone(), nil
	}
	l, err := m.runsWhere(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

// running is the run that is under way in an environment, or nil.
func (m *Module) running(app, env string) *Run {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.runs {
		if r.App == app && r.Env == env && (r.State == runRunning || r.State == runWaiting) && r.Kind != kindTrial {
			return r.clone()
		}
	}
	return nil
}

func (m *Module) watchingRun(app, env string) *Run {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.runs {
		if r.App == app && r.Env == env && r.State == runWatching {
			return r.clone()
		}
	}
	return nil
}
