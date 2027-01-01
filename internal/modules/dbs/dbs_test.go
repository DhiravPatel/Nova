package dbs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/wire"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// shop is a project with an address of its database.
type shop struct {
	values []Value
	stored map[string]string
}

func (s *shop) Seen(*core.Person) []Project {
	return []Project{{ID: "shop0001", Name: "Shop", Account: coretest.Account, Dir: "/srv/shop"}}
}
func (s *shop) All() []Project {
	return append(s.Seen(nil), Project{ID: "other001", Name: "Other", Dir: "/srv/other"})
}
func (s *shop) Values(context.Context, string) ([]Value, error) { return s.values, nil }
func (s *shop) Store(_ *core.Ctx, _, env, name, value string) error {
	s.stored[env+"/"+name] = value
	return nil
}

type kit struct {
	*coretest.Kit
	m    *Module
	shop *shop
	a    db.Address
	dev  coretest.Caller
	own  coretest.Caller
	id   string
	raw  *db.Session // beside NOVA
	// tries: databases for tests of copies count, too. Only one test makes them,
	// and all tests share a server.
	tries bool
}

func start(t *testing.T, a db.Address, label string) *kit {
	t.Helper()
	k := &kit{a: a, shop: &shop{stored: map[string]string{}}}
	dial := dbtest.Part(t, wire.Open, wire.Test)
	dir := t.TempDir()
	k.Kit = coretest.NewIn(t, dir, func(x *core.Kernel) error {
		x.Provide("dbs.projects", Projects(k.shop))
		return scr.Register(x)
	}, func(x *core.Kernel) (err error) { k.m, err = New(x, dial); return err })
	k.dev, k.own = k.As("Developer"), k.As("Owner").Confirmed()
	k.raw = dbtest.Run(t, wire.Open, a)
	k.run(`CREATE TABLE customers (id INT PRIMARY KEY, name VARCHAR(40) NOT NULL, email VARCHAR(80), city VARCHAR(40))`)
	k.run(`CREATE TABLE orders (id INT PRIMARY KEY, customer INT NOT NULL REFERENCES customers(id), total NUMERIC(10,2))`)
	var out ConnectOut
	k.dev.Do("databases.connect", k.input(label), "", &out)
	k.id = out.Connection.ID
	return k
}

func (k *kit) input(label string) ConnectIn {
	return ConnectIn{Name: "Shop " + label, Kind: k.a.Kind, Host: k.a.Host, Port: k.a.Port, Database: k.a.Database, User: k.a.User, Password: k.a.Password, TLS: db.Plain, Label: label, Project: "shop0001"}
}

func (k *kit) run(q string) db.Result {
	k.T.Helper()
	r, err := k.raw.All(context.Background(), db.Query{SQL: q, TimeoutMs: 20_000})
	if err != nil {
		k.T.Fatalf("%s: %v", q, err)
	}
	return r
}

func (k *kit) one(q string) string {
	k.T.Helper()
	r := k.run(q)
	if len(r.Rows) != 1 {
		k.T.Fatalf("%s gave %d rows", q, len(r.Rows))
	}
	return r.Rows[0][0].Text
}

func (k *kit) fill(n int) {
	rows := []string{}
	for i := 1; i <= n; i++ {
		rows = append(rows, "("+itoa(i)+",'Name "+itoa(i)+"','a"+itoa(i)+"@example.com',"+[]string{"'Oslo'", "''", "NULL"}[i%3]+")")
	}
	for l := range slices.Chunk(rows, 1000) {
		k.run("INSERT INTO customers VALUES " + strings.Join(l, ","))
	}
}

func itoa(n int) string { return thousandsless(n) }
func thousandsless(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// query runs a text in a window and returns all messages.
func (k *kit) query(c coretest.Caller, in QueryIn) (l []QueryMsg, err error) {
	k.T.Helper()
	if in.Connection == "" {
		in.Connection = k.id
	}
	if in.Window == "" {
		in.Window = "window-0001"
	}
	s := c.Stream("databases.query", in)
	defer s.Close()
	for {
		f, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return l, nil
		}
		if err != nil {
			return l, err
		}
		var q QueryMsg
		if err := json.Unmarshal(f.Message, &q); err != nil {
			k.T.Fatal(err)
		}
		l = append(l, q)
	}
}

func last(l []QueryMsg) QueryMsg {
	if len(l) == 0 {
		return QueryMsg{}
	}
	return l[len(l)-1]
}

func refusal(l []QueryMsg) *fault.Fault {
	if f := last(l).Failed; f != nil {
		return f.Fault
	}
	return &fault.Fault{Code: "nothing refused"}
}

