package prj

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The test program is its own keeper and static server.
func TestMain(m *testing.M) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if len(os.Args) == 3 {
		var err error
		switch os.Args[1] {
		case "part":
			err = unit.Run(ctx, os.Args[2])
		case "static":
			p, _ := strconv.Atoi(os.Getenv("PORT"))
			err = Static(ctx, os.Args[2], p)
		default:
			os.Exit(m.Run())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func module(t *testing.T) *Module {
	exe, _ := os.Executable()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	m := &Module{Home: home, Self: exe, Units: &unit.Units{Root: t.TempDir(), Program: []string{exe, "part"}, Plain: true}}
	t.Cleanup(func() {
		for _, id := range m.Units.List("") {
			_, _ = m.Units.Stop(context.Background(), id)
		}
	})
	return m
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func detect(t *testing.T, m *Module, files map[string]string) Detection {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, files)
	d, err := m.Detect(context.Background(), safefs.Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPRJ05_T01_Kinds(t *testing.T) {
	m := module(t)
	for name, c := range map[string]struct {
		files map[string]string
		fw    string
		cmd   string
	}{
		"next":    {map[string]string{"package.json": `{"scripts":{"dev":"next dev"},"dependencies":{"next":"16"}}`, "next.config.ts": ""}, "nextjs", `npm run dev -- --hostname 127.0.0.1 --port "$PORT"`},
		"vite":    {map[string]string{"package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"8"}}`, "vite.config.ts": "", "index.html": ""}, "vite", `npm run dev -- --host 127.0.0.1 --port "$PORT" --strictPort`},
		"express": {map[string]string{"package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"express":"5","pg":"8"}}`, "server.js": "app.listen(3000)"}, "express", "npm run start"},
		"entry":   {map[string]string{"package.json": `{"main":"server.js"}`, "server.js": "http.createServer().listen(1)"}, "node", "node 'server.js'"},
		"fastapi": {map[string]string{"requirements.txt": "fastapi==1\n", "main.py": "api = FastAPI()\n"}, "fastapi", `.venv/bin/python -m uvicorn main:api --reload --host "$HOST" --port "$PORT"`},
		"django":  {map[string]string{"requirements.txt": "Django==5\n", "manage.py": "import django"}, "django", `.venv/bin/python manage.py runserver "$HOST:$PORT"`},
		"static":  {map[string]string{"index.html": "x"}, "static", ""},
	} {
		d := detect(t, m, c.files)
		if len(d.Apps) != 1 || d.Apps[0].Framework != c.fw || len(d.Apps[0].Parts) != 1 || d.Apps[0].Parts[0].Command != c.cmd || len(d.Apps[0].Evidence) == 0 || len(d.Apps[0].Others) > 0 {
			t.Errorf("%s: %+v", name, d.Apps)
		}
		if name == "express" && !slices.Equal(d.Apps[0].Services, []string{"postgresql"}) {
			t.Errorf("services: %v", d.Apps[0].Services)
		}
	}
	if d := detect(t, m, map[string]string{"notes.txt": "x"}); len(d.Apps) != 0 { // PRJ-02-T02
		t.Errorf("%+v", d.Apps)
	}
}

func TestPRJ05_T02_TwoAnswers(t *testing.T) {
	d := detect(t, module(t), map[string]string{"package.json": `{"scripts":{"dev":"node server.js"},"dependencies":{"next":"16"}}`, "next.config.js": "", "server.js": "createServer().listen(1)"})
	if len(d.Apps) != 1 || len(d.Apps[0].Others) != 1 {
		t.Fatalf("%+v", d.Apps)
	}
}

func TestPRJ05_T03_HostileMarkers(t *testing.T) {
	m, dir := module(t), t.TempDir()
	put(t, dir, map[string]string{
		"package.json": strings.Repeat("[", 900_000),
		"Procfile":     "web: node x\nweb2: $(touch /tmp/nvprj-owned)\n",
		"a/index.html": "x",
	})
	_ = syscall.Mkfifo(dir+"/requirements.txt", 0o644)
	_ = os.Symlink("/etc/passwd", dir+"/pyproject.toml")
	_ = os.Symlink(dir, dir+"/loop")
	if err := os.WriteFile(dir+"/Cargo.toml", make([]byte, 5<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := m.Detect(context.Background(), safefs.Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	if d.Ms > 4500 {
		t.Fatalf("%d ms", d.Ms)
	}
	if _, err := os.Stat("/tmp/nvprj-owned"); err == nil {
		t.Fatal("something was run")
	}
}

func TestPRJ02_T04_SeveralApplications(t *testing.T) {
	d := detect(t, module(t), map[string]string{
		"README.md": "x", "web/package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"8"}}`, "web/index.html": "",
		"api/requirements.txt": "flask==3", "api/app.py": "app = Flask(__name__)", "web/node_modules/x/package.json": `{"scripts":{"start":"x"}}`,
	})
	if len(d.Apps) != 2 || d.Apps[0].Dir != "api" || d.Apps[1].Dir != "web" || d.Apps[0].Parts[0].ID == d.Apps[1].Parts[0].ID || d.Apps[0].Parts[0].Dir != "api" {
		t.Fatalf("%+v", d.Apps)
	}
}

func TestPRJ02_T03_Variables(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, map[string]string{
		".env.example": "PORT=3000\nDATABASE_URL=\n# note\nAPI_KEY=<your key>\nMODE_X=fast\nDONE=\n",
		".env":         "DONE='yes'\n",
		"src/db.js":    "// x\nconnect(process.env.DATABASE_URL)\nprocess.env.OPTIONAL\n",
		"a.py":         `x = os.environ["HARD_ONE"]` + "\n" + `os.environ["WRITES"] = "1"` + "\n",
	})
	d, _ := safefs.Open(safefs.Name(dir))
	defer d.Close()
	v := variables(context.Background(), d)
	need := []string{}
	for _, x := range v {
		if x.Needed {
			need = append(need, x.Name)
		}
		if x.Name == "DATABASE_URL" && (x.File != "src/db.js" || x.Line != 2) {
			t.Errorf("%+v", x)
		}
	}
	if !slices.Equal(need, []string{"API_KEY", "DATABASE_URL", "HARD_ONE"}) {
		t.Fatalf("%v", need)
	}
	for n, x := range map[string]string{"DATABASE_URL": `p"a$\ s'#s` + "\nnext", "API_KEY": "plain", "DONE": "again"} {
		if err := setVariable(SetVariableIn{safefs.Name(dir), n, x}); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(dir + "/.env")
	_, got := unit.ParseEnv(strings.NewReader(string(b)))
	if got["DATABASE_URL"] != `p"a$\ s'#s`+"\nnext" || got["API_KEY"] != "plain" || got["DONE"] != "again" || strings.Count(string(b), "DONE") != 1 {
		t.Fatalf("%q", b)
	}
	if code(setVariable(SetVariableIn{safefs.Name(dir), "A B", "x"})) != "INVALID" {
		t.Fatal("bad name accepted")
	}
}

func TestPRJ01_T03_T08_Create(t *testing.T) {
	m := module(t)
	in := CreateIn{Parent: "projects", Name: "shop", Files: []NewFile{{"README.md", "x"}, {"src/a.js", "y"}}}
	f, err := m.Create(in)
	if err != nil || string(f.Path) != m.Home+"/projects/shop" || !f.Mine {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := m.Create(in); code(err) != "PRJ-01-E2" {
		t.Fatal(err)
	}
	for _, n := range []string{"", "a b", "../x", ".hidden", "a/b", "-x", "x-"} {
		in.Name = n
		if _, err := m.Create(in); code(err) != "INVALID" {
			t.Errorf("%q: %v", n, err)
		}
	}
	in.Name, in.Files = "bad", []NewFile{{"../evil", "x"}}
	if _, err := m.Create(in); err == nil {
		t.Fatal("a file outside was written")
	}
	l, _ := os.ReadDir(m.Home + "/projects")
	if len(l) != 1 {
		t.Fatalf("something is left: %v", l)
	}
	for _, n := range []string{m.Home, "/", "/etc", "/usr/share"} {
		if _, err := m.Folder(safefs.Name(n)); err == nil {
			t.Errorf("%s was accepted", n)
		}
	}
}

func TestPRJ02_Archive(t *testing.T) {
	m := module(t)
	pack := func(name string, entries map[string]string) safefs.Name {
		p := filepath.Join(m.Home, name)
		f, _ := os.Create(p)
		g := gzip.NewWriter(f)
		w := tar.NewWriter(g)
		for n, c := range entries {
			_ = w.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg})
			_, _ = io.WriteString(w, c)
		}
		w.Close()
		g.Close()
		f.Close()
		return safefs.Name(p)
	}
	f, err := m.Unpack(UnpackIn{pack("a.tar.gz", map[string]string{"top/top/x": "1", "top/index.html": "2"}), "projects", "one"})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(string(f.Path) + "/top/x"); string(b) != "1" {
		t.Fatal("the outer folder was not taken away")
	}
	if _, err := m.Unpack(UnpackIn{pack("b.tgz", map[string]string{"../../evil": "1"}), "projects", "two"}); code(err) != "PRJ-ARCHIVE" {
		t.Fatal(err)
	}
	if _, err := m.Unpack(UnpackIn{pack("c.rar", nil), "projects", "two"}); code(err) != "INVALID" {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Home + "/projects/two"); err == nil {
		t.Fatal("a half project is left")
	}
}

func TestPRJ01_StaticServer(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, map[string]string{"index.html": "hello", ".env": "SECRET=1", ".git/config": "x", "sub/index.html": "sub", "a.js": "1"})
	_ = os.Symlink("/etc/passwd", dir+"/out")
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	s := httptest.NewServer(files(root))
	defer s.Close()
	for p, want := range map[string]int{"/": 200, "/sub/": 200, "/a.js": 200, "/.env": 404, "/.git/config": 404, "/%2eenv": 404, "/sub/../.env": 404, "/out": 404, "/none": 404, "/%2e%2e/%2e%2e/etc/passwd": 404} {
		r, err := http.Get(s.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != want || strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "root:") {
			t.Errorf("%s: %d %s", p, r.StatusCode, b)
		}
	}
	if r, _ := http.Post(s.URL+"/", "text/plain", nil); r.StatusCode != 405 {
		t.Error("writing was accepted")
	}
}

func free(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestPRJ04_T01_T02_T10_Parts(t *testing.T) {
	m := module(t)
	f, err := m.Create(CreateIn{Name: "page", Files: []NewFile{{"index.html", "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	seen := make(chan WatchMsg, 100)
	go func() { _ = m.Watch(ctx, WatchIn{}, func(x WatchMsg) error { seen <- x; return nil }) }()
	port := free(t)
	in := StartIn{Project: "abcdefgh", Dir: f.Path, Port: port, Part: Part{ID: "web", Name: "web", Kind: "static", Port: true, Health: "/"}}
	if _, err := m.Start(ctx, in); err != nil {
		t.Fatal(err)
	}
	s, err := m.Wait(ctx, WaitIn{PartIn{"abcdefgh", "web"}, 20})
	if err != nil || s.Phase != unit.Ready || s.Port != port {
		t.Fatalf("%+v %v", s, err)
	}
	r, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "hello" {
		t.Fatalf("%s", b)
	}
	// Another project wants the same port.
	in.Project = "bcdefghi"
	if _, err := m.Start(ctx, in); code(err) != "PRJ-04-E1" || fault.From(err).Data["project"] != "abcdefgh" {
		t.Fatalf("%+v", fault.From(err))
	}
	if s, err = m.Stop(ctx, PartIn{"abcdefgh", "web"}); err != nil || s.Running() || s.Reason != unit.ByStop {
		t.Fatalf("%+v %v", s, err)
	}
	if Look(port) != nil {
		t.Fatal("the port is still taken")
	}
	ready := false
	for len(seen) > 0 {
		for _, s := range (<-seen).States {
			ready = ready || s.Phase == unit.Ready
		}
	}
	if !ready {
		t.Fatal("the change was not announced")
	}
}

func TestPRJ04_Refused(t *testing.T) {
	m := module(t)
	f, _ := m.Create(CreateIn{Name: "page"})
	for _, in := range []StartIn{
		{Project: "../../etc", Dir: f.Path, Part: Part{ID: "web", Command: "x"}},
		{Project: "abcdefgh", Dir: f.Path, Part: Part{ID: "a-b", Command: "x"}},
		{Project: "abcdefgh", Dir: f.Path, Part: Part{ID: "web", Command: "x", Dir: "../.."}},
		{Project: "abcdefgh", Dir: f.Path, Part: Part{ID: "web", Command: "a\nb"}},
		{Project: "abcdefgh", Dir: f.Path, Port: 80, Part: Part{ID: "web", Command: "x", Port: true}},
		{Project: "abcdefgh", Dir: f.Path, Port: 3000, Part: Part{ID: "web", Command: "x", Port: true, Health: "http://evil"}},
	} {
		if _, err := m.Start(context.Background(), in); err == nil {
			t.Errorf("%+v was started", in)
		}
	}
}

func TestPRJ12_Weigh(t *testing.T) {
	m, dir := module(t), t.TempDir()
	put(t, dir, map[string]string{"a": "123", "b/c": "4"})
	w, err := m.Weigh(context.Background(), safefs.Name(dir))
	if err != nil || w.Files != 2 || w.Foreign != 0 || w.Partial || w.Newest.IsZero() {
		t.Fatalf("%+v %v", w, err)
	}
}
