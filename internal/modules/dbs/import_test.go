package dbs

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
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
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// send brings a file to Core as a browser does.
func (k *kit) send(c coretest.Caller, name, body string) string {
	k.T.Helper()
	s := c.Stream("databases.import.upload", UploadIn{k.id, name, int64(len(body))})
	defer s.Close()
	_, _ = io.Copy(s, strings.NewReader(body))
	_ = s.CloseSend()
	f, err := s.Recv()
	if err != nil {
		k.T.Fatal(err)
	}
	var out UploadOut
	if err := json.Unmarshal(f.Message, &out); err != nil || out.File == "" {
		k.T.Fatal(err, string(f.Message))
	}
	if _, err := s.Result(); err != nil {
		k.T.Fatal(err)
	}
	return out.File
}

func (k *kit) seen(file string, f tables.Format) (out ImportLook) {
	k.T.Helper()
	k.dev.Do("databases.import.look", ImportLookIn{Connection: k.id, ImportFrom: ImportFrom{File: file}, Format: f}, "", &out)
	return out
}

// bring runs an import and returns what became of it.
func (k *kit) bring(in ImportIn) (ImportDone, *fault.Fault) {
	k.T.Helper()
	in.Connection = k.id
	if in.Schema == "" && in.Format.Kind != tables.SQL {
		in.Schema = k.schema()
	}
	var j core.JobInfo
	k.dev.Confirmed().Do("databases.import", in, in.Name, &j)
	j = k.WaitJob(j.ID)
	var out ImportDone
	if j.Error == nil {
		if err := json.Unmarshal(j.Result, &out); err != nil {
			k.T.Fatal(err)
		}
		if bytes.Contains(j.Result, []byte("null")) {
			k.T.Errorf("null in %s", j.Result)
		}
	}
	return out, j.Error
}

func (k *kit) rejected(c coretest.Caller, file string) (string, error) {
	s := c.Stream("databases.import.rejected", FileIn{file})
	defer s.Close()
	var b []byte
	for {
		f, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return string(b), nil
		}
		if err != nil {
			return "", err
		}
		b = append(b, f.Data...)
	}
}

var customers = map[string]string{"id": "id", "name": "name", "email": "email", "city": "city"}

func TestDBS13_T11_IntoATable(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(3)
		file := k.send(k.dev, "people.csv", "id;name;email;city\r\n10;Zoë;z@x.org;\"Os;lo\"\r\n11;=1+1;;\"\"\r\n12;\"a\nb\";x;y\r\n")
		l := k.seen(file, tables.Format{})
		if len(l.Columns) != 4 || *l.Lines != 3 || !l.Exact || l.Format.Separator != ";" || l.Columns[0].Type != "bigint" || l.Rows[2][1].Text != "a\nb" {
			t.Fatalf("%+v", l)
		}
		in := ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{File: file}, Format: l.Format, Map: customers}
		out, f := k.bring(in)
		if f != nil || out.Rows != 3 || out.Rejected != 0 || out.Copy == "" {
			t.Fatalf("%+v %v", out, f)
		}
		if got := k.run(`SELECT name, email, city FROM customers WHERE id IN (10, 11) ORDER BY id`).Rows; got[0][2].Text != "Os;lo" || got[1][0].Text != "=1+1" || !got[1][1].Null || got[1][2].Null || got[1][2].Text != "" {
			t.Errorf("%+v", got)
		}
		// Again: the rows exist, so nothing happens, and the reasons are there.
		_, f = k.bring(in)
		if f == nil || f.Code != "DBS-13-E1" || fmt.Sprint(f.Data["exist"]) != "3" || f.Message != "3 of 3 lines were rejected." {
			t.Fatalf("%+v %+v", f, f.Data)
		}
		// The way back takes exactly the new rows.
		var back ChangedOut
		k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", &back)
		if back.Changed != 3 || k.one(`SELECT count(*) FROM customers`) != "3" {
			t.Errorf("back: %+v", back)
		}
	})
}

