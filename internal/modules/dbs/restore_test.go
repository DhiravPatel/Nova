package dbs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/db/wire"
	"github.com/nova-desktop/nova/internal/fault"
	host "github.com/nova-desktop/nova/internal/helper/dbs"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// chest plays the backups: copies in memory, made by the real programs.
type chest struct {
	mu sync.Mutex
	l  map[string]*kept1
}

type kept1 struct {
	id   string // of the database
	info plans.DatabaseInfo
	body []byte
	at   time.Time
	cut  bool // reading it fails in the middle
}

func (x *chest) DatabaseCopies(_ context.Context, id string) ([]plans.DatabaseCopy, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []plans.DatabaseCopy{}
	for n, k := range x.l {
		if k.id == id {
			out = append(out, plans.DatabaseCopy{Copy: n, Name: "noon", At: core.FormatTime(k.at), Version: k.info.Version, Bytes: int64(len(k.body))})
		}
	}
	return out, nil
}

func (x *chest) LastDatabases(context.Context) (map[string]string, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := map[string]string{}
	for _, k := range x.l {
		out[k.id] = core.FormatTime(k.at)
	}
	return out, nil
}

func (x *chest) OpenDatabase(_ context.Context, n, id string) (*plans.OpenedDatabase, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	k := x.l[n]
	if k == nil || k.id != id {
		return nil, fault.NotFound()
	}
	return &plans.OpenedDatabase{Info: k.info, Size: int64(len(k.body)), At: k.at, Name: "noon", Close: func() {}, Read: func(_ context.Context, w io.Writer) error {
		if k.cut {
			_, _ = w.Write(k.body[:len(k.body)/2])
			return errors.New("the copy is damaged")
		}
		_, err := w.Write(k.body)
		return err
	}}, nil
}

// tool finds a program of the same version as the test server.
func tool(t *testing.T, kind, name string) string {
	server := map[string][]string{db.Postgres: {"/opt/homebrew/opt/postgresql@*/bin/", "/usr/lib/postgresql/*/bin/"}, db.MySQL: {"/usr/local/mysql/bin/", "/opt/homebrew/opt/mysql*/bin/", "/usr/bin/"}, db.MariaDB: {"/opt/homebrew/opt/mariadb*/bin/", "/usr/bin/"}}[kind]
	for _, f := range server {
		l, _ := filepath.Glob(f + name)
		slices.Sort(l)
		if len(l) > 0 {
			return l[len(l)-1]
		}
	}
	t.Skip("no " + name + " on this computer")
	return ""
}

