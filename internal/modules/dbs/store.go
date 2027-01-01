package dbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

var schema = []string{`
CREATE TABLE dbs_connections (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, project TEXT NOT NULL, label TEXT NOT NULL, detail TEXT NOT NULL,
	secret TEXT NOT NULL, removed_at TEXT NOT NULL DEFAULT '', person TEXT NOT NULL, at TEXT NOT NULL
) STRICT;
CREATE TABLE dbs_passes (
	pass TEXT PRIMARY KEY, person TEXT NOT NULL, connection TEXT NOT NULL, mark BLOB NOT NULL, reason TEXT NOT NULL, until TEXT NOT NULL
) STRICT;
CREATE TABLE dbs_history (
	n INTEGER PRIMARY KEY, person TEXT NOT NULL, connection TEXT NOT NULL, at TEXT NOT NULL, text TEXT NOT NULL,
	verb TEXT NOT NULL, state TEXT NOT NULL, rows INTEGER NOT NULL, took INTEGER NOT NULL, failure TEXT NOT NULL
) STRICT;
CREATE INDEX dbs_history_person ON dbs_history(person, n);
CREATE TABLE dbs_drafts (
	person TEXT NOT NULL, connection TEXT NOT NULL, schema TEXT NOT NULL, name TEXT NOT NULL, changes BLOB NOT NULL, at TEXT NOT NULL,
	PRIMARY KEY (person, connection, schema, name)
) STRICT;
CREATE TABLE dbs_copies (
	id TEXT PRIMARY KEY, connection TEXT NOT NULL, schema TEXT NOT NULL, name TEXT NOT NULL, why TEXT NOT NULL,
	rows INTEGER NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL, undo TEXT NOT NULL DEFAULT '[]', undone_at TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE TABLE dbs_copy_parts (
	copy TEXT NOT NULL REFERENCES dbs_copies(id) ON DELETE CASCADE, n INTEGER NOT NULL, body BLOB NOT NULL, PRIMARY KEY (copy, n)
) STRICT, WITHOUT ROWID;
CREATE TABLE dbs_saved (
	id TEXT PRIMARY KEY, connection TEXT NOT NULL, project TEXT NOT NULL, visible TEXT NOT NULL, person TEXT NOT NULL,
	version INTEGER NOT NULL, detail TEXT NOT NULL, broken TEXT NOT NULL DEFAULT '', removed_at TEXT NOT NULL DEFAULT '', at TEXT NOT NULL
) STRICT;
CREATE TABLE dbs_saved_versions (
	query TEXT NOT NULL REFERENCES dbs_saved(id) ON DELETE CASCADE, version INTEGER NOT NULL, detail TEXT NOT NULL,
	person TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (query, version)
) STRICT, WITHOUT ROWID;
CREATE TABLE dbs_installed (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, project TEXT NOT NULL, detail TEXT NOT NULL,
	secret TEXT NOT NULL, state TEXT NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL
) STRICT;
CREATE TABLE dbs_homes (
	connection TEXT NOT NULL, person TEXT NOT NULL, account TEXT NOT NULL, host TEXT NOT NULL, until TEXT NOT NULL, at TEXT NOT NULL,
	PRIMARY KEY (connection, person)
) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE dbs_files (
	id TEXT PRIMARY KEY, person TEXT NOT NULL, connection TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL,
	size INTEGER NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL
) STRICT;
CREATE TABLE dbs_imports (
	id TEXT PRIMARY KEY, connection TEXT NOT NULL, schema TEXT NOT NULL, name TEXT NOT NULL, person TEXT NOT NULL,
	state TEXT NOT NULL, mark TEXT NOT NULL, rows INTEGER NOT NULL, print TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE dbs_restored (
	id TEXT PRIMARY KEY, spot TEXT NOT NULL, state TEXT NOT NULL, detail TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL
) STRICT;
`}

// Tunnel is another machine that the connection goes through, without secrets.
type Tunnel struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	HostKey string `json:"hostKey,omitempty"`
}