func TestDBS13_T12_BadLines(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		var b strings.Builder
		b.WriteString("id,name,email,city\n")
		for i := 1; i <= 3000; i++ {
			switch {
			case i == 7:
				b.WriteString("seven,Name,,\n") // no number
			case i == 1500:
				b.WriteString("3,Twice,,\n") // the database finds this one
			case i == 2000:
				b.WriteString("2000,Too,many,values,here\n")
			case i == 2999:
				fmt.Fprintf(&b, "%d,%s,,\n", i, strings.Repeat("x", 41))
			default:
				fmt.Fprintf(&b, "%d,Name,,\n", i)
			}
		}
		file := k.send(k.dev, "people.csv", b.String())
		in := ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{File: file}, Map: customers}
		_, f := k.bring(in)
		if f == nil || f.Code != "DBS-13-E1" || f.Message != "4 of 3,000 lines were rejected." || k.one(`SELECT count(*) FROM customers`) != "0" {
			t.Fatalf("%+v", f)
		}
		in.BadLines = Leave
		// The key in line 1501 exists only since line 4 of the same file.
		in.Exists = "skip"
		out, f := k.bring(in)
		if f != nil || out.Rows != 2996 || out.Rejected != 3 || out.Skipped != 1 || out.File == "" {
			t.Fatalf("%+v %v", out, f)
		}
		list, err := k.rejected(k.dev, out.File)
		if err != nil || strings.Count(list, "\r\n") != 4 || !strings.Contains(list, "seven,Name,,,8,") || !strings.Contains(list, ",3000,") || !strings.Contains(list, ",2001,This line has 5 values instead of 4.") {
			t.Errorf("%v\n%.900s", err, list)
		}
		if _, err := k.rejected(k.own, out.File); fault.From(err).Code != "DBS-FILE-GONE" {
			t.Errorf("another person: %v", err)
		}
	})
}

func TestDBS13_T13_SkipAndReplace(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.fill(5)
		file := k.send(k.dev, "people.csv", "id,name\n4,New 4\n5,New 5\n6,New 6\n")
		in := ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{File: file}, Map: map[string]string{"id": "id", "name": "name"}, Exists: "skip"}
		out, f := k.bring(in)
		if f != nil || out.Rows != 1 || out.Skipped != 2 || k.one(`SELECT name FROM customers WHERE id=4`) != "Name 4" {
			t.Fatalf("%+v %v", out, f)
		}
		k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", nil)
		in.Exists = "replace"
		out, f = k.bring(in)
		if f != nil || out.Rows != 3 || k.one(`SELECT name FROM customers WHERE id=4`) != "New 4" || k.one(`SELECT email FROM customers WHERE id=4`) != "a4@example.com" {
			t.Fatalf("%+v %v", out, f)
		}
		k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", nil)
		if k.one(`SELECT name FROM customers WHERE id=4`) != "Name 4" || k.one(`SELECT count(*) FROM customers`) != "5" {
			t.Error("the old rows are not back")
		}
	})
}

func TestDBS13_T14_NewTable(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		body := "[{\"id\":1,\"price\":1234567.125,\"day\":\"2026-04-03\",\"doc\":{\"a\":[1]},\"ok\":true},{\"id\":2,\"late\":\"x\"}]"
		file := k.send(k.dev, "things.json", body)
		l := k.seen(file, tables.Format{})
		in := ImportIn{TableIn: TableIn{Name: "things"}, ImportFrom: ImportFrom{File: file}, Format: l.Format, Map: map[string]string{}}
		for _, c := range l.Columns {
			if c.Name != "late" {
				in.Map[c.Name] = c.Name + "_x"
				in.Make = append(in.Make, dialect.Column{Name: c.Name + "_x", Type: c.Type, Class: c.Class, Nullable: true})
			}
		}
		out, f := k.bring(in)
		if f != nil || out.Rows != 2 || out.Copy == "" || len(out.Unread) != 1 || out.Unread[0] != "late" {
			t.Fatalf("%+v %v", out, f)
		}
		if r := k.run(`SELECT price_x, day_x, ok_x FROM things WHERE id_x=1`).Rows[0]; !strings.HasPrefix(r[0].Text, "1234567.125") || r[1].Text != "2026-04-03" {
			t.Errorf("%+v", r)
		}
		k.dev.Confirmed().Refused("databases.import", func() ImportIn { x := in; x.Connection, x.Schema = k.id, k.schema(); return x }(), "things", "DBS-TABLE-EXISTS")
		k.run(`UPDATE things SET id_x=3 WHERE id_x=2`)
		k.dev.Refused("databases.import.back", CopyIn{k.id, out.Copy}, "", "DBS-CHANGED-SINCE")
		k.run(`UPDATE things SET id_x=2 WHERE id_x=3`)
		k.dev.Do("databases.import.back", CopyIn{k.id, out.Copy}, "", nil)
		var none dialect.Table
		if _, err := k.dev.Try("databases.table", TableIn{k.id, k.schema(), "things"}, ""); err == nil {
			t.Errorf("the table is still there: %+v", none)
		}
		// A failed import leaves no table behind.
		in.ImportFrom.File = k.send(k.dev, "bad.json", "[{\"id\":\"x\"}]")
		if _, f := k.bring(in); f == nil || f.Code != "DBS-13-E1" || f.Message != "1 of 1 line was rejected." {
			t.Errorf("%+v", f)
		}
		k.dev.Refused("databases.table", TableIn{k.id, k.schema(), "things"}, "", "DBS-NO-TABLE")
		if n := 0; k.DB().QueryRow(`SELECT count(*) FROM dbs_imports`).Scan(&n) != nil || n != 0 {
			t.Errorf("%d notes are left", n)
		}
	})
}

