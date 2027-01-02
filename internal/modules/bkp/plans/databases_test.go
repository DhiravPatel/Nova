package plans_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

// servers plays the databases of this server.
type servers struct {
	mu      sync.Mutex
	shop    string
	content string
	refuse  error // in the middle of the copy
	load    error
	tables  int64
	tried   []string
	made    map[string]string // project: content
}

func (s *servers) All(context.Context) []plans.Database {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []plans.Database{{ID: "db-shop", Name: "Shop data", Project: s.shop, Bytes: 100}, {ID: "db-loose", Name: "Loose", Bytes: -1}}
}

func (s *servers) Sees(*core.Person, string) bool { return true }

func (s *servers) Dump(_ *core.Ctx, id string, to io.Writer) (plans.DatabaseInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := plans.DatabaseInfo{Kind: "postgresql", Version: "18.1", Number: 180001, Database: "shop"}
	if id == "db-shop" {
		info.Project = s.shop
	}
	if _, err := io.WriteString(to, id+s.content); err != nil {
		return info, err
	}
	if id == "db-shop" && s.refuse != nil {
		return info, s.refuse
	}
	return info, nil
}

func (s *servers) Try(_ *core.Ctx, id string, _ plans.DatabaseInfo, size int64, write func(io.Writer) error) (int64, error) {
	var b bytes.Buffer
	if err := write(&b); err != nil {
		return -1, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if int64(b.Len()) != size || !strings.HasPrefix(b.String(), id) {
		return -1, errors.New("another content")
	}
	s.tried = append(s.tried, id)
	return s.tables, s.load
}

func (s *servers) Beside(_ *core.Ctx, _ string, _ plans.DatabaseInfo, _ int64, write func(io.Writer) error, project string) (string, error) {
	var b bytes.Buffer
	if err := write(&b); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.made[project] = b.String()
	return "shop_copy", nil
}

func TestBKP03_DatabasesOfServers(t *testing.T) {
	s := &servers{content: strings.Repeat("row\n", 200_000), tables: 7, made: map[string]string{}}
	b := start(t, nil, prjtest.Options{Also: []func(*core.Kernel) error{func(k *core.Kernel) error { k.Provide("bkp.databases", plans.Databases(s)); return nil }}})
	b.Put("shop/data.txt", "first")
	b.shop = b.bring("shop")
	s.mu.Lock()
	s.shop = b.shop
	s.mu.Unlock()
	b.target("Alpha")
	b.key()
	b.plan = b.makePlan(M{"records": true}).Plan.ID

	part := func(c *plans.Copy, id string) *plans.Part {
		t.Helper()
		i := slices.IndexFunc(c.Parts, func(p plans.Part) bool { return p.ID == id })
		if i < 0 {
			t.Fatalf("no part %s in %+v", id, c.Parts)
		}
		return &c.Parts[i]
	}
	c := b.run(nil)
	if p := part(c, "db-shop"); p.Kind != "database" || p.Version != "18.1" || p.Project != b.shop || p.Error != nil || p.Bytes != int64(len("db-shop"+s.content)) {
		t.Fatalf("%+v", p)
	}
	part(c, "db-loose")

	// A database that refuses in the middle leaves no half copy, and the others
	// are copied all the same.
	s.mu.Lock()
	s.refuse = fault.New(502, "DBS-DUMP", "The database could not be copied.", "").WithDetail("permission denied for table orders")
	s.mu.Unlock()
	d := b.run(nil)
	if p := part(d, "db-shop"); p.Error == nil || p.Error.Code != "BKP-03-E1" || !strings.Contains(p.Error.Detail, "permission denied") || p.Bytes != 0 {
		t.Fatalf("%+v", p)
	}
	if p := part(d, "db-loose"); p.Error != nil {
		t.Fatalf("%+v", p)
	}
	l, err := b.m.DatabaseCopies(t.Context(), "db-shop")
	if err != nil || slices.ContainsFunc(l, func(x plans.DatabaseCopy) bool { return x.Copy == d.ID }) || !slices.ContainsFunc(l, func(x plans.DatabaseCopy) bool { return x.Copy == c.ID }) {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := b.m.OpenDatabase(t.Context(), d.ID, "db-shop"); err == nil {
		t.Error("the refused one can be opened")
	}
	o, err := b.m.OpenDatabase(t.Context(), c.ID, "db-shop")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := o.Read(t.Context(), &got); err != nil || got.String() != "db-shop"+s.content || o.Info.Number != 180001 {
		t.Error("another content", got.Len(), err)
	}
	o.Close()

	// A plan can hold single databases only.
	s.mu.Lock()
	s.refuse = nil
	s.mu.Unlock()
	single := b.makePlan(M{"name": "Only", "everything": false, "databases": []string{"db-loose"}}).Plan
	if e := b.run(M{"plan": single.ID}); len(e.Parts) != 1 || e.Parts[0].ID != "db-loose" {
		t.Errorf("%+v", e.Parts)
	}
	b.admin.Refused("backups.plan.set", M{"name": "Bad", "everything": false, "databases": []string{"nothing"}, "targets": single.Targets}, "", "INVALID")

	// The test of a copy loads it. One that cannot be loaded fails it.
	b.free()
	good := result[plans.Test](t, b.well(b.Job(b.admin.Confirmed(), "backups.test", M{"plan": single.ID}, "")))
	if i := slices.IndexFunc(good.Checks, func(k plans.Check) bool { return k.What == "database" }); !good.OK || i < 0 || good.Checks[i].N != 7 {
		t.Errorf("%+v", good)
	}
	s.mu.Lock()
	s.load = fault.New(422, "DBS-LOAD", "The copy could not be read into the database.", "")
	s.mu.Unlock()
	b.free()
	if j := b.Job(b.admin.Confirmed(), "backups.test", M{"plan": single.ID}, ""); j.State != "failed" || j.Error.Code != "BKP-11-E1" {
		t.Errorf("%+v", j)
	}
	b.free()

	// Its contents are not for people without the right to restore.
	b.Dev.Refused("backups.browse", M{"copy": c.ID, "kind": "database", "id": "db-shop"}, "", "NOT-FOUND")

	// A copy of a project gets a database of its own.
	in := M{"copy": c.ID, "name": moment(c), "project": b.shop, "as": "copy"}
	p := result[plans.ProjectOut](t, b.well(b.Job(b.admin.Confirmed(), "backups.restore.project", in, moment(c))))
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.made) != 1 || s.made[p.Project] != "db-shop"+s.content {
		t.Errorf("%d made for %s", len(s.made), p.Project)
	}
}

// DBS, APP and CTR each copy their own, and one thing can be copied alone.
func TestCTR18_OneVolumeAlone(t *testing.T) {
	s := &servers{content: "rows", made: map[string]string{}}
	v := &volumes{}
	b := start(t, nil, prjtest.Options{Also: []func(*core.Kernel) error{func(k *core.Kernel) error {
		k.Provide("bkp.databases", plans.Databases(s))
		k.Provide("bkp.volumes", plans.Databases(v))
		return nil
	}}})
	b.target("Alpha")
	b.key()
	m, _ := core.Use[*plans.Module](b.Kernel, "backups")
	c := b.System(t.Context(), "volumes.backup", "CTR-18")
	if _, err := m.RunOne(c, "volume-docker/none"); err == nil {
		t.Error("it does not exist")
	}
	job, err := m.RunOne(c, "volume-docker/files")
	if err != nil {
		t.Fatal(err)
	}
	if j := b.WaitJob(job.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	l, err := m.DatabaseCopies(t.Context(), "volume-docker/files")
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if l, _ := m.DatabaseCopies(t.Context(), "db-loose"); len(l) != 0 {
		t.Error("more was copied than one volume")
	}
	o, err := m.OpenDatabase(t.Context(), l[0].Copy, "volume-docker/files")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var w bytes.Buffer
	if err := o.Read(t.Context(), &w); err != nil || w.String() != "an archive" || o.Info.Kind != "volume" {
		t.Error(w.String(), o.Info, err)
	}
}

type volumes struct{ servers }

func (v *volumes) All(context.Context) []plans.Database {
	return []plans.Database{{ID: "volume-docker/files", Name: "files", Bytes: -1}}
}
func (v *volumes) Dump(_ *core.Ctx, _ string, to io.Writer) (plans.DatabaseInfo, error) {
	_, err := io.WriteString(to, "an archive")
	return plans.DatabaseInfo{Kind: "volume", Version: "1"}, err
}
