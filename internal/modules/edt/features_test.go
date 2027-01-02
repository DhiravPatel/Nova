package edt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/edt/helpers"
	"github.com/nova-desktop/nova/internal/worker/edt/tasks"
	"github.com/nova-desktop/nova/internal/worker/edt/tools"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
)

type M = map[string]any

// world is one project at the folder dir.
type world struct {
	dir     Name
	trusted bool
}

func (w *world) ProjectOf(c *core.Ctx, id string, write bool) (run.Project, error) {
	if id != "shop" {
		return run.Project{}, fault.NotFound()
	}
	return run.Project{ID: "shop", Name: "Shop", Dir: w.dir, Trusted: w.trusted, Account: coretest.Account}, nil
}
func (w *world) ByFolder(c *core.Ctx, dir Name) (run.Project, bool) { return run.Project{}, false }
func (w *world) OfAccount(context.Context, string) ([]run.Project, error) {
	return nil, nil
}
func (w *world) Of(p string) (core.Object, bool) {
	return core.Object{Kind: "project", ID: "shop"}, p == string(w.dir) || strings.HasPrefix(p, string(w.dir)+"/")
}

func start(t *testing.T, worker ...func(*ops.Registry)) (*coretest.Kit, *world) {
	t.Helper()
	w := &world{}
	d, _ := filepath.EvalSymlinks(t.TempDir())
	w.dir = Name(d)
	t.Setenv("XDG_STATE_HOME", filepath.Join(d, "..", "state"))
	dir := t.TempDir()
	master(t, dir)
	k := coretest.NewIn(t, dir, Register)
	if worker == nil {
		worker = append(worker, edt.Register)
	}
	for _, r := range worker {
		r(k.Worker)
	}
	k.Provide("run.projects", run.Projects(w))
	k.Provide("prj.where", w)
	return k, w
}

func TestEDT04_T01_T11_ReplaceIsRecordedAndUndone(t *testing.T) {
	k, w := start(t)
	dev := k.As("Developer")
	f := filepath.Join(string(w.dir), "a.txt")
	_ = os.WriteFile(f, []byte("hunter2 here\n"), 0o644)
	s := dev.Stream("editor.search", M{"path": w.dir, "text": "hunter2"})
	var hit struct{ Files []edt.HitFile }
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		n := hit
		n.Files = nil
		_ = json.Unmarshal(m.Message, &n)
		hit.Files = append(hit.Files, n.Files...)
	}
	if len(hit.Files) != 1 {
		t.Fatalf("%+v", hit)
	}
	in := M{"path": w.dir, "text": "hunter2", "with": "hidden9", "files": []M{{"path": "a.txt", "version": hit.Files[0].Version, "hits": 1}}}
	k.As("Operator").Refused("editor.replace", in, "", "NO-PERMISSION")
	told := make(chan core.Event, 2)
	k.On("project.replaced", func(_ context.Context, e core.Event) { told <- e })
	var out edt.Replaced
	dev.Do("editor.replace", in, "", &out)
	if b, _ := os.ReadFile(f); string(b) != "hidden9 here\n" || len(out.Files) != 1 {
		t.Fatalf("%q %+v", b, out)
	}
	if e := <-told; e.Object.ID != "shop" || e.Person != "Developer" {
		t.Fatalf("%+v", e)
	}
	dev.Do("editor.replace.undo", M{"path": w.dir, "id": out.Point}, "", &out)
	if b, _ := os.ReadFile(f); string(b) != "hunter2 here\n" {
		t.Fatalf("%q", b)
	}
	rows, _ := k.Audit.Query(context.Background(), "ORDER BY seq")
	all, _ := json.Marshal(rows)
	if strings.Contains(string(all), "hunter2") || strings.Contains(string(all), "hidden9") || !strings.Contains(string(all), "editor.replace.undo") {
		t.Fatalf("%s", all)
	}
}

