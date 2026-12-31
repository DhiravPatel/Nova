package dbs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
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
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	work "github.com/nova-desktop/nova/internal/worker/dbs"
)

// box plays the broker and the helper of a server.
type box struct {
	mu         sync.Mutex
	containers []api.DbFound
	services   []host.Found
	installs   []api.DbInstallIn
	removes    []api.DbRemoveIn
	install    func(api.DbInstallIn) error
	admit      func(host.AdmitIn) error
}

func (k *kit) serve(b *box) {
	r := k.Broker
	ops.Handle(r, api.OpLook, func(*ops.Call, struct{}) ([]api.Engine, error) {
		return []api.Engine{{Kind: "docker", Name: "Docker", State: api.Works, Weak: []string{}, Missing: []string{}}, {Kind: "podman", State: api.Absent}}, nil
	})
	ops.Handle(r, api.OpDbLook, func(*ops.Call, api.DbLookIn) ([]api.DbFound, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return append([]api.DbFound{}, b.containers...), nil
	})
	ops.Stream(r, api.OpDbInstall, func(_ *ops.Call, in api.DbInstallIn, s *rpc.Stream) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.installs = append(b.installs, in)
		if err := s.Send(api.DbStep{Step: "pull", Done: 1, Total: 2}); err != nil {
			return err
		}
		if b.install != nil {
			if err := b.install(in); err != nil {
				return err
			}
		}
		ref := api.Ref{Engine: in.Engine, ID: strings.Repeat("a", 64), Name: api.DbPrefix + in.Name}
		b.containers = append(b.containers, api.DbFound{Ref: ref, Kind: in.Kind, Version: "17.2", Inside: 5432, Running: true, Ports: []api.Port{{Address: "127.0.0.1", Port: in.Port}}, Installed: in.Name, Project: in.Project})
		return s.Send(api.DbStep{Step: "done", Installed: &api.DbInstalled{Ref: ref, Version: "17.2", Port: in.Port, Admin: "postgres"}})
	})
	ops.Handle(r, api.OpDbRemove, func(_ *ops.Call, in api.DbRemoveIn) (api.DbRemoved, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.removes = append(b.removes, in)
		b.containers = slices.DeleteFunc(b.containers, func(f api.DbFound) bool { return f.Installed == in.Name })
		return api.DbRemoved{Container: true, Data: in.Data}, nil
	})
	ops.Handle(k.Helper, host.OpLook, func(*ops.Call, struct{}) (host.LookOut, error) {
		return host.LookOut{Found: append([]host.Found{}, b.services...), Offers: []string{"postgresql"}}, nil
	})
	ops.Handle(k.Helper, host.OpAdmit, func(_ *ops.Call, in host.AdmitIn) (host.AdmitOut, error) {
		return host.AdmitOut{Account: in.Account, Databases: []string{}}, b.admit(in)
	})
	ops.Handle(k.Worker, work.OpFilesFind, func(_ *ops.Call, in work.FindIn) (work.Found, error) {
		p := in.Folders[0]
		return work.Found{Files: []work.FoundFile{{Path: p + "/data/app.db", Size: 4096}, {Path: p + "/backup/app.db", Size: 4096, Copy: true}}}, nil
	})
	k.Provide("ctr", rules{})
}

type rules struct{}

func (b *box) removed() []api.DbRemoveIn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.removes)
}

func (rules) Facts(context.Context) api.Rules { return api.Rules{} }

