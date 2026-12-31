package dbs

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

func (m *Module) connectActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.take", Feature: "DBS-02", Risk: core.View}, m.take)
	core.Handle(k, core.Action{Name: "databases.test", Feature: "DBS-02", Risk: core.View}, m.test)
	core.Handle(k, core.Action{Name: "databases.connect", Feature: "DBS-02", Secret: true}, m.connect)
	core.Handle(k, core.Action{Name: "databases.forget", Feature: "DBS-02"}, m.forget)
	core.Handle(k, core.Action{Name: "databases.forget.back", Feature: "DBS-02"}, m.forgetBack)
	core.Handle(k, core.Action{Name: "databases.safety", Feature: "DBS-08"}, m.safety)
}

type TakeIn struct {
	Text string `json:"text"`
}

// TakeOut never holds the password: it stays in the line, in the browser.
type TakeOut struct {
	Kind        string   `json:"kind"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Database    string   `json:"database"`
	User        string   `json:"user"`
	TLS         string   `json:"tls"`
	File        string   `json:"file,omitempty"`
	HasPassword bool     `json:"hasPassword"`
	Options     []string `json:"options"`
}

func (m *Module) take(_ *core.Ctx, in TakeIn) (TakeOut, error) {
	p, err := takeApart(in.Text)
	if err != nil {
		return TakeOut{}, err
	}
	if p.Options == nil {
		p.Options = []string{}
	}
	return TakeOut{p.Kind, p.Host, p.Port, p.Database, p.User, p.TLS, p.File, p.Password != "", p.Options}, nil
}

type FromIn struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	Name    string `json:"name"`
}

type TunnelIn struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	Key      string `json:"key,omitempty"`
	HostKey  string `json:"hostKey,omitempty"`
}

type ConnectIn struct {
	Connection string    `json:"connection,omitempty"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Database   string    `json:"database"`
	User       string    `json:"user"`
	Password   string    `json:"password,omitempty"`
	Line       string    `json:"line,omitempty"` // instead of a password
	From       *FromIn   `json:"from,omitempty"` // instead of a password
	TLS        string    `json:"tls"`
	CA         string    `json:"ca,omitempty"`
	Tunnel     *TunnelIn `json:"tunnel,omitempty"`
	Project    string    `json:"project,omitempty"`
	Label      string    `json:"label"`
	// Anyway stores a connection that does not work at the moment.
	Anyway bool `json:"anyway,omitempty"`
}

func (in ConnectIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Connection, Name: in.Name, Project: in.Project}
}

// checkName accepts names as people write them.
func checkName(field, s string) error {
	if n := len([]rune(s)); n < 1 || n > 80 || strings.TrimSpace(s) != s || strings.ContainsFunc(s, unicode.IsControl) {
		return fault.Invalid(field, "Enter a name of 1 to 80 characters.")
	}
	return nil
}