func TestDBS13_T15_NothingIsGuessed(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.run(`CREATE TABLE days (id INT PRIMARY KEY, d DATE)`)
		file := k.send(k.dev, "days.csv", "id,d\n1,03/04/2026\n")
		l := k.seen(file, tables.Format{})
		if u := l.Columns[1].Ambiguous; u == nil || u.Example != "03/04/2026" || len(u.Readings) != 2 {
			t.Fatalf("%+v", l.Columns)
		}
		in := ImportIn{TableIn: TableIn{Name: "days"}, ImportFrom: ImportFrom{File: file}, Format: l.Format, Map: map[string]string{"id": "id", "d": "d"}}
		if _, f := k.bring(in); f == nil || f.Code != "DBS-UNSURE" || k.one(`SELECT count(*) FROM days`) != "0" {
			t.Fatalf("%+v", f)
		}
		in.Format.Dates = "dmy"
		if _, f := k.bring(in); f != nil || k.one(`SELECT d FROM days`) != "2026-04-03" {
			t.Fatalf("%+v", f)
		}
	})
}

func TestDBS13_T16_Statements(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		k.setLevel(LevelFree)
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		fmt.Fprint(z, "-- people\nBEGIN;\nSELECT 1;\n")
		for i := 1; i <= 2500; i++ {
			fmt.Fprintf(z, "INSERT INTO customers (id, name) VALUES (%d, 'semi; colon -- %s');\n", i, strings.Repeat("é", 20))
		}
		fmt.Fprint(z, "COMMIT;\n")
		_ = z.Close()
		file := k.send(k.dev, "people.sql.gz", b.String())
		l := k.seen(file, tables.Format{})
		if l.Statements == nil || l.Statements.Count != 2503 || l.Statements.Verbs["insert"] != 2500 || l.Statements.Final || len(l.Statements.Refused) != 0 {
			t.Fatalf("%+v", l.Statements)
		}
		in := ImportIn{ImportFrom: ImportFrom{File: file}, Format: l.Format}
		in.Connection, in.Name = k.id, "customers"
		k.dev.Confirmed().Refused("databases.import", in, "customers", "DBS-RENAMED")
		in.Name = "Shop " + Test
		out, f := k.bring(in)
		if f != nil || out.Rows != 2500 || out.Statements != 2500 {
			t.Fatalf("%+v %v", out, f)
		}
		in.File = k.send(k.dev, "more.sql", "INSERT INTO customers (id, name) VALUES (9001, 'x');\nINSERT INTO customers (id, name) VALUES (1, 'x');\nINSERT INTO customers (id, name) VALUES (9002, 'x')")
		in.Format = tables.Format{}
		if _, f = k.bring(in); f == nil || f.Message != "1 of 3 statements was rejected." || k.one(`SELECT count(*) FROM customers`) != "2500" {
			t.Fatalf("%+v", f)
		}
		in.BadLines = Leave
		if out, f = k.bring(in); f != nil || out.Rejected != 1 || k.one(`SELECT count(*) FROM customers`) != "2502" {
			t.Fatalf("%+v %v", out, f)
		}
		if list, _ := k.rejected(k.dev, out.File); !strings.HasPrefix(list, "-- Line 2: ") || !strings.Contains(list, "\nINSERT INTO customers (id, name) VALUES (1, 'x');") {
			t.Error(list)
		}
		for text, code := range map[string]string{
			"DELETE FROM customers":                                      "DBS-08-E1",
			"INSERT INTO customers (id,name) VALUES (1,'open":            "DBS-TEXT",
			"INSERT INTO customers (id,name) VALUES (1,'a');\nROLLBACK;": "DBS-STEPS",
		} {
			in.File = k.send(k.dev, "bad.sql", text)
			if _, f := k.bring(in); f == nil || f.Code != code {
				t.Errorf("%s: %+v", text, f)
			}
		}
	})
}