// Connection is what is stored of a way to a database. The secrets are in SCR.
type Connection struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Project     string `json:"project"`
	ProjectName string `json:"projectName"`
	Label       string `json:"label"`
	settled
	Via string `json:"via"` // network, file

	// What the last visit found.
	State     string       `json:"state"` // works, failing, unknown
	Failure   *fault.Fault `json:"failure,omitempty"`
	CheckedAt string       `json:"checkedAt,omitempty"`
	Bytes     int64        `json:"bytes"`
	// Load is missing for files and before the first look.
	Load *Load `json:"load,omitempty"`
	// Support of the version: supported, ending, ended, unknown.
	Support      string `json:"support"`
	SupportUntil string `json:"supportUntil,omitempty"`
	Stage        bool   `json:"stage"` // only reading, copying and moving on
	LastBackup   string `json:"lastBackup,omitempty"`
	// Copied: it runs on this server, so that plans can copy it.
	Copied bool   `json:"copied"`
	Found  string `json:"found,omitempty"`
	By     string `json:"by"`

	secret string // id in SCR
	owner  string // of a file: only this person sees it
	person string
	power  bool // use the account with all rights of a database that NOVA installed
}

// Load is how many of the possible connections are in use.
type Load struct {
	Connections int64 `json:"connections"`
	Max         int64 `json:"max"`
}

// pid names the sessions, which belong to one account.
func (x *Connection) pid() string {
	if x.power {
		return x.ID + powerful
	}
	return x.ID
}

const powerful = "#all"

// settled is stored as JSON.
type settled struct {
	Kind     string  `json:"kind"`
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Database string  `json:"database"`
	User     string  `json:"user"`
	TLS      string  `json:"tls"`
	CA       string  `json:"ca,omitempty"`
	Tunnel   *Tunnel `json:"tunnel,omitempty"`
	File     string  `json:"file,omitempty"`

	Level      string `json:"level"`
	Ask        int64  `json:"ask"`
	RefuseDrop bool   `json:"refuseDrop"`
	RefuseAll  bool   `json:"refuseAll"`

	Version string `json:"version"`
	Number  int    `json:"number"`
	// Account is what its rights amount to: read, normal, admin, unknown.
	Account   string `json:"account"`
	Installed string `json:"installed,omitempty"`
	// Source is the id of a found container. Its address inside the engine's
	// network changes whenever it is created anew, so it is looked up.
	Source string `json:"source,omitempty"`
	// Place is the found one on this server that it led to last.
	Place string `json:"place,omitempty"`
	// Restored: it leads to a database that came out of a copy (BKP-08), or to
	// the one that was replaced by it.
	Restored string `json:"restored,omitempty"`
}

// secret is what SCR keeps for a connection, as one value.
type secret struct {
	Password       string `json:"password,omitempty"`
	TunnelPassword string `json:"tunnelPassword,omitempty"`
	TunnelKey      string `json:"tunnelKey,omitempty"`
}

// place is the connection as rights know it. A file that a person has opened
// is its own; whether it may be opened was decided by its path.
func (x *Connection) place() core.Object {
	if x.owner != "" {
		return core.Object{Kind: core.OwnThing, ID: x.ID}
	}
	return x.object()
}

func (x *Connection) object() core.Object {
	return core.Object{Kind: "database", ID: x.ID, Name: x.Name, Project: x.Project}
}

const columns = `id, name, project, label, detail, secret, person`

func (m *Module) scan(rows *sql.Rows) (*Connection, error) {
	x := &Connection{Via: "network", State: "unknown", Bytes: -1}
	var detail string
	if err := rows.Scan(&x.ID, &x.Name, &x.Project, &x.Label, &detail, &x.secret, &x.person); err != nil {
		return nil, err
	}
	return x, json.Unmarshal([]byte(detail), &x.settled)
}