// settle checks the wish and joins it with what is stored.
func (m *Module) settle(c *core.Ctx, in ConnectIn) (x *Connection, s secret, err error) {
	x = &Connection{ID: core.NewID(), Via: "network", State: "unknown", Bytes: -1, person: c.Person.ID}
	if in.Connection != "" {
		if x, err = m.find(c, in.Connection); err != nil {
			return nil, s, err
		}
		if x.File != "" {
			return nil, s, fault.NotFound()
		}
	}
	old := *x
	if in.Kind != db.Postgres && in.Kind != db.MySQL && in.Kind != db.MariaDB {
		return nil, s, fault.Invalid("kind", "Choose PostgreSQL, MySQL or MariaDB.")
	}
	if err := checkPlace("", in.Host, in.Port); err != nil {
		return nil, s, err
	}
	for f, v := range map[string]string{"user": in.User, "database": in.Database} {
		if v == "" || len(v) > 128 || strings.ContainsFunc(v, unicode.IsControl) {
			return nil, s, fault.Invalid(f, "Enter the name as the database knows it.")
		}
	}
	if !slices.Contains([]string{db.Plain, db.Encrypted, db.Verified}, in.TLS) {
		return nil, s, fault.Invalid("tls", "Choose how the connection is encrypted.")
	}
	if len(in.CA) > 64<<10 || len(in.Password) > 1024 {
		return nil, s, fault.Invalid("password", "This is too long.")
	}
	if in.Project != "" {
		p, err := m.project(c.Person, in.Project)
		if err != nil {
			return nil, s, err
		}
		x.ProjectName = p.Name
	}
	if !slices.Contains([]string{Production, Test, Own}, in.Label) {
		return nil, s, fault.Invalid("label", "Choose production, test or own.")
	}
	if in.Connection != "" && old.Label == Production && in.Label != Production {
		return nil, s, fault.Invalid("label", "Taking a database out of production is done in its safety settings.")
	}
	if in.Label != Production {
		// The seat belt must not come off by connecting a second time.
		if in.From != nil && in.From.Env == scr.Production {
			return nil, s, fault.Invalid("label", "This address is the one for production, so the connection has to be marked as production.")
		}
		l, err := m.query(c, `WHERE removed_at='' AND label=? AND id<>?`, Production, x.ID)
		if err != nil {
			return nil, s, err
		}
		if slices.ContainsFunc(l, func(o *Connection) bool {
			return strings.EqualFold(o.Host, in.Host) && o.Port == in.Port && o.Database == in.Database && (o.Tunnel == nil) == (in.Tunnel == nil)
		}) {
			return nil, s, fault.Invalid("label", "This database is already known as production, so this connection has to be marked as production too.")
		}
	}
	x.Name, x.Project, x.Label = in.Name, in.Project, in.Label
	x.Kind, x.Host, x.Port, x.Database, x.User, x.TLS, x.CA = in.Kind, in.Host, in.Port, in.Database, in.User, in.TLS, in.CA

	// The stored password goes only to the place for which it was entered.
	same := in.Connection != "" && old.Host == x.Host && old.Port == x.Port && old.User == x.User && sameWay(old.Tunnel, in.Tunnel) && !weaker(old.TLS, x.TLS)
	if same {
		a, err := m.address(c, &old)
		if err != nil {
			return nil, s, err
		}
		s.Password = a.Password
		if a.Via != nil {
			s.TunnelPassword, s.TunnelKey = a.Via.Password, a.Via.Key
		}
	}
	switch {
	case in.Password != "":
		s.Password = in.Password
	case in.Line != "":
		p, err := takeApart(in.Line)
		if err != nil {
			return nil, s, err
		}
		s.Password = p.Password
	case in.From != nil:
		v, err := m.fromProject(c, *in.From)
		if err != nil {
			return nil, s, err
		}
		// Only for the place that the variable names, else a person could have
		// the password of a project sent to a server of its own.
		if v.User != x.User || !m.leads(c, v, in.From.Project, x) {
			return nil, s, fault.Invalid("password", "The variable of the project belongs to another address or account. Enter the password.")
		}
		s.Password = v.Password
	}
	x.Tunnel = nil
	if t := in.Tunnel; t != nil {
		if err := checkPlace("tunnel.", t.Host, t.Port); err != nil {
			return nil, s, err
		}
		if t.User == "" || len(t.User) > 64 || strings.ContainsFunc(t.User, func(r rune) bool { return unicode.IsControl(r) || r == ' ' }) {
			return nil, s, fault.Invalid("tunnel.user", "Enter the account on the machine in between.")
		}
		if len(t.Key) > 32<<10 || len(t.Password) > 1024 || len(t.HostKey) > 8<<10 {
			return nil, s, fault.Invalid("tunnel.key", "This is too long.")
		}
		x.Tunnel = &Tunnel{t.Host, t.Port, t.User, t.HostKey}
		if t.Password != "" {
			s.TunnelPassword = t.Password
		}
		if t.Key != "" {
			s.TunnelKey = t.Key
		}
	} else {
		s.TunnelPassword, s.TunnelKey = "", ""
	}
	x.Source, x.Place = m.behind(c, x), "" // both are found anew
	return x, s, nil
}

func sameWay(a *Tunnel, b *TunnelIn) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Host == b.Host && a.Port == b.Port && a.User == b.User && a.HostKey == b.HostKey
}

// weaker tells whether a password that travelled under one protection would
// now travel under less.
func weaker(old, new string) bool {
	rank := map[string]int{db.Plain: 0, db.Encrypted: 1, db.Verified: 2}
	return rank[new] < rank[old]
}

func (m *Module) fromProject(c *core.Ctx, in FromIn) (parts, error) {
	p, err := m.project(c.Person, in.Project)
	if err != nil {
		return parts{}, err
	}
	ps, _ := m.projects()
	l, err := ps.Values(c, p.ID)
	if err != nil {
		return parts{}, err
	}
	for _, a := range accessOf(p, l) {
		if a.Env == in.Env && a.Name == in.Name {
			return a.parts, nil
		}
	}
	return parts{}, fault.New(404, "DBS-NO-VARIABLE", "The project no longer has this address.", "Enter the access data yourself.")
}