// programs plays the helper with the real programs of the database.
func (k *kit) programs(t *testing.T) *chest {
	k.PlantValue("password", k.a.Password)
	a, b := k.a, &chest{l: map[string]*kept1{}}
	kind := a.Kind
	if kind == db.MySQL && strings.Contains(k.run("SELECT VERSION()").Rows[0][0].Text, "MariaDB") {
		kind = db.MariaDB
	}
	run := func(cmd recipe.Command, in io.Reader, out io.Writer) error {
		argv := slices.Clone(cmd.Argv)
		if kind == db.Postgres {
			argv = slices.Insert(argv, 1, "--host=127.0.0.1", "--port="+strconv.Itoa(a.Port))
		} else {
			argv = slices.Insert(argv, 1, "--no-defaults", "--protocol=TCP", "--host=127.0.0.1", "--port="+strconv.Itoa(a.Port))
		}
		var said bytes.Buffer
		x := exec.Command(tool(t, kind, argv[0]), argv[1:]...)
		x.Env, x.Stdin, x.Stdout, x.Stderr = append([]string{"LC_ALL=C"}, cmd.Env...), io.MultiReader(strings.NewReader(cmd.Stdin), in), out, &said
		if err := x.Run(); err != nil {
			return fault.New(422, "DBS-LOAD", "It did not work.", "").WithDetail(said.String())
		}
		return nil
	}
	who := recipe.Access{User: a.User, Password: a.Password}
	script := func(text string) error {
		for _, s := range strings.Split(strings.ReplaceAll(text, " \\gexec\n", " \\gexec;\n"), ";\n") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if g, ok := strings.CutSuffix(s, "\\gexec"); ok {
				r, err := k.raw.All(context.Background(), db.Query{SQL: g, TimeoutMs: 20_000})
				if err != nil {
					return err
				}
				s = r.Rows[0][0].Text
			}
			if _, err := k.raw.All(context.Background(), db.Query{SQL: s, TimeoutMs: 20_000}); err != nil {
				return err
			}
		}
		return nil
	}
	ops.Handle(k.Helper, host.OpLook, func(*ops.Call, struct{}) (host.LookOut, error) {
		return host.LookOut{Found: []host.Found{{Kind: kind, Version: "", Unit: "db.service", Running: true, Port: a.Port, Addresses: []string{"127.0.0.1"}, Bytes: -1, Data: t.TempDir()}}}, nil
	})
	ops.Handle(k.Broker, api.OpLook, func(*ops.Call, struct{}) ([]api.Engine, error) { return []api.Engine{}, nil })
	ops.Stream(k.Helper, host.OpDump, func(_ *ops.Call, in host.DumpIn, s *rpc.Stream) error {
		cmd, err := recipe.Dump(kind, in.Database, who, in.Structure)
		if err != nil {
			return err
		}
		return run(cmd, strings.NewReader(""), s)
	})
	ops.Stream(k.Helper, host.OpLoad, func(_ *ops.Call, in host.LoadIn, s *rpc.Stream) error {
		create, err := recipe.Create(kind, in.To, in.Like)
		if err != nil {
			return err
		}
		cmd, err := recipe.Load(kind, "", in.To, who, in.Structure)
		if err != nil {
			return err
		}
		if err := script(create); err != nil {
			if strings.Contains(err.Error(), "exists") {
				return fault.New(409, "DBS-EXISTS", "It is there.", "")
			}
			return err
		}
		if err := s.Send(struct{}{}); err != nil {
			return err
		}
		body, err := io.ReadAll(s.Reader())
		if err == nil {
			err = run(cmd, bytes.NewReader(body), io.Discard)
		}
		if err == nil && !recipe.Complete(kind, body[max(0, len(body)-recipe.Tail):]) {
			err = fault.New(422, "DBS-LOAD", "It is cut.", "")
		}
		if err != nil {
			_ = script(recipe.Drop(kind, in.To))
		}
		return err
	})
	k.Provide("backups", b)
	return b
}

// save makes a copy with the way that the backups use.
func (k *kit) save(b *chest, name string) string {
	k.T.Helper()
	p := forBackups{k.m}
	c := k.m.k.System(context.Background(), "test", "BKP-03")
	l := p.All(context.Background())
	if len(l) != 1 || l[0].Project != "shop0001" {
		k.T.Fatalf("%+v", l)
	}
	var out bytes.Buffer
	info, err := p.Dump(c, l[0].ID, &out)
	if err != nil || info.Database != k.a.Database || info.Number == 0 {
		k.T.Fatalf("%+v %v %v", info, err, fault.From(err).Detail)
	}
	b.mu.Lock()
	b.l[name] = &kept1{id: l[0].ID, info: info, body: out.Bytes(), at: k.m.now()}
	b.mu.Unlock()
	return l[0].ID
}

func done[T any](k *kit, action string, in any, confirm string) (out T) {
	k.T.Helper()
	var j core.JobInfo
	k.own.Confirmed().Do(action, in, confirm, &j)
	if j = k.WaitJob(j.ID); j.State != "succeeded" {
		k.T.Fatalf("%s: %+v", action, j.Error)
	}
	if err := json.Unmarshal(j.Result, &out); err != nil {
		k.T.Fatal(err)
	}
	return out
}