// each runs a test with every kind of server.
func each(t *testing.T, fn func(t *testing.T, a db.Address)) {
	t.Run("postgresql", func(t *testing.T) { t.Parallel(); fn(t, dbtest.Postgres(t)) })
	t.Run("mysql", func(t *testing.T) { t.Parallel(); fn(t, dbtest.MySQL(t)) })
}

func TestDBS08_CheckFirst(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(300)

		// Without a condition nothing runs, and the number is named.
		l, err := k.query(k.dev, QueryIn{Text: "DELETE FROM customers"})
		f := refusal(l)
		if err != nil || f.Code != "DBS-08-E1" || !strings.Contains(f.Message, "all 300 rows") || f.Data["name"] != "customers" {
			t.Fatalf("%+v %v", f, err)
		}
		if k.one("SELECT count(*) FROM customers") != "300" {
			t.Fatal("rows are gone")
		}

		// Few rows, as counted: final at once, and it can be taken back.
		l, err = k.query(k.dev, QueryIn{Text: "UPDATE customers SET city='Rome' WHERE id<=:n", Values: map[string]db.Cell{"n": db.String("5")}})
		if err != nil || last(l).Done == nil || last(l).Done.Affected != 5 || last(l).Done.Copy == "" {
			t.Fatalf("%+v %v", last(l), err)
		}
		if k.one("SELECT count(*) FROM customers WHERE city='Rome'") != "5" {
			t.Fatal("not final")
		}
		var back ChangedOut
		k.dev.Do("databases.copies.back", CopyIn{k.id, last(l).Done.Copy}, "", &back)
		if back.Changed != 5 || k.one("SELECT count(*) FROM customers WHERE city='Rome'") != "0" || k.one("SELECT count(*) FROM customers WHERE city IS NULL") != "100" || k.one("SELECT count(*) FROM customers WHERE city=''") != "100" {
			t.Fatal("the old rows are not back:", back)
		}
		k.dev.Refused("databases.copies.back", CopyIn{k.id, last(l).Done.Copy}, "", "DBS-UNDONE")

		// Many rows wait for a decision; others do not see them meanwhile.
		l, err = k.query(k.dev, QueryIn{Text: "DELETE FROM customers WHERE id>100; SELECT 1"})
		o := last(l).Open
		if err != nil || o == nil || o.Affected != 200 || o.Expected != 200 || o.Differs || !o.Copied {
			t.Fatalf("%+v %v", last(l), err)
		}
		if k.one("SELECT count(*) FROM customers") != "300" {
			t.Fatal("others see an open change")
		}
		if _, err := k.query(k.dev, QueryIn{Text: "SELECT 1"}); fault.From(err).Code != "DBS-OPEN" {
			t.Fatal(err)
		}
		k.dev.Do("databases.step", StepIn{k.id, "window-0001", false}, "", nil)
		if k.one("SELECT count(*) FROM customers") != "300" {
			t.Fatal("taken back, but the rows are gone")
		}
		if l, err = k.query(k.dev, QueryIn{Text: "DELETE FROM customers WHERE id>100"}); err != nil || last(l).Open == nil {
			t.Fatal(last(l), err)
		}
		var kept StepOut
		k.dev.Do("databases.step", StepIn{k.id, "window-0001", true}, "", &kept)
		if !kept.Kept || kept.Copy == "" || k.one("SELECT count(*) FROM customers") != "100" {
			t.Fatal(kept)
		}
		k.dev.Do("databases.copies.back", CopyIn{k.id, kept.Copy}, "", &back)
		if back.Changed != 200 || k.one("SELECT count(*) FROM customers") != "300" {
			t.Fatal(back)
		}
		// A decision that comes too late, or twice, counts for nothing.
		k.dev.Refused("databases.step", StepIn{k.id, "window-0001", true}, "", "DBS-EXPIRED")

		// Typed steps would get around all of this.
		l, _ = k.query(k.dev, QueryIn{Text: "BEGIN; DELETE FROM customers WHERE id>0; COMMIT"})
		if refusal(l).Code != "DBS-STEPS" || k.one("SELECT count(*) FROM customers") != "300" {
			t.Fatal(refusal(l))
		}
	})
}

