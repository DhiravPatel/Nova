package run

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const prj = "nvruntest1"

// python is one of this machine that can make environments.
func python(t *testing.T, m *Module) string {
	t.Helper()
	for _, i := range m.Store.List(context.Background()) {
		if i.Lang == "python" {
			return i.Version
		}
	}
	t.Skip("no Python with environments on this machine")
	return ""
}

func real(t *testing.T, dir string) string {
	p, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRUN04_T01_T08_MadeUsedAndMadeAnew(t *testing.T) {
	m, dir := module(t), real(t, t.TempDir())
	v := python(t, m)
	put(t, dir, map[string]string{"pyproject.toml": "[project]\nname='x'\n"})
	in := DepsIn{Project: prj, Dir: safefs.Name(dir), Runtime: v, Place: Inside}
	d := open(t, dir)
	n := m.Needs(context.Background(), d, DirIn{Project: prj, Place: Inside})
	if n.Env == nil || n.Env.State != EnvNone {
		t.Fatalf("%+v", n.Env)
	}
	steps := []string{}
	e, err := m.MakeEnv(context.Background(), in, func(s Step) { steps = append(steps, s.Step) })
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if e.State != EnvOK || e.Path != dir+"/.venv" || e.Bin != dir+"/.venv/bin" || e.Yours || !slices.Equal(steps, []string{"environment"}) {
		t.Fatalf("%+v %v", e, steps)
	}
	if b, _ := os.ReadFile(dir + "/.venv/.gitignore"); string(b) != "*\n" {
		t.Errorf("%q", b)
	}
	if out, err := exec.Command(dir+"/.venv/bin/pip", "--version").CombinedOutput(); err != nil || !strings.Contains(string(out), dir+"/.venv") {
		t.Errorf("%s %v", out, err)
	}
	// It stays as it is, until it is asked for.
	put(t, dir, map[string]string{".venv/mark": "x"})
	if _, err = m.MakeEnv(context.Background(), in, func(Step) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/.venv/mark"); err != nil {
		t.Error("made anew without a reason")
	}
	in.Fresh = true
	if _, err = m.MakeEnv(context.Background(), in, func(Step) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/.venv/mark"); err == nil {
		t.Error("the earlier one is still there")
	}
	l, _ := os.ReadDir(dir)
	if len(l) != 2 {
		t.Errorf("something was left: %v", l)
	}
	if o, err := m.RemoveEnv(DirIn{Dir: in.Dir, Project: prj}); err != nil || o.Freed == 0 {
		t.Fatal(o, err)
	}
	if _, err := m.RemoveEnv(DirIn{Dir: in.Dir, Project: prj}); code(err) != "NOT-FOUND" {
		t.Error(err)
	}
}

func TestRUN04_CentralFolder(t *testing.T) {
	m, dir := module(t), real(t, t.TempDir())
	v := python(t, m)
	put(t, dir, map[string]string{"requirements.txt": "", ".git/info/exclude": "# mine"})
	in := DepsIn{Project: prj, Dir: safefs.Name(dir), Runtime: v, Place: Central}
	e, err := m.MakeEnv(context.Background(), in, func(Step) {})
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if to, _ := os.Readlink(dir + "/.venv"); to != m.central(prj) || e.Place != Central || e.State != EnvOK {
		t.Fatalf("%s %+v", to, e)
	}
	if b, _ := os.ReadFile(dir + "/.git/info/exclude"); string(b) != "# mine\n/.venv\n" {
		t.Errorf("%q", b)
	}
	if out, err := exec.Command(dir+"/.venv/bin/python", "-c", "import sys; print(sys.prefix)").Output(); err != nil || !strings.Contains(string(out), prj) {
		t.Error(string(out), err)
	}
	if x := m.EnvOf(open(t, dir), prj, Central, "", v); x.State != EnvOK || x.Yours || x.Place != Central {
		t.Errorf("%+v", x)
	}
	// Back into the project: the central one goes.
	in.Place = Inside
	if e, err = m.MakeEnv(context.Background(), in, func(Step) {}); err != nil || e.Place != Inside || e.State != EnvOK {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := os.Lstat(m.central(prj)); err == nil {
		t.Error("the central one is still there")
	}
	in.Place = "elsewhere"
	if _, err = m.MakeEnv(context.Background(), in, func(Step) {}); code(err) != "INVALID" { // RUN-04-T05
		t.Error(err)
	}
}

func TestRUN04_T02_T03_T04_BrokenForeignAndYours(t *testing.T) {
	m := module(t)
	env := func(name, home, version, path string) map[string]string {
		return map[string]string{name + "/pyvenv.cfg": "home = " + home + "\nversion = " + version + "\n", name + "/bin/activate": "VIRTUAL_ENV='" + path + "'\nexport VIRTUAL_ENV\n"}
	}
	of := func(dir string) Env { return m.EnvOf(open(t, dir), prj, Inside, "/opt/py/3.14.11/bin", "3.14.11") }
	good := real(t, t.TempDir())
	put(t, good, map[string]string{"py/bin/python3.14": "#!/bin/sh\n"})

	// RUN-04-T02: the version is gone.
	dir := real(t, t.TempDir())
	put(t, dir, env(".venv", "/gone/bin", "3.14.11", dir+"/.venv"))
	_ = os.Symlink("/gone/bin/python3", dir+"/.venv/bin/python")
	e := of(dir)
	if e.State != EnvBroken || e.Bin != "" {
		t.Errorf("%+v", e)
	}
	f := fault.From(envFault(e))
	if f.Code != "RUN-04-E1" || f.Message != "This environment points to a version that was removed." {
		t.Errorf("%+v", f)
	}
	// RUN-04-T04: copied from another machine.
	dir = real(t, t.TempDir())
	put(t, dir, env(".venv", "/opt/py/3.14.11/bin", "3.14.11", "/home/other/x/.venv"))
	put(t, dir, map[string]string{".venv/bin/python": "x"})
	if e = of(dir); e.State != EnvForeign {
		t.Errorf("%+v", e)
	}
	put(t, dir, map[string]string{"requirements.txt": ""})
	// A list whose environment cannot be used counts as not installed.
	python(t, m)
	if n := m.Needs(context.Background(), open(t, dir), DirIn{Project: prj}); n.Sets[0].State != "missing" {
		t.Errorf("%+v", n.Sets)
	}
	// RUN-04-T03: one of the person, under another name.
	dir = real(t, t.TempDir())
	put(t, dir, env("myenv", "/opt/py/3.13.1/bin", "3.13.1", dir+"/myenv"))
	_ = os.Symlink(good+"/py/bin/python3.14", dir+"/myenv/bin/python")
	_ = os.MkdirAll(dir+"/myenv/lib/python3.14", 0o755)
	if e = of(dir); !e.Yours || e.Name != "myenv" || e.State != EnvOther || e.Bin != dir+"/myenv/bin" {
		t.Errorf("%+v", e)
	}
	if _, err := m.RemoveEnv(DirIn{Dir: safefs.Name(dir), Project: prj}); code(err) != "RUN-ENV-YOURS" {
		t.Error(err)
	}
	// An update of the system has replaced the version behind the same name.
	_ = os.RemoveAll(dir + "/myenv/lib")
	if e = of(dir); e.State != EnvBroken {
		t.Errorf("%+v", e)
	}
	// Another folder with this name is never touched.
	dir = real(t, t.TempDir())
	put(t, dir, map[string]string{".venv/thesis.txt": "x"})
	v := python(t, m)
	if _, err := m.MakeEnv(context.Background(), DepsIn{Project: prj, Dir: safefs.Name(dir), Runtime: v, Fresh: true}, func(Step) {}); code(err) != "RUN-NAME-TAKEN" {
		t.Error(err)
	}
	if _, err := os.Stat(dir + "/.venv/thesis.txt"); err != nil {
		t.Error("a file of the person is gone")
	}
}

func npmHere(t *testing.T, m *Module) string {
	t.Helper()
	for _, i := range m.Store.List(context.Background()) {
		if i.Lang == "node" {
			return i.Version
		}
	}
	t.Skip("no Node.js on this machine")
	return ""
}

func TestCheck_ProjectsOwn(t *testing.T) {
	m := module(t)
	v := npmHere(t, m)
	run := func(files map[string]string) CheckOut {
		dir := real(t, t.TempDir())
		put(t, dir, files)
		o, err := m.Check(context.Background(), CheckIn{Project: prj, Dir: safefs.Name(dir), Use: map[string]string{"node": v}}, func(Step) {})
		if err != nil {
			t.Fatalf("%+v", fault.From(err))
		}
		return o
	}
	if o := run(map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`}); !o.None || !o.OK {
		t.Errorf("%+v", o)
	}
	if o := run(map[string]string{"package.json": `{"scripts":{"test":"exit 1","check":"echo fine"}}`}); o.None || !o.OK || o.Command != "npm run check" || !strings.Contains(o.Output, "fine") || o.Ms == 0 {
		t.Errorf("%+v", o)
	}
	if o := run(map[string]string{"package.json": `{"scripts":{"test":"echo one; echo two >&2; exit 3"}}`}); o.OK || !strings.Contains(o.Output, "one") || !strings.Contains(o.Output, "two") {
		t.Errorf("%+v", o)
	}
	if o := run(map[string]string{"main.py": ""}); !o.None {
		t.Errorf("%+v", o)
	}
}

// shop is a stand-in for the registry of npm: a depends on b.
func shop(t *testing.T) string {
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		deps := map[string]map[string]map[string]string{
			"a": {"1.0.0": {"b": "1.0.0"}, "1.1.0": {"b": "1.0.0"}, "2.0.0": {"b": "^1.2.0"}},
			"b": {"1.0.0": {}, "1.2.0": {}, "1.3.0": {}},
			"c": {"1.0.0": {}, "1.0.5": {}, "1.1.0": {}},
		}[name]
		if deps == nil {
			http.NotFound(w, r)
			return
		}
		vs := map[string]any{}
		latest := ""
		for v, d := range deps {
			vs[v] = map[string]any{"name": name, "version": v, "dependencies": d, "dist": map[string]string{"tarball": s.URL + "/" + name + "/-/" + name + "-" + v + ".tgz", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))}}
			latest = max(latest, v)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": name, "dist-tags": map[string]string{"latest": latest}, "versions": vs, "modified": time.Now().Format(time.RFC3339)})
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestRUN08_UpgradeAndRelock(t *testing.T) {
	m := module(t)
	v := npmHere(t, m)
	dir := real(t, t.TempDir())
	pj := `{"name":"x","version":"1.0.0","dependencies":{"a":"^1.0.0","c":"1.0.0"}}`
	put(t, dir, map[string]string{"package.json": pj, ".npmrc": "registry=" + shop(t) + "\n"})
	in := DepsIn{Project: prj, Dir: safefs.Name(dir), Manager: "npm", Runtime: v}
	lock := func() lockFile {
		l, _, err := readLock(open(t, dir))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if err := m.Relock(context.Background(), in, func(Step) {}); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if l := lock(); l.Packages["node_modules/a"].Version != "1.1.0" || l.Packages["node_modules/b"].Version != "1.0.0" {
		t.Fatalf("%+v", l)
	}
	if _, err := os.Stat(dir + "/node_modules"); err == nil {
		t.Error("packages were installed")
	}
	before, _ := os.ReadFile(dir + "/package-lock.json")
	// A direct one: exactly the smallest corrected version.
	up := UpgradeIn{Project: prj, Dir: in.Dir, Manager: "npm", Runtime: v, Package: "c", From: "1.0.0", To: "1.0.5", Direct: true}
	o, err := m.Upgrade(context.Background(), up)
	if err != nil || len(o.Files) != 2 || o.Files[0].Path != "package.json" || !slices.Contains(o.Changes, Change{"c", "1.0.0", "1.0.5"}) {
		t.Fatalf("%+v %v", o, err)
	}
	// One that another brings along, which has to move itself.
	up = UpgradeIn{Project: prj, Dir: in.Dir, Manager: "npm", Runtime: v, Package: "b", From: "1.0.0", To: "1.2.0", Through: []string{"a"}}
	if o, err = m.Upgrade(context.Background(), up); err != nil || !slices.Equal(o.Parents, []string{"a"}) || !slices.Contains(o.Changes, Change{"a", "1.1.0", "2.0.0"}) {
		t.Fatalf("%+v %v", o, err)
	}
	// No way at all.
	up.Package, up.From, up.To, up.Through = "a", "1.1.0", "9.0.0", nil
	if _, err = m.Upgrade(context.Background(), up); code(err) != "RUN-NO-UPGRADE" {
		t.Fatal(err)
	}
	for _, bad := range []string{"--global", "a b", "../x", "file:x"} {
		up.Package = bad
		if _, err = m.Upgrade(context.Background(), up); code(err) != "INVALID" {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if b, _ := os.ReadFile(dir + "/package-lock.json"); string(b) != string(before) {
		t.Error("the project was changed")
	}
	if b, _ := os.ReadFile(dir + "/package.json"); string(b) != pj {
		t.Error("the project was changed")
	}
	// Marks of a conflict in the lock file.
	half := strings.Replace(string(before), `"version": "1.1.0"`, "<<<<<<< ours\n      \"version\": \"1.1.0\"\n=======\n      \"version\": \"1.0.0\"\n>>>>>>> theirs", 1)
	half = strings.Replace(half, "theirs,", "theirs", 1)
	put(t, dir, map[string]string{"package-lock.json": half})
	if err := m.Relock(context.Background(), in, func(Step) {}); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if l := lock(); l.Packages["node_modules/b"].Version != "1.0.0" {
		t.Fatalf("%+v", l)
	}
	in.Manager = "yarn"
	if err := m.Relock(context.Background(), in, func(Step) {}); code(err) != "RUN-NO-RELOCK" {
		t.Error(err)
	}
}

func TestRUN08_UpgradePip(t *testing.T) {
	dir := real(t, t.TempDir())
	put(t, dir, map[string]string{"requirements.txt": "# list\nJinja2==2.11.2 ; python_version > '3'\r\nflask[async] == 1.0  # why\n"})
	m := module(t)
	up := UpgradeIn{Project: prj, Dir: safefs.Name(dir), Manager: "pip", Package: "jinja2", From: "2.11.2", To: "2.11.3"}
	o, err := m.Upgrade(context.Background(), up)
	if err != nil || o.Files[0].Text != "# list\nJinja2==2.11.3 ; python_version > '3'\r\nflask[async] == 1.0  # why\n" {
		t.Fatalf("%+v %v", o, err)
	}
	up.Package, up.From, up.To = "flask", "1.0", "1.0.1"
	if o, err = m.Upgrade(context.Background(), up); err != nil || !strings.Contains(o.Files[0].Text, "flask[async] == 1.0.1  # why") {
		t.Fatalf("%+v %v", o, err)
	}
	up.From = "9"
	if _, err = m.Upgrade(context.Background(), up); code(err) != "RUN-NO-UPGRADE" {
		t.Fatal(err)
	}
	put(t, dir, map[string]string{"requirements.txt": "flask==1.0 \\\n  --hash=sha256:aa\n"})
	up.From = "1.0"
	if _, err = m.Upgrade(context.Background(), up); code(err) != "RUN-NO-UPGRADE" {
		t.Fatal(err)
	}
}