func (k *kit) databases() (l []string) {
	if _, err := k.raw.All(context.Background(), db.Query{SQL: "SELECT 1", TimeoutMs: 5000}); err != nil {
		k.raw = dbtest.Run(k.T, wire.Open, k.a) // an exchange ends every session
	}
	q := "SELECT schema_name FROM information_schema.schemata"
	if k.a.Kind == db.Postgres {
		q = "SELECT datname::text FROM pg_database"
	}
	for _, r := range k.run(q).Rows {
		if n := r[0].Text; strings.HasPrefix(n, k.a.Database+"_") || k.tries && strings.HasPrefix(n, "nova_try_") {
			l = append(l, n)
		}
	}
	return l
}

// TestBKP08_T01_LostRows is the usual case: a few rows are missing.
func TestBKP08_T01_LostRows(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(2500)
		k.run("INSERT INTO orders VALUES (1, 7, 12.50), (2, 8, 0.10)")
		b := k.programs(t)
		id := k.save(b, "c1")
		k.run("DELETE FROM customers WHERE id BETWEEN 100 AND 102")
		k.run("UPDATE customers SET city='Rome' WHERE id=2000")
		k.run("INSERT INTO customers VALUES (9000,'Of today',NULL,NULL)")

		of := RestoreOf{Connection: k.id}
		var c RestoreCopies
		k.own.Do("backups.database.copies", of, "", &c)
		if c.Database != id || len(c.Copies) != 1 || !slices.Contains(c.Ways, "exchange") || c.Free <= 0 {
			t.Fatalf("%+v", c)
		}
		in := RestoreIn{RestoreOf: of, Name: "Shop production", Copy: "c1"}
		k.dev.Confirmed().Refused("backups.database.restore", in, in.Name, "NO-PERMISSION") // T07
		k.own.Confirmed().Refused("backups.database.restore", in, "", "CONFIRM")
		for _, f := range []func(*RestoreIn){func(i *RestoreIn) { i.How = "over" }, func(i *RestoreIn) { i.Copy = "" }, func(i *RestoreIn) { i.How = "tables" }, func(i *RestoreIn) { i.How, i.Structure = "exchange", true }} { // T06
			x := in
			f(&x)
			k.own.Confirmed().Refused("backups.database.restore", x, x.Name, "INVALID")
		}
		x := in
		x.Copy = "c9"
		k.own.Confirmed().Refused("backups.database.restore", x, x.Name, "BKP-GONE")

		r := done[RestoreDone](k, "backups.database.restore", in, in.Name).Restored
		if r.State != "beside" || r.Seconds < 1 || r.Connection == "" || len(r.Notes) != 0 || !slices.Equal(k.databases(), []string{r.Other}) {
			t.Fatalf("%+v %v", r, k.databases())
		}
		// The second database is no database of its own for the plans.
		if l := (forBackups{k.m}).All(t.Context()); len(l) != 1 || l[0].ID != id {
			t.Errorf("%+v", l)
		}
		var d Compared
		k.own.Do("backups.database.compare", CompareIn{r.ID}, "", &d)
		i := slices.IndexFunc(d.Tables, func(t TableCompared) bool { return t.Name == "customers" })
		if i < 0 || !d.Tables[i].Exact || d.Tables[i].Then != 2500 || d.Tables[i].Now != 2498 {
			t.Fatalf("%+v", d)
		}
		var rows RowsCompared
		ask := CompareRowsIn{CompareIn: CompareIn{r.ID}, Schema: d.Tables[i].Schema, Table: "customers"}
		k.own.Do("backups.database.rows", ask, "", &rows)
		if len(rows.Rows) != 3 || len(rows.Changed) != 1 || rows.Looked != 2500 || len(rows.Next) != 0 || rows.Changed[0].Now["city"].Text != "Rome" || rows.Differs {
			t.Fatalf("%+v", rows)
		}
		if rows.Rows[0]["email"].Text != "•••" || !slices.Contains(rows.Covered, "email") {
			t.Error("personal columns are open", rows.Covered, rows.Rows[0])
		}
		k.dev.Refused("backups.database.rows", ask, "", "NO-PERMISSION")

		// One row, then the others that are missing; the changed one stays.
		back := BringIn{Restored: r.ID, Name: in.Name, Schema: ask.Schema, Table: "customers", What: "missing", Keys: []map[string]db.Cell{{"id": db.String("101")}}}
		k.own.Refused("backups.database.bring", back, "", "CONFIRM")
		one := done[BringDone](k, "backups.database.bring", back, in.Name)
		if one.Rows != 1 || len(one.Copies) != 1 || k.one("SELECT email FROM customers WHERE id=101") != "a101@example.com" {
			t.Fatalf("%+v", one)
		}
		back.Keys = nil
		if x := done[BringDone](k, "backups.database.bring", back, in.Name); x.Rows != 2 || x.Changed != 0 || k.one("SELECT city FROM customers WHERE id=2000") != "Rome" {
			t.Fatalf("%+v", x)
		}
		back.What = "all"
		if x := done[BringDone](k, "backups.database.bring", back, in.Name); x.Rows != 0 || x.Changed != 1 || k.one("SELECT count(*) FROM customers WHERE city='Rome'") != "0" {
			t.Fatalf("%+v", x)
		}
		// Exactly the lost data are back, and what is new stayed.
		if k.one("SELECT count(*) FROM customers") != "2501" {
			t.Error("the rows of today are gone")
		}
		k.own.Do("databases.copies.back", CopyIn{k.id, one.Copies[0]}, "", nil)
		if k.one("SELECT count(*) FROM customers WHERE id=101") != "0" {
			t.Error("bringing back cannot be taken back")
		}

		// A whole table that is missing, with its relation.
		k.run("DROP TABLE orders")
		back.Table = "orders"
		if x := done[BringDone](k, "backups.database.bring", back, in.Name); !x.Made || x.Rows != 2 || k.one("SELECT total FROM orders WHERE id=1") != "12.50" {
			t.Fatalf("%+v", x)
		}
		if _, err := k.raw.All(t.Context(), db.Query{SQL: "INSERT INTO orders VALUES (3, 555555, 1)", TimeoutMs: 5000}); err == nil {
			t.Error("the relation of the table was lost")
		}

		k.own.Confirmed().Refused("backups.database.discard", RestoredIn{r.ID, "Other"}, "Other", "DBS-RENAMED")
		k.own.Confirmed().Do("backups.database.discard", RestoredIn{r.ID, in.Name}, in.Name, nil)
		if l := k.databases(); len(l) != 0 {
			t.Error("left:", l)
		}
		k.own.Refused("backups.database.compare", CompareIn{r.ID}, "", "NOT-FOUND")
		k.NoLeaks()
	})
}