func TestDBS08_TypedPass(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(10)
		k.run("DROP TABLE orders")
		const drop = "DROP TABLE customers"
		l, _ := k.query(k.dev, QueryIn{Text: drop})
		f := refusal(l)
		if f.Code != "DBS-REFUSED" || f.Data["allow"] != true {
			t.Fatal(f)
		}
		dev := k.dev.Confirmed()
		in := AllowIn{k.id, drop, "customers", "The table is no longer used"}
		k.dev.Refused("databases.allow", in, "", "CONFIRM")
		wrong := in
		wrong.Name = "orders"
		dev.Refused("databases.allow", wrong, "orders", "INVALID")
		var p AllowOut
		dev.Do("databases.allow", in, "customers", &p)
		// Only for exactly this text.
		if _, err := k.query(k.dev, QueryIn{Text: "DROP TABLE customers CASCADE", Pass: p.Pass}); fault.From(err).Code != "DBS-PASS" {
			t.Fatal(err)
		}
		l, err := k.query(k.dev, QueryIn{Text: drop, Pass: p.Pass})
		if err != nil {
			t.Fatal(err)
		}
		if a.Kind == db.Postgres { // can still be taken back
			if last(l).Open == nil {
				t.Fatalf("%+v", last(l))
			}
			k.dev.Do("databases.step", StepIn{k.id, "window-0001", false}, "", nil)
			if k.one("SELECT count(*) FROM customers") != "10" {
				t.Fatal("the table did not come back")
			}
		} else if last(l).Done == nil {
			t.Fatalf("%+v", last(l))
		}
		// And only once.
		if _, err := k.query(k.dev, QueryIn{Text: drop, Pass: p.Pass}); fault.From(err).Code != "DBS-PASS" {
			t.Fatal(err)
		}
	})
}

// A statement that looks like reading, but changes something in a function.
func TestDBS08_HiddenChange(t *testing.T) {
	t.Parallel()
	k := start(t, dbtest.Postgres(t), Production)
	k.fill(10)
	k.run("CREATE FUNCTION tidy() RETURNS int LANGUAGE sql AS 'DELETE FROM customers; SELECT 1'")
	l, err := k.query(k.dev, QueryIn{Text: "SELECT tidy()"})
	if err != nil || last(l).Open == nil {
		t.Fatalf("%+v %v", last(l), err)
	}
	k.dev.Do("databases.step", StepIn{k.id, "window-0001", false}, "", nil)
	if k.one("SELECT count(*) FROM customers") != "10" {
		t.Fatal("rows are gone")
	}
}

func TestDBS08_StepEndsByItself(t *testing.T) {
	t.Parallel()
	k := start(t, dbtest.Postgres(t), Production)
	k.fill(300)
	if l, err := k.query(k.dev, QueryIn{Text: "DELETE FROM customers WHERE id>1"}); err != nil || last(l).Open == nil {
		t.Fatal(err)
	}
	// The window is closed: nothing stays behind.
	k.dev.Do("databases.window.close", WindowCloseIn{"window-0001"}, "", nil)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if k.one("SELECT count(*) FROM pg_stat_activity WHERE state='idle in transaction' AND datname=current_database()") == "0" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the step stayed open")
		}
	}
	if k.one("SELECT count(*) FROM customers") != "300" {
		t.Fatal("rows are gone")
	}
}

func TestDBS08_OnlyReading(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(3)
		k.own.Do("databases.safety", SafetyIn{Connection: k.id, Name: "Shop production", Label: Production, Level: LevelRead, Ask: 100, RefuseDrop: true, RefuseAll: true}, "Shop production", nil)
		for _, q := range []string{"UPDATE customers SET city='x' WHERE id=1", "DELETE FROM customers WHERE id=1", "CREATE TABLE y (a int)"} {
			l, _ := k.query(k.dev, QueryIn{Text: q})
			if refusal(l).Code != "DBS-READ-ONLY" {
				t.Errorf("%s: %v", q, refusal(l))
			}
		}
		if l, err := k.query(k.dev, QueryIn{Text: "SELECT count(*) FROM customers"}); err != nil || last(l).Done == nil {
			t.Fatal(last(l), err)
		}
	})
}

func TestDBS08_T07_Rights(t *testing.T) {
	t.Parallel()
	k := start(t, dbtest.Postgres(t), Production)
	in := SafetyIn{Connection: k.id, Name: "Shop production", Label: Production, Level: LevelFree, Ask: 100}
	k.dev.Confirmed().Refused("databases.safety", in, "Shop production", "NO-PERMISSION")
	k.own.Refused("databases.safety", in, "Shop production", "INVALID") // never free on production
	// A second connection to the same database cannot take the belt off.
	k.dev.Refused("databases.connect", k.input(Own), "", "INVALID")
	k.As("Operator").Refused("databases.structure", StructureIn{Connection: k.id}, "", "NO-PERMISSION")
	if _, err := k.query(k.As("Viewer"), QueryIn{Text: "SELECT 1"}); fault.From(err).Code != "NO-PERMISSION" {
		t.Error(err)
	}
}

