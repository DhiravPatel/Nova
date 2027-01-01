package ins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	scan "github.com/nova-desktop/nova/internal/worker/ins"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// plays is a server whose other modules answer with prepared texts.
type plays struct {
	*prjtest.Bed
	m     *Module
	admin coretest.Caller

	mu      sync.Mutex
	answers map[string]string // by action
	slow    chan struct{}     // the search for files waits for it
}

func (p *plays) answer(action, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers[action] = text
}

func (p *plays) wait() (ch chan struct{}) {
	ch = make(chan struct{})
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slow = ch
	return ch
}

func play(t *testing.T, answers map[string]string) *plays {
	t.Helper()
	p := &plays{answers: answers}
	stub := func(k *core.Kernel, name, feature string) {
		core.Handle(k, core.Action{Name: name, Feature: feature, Risk: core.View, Fresh: core.No, Permission: map[string]string{"domains.find": "domains.read"}[name]}, func(_ *core.Ctx, _ map[string]any) (json.RawMessage, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if a := p.answers[name]; a != "" {
				return json.RawMessage(a), nil
			}
			return json.RawMessage(`{}`), nil
		})
	}
	p.Bed = prjtest.Start(t, prjtest.Options{Also: []func(*core.Kernel) error{func(k *core.Kernel) error {
		if err := k.Migrate("INS", steps); err != nil {
			return err
		}
		stub(k, "ports.list", "PRV-01")
		stub(k, "containers.list", "CTR-03")
		stub(k, "services.list", "SVC-01")
		stub(k, "domains.find", "DOM-10")
		stub(k, "databases.find", "DBS-01")
		p.m = &Module{k: k}
		return p.m.registerFound()
	}}})
	ops.Stream(p.Worker, scan.Op, func(c *ops.Call, in scan.In, s *rpc.Stream) error {
		p.mu.Lock()
		slow := p.slow
		p.mu.Unlock()
		if slow != nil {
			select {
			case <-slow:
			case <-c.Done():
				return c.Err()
			}
		}
		n := func(s string) safefs.Name { return safefs.Name(filepath.Join(p.Home, s)) }
		sc := &scan.Scanner{Home: n("home"), Web: []safefs.Name{n("www")}, Units: filepath.Join(p.Home, "units"), Rest: func() {}, Hold: func() []unit.Holder { return nil },
			Table: func(context.Context) []byte {
				return []byte("0 3 * * * " + p.Home + "/www/shop/backup.sh --key hunter2\n")
			}}
		return sc.Scan(c, in, func(b scan.Batch) error { return s.Send(b) })
	})
	p.admin = p.As("Administrator")
	return p
}

func (p *plays) put(name, text string) {
	p.T.Helper()
	f := filepath.Join(p.Home, name)
	if err := os.MkdirAll(filepath.Dir(f), 0o750); err != nil {
		p.T.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		p.T.Fatal(err)
	}
}

// look reads the stream until a message fits.
func look(t *testing.T, c *rpc.Call, fits func(View) bool) View {
	t.Helper()
	end := time.AfterFunc(15*time.Second, c.Close)
	defer end.Stop()
	for {
		f, err := c.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var v View
		if err := json.Unmarshal(f.Message, &v); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(f.Message), ":null") {
			t.Errorf("null in %s", f.Message)
		}
		if fits(v) {
			return v
		}
	}
}

func done(v View) bool { return v.Done }

func (v View) named(kind, name string) *Item {
	for i := range v.Items {
		if v.Items[i].Kind == kind && v.Items[i].Name == name {
			return &v.Items[i]
		}
	}
	return &Item{}
}

func says(x *Item) string {
	out := []string{}
	for _, s := range x.Evidence {
		out = append(out, s.Says)
	}
	return strings.Join(out, " ")
}

