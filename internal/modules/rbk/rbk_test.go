package rbk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nova-desktop/nova/internal/paths"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut"
	"github.com/nova-desktop/nova/internal/modules/rbk/form"
	"github.com/nova-desktop/nova/internal/modules/trm"
	autworker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	trmworker "github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// The test program is its own keeper, of shells and of work.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "keeper" {
		if keep.Run(context.Background(), os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "part" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		if unit.Run(ctx, os.Args[2]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type M = map[string]any

type vault struct {
	mu sync.Mutex
	v  map[string]string
}

func (s *vault) Keep(_ context.Context, _, _, name, _, value string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprint("id-", name)
	s.v[id] = value
	return id, nil
}
func (s *vault) Kept(_ context.Context, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.v[id]; ok {
		return v, nil
	}
	return "", fault.NotFound()
}
func (s *vault) Drop(_ context.Context, id string) error { delete(s.v, id); return nil }

type where struct{ dir string }

func (w where) Folder(id string) string {
	if id == "p1" || id == "p2" {
		return filepath.Join(w.dir, id+" it's")
	}
	return ""
}

type bed struct {
	*coretest.Kit
	m     *Module
	vault *vault
	dir   string
}

func begin(t *testing.T) *bed { return beginIn(t, t.TempDir()) }

func beginIn(t *testing.T, dir string) *bed {
	t.Helper()
	// As people have it, so that the marks are there and nothing of this Mac is
	// read.
	home := filepath.Join(dir, "home")
	_ = os.MkdirAll(home, 0o700)
	short, err := os.MkdirTemp("/tmp", "rb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	t.Setenv("HOME", home)
	t.Setenv("NOVA_DEV_ROOT", short)
	key := paths.Dev(filepath.Join(dir, "core")).MasterKey()
	if err := errors.Join(os.MkdirAll(filepath.Dir(key), 0o700), os.WriteFile(key, []byte(strings.Repeat("k", 32)), 0o600)); err != nil {
		t.Fatal(err)
	}
	b := &bed{vault: &vault{v: map[string]string{}}, dir: dir}
	b.Kit = coretest.NewIn(t, filepath.Join(dir, "core"), trm.Register, aut.Register, func(k *core.Kernel) error {
		k.Provide("rbk.store", secretStore(b.vault))
		k.Provide("prj.where", where{dir})
		k.Provide("server.look", func() core.Data { return core.Data{"label": "production"} })
		reach := map[string]core.Reach{}
		for _, n := range []string{"list", "get", "suggest", "save", "remove", "return", "versions", "restore", "release", "fill", "run", "runs"} {
			reach["snippets."+n] = core.Reach{Mode: core.ReachItself}
		}
		k.Reaches(reach)
		if err := Register(k); err != nil {
			return err
		}
		x, _ := core.Use[starts](k, "rbk.start")
		b.m = x.m
		b.m.system = "ubuntu"
		return nil
	})
	trmworker.Register(b.Worker)
	exe, _ := os.Executable()
	w := &autworker.Module{Home: home, Self: exe, Crontab: "/nonexistent", Etc: filepath.Join(dir, "etc"), Copies: filepath.Join(dir, "state"),
		Units: &unit.Units{Root: filepath.Join(dir, "runs"), Program: []string{exe, "part"}, Plain: true}}
	w.Register(b.Worker)
	t.Cleanup(func() {
		for _, id := range w.Units.List("aut-") {
			_, _ = w.Units.Stop(context.Background(), id)
		}
		var l trm.ListOut
		if raw, err := b.As("Developer").Try("terminal.list", M{}, ""); err == nil && json.Unmarshal(raw, &l) == nil {
			for _, i := range l.Shells {
				_, _ = b.As("Developer").Try("terminal.end", M{"id": i.ID, "name": "x", "how": "now"}, "x")
			}
		}
	})
	return b
}

func draft(name, command string, blanks ...form.Blank) M {
	return M{"name": name, "purpose": "Tries it", "command": command, "blanks": blanks, "visible": "me"}
}

func and(m, more M) M {
	out := M{}
	for k, v := range m {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

func saved(t *testing.T, c coretest.Caller, d M) (s Snippet) {
	t.Helper()
	c.Do("snippets.save", d, "", &s)
	return s
}

func fill(c coretest.Caller, id string, values M) (f FillOut) {
	in := M{"id": id}
	if values != nil {
		in["values"] = values
	}
	c.Do("snippets.fill", in, "", &f)
	return f
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("waited in vain for " + what)
}

func runsOf(c coretest.Caller, id string) (l []Run) {
	c.Do("snippets.runs", M{"id": id}, "", &l)
	return l
}

// RBK-01-T01, T04, T08: saving, similar ones, and the way back, also after a
// restart.
func TestRBK01_T01_T08_SaveAndBack(t *testing.T) {
	dir := t.TempDir()
	b := beginIn(t, dir)
	dev := b.As("Developer")
	var g SuggestOut
	dev.Do("snippets.suggest", M{"command": "docker logs --tail 100 web"}, "", &g)
	if g.Name != "docker logs" || g.Command != "docker logs --tail {{number}} {{container}}" || g.Secret || g.Risk != "View" {
		t.Fatalf("%+v", g)
	}
	s := saved(t, dev, M{"name": g.Name, "purpose": "", "command": g.Command, "blanks": g.Blanks, "visible": "me"})
	if !s.Mine || s.Version != 1 || s.Risk != "View" || s.By != "Developer" {
		t.Fatalf("%+v", s)
	}
	dev.Do("snippets.suggest", M{"command": "docker logs --tail 20 db"}, "", &g)
	if len(g.Similar) != 1 || g.Similar[0].ID != s.ID {
		t.Fatalf("%+v", g.Similar)
	}
	s2 := saved(t, dev, M{"id": s.ID, "version": 1, "name": "Logs", "command": "docker rm {{container}}", "blanks": []M{{"name": "container", "kind": "container"}}, "visible": "team", "risk": "View"})
	if s2.Version != 2 || s2.Risk != "Destroy" {
		t.Fatalf("a risk was made smaller: %+v", s2)
	}
	dev.Refused("snippets.save", M{"id": s.ID, "version": 1, "name": "Logs", "command": "ls", "visible": "me"}, "", "RBK-CHANGED")
	dev.Do("snippets.remove", M{"id": s.ID}, "", nil)
	dev.Refused("snippets.get", M{"id": s.ID}, "", "NOT-FOUND")
	_ = b.Close()

	b = beginIn(t, dir)
	dev = b.As("Developer")
	var back Snippet
	dev.Do("snippets.return", M{"id": s.ID}, "", &back)
	dev.Do("snippets.restore", M{"id": s.ID, "version": 1}, "", &back)
	if back.Command != s.Command || back.Name != "docker logs" || back.Version != 3 || back.Visible != "team" {
		t.Fatalf("%+v", back)
	}
	var v []Version
	dev.Do("snippets.versions", M{"id": s.ID}, "", &v)
	if len(v) != 3 || v[0].Version != 3 || v[1].Name != "Logs" {
		t.Fatalf("%+v", v)
	}
}

// RBK-01-T02: a password never stays in a command; it moves when wished, and
// nobody finds it in a record.
func TestRBK01_T02_Secret(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	const pass = "Zk9-correct-horse-4711"
	b.PlantValue("password in a command", pass)
	in := draft("Dump", "mysql --password="+pass+" -e status")
	f := dev.Refused("snippets.save", in, "", "RBK-01-E1")
	if f.Data["moves"] != true || f.Message != "This command contains a password." || strings.Contains(fmt.Sprint(f.Data), pass) {
		t.Fatalf("%+v", f)
	}
	var g SuggestOut
	dev.Do("snippets.suggest", M{"command": "mysql --password=" + pass + " -e status"}, "", &g)
	if !g.Secret || strings.Contains(fmt.Sprint(g), pass) {
		t.Fatalf("%+v", g)
	}
	s := saved(t, dev, and(in, M{"keep": true}))
	if s.Command != "mysql --password={{secret}} -e status" || !slices.Equal(s.Kept, []string{"secret"}) || len(b.vault.v) != 1 {
		t.Fatalf("%+v %v", s, len(b.vault.v))
	}
	// Where NOVA cannot tell which part it is, the person decides.
	odd := draft("Hash", "openssl passwd -6 {{x}}", form.Blank{Name: "x", Kind: "number"})
	if f := dev.Refused("snippets.save", odd, "", "RBK-01-E1"); f.Data["moves"] != false {
		t.Fatal(f.Data)
	}
	saved(t, dev, and(odd, M{"harmless": true}))
	// It does not help against a secret that is clear.
	dev.Refused("snippets.save", and(in, M{"harmless": true}), "", "RBK-01-E1")
	b.NoLeaks()
}

// RBK-01-T03: it can be noted for which system it was written.
func TestRBK01_T03_Elsewhere(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	s := saved(t, dev, and(draft("Only here", "ls"), M{"system": "ubuntu"}))
	dev.Refused("snippets.save", and(draft("x", "ls"), M{"system": "plan9"}), "", "INVALID")
	b.m.system = "fedora"
	var l ListOut
	dev.Do("snippets.list", M{}, "", &l)
	if len(l.Snippets) != 0 || l.Hidden != 1 {
		t.Fatalf("%+v", l)
	}
	dev.Do("snippets.list", M{"elsewhere": true}, "", &l)
	if len(l.Snippets) != 1 || !l.Snippets[0].Elsewhere {
		t.Fatalf("%+v", l)
	}
	dev.Refused("snippets.run", M{"id": s.ID, "place": "background", "mark": fill(dev, s.ID, nil).Mark}, "", "RBK-SYSTEM")
}

// RBK-01-T05, T06 and RBK-02-T05, T06.
func TestRBK_Refusals(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	for name, d := range map[string]M{
		"no name": draft("", "ls"), "name": draft("a\nb", "ls"), "hidden": draft("a\u202eb", "ls"), "no command": draft("a", ""), "two lines": draft("a", "ls\nid"),
		"escape": draft("a", "ls \x1b]52;c;x\a"), "purpose": and(draft("a", "ls"), M{"purpose": "a\x00"}), "visible": and(draft("a", "ls"), M{"visible": "world"}),
		"project": and(draft("a", "ls"), M{"visible": "project"}), "kind": draft("a", "ls {{x}}", form.Blank{Name: "x", Kind: "magic"}),
		"unknown blank": draft("a", "ls {{x}}"), "unused": draft("a", "ls", form.Blank{Name: "x", Kind: "text"}), "program": draft("a", "{{x}} a", form.Blank{Name: "x", Kind: "text"}),
		"eval": draft("a", "sh -c {{x}}", form.Blank{Name: "x", Kind: "text"}), "risk": and(draft("a", "ls"), M{"risk": "none"}),
	} {
		t.Run(name, func(t *testing.T) { dev.Refused("snippets.save", d, "", "INVALID") })
	}
	b.As("Viewer").Refused("snippets.save", draft("a", "ls"), "", "NO-PERMISSION")
	b.As("Viewer").Refused("snippets.run", M{"id": "x"}, "", "NO-PERMISSION")
	s := saved(t, dev, draft("a", "echo {{x}}", form.Blank{Name: "x", Kind: "number"}))
	dev.Refused("snippets.run", M{"id": s.ID, "place": "moon", "mark": "x", "values": M{"x": "1"}}, "", "INVALID")
	dev.Refused("snippets.run", M{"id": s.ID, "place": "new", "mark": "x", "values": M{"x": "$(id)"}}, "", "INVALID")
	dev.Refused("snippets.run", M{"id": s.ID, "place": "new", "mark": "x", "values": M{"x": "1", "y": "1"}}, "", "INVALID")
	// What was not shown does not run.
	dev.Refused("snippets.run", M{"id": s.ID, "place": "new", "mark": "", "values": M{"x": "1"}}, "", "RBK-LOOK")
	m := fill(dev, s.ID, M{"x": "1"}).Mark
	dev.Refused("snippets.run", M{"id": s.ID, "place": "new", "mark": m, "values": M{"x": "2"}}, "", "RBK-LOOK")
	if f := fill(dev, s.ID, M{"x": "a"}); f.Error == nil || f.Mark != "" {
		t.Fatalf("%+v", f)
	}
	if n := len(runsOf(dev, s.ID)); n != 0 {
		t.Fatal(n)
	}
}

// Who sees what (PRM-05).
func TestRBK_Visibility(t *testing.T) {
	b := begin(t)
	dev, op := b.As("Developer"), b.As("Operator")
	in := func(id, project string, roles ...string) coretest.Caller {
		g := []core.Grant{}
		for _, r := range roles {
			g = append(g, core.Grant{ID: r, Role: r, Scope: core.Scope{Kind: core.ScopeProject, ID: project}})
		}
		return b.Person(core.Person{ID: id, Name: id, Account: coretest.Account, Grants: g})
	}
	p1, p2 := in("one", "p1", "Developer"), in("two", "p2", "Developer")
	me := saved(t, dev, draft("mine", "ls"))
	pr := saved(t, dev, and(draft("project", "ls"), M{"visible": "project", "project": "p1"}))
	team := saved(t, dev, and(draft("team", "ls"), M{"visible": "team"}))
	see := func(c coretest.Caller) string {
		var l ListOut
		c.Do("snippets.list", M{}, "", &l)
		n := []string{}
		for _, s := range l.Snippets {
			n = append(n, s.Name)
		}
		return strings.Join(n, " ")
	}
	for who, want := range map[string]string{see(dev): "mine project team", see(op): "project team", see(p1): "project", see(p2): ""} {
		if who != want {
			t.Errorf("%q, want %q", who, want)
		}
	}
	op.Refused("snippets.get", M{"id": me.ID}, "", "NOT-FOUND")
	p2.Refused("snippets.fill", M{"id": pr.ID}, "", "NOT-FOUND")
	p2.Refused("snippets.run", M{"id": pr.ID}, "", "NOT-FOUND")
	p2.Refused("snippets.return", M{"id": pr.ID}, "", "NOT-FOUND")
	op.Refused("snippets.save", and(draft("x", "id"), M{"id": team.ID, "visible": "team"}), "", "RBK-OWNER")
	op.Refused("snippets.remove", M{"id": team.ID}, "", "RBK-OWNER")
	op.Refused("snippets.restore", M{"id": team.ID, "version": 1}, "", "RBK-OWNER")
	p1.Refused("snippets.save", and(draft("x", "id"), M{"visible": "team"}), "", "INVALID")
	p1.Refused("snippets.save", and(draft("x", "id"), M{"visible": "project", "project": "p2"}), "", "INVALID")
	c := saved(t, op, and(draft("copy", "ls"), M{"from": team.ID}))
	if c.Origin != "team · Developer" {
		t.Error(c.Origin)
	}
	b.As("Administrator").Do("snippets.remove", M{"id": team.ID}, "", nil)
}

// RBK-02-T01, T02, T09 in a shell that is open: hostile values stay one piece
// of text, the result comes back, and the records name no value.
func TestRBK02_T01_T02_Current(t *testing.T) {
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skip("needs a shell with marks")
	}
	b := begin(t)
	dev := b.As("Developer")
	out := filepath.Join(b.dir, "out")
	var i keep.Info
	dev.Do("terminal.open", M{"shell": "/bin/zsh", "folder": b.dir, "cols": 80, "rows": 24}, "", &i)
	eventually(t, "the prompt", func() bool { dev.Do("terminal.list", M{}, "", nil); return marksOf(dev, i.ID) })
	s := saved(t, dev, draft("Write", "echo {{x}} > out", form.Blank{Name: "x", Kind: "text"}))
	hostile := `it's "$(touch ` + b.dir + `/bad)" ; touch ` + b.dir + `/bad #`
	f := fill(dev, s.ID, M{"x": hostile})
	if f.Notice == nil || f.Notice.Code != "RBK-02-E1" || !f.Production || f.Place != "current" || f.Snippet.Risk != "Change" {
		t.Fatalf("%+v", f)
	}
	var r RunOut
	dev.Do("snippets.run", M{"id": s.ID, "values": M{"x": hostile}, "mark": f.Mark, "place": "current", "shell": i.ID}, "", &r)
	eventually(t, "the result", func() bool { l := runsOf(dev, s.ID); return len(l) == 1 && l[0].State == Good })
	if g, _ := os.ReadFile(out); string(g) != hostile+"\n" {
		t.Fatalf("%q", g)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "bad")); err == nil {
		t.Fatal("a value became a command")
	}
	if f = fill(dev, s.ID, nil); f.Values["x"] != hostile {
		t.Fatalf("the last value is not offered: %+v", f.Values)
	}
	var all []byte
	eventually(t, "the record of the end", func() bool {
		rows, _ := b.Audit.Query(context.Background(), "ORDER BY seq")
		all, _ = json.Marshal(rows)
		return strings.Contains(string(all), "snippets.ended")
	})
	if strings.Contains(string(all), "touch") || !strings.Contains(string(all), "snippets.ended") || !strings.Contains(string(all), `"place":"current"`) {
		t.Fatalf("%s", all)
	}
	n := 0
	l, _, _ := b.Events.Since(context.Background(), 0, 500)
	for _, e := range l {
		if e.Name == "snippet.run" {
			n++
			if e.Data["result"] != Good || e.Data["place"] != "current" || e.Person != "Developer" {
				t.Errorf("%+v", e)
			}
		}
	}
	if n != 1 {
		t.Error(n)
	}
}

func marksOf(c coretest.Caller, id string) bool {
	var l trm.ListOut
	c.Do("terminal.list", M{}, "", &l)
	return slices.ContainsFunc(l.Shells, func(i keep.Info) bool { return i.ID == id && i.Marks && !i.Busy })
}

// A secret reaches a new shell and the background, and nothing else.
func TestRBK02_Secrets(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	const pass = "Zk9-correct-horse-4712"
	b.PlantValue("secret of a snippet", pass)
	s := saved(t, dev, and(draft("Send", "tool() { printf %s $2 | wc -c > got; }; tool --password "+pass), M{"keep": true}))
	f := fill(dev, s.ID, nil)
	if len(f.Secrets) != 0 || !strings.Contains(f.Filled.Line, "NOVA_IN_SECRET") || slices.Contains(f.Places, Current) {
		t.Fatalf("%+v", f)
	}
	dev.Refused("snippets.run", M{"id": s.ID, "mark": f.Mark, "place": "current", "shell": "x"}, "", "RBK-SECRET-PLACE")
	got := filepath.Join(b.dir, "got")
	want := fmt.Sprint(len(pass))
	read := func() string { g, _ := os.ReadFile(got); return strings.TrimSpace(string(g)) }
	dev.Do("snippets.run", M{"id": s.ID, "mark": f.Mark, "place": "new", "folder": b.dir}, "", nil)
	eventually(t, "the new shell", func() bool { return read() == want })
	os.Remove(got)
	var r RunOut
	dev.Do("snippets.run", M{"id": s.ID, "mark": f.Mark, "place": "background", "folder": b.dir}, "", &r)
	if j := b.WaitJob(r.Job.ID); j.Error != nil {
		t.Fatalf("%+v", j.Error)
	}
	if read() != want {
		t.Fatalf("%q", read())
	}
	// A colleague has to type their own, unless they may use secrets.
	team := saved(t, dev, and(draft("Team", "echo {{secret}}", form.Blank{Name: "secret", Kind: "secret"}), M{"visible": "team"}))
	if _, err := b.m.k.Records.Exec(context.Background(), `INSERT INTO rbk_secrets SELECT ?, blank, secret FROM rbk_secrets`, team.ID); err != nil {
		t.Fatal(err)
	}
	op := b.Person(core.Person{ID: "other", Name: "other", Account: coretest.Account, Grants: []core.Grant{
		{ID: "a", Permission: "runbooks.run", Scope: core.Scope{Kind: core.ScopeEverything}}, {ID: "b", Permission: "terminal.use", Scope: core.Scope{Kind: core.ScopeEverything}}}})
	f = fill(op, team.ID, nil)
	if !slices.Equal(f.Secrets, []string{"secret"}) {
		t.Fatalf("%+v", f.Secrets)
	}
	op.Refused("snippets.run", M{"id": team.ID, "mark": f.Mark, "place": "background"}, "", "INVALID")
	b.NoLeaks()
}

// RBK-02-T03: without the right to a terminal, a released snippet is a button,
// and every change takes the release away.
func TestRBK02_T03_Button(t *testing.T) {
	b := begin(t)
	dev, admin := b.As("Developer"), b.As("Administrator")
	runner := b.Person(core.Person{ID: "runner", Name: "runner", Account: coretest.Account,
		Grants: []core.Grant{{ID: "a", Permission: "runbooks.run", Scope: core.Scope{Kind: core.ScopeEverything}}}})
	d := and(draft("Button", "echo {{n}} && exit {{n}}", form.Blank{Name: "n", Kind: "number", Default: "0"}), M{"visible": "team"})
	s := saved(t, dev, d)
	f := fill(runner, s.ID, nil)
	if len(f.Places) != 0 {
		t.Fatalf("%+v", f.Places)
	}
	runner.Refused("snippets.run", M{"id": s.ID, "values": f.Values, "mark": f.Mark, "place": "background"}, "", "RBK-NOT-RELEASED")
	dev.Refused("snippets.release", M{"id": s.ID, "version": 1, "on": true}, "", "NO-PERMISSION")
	admin.Refused("snippets.release", M{"id": s.ID, "version": 9, "on": true}, "", "RBK-CHANGED")
	admin.Do("snippets.release", M{"id": s.ID, "version": 1, "on": true}, "", nil)
	f = fill(runner, s.ID, nil)
	if !slices.Equal(f.Places, []string{Background}) {
		t.Fatalf("%+v", f.Places)
	}
	for _, p := range []string{Current, New} {
		runner.Refused("snippets.run", M{"id": s.ID, "values": f.Values, "mark": f.Mark, "place": p}, "", "RBK-PLACE")
	}
	var r RunOut
	runner.Do("snippets.run", M{"id": s.ID, "values": f.Values, "mark": f.Mark, "place": "background"}, "", &r)
	if j := b.WaitJob(r.Job.ID); j.Error != nil {
		t.Fatalf("%+v", j.Error)
	}
	f = fill(runner, s.ID, M{"n": "3"})
	runner.Do("snippets.run", M{"id": s.ID, "values": M{"n": "3"}, "mark": f.Mark, "place": "background"}, "", &r)
	b.WaitJob(r.Job.ID)
	if l := runsOf(runner, s.ID); len(l) != 2 || l[0].State != Failed || l[0].Code != 3 || l[1].State != Good {
		t.Fatalf("%+v", l)
	}
	d["id"], d["command"] = s.ID, "id {{n}}"
	if s = saved(t, dev, d); s.Released {
		t.Fatal("a changed command is still released")
	}
	runner.Refused("snippets.run", M{"id": s.ID, "values": M{"n": "1"}, "mark": "x", "place": "background"}, "", "RBK-NOT-RELEASED")
	mine := saved(t, dev, draft("private", "ls"))
	admin.Refused("snippets.release", M{"id": mine.ID, "version": 1, "on": true}, "", "NOT-FOUND")
}

// The folder of a project comes from the server, and only if the person sees
// the project.
func TestRBK02_Project(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	s := saved(t, dev, draft("Files", "ls {{p}}", form.Blank{Name: "p", Kind: "project"}))
	if f := fill(dev, s.ID, M{"p": "p1"}); f.Filled == nil || !strings.HasPrefix(f.Filled.Line, "ls '/") || !strings.Contains(f.Filled.Line, `p1 it'"'"'s`) {
		t.Fatalf("%+v %+v", f.Filled, f.Error)
	}
	for _, v := range []string{"p9", "/etc", "$(id)"} {
		if f := fill(dev, s.ID, M{"p": v}); f.Error == nil {
			t.Error(v)
		}
	}
}

// RBK-01-T09, T10: profiles and schedules use snippets that ask nothing.
func TestRBK01_T10_Others(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	a := saved(t, dev, draft("Ready", "echo {{x}}", form.Blank{Name: "x", Kind: "text", Default: "a b"}))
	q := saved(t, dev, draft("Asks", "echo {{x}}", form.Blank{Name: "x", Kind: "text"}))
	var o aut.SourcesOut
	dev.Do("automation.sources", M{}, "", &o)
	if len(o.Snippets) != 1 || o.Snippets[0].ID != a.ID || o.Snippets[0].Command != "echo 'a b'" {
		t.Fatalf("%+v", o)
	}
	dev.Do("terminal.profile.save", M{"name": "With", "snippet": a.ID, "env": []M{}, "look": M{}}, "", nil)
	dev.Refused("terminal.profile.save", M{"name": "With", "snippet": q.ID, "env": []M{}, "look": M{}}, "", "RBK-BLANK")
}

// RBK-01-T07 and RBK-02-T07: with 2,000 snippets the form opens in less than
// 100 ms, and no more can be added.
func TestRBK01_T07_Most(t *testing.T) {
	b := begin(t)
	dev := b.As("Developer")
	s := saved(t, dev, draft("first", "ls"))
	if _, err := b.m.k.Records.Exec(context.Background(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1999)
		INSERT INTO rbk_snippets (id,owner,visible,project,name,body,version,changed_at) SELECT 'n'||i, owner, visible, project, 'n'||i, body, 1, changed_at FROM n, rbk_snippets WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	var l ListOut
	at := time.Now()
	dev.Do("snippets.list", M{}, "", &l)
	t.Log("list", time.Since(at))
	if len(l.Snippets) != 2000 {
		t.Fatal(len(l.Snippets))
	}
	at = time.Now()
	fill(dev, "n77", nil)
	if d := time.Since(at); d > 100*time.Millisecond {
		t.Error("the form took", d)
	}
	dev.Refused("snippets.save", draft("one more", "ls"), "", "RBK-FULL")
	saved(t, dev, and(draft("changed", "ls"), M{"id": s.ID}))
}