func TestDBS07_Query(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(2500)
		l, err := k.query(k.dev, QueryIn{Text: "SELECT id, email FROM customers ORDER BY id; SELECT emial FROM customers; SELECT 3"})
		if err != nil {
			t.Fatal(err)
		}
		rows := 0
		var done *DoneMsg
		for _, m := range l {
			rows += len(m.Rows)
			if m.Done != nil {
				done = m.Done
			}
		}
		if rows != 1000 || done == nil || !done.Cut {
			t.Fatalf("%d rows, %+v", rows, done)
		}
		// It stops at the first error and marks the place.
		f := last(l).Failed
		if f == nil || f.Fault.Code != "DBS-07-E1" || f.Fault.Data["near"] != "email" {
			t.Fatalf("%+v", f)
		}
		if a.Kind == db.Postgres && f.Position != strings.Index("SELECT id, email FROM customers ORDER BY id; SELECT emial", "emial") {
			t.Fatal(f.Position)
		}
		slow := map[string]string{db.Postgres: "SELECT pg_sleep(20)", db.MySQL: "SELECT sleep(20) FROM customers"}[a.Kind]
		begin := time.Now()
		l, _ = k.query(k.dev, QueryIn{Text: slow, TimeoutMs: 1000})
		if refusal(l).Code != "DBS-07-E2" || time.Since(begin) > 10*time.Second {
			t.Fatal(refusal(l), time.Since(begin))
		}
		var h HistoryOut
		k.dev.Do("databases.history", HistoryIn{}, "", &h)
		if len(h.Entries) != 3 || h.Entries[0].State != "failed" || h.Entries[2].Rows != 1000 {
			t.Fatalf("%+v", h)
		}
		for _, bad := range []QueryIn{{Text: ""}, {Text: "SELECT 1", Rows: 99}, {Text: "SELECT 1", Rows: 100_001}, {Text: "SELECT 1", TimeoutMs: 999}, {Text: "SELECT 1", TimeoutMs: 3_600_001}} {
			if _, err := k.query(k.dev, bad); fault.From(err).Code != "INVALID" {
				t.Errorf("%+v: %v", bad, err)
			}
		}
	})
}

// Values never reach the history, passwords never leave Core.
func TestDBS07_NothingSecretStays(t *testing.T) {
	t.Parallel()
	a := dbtest.Postgres(t)
	k := start(t, a, Test)
	if a.Password != "" {
		k.PlantValue("database password", a.Password)
	}
	k.fill(3)
	k.PlantValue("literal", "very-secret-literal-77")
	if _, err := k.query(k.dev, QueryIn{Text: "SELECT * FROM customers WHERE name='very-secret-literal-77'"}); err != nil {
		t.Fatal(err)
	}
	var h HistoryOut
	k.dev.Do("databases.history", HistoryIn{}, "", &h)
	if strings.Contains(h.Entries[0].Text, "secret") {
		t.Fatal(h.Entries[0].Text)
	}
	k.NoLeaks()
}

func TestDBS05_Rows(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(230)
		schema := k.schema()
		in := RowsIn{TableIn: TableIn{k.id, schema, "customers"}, Rows: 100, Sort: []dialect.Sort{{Column: "city"}}}
		seen := map[string]bool{}
		for pages := 0; ; pages++ {
			var r RowsOut
			k.dev.Do("databases.rows", in, "", &r)
			for _, x := range r.Rows {
				if seen[x[0].Text] {
					t.Fatal("twice:", x[0].Text)
				}
				seen[x[0].Text] = true
				if x[2].Text != "•••" { // e-mail on production
					t.Fatal(x)
				}
			}
			if !slices.Contains(r.Covered, "email") {
				t.Fatal(r.Covered)
			}
			if len(r.Next) == 0 {
				break
			}
			in.After = r.Next
			if pages > 5 {
				t.Fatal("no end")
			}
		}
		if len(seen) != 230 {
			t.Fatal(len(seen))
		}
		// What is covered cannot be guessed by filters either.
		guess := RowsIn{TableIn: in.TableIn, Rows: 50, Filters: []dialect.Filter{{Column: "email", Op: "is", Value: db.String("a1@example.com")}}}
		k.dev.Refused("databases.rows", guess, "", "DBS-COVERED")
		k.dev.Refused("databases.uncover", UncoverIn{Connection: k.id, Schema: schema, Name: "customers"}, "", "NO-PERMISSION")
		k.own.Do("databases.uncover", UncoverIn{Connection: k.id, Schema: schema, Name: "customers", Columns: []string{"email"}}, "", nil)
		guess.Uncover = true
		var r RowsOut
		k.own.Do("databases.rows", guess, "", &r)
		if len(r.Rows) != 1 || r.Rows[0][2].Text != "a1@example.com" {
			t.Fatal(r.Rows)
		}
		k.dev.Refused("databases.rows", guess, "", "DBS-COVERED")
		var n CountOut
		k.dev.Do("databases.count", CountIn{TableIn: in.TableIn}, "", &n)
		if n.Count != 230 {
			t.Fatal(n)
		}
		// The structure changes meanwhile.
		var tab TableOut
		k.dev.Do("databases.table", in.TableIn, "", &tab)
		k.run("ALTER TABLE customers ADD COLUMN extra int")
		in.After, in.Mark = nil, tab.Mark
		k.dev.Refused("databases.rows", in, "", "DBS-05-E2")
		if len(tab.To) != 1 && a.Kind == db.Postgres || !slices.Contains(tab.Personal, "email") {
			t.Fatalf("%+v", tab.To)
		}
	})
}