// pauses stands for the Deployment Center (BKP-08-T04, T12).
type pauses struct {
	on, off atomic.Int32
	values  string
}

func (p *pauses) Pause(_ *core.Ctx, _, values string) func() {
	p.on.Add(1)
	p.values = values
	return func() { p.off.Add(1) }
}

func TestBKP08_T09_ExchangeAndBack(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(50)
		b := k.programs(t)
		if a.Kind == db.Postgres {
			// These are in no copy of the content.
			k.run(`CREATE ROLE guest_` + a.Database)
			k.run(`GRANT CONNECT ON DATABASE ` + a.Database + ` TO guest_` + a.Database)
			k.run(`ALTER DATABASE ` + a.Database + ` SET search_path = "$user", public, extra`)
			k.run(`ALTER DATABASE ` + a.Database + ` SET statement_timeout = '77s'`)
		}
		k.save(b, "c1")
		k.run("DELETE FROM customers WHERE id>10")
		notice := &pauses{}
		k.m.k.Provide("dep", notice)
		in := RestoreIn{RestoreOf: RestoreOf{Connection: k.id}, Name: "Shop production", Copy: "c1", How: "exchange"}
		stay, halt := context.WithCancel(t.Context())
		// A program that uses the database all the time and connects again.
		var busy sync.WaitGroup
		busy.Go(func() {
			for stay.Err() == nil {
				_, _ = k.dev.Try("databases.rows", RowsIn{TableIn: TableIn{Connection: k.id, Schema: map[string]string{db.Postgres: "public"}[a.Kind], Name: "customers"}}, "")
				time.Sleep(5 * time.Millisecond)
			}
		})
		r := done[RestoreDone](k, "backups.database.restore", in, in.Name).Restored
		one := r.ID
		halt()
		busy.Wait()
		count := func() string {
			s := dbtest.Run(t, wire.Open, a)
			defer s.Close()
			x, err := s.All(t.Context(), db.Query{SQL: "SELECT count(*) FROM customers", TimeoutMs: 5000})
			if err != nil {
				t.Fatal(err)
			}
			return x.Rows[0][0].Text
		}
		if r.State != "exchanged" || r.Until == "" || count() != "50" || len(k.databases()) != 1 || !strings.Contains(r.Other, "_before_") {
			t.Fatalf("%+v %v", r, k.databases())
		}
		if a.Kind == db.Postgres {
			s := dbtest.Run(t, wire.Open, a)
			x, err := s.All(t.Context(), db.Query{SQL: `SELECT current_setting('search_path'), current_setting('statement_timeout'), has_database_privilege('guest_` + a.Database + `', current_database(), 'CONNECT')::text`, TimeoutMs: 5000})
			s.Close()
			if err != nil || x.Rows[0][0].Text != `"$user", public, extra` || x.Rows[0][2].Text != "true" {
				t.Errorf("%+v %v", x.Rows, err)
			}
			s = dbtest.Run(t, wire.Open, a)
			x, err = s.All(t.Context(), db.Query{SQL: `SELECT unnest(setconfig) FROM pg_db_role_setting s JOIN pg_database d ON d.oid=s.setdatabase WHERE datname=current_database()`, TimeoutMs: 5000})
			s.Close()
			if err != nil || len(x.Rows) != 2 {
				t.Errorf("%+v %v", x.Rows, err)
			}
		}
		// The rows of today are in the replaced one and can be seen.
		var d Compared
		k.own.Do("backups.database.compare", CompareIn{r.ID}, "", &d)
		i := slices.IndexFunc(d.Tables, func(t TableCompared) bool { return t.Name == "customers" })
		if d.Tables[i].Then != 10 || d.Tables[i].Now != 50 {
			t.Errorf("%+v", d.Tables)
		}
		k.own.Confirmed().Refused("backups.database.exchange", ExchangeIn{RestoredIn{r.ID, in.Name}, "restored"}, in.Name, "BKP-EXCHANGED")
		k.own.Confirmed().Refused("backups.database.exchange", ExchangeIn{RestoredIn{r.ID, in.Name}, "other"}, in.Name, "INVALID")
		r = nil
		k.own.Confirmed().Do("backups.database.exchange", ExchangeIn{RestoredIn{one, in.Name}, "original"}, in.Name, &r)
		if r.State != "beside" || r.Until != "" || count() != "10" {
			t.Fatalf("%+v %s", r, count())
		}
		r = nil
		k.own.Confirmed().Do("backups.database.exchange", ExchangeIn{RestoredIn{one, in.Name}, "restored"}, in.Name, &r)
		if count() != "50" {
			t.Fatal("not exchanged again")
		}
		if notice.on.Load() != 3 || notice.off.Load() != 3 || notice.values != Production {
			t.Errorf("the notice for visitors: %d on, %d off, for %q", notice.on.Load(), notice.off.Load(), notice.values)
		}
		// After a week the replaced one goes, and not a day before.
		k.m.now = func() time.Time { return time.Now().Add(6 * 24 * time.Hour) }
		if k.m.sweepRestored(t.Context(), true); len(k.databases()) != 1 {
			t.Fatal("too early")
		}
		k.m.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
		if k.m.sweepRestored(t.Context(), false); len(k.databases()) != 0 || count() != "50" {
			t.Fatal("still there", k.databases())
		}
		k.NoLeaks()
	})
}