func TestDBS01_Overview(t *testing.T) {
	t.Parallel()
	a := dbtest.Postgres(t)
	k := start(t, a, Test)
	b := &box{
		services: []host.Found{{Kind: "postgresql", Version: "13.4", Unit: "postgresql.service", Running: true, Port: a.Port, Addresses: []string{"127.0.0.1", "::1"}, Bytes: 5}, {Kind: "redis", Version: "7.2.1", Unit: "redis.service", Port: 6379, Running: true, Addresses: []string{"0.0.0.0"}, Open: true, Bytes: -1}},
		containers: []api.DbFound{
			{Ref: api.Ref{Engine: "docker", ID: "1", Name: "shop-db-1"}, Kind: "mysql", Version: "8.0.36", Inside: 3306, Running: true, Inner: []string{"172.18.0.4"}, Service: "db", Folder: "/srv/shop"},
			{Ref: api.Ref{Engine: "docker", ID: "2", Name: "wide"}, Kind: "mariadb", Version: "11.8", Inside: 3306, Running: true, Ports: []api.Port{{Address: "0.0.0.0", Port: 3307}}},
			{Ref: api.Ref{Engine: "docker", ID: "3", Name: "secret"}, Kind: "mariadb", Version: "11.8", Inside: 3306, Running: true, Folder: "/srv/other/deploy"},
		},
	}
	k.serve(b)
	k.shop.values = []Value{{"development", "DATABASE_URL", "mysql://app:pw-in-variable@db:3306/shop"}}
	k.PlantValue("variable", "pw-in-variable")
	var o OverviewOut
	k.dev.Do("databases.overview", struct{}{}, "", &o)
	by := map[string]Found{}
	for _, f := range o.Found {
		by[f.Name] = f
	}
	if f := by["postgresql"]; f.Connection != k.id || f.Open || f.Support != "ended" {
		t.Errorf("%+v", f)
	}
	if f := by["shop-db-1"]; f.Project != "shop0001" || f.Host != "172.18.0.4" || f.Port != 3306 || len(f.Access) != 1 || f.Access[0].User != "app" || f.Support != "ended" {
		t.Errorf("%+v", f)
	}
	if f := by["app.db"]; f.Kind != "sqlite" || f.Project != "shop0001" {
		t.Errorf("%+v", f)
	}
	if !slices.ContainsFunc(o.Found, func(f Found) bool { return f.BackupCopy }) {
		t.Error("a copy looks like the living database")
	}
	if !by["wide"].Open || !by["redis"].Open || by["wide"].Port != 3307 {
		t.Errorf("%+v", by)
	}
	// The project of somebody else is not betrayed by its database.
	if _, ok := by["secret"]; ok || o.Engine != "docker" || len(o.Projects) != 1 || len(o.Partial) != 0 {
		t.Errorf("%+v", o)
	}
	// The password in the variable goes only to this very database.
	x := &Connection{settled: settled{Host: "172.18.0.4", Port: 3306}}
	v, _ := takeApart(k.shop.values[0].Value)
	c := k.ctx(t)
	if !k.m.leads(c, v, "shop0001", x) {
		t.Error("the name inside the project is not understood")
	}
	for _, bad := range []*Connection{{settled: settled{Host: "172.18.0.5", Port: 3306}}, {settled: settled{Host: "172.18.0.4", Port: 3307}}, {settled: settled{Host: "db", Port: 3307}}, {settled: settled{Host: "172.18.0.4", Port: 3306, Tunnel: &Tunnel{Host: "evil"}}}} {
		if k.m.leads(c, v, "shop0001", bad) {
			t.Errorf("the password would go to %+v", bad.settled)
		}
	}
	// The container was created anew and has another address.
	x.Kind, x.Source = "mysql", k.m.behind(c, x)
	b.mu.Lock()
	b.containers[0].Inner = []string{"172.18.0.9"}
	b.mu.Unlock()
	k.dev.Do("databases.find", struct{}{}, "", nil)
	if k.m.follow(c, x); x.Host != "172.18.0.9" {
		t.Error(x.Host)
	}
	k.NoLeaks()
}

func TestDBS01_E1_Admit(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(3)
		b := &box{services: []host.Found{{Kind: a.Kind, Unit: "x.service", Running: true, Port: a.Port, Addresses: []string{"127.0.0.1"}, Bytes: -1}}}
		b.admit = func(in host.AdmitIn) error {
			q, err := "", error(nil)
			if a.Kind == db.Postgres {
				q, err = recipe.AdmitPostgres(in.Account, in.Verifier, in.Rights)
			} else {
				q, err = recipe.AdmitMySQL(in.Account, in.Password, in.Rights, []string{a.Database}, "localhost", "127.0.0.1")
			}
			if err != nil {
				return err
			}
			for _, s := range strings.Split(strings.ReplaceAll(q, " \\gexec\n", " \\gexec;\n"), ";\n") {
				s = strings.TrimSpace(s)
				// psql runs what such a query answers.
				if g, ok := strings.CutSuffix(s, "\\gexec"); ok {
					for _, r := range k.run(g).Rows {
						k.run(r[0].Text)
					}
				} else if s != "" {
					k.run(s)
				}
			}
			return nil
		}
		k.serve(b)
		in := AdmitIn{Found: "service:x.service", Rights: "read", Name: "By the server", Label: Test, Database: a.Database}
		k.dev.Confirmed().Refused("databases.admit", in, in.Name, "NO-PERMISSION")
		k.own.Refused("databases.admit", in, "", "CONFIRM")
		var out ConnectOut
		k.own.Do("databases.admit", in, in.Name, &out)
		if out.Connection.Account != "read" || !strings.HasPrefix(out.Connection.User, "nova_") {
			t.Fatalf("%+v", out.Connection)
		}
		if l, err := k.query(k.dev, QueryIn{Connection: out.Connection.ID, Text: "SELECT count(*) FROM customers"}); err != nil || last(l).Done == nil {
			t.Fatalf("%+v %v", last(l).Failed, err)
		}
	})
}

