package prj

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

var steps = []string{`
CREATE TABLE prj_projects (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, dir TEXT NOT NULL UNIQUE, account TEXT NOT NULL, person TEXT NOT NULL,
  source TEXT NOT NULL, origin TEXT NOT NULL, language TEXT NOT NULL, framework TEXT NOT NULL,
  state TEXT NOT NULL, missing TEXT NOT NULL, trusted INTEGER NOT NULL, read_only INTEGER NOT NULL, autostart INTEGER NOT NULL,
  decided INTEGER NOT NULL, started_by TEXT NOT NULL, created_at TEXT NOT NULL, active_at TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE prj_parts (
  project TEXT NOT NULL REFERENCES prj_projects(id) ON DELETE CASCADE, id TEXT NOT NULL, pos INTEGER NOT NULL, spec TEXT NOT NULL,
  wanted INTEGER NOT NULL, real_port INTEGER NOT NULL,
  PRIMARY KEY (project, id)
) STRICT, WITHOUT ROWID;
CREATE TABLE prj_ports (
  port INTEGER PRIMARY KEY, project TEXT NOT NULL REFERENCES prj_projects(id) ON DELETE CASCADE, part TEXT NOT NULL,
  UNIQUE (project, part)
) STRICT;
`, `
CREATE TABLE prj_variables (
  project TEXT NOT NULL REFERENCES prj_projects(id) ON DELETE CASCADE, env TEXT NOT NULL, name TEXT NOT NULL, n INTEGER NOT NULL,
  value TEXT NOT NULL, gone INTEGER NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL,
  PRIMARY KEY (project, env, name, n)
) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE prj_ready (
  project TEXT NOT NULL REFERENCES prj_projects(id) ON DELETE CASCADE, point TEXT NOT NULL, -- '' is the level
  said TEXT NOT NULL, note TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (project, point)
) STRICT, WITHOUT ROWID;
CREATE TABLE prj_ready_before (project TEXT PRIMARY KEY REFERENCES prj_projects(id) ON DELETE CASCADE, points TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE prj_rest (
  project TEXT PRIMARY KEY REFERENCES prj_projects(id) ON DELETE CASCADE, at TEXT NOT NULL, by_name TEXT NOT NULL,
  address TEXT NOT NULL, copy TEXT NOT NULL, apps TEXT NOT NULL
) STRICT, WITHOUT ROWID;
`}

// States of the life cycle (specification 6.7).
const (
	creating   = "creating"
	incomplete = "incomplete"
	ready      = "ready"
	running    = "running"
	degraded   = "degraded"
	archived   = "archived" // put to rest (PRJ-11)
)

// Every change that is not here is refused. Two are needed beyond the
// specification: a degraded project can be stopped, and a project that was
// never completed can be deleted (that removes the record, see remove).
var allowed = map[[2]string]bool{
	{creating, ready}: true, {creating, incomplete}: true, {incomplete, ready}: true,
	{ready, running}: true, {ready, degraded}: true, {running, degraded}: true, {degraded, running}: true, {running, ready}: true, {degraded, ready}: true,
	{ready, archived}: true, {archived, ready}: true,
}

// Part is one program of a project with its port and its present state.
type Part struct {
	prj.Part
	Number int        `json:"number,omitempty"` // the reserved port
	Real   int        `json:"real,omitempty"`   // where it really listens, if that differs
	Wanted bool       `json:"wanted"`           // was started and not stopped
	Now    *prj.State `json:"now,omitempty"`
}

