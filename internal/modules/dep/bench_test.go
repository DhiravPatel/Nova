package dep

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	wdep "github.com/nova-desktop/nova/internal/worker/dep"
	wgit "github.com/nova-desktop/nova/internal/worker/git"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
)

type M = map[string]any

// The test program is also the released application, and the steps of the
// Builder.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "app":
			application()
			return
		case builder.StepRole:
			if err := builder.Step(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	prjtest.Main(m)
}

// application answers with the content of page.txt. The file mode.txt in its
// release makes it misbehave.
func application() {
	page, _ := os.ReadFile("page.txt")
	mode, _ := os.ReadFile("mode.txt")
	is := func(s string) bool { return strings.Contains(string(mode), s) }
	fmt.Println("version", strings.TrimSpace(string(page)), "key", os.Getenv("PAY_KEY"))
	port := os.Getenv("PORT")
	switch {
	case is("ends"):
		fmt.Fprintln(os.Stderr, "Error: Cannot find module 'left'")
		os.Exit(3)
	case is("elsewhere"):
		port = "0"
	}
	var mux http.ServeMux
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := os.Stat(os.Getenv("SPOIL")); err == nil && is("spoils") {
			http.Error(w, "broken", 500)
			return
		}
		fmt.Fprintf(w, "%s mail=%s", strings.TrimSpace(string(page)), os.Getenv("MAIL_KEY"))
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case is("redirects"):
			http.Redirect(w, r, "/login", http.StatusFound)
		case is("no-database"):
			http.Error(w, "connect ECONNREFUSED 127.0.0.1:5432", 503)
		case is("sick"):
			http.Error(w, "no", 500)
		default:
			if _, err := os.Stat(os.Getenv("SPOIL")); err == nil && is("spoils") {
				http.Error(w, "broken", 500)
				return
			}
			fmt.Fprint(w, "fine")
		}
	})
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	srv := &http.Server{Handler: &mux}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); _ = srv.Shutdown(context.Background()) }()
	_ = srv.Serve(l)
	time.Sleep(20 * time.Millisecond)
}

// door plays DOM: one address for each environment that has one.
type door struct {
	mu      sync.Mutex
	names   map[string]string // app/env -> name
	at      map[string]dom.Served
	history []dom.Served
	numbers func(port int) dom.Numbers
	refuse  error
	last    dom.Served
	m       *Module
}

