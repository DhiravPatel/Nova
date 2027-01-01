package prj_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/prm"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
)

func TestMain(m *testing.M) { Main(m) }

type bed struct {
	*Bed
	t *testing.T
}

func start(t *testing.T, o Options) *bed {
	b := &bed{Start(t, o), t}
	t.Cleanup(b.StopAll)
	return b
}

func (b *bed) get(id string) (v prj.View) {
	b.t.Helper()
	b.Dev.Do("projects.get", M{"project": id}, "", &v)
	return v
}

func (b *bed) make(in M) (string, core.JobInfo) {
	b.t.Helper()
	var m prj.Made
	b.Dev.Do("projects.create", in, "", &m)
	return m.Project, b.End(m.Job.ID)
}

func (b *bed) static(name string) string {
	b.t.Helper()
	id, j := b.make(M{"template": "static", "name": name})
	if j.State != "succeeded" {
		b.t.Fatalf("%s: %+v", j.State, j.Error)
	}
	return id
}

func (b *bed) bring(in M) string {
	b.t.Helper()
	var o prj.Imported
	b.Dev.Do("projects.import", in, "", &o)
	if len(o.Projects) != 1 {
		b.t.Fatalf("%+v", o)
	}
	return o.Projects[0]
}

func (b *bed) until(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	b.t.Fatal("did not happen: " + what)
}

func page(port int) (int, string) {
	r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		return 0, err.Error()
	}
	defer r.Body.Close()
	x, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(x)
}

func (b *bed) audit() string {
	var s strings.Builder
	rows, err := b.DB().Query(`SELECT * FROM audit`)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	for rows.Next() {
		v := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		_ = rows.Scan(p...)
		fmt.Fprintln(&s, v...)
	}
	return s.String()
}

func TestPRJ01_T01_T10_T11_T12_StaticPage(t *testing.T) {
	b := start(t, Options{})
	from := time.Now()
	id, j := b.make(M{"template": "static", "name": "shop", "answers": M{"title": `<b>Shop & "more"</b>`}})
	if j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if d := time.Since(from); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	v := b.get(id)
	if v.State != "running" || !v.Trusted || len(v.Ports) != 1 || v.Ports[0].Port < 3000 || v.Ports[0].Port > 3999 {
		t.Fatalf("%+v", v)
	}
	code, text := page(v.Ports[0].Port)
	if code != 200 || !strings.Contains(text, "&lt;b&gt;Shop &amp; &#34;more&#34;&lt;/b&gt;") || strings.Contains(text, "<b>Shop") {
		t.Errorf("%d %s", code, text)
	}
	if v.Dir.Display() != filepath.Join(b.Home, "projects", "shop") {
		t.Error(v.Dir)
	}
	if _, err := os.Stat(filepath.Join(b.Home, "projects/shop/.git")); err != nil {
		t.Error(err)
	}
	log := b.audit()
	for _, w := range []string{`"template":"static"`, `"version":"1"`, "projects/shop"} {
		if !strings.Contains(log, w) {
			t.Error("not in the audit log: " + w)
		}
	}
	// The way back.
	var g prj.Gone
	b.Dev.Do("projects.undo", M{"project": id}, "", &g)
	if g.Undo == "" || len(g.Stayed) != 0 {
		t.Errorf("%+v", g)
	}
	if _, err := os.Stat(filepath.Join(b.Home, "projects/shop")); !os.IsNotExist(err) {
		t.Error("the folder is still there")
	}
	if code, _ := page(v.Ports[0].Port); code != 0 {
		t.Error("the page still answers")
	}
	if _, _, ok := ports(b).PortOf(v.Ports[0].Port); ok {
		t.Error("the port is still reserved")
	}
	b.Dev.Do("files.undo", M{"id": g.Undo}, "", nil)
	if _, err := os.Stat(filepath.Join(b.Home, "projects/shop/index.html")); err != nil {
		t.Error("the folder did not come back")
	}
}

func ports(b *bed) prj.Ports {
	p, _ := core.Use[prj.Ports](b.Kernel, "prj.ports")
	return p
}