// setLevel changes the safety of the connection as an administrator would.
func (k *kit) setLevel(level string) {
	k.T.Helper()
	name := "Shop " + Test
	k.own.Do("databases.safety", SafetyIn{Connection: k.id, Name: name, Label: Test, Level: level, Ask: 100, RefuseDrop: true, RefuseAll: true}, name, nil)
}

func TestDBS13_T17_Refusals(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		file := k.send(k.dev, "people.csv", "id,name\n1,x\n")
		from := ImportFrom{File: file}
		in := ImportIn{TableIn: TableIn{k.id, k.schema(), "customers"}, ImportFrom: from, Map: map[string]string{"id": "id"}}
		if f := k.dev.Confirmed().Refused("databases.import", in, "customers", "INVALID"); f.Data["column"] != "name" {
			t.Errorf("%+v", f)
		}
		in.Map = map[string]string{"id": "id", "name": "name", "other": "city"}
		k.dev.Confirmed().Refused("databases.import", in, "customers", "INVALID")
		in.Map = map[string]string{"id": "id", "name": "id"}
		k.dev.Confirmed().Refused("databases.import", in, "customers", "INVALID")
		k.own.Refused("databases.import.look", ImportLookIn{Connection: k.id, ImportFrom: from}, "", "DBS-FILE-GONE")
		op := k.As("Operator")
		op.Refused("databases.import.look", ImportLookIn{Connection: k.id, ImportFrom: from}, "", "NO-PERMISSION")
		dump := map[string]string{
			db.Postgres: "--\n-- PostgreSQL database dump\n--\n\n-- Dumped from database version %s\n",
			db.MySQL:    "-- MySQL dump 10.13  Distrib 8\n-- ----\n-- Server version\t%s\n",
		}
		for version, code := range map[string]string{"99.1": "DBS-13-E2", "8.0": "DBS-COPY-WHOLE"} {
			f := k.dev.Refused("databases.import.look", ImportLookIn{Connection: k.id, ImportFrom: ImportFrom{File: k.send(k.dev, "x.sql", fmt.Sprintf(dump[a.Kind], version))}}, "", code)
			if !strings.Contains(f.Message+f.Next, version) {
				t.Errorf("%+v", f)
			}
		}
		k.setLevel(LevelRead)
		k.dev.Refused("databases.import.look", ImportLookIn{Connection: k.id, ImportFrom: from}, "", "DBS-READ-ONLY")
	})
}