func (k *kit) schema() string {
	if k.a.Kind == db.Postgres {
		return "public"
	}
	return k.a.Database
}

func TestDBS06_Changes(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(10)
		tab := TableIn{k.id, k.schema(), "customers"}
		key := func(n string) map[string]db.Cell { return map[string]db.Cell{"id": db.String(n)} }
		yes := true
		in := ChangesIn{TableIn: tab, Copy: &yes, Changes: []dialect.Change{
			{Kind: "update", Key: key("1"), Old: map[string]db.Cell{"city": db.String("")}, New: map[string]db.Cell{"city": db.Null()}},
			{Kind: "delete", Key: key("2"), Old: map[string]db.Cell{"name": db.String("Name 2")}},
			{Kind: "insert", New: map[string]db.Cell{"id": db.String("11"), "name": db.String("Zoë ’; DROP TABLE customers")}},
		}}
		k.dev.Do("databases.draft.set", in, "", nil)
		var d DraftOut
		k.dev.Do("databases.draft", tab, "", &d)
		if len(d.Changes) != 3 {
			t.Fatal(d)
		}
		var look LookOut
		k.dev.Do("databases.changes.look", in, "", &look)
		if len(look.Statements) != 3 || len(look.Problems) != 0 || !strings.Contains(look.Statements[0].Shown, "NULL") {
			t.Fatalf("%+v", look)
		}
		var w WriteOut
		k.dev.Do("databases.changes.write", in, "", &w)
		if w.Changed != 3 || w.Copy == "" || k.one("SELECT count(*) FROM customers") != "10" || k.one("SELECT count(*) FROM customers WHERE id=1 AND city IS NULL") != "1" {
			t.Fatalf("%+v", w)
		}
		k.dev.Do("databases.draft", tab, "", &d)
		if len(d.Changes) != 0 {
			t.Fatal("the draft stayed")
		}
		// The same again: somebody was faster, and nothing of it is written.
		again := in
		again.Changes = []dialect.Change{{Kind: "update", Key: key("3"), Old: map[string]db.Cell{"city": db.String("Oslo")}, New: map[string]db.Cell{"city": db.String("x")}}, in.Changes[0]}
		f := k.dev.Refused("databases.changes.write", again, "", "DBS-06-E1")
		if c, ok := f.Data["conflicts"].([]Conflict); !ok || len(c) != 1 || k.one("SELECT count(*) FROM customers WHERE city='x'") != "0" {
			t.Fatalf("%+v", f.Data)
		}
		// A rule of the database, on the second change.
		k.dev.Do("databases.copies.back", CopyIn{k.id, w.Copy}, "", nil)
		if k.one("SELECT name FROM customers WHERE id=2") != "Name 2" || k.one("SELECT count(*) FROM customers WHERE id=1 AND city=''") != "1" || k.one("SELECT count(*) FROM customers WHERE id=11") != "0" {
			t.Fatal("not as before")
		}
		if a.Kind == db.Postgres {
			k.dev.Refused("databases.changes.write", ChangesIn{TableIn: TableIn{k.id, "public", "orders"}, Changes: []dialect.Change{{Kind: "insert", New: map[string]db.Cell{"id": db.String("1"), "customer": db.String("999")}}}}, "", "DBS-06-E2")
		}
		many := ChangesIn{TableIn: tab, Changes: make([]dialect.Change, 5001)}
		k.dev.Refused("databases.changes.write", many, "", "INVALID")
	})
}