func TestPRJ01_T02_DownloadFails(t *testing.T) {
	b := start(t, Options{})
	var works, loaded atomic.Bool
	b.Needs(func(wrun.DirIn) (wrun.NeedsOut, error) {
		state := "missing"
		if loaded.Load() {
			state = "ok"
		}
		return wrun.NeedsOut{Needs: []wrun.Need{{Lang: "node", Name: "Node.js", Use: "24.1.0", Bin: "/nowhere"}}, Sets: []wrun.Set{{Manager: "npm", Lang: "node", State: state, Works: true}}}, nil
	})
	b.Deps(func(_ context.Context, in wrun.DepsIn, send func(wrun.DepsMsg) error) error {
		if !works.Load() {
			return fault.New(502, "RUN-NETWORK", "No network.", "Try again.")
		}
		loaded.Store(true)
		return send(wrun.DepsMsg{Out: &wrun.DepsOut{Manager: "npm", Changed: 3}})
	})
	id, j := b.make(M{"template": "node-service", "name": "api", "anyway": true})
	if j.State != "failed" || j.Error.Code != "PRJ-01-E1" || j.Error.Data["project"] != id {
		t.Fatalf("%s %+v", j.State, j.Error)
	}
	v := b.get(id)
	if v.State != "incomplete" || v.Missing != "dependencies" {
		t.Fatalf("%+v", v)
	}
	if _, err := os.Stat(filepath.Join(b.Home, "projects/api/package.json")); err != nil {
		t.Error(err)
	}
	// Only the missing step is repeated.
	works.Store(true)
	b.Dev.Do("projects.edit", M{"project": id, "parts": []M{{"id": "web", "name": "web", "command": "exec sleep 100"}}}, "", nil)
	j = b.Job(b.Dev, "projects.continue", M{"project": id}, "")
	if v = b.get(id); v.State != "running" || v.Missing != "" || j.Error != nil {
		t.Fatalf("%+v %+v", v, j.Error)
	}
}

func TestPRJ01_T03_T04_T08_T09_Refused(t *testing.T) {
	b := start(t, Options{})
	b.Put("projects/shop/x", "mine")
	f := b.Dev.Refused("projects.create", M{"template": "static", "name": "shop"}, "", "PRJ-01-E2")
	if f.Message != "There is already a folder called “shop”." || f.Data["path"] == nil {
		t.Errorf("%+v", f)
	}
	for _, in := range []M{
		{"template": "../static", "name": "a"}, {"template": "", "name": "a"}, {"template": "static", "name": "a b"}, {"template": "static", "name": "../a"}, {"template": "static", "name": ""},
		{"template": "static", "name": "a", "answers": M{"other": "x"}}, {"template": "static", "name": "a", "answers": M{"title": "a\nb"}},
		{"template": "static", "name": "a", "answers": M{"name": "x"}},
	} {
		b.Dev.Refused("projects.create", in, "", "INVALID")
	}
	b.As("Operator").Refused("projects.create", M{"template": "static", "name": "a"}, "", "NO-PERMISSION")
	if l, _ := os.ReadDir(filepath.Join(b.Home, "projects")); len(l) != 1 {
		t.Error("something was left behind")
	}
}

func TestPRJ01_T06_Cancelled(t *testing.T) {
	b := start(t, Options{})
	b.Needs(func(wrun.DirIn) (wrun.NeedsOut, error) {
		return wrun.NeedsOut{Needs: []wrun.Need{{Lang: "node", Use: "24.1.0"}}, Sets: []wrun.Set{{Manager: "npm", Lang: "node", State: "missing", Works: true}}}, nil
	})
	in := make(chan struct{})
	b.Deps(func(ctx context.Context, _ wrun.DepsIn, _ func(wrun.DepsMsg) error) error {
		close(in)
		<-ctx.Done()
		return ctx.Err()
	})
	var m prj.Made
	b.Dev.Do("projects.create", M{"template": "react", "name": "web", "anyway": true}, "", &m)
	<-in
	b.Dev.Do("jobs.stop", M{"id": m.Job.ID}, "", nil)
	if j := b.End(m.Job.ID); j.State != "stopped" {
		t.Fatalf("%s %+v", j.State, j.Error)
	}
	if v := b.get(m.Project); v.State != "incomplete" || v.Missing != "dependencies" {
		t.Fatalf("%+v", v)
	}
	b.Dev.Do("projects.undo", M{"project": m.Project}, "", nil) // remove
	if _, err := os.Stat(filepath.Join(b.Home, "projects/web")); !os.IsNotExist(err) {
		t.Error("still there")
	}
}

