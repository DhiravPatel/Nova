package dbs

import (
	"context"
	"database/sql"
	"net"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
)

// Reaching a database from the own computer (DBS-20): the port stays closed,
// a tunnel through SSH leads to it, and each person has an account of its own
// that ends together with the access to NOVA.

func (m *Module) homeActions() {
	core.Handle(m.k, core.Action{Name: "databases.home", Feature: "DBS-20", Risk: core.View}, m.home)
	core.Handle(m.k, core.Action{Name: "databases.home.make", Feature: "DBS-20", Risk: core.Change, Secret: true}, m.homeMake)
	core.Handle(m.k, core.Action{Name: "databases.home.end", Feature: "DBS-20", Risk: core.Change}, m.homeEnd)
	core.Handle(m.k, core.Action{Name: "databases.home.test", Feature: "DBS-20", Risk: core.View}, m.homeTest)
}

const homesEvery = 10 * time.Minute

type SSH struct {
	Host    string `json:"host"` // "" if NOVA does not know it
	Port    int    `json:"port"`
	Account string `json:"account"`
}

type HomeOut struct {
	Open    bool     `json:"open"` // DBS-20-E1
	Address string   `json:"address"`
	Port    int      `json:"port"`
	SSH     SSH      `json:"ssh"`
	Account string   `json:"account,omitempty"`
	Until   string   `json:"until,omitempty"`
	Clients []string `json:"clients"`
	Tunnel  string   `json:"tunnel"`
	// Can tells whether NOVA may make accounts in this database.
	Can bool `json:"can"`
}

// clients can open a tunnel by themselves, except the last one.
var clients = map[string][]string{
	db.Postgres: {"dbeaver", "datagrip", "tableplus", "pgadmin", "beekeeper", "command"},
	db.MySQL:    {"dbeaver", "datagrip", "tableplus", "workbench", "beekeeper", "command"},
}

type homeRow struct{ connection, person, account, host, until string }

func (m *Module) homes(ctx context.Context, where string, args ...any) ([]homeRow, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT connection, person, account, host, until FROM dbs_homes `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []homeRow{}
	for rows.Next() {
		var h homeRow
		if err := rows.Scan(&h.connection, &h.person, &h.account, &h.host, &h.until); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (m *Module) homeOf(c *core.Ctx, id string) (*Connection, *homeRow, error) {
	x, err := m.find(c, id)
	if err != nil {
		return nil, nil, err
	}
	if x.File != "" || x.Tunnel != nil {
		return nil, nil, fault.New(422, "DBS-NOT-HERE", "This database is not a server on this machine.", "Reach it the way its own server offers.")
	}
	l, err := m.homes(c, `WHERE connection=? AND person=?`, x.ID, c.Person.ID)
	if err != nil || len(l) == 0 {
		return x, nil, err
	}
	return x, &l[0], nil
}

func (m *Module) opened(c *core.Ctx, x *Connection) bool {
	l, _ := m.server(c, false)
	return slices.ContainsFunc(l, func(f Found) bool { return f.Open && (f.at(x.Host, x.Port) || f.ID == x.Source) })
}

func (m *Module) home(c *core.Ctx, in OneIn) (HomeOut, error) {
	out := HomeOut{Clients: []string{}}
	x, h, err := m.homeOf(c, in.Connection)
	if err != nil {
		return out, err
	}
	m.follow(c, x)
	kind := x.Kind
	if kind == db.MariaDB {
		kind = db.MySQL
	}
	out.Clients = append(out.Clients, clients[kind]...)
	out.Open, out.Address, out.Port = m.opened(c, x), x.Host, x.Port
	if near(x.Host) {
		out.Address = "127.0.0.1"
	}
	out.SSH = SSH{Port: 22, Account: c.Person.Account}
	if at, ok := core.Use[func(*core.Ctx) (string, int)](m.k, "ins.address"); ok {
		out.SSH.Host, out.SSH.Port = at(c)
	}
	if out.SSH.Host == "" {
		out.SSH.Host, _ = os.Hostname()
	}
	out.Tunnel = tunnel(out)
	if h != nil {
		out.Account, out.Until = h.account, h.until
	}
	out.Can = x.Account == "admin" || m.hasPower(c, x)
	return out, nil
}

// tunnel is the one command for programs that have no tunnel of their own. The
// own computer may run a database itself, so another port is used there.
func tunnel(h HomeOut) string {
	local := h.Port + 10000
	if local > 65535 {
		local = h.Port - 10000
	}
	at := net.JoinHostPort(h.Address, strconv.Itoa(h.Port))
	port := ""
	if h.SSH.Port != 22 {
		port = "-p " + strconv.Itoa(h.SSH.Port) + " "
	}
	return "ssh -N -L 127.0.0.1:" + strconv.Itoa(local) + ":" + at + " " + port + h.SSH.Account + "@" + h.SSH.Host
}

type HomeMakeIn struct {
	Connection string `json:"connection"`
	Rights     string `json:"rights"` // read, write
	Days       int    `json:"days,omitempty"`
}

func (in HomeMakeIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type HomeMakeOut struct {
	User     string `json:"user"`
	Password string `json:"password"` // shown once
	Until    string `json:"until,omitempty"`
}

func (m *Module) homeMake(c *core.Ctx, in HomeMakeIn) (HomeMakeOut, error) {
	out := HomeMakeOut{}
	x, h, err := m.homeOf(c, in.Connection)
	if err != nil {
		return out, err
	}
	if in.Days < 0 || in.Days > 365 {
		return out, fault.Invalid("days", "Choose up to 365 days.")
	}
	kind := map[string]string{"read": "read", "write": "app"}[in.Rights]
	switch {
	case kind == "":
		return out, fault.Invalid("rights", "Choose reading or writing.")
	case in.Rights == "write" && !c.MayAt("databases.write", x.place()):
		return out, fault.Forbidden("databases.write")
	case x.Level == LevelRead && in.Rights == "write":
		return out, readOnly(x)
	case h != nil:
		return out, fault.New(409, "DBS-HOME-THERE", "You already have an account for this.", "End it first to get a new one.")
	case m.opened(c, x):
		return out, fault.Spec("DBS-20-E1").With("port", x.Port)
	}
	y, err := m.keeper(c, x)
	if err != nil {
		return out, err
	}
	g, err := m.grantOf(x, dialect.Grant{Kind: kind, Future: true})
	if err != nil {
		return out, err
	}
	until := time.Time{}
	if in.Days > 0 {
		until = m.now().AddDate(0, 0, in.Days)
		out.Until = core.FormatTime(until)
	}
	who := dialect.Who{Name: "nova_home_" + randomName(8)}
	c.Note("rights", in.Rights)
	c.Note("account", who.Name)
	// Recorded first: an account without a record would never end.
	if _, err := m.k.Records.Exec(c, `INSERT INTO dbs_homes VALUES (?,?,?,?,?,?)`, x.ID, c.Person.ID, who.Name, who.Host, out.Until, core.Now()); err != nil {
		return out, err
	}
	pass, _, err := m.create(c, y, who, g, until)
	if err != nil {
		if _, derr := m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM dbs_homes WHERE connection=? AND person=?`, x.ID, c.Person.ID); derr != nil {
			m.k.Log.Warn("an account is still in the records", "err", derr)
		}
		return HomeMakeOut{}, err
	}
	out.User, out.Password = who.Name, pass
	c.Emit("database.account-changed", core.Data{"account": who.Name, "kind": "created"})
	return out, nil
}

