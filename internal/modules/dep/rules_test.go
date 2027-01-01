package dep

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

func head(b *bench) string { return git(b.T, b.repo, "rev-parse", "HEAD") }

// DEP-09-T01, T10: a release that becomes bad later is taken back by NOVA.
func TestDEP09_Automatic(t *testing.T) {
	b := start(t)
	spoil := filepath.Join(t.TempDir(), "spoil")
	b.value("SPOIL", spoil, "test")
	a := b.app(nil)
	b.env(a, M{"env": "test", "watch": M{"minutes": 5, "signs": []string{"checks"}, "then": "back"}})
	b.release(a, "test", head(b), nil)
	bad := b.release(a, "test", b.version("two", "spoils"), nil)
	b.sees(a, "test", "two")
	if err := os.WriteFile(spoil, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	b.until("NOVA goes back", func() bool { return strings.HasPrefix(b.visit(a, "test"), "one") })
	if d := time.Since(from); d > 30*time.Second {
		t.Errorf("it took %s", d)
	}
	b.until("the run is over", func() bool { return b.get(a.ID).Envs[0].Run == nil })
	d := b.detail(bad.ID)
	if d.State != runReversed || !strings.Contains(d.Reason, "three times") {
		t.Errorf("%+v", d)
	}
	if l := b.get(a.ID).Envs[0].Last; l.Kind != kindAutomatic || l.State != runDone || l.Origin != "watch" {
		t.Errorf("%+v", l)
	}
	// DEP-09-T09: after a decision it can be started again.
	_ = os.Remove(spoil)
	b.release(a, "test", bad.Release.Commit, nil)
	b.sees(a, "test", "two")
}

// DEP-09-T02 and "only tell me": a person is called and nothing changes.
func TestDEP09_T02_NotSafe(t *testing.T) {
	b := start(t)
	spoil := filepath.Join(t.TempDir(), "spoil")
	b.value("SPOIL", spoil, "test")
	a := b.app(nil)
	b.Dev.Confirmed().Do("apps.database.set", M{"app": a.ID, "name": "Shop", "database": M{"step": M{"id": "migrate", "title": "Migrate", "command": "echo moved"}, "when": "after", "copy": false, "minutes": 5}}, "Shop", nil)
	b.env(a, M{"env": "test", "watch": M{"minutes": 5, "signs": []string{"checks"}, "then": "back"}})
	b.release(a, "test", head(b), nil)
	b.Put("shop/migrations/002_drop.sql", "ALTER TABLE users DROP COLUMN name;")
	r := b.release(a, "test", b.version("two", "spoils"), nil)
	if len(r.Database) != 1 || len(r.Database[0].Dangers) == 0 {
		t.Fatalf("%+v", r.Database)
	}
	_ = os.WriteFile(spoil, nil, 0o600)
	b.until("a person is called", func() bool { return b.detail(r.ID).State == runDone })
	if d := b.detail(r.ID); d.code() != "DEP-09-E1" || !b.get(a.ID).Envs[0].Live.Worked || b.get(a.ID).Envs[0].Live.ID != r.Release.ID {
		t.Errorf("%+v", d)
	}
}

// DEP-11-T02, T04, DEP-08 of chapter backups: steps of the database.
func TestDEP11_Database(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	set := func(command string) {
		b.Dev.Confirmed().Do("apps.database.set", M{"app": a.ID, "name": "Shop", "database": M{"step": M{"id": "migrate", "title": "Step 14", "command": command}, "when": "before", "copy": false, "minutes": 5}}, "Shop", nil)
	}
	set("echo moving; cat migrations/*.sql")
	b.Put("shop/migrations/001_first.sql", "CREATE TABLE users (id int);")
	b.release(a, "test", b.commit("With a table"), nil)
	b.Put("shop/migrations/002_more.sql", "ALTER TABLE users ADD COLUMN name text;")
	d := b.release(a, "test", b.version("two", ""), nil)
	if len(d.Database) != 1 || d.Database[0].Name != "002_more" || !strings.Contains(b.log(d.ID), "moving") {
		t.Errorf("%+v\n%s", d.Database, b.log(d.ID))
	}
	b.Put("shop/migrations/003_drop.sql", "ALTER TABLE users DROP COLUMN name;")
	three := b.version("three", "")
	var p Preview
	b.Dev.Do("releases.preview", M{"app": a.ID, "env": "test", "version": M{"kind": "branch", "value": "main"}}, "", &p)
	if p.Commit != three || len(p.Commits.Commits) != 1 || len(p.Database.New) != 1 {
		t.Errorf("%+v", p)
	}
	b.failed(a, "test", three, "DEP-DANGEROUS-STEP")
	b.sees(a, "test", "two")
	set("echo half; exit 1")
	x := b.ended(b.begin(a, "test", three, M{"anyway": []string{"dangerous"}}))
	if x.code() != "DEP-11-E1" || x.Error.(map[string]any)["message"] != "“Step 14” failed. The release was stopped, and the old version keeps running." {
		t.Errorf("%+v", x)
	}
	b.sees(a, "test", "two")
	if b.running(a.ID) > 2 {
		t.Error("something runs that nobody needs")
	}
}

// DEP-12: what was tested goes live, missing values, removal and return.
func TestDEP12_Environments(t *testing.T) {
	b := start(t)
	b.value("MAIL_KEY", "from-test", "test")
	a := b.app(nil)
	one := b.release(a, "test", head(b), nil)
	a = b.env(a, M{"env": "production", "new": true})
	b.address(a.ID, "production")
	if e := a.Envs[1]; !e.Strict || e.Colour != "red" || e.Values != "production" || e.Watch.Then != "back" {
		t.Errorf("%+v", e)
	}
	in := M{"app": a.ID, "name": "Shop", "from": "test", "to": "production"}
	f := b.Dev.Confirmed().Refused("releases.promote", in, "Shop", "DEP-12-E1")
	if !strings.Contains(f.Message, "MAIL_KEY") {
		t.Error(f.Message)
	}
	b.value("MAIL_KEY", "from-production", "production")
	var o StartOut
	b.sure("releases.promote", in, "Shop", &o)
	d := b.ended(o)
	if d.Release == nil || d.Release.ID != one.Release.ID || d.Kind != kindPromote {
		t.Fatalf("%+v", d)
	}
	b.sees(a, "test", "one mail=from-test")
	b.sees(a, "production", "one mail=from-production")
	b.Dev.Confirmed().Refused("releases.promote", in, "Shop", "DEP-SAME")
	var c EnvCompared
	b.Dev.Do("apps.env.compare", M{"app": a.ID, "a": "test", "b": "production"}, "", &c)
	if len(c.Variables) != 1 || c.Variables[0] != (EnvVariable{"MAIL_KEY", "differs", "differs"}) {
		t.Errorf("%+v", c)
	}
	// DEP-12-T08
	b.Dev.Confirmed().Do("apps.env.remove", M{"app": a.ID, "name": "Shop", "env": "test"}, "Shop", nil)
	if v := b.get(a.ID); len(v.Envs) != 1 || len(v.Removed) != 1 || b.running(a.ID) != 1 {
		t.Errorf("%+v", v)
	}
	time.Sleep(600 * time.Millisecond) // the watcher leaves a removed one alone
	if b.running(a.ID) != 1 {
		t.Error("a removed environment came back by itself")
	}
	b.Dev.Do("apps.env.back", M{"app": a.ID, "env": "test"}, "", nil)
	b.until("it runs again", func() bool { return strings.HasPrefix(b.visit(a, "test"), "one mail=from-test") })
	b.Dev.Refused("apps.env.set", M{"app": a.ID, "env": "test", "data": "shared"}, "", "DEP-ENV-SHARED")
	b.env(a, M{"env": "test", "data": "shared", "anyway": true})
	for _, x := range []M{{"env": "x y"}, {"env": "try", "new": true}, {"env": "test", "data": "borrowed"}, {"env": "test", "trial": 51}, {"env": "test", "finishSec": 301}, {"env": "test", "strategy": "hope"}, {"env": "test", "watch": M{"minutes": 61, "signs": []string{}, "then": "back"}}, {"env": "test", "colour": "sand"}} {
		x["app"] = a.ID
		if _, err := b.Dev.Try("apps.env.set", x, ""); err == nil {
			t.Errorf("%v was taken", x)
		}
	}
}

// DEP-20: a notice for visitors, and the question when its time is over.
func TestDEP20_Maintenance(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	in := M{"app": a.ID, "name": "Shop", "env": "test", "on": true, "text": "Back at noon", "until": core.FormatTime(time.Now().Add(1500 * time.Millisecond))}
	b.sure("apps.maintenance", in, "Shop", nil)
	b.sees(a, "test", "notice: Back at noon")
	b.until("the time is over", func() bool { m := b.get(a.ID).Envs[0].Maintenance; return m != nil && m.Over })
	b.sees(a, "test", "notice: Back at noon")
	// A release during the notice does not end it.
	b.release(a, "test", b.version("two", ""), nil)
	b.sees(a, "test", "notice: ")
	b.sure("apps.maintenance", M{"app": a.ID, "name": "Shop", "env": "test", "on": false}, "Shop", nil)
	b.sees(a, "test", "two")

	// BKP-08-T12: while the data is exchanged, visitors see a notice for some
	// seconds. A notice of a person stays as it was.
	c := b.m.k.System(t.Context(), "test", "BKP-08")
	b.m.Pause(c, b.project, "production")()
	first, second := b.m.Pause(c, b.project, "test"), b.m.Pause(c, b.project, "")
	b.sees(a, "test", "notice: The data")
	first()
	b.sees(a, "test", "notice: The data")
	second()
	b.sees(a, "test", "two")
	b.door.mu.Lock()
	b.door.names = map[string]string{}
	b.door.mu.Unlock()
	b.Dev.Confirmed().Refused("apps.maintenance", in, "Shop", "DEP-20-E1")
}

// DEP-18: static files, without a program, with the way back.
func TestDEP18_Static(t *testing.T) {
	b := start(t)
	b.Put("shop/.env", "TOKEN=abc")
	first := b.commit("With a secret file")
	a := b.app(M{"plan": M{"style": "static", "method": "plain", "runtimes": []M{}, "steps": []M{}, "kept": []M{}, "assets": []string{}, "store": false}, "checks": []M{}})
	d := b.release(a, "test", first, nil)
	b.sees(a, "test", "<h1>one")
	if !contains(d.Warnings, "left-out") || b.running(a.ID) != 0 {
		t.Errorf("%+v", d.Warnings)
	}
	b.Put("shop/index.html", "<h1>two</h1>")
	b.release(a, "test", b.commit("Two"), nil)
	b.sees(a, "test", "<h1>two")
	var o StartOut
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test"}, "Shop", &o)
	b.ended(o)
	b.sees(a, "test", "<h1>one")
	git(t, b.repo, "rm", "-q", "index.html")
	x := b.failed(a, "test", b.commit("No page"), "DEP-18-E1")
	_ = x
	b.sees(a, "test", "<h1>one")
}

// DEP-22, DEP-10-T08: old results go, what is needed stays.
func TestDEP22_Clean(t *testing.T) {
	b := start(t)
	a := b.app(M{"plan": M{"style": "static", "method": "plain", "runtimes": []M{}, "steps": []M{}, "kept": []M{}, "assets": []string{}, "store": false}, "checks": []M{}})
	b.Dev.Do("apps.edit", M{"app": a.ID, "keep": M{"working": 3, "failed": 1}}, "", nil)
	first := b.release(a, "test", head(b), nil)
	b.Dev.Do("releases.star", M{"release": first.Release.ID, "star": true}, "", nil)
	second := b.release(a, "test", b.version("2", ""), nil)
	var last *RunDetail
	for _, p := range []string{"3", "4", "5"} {
		last = b.release(a, "test", b.version(p, ""), nil)
	}
	b.until("the second is removed", func() bool { return b.detail(second.ID).Release.State == removed })
	if b.detail(first.ID).Release.State != stored {
		t.Error("a star did not help")
	}
	b.Dev.Confirmed().Refused("releases.back", M{"app": a.ID, "name": "Shop", "env": "test", "release": second.Release.ID}, "Shop", "DEP-10-E1")
	b.Dev.Confirmed().Refused("releases.clean", M{"app": a.ID, "releases": []string{last.Release.ID}}, "Shop", "DEP-GUARDED")
	var p CleanPlan
	b.Dev.Do("releases.clean.plan", M{"app": a.ID}, "", &p)
	if len(p.Removable) != 1 {
		t.Fatalf("%+v", p)
	}
	j := b.jobSure("releases.clean", M{"app": a.ID, "releases": []string{p.Removable[0].Release.ID}}, "Shop")
	if j.State != "succeeded" {
		t.Errorf("%+v", j)
	}
	// DEP-22-T04: it can be built again from its commit.
	b.release(a, "test", second.Release.Commit, nil)
}

// DEP-23: stop, start, delete.
func TestDEP23_End(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	in := M{"app": a.ID, "name": "Shop", "env": "test", "visitors": "notice"}
	b.jobSure("apps.stop", in, "Shop")
	b.sees(a, "test", "notice: ")
	if v := b.get(a.ID); v.State != "stopped" || b.running(a.ID) != 0 {
		t.Errorf("%+v", v)
	}
	time.Sleep(600 * time.Millisecond) // nothing wakes it
	if b.running(a.ID) != 0 {
		t.Error("it came back by itself")
	}
	b.jobSure("apps.start", in, "Shop")
	b.sees(a, "test", "one")
	del := M{"app": a.ID, "name": "Shop", "backup": false, "visitors": "redirect", "to": "https://example.org/moved", "addresses": false, "secrets": true, "kept": true}
	b.Dev.Confirmed().Refused("apps.delete", del, "Shop", "NO-PERMISSION")
	who := b.As("Administrator").Confirmed()
	var ji core.JobInfo
	who.Do("apps.delete", del, "Shop", &ji)
	if j := b.WaitJob(ji.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	b.Dev.Refused("apps.get", M{"app": a.ID}, "", "NOT-FOUND")
	if b.running(a.ID) != 0 || b.door.last.To != "https://example.org/moved" {
		t.Errorf("%+v", b.door.last)
	}
	_ = filepath.WalkDir(filepath.Join(b.root, a.ID), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("a file stays: %s", p)
		}
		return nil
	})
}