func TestDBS02_Connect(t *testing.T) {
	t.Parallel()
	a := dbtest.Postgres(t)
	k := start(t, a, Test)
	in := k.input(Test)
	in.Name, in.Host = "second", "no-such-name.invalid"
	f := k.dev.Refused("databases.connect", in, "", "DBS-NAME")
	if f.Data["steps"] == nil {
		t.Fatal(f.Data)
	}
	// The stored password does not follow to another server.
	moved := k.input(Test)
	moved.Connection, moved.Password, moved.Host = k.id, "", "127.0.0.2"
	x, s, err := k.m.settle(k.ctx(t), moved)
	if err != nil || s.Password != "" {
		t.Fatalf("%+v %v", x, err)
	}
	var tried TestOut
	k.dev.Do("databases.test", k.input(Test), "", &tried)
	if tried.Hello == nil || tried.Failure != nil || tried.Account != "admin" || !slices.Contains(tried.Advice, "admin") {
		t.Fatalf("%+v", tried)
	}
	// Removing leaves the database alone and can be taken back.
	k.dev.Do("databases.forget", OneIn{k.id}, "", nil)
	k.dev.Refused("databases.structure", StructureIn{Connection: k.id}, "", "NOT-FOUND")
	k.dev.Do("databases.forget.back", OneIn{k.id}, "", nil)
	var st StructureOut
	k.dev.Do("databases.structure", StructureIn{Connection: k.id, Search: "CUST"}, "", &st)
	if st.Total != 1 || st.Objects[0].Name.Name != "customers" {
		t.Fatalf("%+v", st)
	}
	// A variable of the project gives its password only to its own address.
	k.shop.values = []Value{{"production", "DATABASE_URL", addressLine(&Connection{settled: settled{Kind: a.Kind, Host: a.Host, Port: a.Port, TLS: db.Plain}}, a.User, "pw", a.Database)}}
	from := k.input(Test)
	from.Password, from.From = "", &FromIn{"shop0001", "production", "DATABASE_URL"}
	k.dev.Refused("databases.connect", from, "", "INVALID") // production is production
	from.Label, from.Host = Production, "127.0.0.2"
	k.dev.Refused("databases.connect", from, "", "INVALID")
}

func (k *kit) ctx(t *testing.T) *core.Ctx {
	c := k.Kernel.System(t.Context(), "databases.test", "DBS-02")
	c.Person = &core.Person{ID: "p", Name: "P", State: "active", Roles: []string{"Developer"}}
	return c
}

func TestDBS02_TakeApart(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		in   string
		want parts
	}{
		{"postgres://bob:p@ss:w/rd#1%@db.example.com:6432/shop?sslmode=require&pool=5", parts{Kind: db.Postgres, Host: "db.example.com", Port: 6432, Database: "shop", User: "bob", Password: "p@ss:w/rd#1%", TLS: db.Encrypted, Options: []string{"pool"}}},
		{"DATABASE_URL=\"mysql://root@localhost/shop\"", parts{Kind: db.MySQL, Host: "localhost", Port: 3306, Database: "shop", User: "root", Options: []string{}}},
		{"jdbc:mariadb://h/x?user=a&password=b", parts{Kind: db.MariaDB, Host: "h", Port: 3306, Database: "x", User: "a", Password: "b", Options: []string{}}},
		{"postgresql+asyncpg://a:%40b@[::1]:5433/x", parts{Kind: db.Postgres, Host: "::1", Port: 5433, Database: "x", User: "a", Password: "@b", Options: []string{}}},
		{"host=h port=1 dbname='my db' user=u password='it\\'s' sslmode=verify-full", parts{Kind: db.Postgres, Host: "h", Port: 1, Database: "my db", User: "u", Password: "it's", TLS: db.Verified, Options: []string{}}},
		{"u:p:w@tcp(10.0.0.1:3307)/d?parseTime=true", parts{Kind: db.MySQL, Host: "10.0.0.1", Port: 3307, Database: "d", User: "u", Password: "p:w", Options: []string{"parseTime"}}},
		{"sqlite:///var/lib/a.db", parts{Kind: db.SQLite, File: "/var/lib/a.db"}},
	} {
		got, err := takeApart(x.in)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(x.want)
		if err != nil || string(a) != string(b) {
			t.Errorf("%s\n got %s %v\nwant %s", x.in, a, err, b)
		}
	}
	for _, x := range []string{"", "hello", "http://a/b", "redis://x", "host='open", "postgres:x", strings.Repeat("a", 5000)} {
		if p, err := takeApart(x); err == nil {
			t.Errorf("%q was taken as %+v", x, p)
		}
	}
}

