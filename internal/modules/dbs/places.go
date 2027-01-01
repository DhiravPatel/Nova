package dbs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	host "github.com/nova-desktop/nova/internal/helper/dbs"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Copies of whole databases (BKP-03, BKP-08). The programs of the database
// make and read them, started by the Engine Broker or the Privileged Helper.
// So they work only for servers on this machine.

// spot is one database in a server on this machine. Its id stays the same when
// connections come and go or a container is created anew.
type spot struct {
	id, name, project string
	kind, version     string
	number            int
	database          string // "" for Valkey and Redis, which have only one content
	f                 Found  // only ID is certain if here is false
	here              bool   // it runs now
	x                 *Connection
	i                 *Installed
}

func spotID(found, database string) string {
	h := sha256.Sum256([]byte(found + "\x00" + database))
	return hex.EncodeToString(h[:12])
}

// foundID is how an installed one is named among the found ones.
func (i *Installed) foundID() string {
	if i.How == "service" {
		return "service:" + i.Unit
	}
	return sourceOf(api.Ref{Engine: i.Engine, Name: api.DbPrefix + i.Name})
}

// spots are all databases that can be copied, whoever asks.
func (m *Module) spots(c *core.Ctx) ([]*spot, error) {
	conns, err := m.query(c, `WHERE removed_at='' ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	inst, err := m.installed(c, `WHERE state='ready' ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	l, _ := m.server(c, false)
	at := func(id string) (Found, bool) {
		if i := slices.IndexFunc(l, func(f Found) bool { return f.ID == id }); i >= 0 {
			return l[i], l[i].Running
		}
		return Found{ID: id}, false
	}
	out := []*spot{}
	add := func(s *spot) {
		s.id = spotID(s.f.ID, s.database)
		if k := slices.IndexFunc(out, func(o *spot) bool { return o.id == s.id }); k >= 0 {
			// The first connection counts, but one that belongs to a project
			// says more about what the database is.
			if out[k].i == nil && (s.i != nil || out[k].project == "" && s.project != "") {
				out[k] = s
			}
			return
		}
		out = append(out, s)
	}
	for _, x := range conns {
		if x.Tunnel != nil || x.Restored != "" || !relational(x.Kind) {
			continue
		}
		s := &spot{name: x.Name, project: x.Project, kind: x.Kind, version: x.Version, number: x.Number, database: x.Database, x: x}
		if k := slices.IndexFunc(inst, func(i *Installed) bool { return i.ID == x.Installed }); k >= 0 {
			s.i = inst[k]
			s.f, s.here = at(s.i.foundID())
		} else if x.Source != "" {
			s.f, s.here = at(x.Source)
		} else if k := slices.IndexFunc(l, func(f Found) bool { return f.at(x.Host, x.Port) }); k >= 0 {
			s.f, s.here = l[k], l[k].Running
			if x.Place != s.f.ID {
				// Known by this name also while it does not run, so that a copy
				// says that it is missing instead of leaving it out.
				if _, err := m.k.Records.Exec(c, `UPDATE dbs_connections SET detail=json_set(detail,'$.place',?) WHERE id=?`, s.f.ID, x.ID); err != nil {
					return nil, err
				}
			}
		} else if x.Place != "" {
			s.f, s.here = at(x.Place)
		} else {
			continue // on another machine
		}
		add(s)
	}
	for _, i := range inst {
		if relational(i.Kind) {
			continue
		}
		s := &spot{name: i.Name, project: i.Project, kind: i.Kind, version: i.Version, number: numberOf(i.Kind, i.Version), database: i.Database, i: i}
		s.f, s.here = at(i.foundID())
		add(s)
	}
	return out, nil
}

func (m *Module) spot(c *core.Ctx, id string) (*spot, error) {
	l, err := m.spots(c)
	if err != nil {
		return nil, err
	}
	if k := slices.IndexFunc(l, func(s *spot) bool { return s.id == id }); k >= 0 {
		return l[k], nil
	}
	return nil, fault.NotFound()
}

// spotOf is the database that a connection leads to.
func (m *Module) spotOf(c *core.Ctx, x *Connection) (*spot, error) {
	l, err := m.spots(c)
	if err != nil {
		return nil, err
	}
	if s := among(l, x); s != nil {
		return s, nil
	}
	return nil, fault.New(422, "DBS-ELSEWHERE", "This database runs on another machine.", "NOVA copies and restores databases of this server. Install NOVA there, or export single tables.")
}

func among(l []*spot, x *Connection) *spot {
	for _, s := range l {
		if s.database != x.Database {
			continue
		}
		if s.x != nil && s.x.ID == x.ID || x.Installed != "" && s.i != nil && s.i.ID == x.Installed || x.Source != "" && x.Source == s.f.ID || x.Place != "" && x.Place == s.f.ID || x.Tunnel == nil && s.f.at(x.Host, x.Port) {
			return s
		}
	}
	return nil
}

// lastBackups tells for each connection when its database was copied last.
func (m *Module) lastBackups(c *core.Ctx, l []*Connection) {
	b, err := m.backups()
	if err != nil {
		return
	}
	at, err := b.LastDatabases(c)
	var all []*spot
	if err == nil {
		all, err = m.spots(c)
	}
	if err != nil {
		m.k.Log.Warn("the last copies of databases are not known", "err", err)
		return
	}
	for _, x := range l {
		if x.File != "" || x.Restored != "" {
			continue
		}
		if s := among(all, x); s != nil {
			x.LastBackup, x.Copied = at[s.id], true
		}
	}
}

func (m *Module) seesProject(p *core.Person, project string) bool {
	if project == "" {
		return p == nil || m.k.Everywhere(p, "databases.read")
	}
	_, err := m.project(p, project)
	return err == nil
}

// secretOf is the account with all rights of an installed database.
func (m *Module) secretOf(ctx context.Context, i *Installed) (a adminSecret, err error) {
	k, err := m.secrets()
	if err != nil {
		return a, err
	}
	v, err := k.Kept(ctx, i.secret)
	if err != nil {
		return a, err
	}
	if json.Unmarshal([]byte(v), &a) != nil {
		return a, errors.New("dbs: the stored access data cannot be read")
	}
	return a, nil
}

// access is the account that a program of the database signs in with.
func (m *Module) access(c *core.Ctx, s *spot) (recipe.Access, error) {
	if s.i != nil && s.i.secret != "" {
		a, err := m.secretOf(c, s.i)
		return recipe.Access{User: a.User, Password: a.Password}, err
	}
	if s.x == nil {
		return recipe.Access{}, nil
	}
	a, err := m.address(c, s.x)
	return recipe.Access{User: a.User, Password: a.Password}, err
}

func (s *spot) ref() api.Ref {
	return api.Ref{Engine: s.f.Engine, ID: s.f.Container, Name: strings.TrimPrefix(s.f.ID, "container:"+s.f.Engine+":")}
}

func (s *spot) awake() error {
	if s.here && (s.f.Where == "container" || s.f.Port > 0) {
		return nil
	}
	return fault.New(409, "DBS-STOPPED", "The database “"+s.name+"” does not run.", "Start it first.")
}

func (m *Module) openDump(c *core.Ctx, s *spot) (*rpc.Call, error) {
	if err := s.awake(); err != nil {
		return nil, err
	}
	a, err := m.access(c, s)
	if err != nil {
		return nil, err
	}
	if s.f.Where == "container" {
		return core.Open(c, c.Broker(), api.OpDbDump, api.DbDumpIn{Ref: s.ref(), Access: a, Database: s.database})
	}
	in := host.DumpIn{Which: host.Which{Kind: s.kind, Port: s.f.Port}, Database: s.database}
	if s.database == "" {
		in.Password = a.Password
	}
	return core.Open(c, c.Helper(), host.OpDump, in)
}

// load is one copy on its way into a new database.
type load struct {
	from      string // its name in the copy
	to        string
	like      string
	structure bool
	write     func(io.Writer) error
}

// carried remembers whether the other side stopped taking.
type carried struct {
	io.Writer
	err error
}

func (w *carried) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	w.err = err
	return n, err
}