func TestPRJ01_T07_CatalogueFirst(t *testing.T) {
	b := start(t, Options{})
	b.Needs(func(wrun.DirIn) (wrun.NeedsOut, error) {
		return wrun.NeedsOut{Needs: []wrun.Need{{Lang: "node", Name: "Node.js", Wish: ">=99"}}}, nil
	})
	_, j := b.make(M{"template": "node-service", "name": "api", "anyway": true})
	if j.Error == nil || j.Error.Code != "RUN-02-E1" || !slices.Contains(b.Called(), "refresh") {
		t.Errorf("%+v %v", j.Error, b.Called())
	}
}

func TestPRJ02_T01_T03_T09_T10_Folder(t *testing.T) {
	b := start(t, Options{})
	b.Put("old/app/index.html", "<h1>hi</h1>")
	b.Put("old/app/.env.example", "DATABASE_URL=\n")
	dir := b.Home + "/old/app"
	var l prj.LookOut
	b.Dev.Do("projects.look", M{"dir": dir}, "", &l)
	if len(l.Apps) != 1 || l.Apps[0].Language != "html" || len(l.Apps[0].Evidence) == 0 || l.Existing != "" {
		t.Fatalf("%+v", l)
	}
	id := b.bring(M{"source": "folder", "dir": dir})
	v := b.get(id)
	if v.Trusted || v.State != "incomplete" || v.Missing != "trust" || v.Name != "app" {
		t.Fatalf("%+v", v)
	}
	b.Dev.Refused("projects.start", M{"project": id}, "", "PRJ-NOT-TRUSTED")
	b.Dev.Refused("projects.import", M{"source": "folder", "dir": dir}, "", "PRJ-EXISTS")
	b.Dev.Do("projects.trust", M{"project": id, "trusted": true}, "", &v)
	if v.Missing != "variables" {
		t.Fatalf("%+v", v)
	}
	j := b.Job(b.Dev, "projects.start", M{"project": id}, "")
	if j.Error == nil || j.Error.Code != "PRJ-04-E3" || j.Error.Message != "“DATABASE_URL” is not set." {
		t.Fatalf("%+v", j.Error)
	}
	secret := b.Plant("password")
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "DATABASE_URL", "value": secret, "secret": true}, "", &v)
	if v.State != "ready" {
		t.Fatalf("%+v", v)
	}
	b.NoLeaks()
	if j = b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	b.Dev.Refused("projects.forget", M{"project": id}, "", "PRJ-RUNNING")
	b.Dev.Do("projects.stop", M{"project": id, "name": "app"}, "app", nil)
	b.Dev.Do("projects.forget", M{"project": id}, "", nil)
	b.Dev.Refused("projects.get", M{"project": id}, "", "NOT-FOUND")
	if _, err := os.Stat(dir + "/index.html"); err != nil {
		t.Error("the files were touched")
	}
	if a := b.audit(); !strings.Contains(a, `"source":"folder"`) || !strings.Contains(a, `"language":"html"`) {
		t.Error("not recorded")
	}
	b.As("Operator").Refused("projects.import", M{"source": "folder", "dir": dir}, "", "NO-PERMISSION")
	for _, in := range []M{{"source": "ftp", "dir": dir}, {"source": "folder", "dir": "old"}, {"source": "folder", "dir": dir, "split": "three"}, {"source": "folder", "dir": dir, "name": "a/b"}} {
		b.Dev.Refused("projects.import", in, "", "INVALID")
	}
	b.Dev.Refused("projects.import", M{"source": "repository", "address": "ext::sh -c id"}, "", "INVALID")
	b.Dev.Refused("projects.import", M{"source": "folder", "dir": b.Home}, "", "PRJ-FOLDER")
}