func (d *door) Lead(_ *core.Ctx, app, env string, s dom.Served) error {
	// DOM asks what is true now, and it has to be what it was told.
	if now, ok := d.m.ServedBy(app, env); ok && fmt.Sprint(now.Ways, now.Folder) != fmt.Sprint(s.Ways, s.Folder) {
		return fmt.Errorf("told %+v, but %+v is true", s, now)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refuse != nil {
		return d.refuse
	}
	d.at[app+"/"+env] = s
	d.history = append(d.history, s)
	return nil
}

func (d *door) AddressesOf(app, env string) []dom.Of {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []dom.Of{}
	for k, n := range d.names {
		if a, e, _ := strings.Cut(k, "/"); a == app && (env == "" || e == env) {
			out = append(out, dom.Of{ID: "adr" + e, Name: n, Names: []string{n}, State: "works"})
		}
	}
	return out
}

func (d *door) Numbers(_ context.Context, _, _ string, port int, _, _ time.Time) (dom.Numbers, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.numbers == nil {
		return dom.Numbers{}, nil
	}
	return d.numbers(port), nil
}

func (d *door) NoPass(*core.Ctx, string, string) []string { return nil }

func (d *door) Farewell(_ *core.Ctx, app string, remove bool, last dom.Served) (names []string, err error) {
	for _, a := range d.AddressesOf(app, "") {
		names = append(names, a.Name)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = last
	if remove {
		d.names = map[string]string{}
	}
	return names, nil
}

func (d *door) now(app, env string) dom.Served {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.at[app+"/"+env]
}

type bench struct {
	*prjtest.Bed
	m       *Module
	door    *door
	project string
	repo    string
	folders prjtest.Options
	root    string // of the releases
	host    string // folder of the repository at the code host
	code    *codeHost
}

// codeHost is a real one with https. Everybody may read.
type codeHost struct {
	*httptest.Server
	root, ca string
}

func newHost(t *testing.T) *codeHost {
	h := &codeHost{root: t.TempDir()}
	b := &cgi.Handler{Path: git(t, h.root, "--exec-path") + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + h.root, "GIT_HTTP_EXPORT_ALL=1", "HOME=" + h.root, "GIT_CONFIG_NOSYSTEM=1"}}
	h.Server = httptest.NewTLSServer(b)
	t.Cleanup(h.Close)
	h.ca = filepath.Join(h.root, "ca.pem")
	if err := os.WriteFile(h.ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: h.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return h
}

func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Robin", "-c", "user.email=robin@example.org", "-c", "commit.gpgsign=false"}, args...)...)
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// open starts Core and the worker on the folders of o.
func open(t *testing.T, o prjtest.Options, root string, h *codeHost) *bench {
	t.Helper()
	b := &bench{root: root, code: h, door: &door{names: map[string]string{}, at: map[string]dom.Served{}}}
	socks, err := os.MkdirTemp("/tmp", "nd")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(socks, "b"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = builder.Serve(ctx, l, uint32(os.Getuid()), slog.New(slog.DiscardHandler), builder.Options{Dev: true})
	}()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(socks) })
	o.Also = append(o.Also, dsk.Register, func(k *core.Kernel) error {
		m, err := New(k, rpc.Unix(filepath.Join(socks, "b")))
		if err != nil {
			return err
		}
		m.tick, b.m, b.door.m = 200*time.Millisecond, m, m
		m.firstPort += os.Getpid() % 95 * 100 // several test programs at the same time
		k.Provide("dom", b.door)
		return nil
	})
	b.Bed = prjtest.Start(t, o)
	b.folders = o
	exe, _ := os.Executable()
	gitPath, _ := exec.LookPath("git")
	w := &wdep.Module{Root: root, Home: b.Home, Units: b.Units, Runtimes: wrun.Default().Store, Now: time.Now,
		Git: &wgit.Module{Git: gitPath, Self: exe, Home: b.Home, State: filepath.Join(root, "git"), Allow: "https:ssh", Env: []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_SSL_CAINFO=" + h.ca}}}
	w.Register(b.Worker)
	return b
}

// start makes a project in a repository with one commit, and a host.
func start(t *testing.T) *bench {
	t.Helper()
	t.Setenv("NOVA_DEV_ROOT", t.TempDir())
	root, _ := filepath.EvalSymlinks(t.TempDir())
	t.Cleanup(func() { // files of releases are read-only
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	b := open(t, prjtest.Options{State: t.TempDir(), Home: t.TempDir(), Units: t.TempDir()}, root, newHost(t))
	t.Cleanup(b.StopAll)
	b.repo = filepath.Join(b.Home, "shop")
	b.host = filepath.Join(b.code.root, "shop.git")
	b.Put("shop/page.txt", "one")
	b.Put("shop/mode.txt", "")
	b.Put("shop/index.html", "<h1>one</h1>")
	git(t, b.Home, "init", "-q", "-b", "main", "shop")
	git(t, b.code.root, "init", "-q", "--bare", "-b", "main", "shop.git")
	git(t, b.repo, "remote", "add", "origin", b.code.URL+"/shop.git")
	b.commit("first")
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.repo, "trusted": true}, "", nil)
	var l prj.ListOut
	b.Dev.Do("projects.list", M{}, "", &l)
	b.project = l.Projects[0].ID
	return b
}

// commit records all files and sends them to the host.
func (b *bench) commit(subject string) string {
	b.T.Helper()
	git(b.T, b.repo, "add", "-A")
	git(b.T, b.repo, "commit", "-q", "--allow-empty", "-m", subject)
	git(b.T, b.repo, "push", "-q", "--force", b.host, "main")
	return git(b.T, b.repo, "rev-parse", "HEAD")
}

// version commits a new page and mode.
func (b *bench) version(page, mode string) string {
	b.T.Helper()
	b.Put("shop/page.txt", page)
	b.Put("shop/mode.txt", mode)
	return b.commit("Page " + page)
}

func program() string {
	exe, _ := os.Executable()
	return "exec " + exe + " app"
}

func plan() M {
	return M{"style": "folder", "method": "commands", "runtimes": []M{}, "steps": []M{{"id": "make", "title": "Make it", "command": "echo building; cp page.txt made.txt"}}, "start": program(), "kept": []M{}, "assets": []string{}, "store": false}
}

var health = []M{{"kind": "address", "path": "/health", "word": "fine", "seconds": 5}}

// app prepares an application with an address in test.
func (b *bench) app(change M) *AppView {
	b.T.Helper()
	in := M{"project": b.project, "name": "Shop", "plan": plan(), "checks": health, "health": M{"row": 2, "withinSec": 10}, "env": M{"name": "test", "label": "Test", "colour": "blue"}}
	for k, v := range change {
		in[k] = v
	}
	var a AppView
	b.Dev.Do("apps.create", in, "", &a)
	b.address(a.ID, a.Envs[0].Name)
	return &a
}

func (b *bench) address(app, env string) {
	b.door.mu.Lock()
	b.door.names[app+"/"+env] = env + ".example.org"
	b.door.mu.Unlock()
}

func (b *bench) env(a *AppView, in M) *AppView {
	b.T.Helper()
	in["app"] = a.ID
	var v AppView
	b.Dev.Do("apps.env.set", in, "", &v)
	return &v
}

func (b *bench) get(id string) *AppView {
	b.T.Helper()
	var v AppView
	b.Dev.Do("apps.get", M{"app": id}, "", &v)
	return &v
}

func (b *bench) detail(run string) *RunDetail {
	b.T.Helper()
	var d RunDetail
	b.Dev.Do("releases.get", M{"run": run}, "", &d)
	return &d
}

// sure sends a wish of somebody who has just shown who they are, with the name
// of the application as the confirmation.
func (b *bench) sure(action string, in any, name string, out any) {
	b.T.Helper()
	b.Dev.Confirmed().Do(action, in, name, out)
}

// begin starts a release of a commit.
func (b *bench) begin(a *AppView, env, commit string, more M) StartOut {
	b.T.Helper()
	in := M{"app": a.ID, "name": a.Name, "env": env, "version": M{"kind": "commit", "value": commit}}
	for k, v := range more {
		in[k] = v
	}
	var o StartOut
	b.sure("releases.start", in, a.Name, &o)
	return o
}

// ended waits for the job and returns the run.
func (b *bench) ended(o StartOut) *RunDetail {
	b.T.Helper()
	b.WaitJob(o.Job)
	return b.detail(o.Run)
}

func (b *bench) release(a *AppView, env, commit string, more M) *RunDetail {
	b.T.Helper()
	d := b.ended(b.begin(a, env, commit, more))
	if d.Error != nil || d.SwitchedAt == "" {
		x, _ := json.Marshal(d)
		b.T.Fatalf("not released: %s\n%s", x, b.log(d.ID))
	}
	return d
}

func (d *RunDetail) code() string {
	x, _ := d.Error.(map[string]any)
	s, _ := x["code"].(string)
	return s
}

func (d *RunDetail) step(id string) Step {
	i := slices.IndexFunc(d.Steps, func(s Step) bool { return s.ID == id })
	if i < 0 {
		return Step{}
	}
	return d.Steps[i]
}

// visit asks as a visitor of the address would.
func (b *bench) visit(a *AppView, env string) string {
	s := b.door.now(a.ID, env)
	switch {
	case s.Notice != nil:
		return "notice: " + s.Notice.Text
	case s.Folder != "":
		x, err := os.ReadFile(filepath.Join(s.Folder, "index.html"))
		return string(x) + errText(err)
	case len(s.Ways) == 0:
		return "nothing"
	}
	c := http.Client{Timeout: 3 * time.Second}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/", s.Ways[0].Port))
	if err != nil {
		return "failed: " + err.Error()
	}
	defer r.Body.Close()
	x, _ := io.ReadAll(r.Body)
	return string(x)
}

// output is what the live program has written.
func (b *bench) output(a *AppView, env string) string {
	b.T.Helper()
	call := b.Dev.Stream("releases.output", M{"app": a.ID, "env": env, "speed": "all"})
	out := ""
	for range 2 { // a container tells first that it is there
		f, err := call.Recv()
		if err != nil {
			b.T.Fatal(err)
		}
		var x logs.Message
		if err := json.Unmarshal(f.Message, &x); err != nil || x.Entries == nil {
			b.T.Fatalf("not for the log view: %s %v", f.Message, err)
		}
		for _, e := range x.Entries {
			if e.ID == "" || e.At == "" || x.Seq == 0 {
				b.T.Fatalf("a line without its place: %s", f.Message)
			}
			out += e.Text + "\n"
		}
		if out != "" {
			return out
		}
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (b *bench) sees(a *AppView, env, want string) {
	b.T.Helper()
	if got := b.visit(a, env); !strings.HasPrefix(got, want) {
		b.T.Fatalf("visitors of %s see %q, expected %q", env, got, want)
	}
}

func (b *bench) log(run string) string {
	files, _ := filepath.Glob(filepath.Join(b.m.logDir(run), "*"))
	out := ""
	for _, f := range files {
		x, _ := os.ReadFile(f)
		out += "== " + filepath.Base(f) + "\n" + string(x)
	}
	return out
}

func (b *bench) until(what string, fn func() bool) {
	b.T.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if fn() {
			return
		}
	}
	b.T.Fatal("did not happen: " + what)
}

// running counts the programs of releases.
func (b *bench) running(app string) int {
	n := 0
	for _, id := range b.Units.List(app + "-rel") {
		if b.Units.State(id).Running() {
			n++
		}
	}
	return n
}

// value gives the project a variable.
func (b *bench) value(name, value string, envs ...string) {
	b.T.Helper()
	b.Dev.Do("projects.variables.set", M{"project": b.project, "name": name, "value": value, "envs": envs}, "", nil)
}

func (b *bench) secret(name string, envs ...string) (id, value string) {
	b.T.Helper()
	value = b.Plant(strings.ToLower(name))
	var o struct{ Secrets []struct{ ID string } }
	b.Dev.Do("secrets.store", M{"project": b.project, "envs": envs, "name": name, "value": value, "use": []string{"*"}}, "", &o)
	return o.Secrets[0].ID, value
}

var errNo = errors.New("the entrance refused")

var _ = release.Folder
