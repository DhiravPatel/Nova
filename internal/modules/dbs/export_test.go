package dbs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
	workerdbs "github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (k *kit) down(c coretest.Caller, in ExportIn) (h filapi.Head, body string, err error) {
	k.T.Helper()
	in.Connection = k.id
	s := c.Stream("databases.export", in)
	defer s.Close()
	var b []byte
	for {
		f, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return h, string(b), nil
		}
		if err != nil {
			return h, string(b), err
		}
		if f.Message != nil {
			if err := json.Unmarshal(f.Message, &h); err != nil {
				k.T.Fatal(err)
			}
		}
		b = append(b, f.Data...)
	}
}

func (k *kit) table(name string) OutIn { return OutIn{Schema: k.schema(), Name: name} }

func TestDBS14_T05_ATable(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(3)
		k.run(`INSERT INTO customers VALUES (4, '=1+1', NULL, '-5')`)
		in := ExportIn{OutIn: k.table("customers"), Format: tables.Format{Kind: tables.CSV}}
		h, body, err := k.down(k.own, in)
		if err != nil || h.Name != "customers.csv" || body != "id,name,email,city\r\n1,Name 1,a1@example.com,\"\"\r\n2,Name 2,a2@example.com,\r\n3,Name 3,a3@example.com,Oslo\r\n4,\u200b=1+1,,-5\r\n" {
			t.Errorf("%+v %v\n%s", h, err, body)
		}
		in.Columns, in.Filters, in.Sort = []string{"id", "city"}, []dialect.Filter{{Column: "id", Op: "more", Value: db.String("1")}}, []dialect.Sort{{Column: "id", Down: true}}
		if _, body, err = k.down(k.own, in); err != nil || body != "id,city\r\n4,-5\r\n3,Oslo\r\n2,\r\n" {
			t.Errorf("%v\n%s", err, body)
		}
		// Statements can be run again in an empty table.
		in.Columns, in.Filters, in.Format = nil, nil, tables.Format{Kind: tables.SQL}
		if _, body, err = k.down(k.own, in); err != nil {
			t.Fatal(err)
		}
		k.run(`DELETE FROM customers`)
		k.run(strings.TrimSuffix(body, ";\n"))
		if k.one(`SELECT count(*) FROM customers`) != "4" || k.one(`SELECT name FROM customers WHERE id=4`) != "=1+1" {
			t.Error(body)
		}
		var look ExportLook
		o := k.table("customers")
		o.Connection = k.id
		k.own.Do("databases.export.look", o, "", &look)
		if look.Rows != 4 || !look.Exact || look.Limit != -1 || look.Bytes < 100 || look.Bytes > 200 || len(look.Personal) != 1 || look.TooMany {
			t.Errorf("%+v", look)
		}
		k.dev.Refused("databases.export.look", o, "", "NO-PERMISSION")
	})
}

func TestDBS14_T06_AQuery(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(3)
		in := ExportIn{OutIn: OutIn{Text: "SELECT id, name AS n FROM customers WHERE id > :from ORDER BY id;", Values: map[string]db.Cell{"from": db.String("1")}}, Format: tables.Format{Kind: tables.JSON}}
		_, body, err := k.down(k.own, in)
		if err != nil || body != "[\n{\"id\":2,\"n\":\"Name 2\"},\n{\"id\":3,\"n\":\"Name 3\"}\n]\n" {
			t.Errorf("%v\n%s", err, body)
		}
		o := in.OutIn
		o.Connection = k.id
		var look ExportLook
		k.own.Do("databases.export.look", o, "", &look)
		if look.Rows != 2 || !look.Exact {
			t.Errorf("%+v", look)
		}
		o.Text = "SELECT id, id FROM customers" // cannot be counted everywhere
		k.own.Do("databases.export.look", o, "", &look)
		for _, text := range []string{"DELETE FROM customers WHERE id=1", "SELECT 1; SELECT 2", "UPDATE customers SET name='x'"} {
			in.Text, in.Values = text, nil
			if _, body, err := k.down(k.own, in); fault.From(err).Code != "DBS-ONLY-READS" || body != "" {
				t.Errorf("%s: %v", text, err)
			}
		}
	})
}

func TestDBS14_T07_PersonalData(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(3)
		k.run(`UPDATE customers SET email='a1@example.com' WHERE id=2`)
		in := ExportIn{OutIn: k.table("customers"), Format: tables.Format{Kind: tables.CSV}}
		in.Sort = []dialect.Sort{{Column: "id"}}
		if _, body, err := k.down(k.own, in); fault.From(err).Code != "DBS-COVERED" || body != "" {
			t.Fatalf("%v %s", err, body)
		}
		in.Cover = true
		_, body, err := k.down(k.own, in)
		l := regexp.MustCompile(`[a-z0-9]{16}@example\.invalid`).FindAllString(body, -1)
		if err != nil || strings.Contains(body, "@example.com") || len(l) != 3 || l[0] != l[1] || l[0] == l[2] {
			t.Fatalf("%v\n%s", err, body)
		}
		// Another export has other stand-ins.
		if _, again, _ := k.down(k.own, in); strings.Contains(again, l[0]) {
			t.Error("the stand-ins are the same in two exports")
		}
		// Nobody finds out a covered value by asking.
		for _, o := range []OutIn{
			{Schema: k.schema(), Name: "customers", Filters: []dialect.Filter{{Column: "email", Op: "is", Value: db.String("a1@example.com")}}},
			{Schema: k.schema(), Name: "customers", Sort: []dialect.Sort{{Column: "email"}}},
			{Text: "SELECT email AS x FROM customers"},
			{Text: "SELECT id FROM customers WHERE email LIKE 'a1%'"},
		} {
			if _, body, err := k.down(k.own, ExportIn{OutIn: o, Cover: true, Format: in.Format}); fault.From(err).Code != "DBS-COVERED" || body != "" {
				t.Errorf("%+v: %v %s", o, err, body)
			}
			o.Connection = k.id
			k.own.Refused("databases.export.look", o, "", "DBS-COVERED")
		}
		events := k.events("database.exported")
		k.own.Do("databases.uncover", UncoverIn{k.id, k.schema(), "customers", []string{"email"}}, "", nil)
		in.Cover = false
		if _, body, err = k.down(k.own, in); err != nil || !strings.Contains(body, "a1@example.com") {
			t.Errorf("%v\n%s", err, body)
		}
		if e := events(); e.Data["personal"] != true || e.Data["count"] != int64(3) || e.Data["table"] != "customers" {
			t.Errorf("%+v", e)
		}
	})
}

