package dbs

import (
	"context"
	"crypto/rand"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
)

func (m *Module) accountActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.accounts", Feature: "DBS-12", Risk: core.View, Fresh: core.No}, m.accounts)
	core.Handle(k, core.Action{Name: "databases.account.make", Feature: "DBS-12", Secret: true}, m.accountMake)
	core.Handle(k, core.Action{Name: "databases.account.grant", Feature: "DBS-12"}, m.accountGrant)
	core.Handle(k, core.Action{Name: "databases.account.password", Feature: "DBS-12", Secret: true}, m.accountPassword)
	core.Handle(k, core.Action{Name: "databases.account.lock", Feature: "DBS-12"}, m.accountLock)
	core.Handle(k, core.Action{Name: "databases.account.remove", Feature: "DBS-12"}, m.accountRemove)
}

// Names of accounts that NOVA creates or changes. Others are shown only.
var accountRule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.@-]{0,30}$`)

type AccountsOut struct {
	Accounts []dialect.Account `json:"accounts"`
	Admin    bool              `json:"admin"` // this connection may change accounts
}

func (m *Module) accountsOf(c *core.Ctx, x *Connection) (l []dialect.Account, standing string, err error) {
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		if standing, err = d.Standing(ctx, s); err != nil {
			return err
		}
		l, err = d.Accounts(ctx, s)
		return err
	})
	return l, standing, err
}

func (m *Module) accounts(c *core.Ctx, in OneIn) (AccountsOut, error) {
	out := AccountsOut{Accounts: []dialect.Account{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if x.Kind == db.SQLite {
		return out, noAccounts()
	}
	x.power = m.hasPower(c, x)
	l, standing, err := m.accountsOf(c, x)
	out.Accounts, out.Admin = append(out.Accounts, l...), standing == "admin"
	return out, err
}

func noAccounts() error {
	return fault.New(422, "DBS-NO-ACCOUNTS", "A database in a file has no accounts.", "Who may open the file decides who sees the content.")
}

type KeepFor struct {
	Project  string `json:"project"`
	Env      string `json:"env"`
	Variable string `json:"variable"`
}

type AccountIn struct {
	Connection string `json:"connection"`
	Name       string `json:"name"`
	Host       string `json:"host,omitempty"`
}

func (in AccountIn) Object() core.Object {
	return core.Object{Kind: "database-account", ID: in.Connection, Name: in.Name}
}
func (in AccountIn) who() dialect.Who { return dialect.Who{Name: in.Name, Host: in.Host} }

type AccountMakeIn struct {
	AccountIn
	Grant dialect.Grant `json:"grant"`
	Until string        `json:"until,omitempty"`
	// KeepFor gives the whole address to a project; then nobody has to see it.
	KeepFor *KeepFor `json:"keepFor,omitempty"`
}

type AccountMakeOut struct {
	// Password is shown once, if it went nowhere.
	Password string `json:"password,omitempty"`
	Variable string `json:"variable,omitempty"`
	// Notes: open-schema, later-tables:<owner>.
	Notes []string `json:"notes"`
}

// admin prepares a change of accounts.
func (m *Module) admin(c *core.Ctx, in AccountIn) (*Connection, []dialect.Account, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return nil, nil, err
	}
	c.Target = core.Object{Kind: "database-account", ID: x.ID, Name: in.Name, Project: x.Project}
	c.Note("connection", x.Name)
	if x.Kind == db.SQLite {
		return nil, nil, noAccounts()
	}
	if !accountRule.MatchString(in.Name) || len(in.Host) > 255 {
		return nil, nil, fault.Invalid("name", "Use up to 31 letters, digits and underscores, and begin with a letter.")
	}
	if x.Level == LevelRead {
		return nil, nil, readOnly(x)
	}
	x.power = m.hasPower(c, x)
	l, standing, err := m.accountsOf(c, x)
	if err != nil {
		return nil, nil, err
	}
	if standing != "admin" {
		return nil, nil, fault.New(403, "DBS-NOT-ADMIN", "The account of this connection may not manage accounts.", "Use a connection whose account is an administrator of the database.")
	}
	return x, l, nil
}

func same(l []dialect.Account, w dialect.Who) int {
	return slices.IndexFunc(l, func(a dialect.Account) bool { return a.Name == w.Name && (w.Host == "" || a.Host == w.Host) })
}

// known returns an existing account that may be changed.
func known(l []dialect.Account, w dialect.Who) (dialect.Account, error) {
	i := same(l, w)
	switch {
	case i < 0:
		return dialect.Account{}, fault.NotFound()
	case l[i].System:
		return dialect.Account{}, fault.New(409, "DBS-SYSTEM-ACCOUNT", "This account belongs to the database itself.", "It is shown, and changing it could stop the database.")
	}
	return l[i], nil
}

func myself(a dialect.Account) error {
	if a.Me {
		return fault.New(409, "DBS-OWN-ACCOUNT", "This connection uses this account, so NOVA would lock itself out.", "Use another connection for that.")
	}
	return nil
}

const passLetters = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// newPassword has only letters and digits, so it fits into every address.
func newPassword() (string, error) {
	b := make([]byte, 28)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passLetters))))
		if err != nil {
			return "", err
		}
		b[i] = passLetters[n.Int64()]
	}
	return string(b), nil
}

// steps runs statements about accounts, together where the database can.
func (m *Module) steps(ctx context.Context, s *db.Session, x *Connection, l []dialect.Statement) error {
	out := []dialect.Step{}
	for _, q := range l {
		out = append(out, dialect.Step{Statement: q, Outside: x.Kind != db.Postgres})
	}
	_, err := dialect.Perform(ctx, s, out, nil)
	return err
}

func (m *Module) grantOf(x *Connection, g dialect.Grant) (dialect.Grant, error) {
	if !slices.Contains([]string{"app", "read", "own"}, g.Kind) {
		return g, fault.Invalid("grant", "Choose application, read-only or own.")
	}
	if len(g.Schemas) > 100 || len(g.Tables) > 1000 {
		return g, fault.Invalid("grant", "These are too many single rights.")
	}
	if g.Database == "" {
		g.Database = x.Database
	}
	if x.Kind == db.Postgres && g.Database != x.Database {
		return g, fault.Invalid("grant", "PostgreSQL gives rights only in the database of the connection. Connect to the other one.")
	}
	return g, nil
}

// create makes an account with rights. Everything of it goes if a part fails.
func (m *Module) create(c *core.Ctx, x *Connection, w dialect.Who, g dialect.Grant, until time.Time) (password string, notes []string, err error) {
	notes = []string{}
	if password, err = newPassword(); err != nil {
		return "", notes, err
	}
	return password, notes, m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		q, err := d.CreateAccount(w, password)
		if err != nil {
			return err
		}
		l := []dialect.Statement{q}
		if !until.IsZero() {
			if q, err = d.Until(w, until); err != nil {
				return err
			}
			l = append(l, q)
		}
		r, err := d.Grants(ctx, s, w, g)
		if err != nil {
			return err
		}
		if len(r.Open) > 0 {
			notes = append(notes, "open-schema")
		}
		for _, o := range r.Owners {
			notes = append(notes, "later-tables:"+o)
		}
		if err = m.steps(ctx, s, x, append(l, r.Statements...)); err != nil && x.Kind != db.Postgres {
			// Here each statement counts by itself, so the half account goes.
			if drop, derr := d.DropAccount(w); derr == nil && !db.Is(err, db.FailUnique) {
				_ = m.steps(context.WithoutCancel(ctx), s, x, drop)
			}
		}
		return err
	})
}

func (m *Module) accountMake(c *core.Ctx, in AccountMakeIn) (AccountMakeOut, error) {
	out := AccountMakeOut{Notes: []string{}}
	x, l, err := m.admin(c, in.AccountIn)
	if err != nil {
		return out, err
	}
	if same(l, in.who()) >= 0 {
		return out, fault.Invalid("name", "There is already an account with this name.")
	}
	g, err := m.grantOf(x, in.Grant)
	if err != nil {
		return out, err
	}
	until, err := untilOf(in.Until, m.now())
	if err != nil {
		return out, err
	}
	if k := in.KeepFor; k != nil {
		if _, err := m.project(c.Person, k.Project); err != nil {
			return out, err
		}
	}
	c.Note("rights", g.Kind)
	pass, notes, err := m.create(c, x, in.who(), g, until)
	if err != nil {
		return out, err
	}
	out.Notes = notes
	c.Emit("database.account-changed", core.Data{"account": in.Name, "kind": "created"})
	if k := in.KeepFor; k != nil {
		ps, _ := m.projects()
		if err := ps.Store(c, k.Project, k.Env, k.Variable, addressLine(x, in.Name, pass, g.Database)); err != nil {
			// The account exists. Without its password it would be of no use.
			out.Password = pass
			out.Notes = append(out.Notes, "not-stored")
			return out, nil //nolint:nilerr // told in the notes
		}
		out.Variable = k.Variable
		return out, nil
	}
	out.Password = pass
	return out, nil
}

func untilOf(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || !t.After(now) || t.After(now.AddDate(5, 0, 0)) {
		return time.Time{}, fault.Invalid("until", "Choose a day in the next five years.")
	}
	return t, nil
}

// addressLine is the form that nearly all programs read.
func addressLine(x *Connection, user, pass, database string) string {
	u := url.URL{Scheme: map[string]string{db.Postgres: "postgresql", db.MySQL: "mysql", db.MariaDB: "mysql"}[x.Kind], User: url.UserPassword(user, pass), Host: net.JoinHostPort(x.Host, strconv.Itoa(x.Port)), Path: "/" + database}
	if x.Kind == db.Postgres && x.TLS != db.Plain {
		u.RawQuery = "sslmode=" + map[string]string{db.Encrypted: "require", db.Verified: "verify-full"}[x.TLS]
	}
	return u.String()
}

type AccountGrantIn struct {
	AccountIn
	Grant dialect.Grant `json:"grant"`
}

type NotesOut struct {
	Notes []string `json:"notes"`
}

func (m *Module) accountGrant(c *core.Ctx, in AccountGrantIn) (NotesOut, error) {
	out := NotesOut{Notes: []string{}}
	x, l, err := m.admin(c, in.AccountIn)
	if err != nil {
		return out, err
	}
	a, err := known(l, in.who())
	if err == nil {
		err = myself(a)
	}
	if err != nil {
		return out, err
	}
	g, err := m.grantOf(x, in.Grant)
	if err != nil {
		return out, err
	}
	c.Note("before", a.Kind)
	c.Note("after", g.Kind)
	if err := m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		r, err := d.Grants(ctx, s, dialect.Who{Name: a.Name, Host: a.Host}, g)
		if err != nil {
			return err
		}
		if len(r.Open) > 0 {
			out.Notes = append(out.Notes, "open-schema")
		}
		for _, o := range r.Owners {
			out.Notes = append(out.Notes, "later-tables:"+o)
		}
		return m.steps(ctx, s, x, r.Statements)
	}); err != nil {
		return NotesOut{Notes: []string{}}, err
	}
	c.Emit("database.account-changed", core.Data{"account": in.Name, "kind": "rights"})
	return out, nil
}

// Usage is a place that knows the password of an account.
type Usage struct {
	Kind        string `json:"kind"` // connection, variable
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	Env         string `json:"env,omitempty"`

	line string
}

// usages finds who uses an account of this database, as far as NOVA knows.
// hidden counts those that the person may not see.
func (m *Module) usages(c *core.Ctx, x *Connection, account string) (l []Usage, hidden int, err error) {
	l = []Usage{}
	all, err := m.query(c, `WHERE removed_at=''`)
	if err != nil {
		return nil, 0, err
	}
	mine, err := m.seen(c, c.Person)
	if err != nil {
		return nil, 0, err
	}
	for _, o := range all {
		if o.User != account || !samePlace(o.Host, x.Host) || o.Port != x.Port {
			continue
		}
		if !slices.ContainsFunc(mine, func(y *Connection) bool { return y.ID == o.ID }) {
			hidden++
			continue
		}
		l = append(l, Usage{Kind: "connection", ID: o.ID, Name: o.Name, Project: o.Project})
	}
	ps, ok := m.projects()
	if !ok {
		return l, hidden, nil
	}
	for _, p := range ps.Seen(c.Person) {
		v, err := ps.Values(c, p.ID)
		if err != nil {
			return nil, 0, err
		}
		for _, a := range accessOf(p, v) {
			if a.User != account || !samePlace(a.Host, x.Host) || a.Port != x.Port {
				continue
			}
			u := Usage{Kind: "variable", Name: a.Name, Project: p.ID, ProjectName: p.Name, Env: a.Env}
			for _, w := range v {
				if w.Env == a.Env && w.Name == a.Name && strings.Contains(w.Value, "@") {
					u.line = w.Value
				}
			}
			l = append(l, u)
		}
	}
	return l, hidden, nil
}

// samePlace does not take all of 127.0.0.0/8 for one: at 127.0.0.2 somebody
// else on this server may listen and wait for a password.
func samePlace(a, b string) bool {
	self := func(s string) bool { return strings.EqualFold(s, "localhost") || s == "127.0.0.1" || s == "::1" }
	return strings.EqualFold(a, b) || self(a) && self(b)
}

type AccountPasswordIn struct {
	AccountIn
	// Everywhere also stores it in the connections and variables that use it.
	Everywhere bool `json:"everywhere,omitempty"`
	// Anyway changes it only in the database; the others stop working.
	Anyway bool `json:"anyway,omitempty"`
}

type AccountPasswordOut struct {
	Password string  `json:"password,omitempty"`
	Updated  []Usage `json:"updated"` // programs of these projects need a restart
	Left     []Usage `json:"left"`    // could not be changed by NOVA
}

func (m *Module) accountPassword(c *core.Ctx, in AccountPasswordIn) (AccountPasswordOut, error) {
	out := AccountPasswordOut{Updated: []Usage{}, Left: []Usage{}}
	x, l, err := m.admin(c, in.AccountIn)
	if err != nil {
		return out, err
	}
	a, err := known(l, in.who())
	if err != nil {
		return out, err
	}
	if a.Password == "outside" {
		return out, fault.New(409, "DBS-OUTSIDE", "This account proves itself in another way, not by a password.", "It is managed outside of the database.")
	}
	uses, hidden, err := m.usages(c, x, in.Name)
	if err != nil {
		return out, err
	}
	if n := len(uses) + hidden; n > 0 && !in.Anyway && !in.Everywhere {
		f := fault.Spec("DBS-12-E2").With("uses", uses).With("hidden", hidden)
		f.Message = strconv.Itoa(n) + " places use this password."
		if n == 1 {
			f.Message = "One place uses this password."
		}
		return out, f
	}
	if a.Me && !in.Everywhere {
		return out, myself(a)
	}
	pass, err := newPassword()
	if err != nil {
		return out, err
	}
	if err := m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		q, err := d.SetPassword(dialect.Who{Name: a.Name, Host: a.Host}, pass)
		if err != nil {
			return err
		}
		return m.steps(ctx, s, x, []dialect.Statement{q})
	}); err != nil {
		return out, err
	}
	c.Emit("database.account-changed", core.Data{"account": in.Name, "kind": "password"})
	if !in.Everywhere {
		out.Password = pass
		return out, nil
	}
	ps, _ := m.projects()
	for _, u := range uses {
		err := error(fault.NotFound())
		switch {
		case u.Kind == "connection":
			err = m.renew(c, u.ID, pass)
		case u.line != "":
			if old, perr := takeApart(u.line); perr == nil && old.Password != "" {
				// Only the password changes; options and the form stay.
				err = ps.Store(c, u.Project, u.Env, u.Name, swap(u.line, old.Password, pass))
			}
		}
		if err != nil {
			out.Left = append(out.Left, u)
		} else {
			out.Updated = append(out.Updated, u)
		}
	}
	if len(out.Left) > 0 || hidden > 0 {
		out.Password = pass // somebody has to enter it
	}
	return out, nil
}

// swap replaces the password in an address, where it stands before the last @.
func swap(line, old, new string) string {
	for _, o := range []string{old, url.QueryEscape(old), url.PathEscape(old), url.UserPassword("", old).String()[1:]} {
		if i := strings.LastIndex(line, ":"+o+"@"); i >= 0 {
			return line[:i+1] + new + line[i+1+len(o):]
		}
	}
	return line
}

func (m *Module) renew(c *core.Ctx, id, pass string) error {
	l, err := m.query(c, `WHERE id=?`, id)
	if err != nil || len(l) == 0 {
		return err
	}
	a, err := m.address(c, l[0])
	if err != nil {
		return err
	}
	s := secret{Password: pass}
	if a.Via != nil {
		s.TunnelPassword, s.TunnelKey = a.Via.Password, a.Via.Key
	}
	_, err = m.keep(c, c.Person.ID, l[0], s)
	m.drop(id)
	return err
}

type AccountLockIn struct {
	AccountIn
	Lock bool `json:"lock"`
}

func (m *Module) accountLock(c *core.Ctx, in AccountLockIn) (struct{}, error) {
	x, l, err := m.admin(c, in.AccountIn)
	if err != nil {
		return struct{}{}, err
	}
	a, err := known(l, in.who())
	if err == nil {
		err = myself(a)
	}
	if err != nil {
		return struct{}{}, err
	}
	c.Note("lock", in.Lock)
	if err := m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		q, err := d.Lock(dialect.Who{Name: a.Name, Host: a.Host}, in.Lock)
		if err != nil {
			return err
		}
		return m.steps(ctx, s, x, []dialect.Statement{q})
	}); err != nil {
		return struct{}{}, err
	}
	c.Emit("database.account-changed", core.Data{"account": in.Name, "kind": map[bool]string{true: "locked", false: "unlocked"}[in.Lock]})
	return struct{}{}, nil
}

type AccountRemoveIn struct {
	AccountIn
	To     string `json:"to,omitempty"` // takes over what it owns
	Anyway bool   `json:"anyway,omitempty"`
}

func (m *Module) accountRemove(c *core.Ctx, in AccountRemoveIn) (struct{}, error) {
	x, l, err := m.admin(c, in.AccountIn)
	if err != nil {
		return struct{}{}, err
	}
	a, err := known(l, in.who())
	if err == nil {
		err = myself(a)
	}
	if err != nil {
		return struct{}{}, err
	}
	c.Note("before", a.Kind)
	if a.Owns > 0 && in.To == "" {
		f := fault.Spec("DBS-12-E1").With("owns", a.Owns)
		f.Message = "This account owns " + strconv.Itoa(a.Owns) + " objects."
		return struct{}{}, f
	}
	var to dialect.Account
	if in.To != "" {
		if to, err = known(l, dialect.Who{Name: in.To}); err != nil {
			return struct{}{}, err
		}
	}
	if !in.Anyway {
		if uses, hidden, err := m.usages(c, x, in.Name); err != nil {
			return struct{}{}, err
		} else if len(uses)+hidden > 0 {
			return struct{}{}, fault.New(409, "DBS-ACCOUNT-USED", "Something still uses this account and would stop working.", "Give it another account first.").With("uses", uses).With("hidden", hidden)
		}
	}
	return struct{}{}, m.dropAccount(c, x, dialect.Who{Name: a.Name, Host: a.Host}, dialect.Who{Name: to.Name, Host: to.Host})
}

func (m *Module) dropAccount(c *core.Ctx, x *Connection, w, to dialect.Who) error {
	if err := m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		l := []dialect.Statement{}
		if to.Name != "" {
			q, err := d.Handover(w, to)
			if err != nil {
				return err
			}
			l = append(l, q...)
		}
		q, err := d.DropAccount(w)
		if err != nil {
			return err
		}
		return m.steps(ctx, s, x, append(l, q...))
	}); err != nil {
		return err
	}
	c.Emit("database.account-changed", core.Data{"account": w.Name, "kind": "removed"})
	return nil
}
