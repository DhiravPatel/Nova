package scr

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/seal"
)

// The values lie in scr_versions, each one sealed with the key of this module
// and bound to its row. That key lies in scr_keys, sealed with the master key,
// so that a new master key does not touch the values (SCR-10).
var steps = []string{`
CREATE TABLE scr_keys (name TEXT PRIMARY KEY, sealed BLOB NOT NULL, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE scr_secrets (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, env TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, origin TEXT NOT NULL,
  owner TEXT NOT NULL, note TEXT NOT NULL, ends TEXT NOT NULL, hidden INTEGER NOT NULL, off INTEGER NOT NULL,
  version INTEGER NOT NULL, created_at TEXT NOT NULL, changed_at TEXT NOT NULL, used_at TEXT NOT NULL,
  told INTEGER NOT NULL DEFAULT 0, quiet_until TEXT NOT NULL DEFAULT '',
  UNIQUE (project, env, name)
) STRICT, WITHOUT ROWID;
CREATE TABLE scr_versions (
  secret TEXT NOT NULL REFERENCES scr_secrets(id) ON DELETE CASCADE, n INTEGER NOT NULL, value BLOB NOT NULL, print BLOB NOT NULL,
  at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (secret, n)
) STRICT, WITHOUT ROWID;
CREATE INDEX scr_versions_print ON scr_versions(print);
CREATE TABLE scr_uses (
  project TEXT NOT NULL, env TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL, form TEXT NOT NULL, under TEXT NOT NULL,
  at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (project, env, name, kind, target)
) STRICT, WITHOUT ROWID;
CREATE TABLE scr_seen (
  secret TEXT NOT NULL REFERENCES scr_secrets(id) ON DELETE CASCADE, n INTEGER NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL, reason TEXT NOT NULL
) STRICT;
CREATE INDEX scr_seen_person ON scr_seen(person, at);
CREATE TABLE scr_changes (secret TEXT PRIMARY KEY REFERENCES scr_secrets(id) ON DELETE CASCADE, old INTEGER NOT NULL, new INTEGER NOT NULL, state TEXT NOT NULL, steps TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE scr_copies (secret TEXT NOT NULL REFERENCES scr_secrets(id) ON DELETE CASCADE, file TEXT NOT NULL, line INTEGER NOT NULL, PRIMARY KEY (secret, file)) STRICT, WITHOUT ROWID;
CREATE TABLE scr_searches (project TEXT PRIMARY KEY, at TEXT NOT NULL, whole INTEGER NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE scr_files (id TEXT PRIMARY KEY, project TEXT NOT NULL, file TEXT NOT NULL, kept TEXT NOT NULL, until TEXT NOT NULL, person TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

// Environments of a project. A secret of the whole server has "".
const (
	Development = "development"
	Test        = "test"
	Production  = "production"
)

var environments = []string{Development, Test, Production}

const (
	valueMax   = 64 << 10
	secretsMax = 10000
	// Every is the target for all programs of a project.
	Every = "*"
	part  = "part" // a program of a project (PRJ-04)
)

type keys struct {
	box   *seal.Box
	print []byte
}

// open returns the keys of this module. They stay in memory after the first
// use, as the program needs them again with every start of a project.
func (m *Module) open(ctx context.Context) (*keys, error) {
	m.kmu.Lock()
	defer m.kmu.Unlock()
	if m.keys != nil {
		return m.keys, nil
	}
	master, err := seal.Load(m.k.Dirs.MasterKey(), "scr.key")
	if errors.Is(err, fs.ErrNotExist) && m.k.Dirs.Dev {
		// Only `nova setup` creates the key of a real server.
		raw := make([]byte, seal.KeySize)
		_, _ = rand.Read(raw)
		p := m.k.Dirs.MasterKey()
		if err = errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, raw, 0o600)); err == nil {
			master, err = seal.New(raw, "scr.key")
		}
	}
	if err != nil {
		m.k.Log.Error("the key of the secrets cannot be read", "err", err)
		return nil, fault.Spec("SCR-10-E1")
	}
	k := &keys{}
	for _, name := range []string{"value", "print"} {
		var sealed []byte
		err := m.k.DB().QueryRowContext(ctx, `SELECT sealed FROM scr_keys WHERE name=?`, name).Scan(&sealed)
		var raw []byte
		switch {
		case errors.Is(err, sql.ErrNoRows):
			raw = make([]byte, seal.KeySize)
			_, _ = rand.Read(raw)
			if _, err := m.k.Records.Exec(ctx, `INSERT INTO scr_keys VALUES (?,?,?)`, name, master.Seal(raw, name), core.Now()); err != nil {
				return nil, err
			}
		case err != nil:
			return nil, err
		default:
			if raw, err = master.Open(sealed, name); err != nil {
				m.k.Log.Error("the secrets do not open with the master key of this server")
				return nil, fault.Spec("SCR-10-E1")
			}
		}
		if name == "print" {
			k.print = raw
		} else if k.box, err = seal.New(raw, "scr.value"); err != nil {
			return nil, err
		}
	}
	m.keys = k
	return k, nil
}

// printOf recognises equal values. A plain fingerprint of a short password
// could be guessed, so it is made with a key of its own.
func (k *keys) printOf(v string) []byte {
	h := hmac.New(sha256.New, k.print)
	h.Write([]byte(v))
	return h.Sum(nil)
}

func place(id string, n int) []string { return []string{id, "v" + itoa(n)} }

// Use is a place that receives a secret.
type Use struct {
	Env     string `json:"env"`
	Kind    string `json:"kind"`
	Target  string `json:"target"` // identity of the program, or * for all of the project
	Name    string `json:"name"`   // of the program
	Form    string `json:"form"`   // variable or file
	Under   string `json:"under"`
	Running bool   `json:"running"`
	// Stale: it still runs with the earlier value.
	Stale bool `json:"stale"`
}

// Secret is a record without its value.
type Secret struct {
	ID          string `json:"id"`
	Project     string `json:"project"`
	ProjectName string `json:"projectName"`
	Env         string `json:"env"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Origin      string `json:"origin,omitempty"` // the service outside that issues it
	Owner       string `json:"owner"`
	OwnerName   string `json:"ownerName"`
	Note        string `json:"note"`
	Ends        string `json:"ends,omitempty"`
	Hidden      bool   `json:"hidden"` // is never shown, only replaced
	Off         bool   `json:"off"`
	Version     int    `json:"version"`
	CreatedAt   string `json:"createdAt"`
	ChangedAt   string `json:"changedAt"`
	UsedAt      string `json:"usedAt,omitempty"`
	Uses        []Use  `json:"uses"`
	// Unused for ninety days, so it may be removed.
	Unused bool `json:"unused"`
	// Old: it should be changed because of its age.
	Old bool `json:"old"`
	// Left are the days until the end; negative ones have passed.
	Left   *int   `json:"left,omitempty"`
	Change string `json:"change,omitempty"` // running, stopped or failed
	Copies int    `json:"copies"`           // files with the value in readable form

	told  int
	quiet string
}

