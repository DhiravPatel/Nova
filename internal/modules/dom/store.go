package dom

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"

	"github.com/nova-desktop/nova/internal/core"
)

var schema = []string{`
CREATE TABLE dom_address (id TEXT PRIMARY KEY, state TEXT NOT NULL, record TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE dom_name (name TEXT PRIMARY KEY, address TEXT NOT NULL REFERENCES dom_address(id) ON DELETE CASCADE) STRICT, WITHOUT ROWID;
CREATE INDEX dom_name_address ON dom_name(address);
CREATE TABLE dom_redirect (address TEXT NOT NULL REFERENCES dom_address(id) ON DELETE CASCADE, source TEXT NOT NULL, target TEXT NOT NULL, permanent INTEGER NOT NULL,
  PRIMARY KEY (address, source)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_table (id TEXT PRIMARY KEY, body BLOB NOT NULL) STRICT;
CREATE TABLE dom_version (address TEXT NOT NULL REFERENCES dom_address(id) ON DELETE CASCADE, version INTEGER NOT NULL, at TEXT NOT NULL, by TEXT NOT NULL, what TEXT NOT NULL,
  routes TEXT NOT NULL, redirects TEXT NOT NULL REFERENCES dom_table(id), PRIMARY KEY (address, version)) STRICT, WITHOUT ROWID;
CREATE INDEX dom_version_table ON dom_version(redirects);
CREATE TABLE dom_certificate (id TEXT PRIMARY KEY, address TEXT NOT NULL REFERENCES dom_address(id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK (state IN ('requested','valid','due','failing','expired','replaced')), ends TEXT NOT NULL, record TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE INDEX dom_certificate_address ON dom_certificate(address);
CREATE TABLE dom_trying (id TEXT PRIMARY KEY, address TEXT NOT NULL, authority TEXT NOT NULL, own INTEGER NOT NULL, chain TEXT NOT NULL, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE dom_entrance (one INTEGER PRIMARY KEY CHECK (one = 1), version INTEGER NOT NULL, content TEXT NOT NULL, traffic_key TEXT NOT NULL) STRICT;
CREATE TABLE dom_port (project TEXT NOT NULL, service TEXT NOT NULL, port INTEGER NOT NULL, PRIMARY KEY (project, service)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_door (container TEXT NOT NULL, inside INTEGER NOT NULL, address TEXT NOT NULL, port INTEGER NOT NULL, PRIMARY KEY (container, inside)) STRICT, WITHOUT ROWID;
CREATE TABLE dom_session (digest TEXT PRIMARY KEY, address TEXT NOT NULL, person TEXT NOT NULL, session TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE INDEX dom_session_session ON dom_session(session);
CREATE TABLE dom_token (id TEXT PRIMARY KEY, address TEXT NOT NULL REFERENCES dom_address(id) ON DELETE CASCADE, digest TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
  at TEXT NOT NULL, by TEXT NOT NULL, last_used TEXT NOT NULL, until TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE dom_authority (one INTEGER PRIMARY KEY CHECK (one = 1), directory TEXT NOT NULL, root TEXT NOT NULL, key_id TEXT NOT NULL, key_mac TEXT NOT NULL, contact TEXT NOT NULL) STRICT;
CREATE TABLE dom_account (directory TEXT PRIMARY KEY, secret TEXT NOT NULL, account TEXT NOT NULL, contact TEXT NOT NULL, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

// Versions of one address that are kept.
const versionsMax = 50

func (m *Module) load(ctx context.Context) error {
	all := map[string]*record{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT record FROM dom_address`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		r := &record{}
		if err := rows.Scan(&s); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(s), r); err != nil {
			return err
		}
		all[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	certs, err := m.readCertificates(ctx)
	if err != nil {
		return err
	}
	ports := map[string]int{}
	pr, err := m.k.DB().QueryContext(ctx, `SELECT project, service, port FROM dom_port`)
	if err != nil {
		return err
	}
	defer pr.Close()
	for pr.Next() {
		var p, s string
		var n int
		if err := pr.Scan(&p, &s, &n); err != nil {
			return err
		}
		ports[p+"/"+s] = n
	}
	if err := pr.Err(); err != nil {
		return err
	}
	doors := map[doorKey]backend{}
	dr, err := m.k.DB().QueryContext(ctx, `SELECT container, inside, address, port FROM dom_door`)
	if err != nil {
		return err
	}
	defer dr.Close()
	for dr.Next() {
		var k doorKey
		var b backend
		if err := dr.Scan(&k.name, &k.inside, &b.Address, &b.Port); err != nil {
			return err
		}
		doors[k] = b
	}
	if err := dr.Err(); err != nil {
		return err
	}
	var version int64
	var content, key string
	err = m.k.DB().QueryRowContext(ctx, `SELECT version, content, traffic_key FROM dom_entrance`).Scan(&version, &content, &key)
	if err != nil && !nothing(err) {
		return err
	}
	if key == "" {
		key = newToken()
		if _, err := m.k.Records.Exec(ctx, `INSERT INTO dom_entrance VALUES (1,0,'',?)`, key); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all, m.certs, m.ports, m.doors, m.version, m.content, m.trafficKey = all, certs, ports, doors, version, content, key
	return nil
}

func nothing(err error) bool { return err == sql.ErrNoRows } //nolint:errorlint // the driver returns exactly this

func putRecord(tx *sql.Tx, r *record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO dom_address VALUES (?,?,?) ON CONFLICT DO UPDATE SET state=excluded.state, record=excluded.record`, r.ID, r.State, string(b)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM dom_name WHERE address=?`, r.ID); err != nil {
		return err
	}
	if r.State == off {
		return nil // its names are free
	}
	for _, n := range r.Names {
		if _, err := tx.Exec(`INSERT INTO dom_name VALUES (?,?)`, n, r.ID); err != nil {
			return err
		}
	}
	return nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readRedirects(ctx context.Context, q querier, id string) ([]Redirect, error) {
	rows, err := q.QueryContext(ctx, `SELECT source, target, permanent FROM dom_redirect WHERE address=? ORDER BY source`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Redirect{}
	for rows.Next() {
		var r Redirect
		if err := rows.Scan(&r.From, &r.To, &r.Permanent); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func putRedirects(ctx context.Context, tx *sql.Tx, id string, l []Redirect) error {
	if _, err := tx.Exec(`DELETE FROM dom_redirect WHERE address=?`, id); err != nil {
		return err
	}
	st, err := tx.PrepareContext(ctx, `INSERT INTO dom_redirect VALUES (?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, r := range l {
		if _, err := st.Exec(id, r.From, r.To, r.Permanent); err != nil {
			return err
		}
	}
	return nil
}

// putVersion keeps the routes and redirects. Equal tables are stored once, so
// fifty versions of a large table that never changed cost nothing.
func putVersion(tx *sql.Tx, r *record, l []Redirect, by, what string) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	h := sha256.Sum256(raw)
	table := hex.EncodeToString(h[:])
	var have int
	if err := tx.QueryRow(`SELECT count(*) FROM dom_table WHERE id=?`, table).Scan(&have); err != nil {
		return err
	}
	if have == 0 {
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
		if _, err := z.Write(raw); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO dom_table VALUES (?,?)`, table, b.Bytes()); err != nil {
			return err
		}
	}
	routes, err := json.Marshal(r.Routes)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO dom_version VALUES (?,?,?,?,?,?,?)`, r.ID, r.Version, core.Now(), by, what, string(routes), table); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM dom_version WHERE address=?1 AND version NOT IN (SELECT version FROM dom_version WHERE address=?1 ORDER BY version DESC LIMIT ?2)`, r.ID, versionsMax); err != nil {
		return err
	}
	return sweepTables(tx)
}

func sweepTables(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM dom_table WHERE id NOT IN (SELECT redirects FROM dom_version)`)
	return err
}

type Version struct {
	Version int64  `json:"version"`
	At      string `json:"at"`
	By      string `json:"by"`
	What    string `json:"what"`
}

func (m *Module) versions(ctx context.Context, id string) ([]Version, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT version, at, by, what FROM dom_version WHERE address=? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Version, &v.At, &v.By, &v.What); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (m *Module) readVersion(ctx context.Context, id string, version int64) (routes []Route, l []Redirect, err error) {
	var raw string
	var body []byte
	err = m.k.DB().QueryRowContext(ctx, `SELECT v.routes, t.body FROM dom_version v JOIN dom_table t ON t.id=v.redirects WHERE v.address=? AND v.version=?`, id, version).Scan(&raw, &body)
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal([]byte(raw), &routes); err != nil {
		return nil, nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	all, err := io.ReadAll(z)
	if err != nil {
		return nil, nil, err
	}
	return cloneRoutes(routes), l, json.Unmarshal(all, &l)
}