// busy is a server with a shop behind nginx, an old container and a database.
func busy(t *testing.T) *plays {
	p := play(t, map[string]string{})
	p.put("www/shop/package.json", `{"dependencies":{"express":"1"},"scripts":{"start":"node server.js"}}`)
	p.put("home/api/go.mod", "module api")
	p.put("home/api/main.go", "package main")
	p.put("units/shop.service", "[Service]\nWorkingDirectory="+p.Home+"/www/shop\nExecStart=/usr/bin/node server.js\n")
	p.answer("ports.list", `{"ports":[{"port":3000,"program":"node","certain":true,"unit":{"id":"service:shop.service","kind":"service","name":"shop.service"}},{"port":5432,"program":"postgres","unit":{"id":"service:postgresql","kind":"service","name":"postgresql"}}]}`)
	p.answer("services.list", `{"services":[{"unit":"shop.service","name":"shop","title":"The shop","group":"mine","state":"running","atStart":"enabled","triggers":[]},{"unit":"gpg-agent.service","name":"gpg-agent","group":"personal","state":"running"},{"unit":"cron.service","name":"cron","group":"system","state":"running"},{"unit":"nightly.service","name":"nightly","group":"mine","state":"off","triggers":[{"name":"nightly.timer","armed":true}]}]}`)
	p.answer("domains.find", `{"servers":[{"kind":"nginx","unit":"nginx.service","running":true,"sites":[{"file":"/etc/nginx/sites-enabled/shop","line":1,"names":["shop.example.com"],"ports":[443],"targets":["127.0.0.1:3000"]},{"file":"/etc/nginx/sites-enabled/old","line":1,"names":["old.example.com"],"ports":[443],"targets":["127.0.0.1:9999"]}]}]}`)
	p.answer("containers.list", `{"engines":[{"loaded":true}],"rows":[{"engine":"docker","id":"a1","name":"api-db-1","image":"postgres:16","project":"api","service":"db","folder":"`+p.Home+`/home/api","status":"running","ports":[{"port":5433,"inside":5432,"protocol":"tcp"}]},{"engine":"docker","id":"b2","name":"nova-x","image":"x","status":"running","release":{"app":"x"},"ports":[]}]}`)
	p.answer("databases.find", `{"found":[{"id":"container:docker:api-db-1","kind":"postgres","version":"16","where":"container","name":"api-db-1","port":5433,"running":true,"container":"a1"},{"id":"service:postgresql.service","kind":"postgres","where":"service","name":"postgresql","port":5432,"running":true}]}`)
	return p
}

func TestINS13_T01_FromEvidenceToProject(t *testing.T) {
	p := busy(t)
	before := tree(t, p.Home)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	shop := v.named(projects, "shop")
	if len(shop.With) != 3 || !shop.Running || shop.Certainty != "sure" || !slices.Equal(shop.Ports, []int{3000}) {
		t.Errorf("shop: %+v", shop)
	}
	for _, s := range []string{"file", "site-port", "port-holder", "service-folder", "task-folder"} {
		if !strings.Contains(says(shop), s) {
			t.Errorf("shop without %s: %s", s, says(shop))
		}
	}
	if api := v.named(projects, "api"); len(api.With) != 2 || !strings.Contains(says(api), "container-folder") || !slices.Contains(api.Ports, 5433) {
		t.Errorf("api: %+v", api)
	}
	if old := v.named(websites, "old.example.com"); old.Certainty != "unsure" || !strings.Contains(says(old), "port-silent") {
		t.Errorf("an old rule is not in doubt: %+v", old)
	}
	for _, x := range []struct{ kind, name string }{{schedules, "nightly"}, {schedules, "backup.sh"}, {services, "shop"}, {databases, "postgresql"}, {containers, "api"}} {
		if v.named(x.kind, x.name).Key == "" {
			t.Errorf("%s %s is missing", x.kind, x.name)
		}
	}
	if v.named(services, "cron").Key != "" || v.named(services, "gpg-agent").Key != "" || v.named(containers, "nova-x").Key != "" {
		t.Error("parts of the system or of NOVA are proposed")
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "hunter2") {
		t.Error("an argument of a task is shown")
	}
	if len(v.Missing)+len(v.Clashes)+len(v.Unread) > 0 || v.Late != nil {
		t.Errorf("%+v", v)
	}
	if tree(t, p.Home) != before {
		t.Error("the search changed the server")
	}
}