// Access is an address in the variables of a project, without its password.
type Access struct {
	Project     string `json:"project"`
	ProjectName string `json:"projectName"`
	Env         string `json:"env"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	User        string `json:"user"`
	Database    string `json:"database"`
	Host        string `json:"host"`
	Port        int    `json:"port"`

	parts parts
}

// accessOf finds whole addresses, and sets of variables such as DB_HOST,
// DB_USER and DB_PASSWORD. The name of a set is that of its host.
func accessOf(p Project, l []Value) []Access {
	out := []Access{}
	add := func(env, name string, x parts) {
		if x.Kind == "" || x.Kind == db.SQLite || x.User == "" {
			return
		}
		out = append(out, Access{p.ID, p.Name, env, name, x.Kind, x.User, x.Database, x.Host, x.Port, x})
	}
	envs := map[string]map[string]string{}
	for _, v := range l {
		if envs[v.Env] == nil {
			envs[v.Env] = map[string]string{}
		}
		envs[v.Env][v.Name] = v.Value
		if strings.Contains(v.Value, "://") || strings.Contains(v.Value, "@tcp(") {
			if x, err := takeApart(v.Value); err == nil {
				add(v.Env, v.Name, x)
			}
		}
	}
	for env, v := range envs {
		for name, host := range v {
			base, ok := strings.CutSuffix(name, "HOST")
			if !ok || host == "" || strings.Contains(host, "/") {
				continue
			}
			first := func(names ...string) string {
				for _, n := range names {
					if x := v[base+n]; x != "" {
						return x
					}
				}
				return ""
			}
			x := parts{Host: host, User: first("USER", "USERNAME"), Password: first("PASSWORD", "PASS"), Database: first("DATABASE", "NAME", "DB")}
			up := strings.ToUpper(base)
			kind := strings.ToLower(first("CONNECTION", "DIALECT", "TYPE", "ENGINE", "CLIENT", "DRIVER"))
			switch port := first("PORT"); {
			case strings.HasPrefix(up, "PG") || strings.Contains(up, "POSTGRES") || strings.Contains(kind, "postgres") || strings.Contains(kind, "pg") || port == "5432":
				x.Kind = db.Postgres
			case strings.Contains(up, "MARIA") || strings.Contains(kind, "maria"):
				x.Kind = db.MariaDB
			case strings.Contains(up, "MYSQL") || strings.Contains(kind, "mysql") || port == "3306":
				x.Kind = db.MySQL
			}
			if err := x.place(host); err != nil {
				continue
			}
			if n, ok := number(first("PORT")); ok {
				x.Port = n
			}
			add(env, name, x.finish())
		}
	}
	slices.SortFunc(out, func(a, b Access) int { return strings.Compare(a.Env+"\x00"+a.Name, b.Env+"\x00"+b.Name) })
	return out
}

func number(s string) (n int, ok bool) {
	for _, r := range s {
		if r < '0' || r > '9' || n > 65535 {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, s != ""
}

type TestOut struct {
	Steps       []db.Step    `json:"steps"`
	Hello       *db.Hello    `json:"hello,omitempty"`
	Failure     *fault.Fault `json:"failure,omitempty"`
	HostKey     string       `json:"hostKey,omitempty"`
	Certificate string       `json:"certificate,omitempty"`
	Fingerprint string       `json:"fingerprint,omitempty"`
	Account     string       `json:"account"`
	// Advice: read-only, admin, no-tls, old-version, ending-version.
	Advice []string `json:"advice"`
}

func (m *Module) test(c *core.Ctx, in ConnectIn) (TestOut, error) {
	if in.Name == "" {
		in.Name = in.Database // not decided yet
	}
	x, s, err := m.settle(c, in)
	if err != nil {
		return TestOut{}, err
	}
	return m.try(c, x, s)
}

func (m *Module) try(c *core.Ctx, x *Connection, s secret) (out TestOut, err error) {
	out = TestOut{Steps: []db.Step{}, Account: "unknown", Advice: []string{}}
	a := db.Address{Kind: x.Kind, Host: x.Host, Port: x.Port, Database: x.Database, User: x.User, Password: s.Password, TLS: x.TLS, CA: x.CA}
	if t := x.Tunnel; t != nil {
		a.Via = &db.Via{Host: t.Host, Port: t.Port, User: t.User, Password: s.TunnelPassword, Key: s.TunnelKey, HostKey: t.HostKey}
	}
	ctx, cancel := context.WithTimeout(c, 8*time.Second)
	defer cancel()
	t, err := db.Try(ctx, m.dial, a)
	if err != nil {
		return out, err
	}
	if t.Steps != nil {
		out.Steps = t.Steps
	}
	out.Hello, out.HostKey, out.Certificate, out.Fingerprint = t.Hello, t.HostKey, t.Certificate, t.Fingerprint
	if t.Failure != nil {
		out.Failure = fault.From(explain(t.Failure, x))
		return out, nil
	}
	if t.Hello == nil {
		return out, nil // only the key of the machine in between is known yet
	}
	x.take(*t.Hello)
	a.ReadOnly = true
	if ses, err := db.Connect(ctx, m.dial, a); err == nil {
		defer ses.Close()
		if d, err := dialect.For(ses.Hello); err == nil {
			if v, err := d.Standing(ctx, ses); err == nil {
				out.Account = v
			}
		}
	}
	x.Account = out.Account
	switch {
	case out.Account == "admin":
		out.Advice = append(out.Advice, "admin")
	case out.Account != "read" && x.Label == Production:
		out.Advice = append(out.Advice, "read-only")
	}
	if x.TLS == db.Plain && x.Tunnel == nil && !near(x.Host) {
		out.Advice = append(out.Advice, "no-tls")
	}
	m.dress(x)
	switch x.Support {
	case "ended":
		out.Advice = append(out.Advice, "old-version")
	case "ending":
		out.Advice = append(out.Advice, "ending-version")
	}
	return out, nil
}

func (x *Connection) take(h db.Hello) {
	x.Kind, x.Version, x.Number = h.Kind, h.Version, h.Number
}

func near(host string) bool {
	return host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1"
}

type ConnectOut struct {
	Connection *Connection `json:"connection"`
}

func (m *Module) connect(c *core.Ctx, in ConnectIn) (ConnectOut, error) {
	if err := checkName("name", in.Name); err != nil {
		return ConnectOut{}, err
	}
	x, s, err := m.settle(c, in)
	if err != nil {
		return ConnectOut{}, err
	}
	c.Note("kind", x.Kind)
	c.Note("address", x.Host)
	c.Note("account", x.User)
	c.Note("label", x.Label)
	t, err := m.try(c, x, s)
	if err != nil {
		return ConnectOut{}, err
	}
	if t.Hello == nil && t.Failure == nil {
		return ConnectOut{}, fault.New(409, "DBS-HOST-KEY", "The machine in between is not known yet.", "Compare its key and accept it first.").With("hostKey", t.HostKey)
	}
	if t.Failure != nil && !in.Anyway {
		return ConnectOut{}, t.Failure.With("steps", t.Steps)
	}
	if in.Connection == "" || x.Label == Production && x.Level == LevelFree {
		m.level(x)
	}
	x.Account = t.Account
	return ConnectOut{x}, m.add(c, x, s)
}

// level gives a new connection the safety that its label asks for.
func (m *Module) level(x *Connection) {
	x.Ask = int64(m.k.Settings.Int(setAsk))
	x.Level, x.RefuseDrop, x.RefuseAll = LevelFree, false, false
	if x.Label == Production {
		x.Level, x.RefuseDrop, x.RefuseAll = m.k.Settings.String(setLevel), true, true
	}
}

// add stores a connection with its secrets and says so.
func (m *Module) add(c *core.Ctx, x *Connection, s secret) error {
	fresh := x.secret == ""
	id, err := m.keep(c, c.Person.ID, x, s)
	if err != nil {
		return err
	}
	x.secret = id
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return m.save(tx, x) }); err != nil {
		if k, kerr := m.secrets(); fresh && kerr == nil && id != "" {
			_ = k.Drop(context.WithoutCancel(c), id)
		}
		return err
	}
	m.drop(x.ID)
	m.dress(x)
	c.Target = x.object()
	c.Emit("database.connected", core.Data{"kind": x.Kind, "label": x.Label, "project": x.Project})
	return nil
}

type OneIn struct {
	Connection string `json:"connection"`
}

func (in OneIn) Object() core.Object { return core.Object{Kind: "database", ID: in.Connection} }

// forgetFor keeps a removed connection so that it can come back.
const forgetFor = 30 * 24 * time.Hour

func (m *Module) forget(c *core.Ctx, in OneIn) (struct{}, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return struct{}{}, err
	}
	if x.File != "" {
		m.mu.Lock()
		delete(m.files, x.ID)
		m.mu.Unlock()
	} else if _, err := m.k.Records.Exec(c, `UPDATE dbs_connections SET removed_at=? WHERE id=?`, core.Now(), x.ID); err != nil {
		return struct{}{}, err
	}
	m.drop(x.ID)
	return struct{}{}, nil
}

func (m *Module) forgetBack(c *core.Ctx, in OneIn) (struct{}, error) {
	l, err := m.query(c, `WHERE id=? AND removed_at<>''`, in.Connection)
	if err != nil {
		return struct{}{}, err
	}
	if len(l) == 0 {
		return struct{}{}, fault.NotFound()
	}
	if l[0].Project != "" {
		if _, err := m.project(c.Person, l[0].Project); err != nil {
			return struct{}{}, err
		}
	}
	c.Target = l[0].object()
	_, err = m.k.Records.Exec(c, `UPDATE dbs_connections SET removed_at='' WHERE id=?`, in.Connection)
	return struct{}{}, err
}

type SafetyIn struct {
	Connection string `json:"connection"`
	Name       string `json:"name"`
	Label      string `json:"label"`
	Level      string `json:"level"`
	Ask        int64  `json:"ask"`
	RefuseDrop bool   `json:"refuseDrop"`
	RefuseAll  bool   `json:"refuseAll"`
}

func (in SafetyIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Connection, Name: in.Name}
}

func (m *Module) safety(c *core.Ctx, in SafetyIn) (ConnectOut, error) {
	x, err := m.named(c, in.Connection, in.Name)
	if err != nil {
		return ConnectOut{}, err
	}
	switch {
	case x.File != "":
		return ConnectOut{}, fault.NotFound()
	case !slices.Contains([]string{Production, Test, Own}, in.Label):
		return ConnectOut{}, fault.Invalid("label", "Choose production, test or own.")
	case !slices.Contains([]string{LevelRead, LevelCheck, LevelFree}, in.Level):
		return ConnectOut{}, fault.Invalid("level", "Choose only reading, check first, or free.")
	case in.Ask < 1 || in.Ask > 1_000_000:
		return ConnectOut{}, fault.Invalid("ask", "Enter a number from 1 to 1,000,000.")
	case in.Label == Production && in.Level == LevelFree:
		// The setting for production knows only these two (DBS-R1).
		return ConnectOut{}, fault.Invalid("level", "On production, changes are checked first or refused.")
	}
	c.Note("before", x.Level)
	c.Note("after", in.Level)
	x.Label, x.Level, x.Ask, x.RefuseDrop, x.RefuseAll = in.Label, in.Level, in.Ask, in.RefuseDrop, in.RefuseAll
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return m.save(tx, x) }); err != nil {
		return ConnectOut{}, err
	}
	m.drop(x.ID) // open sessions still have the former safety
	return ConnectOut{x}, nil
}

// clean removes what has had its time.
func (m *Module) clean(ctx context.Context) error {
	now := core.FormatTime(m.now())
	l, err := m.query(ctx, `WHERE removed_at<>'' AND removed_at<?`, core.FormatTime(m.now().Add(-forgetFor)))
	if err != nil {
		return err
	}
	for _, x := range l {
		if x.secret != "" {
			k, err := m.secrets()
			if err != nil {
				return err
			}
			if err := k.Drop(ctx, x.secret); err != nil {
				return err
			}
		}
		if err := m.erase(ctx, x.ID); err != nil {
			return err
		}
	}
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM dbs_passes WHERE until<?`, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM dbs_history WHERE at<?`, core.FormatTime(m.now().Add(-90*24*time.Hour))); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM dbs_copies WHERE until<?`, now)
		return err
	})
}

func (m *Module) erase(ctx context.Context, id string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"dbs_connections WHERE id", "dbs_drafts WHERE connection", "dbs_history WHERE connection", "dbs_copies WHERE connection", "dbs_passes WHERE connection"} {
			if _, err := tx.Exec(`DELETE FROM `+t+`=?`, id); err != nil { //nolint:gosec // the names stand in this file
				return err
			}
		}
		return nil
	})
}