func TestPRJ02_T02_NotRecognised(t *testing.T) {
	b := start(t, Options{})
	b.Put("tool/data.bin", "x")
	id := b.bring(M{"source": "folder", "dir": b.Home + "/tool", "trusted": true})
	b.Dev.Refused("projects.start", M{"project": id}, "", "PRJ-NO-PARTS")
	b.Dev.Do("projects.edit", M{"project": id, "parts": []M{{"id": "main", "name": "main", "command": "echo hello; exec sleep 100"}}}, "", nil)
	if j := b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if v := b.get(id); v.State != "running" || !v.Decided {
		t.Errorf("%+v", v)
	}
	call := b.Dev.Stream("projects.log", M{"project": id, "part": "main"})
	for {
		f, err := call.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(f.Message), "hello") {
			break
		}
	}
	for _, p := range []M{{"id": "A", "name": "x", "command": "x"}, {"id": "a", "name": "x", "command": ""}, {"id": "a", "name": "x", "command": "x", "dir": "../.."}, {"id": "a", "name": "x", "command": "a\nb"}} {
		if _, err := b.Dev.Try("projects.edit", M{"project": id, "parts": []M{p}}, ""); err == nil {
			t.Errorf("taken: %v", p)
		}
	}
}

func TestPRJ02_T04_Several(t *testing.T) {
	b := start(t, Options{})
	for _, d := range []string{"web", "docs"} {
		b.Put("mono/"+d+"/index.html", d)
	}
	id := b.bring(M{"source": "folder", "dir": b.Home + "/mono", "split": "one"})
	if v := b.get(id); len(v.Parts) != 2 || v.Parts[0].Dir == "" {
		t.Errorf("%+v", v.Parts)
	}
	b.Dev.Do("projects.forget", M{"project": id}, "", nil)
	var o prj.Imported
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/mono", "split": "several"}, "", &o)
	if len(o.Projects) != 2 {
		t.Fatalf("%+v", o)
	}
	if v := b.get(o.Projects[0]); len(v.Parts) != 1 || v.Parts[0].Dir != "" || !strings.HasPrefix(v.Name, "mono-") {
		t.Errorf("%+v", v)
	}
}

func TestPRJ04_T01_T08_T11_StartAndStop(t *testing.T) {
	b := start(t, Options{})
	id := b.static("blog")
	b.Dev.Refused("projects.stop", M{"project": id, "name": "blog"}, "", "CONFIRM")
	b.Dev.Refused("projects.stop", M{"project": id, "name": "other"}, "other", "INVALID")
	call := b.Dev.Stream("projects.watch", M{})
	state := make(chan string, 100)
	go func() {
		for {
			f, err := call.Recv()
			if err != nil {
				return
			}
			var l prj.ListOut
			if json.Unmarshal(f.Message, &l) == nil && len(l.Projects) == 1 {
				state <- l.Projects[0].State
			}
		}
	}()
	b.Dev.Do("projects.stop", M{"project": id, "name": "blog"}, "blog", nil)
	from := time.Now()
	for s := range state {
		if s == "ready" {
			break
		}
	}
	if d := time.Since(from); d > time.Second {
		t.Errorf("the screen learned it after %v", d)
	}
	port := b.get(id).Ports[0].Port
	if code, _ := page(port); code != 0 {
		t.Error("still answers")
	}
	if j := b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if v := b.get(id); v.State != "running" || v.Ports[0].Port != port || v.StartedBy != "Developer" {
		t.Errorf("%+v", v)
	}
	if j := b.Job(b.Dev, "projects.restart", M{"project": id, "name": "blog"}, "blog"); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if code, _ := page(port); code != 200 {
		t.Error("does not answer after a restart")
	}
	b.As("Operator").Refused("projects.start", M{"project": id}, "", "NO-PERMISSION")
	b.As("Operator").Refused("projects.stop", M{"project": id, "name": "blog"}, "blog", "NO-PERMISSION")
	b.Dev.Refused("projects.start", M{"project": id, "parts": []string{"nope"}}, "", "INVALID")
	b.Dev.Refused("projects.start", M{"project": id, "mode": "production"}, "", "INVALID")
	if !strings.Contains(b.audit(), `"parts":["web"]`) {
		t.Error("the parts are not recorded")
	}
}