// events waits for one event of a name.
func (k *kit) events(name string) func() core.Event {
	ch := make(chan core.Event, 10)
	k.On(name, func(_ context.Context, e core.Event) { ch <- e })
	return func() core.Event {
		select {
		case e := <-ch:
			return e
		case <-time.After(5 * time.Second):
			k.T.Fatal("no event " + name)
			return core.Event{}
		}
	}
}

func TestDBS14_T08_Limit(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Production)
		k.fill(200)
		if _, err := k.Settings.Set(k.ctx(t), "test", "", setExport, 150); err != nil {
			t.Fatal(err)
		}
		in := ExportIn{OutIn: OutIn{Schema: k.schema(), Name: "customers", Columns: []string{"id", "city"}}, Format: tables.Format{Kind: tables.CSV}}
		_, body, err := k.down(k.own, in)
		if f := fault.From(err); f.Code != "DBS-14-E1" || body != "" || !strings.HasPrefix(f.Message, "More than 150 rows") {
			t.Fatalf("%v", err)
		}
		if _, _, err := k.down(k.own, ExportIn{OutIn: OutIn{Text: "SELECT id, city FROM customers"}, Format: in.Format}); fault.From(err).Code != "DBS-14-E1" {
			t.Fatalf("%v", err)
		}
		// Where counting is not possible, the reading stops at the limit.
		if _, body, err := k.down(k.own, ExportIn{OutIn: OutIn{Text: "SELECT id, id FROM customers"}, Format: in.Format}); fault.From(err).Code != "DBS-14-E1" || strings.Count(body, "\n") > 151 {
			t.Fatalf("%v", err)
		}
		in.Filters = []dialect.Filter{{Column: "id", Op: "less", Value: db.String("150")}}
		if _, body, err = k.down(k.own, in); err != nil || strings.Count(body, "\n") != 150 {
			t.Errorf("%v %d", err, strings.Count(body, "\n"))
		}
		o := OutIn{Connection: k.id, Schema: k.schema(), Name: "customers"}
		var look ExportLook
		k.own.Do("databases.export.look", o, "", &look)
		if !look.TooMany || look.Limit != 150 || look.Approval {
			t.Errorf("%+v", look)
		}
	})
}

func TestDBS14_T09_IntoAFolder(t *testing.T) {
	k := start(t, dbtest.Postgres(t), Test)
	workerdbs.RegisterExport(k.Worker)
	k.fill(5000)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	in := ExportFileIn{ExportIn: ExportIn{OutIn: k.table("customers"), Format: tables.Format{Kind: tables.XLSX}}, Folder: safefs.Name(dir), File: "out.xlsx"}
	in.Connection = k.id
	run := func() core.JobInfo {
		var j core.JobInfo
		k.own.Do("databases.export.file", in, "", &j)
		return k.WaitJob(j.ID)
	}
	j := run()
	var out ExportDone
	if j.Error != nil || json.Unmarshal(j.Result, &out) != nil || out.Rows != 5000 || string(out.Path) != dir+"/out.xlsx" {
		t.Fatalf("%+v", j)
	}
	f, err := os.Open(dir + "/out.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	i, _ := f.Stat()
	l, err := tables.See(tables.Input{Name: "out.xlsx", Size: i.Size(), At: f, Open: func() (io.ReadCloser, error) {
		return io.NopCloser(io.NewSectionReader(f, 0, i.Size())), nil
	}}, tables.Format{})
	if err != nil || l.Lines != 5000 || i.Size() != out.Bytes {
		t.Errorf("%v %d lines, %d bytes", err, l.Lines, i.Size())
	}
	// What exists stays, and nothing unfinished is left.
	if j := run(); j.Error == nil || j.Error.Code != "FIL-NAME-TAKEN" {
		t.Errorf("%+v", j.Error)
	}
	in.File, in.Text, in.Schema, in.Name = "bad.csv", "SELECT 1/(3000-id) FROM customers", "", ""
	in.Format.Kind = tables.CSV
	if j := run(); j.Error == nil {
		t.Error("a failing query was exported")
	}
	for range 50 {
		if e, _ := os.ReadDir(dir); len(e) == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e, _ := os.ReadDir(dir)
	t.Errorf("left: %v", e)
}