func TestDBS15_16_HealthAndEnding(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(10)
		k.m.sample(t.Context())
		var h HealthOut
		k.dev.Do("databases.health", HealthIn{k.id, 24}, "", &h)
		if h.State == "" || h.Now.Connections < 1 || len(h.Series) != 1 {
			t.Fatalf("%+v", h)
		}
		var o OverviewOut
		k.dev.Do("databases.overview", struct{}{}, "", &o)
		if i := slices.IndexFunc(o.Connections, func(x *Connection) bool { return x.ID == k.id }); i < 0 || o.Connections[i].Load == nil || o.Connections[i].Load.Connections < 1 || o.Connections[i].Load.Max < o.Connections[i].Load.Connections {
			t.Fatalf("%+v", o.Connections)
		}
		// One holds a row, another waits for it.
		ctx := context.Background()
		if err := k.raw.Begin(ctx, db.Begin{HoldMs: 60_000}); err != nil {
			t.Fatal(err)
		}
		k.run("UPDATE customers SET city='held' WHERE id=1")
		second := dbtest.Run(t, wire.Open, a)
		waiting := make(chan error, 1)
		go func() {
			_, err := second.All(ctx, db.Query{SQL: "UPDATE customers SET city='late' WHERE id=1", TimeoutMs: 30_000})
			waiting <- err
		}()
		var act ActivityOut
		for end := time.Now().Add(10 * time.Second); len(act.Chains) == 0; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("no chain in %+v", act.List)
			}
			k.dev.Do("databases.activity", OneIn{k.id}, "", &act)
		}
		if act.Chains[0].Head != k.raw.Hello.Session || !slices.Contains(act.Chains[0].Waiting, second.Hello.Session) {
			t.Fatalf("%+v, head should be %d", act.Chains, k.raw.Hello.Session)
		}
		head := act.List[slices.IndexFunc(act.List, func(v ActivityView) bool { return v.ID == act.Chains[0].Head })]
		in := EndIn{k.id, head.ID, head.User, "connection"}
		k.dev.Refused("databases.end", in, "", "CONFIRM")
		var out EndOut
		k.dev.Do("databases.end", in, in.Object().Name, &out)
		if err := <-waiting; err != nil || !out.Ended {
			t.Fatal(out, err)
		}
	})
}

func TestDBS12_Accounts(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(3)
		name := "app_" + itoa(int(time.Now().UnixNano()%1e6))
		in := AccountMakeIn{AccountIn: AccountIn{Connection: k.id, Name: name}, Grant: dialect.Grant{Kind: "app", Future: true}, KeepFor: &KeepFor{"shop0001", "production", "DATABASE_URL"}}
		k.dev.Confirmed().Refused("databases.account.make", in, name, "NO-PERMISSION")
		var out AccountMakeOut
		k.own.Do("databases.account.make", in, name, &out)
		if out.Password != "" || out.Variable == "" {
			t.Fatalf("%+v", out)
		}
		p, err := takeApart(k.shop.stored["production/DATABASE_URL"])
		if err != nil {
			t.Fatal(err)
		}
		b := a
		b.User, b.Password = p.User, p.Password
		app := dbtest.Run(t, wire.Open, b)
		if _, err := app.All(t.Context(), db.Query{SQL: "UPDATE customers SET city='y' WHERE id=1"}); err != nil {
			t.Fatal(err)
		}
		if _, err := app.All(t.Context(), db.Query{SQL: "DROP TABLE customers"}); err == nil {
			t.Fatal("the application may remove tables")
		}
		// Everything that uses the password gets the new one.
		k.shop.values = []Value{{"production", "DATABASE_URL", k.shop.stored["production/DATABASE_URL"]}}
		pw := AccountPasswordIn{AccountIn: in.AccountIn}
		k.own.Confirmed().Refused("databases.account.password", pw, name, "DBS-12-E2")
		pw.Everywhere = true
		var np AccountPasswordOut
		k.own.Confirmed().Do("databases.account.password", pw, name, &np)
		if len(np.Updated) != 1 || np.Password != "" {
			t.Fatalf("%+v", np)
		}
		q, _ := takeApart(k.shop.stored["production/DATABASE_URL"])
		if q.Password == p.Password || q.Host != p.Host {
			t.Fatal("the variable is as before")
		}
		b.Password = q.Password
		dbtest.Run(t, wire.Open, b)
		k.shop.values = nil
		k.own.Confirmed().Do("databases.account.remove", AccountRemoveIn{AccountIn: in.AccountIn}, name, nil)
		k.own.Confirmed().Refused("databases.account.remove", AccountRemoveIn{AccountIn: AccountIn{Connection: k.id, Name: a.User}}, a.User, map[string]string{db.Postgres: "DBS-SYSTEM-ACCOUNT", db.MySQL: "DBS-OWN-ACCOUNT"}[a.Kind])
	})
}