func TestPRJ04_T02_PortTaken(t *testing.T) {
	b := start(t, Options{})
	id := b.static("shop")
	port := b.get(id).Ports[0].Port
	b.Dev.Do("projects.stop", M{"project": id, "name": "shop"}, "shop", nil)
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	j := b.Job(b.Dev, "projects.start", M{"project": id}, "")
	if j.Error == nil || j.Error.Code != "PRJ-04-E1" || j.Error.Data["free"] == nil {
		t.Fatalf("%+v", j.Error)
	}
	if v := b.get(id); v.State != "ready" {
		t.Error(v.State)
	}
	if j = b.Job(b.Dev, "projects.start", M{"project": id, "freePorts": true}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if n := b.get(id).Ports[0].Port; n == port {
		t.Error("the setting was not adjusted")
	} else if code, _ := page(n); code != 200 {
		t.Error("does not answer")
	}
}

func TestPRJ04_T03_Crash(t *testing.T) {
	b := start(t, Options{})
	b.Put("w/x", "")
	id := b.bring(M{"source": "folder", "dir": b.Home + "/w", "trusted": true})
	b.Dev.Do("projects.edit", M{"project": id, "parts": []M{
		{"id": "web", "name": "web", "command": "exec sleep 100"},
		{"id": "worker", "name": "worker", "command": "echo out of paper; exit 3"}}}, "", nil)
	j := b.Job(b.Dev, "projects.start", M{"project": id}, "")
	if j.Error == nil || j.Error.Code != "PRJ-04-E2" || j.Error.Message != "“worker” crashed three times in a minute and was stopped." {
		t.Fatalf("%+v", j.Error)
	}
	if s := fmt.Sprint(j.Error.Data["lines"]); !strings.Contains(s, "out of paper") {
		t.Error(s)
	}
	b.until("degraded", func() bool { return b.get(id).State == "degraded" })
	b.Dev.Do("projects.stop", M{"project": id, "name": "w"}, "w", nil)
	if v := b.get(id); v.State != "ready" {
		t.Error(v.State)
	}
}

func TestPRJ04_T06_T10_Restart(t *testing.T) {
	o := Options{State: t.TempDir(), Home: t.TempDir(), Units: t.TempDir()}
	b := start(t, o)
	id := b.static("blog")
	port := b.get(id).Ports[0].Port
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	// Core and the worker are gone, the page is not.
	if code, _ := page(port); code != 200 {
		t.Fatal("ended with Core")
	}
	b = start(t, o)
	if v := b.get(id); v.State != "running" {
		t.Error(v.State)
	}
	// Somebody else ends the program: the page of the project learns it.
	b.StopAll()
	b.until("ready", func() bool { return b.get(id).State == "ready" })
	if j := b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
}

func TestPRJ12_Delete(t *testing.T) {
	b := start(t, Options{})
	id := b.static("shop")
	b.Dev.Refused("projects.delete", M{"project": id, "name": "shop"}, "shop", "NO-PERMISSION")
	adm := b.As("Administrator").Confirmed()
	adm.Refused("projects.delete", M{"project": id, "name": "shop"}, "", "CONFIRM")
	b.Put("projects/shop/new.txt", "not in any commit")
	var p prj.Plan
	adm.Do("projects.delete.plan", M{"project": id}, "", &p)
	if !p.CanFolder || p.Files == 0 || p.Git == nil || p.Git.Changed == 0 || p.Git.Host || len(p.Parts) != 1 || len(p.Ports) != 1 {
		t.Fatalf("%+v %+v", p, p.Git)
	}
	// The normal case takes only the entry.
	j := b.Job(adm, "projects.delete", M{"project": id, "name": "shop"}, "shop")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	var g prj.Gone
	_ = json.Unmarshal(j.Result, &g)
	if len(g.Stayed) != 1 || g.Stayed[0].Kind != "folder" {
		t.Errorf("%+v", g)
	}
	if _, err := os.Stat(b.Home + "/projects/shop/new.txt"); err != nil {
		t.Error("the folder went too")
	}
	if code, _ := page(p.Ports[0]); code != 0 {
		t.Error("still runs")
	}

	// A folder with another project inside is left out and named.
	outer := b.bring(M{"source": "folder", "dir": b.Home + "/projects/shop"})
	b.Put("projects/shop/sub/index.html", "x")
	b.bring(M{"source": "folder", "dir": b.Home + "/projects/shop/sub", "name": "blog"})
	j = b.Job(adm.Confirmed(), "projects.delete", M{"project": outer, "name": "shop", "folder": true}, "shop")
	_ = json.Unmarshal(j.Result, &g)
	if len(g.Stayed) != 1 || g.Stayed[0].Error == nil || g.Stayed[0].Error.Code != "PRJ-12-E1" || g.Stayed[0].Error.Message != "This folder is also used by “blog”." {
		t.Errorf("%+v", g)
	}
	if _, err := os.Stat(b.Home + "/projects/shop/sub"); err != nil {
		t.Error("the other project is gone")
	}
	if !strings.Contains(b.audit(), `"kind":"folder"`) {
		t.Error("the parts are not recorded")
	}
}

func TestPRJ12_T09_FolderComesBack(t *testing.T) {
	b := start(t, Options{})
	id := b.static("shop")
	adm := b.As("Administrator").Confirmed()
	j := b.Job(adm, "projects.delete", M{"project": id, "name": "shop", "folder": true}, "shop")
	var g prj.Gone
	_ = json.Unmarshal(j.Result, &g)
	if j.State != "succeeded" || g.Undo == "" || len(g.Stayed) != 0 {
		t.Fatalf("%+v %+v", j.Error, g)
	}
	adm.Do("files.undo", M{"id": g.Undo}, "", nil)
	if id := b.bring(M{"source": "folder", "dir": b.Home + "/projects/shop", "trusted": true}); b.get(id).State != "ready" {
		t.Error("not usable")
	}
}

func TestPRJ14_Ports(t *testing.T) {
	b := start(t, Options{})
	one, two := b.static("one"), b.static("two")
	p1, p2 := b.get(one).Ports[0].Port, b.get(two).Ports[0].Port
	if p1 == p2 {
		t.Fatal("the same port twice")
	}
	set := func(id string, port int) M { return M{"project": id, "part": "web", "port": port} }
	f := b.Dev.Refused("projects.ports.set", set(one, p2), "", "PRJ-14-E1")
	if f.Message != fmt.Sprintf("Port %d is used by “two”.", p2) {
		t.Error(f.Message)
	}
	b.Dev.Do("projects.stop", M{"project": two, "name": "two"}, "two", nil)
	f = b.Dev.Refused("projects.ports.set", set(one, p2), "", "PRJ-14-E1")
	if f.Message != fmt.Sprintf("Port %d belongs to “two”, which is stopped.", p2) {
		t.Error(f.Message)
	}
	b.Dev.Refused("projects.ports.set", set(one, 80), "", "PRJ-PORT-LOW")
	b.Dev.Refused("projects.ports.set", set(one, 8443), "", "PRJ-14-E1")
	for _, n := range []int{-1, 65536} {
		b.Dev.Refused("projects.ports.set", set(one, n), "", "INVALID")
	}
	b.As("Operator").Refused("projects.ports.set", set(one, 0), "", "NO-PERMISSION")
	b.Dev.Do("projects.ports.release", set(two, 0), "", nil)
	b.Dev.Refused("projects.ports.release", set(one, 0), "", "PRJ-RUNNING")
	var o prj.PortOut
	b.Dev.Do("projects.ports.set", set(one, p2), "", &o)
	if o.Port != p2 || !o.Restart {
		t.Errorf("%+v", o)
	}
	if id, name, ok := ports(b).PortOf(p2); id != one || name != "one" || !ok {
		t.Error(id, name, ok)
	}
	if !ports(b).MaySee(&core.Person{ID: "x", State: "active", Roles: []string{"Developer"}}, one) || ports(b).MaySee(nil, one) || ports(b).MaySee(&core.Person{ID: "x", State: "active", Grants: []core.Grant{{Role: "Developer", Scope: core.Scope{Kind: "project", ID: "other"}}}}, one) {
		t.Error("rights")
	}
	var l []prj.PortRow
	b.Dev.Do("projects.ports", M{}, "", &l)
	if len(l) != 1 || l[0].Of != "one" {
		t.Errorf("%+v", l)
	}
}

func TestPRJ14_T07_Thousand(t *testing.T) {
	b := start(t, Options{})
	id := b.static("one")
	var q strings.Builder
	q.WriteString("INSERT INTO prj_ports VALUES ")
	for i := range 999 {
		fmt.Fprintf(&q, "(%d,'%s','p%d'),", 20000+i, id, i)
	}
	if _, err := b.Records.Exec(context.Background(), strings.TrimSuffix(q.String(), ",")); err != nil {
		t.Fatal(err)
	}
	_, j := b.make(M{"template": "static", "name": "two"})
	if j.Error == nil || j.Error.Code != "PRJ-PORTS-FULL" {
		t.Errorf("%+v", j.Error)
	}
}

// Nobody learns of a project that they may not see, not even by its name.
func TestPRJ_Hidden(t *testing.T) {
	b := start(t, Options{})
	b.Reaches(prm.Reach())
	id := b.static("secret-plan")
	if _, err := b.Records.Exec(context.Background(), `UPDATE prj_projects SET account='somebody', person='x'`); err != nil {
		t.Fatal(err)
	}
	other := b.static("other")
	b.Dev.Do("projects.edit", M{"project": other, "autoStart": true}, "", nil) // reads the records again
	b.StopAll()
	project := core.Grant{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: other}}
	// The grant of one project only, and what the update to scopes leaves to
	// somebody who saw one project before.
	one := b.Person(core.Person{ID: "one", Name: "One", Account: coretest.Account, Grants: []core.Grant{project}})
	before := b.Person(core.Person{ID: "before", Name: "Before", Account: coretest.Account, Grants: []core.Grant{project,
		{Role: "Developer", Scope: core.Scope{Kind: core.ScopeEverything}, Except: []core.Scope{{Kind: core.ScopeProject, ID: core.AnyProject}}}}})
	for _, a := range []string{"projects.get", "projects.detect", "projects.variables", "projects.runtimes", "git.status", "projects.trust", "projects.undo", "projects.forget", "projects.edit", "projects.start"} {
		before.Refused(a, M{"project": id}, "", "NOT-FOUND")
		if a == "projects.undo" || a == "projects.forget" {
			// These need the right to create projects, which one project does
			// not give. The answer is the same whether there is such a project.
			if x, y := one.Refused(a, M{"project": id}, "", "NO-PERMISSION"), one.Refused(a, M{"project": "aaaaaaaaaa"}, "", "NO-PERMISSION"); x.Message != y.Message || !reflect.DeepEqual(x.Data, y.Data) {
				t.Error(a, "tells that the project exists", x, y)
			}
			continue
		}
		one.Refused(a, M{"project": id}, "", "NOT-FOUND")
	}
	for _, p := range []coretest.Caller{one, before} {
		p.Refused("projects.stop", M{"project": id, "name": "secret-plan"}, "secret-plan", "NOT-FOUND")
		p.Do("projects.get", M{"project": other}, "", nil)
		if raw, err := p.Try("projects.list", M{}, ""); err != nil || strings.Contains(string(raw), "secret-plan") || !strings.Contains(string(raw), "other") {
			t.Errorf("%s %v", raw, err)
		}
	}
	// Who looks after the server sees it, but cannot work with its files.
	adm := b.As("Administrator")
	adm.Do("projects.get", M{"project": id}, "", nil)
	adm.Refused("projects.start", M{"project": id}, "", "PRJ-OTHER-ACCOUNT")
	adm.Refused("git.status", M{"project": id}, "", "PRJ-OTHER-ACCOUNT")
}

func TestPRJ_Labels(t *testing.T) {
	b := start(t, Options{})
	id := b.static("shop")
	l, _ := core.Use[prj.Labels](b.Kernel, "prj.labels")
	name, project, pn, ok := l.Label(procs.Unit{Kind: "personal", Name: "nova-part-" + id + "-web.service"})
	if !ok || name != "shop" || project != id || pn != "shop" {
		t.Error(name, project, pn, ok)
	}
	for _, u := range []procs.Unit{{Kind: "system", Name: "nova-part-" + id + "-web.service"}, {Kind: "personal", Name: "ssh.service"}, {Kind: "personal", Name: "nova-part-aaaaaaaaaa-web.service"}} {
		if _, _, _, ok := l.Label(u); ok {
			t.Error(u)
		}
	}
	f, _ := core.Use[interface {
		Folders(context.Context) map[string]string
	}](b.Kernel, "prj.folders")
	if m := f.Folders(context.Background()); m["shop"] != b.Home+"/projects/shop" {
		t.Error(m)
	}
}