func TestBKP08_Refusals(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(20)
		b := k.programs(t)
		id := k.save(b, "good")
		in := RestoreIn{RestoreOf: RestoreOf{Connection: k.id}, Name: "Shop test"}
		fails := func(name string, change func(*kept1)) *fault.Fault {
			t.Helper()
			x := *b.l["good"]
			change(&x)
			b.mu.Lock()
			b.l[name] = &x
			b.mu.Unlock()
			in.Copy = name
			var j core.JobInfo
			k.own.Confirmed().Do("backups.database.restore", in, in.Name, &j)
			j = k.WaitJob(j.ID)
			// The other side takes everything back after the job has given up.
			for end := time.Now().Add(5 * time.Second); len(k.databases()) > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			}
			if j.State != "failed" || len(k.databases()) != 0 {
				t.Fatalf("%s: %+v %v", name, j, k.databases())
			}
			return j.Error
		}
		if f := fails("large", func(x *kept1) { x.info.Bytes = 1 << 55 }); f.Code != "BKP-08-E1" || !strings.Contains(f.Message, "GB, and ") { // T02
			t.Errorf("%+v", f)
		}
		if f := fails("newer", func(x *kept1) { x.info.Number, x.info.Version = 990000, "99.0" }); f.Code != "BKP-08-E2" || !strings.Contains(f.Message, "comes from version 99.0, and this server runs ") { // T03
			t.Errorf("%+v", f)
		}
		if f := fails("kind", func(x *kept1) {
			if x.info.Kind = db.MariaDB; b.l["good"].info.Kind == db.MariaDB {
				x.info.Kind = db.MySQL
			}
		}); f.Code != "BKP-08-E2" {
			t.Errorf("%+v", f)
		}
		if f := fails("foreign", func(x *kept1) { x.info.Project = "other001" }); f.Code != "BKP-OTHER" {
			t.Errorf("%+v", f)
		}
		fails("damaged", func(x *kept1) { x.cut = true })
		fails("short", func(x *kept1) { x.body = x.body[:len(x.body)/3] })

		// The test of a copy loads it and leaves nothing.
		p, c := forBackups{k.m}, k.m.k.System(t.Context(), "test", "BKP-11")
		g := b.l["good"]
		k.tries = true
		n, err := p.Try(c, id, g.info, int64(len(g.body)), func(w io.Writer) error { _, err := w.Write(g.body); return err })
		if err != nil || n != 2 || len(k.databases()) != 0 {
			t.Fatalf("%d %v %v", n, err, k.databases())
		}
		if _, err = p.Try(c, id, g.info, 1, func(w io.Writer) error { _, err := w.Write(g.body[:len(g.body)/2]); return err }); a.Kind == db.Postgres && err == nil {
			t.Error("half a copy passed")
		}
		if l, err := k.m.restoredOnes(t.Context(), ``); err != nil || len(l) != 0 {
			t.Errorf("%+v %v", l, err)
		}
		// Only the structure.
		if a.Kind == db.Postgres { // T05
			in.Copy, in.Structure = "good", true
			r := done[RestoreDone](k, "backups.database.restore", in, in.Name).Restored
			var d Compared
			k.own.Do("backups.database.compare", CompareIn{r.ID}, "", &d)
			if len(d.Tables) != 2 || d.Tables[0].Then != 0 || d.Tables[0].Now != 20 {
				t.Errorf("%+v", d.Tables)
			}
			k.own.Confirmed().Refused("backups.database.exchange", ExchangeIn{RestoredIn{r.ID, in.Name}, "restored"}, in.Name, "BKP-EMPTY")
		}
	})
}

