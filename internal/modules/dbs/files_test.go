package dbs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/lite"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/paths"
	workerdbs "github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// files is a kit without a server: only the worker opens databases.
func filesKit(t *testing.T) (*kit, safefs.Name) {
	t.Helper()
	a := dbtest.SQLite(t)
	k := &kit{a: a, shop: &shop{stored: map[string]string{}}}
	// Copies of rows are sealed with the master key.
	dir := t.TempDir()
	key := paths.Dev(dir).MasterKey()
	if err := errors.Join(os.MkdirAll(filepath.Dir(key), 0o700), os.WriteFile(key, make([]byte, 32), 0o600)); err != nil {
		t.Fatal(err)
	}
	k.Kit = coretest.NewIn(t, dir, func(x *core.Kernel) error {
		x.Provide("dbs.projects", Projects(k.shop))
		return scr.Register(x)
	}, func(x *core.Kernel) (err error) { k.m, err = New(x, nil); return err })
	workerdbs.Register(k.Worker)
	k.dev, k.own = k.As("Developer"), k.As("Owner").Confirmed()
	k.raw = dbtest.Run(t, lite.Open, a)
	k.run(`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT, city TEXT)`)
	return k, safefs.Name(a.File)
}

func (k *kit) open(p safefs.Name, write bool) FileOpenOut {
	k.T.Helper()
	var out FileOpenOut
	k.dev.Do("databases.file.open", FileOpenIn{p, write}, "", &out)
	k.id = out.Connection.ID
	return out
}

func (k *kit) job(action string, in any) core.JobInfo {
	k.T.Helper()
	var j core.JobInfo
	k.dev.Do(action, in, "", &j)
	return k.WaitJob(j.ID)
}

func TestDBS21_T10_Open(t *testing.T) {
	k, path := filesKit(t)
	k.fill(3)
	out := k.open(path, false)
	if x := out.Connection; x.Name != "test.sqlite" || x.Kind != db.SQLite || x.Level != LevelRead || x.Label != Own || !strings.HasPrefix(x.Version, "3.") || out.Look.Bytes == 0 || !out.Look.Writable || out.Look.Missing || out.Look.Network {
		t.Fatalf("%+v %+v", x, out.Look)
	}
	var rows RowsOut
	k.dev.Do("databases.rows", RowsIn{TableIn: TableIn{k.id, "", "customers"}, Rows: 50}, "", &rows)
	if len(rows.Rows) != 3 {
		t.Errorf("%+v", rows)
	}
	change := ChangesIn{TableIn: TableIn{k.id, "", "customers"}, Changes: []dialect.Change{{Kind: "update", Key: map[string]db.Cell{"id": db.String("1")}, Old: map[string]db.Cell{"name": db.String("Name 1")}, New: map[string]db.Cell{"name": db.String("New")}}}}
	k.dev.Refused("databases.changes.write", change, "", "DBS-READ-ONLY")
	k.own.Refused("databases.rows", RowsIn{TableIn: TableIn{k.id, "", "customers"}, Rows: 50}, "", "NOT-FOUND") // only its own person
	if again := k.open(path, true); again.Connection.ID != out.Connection.ID || again.Connection.Level != LevelFree {
		t.Errorf("%+v", again.Connection)
	}
	k.dev.Do("databases.changes.write", change, "", nil)
	if k.one(`SELECT name FROM customers WHERE id=1`) != "New" {
		t.Error("nothing was written")
	}
	k.As("Operator").Refused("databases.file.open", FileOpenIn{Path: path}, "", "NO-PERMISSION")
}

func TestDBS21_T11_WhatCannotBeOpened(t *testing.T) {
	k, path := filesKit(t)
	k.fill(2000)
	dir := t.TempDir()
	b, err := os.ReadFile(string(path))
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, b []byte) safefs.Name {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return safefs.Name(p)
	}
	k.dev.Refused("databases.file.open", FileOpenIn{Path: put("cut", b[:len(b)/2])}, "", "DBS-21-E2")
	k.dev.Refused("databases.file.open", FileOpenIn{Path: put("text", []byte("hello"))}, "", "DBS-FILE-UNKNOWN")
	k.dev.Refused("databases.file.open", FileOpenIn{Path: safefs.Name(dir + "/none")}, "", "FIL-GONE")
	ro := put("ro", b)
	if err := os.Chmod(string(ro), 0o400); err != nil {
		t.Fatal(err)
	}
	k.dev.Refused("databases.file.open", FileOpenIn{ro, true}, "", "DBS-FILE-WRITE")
}