func TestEDT06_TrustComesFirst(t *testing.T) {
	k, w := start(t)
	tools.Register(k.Worker)
	helpers.Register(k.Worker)
	dev := k.As("Developer")
	refused := func(why string) {
		t.Helper()
		dev.Refused("editor.format", M{"path": w.dir, "file": "a.ts", "text": "x"}, "", why)
		dev.Refused("editor.check", M{"path": w.dir}, "", why)
		if _, err := dev.Stream("editor.help", M{"path": w.dir, "kind": "typescript"}).Recv(); code(err) != why {
			t.Fatal(err)
		}
	}
	refused("EDT-NOT-TRUSTED")
	dev.Refused("editor.trust", M{"path": w.dir, "trusted": true}, "", "EDT-IN-PROJECT")
	w.trusted = true
	var x Place
	if dev.Do("editor.place", M{"path": w.dir.Join("src")}, "", &x); x.Project != "shop" || !x.Trusted {
		t.Fatalf("%+v", x)
	}

	// A folder outside of projects: each person decides, and the server may forbid it.
	d, _ := filepath.EvalSymlinks(t.TempDir())
	out := Name(d)
	dev.Refused("editor.check", M{"path": out}, "", "EDT-NOT-TRUSTED")
	k.As("Viewer").Refused("editor.trust", M{"path": out, "trusted": true}, "", "NO-PERMISSION")
	dev.Refused("editor.trust", M{"path": out.Join("gone"), "trusted": true}, "", "FIL-GONE")
	dev.Do("editor.trust", M{"path": out, "trusted": true}, "", &x)
	if !x.Trusted {
		t.Fatal(x)
	}
	dev.Do("editor.check", M{"path": out}, "", nil)
	k.As("Owner").Refused("editor.check", M{"path": out}, "", "EDT-NOT-TRUSTED")
	if _, err := k.Settings.Set(k.System(t.Context(), "settings.set", "SET-01"), "", "", setTrust, "never"); err != nil {
		t.Fatal(err)
	}
	dev.Refused("editor.check", M{"path": out}, "", "EDT-NOT-TRUSTED")
}