// pour loads a copy. Without an error the database is whole, with one there is
// none. begun tells whether the server had made room for it: a failure before
// that says nothing about the copy.
func (m *Module) pour(c *core.Ctx, s *spot, l load) (begun bool, err error) {
	if err := s.awake(); err != nil {
		return false, err
	}
	a, err := m.access(c, s)
	if err != nil {
		return false, err
	}
	var call *rpc.Call
	if s.f.Where == "container" {
		call, err = core.Open(c, c.Broker(), api.OpDbLoad, api.DbLoadIn{Ref: s.ref(), Access: a, From: l.from, To: l.to, Like: l.like, Structure: l.structure})
	} else {
		call, err = core.Open(c, c.Helper(), host.OpLoad, host.LoadIn{Which: host.Which{Kind: s.kind, Port: s.f.Port}, To: l.to, Like: l.like, Structure: l.structure})
	}
	if err != nil {
		return false, err
	}
	defer call.Close() // before its end was sent, this takes everything back
	if _, err := call.Recv(); err != nil {
		if errors.Is(err, io.EOF) {
			err = errors.New("dbs: loading ended before it began")
		}
		return false, err
	}
	w := &carried{Writer: call}
	if err := l.write(w); err != nil && w.err == nil {
		return true, err // the copy could not be read
	}
	if w.err == nil {
		if err := call.CloseSend(); err != nil {
			return true, err
		}
	}
	_, err = call.Result()
	if err == nil && w.err != nil {
		err = w.err
	}
	return true, err
}

