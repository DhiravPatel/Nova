package prj_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

func (b *bed) env(id, env string) (map[string]prj.Row, prj.EnvironmentOut) {
	b.t.Helper()
	var o prj.EnvironmentOut
	b.Dev.Do("projects.environment", M{"project": id, "env": env}, "", &o)
	rows := map[string]prj.Row{}
	for _, r := range o.Rows {
		rows[r.Name] = r
	}
	return rows, o
}

func TestPRJ06_Variables(t *testing.T) {
	b := start(t, Options{})
	b.Put("shop/run.sh", "env > got.new; mv got.new got; exec sleep 100\n")
	id := b.bring(M{"source": "folder", "dir": b.Home + "/shop"})
	b.Dev.Do("projects.trust", M{"project": id, "trusted": true}, "", nil)
	b.Dev.Do("projects.edit", M{"project": id, "parts": []M{{"id": "web", "name": "web", "command": "sh run.sh", "port": false}}}, "", nil)
	set := func(name, value string, envs ...string) (o prj.VariableOut) {
		t.Helper()
		b.Dev.Do("projects.variables.set", M{"project": id, "name": name, "value": value, "envs": envs}, "", &o)
		return o
	}
	set("HOST_NAME", "shop.example")
	set("PAGE_URL", "https://${HOST_NAME}/${UNKNOWN}")
	secret := b.Plant("password")
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "DB_PASSWORD", "value": secret, "secret": true}, "", nil)
	set("DB", "postgres://app:${DB_PASSWORD}@db/shop")
	// T02: a hint, and saved all the same.
	if o := set("API_URL", "api.example/v1", "test", "production"); o.Hint != "address" || o.Before["test"] != nil {
		t.Errorf("%+v", o)
	}
	// T04: circles are refused.
	b.Dev.Refused("projects.variables.set", M{"project": id, "name": "HOST_NAME", "value": "${PAGE_URL}"}, "", "PRJ-VARIABLE-LOOP")
	// T08: earlier values are kept, newest first, and not those of a secret.
	set("HOST_NAME", "new.example")
	var old prj.EarlierOut
	b.Dev.Do("projects.variables.earlier", M{"project": id, "name": "HOST_NAME"}, "", &old)
	if len(old.Values) != 2 || old.Values[1].Value != "shop.example" || old.Values[0].Value != "new.example" || old.Values[0].By == "" {
		t.Errorf("%+v", old)
	}
	set("HOST_NAME", "shop.example")
	set("SOON_SECRET", "left-open")
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "SOON_SECRET", "remove": true}, "", nil)
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "SOON_SECRET", "value": secret, "secret": true}, "", nil)
	old = prj.EarlierOut{}
	b.Dev.Do("projects.variables.earlier", M{"project": id, "name": "SOON_SECRET"}, "", &old)
	if len(old.Values) != 0 {
		t.Errorf("%+v", old)
	}
	var kept scr.ListOut
	b.Dev.Do("secrets.list", M{"project": id}, "", &kept)
	for _, x := range kept.Secrets {
		if x.Name == "SOON_SECRET" {
			b.Dev.Confirmed().Do("secrets.delete", M{"secret": x.ID, "name": x.Name}, x.Name, nil)
		}
	}
	b.As("Operator").Refused("projects.variables.earlier", M{"project": id, "name": "HOST_NAME"}, "", "NO-PERMISSION")
	// T05
	for _, in := range []M{{"name": "A B", "value": "1"}, {"name": "", "value": "1"}, {"name": "A", "value": "1", "envs": []string{"moon"}}, {"name": "A", "value": strings.Repeat("x", 64<<10+1)}} {
		in["project"] = id
		b.Dev.Refused("projects.variables.set", in, "", "INVALID")
	}
	b.As("Operator").Refused("projects.variables.set", M{"project": id, "name": "A", "value": "1"}, "", "NO-PERMISSION") // T06
	b.Dev.Refused("projects.variables.set", M{"project": id, "name": "DB_PASSWORD", "value": "x"}, "", "PRJ-VARIABLE-SECRET")

	rows, o := b.env(id, "")
	if rows["HOST_NAME"].Value != "shop.example" || rows["DB_PASSWORD"].From != "secret" || rows["DB_PASSWORD"].Value != "" || !rows["DB_PASSWORD"].Private || o.Counts["test"] != 1 || len(o.Stale) != 0 {
		t.Errorf("%+v", o)
	}
	if rows, _ = b.env(id, "test"); rows["API_URL"].Hint != "address" || rows["HOST_NAME"].Name != "" {
		t.Errorf("%+v", rows)
	}

	// T01: the program receives the values, resolved.
	if j := b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	var got string
	b.until("the program started", func() bool { x, err := os.ReadFile(b.Home + "/shop/got"); got = string(x); return err == nil })
	for _, l := range []string{"PAGE_URL=https://shop.example/${UNKNOWN}", "DB=postgres://app:" + secret + "@db/shop", "DB_PASSWORD=" + secret} {
		if !strings.Contains(got, l+"\n") {
			t.Errorf("a line is missing (%d bytes long)", len(l))
		}
	}
	// A change counts after the next start, and the page says so.
	time.Sleep(5 * time.Millisecond)
	before := set("HOST_NAME", "other.example").Before["development"]
	if _, o = b.env(id, ""); before == nil || *before != "shop.example" || len(o.Stale) != 1 || o.Stale[0] != "web" {
		t.Errorf("%v %+v", before, o.Stale)
	}
	// T08: the way back.
	set("HOST_NAME", *before)
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "PAGE_URL", "remove": true}, "", nil)
	if rows, _ = b.env(id, ""); rows["HOST_NAME"].Value != "shop.example" || rows["PAGE_URL"].Name != "" {
		t.Errorf("%+v", rows)
	}

	// T03: a file for programs that read one, without secrets.
	odd := "it's \"$HOME\" # \\n\nsecond"
	set("ODD", odd)
	var f prj.VariablesFileOut
	b.Dev.Do("projects.variables.file", M{"project": id, "file": ".env.local"}, "", &f)
	x, err := os.ReadFile(b.Home + "/shop/.env.local")
	if err != nil || f.Count != 2 || strings.Join(f.Absent, " ") != "DB DB_PASSWORD" || strings.Contains(string(x), secret) {
		t.Fatalf("%v %+v", err, f)
	}
	_, values := unit.ParseEnv(strings.NewReader(string(x)))
	if values["HOST_NAME"] != "shop.example" || values["ODD"] != odd || len(values) != 2 {
		t.Errorf("%q", values)
	}
	b.Dev.Refused("projects.variables.file", M{"project": id, "file": ".env.local"}, "", "SCR-FILE-THERE")
	b.Dev.Refused("projects.variables.file", M{"project": id, "file": "run.sh"}, "", "INVALID")
	if err := os.Remove(b.Home + "/shop/got"); err != nil {
		t.Error(err)
	}
	b.NoLeaks()
	// T09: names, never values.
	if a := b.audit(); !strings.Contains(a, `"HOST_NAME"`) || strings.Contains(a, "other.example") {
		t.Error("the record is wrong")
	}
}

// T07: 500 variables, no more, and the table stays quick.
func TestPRJ06_T07_Limit(t *testing.T) {
	b := start(t, Options{})
	id := b.static("many")
	for i := range 500 {
		b.Dev.Do("projects.variables.set", M{"project": id, "name": "V" + strings.Repeat("A", i%90) + "_" + string(rune('A'+i/90)), "value": "x"}, "", nil)
	}
	b.Dev.Refused("projects.variables.set", M{"project": id, "name": "MORE", "value": "x"}, "", "PRJ-VARIABLES")
	began := time.Now()
	if _, o := b.env(id, ""); len(o.Rows) != 500 {
		t.Errorf("%d rows", len(o.Rows))
	}
	if d := time.Since(began); d > time.Second {
		t.Errorf("took %v", d)
	}
}