func TestEDT06_T04_WhoIsAskedFirst(t *testing.T) {
	k, _ := start(t)
	m := &module{k: k.Kernel}
	for _, c := range []struct {
		set, start string
		mb         int
		want       string
	}{{"auto", "", 1968, "ask"}, {"auto", "", 8000, "start"}, {"always", "", 1000, "start"}, {"ask", "", 9000, "ask"}, {"never", "", 9000, "never"}, {"never", "always", 1000, "start"}, {"always", "never", 9000, "never"}} {
		if _, err := k.Settings.Set(k.System(t.Context(), "settings.set", "SET-01"), "", "", setHelpers, c.set); err != nil {
			t.Fatal(err)
		}
		if got, _ := m.asks(Place{Start: c.start}, c.mb); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	k.Provide("set.low-memory", func() bool { return true })
	if got, why := m.asks(Place{}, 9000); got != "never" || why != "low-memory" {
		t.Error(got, why)
	}
	dev := k.As("Developer")
	for _, in := range []M{{"kind": "rust"}, {"kind": "../x"}, {"kind": ""}} {
		if _, err := dev.Try("editor.helper.install", in, ""); err == nil {
			t.Error(in)
		}
	}
}

// fakeTasks answers as the worker does.
func fakeTasks(k *coretest.Kit, list []tasks.Task, news ...tasks.News) (started *atomic.Pointer[tasks.StartIn], stopped *atomic.Bool) {
	started, stopped = new(atomic.Pointer[tasks.StartIn]), new(atomic.Bool)
	ops.Handle(k.Worker, "task.find", func(*ops.Call, tasks.DirIn) (tasks.FindOut, error) { return tasks.FindOut{Tasks: list}, nil })
	ops.Handle(k.Worker, "task.states", func(*ops.Call, tasks.ProjectIn) ([]tasks.State, error) { return []tasks.State{}, nil })
	ops.Handle(k.Worker, "task.start", func(_ *ops.Call, in tasks.StartIn) (tasks.State, error) {
		started.Store(&in)
		return tasks.State{Phase: "running"}, nil
	})
	ops.Handle(k.Worker, "task.stop", func(*ops.Call, tasks.Ref) (tasks.State, error) {
		stopped.Store(true)
		return tasks.State{Phase: "ended", Reason: "stop"}, nil
	})
	ops.Stream(k.Worker, "task.follow", func(c *ops.Call, _ tasks.FollowIn, s *rpc.Stream) error {
		for _, n := range news {
			_ = s.Send(n)
		}
		if len(news) == 0 || news[len(news)-1].State.Running() {
			<-c.Done()
		}
		return nil
	})
	return started, stopped
}

func TestEDT18_TasksAsJobs(t *testing.T) {
	end := time.Now()
	list := []tasks.Task{{ID: "0123456789ab", Name: "test", Command: "npm run test", Dir: "api"}}
	failed := tasks.News{State: &tasks.State{Phase: "ended", Reason: "crash", Code: 1, StartedAt: end.Add(-12 * time.Second), EndedAt: &end}, Problems: []trouble.Problem{{Path: "a.ts", Line: 7, Severity: "error", Message: "no"}}}
	fine := tasks.News{State: &tasks.State{Phase: "ended", Reason: "exit", StartedAt: end.Add(-12 * time.Second), EndedAt: &end}}
	serves := tasks.News{State: &tasks.State{Phase: "running", Ports: []int{5173}}}
	for name, c := range map[string]struct {
		news         []tasks.News
		state, error string
	}{"fine": {[]tasks.News{fine}, "succeeded", ""}, "failed": {[]tasks.News{failed}, "failed", "EDT-18-E2"}, "server": {[]tasks.News{serves}, "succeeded", ""}} {
		t.Run(name, func(t *testing.T) {
			k, w := start(t)
			st, _ := fakeTasks(k, list, c.news...)
			told := make(chan core.Event, 1)
			k.On("project.task-finished", func(_ context.Context, e core.Event) { told <- e })
			dev := k.As("Developer")
			in := M{"project": "shop", "task": "0123456789ab"}
			dev.Refused("editor.task.start", in, "", "EDT-NOT-TRUSTED")
			k.As("Viewer").Refused("editor.task.start", in, "", "NO-PERMISSION")
			w.trusted = true
			dev.Refused("editor.task.start", M{"project": "shop", "task": "ffffffffffff"}, "", "EDT-NO-TASK")
			dev.Refused("editor.task.start", M{"project": "other", "task": "0123456789ab"}, "", "NOT-FOUND")
			var j core.JobInfo
			dev.Do("editor.task.start", in, "", &j)
			j = k.WaitJob(j.ID)
			if s := st.Load(); string(j.State) != c.state || s == nil || s.Command != "npm run test" || s.Sub != "api" || s.Dir != w.dir {
				t.Fatalf("%+v %+v", j, s)
			}
			if c.error != "" && (j.Error == nil || j.Error.Code != c.error || j.Error.Message != `The task "test" failed after 12 seconds.` || !strings.Contains(j.Error.Next, "a.ts, line 7")) {
				t.Fatalf("%+v", j.Error)
			}
			if name != "server" {
				if e := <-told; e.Data["task"] != "test" {
					t.Fatalf("%+v", e)
				}
			}
		})
	}
}

func TestEDT18_StopEndsTheTask(t *testing.T) {
	k, w := start(t)
	w.trusted = true
	_, stopped := fakeTasks(k, []tasks.Task{{ID: "0123456789ab", Name: "test", Command: "make test"}})
	dev := k.As("Developer")
	var j core.JobInfo
	dev.Do("editor.task.start", M{"project": "shop", "task": "0123456789ab"}, "", &j)
	dev.Do("jobs.stop", M{"id": j.ID}, "", nil)
	if k.WaitJob(j.ID); !stopped.Load() {
		t.Fatal("the task goes on without anybody who knows it")
	}
}

func TestEDT18_OwnTasks(t *testing.T) {
	k, w := start(t)
	w.trusted = true
	st, _ := fakeTasks(k, nil, tasks.News{State: &tasks.State{Phase: "ended", Reason: "exit"}})
	dev := k.As("Developer")
	for _, in := range []M{{"name": "", "command": "x"}, {"name": "a", "command": ""}, {"name": "a", "command": "x\ny"}, {"name": "a", "command": "x", "dir": "../y"}, {"name": "a\nb", "command": "x"}, {"name": strings.Repeat("a", 101), "command": "x"}, {"name": "a", "command": "x", "task": "nothing"}} {
		in["project"] = "shop"
		if _, err := dev.Try("editor.task.save", in, ""); err == nil {
			t.Error(in)
		}
	}
	var out TasksOut
	dev.Do("editor.task.save", M{"project": "shop", "name": "Seed", "command": "./seed.sh --all", "dir": "db/"}, "", &out)
	if len(out.Tasks) != 1 || out.Tasks[0].From != "own" || out.Tasks[0].Dir != "db" {
		t.Fatalf("%+v", out)
	}
	id := out.Tasks[0].ID
	dev.Do("editor.task.save", M{"project": "shop", "task": id, "name": "Seed it", "command": "./seed.sh"}, "", &out)
	var j core.JobInfo
	dev.Do("editor.task.start", M{"project": "shop", "task": id}, "", &j)
	k.WaitJob(j.ID)
	if s := st.Load(); s == nil || s.Command != "./seed.sh" || s.Name != "Seed it" {
		t.Fatalf("%+v", s)
	}
	dev.Do("editor.task.remove", M{"project": "shop", "task": id}, "", &out)
	if len(out.Tasks) != 0 {
		t.Fatalf("%+v", out)
	}
	dev.Refused("editor.task.remove", M{"project": "shop", "task": id}, "", "NOT-FOUND")
}

func TestEDT18_T02_MissingDependencies(t *testing.T) {
	for cmd, want := range map[string]bool{"npm run dev": true, "npx jest": true, "make": false, "python3 x.py": false} {
		if needs(tasks.Task{Command: cmd}, []string{"npm"}) != want {
			t.Error(cmd)
		}
	}
	if !needs(tasks.Task{Command: "pytest"}, []string{"uv"}) {
		t.Error("pytest")
	}
}

const conf = "/etc/nginx/sites-enabled/shop.conf"

// service plays the web server and the helper.
type service struct {
	sync.Mutex
	about    protapi.About
	version  string
	looks    []edt.Health
	reloads  int
	restored protapi.RestoreIn
	hosts    []string
}

func (x *service) play(k *coretest.Kit) {
	ops.Handle(k.Helper, protapi.OpRead, func(_ *ops.Call, in protapi.ReadIn) (*protapi.File, error) {
		x.Lock()
		defer x.Unlock()
		return &protapi.File{Path: in.Path, Version: x.version, Content: []byte("server {\n  listen 80;\n  server_name shop.example.org www.shop.example.org _;\n}\n"), About: x.about}, nil
	})
	ops.Handle(k.Helper, protapi.OpRestore, func(_ *ops.Call, in protapi.RestoreIn) (*protapi.Written, error) {
		x.Lock()
		defer x.Unlock()
		x.restored = in
		return &protapi.Written{Path: in.Path, Version: "v1", Kept: "k2"}, nil
	})
	ops.Handle(k.Helper, "svc.control", func(_ *ops.Call, in M) (M, error) {
		x.Lock()
		defer x.Unlock()
		if in["unit"] != "nginx.service" || in["action"] != "reload" {
			return nil, fault.New(400, "WRONG", "no", "no")
		}
		x.reloads++
		return M{}, nil
	})
	ops.Handle(k.Worker, "edit.health", func(_ *ops.Call, in edt.HealthIn) (edt.Health, error) {
		x.Lock()
		defer x.Unlock()
		x.hosts = in.Hosts
		h := x.looks[0]
		if len(x.looks) > 1 {
			x.looks = x.looks[1:]
		}
		return h, nil
	})
}

func TestEDT12_T03_TakeOverAndWatch(t *testing.T) {
	good := edt.Health{Active: "active", Ports: []int{80}, Answers: map[string]int{"http://shop.example.org": 200}}
	bad := edt.Health{Active: "active", Ports: []int{80}, Answers: map[string]int{"http://shop.example.org": 502}}
	in := M{"path": conf, "service": "nginx.service", "kept": "k1", "version": "v2", "watch": true}
	run := func(t *testing.T, x *service) (coretest.Caller, core.JobInfo, core.Event) {
		k, _ := start(t, func(*ops.Registry) {})
		old, steps := watchFor, watchSteps
		watchFor, watchSteps = 300*time.Millisecond, 10*time.Millisecond
		t.Cleanup(func() { watchFor, watchSteps = old, steps })
		x.version, x.about = "v2", protapi.About{Service: "nginx.service", Checker: "The web server"}
		x.play(k)
		// The File Manager brings this setting.
		if err := k.Setting(core.SettingDef{Key: "fil.versions-kept", Kind: core.Int, Default: 20, Min: 5, Max: 100}); err != nil {
			t.Fatal(err)
		}
		told := make(chan core.Event, 1)
		k.On("config.changed", func(_ context.Context, e core.Event) { told <- e })
		k.As("Developer").Refused("editor.config.take", in, "nginx", "NO-PERMISSION")
		admin := k.As("Administrator")
		admin.Refused("editor.config.take", in, "nginx", "IDENTITY")
		admin.Confirmed()
		var j core.JobInfo
		admin.Do("editor.config.take", in, "nginx", &j)
		return admin, k.WaitJob(j.ID), <-told
	}
	t.Run("fine", func(t *testing.T) {
		// One bad look may be the change itself.
		x := &service{looks: []edt.Health{good, bad, good}}
		_, j, e := run(t, x)
		x.Lock()
		defer x.Unlock()
		if j.State != "succeeded" || x.reloads != 1 || x.restored.Path != "" || e.Data["result"] != "taken" {
			t.Fatalf("%+v %+v", j, x)
		}
		if len(x.hosts) != 2 || x.hosts[0] != "shop.example.org" {
			t.Fatal(x.hosts)
		}
	})
	t.Run("harm", func(t *testing.T) {
		x := &service{looks: []edt.Health{good, bad}}
		_, j, e := run(t, x)
		x.Lock()
		defer x.Unlock()
		if j.Error == nil || j.Error.Code != "EDT-12-E2" || x.reloads != 2 || e.Data["result"] != "returned" {
			t.Fatalf("%+v %+v", j, x)
		}
		if x.restored.ID != "k1" || x.restored.Version != "v2" || x.restored.Path != conf {
			t.Fatalf("%+v", x.restored)
		}
	})
	t.Run("refused", func(t *testing.T) {
		x := &service{looks: []edt.Health{good}}
		admin, _, _ := run(t, x)
		for name, c := range map[string]struct {
			change func()
			in     M
			code   string
		}{
			"vital":   {func() { x.about.Special = "ssh" }, M{}, "EDT-VITAL"},
			"other":   {func() { x.about = protapi.About{Service: "apache2.service"} }, M{}, "INVALID"},
			"changed": {func() { x.version, x.about = "v9", protapi.About{Service: "nginx.service"} }, M{}, "EDT-CONFIG-CHANGED"},
			"hostile": {func() {}, M{"service": "nginx.service; id"}, "INVALID"},
		} {
			x.Lock()
			c.change()
			x.Unlock()
			y := M{}
			for k, v := range in {
				y[k] = v
			}
			for k, v := range c.in {
				y[k] = v
			}
			_, err := admin.Confirmed().Try("editor.config.take", y, strings.TrimSuffix(y["service"].(string), ".service"))
			if code(err) != c.code {
				t.Errorf("%s: %v", name, err)
			}
			x.Lock()
			x.version, x.about = "v2", protapi.About{Service: "nginx.service"}
			x.Unlock()
		}
	})
}

func TestEDT12_NamesOfSites(t *testing.T) {
	for text, want := range map[string]string{
		"server_name a.example b.example _ *.c.example ~^x;":               "a.example b.example",
		"<VirtualHost *:80>\n ServerName a.example:80\n serveralias b c\n": "a.example b c",
		"a.example, www.a.example {\n  root * /srv\n}\n":                   "a.example www.a.example",
		"server_name a/../b;": "",
	} {
		if got := strings.Join(hosts(text), " "); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestEDT15_Style(t *testing.T) {
	k, w := start(t)
	dev := k.As("Developer")
	var out StyleOut
	dev.Do("editor.style.save", M{"values": M{"keys": "modal", "fontSize": 16, "rulers": []int{80, 120}}}, "", &out)
	dev.Do("editor.style.save", M{"path": w.dir.Join("src"), "here": true, "values": M{"tabSize": 8}}, "", &out)
	if out.Mine["keys"] != "modal" || out.Here["tabSize"] != 8.0 || out.Root != w.dir {
		t.Fatalf("%+v", out)
	}
	out = StyleOut{}
	dev.Do("editor.style.save", M{"values": M{"fontSize": nil}}, "", &out) // T07
	if _, still := out.Mine["fontSize"]; still || len(out.Here) != 0 {
		t.Fatalf("%+v", out)
	}
	var other StyleOut
	k.As("Owner").Do("editor.style", M{"path": w.dir}, "", &other)
	if len(other.Mine)+len(other.Here) != 0 {
		t.Fatal("not of this person")
	}
	for _, v := range []M{{"keys": "emacs"}, {"fontSize": 7}, {"fontSize": 12.5}, {"fontSize": "12"}, {"font": "x;}body{"}, {"rulers": []int{0}}, {"rulers": 5}, {"wrap": "yes"}, {"nothing": 1}, {"tabSize": 17}, {"colours": "red"}} {
		dev.Refused("editor.style.save", M{"values": v}, "", "INVALID")
	}
	dev.Refused("editor.style.save", M{"here": true, "values": M{}}, "", "INVALID")
}

func TestEDT17_T01_T03_Desktop(t *testing.T) {
	k, w := start(t)
	k.Provide("ins.address", func(*core.Ctx) (string, int) { return "203.0.113.7", 2222 })
	var d Desktop
	k.As("Viewer").Do("editor.desktop", M{"path": w.dir}, "", &d)
	if d.Host != "203.0.113.7" || d.Port != 2222 || d.Account != coretest.Account || d.Name != "Shop" || d.Path != w.dir || d.SSH != "unknown" {
		t.Fatalf("%+v", d)
	}
}

func TestEDT07_ReadsTheLogOfARelease(t *testing.T) {
	k, w := start(t)
	var out tools.CheckOut
	k.As("Viewer").Do("editor.output.read", M{"path": w.dir, "lines": []string{"> build", "src/a.ts(3,7): error TS2304: Cannot find name 'x'.", strings.Repeat("x", 9000)}}, "", &out)
	if len(out.Problems) != 1 || out.Problems[0].Path != "src/a.ts" || out.Problems[0].Line != 3 || out.Problems[0].Code != "TS2304" {
		t.Fatalf("%+v", out)
	}
	k.As("Viewer").Refused("editor.output.read", M{"path": "x", "lines": []string{}}, "", "INVALID")
}