// keeper is the connection with an account that may manage others. It serves
// NOVA for this one purpose, so a level that only reads does not stop it.
func (m *Module) keeper(c *core.Ctx, x *Connection) (*Connection, error) {
	y := *x
	y.power = m.hasPower(c, x)
	if !y.power && y.Account != "admin" {
		return nil, fault.New(403, "DBS-NOT-ADMIN", "The account of this connection may not manage accounts.", "Use a connection whose account is an administrator of the database.")
	}
	y.Level = LevelFree
	return &y, nil
}

func (m *Module) homeEnd(c *core.Ctx, in OneIn) (struct{}, error) {
	x, h, err := m.homeOf(c, in.Connection)
	if err != nil {
		return struct{}{}, err
	}
	if h == nil {
		return struct{}{}, fault.NotFound()
	}
	return struct{}{}, m.dropHome(c, x, *h)
}

func (m *Module) dropHome(c *core.Ctx, x *Connection, h homeRow) error {
	y, err := m.keeper(c, x)
	if err != nil {
		return err
	}
	there := false
	if err := m.look(c, y, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		l, err := d.Accounts(ctx, s)
		there = slices.ContainsFunc(l, func(a dialect.Account) bool { return a.Name == h.account })
		// Whoever is connected with it goes, too.
		return err
	}); err != nil {
		return err
	}
	if there {
		if err := m.dropAccount(c, y, dialect.Who{Name: h.account, Host: h.host}, dialect.Who{}); err != nil {
			return err
		}
	}
	_, err = m.k.Records.Exec(c, `DELETE FROM dbs_homes WHERE connection=? AND person=?`, h.connection, h.person)
	return err
}

type HomeTestOut struct {
	Arrived bool `json:"arrived"`
}

func (m *Module) homeTest(c *core.Ctx, in OneIn) (out HomeTestOut, err error) {
	x, h, err := m.homeOf(c, in.Connection)
	if err != nil {
		return out, err
	}
	if h == nil {
		return out, fault.NotFound()
	}
	y, err := m.keeper(c, x)
	if err != nil {
		return out, err
	}
	l, err := m.activity(c, y)
	out.Arrived = slices.ContainsFunc(l, func(a dialect.Activity) bool { return a.User == h.account })
	return out, err
}

// endHomes ends the accounts of people who left and those whose time is over.
func (m *Module) endHomes(ctx context.Context) {
	l, err := m.homes(ctx, ``)
	if err != nil {
		m.k.Log.Warn("the accounts for own computers were not checked", "err", err)
		return
	}
	people, ok := core.Use[interface {
		Person(ctx context.Context, id string) (*core.Person, error)
	}](m.k, "iam")
	now := core.FormatTime(m.now())
	for _, h := range l {
		over := h.until != "" && h.until <= now
		if !over && ok {
			p, err := people.Person(ctx, h.person)
			over = err == nil && (p == nil || p.State != "active") || err != nil && fault.From(err).Code == "NOT-FOUND"
		}
		if !over {
			continue
		}
		x, err := m.query(ctx, `WHERE id=?`, h.connection)
		if err != nil {
			return
		}
		if len(x) == 0 {
			_ = m.k.Tx(ctx, func(tx *sql.Tx) error {
				_, err := tx.Exec(`DELETE FROM dbs_homes WHERE connection=?`, h.connection)
				return err
			})
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		c := m.k.System(cctx, "databases.home.end", "DBS-20")
		c.Target = x[0].object()
		if err := m.dropHome(c, x[0], h); err != nil {
			m.k.Log.Warn("an account of a person who left is still in a database; it is tried again", "account", h.account, "err", err)
		}
		cancel()
	}
}