// newName makes a name that every database takes, from one that has any.
func newName(database, suffix string) string {
	b := []byte{}
	for _, r := range strings.ToLower(database) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b = append(b, byte(r))
		} else if len(b) > 0 && b[len(b)-1] != '_' {
			b = append(b, '_')
		}
	}
	s := strings.Trim(string(b), "_")
	if s == "" || s[0] < 'a' || s[0] > 'z' || strings.HasPrefix(s, "pg_") {
		s = "db_" + s
	}
	return strings.TrimRight(s[:min(len(s), 62-len(suffix))], "_") + "_" + suffix
}

// beside loads a copy under the first free name.
func (m *Module) beside(c *core.Ctx, s *spot, l load, suffix string) (string, error) {
	for n := 1; ; n++ {
		x := suffix
		if n > 1 {
			x += "_" + strconv.Itoa(n)
		}
		l.to = newName(s.database, x)
		_, err := m.pour(c, s, l)
		if err == nil {
			return l.to, nil
		}
		if fault.From(err).Code != "DBS-EXISTS" || n == 50 {
			return "", err
		}
	}
}

func stampOf(t time.Time) string { return t.Local().Format("20060102_1504") }

// ---- Does it fit? ----------------------------------------------------------

// free is what the disk under the data of a database still has. Folders of an
// engine cannot be entered, but the one above tells the same.
func (f Found) free() (int64, bool) {
	if !filepath.IsAbs(f.disk) {
		return 0, false
	}
	for p := filepath.Clean(f.disk); p != "/"; p = filepath.Dir(p) {
		var v syscall.Statfs_t
		err := syscall.Statfs(p, &v)
		if err == nil {
			return int64(v.Bavail) * int64(v.Bsize), true //nolint:unconvert // the types differ between systems
		}
		if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
			return 0, false // the engine runs on another machine
		}
	}
	return 0, false
}

// spare stays free on the disk of a database.
const spare = 512 << 20

func gigabytes(n int64) string {
	if n < 10<<30 {
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB"
	}
	return strconv.FormatInt(n>>30, 10) + " GB"
}

