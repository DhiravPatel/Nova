package scr_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

type M = prjtest.M

func TestMain(m *testing.M) { prjtest.Main(m) }

type bed struct {
	*prjtest.Bed
	project string
}

// start makes a project whose program writes a file with what it received.
func start(t *testing.T, script string) *bed {
	t.Setenv("NOVA_DEV_ROOT", t.TempDir())
	b := &bed{Bed: prjtest.Start(t, prjtest.Options{Also: []func(*core.Kernel) error{dsk.Register}})}
	t.Cleanup(b.StopAll)
	b.Put("shop/data.txt", "x")
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/shop", "trusted": true}, "", nil)
	var l prj.ListOut
	b.Dev.Do("projects.list", M{}, "", &l)
	if len(l.Projects) != 1 {
		t.Fatalf("%+v", l)
	}
	b.project = l.Projects[0].ID
	b.Dev.Do("projects.edit", M{"project": b.project, "parts": []M{{"id": "web", "name": "web", "command": script}}}, "", nil)
	return b
}

func (b *bed) store(in M) scr.StoreOut {
	b.T.Helper()
	x := M{"project": b.project, "envs": []string{"development"}}
	for k, v := range in {
		x[k] = v
	}
	var out scr.StoreOut
	b.Dev.Do("secrets.store", x, "", &out)
	return out
}

func (b *bed) get(id string) (d scr.Detail) {
	b.T.Helper()
	b.Dev.Do("secrets.get", M{"secret": id}, "", &d)
	return d
}

func (b *bed) file(name string) string {
	x, _ := os.ReadFile(b.Home + "/shop/" + name)
	return string(x)
}

func TestSCR01_Store(t *testing.T) {
	b := start(t, "exec sleep 100")
	v := b.Plant("password")
	out := b.store(M{"name": "PAY_KEY", "value": v})
	id := out.Secrets[0].ID
	if d := b.get(id); d.Kind != "key" || d.Version != 1 || d.OwnerName != "Developer" || len(d.Versions) != 1 {
		t.Errorf("%+v", d)
	}
	f := b.Dev.Refused("secrets.store", M{"project": b.project, "envs": []string{"development"}, "name": "PAY_KEY", "value": "x1"}, "", "SCR-01-E2")
	if f.Message != "“PAY_KEY” already exists in development." {
		t.Error(f.Message)
	}
	b.Dev.Refused("secrets.store", M{"project": b.project, "envs": []string{"test"}, "name": "A", "value": "changeme"}, "", "SCR-01-E1")
	b.Dev.Refused("secrets.store", M{"project": b.project, "envs": []string{"test"}, "name": "A", "value": "abc "}, "", "SCR-SPACES")
	for _, in := range []M{{"name": "a-b", "value": "x"}, {"name": "A"}, {"name": "A", "value": "x", "kind": "poem"}, {"name": "A", "value": "x", "ends": "soon"}, {"name": "A", "value": "x", "envs": []string{"moon"}}, {"name": "A", "value": "x", "use": []string{"nobody"}}, {"name": "A", "value": strings.Repeat("x", 65<<10)}, {"name": "A", "value": "a\x00b"}} {
		x := M{"project": b.project, "envs": []string{"test"}}
		for k, v := range in {
			x[k] = v
		}
		b.Dev.Refused("secrets.store", x, "", "INVALID")
	}
	// Several lines, and the same value in production.
	key := "-----BEGIN PRIVATE KEY-----\n" + b.Plant("key") + "\n-----END PRIVATE KEY-----\n"
	if out = b.store(M{"name": "TLS", "value": key}); b.get(out.Secrets[0].ID).Kind != "key" {
		t.Error("not recognised")
	}
	if out = b.store(M{"name": "PAY_KEY", "value": v, "envs": []string{"production"}}); len(out.Hints) != 1 || out.Hints[0] != "shared" {
		t.Errorf("%+v", out)
	}
	if out = b.store(M{"name": "ADMIN_PASSWORD", "value": "password1234", "anyway": true}); !strings.Contains(strings.Join(out.Hints, " "), "leaked") {
		t.Errorf("%+v", out)
	}
	// A new version, and the undo.
	out = b.store(M{"name": "PAY_KEY", "generate": true, "replace": true})
	if out.Secrets[0].Version != 2 {
		t.Fatalf("%+v", out)
	}
	b.Dev.Do("secrets.withdraw", M{"secrets": out.Secrets}, "", nil)
	if d := b.get(id); d.Version != 1 || len(d.Versions) != 1 {
		t.Errorf("%+v", d)
	}
	b.Dev.Refused("secrets.withdraw", M{"secrets": out.Secrets}, "", "UNDO-LATE")
	b.As("Operator").Refused("secrets.store", M{"project": b.project, "envs": []string{"test"}, "name": "A", "value": "x"}, "", "NO-PERMISSION")
	b.Dev.Refused("secrets.store", M{"name": "A", "value": "x"}, "", "NOT-FOUND") // the whole server
	b.NoLeaks()
}