func TestDBS21_T02_AnApplicationWrites(t *testing.T) {
	k, path := filesKit(t)
	was := busyWait
	defer func() { busyWait = was }()
	app, err := sql.Open("sqlite", string(path))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.SetMaxOpenConns(1)
	hold := func(q string) {
		if _, err := app.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	hold("BEGIN EXCLUSIVE")
	busyWait = 0
	k.dev.Refused("databases.file.open", FileOpenIn{Path: path}, "", "DBS-21-E1")
	// It lets go after a moment, and the second attempt follows by itself.
	busyWait = was
	time.AfterFunc(3*time.Second, func() { _, _ = app.Exec("ROLLBACK") })
	k.open(path, false)
}

func TestDBS21_T12_CheckCopyRescue(t *testing.T) {
	k, path := filesKit(t)
	k.fill(2000)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	copied := safefs.Name(dir + "/copy.sqlite")
	var ok FileChecked
	if j := k.job("databases.file.check", FilePathIn{path}); j.Error != nil || json.Unmarshal(j.Result, &ok) != nil || !ok.OK || ok.Problems == nil {
		t.Errorf("%+v", j)
	}
	if j := k.job("databases.file.copy", FileToIn{path, copied}); j.Error != nil {
		t.Fatalf("%+v", j.Error)
	}
	if j := k.job("databases.file.copy", FileToIn{path, copied}); j.Error == nil || j.Error.Code != "FIL-NAME-TAKEN" {
		t.Errorf("%+v", j.Error)
	}
	// Damage in the middle: the rest is saved.
	b, _ := os.ReadFile(string(copied))
	for i := 4096 * 6; i < 4096*7; i++ {
		b[i] = 0xff
	}
	bad := safefs.Name(dir + "/bad.sqlite")
	if err := os.WriteFile(string(bad), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if j := k.job("databases.file.check", FilePathIn{bad}); j.Error != nil || json.Unmarshal(j.Result, &ok) != nil || ok.OK || len(ok.Problems) == 0 {
		t.Errorf("%+v", j)
	}
	j := k.job("databases.file.rescue", FileToIn{bad, safefs.Name(dir + "/saved.sqlite")})
	var r workerdbs.FileRescued
	if j.Error != nil || json.Unmarshal(j.Result, &r) != nil || len(r.Tables) != 1 || r.Tables[0].Rows < 1000 || r.Tables[0].Rows >= 2000 || r.Left == nil {
		t.Errorf("%s %+v", j.Result, j.Error)
	}
	k.dev.Refused("databases.file.copy", FileToIn{path, path}, "", "INVALID")
}

func TestDBS21_T13_DataInAndOut(t *testing.T) {
	k, path := filesKit(t)
	k.fill(3)
	k.open(path, true)
	file := k.send(k.dev, "people.csv", "id,name,email,city\n3,Clash,,\n4,=1,,\n")
	in := ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{File: file}, Map: customers, Exists: "replace"}
	out, f := k.bring(in)
	if f != nil || out.Rows != 2 || out.Copy == "" || k.one(`SELECT name FROM customers WHERE id=3`) != "Clash" {
		t.Fatalf("%+v %v", out, f)
	}
	k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", nil)
	if k.one(`SELECT name FROM customers WHERE id=3`) != "Name 3" || k.one(`SELECT count(*) FROM customers`) != "3" {
		t.Error("the old rows are not back")
	}
	in.TableIn.Name, in.Exists = "people", "stop"
	in.Make = []dialect.Column{{Name: "id", Type: "INTEGER", Class: db.Number, Nullable: true}, {Name: "name", Type: "TEXT", Class: db.Text, Nullable: true}}
	in.Map = map[string]string{"id": "id", "name": "name"}
	if out, f = k.bring(in); f != nil || out.Rows != 2 || out.Copy == "" {
		t.Fatalf("%+v %v", out, f)
	}
	k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", nil)
	if k.one(`SELECT count(*) FROM sqlite_schema WHERE name='people'`) != "0" {
		t.Error("the new table is still there")
	}
	// The file belongs to the developer, who may not export.
	k.dev.Refused("databases.export.look", OutIn{Connection: k.id, Name: "customers"}, "", "NO-PERMISSION")
	k.dev = k.own
	k.open(path, false)
	if _, body, err := k.down(k.own, ExportIn{OutIn: OutIn{Name: "customers", Columns: []string{"id", "name"}}, Format: tables.Format{Kind: tables.CSV}}); err != nil || body != "id,name\r\n1,Name 1\r\n2,Name 2\r\n3,Name 3\r\n" {
		t.Errorf("%v\n%s", err, body)
	}
}