func TestDBS11_Structure(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(20)
		tab := TableIn{k.id, k.schema(), "customers"}
		dev := func() coretest.Caller { return k.dev.Confirmed() }
		in := EditIn{TableIn: tab, Edits: []dialect.Edit{{Do: "require", Name: "city"}}}
		var look EditOut
		k.dev.Do("databases.edit.look", in, "", &look)
		if len(look.Misfits) != 1 || look.Misfits[0].Rows != 7 {
			t.Fatalf("%+v", look)
		}
		dev().Refused("databases.edit", in, "customers", "DBS-11-E1")
		// A removed column comes back with its content.
		in.Edits = []dialect.Edit{{Do: "drop-column", Name: "city"}, {Do: "add-index", Name: "by_name", On: []string{"name"}}}
		var j core.JobInfo
		dev().Do("databases.edit", in, "customers", &j)
		if j = k.WaitJob(j.ID); j.State != "succeeded" {
			t.Fatalf("%+v", j.Error)
		}
		var done EditDone
		if err := json.Unmarshal(j.Result, &done); err != nil || done.Copy == "" {
			t.Fatal(string(j.Result), err)
		}
		var now TableOut
		k.dev.Do("databases.table", tab, "", &now)
		if len(now.Columns) != 3 {
			t.Fatalf("%+v", now.Columns)
		}
		k.dev.Do("databases.copies.back", CopyIn{k.id, done.Copy}, "", nil)
		if k.one("SELECT count(*) FROM customers WHERE city='Oslo'") != "6" || k.one("SELECT count(*) FROM customers WHERE city IS NULL") != "7" || k.one("SELECT count(*) FROM customers WHERE city=''") != "7" {
			t.Fatal("the column is not as before")
		}
	})
}

func TestDBS09_Saved(t *testing.T) {
	t.Parallel()
	k := start(t, dbtest.Postgres(t), Test)
	k.fill(10)
	in := SavedSetIn{Connection: k.id, Visible: "everyone", savedDetail: savedDetail{Name: "Customers of a city", Text: "SELECT id, city FROM customers WHERE city=:city", RunsAs: "viewer", Show: "table"}}
	var s SavedSetOut
	k.dev.Do("databases.saved.set", in, "", &s)
	if len(s.Query.Inputs) != 1 || s.Query.Inputs[0].Name != "city" || s.Query.Version != 1 {
		t.Fatalf("%+v", s.Query)
	}
	bad := in
	bad.RunsAs, bad.Text = "author", "DELETE FROM customers WHERE id=1"
	k.dev.Refused("databases.saved.set", bad, "", "INVALID")
	in.Query, in.RunsAs, in.Name = s.Query.ID, "author", "By city"
	k.dev.Do("databases.saved.set", in, "", &s)
	call := k.own.Stream("databases.saved.run", SavedRunIn{Query: s.Query.ID, Window: "window-0009", Values: map[string]db.Cell{"city": db.String("Oslo")}})
	rows := 0
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var q QueryMsg
		if err := json.Unmarshal(f.Message, &q); err != nil {
			t.Fatal(err)
		}
		rows += len(q.Rows)
	}
	if rows != 3 {
		t.Fatal(rows)
	}
	k.As("Administrator").Refused("databases.saved.remove", SavedOneIn{Query: s.Query.ID}, "", "DBS-NOT-YOURS")
	// A column goes: the author hears of it.
	k.run("ALTER TABLE customers DROP COLUMN city")
	if err := k.m.testSaved(t.Context(), k.id); err != nil {
		t.Fatal(err)
	}
	var l SavedOut
	k.dev.Do("databases.saved", SavedIn{}, "", &l)
	if len(l.Queries) != 1 || l.Queries[0].Broken == "" {
		t.Fatalf("%+v", l.Queries)
	}
	k.dev.Do("databases.saved.versions.back", SavedOneIn{Query: s.Query.ID, Version: 1}, "", &s)
	if s.Query.Name != "Customers of a city" || s.Query.RunsAs != "author" && s.Query.RunsAs != "viewer" {
		t.Fatalf("%+v", s.Query)
	}
	k.dev.Do("databases.saved.remove", SavedOneIn{Query: s.Query.ID}, "", nil)
	k.dev.Do("databases.saved.remove.back", SavedOneIn{Query: s.Query.ID}, "", nil)
}