// fits refuses what cannot succeed, before anything is loaded.
func (s *spot) fits(info plans.DatabaseInfo, size int64, structure bool) error {
	if info.Kind != s.kind {
		f := fault.Spec("BKP-08-E2").With("from", info.Version).With("here", s.version)
		f.Message = "This copy comes from " + kindName(info.Kind) + ", and this server runs " + kindName(s.kind) + "."
		f.Next = "Install a database of the kind of the copy, and restore it there."
		return f
	}
	line := func(n int) int { return n / 100 } // 80405 is 8.4
	if s.kind == db.Postgres {
		line = func(n int) int { return n / 10000 }
	}
	here := s.number
	if n := numberOf(s.kind, s.f.Version); n > 0 {
		here = n
	}
	if info.Number > 0 && here > 0 && line(info.Number) > line(here) {
		f := fault.Spec("BKP-08-E2").With("from", info.Version).With("here", cmp.Or(s.f.Version, s.version))
		f.Message = "This copy comes from version " + info.Version + ", and this server runs " + cmp.Or(s.f.Version, s.version) + "."
		f.Next = "An older version cannot read it. Install the version of the copy or a later one beside this one, and restore it there."
		return f
	}
	if structure {
		return nil
	}
	need := max(info.Bytes, size)
	if n, ok := s.f.free(); ok && need+spare > n {
		f := fault.Spec("BKP-08-E1").With("needs", need).With("free", n)
		f.Message = "The database needs " + gigabytes(need) + ", and " + gigabytes(n) + " are free."
		return f
	}
	return nil
}

func kindName(k string) string {
	if i := slices.IndexFunc(recipe.Images, func(i recipe.Image) bool { return i.Kind == k }); i >= 0 {
		return recipe.Images[i].Name
	}
	return cmp.Or(kindNames[k], k)
}

// ---- A session with the rights to make and rename databases ----------------

// visit opens a database of the server and not only the one of the connection.
func (m *Module) visit(c *core.Ctx, s *spot, database string, readOnly bool, fn func(ctx context.Context, q *db.Session) error) error {
	if s.x == nil {
		return fault.New(422, "DBS-KIND", "This is not possible with this kind of database.", "Use its own programs.")
	}
	y := *s.x
	m.follow(c, &y)
	y.power, y.Database = m.hasPower(c, &y), database
	a, err := m.address(c, &y)
	if err != nil {
		return err
	}
	a.ReadOnly = readOnly
	q, err := db.Connect(c, m.dial, a)
	if err != nil {
		return explain(err, &y)
	}
	defer q.Close()
	return explain(fn(c, q), &y)
}

// common is the database that every server of a kind has.
func (s *spot) common() string {
	if s.kind == db.Postgres {
		return "postgres"
	}
	return "information_schema"
}

func do(ctx context.Context, q *db.Session, sql string, args ...string) ([][]string, error) {
	l := []db.Cell{}
	for _, a := range args {
		l = append(l, db.String(a))
	}
	r, err := q.All(ctx, db.Query{SQL: sql, Args: l, Rows: db.RowsMax, TimeoutMs: (10 * time.Minute).Milliseconds()})
	if err != nil {
		return nil, err
	}
	out := make([][]string, len(r.Rows))
	for i, x := range r.Rows {
		for _, v := range x {
			out[i] = append(out[i], v.Text)
		}
	}
	return out, nil
}