func TestDBS03_InstallAndRemove(t *testing.T) {
	t.Parallel()
	a := dbtest.Postgres(t)
	k := start(t, a, Test)
	b := &box{}
	b.install = func(in api.DbInstallIn) error {
		k.PlantValue("application", in.Password)
		k.PlantValue("administrator", in.AdminPassword)
		k.run("DROP ROLE IF EXISTS postgres")
		k.run("CREATE ROLE postgres SUPERUSER LOGIN PASSWORD '" + in.AdminPassword + "'")
		q, err := recipe.Application(in.Kind, in.Database, in.User, in.Password)
		if err != nil {
			return err
		}
		for _, s := range strings.Split(q, ";\n") {
			if s != "" {
				k.run(s)
			}
		}
		return nil
	}
	k.serve(b)
	var o OfferOut
	k.dev.Do("databases.offer", struct{}{}, "", &o)
	if o.Engine != "docker" || o.Kinds[0].Kind != "postgresql" || o.Kinds[0].Versions[0].Version != "18" || !slices.Equal(o.Service, []string{"postgresql"}) {
		t.Fatalf("%+v", o)
	}
	name := "shop-" + randomName(5)
	in := InstallIn{Kind: "postgresql", Version: "17", How: "container", Name: name, Size: "small", Project: "shop0001", Variable: "DATABASE_URL", Port: a.Port, Extensions: []string{"pg_trgm", "uuid-ossp"}}
	for _, f := range []func(*InstallIn){func(i *InstallIn) { i.Name = "Shop" }, func(i *InstallIn) { i.Version = "9" }, func(i *InstallIn) { i.Extensions = []string{"plpython3u"} }, func(i *InstallIn) { i.Port = 80 }, func(i *InstallIn) { i.Size = "huge" }, func(i *InstallIn) { i.How = "magic" }, func(i *InstallIn) { i.Variable = "A B" }} {
		x := in
		f(&x)
		k.dev.Refused("databases.install", x, "", "INVALID")
	}
	k.As("Operator").Refused("databases.install", in, "", "NO-PERMISSION")
	var j core.JobInfo
	k.dev.Do("databases.install", in, "", &j)
	if j = k.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	var d InstallDone
	if err := json.Unmarshal(j.Result, &d); err != nil || d.Connection == "" || d.Variable != "DATABASE_URL" {
		t.Fatalf("%s", j.Result)
	}
	for _, n := range d.Notes { // the test server may have been built without them
		if !strings.HasPrefix(n, "extension:") {
			t.Error(n)
		}
	}
	p, err := takeApart(k.shop.stored["development/DATABASE_URL"])
	if err != nil || p.Host != "127.0.0.1" || p.Port != a.Port || p.Database != strings.ReplaceAll(name, "-", "_") {
		t.Fatalf("%+v %v", p, err)
	}
	// The connection has only the rights of the application; accounts are
	// managed with those of the administrator all the same.
	var acc AccountsOut
	k.own.Do("databases.accounts", OneIn{d.Connection}, "", &acc)
	if !acc.Admin {
		t.Error("accounts cannot be managed")
	}
	l, err := k.query(k.dev, QueryIn{Connection: d.Connection, Text: "SELECT current_user"})
	if err != nil || !slices.ContainsFunc(l, func(m QueryMsg) bool { return len(m.Rows) > 0 && m.Rows[0][0].Text == p.User }) {
		t.Fatalf("%+v %v", l, err)
	}
	k.dev.Refused("databases.install", in, "", "DBS-NAME-TAKEN")

	// From home: an account of its own, which ends with the person.
	var h HomeOut
	k.dev.Do("databases.home", OneIn{d.Connection}, "", &h)
	if h.Open || !h.Can || !strings.Contains(h.Tunnel, ":127.0.0.1:") || len(h.Clients) == 0 {
		t.Fatalf("%+v", h)
	}
	var made HomeMakeOut
	k.dev.Do("databases.home.make", HomeMakeIn{d.Connection, "read", 30}, "", &made)
	k.dev.Refused("databases.home.make", HomeMakeIn{d.Connection, "read", 0}, "", "DBS-HOME-THERE")
	y := a
	y.User, y.Password, y.Database = made.User, made.Password, p.Database
	var arrived HomeTestOut
	k.dev.Do("databases.home.test", OneIn{d.Connection}, "", &arrived)
	if arrived.Arrived {
		t.Error("nobody is there yet")
	}
	s := dbtest.Run(t, wire.Open, y)
	k.dev.Do("databases.home.test", OneIn{d.Connection}, "", &arrived)
	if !arrived.Arrived {
		t.Error("the session was not seen")
	}
	s.Close()
	k.m.now = func() time.Time { return time.Now().AddDate(0, 0, 31) }
	k.m.endHomes(t.Context())
	if n := k.one("SELECT count(*) FROM pg_roles WHERE rolname='" + made.User + "'"); n != "0" {
		t.Error("the account outlived its time")
	}
	k.m.now = time.Now
	b.mu.Lock()
	b.containers[0].Ports = []api.Port{{Address: "0.0.0.0", Port: a.Port}}
	b.mu.Unlock()
	k.dev.Do("databases.find", struct{}{}, "", nil)
	k.dev.Refused("databases.home.make", HomeMakeIn{d.Connection, "read", 0}, "", "DBS-20-E1")

	// The data are a question of their own.
	dev := k.dev.Confirmed()
	dev.Refused("databases.remove", RemoveIn{Connection: d.Connection, Name: name}, "other", "CONFIRM")
	dev.Refused("databases.remove", RemoveIn{Connection: k.id, Name: "Shop test"}, "Shop test", "DBS-NOT-OURS")
	dev.Do("databases.remove", RemoveIn{Connection: d.Connection, Name: name}, name, nil)
	if l := b.removed(); len(l) != 1 || l[0].Data {
		t.Fatalf("%+v", l)
	}
	k.dev.Refused("databases.structure", StructureIn{Connection: d.Connection}, "", "NOT-FOUND")
	var v OverviewOut
	k.dev.Do("databases.overview", struct{}{}, "", &v)
	if len(v.Left) != 1 {
		t.Fatalf("%+v", v.Left)
	}
	k.dev.Refused("databases.install", in, "", "DBS-DATA-LEFT")
	k.dev.Confirmed().Do("databases.remove", RemoveIn{Installed: v.Left[0].Installed, Name: name, Data: true}, name, nil)
	if !b.removed()[1].Data {
		t.Fatal("the data stayed")
	}
	k.NoLeaks()
}

func TestDBS03_FailureLeavesNothing(t *testing.T) {
	t.Parallel()
	k := start(t, dbtest.Postgres(t), Test)
	b := &box{install: func(api.DbInstallIn) error { return fault.Spec("DBS-03-E2") }}
	k.serve(b)
	in := InstallIn{Kind: "valkey", Version: "9", How: "container", Name: "cache", Size: "small"}
	var j core.JobInfo
	k.dev.Do("databases.install", in, "", &j)
	if j = k.WaitJob(j.ID); j.State != "failed" || j.Error.Code != "DBS-03-E2" {
		t.Fatalf("%+v", j)
	}
	// Other ports were tried, and none twice.
	b.mu.Lock()
	tries := slices.Clone(b.installs)
	b.install = nil
	b.mu.Unlock()
	if len(tries) != 5 || tries[0].Port == tries[1].Port {
		t.Error(tries)
	}
	if l, err := k.m.installed(t.Context(), ``); err != nil || len(l) != 0 {
		t.Error(l, err)
	}
	k.dev.Do("databases.install", in, "", &j)
	if j = k.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	_ = coretest.Account
}