// Project is a record as it lies in memory.
type Project struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Dir       safefs.Name `json:"dir"`
	Account   string      `json:"account"`
	Person    string      `json:"person"`
	Source    string      `json:"source"` // template, folder, repository, archive
	Origin    string      `json:"origin"` // name of the template, or address
	Language  string      `json:"language"`
	Framework string      `json:"framework"`
	State     string      `json:"state"`
	// Missing names what stands before the first start: files, choice, trust,
	// runtime, dependencies, variables, answer.
	Missing   string `json:"missing,omitempty"`
	Trusted   bool   `json:"trusted"`
	ReadOnly  bool   `json:"readOnly"`
	AutoStart bool   `json:"autoStart"`
	Decided   bool   `json:"decided"` // the person has corrected the detected values
	StartedBy string `json:"startedBy,omitempty"`
	CreatedAt string `json:"createdAt"`
	ActiveAt  string `json:"activeAt"`
	Parts     []Part `json:"parts"`
}

func (p *Project) object() core.Object {
	return core.Object{Kind: "project", ID: p.ID, Name: p.Name, Project: p.ID}
}

func (p *Project) clone() *Project {
	q := *p
	q.Parts = slices.Clone(p.Parts)
	return &q
}

func (p *Project) part(id string) *Part {
	for i := range p.Parts {
		if p.Parts[i].ID == id {
			return &p.Parts[i]
		}
	}
	return nil
}

func (p *Project) live() bool {
	return slices.ContainsFunc(p.Parts, func(x Part) bool { return x.Now != nil && x.Now.Running() })
}

// load reads all records into memory. Everything that others ask often (names
// for the monitor, ports for the previews) is answered from there.
func (m *Module) load(ctx context.Context) error {
	all := map[string]*Project{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,name,dir,account,person,source,origin,language,framework,state,missing,trusted,read_only,autostart,decided,started_by,created_at,active_at FROM prj_projects`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		p := &Project{Parts: []Part{}}
		var dir string
		if err := rows.Scan(&p.ID, &p.Name, &dir, &p.Account, &p.Person, &p.Source, &p.Origin, &p.Language, &p.Framework, &p.State, &p.Missing, &p.Trusted, &p.ReadOnly, &p.AutoStart, &p.Decided, &p.StartedBy, &p.CreatedAt, &p.ActiveAt); err != nil {
			return err
		}
		if p.Dir, err = safefs.FromWire(dir); err != nil {
			return err
		}
		all[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		return err
	}
	parts, err := m.k.DB().QueryContext(ctx, `SELECT a.project, a.spec, a.wanted, a.real_port, COALESCE(b.port, 0) FROM prj_parts a LEFT JOIN prj_ports b ON b.project=a.project AND b.part=a.id ORDER BY a.project, a.pos`)
	if err != nil {
		return err
	}
	defer parts.Close()
	for parts.Next() {
		var id, spec string
		var x Part
		if err := parts.Scan(&id, &spec, &x.Wanted, &x.Real, &x.Number); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(spec), &x.Part); err != nil {
			return err
		}
		if p := all[id]; p != nil {
			p.Parts = append(p.Parts, x)
		}
	}
	if err := parts.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range all {
		if old := m.all[id]; old != nil {
			for i := range p.Parts {
				if o := old.part(p.Parts[i].ID); o != nil {
					p.Parts[i].Now = o.Now
				}
			}
		}
	}
	m.all = all
	return nil
}

// change writes to the records, reads them again and tells the watchers.
func (m *Module) change(ctx context.Context, fn func(*sql.Tx) error) error {
	ctx = context.WithoutCancel(ctx)
	m.write.Lock()
	defer m.write.Unlock()
	if err := m.k.Tx(ctx, fn); err != nil {
		return err
	}
	if err := m.load(ctx); err != nil {
		return err
	}
	m.tell()
	return nil
}

// become moves a project through its life cycle.
func (m *Module) become(ctx context.Context, id, state, missing string) error {
	return m.change(ctx, func(tx *sql.Tx) error {
		var now string
		if err := tx.QueryRow(`SELECT state FROM prj_projects WHERE id=?`, id).Scan(&now); err != nil {
			return err
		}
		if now != state && !allowed[[2]string{now, state}] {
			return fault.New(409, "PRJ-STATE", "This is not possible while the project is "+now+".", "Look at the project again.").With("state", now)
		}
		_, err := tx.Exec(`UPDATE prj_projects SET state=?, missing=?, active_at=? WHERE id=?`, state, missing, core.Now(), id)
		return err
	})
}

func (m *Module) get(id string) *Project {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if p := m.all[id]; p != nil {
		return p.clone()
	}
	return nil
}

func (m *Module) list(keep func(*Project) bool) []*Project {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []*Project{}
	for _, p := range m.all {
		if keep(p) {
			out = append(out, p.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Project) int { return strings.Compare(b.ActiveAt+b.ID, a.ActiveAt+a.ID) })
	return out
}

// sees decides about every project: whoever holds a right that covers it is a
// member (PRM-05). Who made it and whose Linux account it has does not matter.
func (m *Module) sees(person *core.Person, p *Project) bool {
	return person != nil && m.k.Visible(person, p.object())
}

// find returns a project that the person may see. An unknown one and a hidden
// one give the same answer.
func (m *Module) find(c *core.Ctx, id string) (*Project, error) {
	p := m.get(id)
	if p == nil || !c.Sees(p.object()) {
		return nil, fault.NotFound()
	}
	if c.Target.ID == id {
		c.Target = p.object()
	}
	return p, nil
}

// own is find for everything that touches files or programs: that is only
// possible as the account to which the project belongs.
func (m *Module) own(c *core.Ctx, id string) (*Project, error) {
	p, err := m.find(c, id)
	if err != nil {
		return nil, err
	}
	if c.Person == nil || c.Person.Account != p.Account {
		return nil, otherAccount(p)
	}
	if p.ReadOnly {
		return nil, fault.New(403, "PRJ-READ-ONLY", "The folder of this project belongs to another account, so it can only be read.", "Ask its owner to share the folder, then bring it in again.")
	}
	return p, nil
}

func otherAccount(p *Project) *fault.Fault {
	return fault.New(403, "PRJ-OTHER-ACCOUNT", "This project belongs to the account “"+p.Account+"”.", "Only people with this account can work on it.")
}

func insert(tx *sql.Tx, p *Project) error {
	_, err := tx.Exec(`INSERT INTO prj_projects VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Name, p.Dir.Wire(), p.Account, p.Person, p.Source, p.Origin, p.Language, p.Framework,
		p.State, p.Missing, p.Trusted, p.ReadOnly, p.AutoStart, p.Decided, "", p.CreatedAt, p.ActiveAt)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fault.New(409, "PRJ-EXISTS", "This folder is already a project.", "Open it in the list of projects.")
	}
	return err
}