func (m *Module) query(ctx context.Context, where string, args ...any) ([]*Connection, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+columns+` FROM dbs_connections `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Connection{}
	for rows.Next() {
		x, err := m.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (m *Module) save(tx *sql.Tx, x *Connection) error {
	b, err := json.Marshal(x.settled)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO dbs_connections (id, name, project, label, detail, secret, person, at) VALUES (?1,?2,?3,?4,?5,?6,?7,?8)
		ON CONFLICT(id) DO UPDATE SET name=?2, project=?3, label=?4, detail=?5, secret=?6`, x.ID, x.Name, x.Project, x.Label, string(b), x.secret, x.person, core.Now())
	return err
}

// seen are all connections that the person may know of: those of projects that
// it sees and those that belong to no project. SQLite files that a person has
// opened are only its own.
func (m *Module) seen(ctx context.Context, p *core.Person) ([]*Connection, error) {
	l, err := m.query(ctx, `WHERE removed_at='' ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	if ps, ok := m.projects(); ok {
		for _, q := range ps.Seen(p) {
			names[q.ID] = q.Name
		}
	}
	l = slices.DeleteFunc(l, func(x *Connection) bool {
		n, ok := names[x.Project]
		x.ProjectName = n
		// A right on this one database is enough without its project.
		return x.Project != "" && !ok && !m.k.MayAt(p, "databases.read", core.Object{Kind: core.ScopeDatabase, ID: x.ID}) || !m.k.MayAt(p, "databases.read", x.object())
	})
	for _, x := range l {
		m.dress(x)
	}
	return l, nil
}

// find returns one connection for the person and makes it the target of the
// wish. An unknown and a hidden one give the same answer.
func (m *Module) find(c *core.Ctx, id string) (*Connection, error) {
	if id == "" {
		return nil, fault.NotFound()
	}
	m.mu.Lock()
	f := m.files[id]
	m.mu.Unlock()
	if f != nil {
		if c.Person == nil || f.owner != c.Person.ID {
			return nil, fault.NotFound()
		}
		x := *f
		c.Target = x.object()
		return &x, nil
	}
	l, err := m.seen(c, c.Person)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(x *Connection) bool { return x.ID == id })
	if i < 0 {
		return nil, fault.NotFound()
	}
	c.Target = l[i].object()
	return l[i], nil
}

// named is find for wishes in which a person confirmed the name.
func (m *Module) named(c *core.Ctx, id, name string) (*Connection, error) {
	x, err := m.find(c, id)
	if err == nil && x.Name != name {
		return nil, fault.New(409, "DBS-RENAMED", "This connection has another name by now.", "Look at it again and confirm the present name.")
	}
	return x, err
}

// address adds the secrets, for one session.
func (m *Module) address(ctx context.Context, x *Connection) (db.Address, error) {
	a := db.Address{Kind: x.Kind, Host: x.Host, Port: x.Port, Database: x.Database, User: x.User, TLS: x.TLS, CA: x.CA, File: x.File, ReadOnly: x.Level == LevelRead}
	var s secret
	var err error
	if x.secret != "" {
		k, err := m.secrets()
		if err != nil {
			return a, err
		}
		v, err := k.Kept(ctx, x.secret)
		if err != nil {
			return a, err
		}
		if err := json.Unmarshal([]byte(v), &s); err != nil {
			return a, errors.New("dbs: the stored access data cannot be read")
		}
	}
	a.Password = s.Password
	if x.power {
		if a.User, a.Password, err = m.admins(ctx, x); err != nil {
			return a, err
		}
	}
	if t := x.Tunnel; t != nil {
		a.Via = &db.Via{Host: t.Host, Port: t.Port, User: t.User, HostKey: t.HostKey, Password: s.TunnelPassword, Key: s.TunnelKey}
	}
	return a, nil
}

// keep stores the secrets of a connection and returns their id.
func (m *Module) keep(ctx context.Context, person string, x *Connection, s secret) (string, error) {
	if s == (secret{}) {
		return x.secret, nil
	}
	k, err := m.secrets()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(s) //nolint:gosec // it goes sealed into the store or only into a checksum
	if err != nil {
		return "", err
	}
	return k.Keep(ctx, person, x.secret, "DATABASE_"+strings.ToUpper(x.ID[:8]), "Database “"+x.Name+"”", string(b))
}