func TestDBS13_T18_FilesAreGoneAfterADay(t *testing.T) {
	k := start(t, dbtest.Postgres(t), Test)
	file := k.send(k.dev, "people.csv", "id,name\n1,x\n")
	i, err := os.Stat(k.m.filePath(file))
	if err != nil || i.Mode().Perm() != 0o600 {
		t.Fatal(i, err)
	}
	day := time.Now().Add(-25 * time.Hour)
	if r, err := k.Records.Exec(context.Background(), `UPDATE dbs_files SET at=?, until=?`, core.FormatTime(day), core.FormatTime(day.Add(fileLife))); err != nil {
		t.Fatal(err)
	} else if n, _ := r.RowsAffected(); n != 1 {
		t.Fatalf("%d files are noted", n)
	}
	if err := k.m.sweepFiles(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(k.m.filePath(file)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file is still there: %v", err)
	}
	// An upload that breaks off leaves nothing.
	s := k.dev.Stream("databases.import.upload", UploadIn{k.id, "x.csv", 1000})
	_, _ = s.Write([]byte("id,name\n"))
	_ = s.CloseSend()
	if _, err := s.Result(); fault.From(err).Code != "INCOMPLETE" {
		t.Error(err)
	}
	if l, _ := os.ReadDir(k.m.filesDir()); len(l) != 0 {
		t.Errorf("%d files are left", len(l))
	}
}

// A file of the person is read by its worker.
func TestDBS13_T19_FromAFolder(t *testing.T) {
	k := start(t, dbtest.Postgres(t), Test)
	fil.Register(k.Worker)
	path := t.TempDir() + "/people.csv"
	if err := os.WriteFile(path, []byte("id,name\n1,x\n2,y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, f := k.bring(ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{Path: filapi.Name(path)}, Map: map[string]string{"id": "id", "name": "name"}})
	if f != nil || out.Rows != 2 {
		t.Fatalf("%+v %v", out, f)
	}
}

func TestDBS13_T21_Stopped(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		var b strings.Builder
		b.WriteString("id,name\n")
		for i := range 100_000 {
			fmt.Fprintf(&b, "%d,Name %d\n", i, i)
		}
		in := ImportIn{TableIn: TableIn{k.id, k.schema(), "people"}, ImportFrom: ImportFrom{File: k.send(k.dev, "people.csv", b.String())}, Map: map[string]string{"id": "id", "name": "name"},
			Make: []dialect.Column{{Name: "id", Type: "bigint", Class: db.Number}, {Name: "name", Type: "varchar(40)", Class: db.Text}}}
		var j core.JobInfo
		k.dev.Confirmed().Do("databases.import", in, in.Name, &j)
		for until := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			i, err := k.Jobs.Get(context.Background(), j.ID)
			if err != nil || i.State != "waiting" && i.State != "running" || time.Now().After(until) {
				t.Fatalf("%+v %v", i, err)
			}
			if i.Done > 0 {
				break
			}
		}
		k.dev.Do("jobs.stop", map[string]string{"id": j.ID}, "", nil)
		if j = k.WaitJob(j.ID); j.State != "stopped" {
			t.Errorf("%+v", j)
		}
		k.dev.Refused("databases.table", TableIn{k.id, k.schema(), "people"}, "", "DBS-NO-TABLE")
		if n := 0; k.DB().QueryRow(`SELECT count(*) FROM dbs_imports`).Scan(&n) != nil || n != 0 {
			t.Errorf("%d notes are left", n)
		}
	})
}

// What an interrupted NOVA has left in a database is removed, but nothing that
// somebody uses by now.
func TestDBS13_T22_Interrupted(t *testing.T) {
	k := start(t, dbtest.MySQL(t), Test)
	x, err := k.m.query(context.Background(), `WHERE id=?`, k.id)
	if err != nil || len(x) != 1 {
		t.Fatal(x, err)
	}
	k.run(`CREATE TABLE unused (id INT)`)
	k.run(`CREATE TABLE used (id INT)`)
	k.run(`INSERT INTO used VALUES (1)`)
	for _, n := range []string{"unused", "used", "gone"} {
		if err := k.m.noteImport(context.Background(), k.ctx(t), n, x[0], dialect.Name{Schema: k.schema(), Name: n}, "left", "", 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.m.cleanImports(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := k.one(`SELECT group_concat(table_name) FROM information_schema.tables WHERE table_schema=database() AND table_name IN ('used','unused')`); n != "used" {
		t.Errorf("%s", n)
	}
	if n := 0; k.DB().QueryRow(`SELECT count(*) FROM dbs_imports`).Scan(&n) != nil || n != 0 {
		t.Errorf("%d notes are left", n)
	}
}

func TestDBS13_T23_NumbersGoOn(t *testing.T) {
	k := start(t, dbtest.Postgres(t), Test)
	k.run(`CREATE TABLE "Odd ""Name" ("Nr" serial PRIMARY KEY, name text)`)
	bring := func(body string) {
		if _, f := k.bring(ImportIn{TableIn: TableIn{Name: `Odd "Name`}, ImportFrom: ImportFrom{File: k.send(k.dev, "a.csv", body)}, Map: map[string]string{"nr": "Nr", "name": "name"}}); f != nil {
			t.Fatal(f)
		}
	}
	bring("nr,name\n7,a\n")
	if n := k.one(`INSERT INTO "Odd ""Name" (name) VALUES ('b') RETURNING "Nr"`); n != "8" {
		t.Error(n)
	}
	bring("nr,name\n2,c\n") // never backwards
	if n := k.one(`INSERT INTO "Odd ""Name" (name) VALUES ('d') RETURNING "Nr"`); n != "9" {
		t.Error(n)
	}
}
