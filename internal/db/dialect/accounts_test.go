package dialect

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/fault"
)

// as signs in with another account.
func (p place) as(name, password string) place {
	a := p.a
	a.User, a.Password = name, password
	return enter(p.t, p.open, a)
}

// refused signs in and expects to be sent away.
func (p place) refused(name, password string) {
	p.t.Helper()
	a := p.a
	a.User, a.Password = name, password
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := db.Connect(ctx, dbtest.Part(p.t, p.open, nil), a)
	if err == nil {
		s.Close()
		p.t.Errorf("%s gets in", name)
	} else if !db.Is(err, db.FailPassword, db.FailDenied) {
		p.t.Errorf("%s: %v", name, err)
	}
}

func (p place) send(l ...Statement) {
	p.t.Helper()
	for _, s := range l {
		p.run(s.SQL, s.Args...)
	}
}

func (p place) denied(sql string) {
	p.t.Helper()
	if _, err := p.s.All(context.Background(), db.Query{SQL: sql, TimeoutMs: 10_000}); !db.Is(err, db.FailDenied, db.FailTable) {
		p.t.Errorf("%s: %v", sql, err)
	}
}

func must[T any](t testing.TB) func(T, error) T {
	return func(x T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
}

func code(err error) string {
	if f := fault.From(err); f != nil {
		return f.Code
	}
	return ""
}

func TestDBS12_StoredPasswords(t *testing.T) {
	// Made with "openssl passwd -5".
	for _, x := range [][3]string{
		{"Hello world!", "saltstring", "5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
		{strings.Repeat("x", 70), "0123456789abcdef", "PtktarChupU2HspS5L2tzUZeyI7SEI/LGbCZCyq.ic5"},
	} {
		if s := cachingSHA2(x[0], x[1]); s != "$A$005$"+x[1]+x[2] {
			t.Error(s)
		}
	}
	if s := nativeHash("password"); s != "*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19" {
		t.Error(s)
	}
	for _, s := range []string{"short", "pässword1", "with\nline1", strings.Repeat("x", 201)} {
		if password(s) == nil {
			t.Errorf("%q is taken", s)
		}
	}
}

func servers(t *testing.T, f func(p place)) {
	everywhere(t, func(p place) {
		if p.d.lite() {
			if _, err := p.d.CreateAccount(Who{Name: "x"}, "password1"); code(err) != "DBS-NO-ACCOUNTS" {
				t.Error(err)
			}
			if l, err := p.d.Accounts(context.Background(), p.s); err != nil || l == nil || len(l) != 0 {
				t.Error(l, err)
			}
			return
		}
		f(p)
	})
}

func (p place) account(name string) Account {
	p.t.Helper()
	for _, a := range must[[]Account](p.t)(p.d.Accounts(context.Background(), p.s)) {
		if a.Name == name {
			return a
		}
	}
	p.t.Fatalf("no account %s", name)
	return Account{}
}

func TestDBS12_NewAccounts(t *testing.T) {
	servers(t, func(p place) {
		t, d, ctx := p.t, p.d, context.Background()
		id := "id INT AUTO_INCREMENT PRIMARY KEY"
		if d.pg() {
			id = "id serial PRIMARY KEY"
		}
		p.run("CREATE TABLE one (" + id + ", s TEXT)")
		// Names are unique on the whole server, which the tests share.
		app, read, own := Who{Name: `ä"b` + "`c'" + p.a.Database}, Who{Name: "read_" + p.a.Database}, Who{Name: "own_" + p.a.Database}
		const first, second = `it's "one" \ $1 ?`, "another-Password%2"
		for _, w := range []Who{app, read, own} {
			s := must[Statement](t)(d.CreateAccount(w, first))
			if strings.Contains(s.SQL+s.Shown, "one\"") || strings.Contains(s.Shown, "$A$") || strings.Contains(s.Shown, "SCRAM") {
				t.Error("the password is in the statement:", s)
			}
			p.send(s)
		}
		// Without rights there is no database to open yet.
		bare := p
		bare.a.Database = ""
		if d.pg() {
			bare.a.Database = p.a.Database
		}
		bare.as(app.Name, first).run("SELECT 1")
		bare.refused(app.Name, second)
		p.send(must[Statement](t)(d.SetPassword(app, second)))
		bare.refused(app.Name, first)
		bare.as(app.Name, second).run("SELECT 1")

		for w, k := range map[Who]string{app: "app", read: "read", own: "own"} {
			x := must[Rights](t)(d.Grants(ctx, p.s, w, Grant{Kind: k, Future: true}))
			if len(x.Statements) == 0 || len(x.Owners) > 0 {
				t.Errorf("%+v", x)
			}
			// Before version 15 everyone may create tables in "public".
			if old := d.pg() && d.num < 150000 && k != "own"; old != slices.Equal(x.Open, []string{"public"}) {
				t.Errorf("open: %v", x.Open)
			}
			p.send(x.Statements...)
		}
		if d.pg() {
			p.run("REVOKE CREATE ON SCHEMA public FROM PUBLIC")
		}
		p.run("CREATE TABLE two (" + id + ", s TEXT)")
		a, r := p.as(app.Name, second), p.as(read.Name, first)
		for _, n := range []string{"one", "two"} {
			a.run("INSERT INTO " + n + " (s) VALUES ('x')")
			a.run("UPDATE " + n + " SET s = 'y'")
			if x := r.run("SELECT s FROM " + n).Rows; len(x) != 1 || x[0][0].Text != "y" {
				t.Error(x)
			}
			a.run("DELETE FROM " + n)
			a.denied("DROP TABLE " + n)
			a.denied("ALTER TABLE " + n + " ADD COLUMN z INT")
			r.denied("INSERT INTO " + n + " (s) VALUES ('x')")
			r.denied("DELETE FROM " + n)
		}
		a.denied("CREATE TABLE three (id INT)")
		o := p.as(own.Name, first)
		o.run("CREATE TABLE mine (id INT)")
		o.run("INSERT INTO mine VALUES (1)")
		for i, x := range []place{p, a, r, o} {
			want := []string{"admin", "normal", "read", "normal"}[i]
			if s, err := x.d.Standing(ctx, x.s); err != nil || s != want {
				t.Errorf("%s stands as %s, not %s: %v", x.a.User, s, want, err)
			}
		}
		if x, err := a.d.Accounts(ctx, a.s); err == nil && !d.pg() {
			t.Errorf("a program sees the accounts: %+v", x)
		}

		x := p.account(app.Name)
		if x.Kind != "app" || !x.CanLogin || x.Password != "set" || x.Sessions < 1 || x.Me || x.System || x.Limit != -1 || !slices.Contains(x.Databases, p.a.Database) || len(x.Rights) == 0 {
			t.Errorf("%+v", x)
		}
		if x := p.account(read.Name); x.Kind != "read" {
			t.Errorf("%+v", x)
		}
		if x := p.account(p.a.User); x.Kind != "admin" || !x.Me {
			t.Errorf("%+v", x)
		}

		// Locked out, and let in again.
		p.send(must[Statement](t)(d.Lock(read, true)))
		p.refused(read.Name, first)
		if x := p.account(read.Name); x.CanLogin {
			t.Error("still open")
		}
		p.send(must[Statement](t)(d.Lock(read, false)))
		p.as(read.Name, first)
		s, err := d.Until(read, time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
		if d.pg() {
			p.send(must[Statement](t)(s, err))
			p.refused(read.Name, first)
			if x := p.account(read.Name); x.Until != "2020-01-02T03:04:05Z" {
				t.Error(x.Until)
			}
			p.send(must[Statement](t)(d.Until(read, time.Time{})))
			p.as(read.Name, first)
			if x := p.account(read.Name); x.Until != "" {
				t.Error(x.Until)
			}
		} else if code(err) != "DBS-NO-UNTIL" {
			t.Error(err)
		}

		// Nobody saws off the branch.
		me := Who{Name: p.a.User}
		if d.my() {
			me.Host = strings.TrimPrefix(p.s.Hello.User, p.a.User+"@")
		}
		_, e1 := d.DropAccount(me)
		_, e2 := d.Lock(me, true)
		if code(e1) != "DBS-OWN-ACCOUNT" || code(e2) != "DBS-OWN-ACCOUNT" {
			t.Error(e1, e2)
		}

		drop := func(w Who) error {
			if err := p.s.Begin(ctx, db.Begin{}); err != nil {
				t.Fatal(err)
			}
			for _, s := range must[[]Statement](t)(d.DropAccount(w)) {
				if _, err := p.s.All(ctx, db.Query{SQL: s.SQL}); err != nil {
					_ = p.s.Rollback(ctx)
					return err
				}
			}
			return p.s.Commit(ctx)
		}
		if d.pg() {
			if err := drop(own); !db.Is(err, db.FailReference) {
				t.Errorf("an account with tables: %v", err)
			}
			p.run("SELECT * FROM mine")
			p.send(must[[]Statement](t)(d.Handover(own, me))...)
		} else if _, err := d.Handover(own, me); code(err) != "DBS-NO-OWNERS" {
			t.Error(err)
		}
		for _, w := range []Who{app, read, own} {
			if err := drop(w); err != nil {
				t.Errorf("%s: %v", w.Name, err)
			}
		}
		if x := p.run("SELECT * FROM mine").Rows; len(x) != 1 {
			t.Error("the tables went with the account")
		}
	})
}

// Rights for single tables only, for tables of today, and for names with
// signs that mean more than themselves.
func TestDBS12_NarrowRights(t *testing.T) {
	servers(t, func(p place) {
		t, d, ctx := p.t, p.d, context.Background()
		id, schema := "id INT AUTO_INCREMENT PRIMARY KEY", p.a.Database
		if d.pg() {
			id, schema = "id serial PRIMARY KEY", "public"
		}
		p.run("CREATE TABLE one (" + id + ", s TEXT)")
		p.run("CREATE TABLE two (" + id + ", s TEXT)")
		w, all := Who{Name: "narrow_" + p.a.Database}, Who{Name: "today_" + p.a.Database}
		for _, w := range []Who{w, all} {
			p.send(must[Statement](t)(d.CreateAccount(w, "password-1")))
		}
		p.send(must[Rights](t)(d.Grants(ctx, p.s, w, Grant{Kind: "app", Tables: []Name{{schema, "one"}}})).Statements...)
		p.send(must[Rights](t)(d.Grants(ctx, p.s, all, Grant{Kind: "app"})).Statements...)
		p.run("CREATE TABLE three (" + id + ", s TEXT)")
		x, y := p.as(w.Name, "password-1"), p.as(all.Name, "password-1")
		x.run("INSERT INTO one (s) VALUES ('x')")
		x.denied("SELECT * FROM two")
		y.run("INSERT INTO two (s) VALUES ('x')")
		y.denied("SELECT * FROM three")

		// What is not visible is not told, only counted.
		s := must[Structure](t)(x.d.Structure(ctx, x.s, false))
		var seen []string
		for _, o := range s.Objects {
			if o.Kind == "table" {
				seen = append(seen, o.Name.Name)
			}
		}
		if !slices.Equal(seen, []string{"one"}) || d.pg() && s.HiddenObjects != 2 {
			t.Errorf("%v, %d hidden", seen, s.HiddenObjects)
		}
		if _, err := x.d.Table(ctx, x.s, Name{schema, "two"}); code(err) != "DBS-NO-TABLE" {
			t.Error(err)
		}
		if m := must[map[Name][]string](t)(x.d.Words(ctx, x.s)); len(m) != 1 || !slices.Equal(m[Name{schema, "one"}], []string{"id", "s"}) {
			t.Error(m)
		}
		if t1 := must[Table](t)(x.d.Table(ctx, x.s, Name{schema, "one"})); !t1.CanInsert || !t1.CanUpdate || !t1.CanDelete {
			t.Errorf("%+v", t1)
		}

		_, e1 := d.Grants(ctx, p.s, w, Grant{Kind: "god"})
		_, e2 := d.Grants(ctx, p.s, w, Grant{Kind: "app", Future: true, Tables: []Name{{schema, "one"}}})
		if e1 == nil || e2 == nil {
			t.Error(e1, e2)
		}
		if d.pg() {
			if _, err := d.Grants(ctx, p.s, w, Grant{Kind: "app", Schemas: []string{"nowhere"}}); err == nil {
				t.Error("a schema that does not exist")
			}
			p.run("GRANT CREATE ON SCHEMA public TO PUBLIC")
			if x := must[Rights](t)(d.Grants(ctx, p.s, w, Grant{Kind: "read"})); !slices.Equal(x.Open, []string{"public"}) {
				t.Errorf("%+v", x)
			}
			return
		}
		g := must[Rights](t)(d.Grants(ctx, p.s, w, Grant{Kind: "read", Schemas: []string{"a_b%"}, Future: true}))
		if len(g.Statements) != 1 || !strings.Contains(g.Statements[0].SQL, "`a\\_b\\%`.*") {
			t.Errorf("%+v", g.Statements)
		}
	})
}

func TestDBS12_WeakAccounts(t *testing.T) {
	servers(t, func(p place) {
		t, n := p.t, p.a.Database
		if p.d.pg() {
			p.run("CREATE ROLE bare_" + n + " LOGIN")
			p.run("CREATE ROLE big_" + n + " LOGIN SUPERUSER PASSWORD 'secret-word'")
			p.run("CREATE ROLE old_" + n + " LOGIN PASSWORD 'md5" + strings.Repeat("a", 32) + "'")
			p.run("CREATE ROLE team_" + n)
			p.run("CREATE TABLE t (id INT)")
			p.run("GRANT INSERT ON t TO team_" + n)
			p.run("GRANT team_" + n + " TO old_" + n)
		} else {
			p.run("CREATE USER bare_" + n + "@localhost IDENTIFIED BY ''")
			p.run("CREATE USER big_" + n + " IDENTIFIED BY 'secret-word'")
			p.run("GRANT ALL ON *.* TO big_" + n)
			p.run("CREATE USER old_" + n + "@localhost IDENTIFIED BY 'secret-word'")
			p.run("CREATE ROLE team_" + n)
			p.run("GRANT team_" + n + " TO old_" + n + "@localhost")
		}
		bare, big, old, team := p.account("bare_"+n), p.account("big_"+n), p.account("old_"+n), p.account("team_"+n)
		if big.Kind != "admin" || !slices.Contains(big.Weak, "too-many-rights") || slices.Contains(big.Weak, "no-password") {
			t.Errorf("%+v", big)
		}
		if team.Kind != "group" || team.CanLogin || len(team.Weak) != 0 || !slices.Equal(old.Members, []string{team.Name}) {
			t.Errorf("%+v %+v", team, old)
		}
		if p.d.pg() {
			if bare.Password != "outside" || bare.Kind != "none" || !slices.Equal(old.Weak, []string{"old-password-method"}) || old.Kind != "app" {
				t.Errorf("%+v %+v", bare, old)
			}
		} else if bare.Password != "none" || !slices.Equal(bare.Weak, []string{"no-password"}) || !slices.Contains(big.Weak, "from-anywhere") || len(old.Weak) != 0 || old.Kind != "other" {
			t.Errorf("%+v %+v %+v", bare, big, old)
		}
	})
}