func TestSCR01_VersionsAreLimited(t *testing.T) {
	b := start(t, "exec sleep 100")
	var id string
	for range 9 {
		id = b.store(M{"name": "K", "generate": true, "replace": true}).Secrets[0].ID
	}
	if d := b.get(id); d.Version != 9 || len(d.Versions) != 6 { // the present one and five earlier ones
		t.Errorf("%d %d", d.Version, len(d.Versions))
	}
}

func TestSCR02_OnlyTheAssigned(t *testing.T) {
	b := start(t, `printf "%s" "$PAY_KEY" | wc -c > got; env | grep -c "OTHER" > others; echo "log $PAY_KEY"; exec sleep 100`)
	v := b.Plant("password")
	b.store(M{"name": "PAY_KEY", "value": v, "use": []string{"*"}})
	b.store(M{"name": "OTHER", "value": b.Plant("password")})
	if j := b.Job(b.Dev, "projects.start", M{"project": b.project}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	for end := time.Now().Add(10 * time.Second); b.file("others") == "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if g := strings.TrimSpace(b.file("got")); g != itoa(len(v)) || strings.TrimSpace(b.file("others")) != "0" {
		t.Errorf("%q %q", g, b.file("others"))
	}
	b.NoLeaks() // also not in the log of the program
	// A missing value stops the start.
	b.Dev.Do("projects.stop", M{"project": b.project, "name": "shop"}, "shop", nil)
	var l scr.ListOut
	b.Dev.Do("secrets.list", M{"project": b.project}, "", &l)
	for _, s := range l.Secrets {
		if s.Name == "PAY_KEY" {
			if len(s.Uses) != 1 || s.UsedAt == "" {
				t.Errorf("%+v", s)
			}
			b.Dev.Do("secrets.edit", M{"secret": s.ID, "off": true}, "", nil)
		}
	}
	j := b.Job(b.Dev, "projects.start", M{"project": b.project}, "")
	if j.Error == nil || j.Error.Code != "SCR-02-E1" {
		t.Fatalf("%+v", j.Error)
	}
	b.Dev.Do("secrets.assign", M{"project": b.project, "env": "development", "name": "PAY_KEY", "target": "*", "remove": true}, "", nil)
	if j := b.Job(b.Dev, "projects.start", M{"project": b.project}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	b.Dev.Refused("secrets.assign", M{"project": b.project, "env": "test", "name": "PAY_KEY", "target": "*"}, "", "SCR-02-E1")
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestSCR03_Reveal(t *testing.T) {
	b := start(t, "exec sleep 100")
	v := b.Plant("password")
	id := b.store(M{"name": "PAY_KEY", "value": v, "envs": []string{"production"}}).Secrets[0].ID
	in := M{"secret": id, "name": "PAY_KEY", "reason": "moving to another service"}
	b.Dev.Refused("secrets.reveal", in, "PAY_KEY", "NO-PERMISSION")
	o := b.As("Owner")
	o.Refused("secrets.reveal", in, "PAY_KEY", "IDENTITY")
	o.Refused("secrets.reveal", in, "", "CONFIRM")
	o.Confirmed().Refused("secrets.reveal", M{"secret": id, "name": "PAY_KEY"}, "PAY_KEY", "INVALID")
	var r scr.RevealOut
	o.Confirmed().Do("secrets.reveal", in, "PAY_KEY", &r)
	if r.Value != v || r.Hide != 30 {
		t.Error("another value")
	}
	d := b.get(id)
	if len(d.Seen) != 1 || d.Seen[0].Person != "Owner" || d.Seen[0].Reason == "" {
		t.Errorf("%+v", d.Seen)
	}
	b.NoLeaks()
	for range 9 {
		o.Confirmed().Do("secrets.reveal", in, "PAY_KEY", nil)
	}
	o.Confirmed().Refused("secrets.reveal", in, "PAY_KEY", "SCR-OFTEN")
	var n int
	if err := b.Volatile.Read().QueryRow(`SELECT count(*) FROM dsk_note WHERE person='Developer' AND module='SCR'`).Scan(&n); err != nil {
		t.Log(err)
	}
	hidden := b.store(M{"name": "NEVER", "generate": true, "hidden": true}).Secrets[0].ID
	o.Confirmed().Refused("secrets.reveal", M{"secret": hidden, "name": "NEVER"}, "NEVER", "SCR-HIDDEN")
	b.Dev.Refused("secrets.edit", M{"secret": hidden, "hidden": false}, "", "SCR-HIDDEN")
}

func TestSCR04_Change(t *testing.T) {
	// The program accepts every value that does not begin with "bad".
	b := start(t, `echo x >> starts; case "$PAY_KEY" in bad*) exit 3;; esac; exec sleep 100`)
	old := b.Plant("password")
	id := b.store(M{"name": "PAY_KEY", "value": old, "use": []string{"web"}}).Secrets[0].ID
	if j := b.Job(b.Dev, "projects.start", M{"project": b.project}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	in := M{"secret": id, "name": "PAY_KEY", "generate": true}
	b.Dev.Refused("secrets.rotate", in, "PAY_KEY", "IDENTITY")
	if j := b.Job(b.Dev.Confirmed(), "secrets.rotate", in, "PAY_KEY"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	d := b.get(id)
	if d.Version != 2 || d.Steps == nil || d.Steps.State != "done" || len(d.Steps.Steps) != 1 || d.Uses[0].Stale {
		t.Fatalf("%+v %+v", d.Secret, d.Steps)
	}
	if n := strings.Count(b.file("starts"), "x"); n != 2 {
		t.Errorf("%d starts", n)
	}
	// Back to the old one.
	if j := b.Job(b.Dev.Confirmed(), "secrets.rotate", M{"secret": id, "name": "PAY_KEY", "how": "back"}, "PAY_KEY"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if d = b.get(id); d.Version != 1 {
		t.Errorf("%+v", d.Secret)
	}
	// A value with which the program does not work.
	j := b.Job(b.Dev.Confirmed(), "secrets.rotate", M{"secret": id, "name": "PAY_KEY", "value": "bad" + b.Plant("password")}, "PAY_KEY")
	if j.Error == nil || j.Error.Code != "SCR-04-E1" {
		t.Fatalf("%+v", j)
	}
	if d = b.get(id); d.Version != 1 || d.Steps.State != "failed" || !d.Uses[0].Running {
		t.Errorf("%+v %+v", d.Secret, d.Steps)
	}
	b.NoLeaks()
	// What another service issues cannot be generated here.
	x := b.store(M{"name": "STRIPE", "value": "sk_live_" + strings.Repeat("a1B2", 8)})
	if x.Hints[0] != "origin" {
		t.Errorf("%+v", x)
	}
	b.Dev.Confirmed().Refused("secrets.rotate", M{"secret": x.Secrets[0].ID, "name": "STRIPE", "generate": true}, "STRIPE", "SCR-04-E2")
}

func TestSCR04_CutOff(t *testing.T) {
	b := start(t, "exec sleep 100")
	id := b.store(M{"name": "K", "generate": true}).Secrets[0].ID
	b.store(M{"name": "K", "generate": true, "replace": true})
	if _, err := b.Records.Exec(context.Background(), `INSERT INTO scr_changes VALUES (?,1,2,'stopped','[]',?,'Developer')`, id, core.Now()); err != nil {
		t.Fatal(err)
	}
	b.Dev.Refused("secrets.store", M{"project": b.project, "envs": []string{"development"}, "name": "K", "generate": true, "replace": true}, "", "SCR-CHANGING")
	if j := b.Job(b.Dev.Confirmed(), "secrets.rotate", M{"secret": id, "name": "K", "how": "continue"}, "K"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if d := b.get(id); d.Version != 2 || d.Steps.State != "done" {
		t.Errorf("%+v %+v", d.Secret, d.Steps)
	}
}

func TestSCR05_BringInAFile(t *testing.T) {
	b := start(t, `echo "$HOST_NAME $URL" > got; printf "%s" "$DB_PASSWORD" | wc -c > size; exec sleep 100`)
	v := b.Plant("password")
	b.Put("shop/.env", "HOST_NAME=localhost\nDB_PASSWORD="+v+"\nbroken line\nURL=http://${HOST_NAME}:3000\n")
	var f scr.FilesOut
	b.Dev.Do("secrets.files", M{"project": b.project}, "", &f)
	if len(f.Files) != 1 {
		t.Fatalf("%+v", f)
	}
	src := M{"project": b.project, "env": "development", "file": ".env"}
	var l scr.LookOut
	b.Dev.Do("secrets.look", src, "", &l)
	if len(l.Entries) != 3 || len(l.Wrong) != 1 || l.Wrong[0] != 3 || l.Entries[0].Secret || !l.Entries[1].Secret || l.Entries[1].Known != "new" {
		t.Fatalf("%+v", l)
	}
	in := M{"project": b.project, "env": "development", "file": ".env", "version": l.Version, "replace": true, "ignore": true, "pick": []M{{"name": "HOST_NAME"}, {"name": "DB_PASSWORD", "secret": true}}}
	b.Dev.Refused("secrets.import", in, "", "INVALID") // URL would be lost
	in["pick"] = []M{{"name": "HOST_NAME"}, {"name": "DB_PASSWORD", "secret": true}, {"name": "URL"}}
	in["version"] = "old"
	b.Dev.Refused("secrets.import", in, "", "SCR-FILE-CHANGED")
	in["version"] = l.Version
	var o scr.TakeOut
	b.Dev.Do("secrets.import", in, "", &o)
	if len(o.Secrets) != 1 || o.Plain != 2 || o.Kept == nil || b.file(".env") != "" || !strings.Contains(b.file(".gitignore"), ".env") {
		t.Fatalf("%+v", o)
	}
	if j := b.Job(b.Dev, "projects.start", M{"project": b.project}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	for end := time.Now().Add(10 * time.Second); b.file("size") == "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if g := b.file("got"); g != "localhost http://localhost:3000\n" || strings.TrimSpace(b.file("size")) != itoa(len(v)) {
		t.Errorf("%q %q", g, b.file("size"))
	}
	b.NoLeaks()
	b.Dev.Do("secrets.file-back", M{"project": b.project, "id": o.Kept.ID}, "", nil)
	if !strings.Contains(b.file(".env"), v) {
		t.Error("the file did not come back")
	}
	// The same again changes nothing.
	b.Dev.Do("secrets.look", src, "", &l)
	if l.Entries[1].Known != "same" {
		t.Errorf("%+v", l.Entries)
	}
	var long strings.Builder
	for range 1002 {
		long.WriteString("A=1\n")
	}
	b.Dev.Refused("secrets.look", M{"project": b.project, "env": "test", "text": long.String()}, "", "SCR-FILE-LONG")
}

func TestSCR07_WhereItIs(t *testing.T) {
	b := start(t, "exec sleep 100")
	v := b.Plant("password")
	id := b.store(M{"name": "PAY_KEY", "value": v}).Secrets[0].ID
	b.store(M{"name": "PAY_COPY", "value": v})
	b.Put("shop/backup.conf", "a\nkey="+v+"\n")
	var o scr.SearchOut
	b.Dev.Do("secrets.search", M{"project": b.project}, "", &o)
	d := b.get(id)
	if o.Found != 2 || len(d.Same) != 1 || d.Same[0].Name != "PAY_COPY" || d.Searched == "" || len(d.Files) != 1 || d.Files[0] != (scr.CopyAt{File: "backup.conf", Line: 2}) {
		t.Errorf("%+v %+v", o, d)
	}
	// Deleting needs the name.
	b.Dev.Refused("secrets.delete", M{"secret": id, "name": "PAY_KEY"}, "", "CONFIRM")
	b.Dev.Confirmed().Do("secrets.delete", M{"secret": id, "name": "PAY_KEY"}, "PAY_KEY", nil)
	b.Dev.Refused("secrets.get", M{"secret": id}, "", "NOT-FOUND")
}

func TestSCR08_Remind(t *testing.T) {
	b := start(t, "exec sleep 100")
	id := b.store(M{"name": "TOKEN", "value": b.Plant("password"), "ends": "2031-07-16"}).Secrets[0].ID // a Wednesday
	told := func() (n int) {
		_ = b.DB().QueryRow(`SELECT told FROM scr_secrets WHERE id=?`, id).Scan(&n)
		return n
	}
	at := func(s string) time.Time { x, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local); return x }
	for _, x := range []struct {
		at   string
		want int
	}{{"2031-06-01 10:00", 0}, {"2031-06-17 10:00", 1}, {"2031-06-18 10:00", 1}, {"2031-07-10 10:00", 2}, {"2031-07-15 09:00", 3}, {"2031-07-17 09:00", 4}} {
		scr.At(b.Kernel, at(x.at))
		if n := told(); n != x.want {
			t.Errorf("%s: %d, want %d", x.at, n, x.want)
		}
	}
	b.Dev.Do("secrets.edit", M{"secret": id, "ends": "2031-08-20"}, "", nil)
	if told() != 0 {
		t.Error("the new end was not taken")
	}
	// Owner and person of the project have left: who may see the secrets is asked.
	for _, x := range []string{"Viewer", "Owner"} {
		b.As(x).Do("notifications.list", M{}, "", nil) // from now on the desk knows them
	}
	b.Person(core.Person{ID: "Developer", Name: "Developer", Account: coretest.Account, State: "former", Roles: []string{"Developer"}})
	scr.At(b.Kernel, at("2031-07-22 10:00"))
	var asked int
	if err := b.Volatile.Read().QueryRow(`SELECT count(*) FROM dsk_note WHERE cause=? AND person<>'Developer' AND settled_at=''`, "scr.ends:"+id).Scan(&asked); err != nil || asked == 0 {
		t.Error("nobody was asked", err)
	}
	if err := b.Volatile.Read().QueryRow(`SELECT count(*) FROM dsk_note WHERE cause=? AND person='Viewer'`, "scr.ends:"+id).Scan(&asked); err != nil || asked != 0 {
		t.Error("somebody without the right learned of a secret", err)
	}
	b.Person(core.Person{ID: "Developer", Name: "Developer", Account: coretest.Account, Roles: []string{"Developer"}})
	// Sunday counts as Friday.
	if n, _ := scr.DaysLeft("2031-07-20T12:00:00Z", at("2031-07-17 09:00")); n != 1 {
		t.Error(n)
	}
}

func TestSCR10_E1_ForeignKey(t *testing.T) {
	b := start(t, "exec sleep 100")
	id := b.store(M{"name": "K", "generate": true}).Secrets[0].ID
	p := b.Dirs.MasterKey()
	old, _ := os.ReadFile(p)
	if err := os.WriteFile(p, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	scr.Again(b.Kernel)
	b.As("Owner").Confirmed().Refused("secrets.reveal", M{"secret": id, "name": "K", "reason": "x"}, "K", "SCR-10-E1")
	b.get(id) // names can still be seen
	_ = os.WriteFile(p, old, 0o600)
	b.As("Owner").Confirmed().Do("secrets.reveal", M{"secret": id, "name": "K", "reason": "x"}, "K", nil)
}

func TestSCR_KeeperOfOtherModules(t *testing.T) {
	b := start(t, "exec sleep 100")
	m, _ := core.Use[*scr.Module](b.Kernel, "scr")
	ctx := context.Background()
	id, err := m.Keep(ctx, "Owner", "", "BACKUP_STORE", "Backups to the store", "v1-abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Keep(ctx, "Owner", id, "BACKUP_STORE", "", "v2-abcdef"); err != nil {
		t.Fatal(err)
	}
	if v, err := m.Kept(ctx, id); err != nil || v != "v2-abcdef" {
		t.Error(v, err)
	}
	b.Dev.Refused("secrets.get", M{"secret": id}, "", "NOT-FOUND")
	var d scr.Detail
	b.As("Owner").Do("secrets.get", M{"secret": id}, "", &d)
	if len(d.Uses) != 1 || d.Uses[0].Kind != "module" {
		t.Errorf("%+v", d.Uses)
	}
	if p, err := m.Prints(ctx); err != nil || len(p.Finder()("x v2-abcdef y")) != 1 {
		t.Error(err)
	}
	if err := m.Drop(ctx, id); err != nil {
		t.Fatal(err)
	}
}