func quote(kind, name string) string {
	if kind == db.Postgres {
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// throwAway removes a database that NOVA has made itself.
func (m *Module) throwAway(c *core.Ctx, s *spot, name string) error {
	if name == "" || name == s.database {
		return errors.New("dbs: this is not a database that NOVA made")
	}
	return m.visit(c, s, s.common(), false, func(ctx context.Context, q *db.Session) error {
		sql := "DROP DATABASE IF EXISTS " + quote(s.kind, name)
		if s.kind == db.Postgres {
			sql += " WITH (FORCE)"
		}
		_, err := do(ctx, q, sql)
		return err
	})
}

const sizeOf = `SELECT pg_catalog.pg_database_size(pg_catalog.current_database())`
const mySizeOf = `SELECT COALESCE(SUM(DATA_LENGTH + INDEX_LENGTH), 0) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?`

func (m *Module) measured(c *core.Ctx, s *spot) (n int64) {
	if s.x == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(c, 10*time.Second)
	defer cancel()
	_ = m.visit(c.With(ctx), s, s.database, true, func(ctx context.Context, q *db.Session) error {
		var l [][]string
		var err error
		if s.kind == db.Postgres {
			l, err = do(ctx, q, sizeOf)
		} else {
			l, err = do(ctx, q, mySizeOf, s.database)
		}
		if err == nil && len(l) == 1 {
			f, _ := strconv.ParseFloat(l[0][0], 64)
			n = int64(f)
		}
		return err
	})
	return n
}

// ---- For BKP ---------------------------------------------------------------

// forBackups is offered as "bkp.databases".
type forBackups struct{ m *Module }

func (b forBackups) system(ctx context.Context) *core.Ctx {
	return b.m.k.System(ctx, "databases.copy", "BKP-03")
}

func (b forBackups) All(ctx context.Context) []plans.Database {
	l, err := b.m.spots(b.system(ctx))
	if err != nil {
		b.m.k.Log.Error("the databases for the copies are not known", "err", err)
		return nil
	}
	out := []plans.Database{}
	for _, s := range l {
		d := plans.Database{ID: s.id, Name: s.name, Project: s.project, Bytes: -1}
		if s.x != nil {
			p := b.m.pool(s.x.ID)
			p.mu.Lock()
			d.Bytes = p.seen.bytes
			p.mu.Unlock()
		}
		out = append(out, d)
	}
	return out
}

func (b forBackups) Sees(p *core.Person, id string) bool {
	s, err := b.m.spot(b.system(context.Background()), id)
	return err == nil && b.m.seesProject(p, s.project)
}

func (b forBackups) Dump(c *core.Ctx, id string, to io.Writer) (info plans.DatabaseInfo, err error) {
	s, err := b.m.spot(c, id)
	if err != nil {
		return info, err
	}
	info = plans.DatabaseInfo{Kind: s.kind, Version: cmp.Or(s.f.Version, s.version), Database: s.database, Project: s.project, Bytes: b.m.measured(c, s)}
	if info.Number = numberOf(s.kind, info.Version); info.Number == 0 {
		info.Number = s.number
	}
	call, err := b.m.openDump(c, s)
	if err != nil {
		return info, err
	}
	defer call.Close()
	if _, err = io.Copy(to, call.Reader()); err == nil {
		_, err = call.Result() // a cut stream has none
	}
	return info, err
}

func (b forBackups) Try(c *core.Ctx, id string, info plans.DatabaseInfo, size int64, write func(io.Writer) error) (tables int64, err error) {
	m := b.m
	s, err := m.spot(c, id)
	if err != nil {
		return -1, err
	}
	if s.x == nil {
		return -1, nil // NOVA could not remove it again
	}
	if err := s.fits(info, size, false); err != nil {
		return -1, err
	}
	name := "nova_try_" + randomName(10)
	// The note comes first: if NOVA is interrupted, the next start removes it.
	r := &Restored{ID: core.NewID(), Database: s.id, Original: s.database, Other: name, State: trying}
	if err := m.saveRestored(c, r); err != nil {
		return -1, err
	}
	begun, err := m.pour(c, s, load{from: info.Database, to: name, write: write})
	later := c.With(context.WithoutCancel(c))
	defer func() {
		if e := m.throwAway(later, s, name); begun && e != nil {
			m.k.Log.Warn("a database made for a test was left; it will be removed later", "database", name, "err", e)
			return
		}
		_ = m.dropRestored(later, r.ID)
	}()
	if err != nil {
		if !begun && fault.From(err).Code == "DBS-LOAD" {
			err = fault.New(409, "DBS-NO-PLACE", "The database gave no place for a test.", "The account of the connection needs the right to create databases.").WithDetail(fault.From(err).Detail)
		}
		return -1, err
	}
	err = m.visit(c, s, name, true, func(ctx context.Context, q *db.Session) error {
		sql := `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p') AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'`
		args := []string{}
		if s.kind != db.Postgres {
			sql, args = `SELECT count(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE'`, []string{name}
		}
		l, err := do(ctx, q, sql, args...)
		if err == nil && len(l) == 1 {
			tables, err = strconv.ParseInt(l[0][0], 10, 64)
		}
		return err
	})
	return tables, err
}

func (b forBackups) Beside(c *core.Ctx, id string, info plans.DatabaseInfo, size int64, write func(io.Writer) error, project string) (string, error) {
	m := b.m
	s, err := m.spot(c, id)
	if err != nil {
		return "", err
	}
	if s.database == "" {
		return "", fault.New(422, "DBS-KIND", kindName(s.kind)+" has no second place beside its content.", "Install another one for the project.")
	}
	if err := s.fits(info, size, false); err != nil {
		return "", err
	}
	name, err := m.beside(c, s, load{from: info.Database, like: s.database, write: write}, stampOf(m.now()))
	if err != nil {
		return "", err
	}
	if err := m.point(c, s, project, name); err != nil {
		return name, err
	}
	if s.x == nil {
		return name, nil
	}
	_, err = m.sibling(c, s, name, s.name+" ("+name+")", project, "")
	return name, err
}

// sibling is a connection to another database of the same server, with the
// same account and the same safety.
func (m *Module) sibling(c *core.Ctx, s *spot, database, title, project, restored string) (*Connection, error) {
	x := *s.x
	x.ID, x.secret, x.person = core.NewID(), "", c.Person.ID
	x.Database, x.Name, x.Project, x.Restored = database, short(title, 79), project, restored
	var old secret
	if s.x.secret != "" {
		k, err := m.secrets()
		if err != nil {
			return nil, err
		}
		v, err := k.Kept(c, s.x.secret)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(v), &old) != nil {
			return nil, errors.New("dbs: the stored access data cannot be read")
		}
	}
	return &x, m.add(c, &x, old)
}

// point gives the variables of a project that lead to a database the name of
// another one in the same server.
func (m *Module) point(c *core.Ctx, s *spot, project, name string) error {
	ps, ok := m.projects()
	if !ok || project == "" {
		return nil
	}
	l, err := ps.Values(c, project)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	store := func(v Value, value string) error {
		if done[v.Env+"\x00"+v.Name] {
			return nil
		}
		done[v.Env+"\x00"+v.Name] = true
		return ps.Store(c, project, v.Env, v.Name, value)
	}
	for _, a := range accessOf(Project{ID: project}, l) {
		// A name that only programs of the project know leads to a server of
		// its own, which has come with its volume.
		if a.Database != s.database || !s.f.at(a.Host, a.Port) {
			continue
		}
		base, set := strings.CutSuffix(a.Name, "HOST")
		for _, v := range l {
			if v.Env != a.Env {
				continue
			}
			if v.Name == a.Name && strings.Contains(v.Value, "/") {
				if err := store(v, renamed(v.Value, s.database, name)); err != nil {
					return err
				}
			} else if set && v.Value == s.database && slices.Contains([]string{base + "DATABASE", base + "NAME", base + "DB"}, v.Name) {
				if err := store(v, name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// renamed changes only the name of the database in an address.
func renamed(line, from, to string) string {
	end := len(line)
	if i := strings.LastIndexByte(line, '?'); i > strings.LastIndexByte(line, '@') {
		end = i
	}
	if i := strings.LastIndexByte(line[:end], '/'); i >= 0 && plain(line[i+1:end]) == from {
		return line[:i+1] + to + line[end:]
	}
	return line
}