func (s *Secret) object() core.Object {
	return core.Object{Kind: "secret", ID: s.ID, Name: s.Name, Project: s.Project}
}

const columns = `s.id,s.project,s.env,s.name,s.kind,s.origin,s.owner,s.note,s.ends,s.hidden,s.off,s.version,s.created_at,s.changed_at,s.used_at,s.told,s.quiet_until,
  coalesce((SELECT state FROM scr_changes c WHERE c.secret=s.id AND c.state<>'done'),''), (SELECT count(*) FROM scr_copies f WHERE f.secret=s.id)`

func (m *Module) query(ctx context.Context, tail string, args ...any) ([]*Secret, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+columns+` FROM scr_secrets s `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Secret{}
	for rows.Next() {
		s := &Secret{Uses: []Use{}}
		if err := rows.Scan(&s.ID, &s.Project, &s.Env, &s.Name, &s.Kind, &s.Origin, &s.Owner, &s.Note, &s.Ends, &s.Hidden, &s.Off, &s.Version, &s.CreatedAt, &s.ChangedAt, &s.UsedAt, &s.told, &s.quiet, &s.Change, &s.Copies); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (m *Module) named(ctx context.Context, project, env, name string) (*Secret, error) {
	l, err := m.query(ctx, `WHERE s.project=? AND s.env=? AND s.name=?`, project, env, name)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// value opens one version of a secret.
func (m *Module) value(ctx context.Context, id string, n int) (string, error) {
	k, err := m.open(ctx)
	if err != nil {
		return "", err
	}
	var sealed []byte
	err = m.k.DB().QueryRowContext(ctx, `SELECT value FROM scr_versions WHERE secret=? AND n=?`, id, n).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fault.New(410, "SCR-VERSION-GONE", "This earlier value is no longer kept.", "Choose another one, or enter a new value.")
	}
	if err != nil {
		return "", err
	}
	v, err := k.box.Open(sealed, place(id, n)...)
	if err != nil {
		return "", fault.Spec("SCR-10-E1")
	}
	return string(v), nil
}

// add stores a value as the next version. With current it is the one that
// programs receive from now on.
func (m *Module) add(tx *sql.Tx, k *keys, id, value, person string, current bool) (n int, err error) {
	if err = tx.QueryRow(`SELECT coalesce(max(n),0)+1 FROM scr_versions WHERE secret=?`, id).Scan(&n); err != nil {
		return 0, err
	}
	now := core.Now()
	if _, err = tx.Exec(`INSERT INTO scr_versions VALUES (?,?,?,?,?,?)`, id, n, k.box.Seal([]byte(value), place(id, n)...), k.printOf(value), now, person); err != nil {
		return 0, err
	}
	if current {
		err = m.choose(tx, id, n)
	}
	return n, err
}

// choose makes a version the present one and forgets those beyond the kept
// number. The found copies belong to the earlier value.
func (m *Module) choose(tx *sql.Tx, id string, n int) error {
	_, err := tx.Exec(`UPDATE scr_secrets SET version=?, changed_at=?, told=0, quiet_until='' WHERE id=?`, n, core.Now(), id)
	if err == nil {
		_, err = tx.Exec(`DELETE FROM scr_versions WHERE secret=?1 AND n<>?2 AND n NOT IN (SELECT n FROM scr_versions WHERE secret=?1 AND n<>?2 ORDER BY n DESC LIMIT ?3)`, id, n, m.k.Settings.Int(setVersions))
	}
	if err == nil {
		_, err = tx.Exec(`DELETE FROM scr_copies WHERE secret=?`, id)
	}
	return err
}

// create adds a secret with its first value.
func (m *Module) create(tx *sql.Tx, k *keys, s *Secret, value, person string) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM scr_secrets`).Scan(&n); err != nil {
		return err
	}
	if n >= secretsMax {
		return fault.New(409, "SCR-MANY", "This server holds 10,000 secrets, which is the limit.", "Remove those that nothing uses.")
	}
	now := core.Now()
	s.ID, s.CreatedAt, s.ChangedAt, s.Version = core.NewID(), now, now, 1
	if _, err := tx.Exec(`INSERT INTO scr_secrets (id,project,env,name,kind,origin,owner,note,ends,hidden,off,version,created_at,changed_at,used_at) VALUES (?,?,?,?,?,?,?,?,?,?,0,1,?,?,'')`,
		s.ID, s.Project, s.Env, s.Name, s.Kind, s.Origin, s.Owner, s.Note, s.Ends, s.Hidden, now, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return exists(s.Name, s.Env)
		}
		return err
	}
	_, err := m.add(tx, k, s.ID, value, person, true)
	return err
}

func exists(name, env string) error {
	f := fault.Spec("SCR-01-E2").With("name", name).With("env", env)
	f.Message = "“" + name + "” already exists" + map[bool]string{true: ".", false: " in " + env + "."}[env == ""]
	f.Next = "Save it as a new version, or choose another name."
	return f
}

type use struct {
	project, env, name, kind, target, form, under string
}

func (m *Module) uses(ctx context.Context, tail string, args ...any) ([]use, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT project,env,name,kind,target,form,under FROM scr_uses `+tail+` ORDER BY name,target`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []use
	for rows.Next() {
		var u use
		if err := rows.Scan(&u.project, &u.env, &u.name, &u.kind, &u.target, &u.form, &u.under); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// same lists other secrets with the same present value.
func (m *Module) same(ctx context.Context, s *Secret) ([]*Secret, error) {
	return m.query(ctx, `JOIN scr_versions v ON v.secret=s.id AND v.n=s.version WHERE s.id<>?1 AND v.print=(SELECT print FROM scr_versions WHERE secret=?1 AND n=?2) ORDER BY s.name`, s.ID, s.Version)
}

func known(env string) bool { return slices.Contains(environments, env) }