func (b *bench) jobSure(action string, in M, name string) core.JobInfo {
	b.T.Helper()
	var j core.JobInfo
	b.sure(action, in, name, &j)
	x := b.WaitJob(j.ID)
	if x.Error != nil {
		b.T.Fatalf("%s: %+v", action, x.Error)
	}
	return x
}

// A restart of Core while a release is being built: the old version stays, the
// run is closed, and a live program that is gone comes back.
func TestDEP_KeepAlive(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	b.until("its state is known", func() bool { b.m.mu.RLock(); defer b.m.mu.RUnlock(); return len(b.m.known) == 1 })
	id := b.Units.List(a.ID + "-rel")[0]
	if n, p, title, ok := (labels{b.m}).Label(procs.Unit{Kind: "personal", Name: "nova-part-" + id + ".service"}); !ok || n != "Shop (Test)" || p != b.project || title != "shop" {
		t.Errorf("%q %q %q %v", n, p, title, ok)
	}
	b.StopAll()
	b.until("it runs again", func() bool { return strings.HasPrefix(b.visit(a, "test"), "one") })
	// The former version is put away when its time is over.
	b.release(a, "test", b.version("two", ""), nil)
	if err := b.m.change(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE dep_places SET since=? WHERE state='standby'`, at(time.Now().Add(-2*time.Hour)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b.until("only one runs", func() bool { return b.running(a.ID) == 1 })
	b.sees(a, "test", "two")
}

func TestDEP_Restart(t *testing.T) {
	b := start(t)
	p := plan()
	p["steps"] = []M{{"id": "make", "title": "Make it", "command": "test ! -e slow || { echo waiting; sleep 20; }"}}
	a := b.app(M{"plan": p})
	b.release(a, "test", head(b), nil)
	b.Put("shop/slow", "1")
	o := b.begin(a, "test", b.version("two", ""), nil)
	b.until("the build runs", func() bool { return strings.Contains(b.log(o.Run), "waiting") })
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b.StopAll() // as after a restart of the machine
	n := open(t, prjtest.Options{State: b.folders.State, Home: b.folders.Home, Units: b.folders.Units}, b.root, b.code)
	n.repo, n.host, n.project = b.repo, b.host, b.project
	n.address(a.ID, "test")
	n.m.mu.RLock()
	port := n.m.places[a.ID+"/test"][0].Port
	n.m.mu.RUnlock()
	n.door.at[a.ID+"/test"] = dom.Served{Ways: []dom.ServedWay{{Port: port, Weight: 1}}} // the entrance has run on
	n.until("the live version is back", func() bool { return strings.HasPrefix(n.visit(a, "test"), "one") })
	n.until("the run is closed", func() bool { return n.detail(o.Run).EndedAt != "" })
	if d := n.detail(o.Run); d.code() != "DEP-INTERRUPTED" || d.Release.State != rejected {
		t.Errorf("%+v", d)
	}
	git(t, b.repo, "rm", "-q", "slow")
	n.release(a, "test", n.commit("Quick again"), nil)
	n.sees(a, "test", "two")
}

// Rights of DEP-01 to DEP-23, with every way that changes something.
func TestDEP_Rights(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	v := M{"kind": "commit", "value": head(b)}
	for _, x := range []struct {
		role, action string
		in           M
	}{
		{"Operator", "apps.create", M{"project": b.project, "name": "Two", "plan": plan()}},
		{"Operator", "apps.edit", M{"app": a.ID, "name": "Two"}},
		{"Operator", "apps.env.set", M{"app": a.ID, "env": "test", "strict": true}},
		{"Operator", "apps.database.set", M{"app": a.ID, "name": "Shop"}},
		{"Operator", "apps.triggers.set", M{"app": a.ID, "env": "test"}},
		{"Operator", "releases.clean", M{"app": a.ID, "store": true}},
		{"Viewer", "releases.start", M{"app": a.ID, "name": "Shop", "env": "test", "version": v}},
		{"Viewer", "releases.back", M{"app": a.ID, "name": "Shop", "env": "test"}},
		{"Viewer", "releases.promote", M{"app": a.ID, "name": "Shop", "from": "test", "to": "test"}},
		{"Viewer", "apps.maintenance", M{"app": a.ID, "name": "Shop", "env": "test"}},
		{"Viewer", "apps.stop", M{"app": a.ID, "name": "Shop", "env": "test"}},
		{"Developer", "apps.delete", M{"app": a.ID, "name": "Shop"}},
		{"Guest", "releases.list", M{"app": a.ID}},
	} {
		b.As(x.role).Confirmed().Refused(x.action, x.in, "Shop", "NO-PERMISSION")
	}
	b.As("Viewer").Do("releases.list", M{"app": a.ID}, "", nil)
	var l AppsOut
	b.As("Guest").Try("apps.list", M{}, "")
	b.As("Viewer").Do("apps.list", M{}, "", &l)
	if len(l.Apps) != 1 {
		t.Errorf("%+v", l)
	}
}

// What the watcher saw before a stop must not bring the program back after it.
func TestDEP_NothingWakesWhatEnded(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	b.until("its state is known", func() bool { b.m.mu.RLock(); defer b.m.mu.RUnlock(); return len(b.m.known) == 1 })
	p := *b.m.place(a.ID, "test", live)
	app := b.m.list(nil)[0]

	// A stop waits for a start that has begun.
	free, err := b.m.hold(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	c := b.m.k.System(t.Context(), "test", "DEP-07")
	done := make(chan error, 1)
	go func() { done <- b.m.dropPlaces(c, app, app.Account, "test") }()
	time.Sleep(200 * time.Millisecond)
	if len(done) != 0 || b.running(a.ID) != 1 || !b.m.wanted(p) {
		t.Fatal("it did not wait")
	}
	free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	b.m.keepAlive(t.Context(), app, p) // with the place that it had seen
	time.Sleep(500 * time.Millisecond)
	if b.m.wanted(p) || b.running(a.ID) != 0 {
		t.Fatal("an ended release runs again")
	}
}