func setParts(tx *sql.Tx, id string, parts []prj.Part) error {
	if len(parts) > 20 {
		return fault.Invalid("parts", "A project has at most 20 parts.")
	}
	seen := map[string]bool{}
	for _, p := range parts {
		if err := p.Check(); err != nil {
			return err
		}
		if seen[p.ID] {
			return fault.Invalid("parts", "Two parts have the same name.")
		}
		seen[p.ID] = true
	}
	rows, err := tx.Query(`SELECT id FROM prj_parts WHERE project=?`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	gone := []string{}
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return err
		}
		if !seen[x] {
			gone = append(gone, x)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, x := range gone {
		if _, err := tx.Exec(`DELETE FROM prj_parts WHERE project=? AND id=?`, id, x); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM prj_ports WHERE project=? AND part=?`, id, x); err != nil {
			return err
		}
	}
	for i, p := range parts {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO prj_parts VALUES (?,?,?,?,0,0) ON CONFLICT DO UPDATE SET pos=excluded.pos, spec=excluded.spec`, id, p.ID, i, string(b)); err != nil {
			return err
		}
		if !p.Port {
			if _, err := tx.Exec(`DELETE FROM prj_ports WHERE project=? AND part=?`, id, p.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func none(err error) bool { return errors.Is(err, sql.ErrNoRows) }