func tree(t *testing.T, dir string) string {
	t.Helper()
	out := ""
	if err := filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil {
			out += fmt.Sprintln(p, i.Size(), i.ModTime(), i.Mode())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestINS13_T02_Late(t *testing.T) {
	p := busy(t)
	slow := p.wait()
	p.m.find.soon = 300 * time.Millisecond
	s := p.admin.Stream("ins.found.watch", FindIn{})
	v := look(t, s, func(v View) bool { return v.Late != nil })
	if v.Late.Code != "INS-13-E1" || v.Done || v.named(websites, "shop.example.com").Key == "" {
		t.Fatalf("%+v", v)
	}
	s.Close() // the search goes on without a window
	close(slow)
	v = look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	if v.Late != nil || v.named(projects, "shop").Key == "" {
		t.Fatalf("%+v", v)
	}
}

func TestINS13_T03_UnreadableFile(t *testing.T) {
	p := busy(t)
	p.answer("domains.find", `{"servers":[{"kind":"nginx","unit":"nginx.service","running":true,"broken":{"file":"/etc/nginx/conf.d/x.conf","line":7,"text":"y"},"sites":[]}]}`)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	if v.Unclear == nil || v.Unclear.Code != "INS-13-E2" || len(v.Unread) != 1 || v.Unread[0] != (Unread{"/etc/nginx/conf.d/x.conf", 7}) {
		t.Fatalf("%+v", v)
	}
}

func TestINS13_T04_SamePort(t *testing.T) {
	p := busy(t)
	p.answer("containers.list", `{"rows":[{"engine":"docker","id":"a","name":"old-shop","image":"x","status":"exited","ports":[{"port":3000,"protocol":"tcp"}]},{"engine":"docker","id":"b","name":"u","image":"x","status":"exited","ports":[{"port":5432,"protocol":"udp"}]}]}`)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	if v.Double == nil || v.Double.Code != "INS-13-E3" || len(v.Clashes) != 1 {
		t.Fatalf("%+v", v.Clashes)
	}
	c := v.Clashes[0]
	if c.Port != 3000 || len(c.Claims) != 2 || !c.Claims[0].Running || c.Claims[0].Kind != "service" || c.Claims[1].Running || c.Claims[1].Name != "old-shop" {
		t.Errorf("%+v", c)
	}
}

func TestINS13_T06_Ignored(t *testing.T) {
	p := busy(t)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	key := v.named(projects, "api").Key
	p.admin.Do("ins.found.ignore", ignoreIn{keyIn{key}, true}, "", nil)
	p.admin.Do("ins.found.again", struct{}{}, "", nil)
	v = look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	if !v.item(key).Ignored {
		t.Error("proposed again")
	}
	other := look(t, p.As("Owner").Stream("ins.found.watch", FindIn{}), done)
	if other.item(key).Ignored {
		t.Error("one person ignored it for everybody")
	}
	p.admin.Do("ins.found.ignore", ignoreIn{keyIn{key}, false}, "", nil)
	if v = look(t, p.admin.Stream("ins.found.watch", FindIn{}), done); v.item(key).Ignored {
		t.Error("still ignored")
	}
}

func TestINS13_T07_Unfitting(t *testing.T) {
	p := play(t, nil)
	for _, in := range []FindIn{{Where: []string{"everywhere"}}, {Where: []string{"home", "home"}}, {Kinds: []string{"secrets"}}, {Where: []string{"folders"}}, {Folders: []safefs.Name{"/srv"}},
		{Where: []string{"folders"}, Folders: []safefs.Name{"/etc"}}, {Where: []string{"folders"}, Folders: []safefs.Name{"/srv/../etc"}}, {Where: []string{"folders"}, Folders: []safefs.Name{"srv"}}} {
		if _, err := p.admin.Stream("ins.found.watch", in).Recv(); err == nil || fault.From(err).Status != 400 && fault.From(err).Status != 422 {
			t.Errorf("%+v: %v", in, err)
		}
	}
	// Keys come only from what was shown.
	for _, k := range []string{"", "projects:/etc", "x", strings.Repeat("x", 5000), "projects:/a\x00b"} {
		p.admin.Refused("ins.found.adopt", AdoptIn{keyIn: keyIn{k}}, "", "INS-FOUND-OLD")
		p.admin.Refused("ins.found.ignore", ignoreIn{keyIn{k}, true}, "", "INS-FOUND-OLD")
		p.admin.Refused("ins.found.release", keyIn{k}, "", fault.NotFound().Code)
	}
}

func TestINS13_T08_Rights(t *testing.T) {
	p := busy(t)
	dev := p.As("Developer")
	for a, in := range map[string]any{"ins.found.adopt": AdoptIn{keyIn: keyIn{"x"}}, "ins.found.release": keyIn{"x"}, "ins.found.ignore": ignoreIn{keyIn{"x"}, true}, "ins.found.again": struct{}{}} {
		dev.Refused(a, in, "", "NO-PERMISSION")
	}
	if _, err := dev.Stream("ins.found.watch", FindIn{}).Recv(); err == nil || fault.From(err).Code != "NO-PERMISSION" {
		t.Error(err)
	}
}

func TestINS13_T09_FirstResults(t *testing.T) {
	p := busy(t)
	began := time.Now()
	look(t, p.admin.Stream("ins.found.watch", FindIn{}), func(v View) bool { return len(v.Items) > 0 })
	if d := time.Since(began); d > 3*time.Second {
		t.Errorf("%v", d)
	}
}

func TestINS13_T10_AdoptAndRelease(t *testing.T) {
	p := busy(t)
	before := tree(t, p.Home)
	s := p.admin.Stream("ins.found.watch", FindIn{})
	v := look(t, s, done)
	shop := v.named(projects, "shop")
	var out AdoptOut
	p.admin.Refused("ins.found.adopt", AdoptIn{keyIn{shop.Key}, []string{v.named(projects, "api").Key}}, "", "INVALID")
	p.admin.Do("ins.found.adopt", AdoptIn{keyIn{shop.Key}, shop.With}, "", &out)
	if out.Project == nil || len(out.Adopted) != 4 {
		t.Fatalf("%+v", out)
	}
	v = look(t, s, func(v View) bool { return v.item(shop.Key).Adopted })
	for _, k := range append([]string{shop.Key}, shop.With...) {
		if x := v.item(k); !x.Adopted || x.Project == nil || x.Project.ID != out.Project.ID {
			t.Errorf("%+v", x)
		}
	}
	var n, events int
	if err := p.DB().QueryRow(`SELECT count(*) FROM prj_projects`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d projects, %v", n, err)
	}
	if err := p.Volatile.Read().QueryRow(`SELECT count(*) FROM events WHERE name = 'resource.adopted' AND data LIKE '%"location"%' AND data LIKE ?`, "%"+out.Project.ID+"%").Scan(&events); err != nil || events != 4 {
		t.Errorf("%d events, %v", events, err)
	}
	f, _ := core.Use[Found](p.Kernel, "ins.found")
	if o, ok := f.Placed(services, "shop.service"); !ok || o.ID != out.Project.ID || o.Name != out.Project.Name {
		t.Error("other modules do not learn of it")
	}
	// A second time changes nothing.
	p.admin.Do("ins.found.adopt", AdoptIn{keyIn: keyIn{shop.Key}}, "", &out)
	if len(out.Adopted) != 0 {
		t.Errorf("%+v", out)
	}
	p.admin.Do("ins.found.release", keyIn{shop.Key}, "", nil)
	if _, ok := f.Placed(services, "shop.service"); ok {
		t.Error("the service is still marked")
	}
	v = look(t, s, func(v View) bool { return !v.item(shop.Key).Adopted })
	if x := v.item(shop.Key); x.Project != nil {
		t.Errorf("%+v", x)
	}
	if err := p.DB().QueryRow(`SELECT (SELECT count(*) FROM prj_projects) + (SELECT count(*) FROM ins_adopted)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d left, %v", n, err)
	}
	if tree(t, p.Home) != before {
		t.Error("files were changed")
	}
}

// A project that was here before is only linked, so releasing it leaves it.
func TestINS13_T10_ProjectOfBefore(t *testing.T) {
	p := busy(t)
	p.admin.Do("projects.import", map[string]any{"source": "folder", "dir": p.Home + "/home/api"}, "", nil)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	api := v.named(projects, "api")
	if api.Project == nil || api.Adopted {
		t.Fatalf("%+v", api)
	}
	stack := v.named(containers, "api")
	var out AdoptOut
	p.admin.Do("ins.found.adopt", AdoptIn{keyIn: keyIn{stack.Key}}, "", &out)
	if out.Project == nil || out.Project.ID != api.Project.ID {
		t.Fatalf("%+v", out)
	}
	p.admin.Do("ins.found.adopt", AdoptIn{keyIn: keyIn{api.Key}}, "", nil)
	p.admin.Do("ins.found.release", keyIn{api.Key}, "", nil)
	n := 0
	if err := p.DB().QueryRow(`SELECT count(*) FROM prj_projects`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}
	// Without its project no reference stays.
	p.admin.Do("ins.found.adopt", AdoptIn{keyIn: keyIn{stack.Key}}, "", nil)
	p.admin.Do("projects.forget", map[string]string{"project": api.Project.ID}, "", nil)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if err := p.DB().QueryRow(`SELECT count(*) FROM ins_adopted`).Scan(&n); err != nil || n == 0 {
			break
		} else if time.Now().After(end) {
			t.Fatal("a reference to a deleted project stayed")
		}
	}
}

func TestINS13_KindsAndMissing(t *testing.T) {
	p := busy(t)
	v := look(t, p.admin.Stream("ins.found.watch", FindIn{Kinds: []string{projects}}), done)
	for _, x := range v.Items {
		if x.Kind != projects {
			t.Errorf("%+v", x)
		}
		for _, k := range x.With {
			if v.item(k) == nil {
				t.Error("leads to something that is not shown")
			}
		}
	}
	// A source that does not answer as expected takes nothing from the others.
	p.answer("services.list", `{"services":"broken"}`)
	p.admin.Do("ins.found.again", struct{}{}, "", nil)
	v = look(t, p.admin.Stream("ins.found.watch", FindIn{}), done)
	if len(v.Missing) != 1 || v.Missing[0].Kind != services || v.named(projects, "shop").Key == "" {
		t.Errorf("%+v", v.Missing)
	}
}

func TestINS13_HostileText(t *testing.T) {
	bad := "evil\n\u202e\x1b[31m<script>" + strings.Repeat("x", 9000)
	f := facts{kinds: allKinds,
		projects:   []scan.Project{{Dir: safefs.Name("/srv/" + bad), Name: bad, Evidence: nil}, {Dir: "/srv/\xff", Name: "b"}},
		containers: []containerFact{{Engine: "docker", Name: bad, Project: bad, Folder: bad, Image: bad}, {Engine: "docker", Name: "c", Folder: "/../../etc"}},
		web:        []webFact{{Kind: bad, Sites: []siteFact{{File: bad, Names: []string{bad}, Targets: []string{"://", ":0", "[::", "a:99999", bad, "/"}}, {}}}},
		services:   []serviceFact{{Unit: bad, Name: bad, Group: "mine", State: "running"}},
		databases:  []databaseFact{{ID: bad, Name: bad, Where: "file", Path: bad}},
		tasks:      []scan.Task{{File: bad, Program: "", When: bad}},
	}
	v := join(f)
	if len(v.Items) < 8 {
		t.Errorf("%d", len(v.Items))
	}
	for _, x := range v.Items {
		if len(x.Key) > 3*keyMax || x.Evidence == nil || x.With == nil || x.Ports == nil {
			t.Errorf("%.80q", x.Key)
		}
		for _, s := range []string{x.Name, x.Place, x.About} {
			if strings.ContainsAny(s, "\n\u202e\x1b") || len([]rune(s)) > 201 {
				t.Errorf("%.60q", s)
			}
		}
	}
}

func TestINS13_SessionEnd(t *testing.T) {
	p := busy(t)
	p.wait()
	p.admin.Stream("ins.found.watch", FindIn{})
	for end := time.Now().Add(10 * time.Second); p.m.find.count() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no search began")
		}
	}
	p.admin.SignOut()
	for end := time.Now().Add(5 * time.Second); p.m.find.count() > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the search goes on after the session")
		}
	}
}

func (f *finder) count() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.scans {
		n += len(l)
	}
	return n
}