// TestBKP09_DatabaseOfAProject: a restored project gets a database of its own.
func TestBKP09_DatabaseOfAProject(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(5)
		b := k.programs(t)
		id := k.save(b, "good")
		at := "127.0.0.1:" + strconv.Itoa(a.Port)
		scheme := map[string]string{db.Postgres: "postgres"}[a.Kind]
		if scheme == "" {
			scheme = "mysql"
		}
		secret := k.Plant("password")
		k.shop.values = []Value{
			{"production", "DATABASE_URL", scheme + "://app:" + secret + "@" + at + "/" + a.Database + "?x=1"},
			{"production", "OWN_URL", scheme + "://app:" + secret + "@db:1234/" + a.Database},
			{"test", "DB_HOST", "127.0.0.1"}, {"test", "DB_PORT", strconv.Itoa(a.Port)}, {"test", "DB_CONNECTION", scheme}, {"test", "DB_USER", "app"}, {"test", "DB_DATABASE", a.Database},
		}
		g := b.l["good"]
		c, err := k.m.k.ForPerson(t.Context(), "Owner", "backups.restore.project", "BKP-09")
		if err != nil {
			t.Fatal(err)
		}
		name, err := (forBackups{k.m}).Beside(c, id, g.info, int64(len(g.body)), func(w io.Writer) error { _, err := w.Write(g.body); return err }, "shop0001")
		if err != nil || !slices.Equal(k.databases(), []string{name}) {
			t.Fatal(name, err, k.databases())
		}
		want := map[string]string{"production/DATABASE_URL": scheme + "://app:" + secret + "@" + at + "/" + name + "?x=1", "test/DB_DATABASE": name}
		if len(k.shop.stored) != 2 || k.shop.stored["production/DATABASE_URL"] != want["production/DATABASE_URL"] || k.shop.stored["test/DB_DATABASE"] != name {
			t.Errorf("%d values: %v", len(k.shop.stored), want)
		}
		// It is a database like every other one, so plans copy it, too.
		if l := (forBackups{k.m}).All(t.Context()); len(l) != 2 {
			t.Errorf("%+v", l)
		}
		k.run("DROP DATABASE " + name)
	})
}

// The file leaves only after a confirmation, once, and to the same session.
func TestBKP08_CopyAsAFile(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(20)
		k.save(k.programs(t), "c1")
		in := RestoreFileIn{RestoreOf: RestoreOf{Connection: k.id}, Name: "Shop production", Copy: "c1"}
		k.dev.Confirmed().Refused("backups.database.file", in, in.Name, "NO-PERMISSION")
		k.own.Confirmed().Refused("backups.database.file", in, "", "CONFIRM")
		take := func(c coretest.Caller, pass string) (h FileHead, b []byte, err error) {
			s := c.Stream("backups.database.fetch", FetchIn{pass})
			defer s.Close()
			for {
				f, err := s.Recv()
				if errors.Is(err, io.EOF) {
					return h, b, nil
				} else if err != nil {
					return h, b, err
				}
				if f.Message != nil {
					if err := json.Unmarshal(f.Message, &h); err != nil {
						return h, b, err
					}
				}
				b = append(b, f.Data...)
			}
		}
		var p FilePass
		k.own.Confirmed().Do("backups.database.file", in, in.Name, &p)
		if _, _, err := take(k.dev, p.Pass); err == nil {
			t.Fatal("another person used the pass")
		}
		h, b, err := take(k.own, p.Pass)
		if err != nil || h.Name == "" || h.Size != int64(len(b)) || len(b) == 0 {
			t.Fatalf("%+v %d %v", h, len(b), err)
		}
		if _, _, err := take(k.own, p.Pass); fault.From(err).Code != "BKP-PASS" {
			t.Fatalf("the pass worked twice: %v", err)
		}
		k.own.Confirmed().Do("backups.database.file", in, in.Name, &p)
		k.m.mu.Lock()
		old := k.m.passes[p.Pass]
		old.until = old.until.Add(-2 * passLife)
		k.m.passes[p.Pass] = old
		k.m.mu.Unlock()
		if _, _, err := take(k.own, p.Pass); fault.From(err).Code != "BKP-PASS" {
			t.Fatalf("the pass outlived its time: %v", err)
		}
	})
}
