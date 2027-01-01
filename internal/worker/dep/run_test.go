package dep

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

func get(port int, path string) string {
	r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path)) //nolint:gosec // the test's own program
	if err != nil {
		return "?" + err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func start(t *testing.T, m *Module, u release.UnitIn, p release.Plan, digest string, values map[string]string, h *unit.Hand) release.StartIn {
	t.Helper()
	x := release.StartIn{UnitIn: u, Plan: p, Digest: digest, Port: freePort(t), Values: values, Hand: h}
	s, err := m.Start(bg, x)
	ok(t, err)
	if !s.Running() || s.Env != u.Env || s.Port != x.Port {
		t.Fatalf("%+v", s)
	}
	until(t, "ready", func() bool { return m.state(u).Phase == unit.Ready })
	return x
}

func TestDEP_UnitNames(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, e := range []string{"live", "a-b", "a0b", "a01b", "a-0", "a0-", "a00", "a--b", "preview-42-0"} {
		n := unitID(running, in(1, e))
		if o := seen[n]; o != "" {
			t.Errorf("%s and %s are both %s", e, o, n)
		}
		seen[n] = e
		if k, u, ok := ParseUnit(n); !ok || k != running || u != in(1, e) {
			t.Errorf("%s: %s %+v %v", e, n, u, ok)
		}
	}
	for _, n := range []string{"projectx1-web", "projectx1-task-build", "projectx1", app + "-rel-" + rel(1) + "-a0", app + "-rel-" + rel(1) + "-a02", app + "-rel-x-live", app + "-abc-" + rel(1) + "-live"} {
		if _, _, ok := ParseUnit(n); ok {
			t.Error(n)
		}
	}
}

func TestDEP07_T01_StartStopOnceOnly(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	x := start(t, m, in(1, "live"), folder(), s.Digest, nil, nil)
	began := m.state(x.UnitIn).Since
	// Many at once, also from a worker that was started anew: still one.
	var wg sync.WaitGroup
	for range 6 {
		for _, w := range []*Module{m, again(m)} {
			wg.Go(func() {
				if s, err := w.Start(bg, x); err != nil || !s.Since.Equal(began) {
					t.Errorf("%v %+v", err, s)
				}
			})
		}
	}
	wg.Wait()
	y := x
	y.Port = freePort(t)
	if _, err := m.Start(bg, y); code(err) != "DEP-RUNS" {
		t.Error(err)
	}
	if l, _ := again(m).States(""); len(l) != 1 || l[0].Release != rel(1) || l[0].Env != "live" {
		t.Errorf("%+v", l)
	}
	if listensKnown {
		until(t, "ports", func() bool { return fmt.Sprint(m.state(x.UnitIn).Listen) == fmt.Sprintf("[%d]", x.Port) })
	}
	// An open request is answered completely before the program ends.
	answer := make(chan string, 1)
	go func() { answer <- get(x.Port, "/slow") }()
	time.Sleep(300 * time.Millisecond)
	x.Finish = 10 * time.Second
	e, err := again(m).Stop(bg, x.UnitIn)
	ok(t, err)
	if a := <-answer; a != "slow but complete" || e.Running() || e.Reason != unit.ByStop {
		t.Errorf("%q %+v", a, e)
	}
	if _, err := m.Stop(bg, x.UnitIn); err != nil {
		t.Error("stopping twice", err)
	}
}

func TestDEP07_StopWaitsAsLongAsAllowed(t *testing.T) {
	t.Parallel()
	m := module(t)
	p := folder()
	p.Start = `trap 'sleep 11; echo finished; exit 0' TERM; echo up; while :; do sleep 0.1; done`
	s := store(t, m, 1, "", p, files(map[string]string{"a": "1"}))
	u := in(1, "live")
	_, err := m.Start(bg, release.StartIn{UnitIn: u, Plan: p, Digest: s.Digest, Port: freePort(t)})
	ok(t, err)
	d, _ := m.Units.Dir(unitID(running, u))
	until(t, "up", func() bool { l, _ := unit.Tail(d, 9); return strings.Contains(show(l), `"up"`) })
	// The caller goes away; the time that was promised stays.
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(100*time.Millisecond, cancel)
	u.Finish = 20 * time.Second
	_, err = m.Stop(ctx, u)
	ok(t, err)
	if l, _ := unit.Tail(d, 9); !strings.Contains(show(l), "finished") {
		t.Errorf("%+v", l)
	}
}

func TestDEPR2_ChangedFilesDoNotStart(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	x := release.StartIn{UnitIn: in(1, "live"), Plan: folder(), Port: freePort(t)}
	for _, d := range []string{"", strings.Repeat("0", 64)} {
		if x.Digest = d; code(func() error { _, err := m.Start(bg, x); return err }()) != "DEP-CHANGED" {
			t.Errorf("digest %q", d)
		}
	}
	x.Digest = s.Digest
	f := filepath.Join(m.Root, app, rel(1), "a")
	_ = os.Chmod(f, 0o644)
	_ = os.WriteFile(f, []byte("2"), 0o644)
	_ = os.Chmod(f, 0o444)
	if _, err := m.Start(bg, x); code(err) != "DEP-CHANGED" {
		t.Error(err)
	}
	x.UnitIn = in(2, "live")
	if _, err := m.Start(bg, x); code(err) != "DEP-GONE" {
		t.Error(err)
	}
	x.Env = "../x"
	if _, err := m.Start(bg, x); code(err) == "" {
		t.Error("environment")
	}
	x.UnitIn, x.Plan.Runtimes = in(1, "live"), []release.Runtime{{Lang: "node", Version: "1.0.0"}}
	_ = os.Chmod(f, 0o644)
	_ = os.WriteFile(f, []byte("1"), 0o644)
	_ = os.Chmod(f, 0o444)
	if _, err := m.Start(bg, x); code(err) != "DEP-NO-RUNTIME" {
		t.Error(err)
	}
}

func TestDEP06_LogHidesSecrets(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	// Not even Core has named it as something to hide.
	u := start(t, m, in(1, "live"), folder(), s.Digest, nil, &unit.Hand{Env: map[string]string{"API_KEY": "very-private-4711"}}).UnitIn
	ctx, cancel := context.WithTimeout(bg, 20*time.Second)
	defer cancel()
	all := ""
	err := again(m).Log(ctx, release.LogIn{UnitIn: u, Limit: 100}, func(l []unit.Line) error {
		if all += show(l); strings.Contains(all, "listening") {
			cancel()
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "the key is") || strings.Contains(all, "4711") {
		t.Error(all)
	}
	_ = filepath.Walk(m.Units.Root, func(p string, st os.FileInfo, _ error) error {
		if st != nil && st.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "4711") {
				t.Errorf("the secret is in %s", p)
			}
		}
		return nil
	})
}

func TestDEP_TwoEnvironmentsHaveTheirOwnKeptFolders(t *testing.T) {
	t.Parallel()
	m := module(t)
	p := folder("data", "deep/cache")
	s := store(t, m, 1, "", p, files(map[string]string{"a": "1", "data/first": "x", "deep/cache/old": "x"}))
	a := start(t, m, in(1, "live"), p, s.Digest, nil, nil)
	b := start(t, m, in(1, "a-b"), p, s.Digest, nil, nil)
	if l, _ := m.States(app); len(l) != 2 || l[0].Env == l[1].Env {
		t.Fatalf("%+v", l)
	}
	if g := get(a.Port, "/write?n=mine"); g != "<nil> true" {
		t.Errorf("kept folders can be written, the release cannot: %s", g)
	}
	if x, y := get(a.Port, "/read"), get(b.Port, "/read"); x != "first mine " || y != "first " {
		t.Errorf("%q %q", x, y)
	}
	if there(filepath.Join(m.Root, app, "kept/live/deep/cache"), "old") {
		t.Error("the content of a cache of the build was taken over")
	}
	x, _ := os.Stat(filepath.Join(m.Root, app, rel(1), "a"))
	y, _ := os.Stat(filepath.Join(m.Root, app, rel(1)+"-a01b", "a"))
	if !os.SameFile(x, y) {
		t.Error("the second view needs room of its own")
	}
	// In use: neither the files nor the kept folders can be removed.
	_, err := m.Stop(bg, a.UnitIn)
	ok(t, err)
	if err := again(m).Remove(bg, a.UnitIn); code(err) != "DEP-RUNS" || fault.From(err).Data["env"] != "a-b" {
		t.Errorf("%v", err)
	}
	if err := m.Kept(bg, release.KeptIn{App: app, Env: "a-b"}); code(err) != "DEP-RUNS" {
		t.Error(err)
	}
	if !m.state(b.UnitIn).Running() {
		t.Error("stopping one environment has ended the other")
	}
	// A later release of the same environment finds what the first has written.
	s2 := store(t, m, 2, rel(1), p, files(map[string]string{"a": "2", "data/second": "x"}))
	c := start(t, m, in(2, "live"), p, s2.Digest, nil, nil)
	if g := get(c.Port, "/read"); g != "first mine " {
		t.Errorf("%q", g)
	}
	_, err = m.Stop(bg, b.UnitIn)
	ok(t, err)
	ok(t, m.Remove(bg, release.UnitIn{App: app, Release: rel(1)}))
	l, _ := filepath.Glob(filepath.Join(m.Root, app, rel(1)+"*"))
	if len(l) != 0 || !there(filepath.Join(m.Root, app, "kept/a-b/data"), "first") || get(c.Port, "/read") != "first mine " {
		t.Errorf("%v", l)
	}
	ok(t, m.Kept(bg, release.KeptIn{App: app, Env: "a-b"}))
	if there(filepath.Join(m.Root, app, "kept"), "a-b") || !there(filepath.Join(m.Root, app, "kept"), "live") {
		t.Error("kept folders")
	}
	if l, _ := m.States(app); len(l) != 1 {
		t.Errorf("%+v", l)
	}
}

func TestDEP05_WatchSendsEverythingAtOnce(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	watch := func(m *Module) (chan []release.State, func()) {
		ctx, cancel := context.WithCancel(bg)
		c := make(chan []release.State, 100)
		go func() { _ = m.Watch(ctx, func(l []release.State) error { c <- l; return nil }) }()
		return c, cancel
	}
	next := func(c chan []release.State) []release.State {
		t.Helper()
		select {
		case l := <-c:
			return l
		case <-time.After(10 * time.Second):
			t.Fatal("silent")
		}
		return nil
	}
	c, end := watch(m)
	defer end()
	if l := next(c); l == nil || len(l) != 0 { // also when there is nothing
		t.Fatalf("%+v", l)
	}
	a := start(t, m, in(1, "live"), folder(), s.Digest, nil, nil)
	b := start(t, m, in(1, "test"), folder(), s.Digest, nil, nil)
	for l := next(c); len(l) != 2; l = next(c) {
	}
	_, err := m.Stop(bg, a.UnitIn)
	ok(t, err)
	for l := next(c); ; l = next(c) {
		if len(l) != 2 {
			t.Fatalf("not complete: %+v", l)
		}
		if !l[0].Running() && l[1].Running() {
			break
		}
	}
	d, stop := watch(again(m)) // the first message of a new worker
	defer stop()
	if l := next(d); len(l) != 2 || l[1].Release != b.Release {
		t.Errorf("%+v", l)
	}
}

// ---- Steps that run once --------------------------------------------------------

type told1 struct {
	mu   sync.Mutex
	text []string
	end  *release.StepEnd
	n    int
}

func (x *told1) send(n release.News) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.n++
	for _, l := range n.Lines {
		x.text = append(x.text, l.Text)
	}
	if n.End != nil {
		x.end = n.End
	}
	return nil
}

func (x *told1) all() string { x.mu.Lock(); defer x.mu.Unlock(); return strings.Join(x.text, "\n") }

func onceIn(m *Module, cmd string) release.OnceIn {
	_ = m
	return release.OnceIn{UnitIn: in(1, "live"), Plan: folder(), Step: release.Step{ID: "database", Command: cmd}, Limit: time.Minute}
}

func TestDEP11_T01_T02_OnceTellsHowItEnded(t *testing.T) {
	t.Parallel()
	m := module(t)
	store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	run := func(x release.OnceIn) *told1 {
		t.Helper()
		o := &told1{}
		ok(t, m.Once(bg, x, o.send))
		if o.end == nil || o.end.Step != "database" {
			t.Fatalf("%+v", o)
		}
		return o
	}
	x := onceIn(m, `echo one; echo "$API_KEY" >&2; cat a; printf last`)
	x.Hand = &unit.Hand{Env: map[string]string{"API_KEY": "very-private-4711"}}
	if o := run(x); !strings.Contains("\n"+o.all(), "\none\n") || !strings.Contains(o.all(), "1last") || strings.Contains(o.all(), "4711") || o.end.Code != 0 || o.end.Reason != "" {
		t.Errorf("%q %+v", o.all(), o.end)
	}
	if o := run(onceIn(m, "echo step 14; exit 3")); o.end.Code != 3 || o.end.Reason != "exit" || o.all() != "step 14" {
		t.Errorf("%q %+v", o.all(), o.end)
	}
	if o := run(onceIn(m, "echo 'write: No space left on device'; exit 1")); o.end.Reason != "disk" {
		t.Errorf("%+v", o.end)
	}
	if o := run(onceIn(m, "i=0; while [ $i -lt 3000 ]; do echo line $i; i=$((i+1)); done")); strings.Count(o.all(), "\n") != 2999 {
		t.Errorf("%d lines", strings.Count(o.all(), "\n")+1)
	}
	x = onceIn(m, "echo begin; sleep 50")
	x.Limit = time.Second
	if o := run(x); o.end.Reason != "time" || o.end.Ms > 20000 {
		t.Errorf("%+v", o.end)
	}
	x.Limit = 5 * time.Hour
	if err := m.Once(bg, x, (&told1{}).send); code(err) == "" {
		t.Error("five hours") // DEP-11-T06
	}
}

func TestDEP11_T08_OneRunnerAndExactlyOnce(t *testing.T) {
	t.Parallel()
	m := module(t)
	store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	mark := filepath.Join(m.Home, "ran")
	x := onceIn(m, "echo ran >> '"+mark+"'; echo first; sleep 2; echo second")
	ran := func() int { return strings.Count(text(m.Home, "ran"), "ran\n") }
	// The worker is being ended in the middle of it: the step goes on.
	ctx, cancel := context.WithCancel(bg)
	first := make(chan error, 1)
	go func() { first <- m.Once(ctx, x, (&told1{}).send) }()
	until(t, "it runs", func() bool { return ran() == 1 })
	if err := m.Once(bg, x, (&told1{}).send); code(err) != "DEP-STEP-RUNS" {
		t.Errorf("a second runner: %v", err)
	}
	m.leaving.Store(true)
	cancel()
	<-first
	n := again(m)
	other := onceIn(m, "echo other")
	if err := n.Once(bg, other, (&told1{}).send); code(err) != "DEP-STEP-RUNS" {
		t.Errorf("another step beside it: %v", err)
	}
	o := &told1{}
	ok(t, n.Once(bg, x, o.send))
	if o.all() != "first\nsecond" || o.end.Code != 0 || ran() != 1 {
		t.Errorf("joined: %q %+v %d", o.all(), o.end, ran())
	}
	// Told once: a new call is a new run.
	ok(t, n.Once(bg, x, o.send))
	if ran() != 2 {
		t.Error(ran())
	}
	// Ended while nobody listened: the result is told late, nothing runs again.
	ctx, cancel = context.WithCancel(bg)
	n.leaving.Store(true)
	go func() { first <- n.Once(ctx, x, (&told1{}).send) }()
	until(t, "third", func() bool { return ran() == 3 })
	cancel()
	<-first
	until(t, "its end", func() bool { return !n.Units.State(unitID(once, x.UnitIn)).Running() })
	o = &told1{}
	ok(t, again(m).Once(bg, x, o.send))
	if ran() != 3 || o.all() != "first\nsecond" || o.end == nil {
		t.Errorf("%d %q", ran(), o.all())
	}
}

func TestDEP11_CallerWhoGoesAwayEndsTheStep(t *testing.T) {
	t.Parallel()
	m := module(t)
	store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	ctx, cancel := context.WithCancel(bg)
	x := onceIn(m, "echo go; sleep 60")
	err := m.Once(ctx, x, func(n release.News) error {
		if len(n.Lines) > 0 {
			cancel()
		}
		return nil
	})
	if err == nil || m.Units.State(unitID(once, x.UnitIn)).Running() {
		t.Errorf("%v", err)
	}
	// A stop from outside ends it too, and is told as such.
	o := &told1{}
	done := make(chan error, 1)
	go func() { done <- m.Once(bg, x, o.send) }()
	until(t, "it runs", func() bool { return o.all() == "go" })
	_, err = m.Stop(bg, x.UnitIn)
	ok(t, err)
	ok(t, <-done)
	if o.end.Reason != "stopped" {
		t.Errorf("%+v", o.end)
	}
}

func TestDEP22_T01_T03_UsageAndRemove(t *testing.T) {
	t.Parallel()
	m := module(t)
	p := static("assets")
	big := strings.Repeat("x", 1<<20)
	store(t, m, 1, "", p, files(map[string]string{"index.html": "1", "assets/shared-1.js": big, "own": big}))
	two := store(t, m, 2, rel(1), p, files(map[string]string{"index.html": "2"}))
	_, err := m.CacheTake(bg, release.CacheIn{App: app, MaxMB: 9}, strings.NewReader(big))
	ok(t, err)
	put(t, filepath.Join(m.Root, app, "kept/live/data"), map[string]string{"f": big})
	u, err := again(m).Usage(bg, release.AppIn{App: app})
	ok(t, err)
	mb := func(n int64) int64 { return (n + 1<<19) >> 20 }
	// What both have is free only with the last of them.
	if mb(u.Releases[rel(1)]) != 1 || mb(u.Releases[rel(2)]) != 0 || mb(u.Total) != 2 || mb(u.Store) != 1 || mb(u.Kept["live"]) != 1 || u.Free <= 0 {
		t.Errorf("%+v", u)
	}
	ok(t, m.Remove(bg, in(1, "live")))
	if text(string(two.Folder), "assets/shared-1.js") != big {
		t.Error("a shared part was removed")
	}
	if u, _ = m.Usage(bg, release.AppIn{}); mb(u.Releases[rel(2)]) != 1 || len(u.Releases) != 1 {
		t.Errorf("%+v", u)
	}
	ok(t, m.Remove(bg, in(1, "live"))) // gone already
	if l, _ := os.ReadDir(filepath.Join(m.Root, app, notes)); len(l) != 1 {
		t.Error("the note stays")
	}
	for _, x := range []release.UnitIn{{App: "../../x", Release: rel(1)}, {App: app, Release: ".."}, {App: app, Release: "kept"}} {
		if code(m.Remove(bg, x)) == "" {
			t.Errorf("%+v", x)
		}
	}
	if code(m.Kept(bg, release.KeptIn{App: app, Env: ".."})) == "" {
		t.Error("kept")
	}
	// A link in the place of a release is not followed.
	put(t, filepath.Join(m.Home, "precious"), map[string]string{"f": "safe"})
	_ = os.Symlink(filepath.Join(m.Home, "precious"), filepath.Join(m.Root, app, rel(5)))
	_ = m.Remove(bg, in(5, "live"))
	if text(m.Home, "precious/f") != "safe" {
		t.Error("removed through a link")
	}
}

// ---- Checks ---------------------------------------------------------------------

func check(t *testing.T, m *Module, x release.StartIn, k ...release.Check) []release.Checked {
	t.Helper()
	for i := range k {
		if k[i].Seconds == 0 {
			k[i].Seconds = 5
		}
	}
	out, err := m.Check(bg, release.CheckIn{UnitIn: x.UnitIn, Plan: x.Plan, Port: x.Port, Host: "shop.example.org", Checks: k, Values: x.Values, Hand: x.Hand})
	ok(t, err)
	if len(out) != len(k) {
		t.Fatalf("%+v", out)
	}
	return out
}

func TestDEP08_Checks(t *testing.T) {
	// Whoever follows a redirect or uses a proxy is caught here.
	var caught sync.Map
	trap, err := net.Listen("tcp", "127.0.0.1:0")
	ok(t, err)
	s := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { caught.Store(r.URL.String(), true) }), ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(trap) }()
	defer s.Close()
	at := "http://" + trap.Addr().String()
	t.Setenv("HTTP_PROXY", at)
	t.Setenv("http_proxy", at)

	m := module(t)
	st := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	x := start(t, m, in(1, "live"), folder(), st.Digest, map[string]string{"AWAY": strings.Replace(at, "127.0.0.1", "other.example.org", 1)}, &unit.Hand{Env: map[string]string{"API_KEY": "very-private-4711"}})
	address := func(p string) release.Check { return release.Check{Kind: "address", Path: p} }
	long, word, status := address("/large"), address("/health"), address("/private")
	long.Word, word.Word, status.Status = "THE-END", "missing", 302
	slow := address("/slow")
	slow.Seconds = 1
	r := check(t, m, x, address("/health"), address("/private"), address("/away"), address("/database"), address("/bare"), long, word, status, slow, address("/nothing"),
		release.Check{Kind: "port"}, release.Check{Kind: "command", Command: `test "$API_KEY" = very-private-4711 && echo "$API_KEY" && cat a`}, release.Check{Kind: "command", Command: "exit 4"}, release.Check{Kind: "command", Command: "sleep 30", Seconds: 1})
	if g := r[0]; !g.OK || g.Easy || g.Status != 200 || !strings.Contains(g.Text, "host=shop.example.org proto=https") || strings.Contains(g.Text, "4711") { // T01
		t.Errorf("health: %+v", g)
	}
	if g := r[1]; g.OK || g.Why != "redirect" || g.To != "/login" { // T02, without what follows "?"
		t.Errorf("redirect: %+v", g)
	}
	if g := r[2]; g.OK || !strings.HasPrefix(g.To, "http://other.example.org") || strings.Contains(g.To, "token") {
		t.Errorf("away: %+v", g)
	}
	if !r[3].Database || r[3].OK || r[3].Status != 503 || !r[4].Database { // T03
		t.Errorf("database: %+v %+v", r[3], r[4])
	}
	if g := r[5]; g.OK || g.Why != "word" || len(g.Text) > textMax+10 { // at most 64 KB are read
		t.Errorf("large: %s %d", g.Why, len(g.Text))
	}
	if r[6].Why != "word" || !r[7].OK || r[8].Why != "time" || r[9].Why != "status" || r[9].Database { // T08
		t.Errorf("%+v", r[6:10])
	}
	if !r[10].OK || !r[11].OK || strings.Contains(r[11].Text, "4711") || r[12].Why != "exit" || r[12].Status != 4 || r[13].Why != "time" {
		t.Errorf("%+v", r[10:])
	}
	caught.Range(func(k, _ any) bool { t.Errorf("asked elsewhere: %v", k); return true })
	for _, k := range []release.Check{{Kind: "address", Path: "//evil.example", Seconds: 0}, {Kind: "address", Path: "@evil.example/", Seconds: 5}, {Kind: "x", Seconds: 5}, {Kind: "port", Seconds: 61}} { // T06
		if _, err := m.Check(bg, release.CheckIn{UnitIn: x.UnitIn, Plan: x.Plan, Port: x.Port, Checks: []release.Check{k}}); code(err) == "" {
			t.Errorf("%+v", k)
		}
	}
	_, err = m.Stop(bg, x.UnitIn)
	ok(t, err)
	if r := check(t, m, x, address("/health"), release.Check{Kind: "port"}); r[0].Why != "refused" || r[1].Why != "refused" {
		t.Errorf("stopped: %+v", r)
	}
}

func TestDEP08_T05_PassesTooEasily(t *testing.T) {
	t.Parallel()
	m := module(t)
	st := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	x := start(t, m, in(1, "live"), folder(), st.Digest, map[string]string{"EASY": "1"}, nil)
	r := check(t, m, x, release.Check{Kind: "address", Path: "/some"}, release.Check{Kind: "address", Path: "/health", Word: "fine"})
	if !r[0].OK || !r[0].Easy || !r[1].OK || r[1].Easy {
		t.Errorf("%+v", r)
	}
}

// Another program takes the promised port between the choice and the start and
// answers in the place of the release.
func TestDEPR1_AForeignAnswerProvesNothing(t *testing.T) {
	t.Parallel()
	m := module(t)
	st := store(t, m, 1, "", folder(), files(map[string]string{"a": "1"}))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	ok(t, err)
	asked := make(chan string, 100)
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked <- r.URL.Path; fmt.Fprint(w, "fine") }), ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(l) }()
	defer s.Close()
	x := release.StartIn{UnitIn: in(1, "live"), Plan: folder(), Digest: st.Digest, Port: l.Addr().(*net.TCPAddr).Port, Values: map[string]string{"STAY": "1"}}
	both := []release.Check{{Kind: "address", Path: "/health", Seconds: 5}, {Kind: "port", Seconds: 5}}
	refused := func(what string) {
		t.Helper()
		for _, r := range check(t, m, x, both...) {
			if r.OK || r.Why != "refused" {
				t.Errorf("%s: %+v", what, r)
			}
		}
		if len(asked) > 0 {
			t.Errorf("%s: a stranger was asked", what)
		}
	}
	refused("nothing was started") // also where nobody can tell who listens
	if _, err := m.Start(bg, x); code(err) != "DEP-PORT" {
		t.Fatalf("%v", err)
	}
	if !listensKnown {
		t.Skip("only Linux tells who listens")
	}
	// Past the look at the port, as if the stranger had come a moment later.
	j := job{in: x.UnitIn, kind: running, title: "x", plan: x.Plan, command: x.Plan.Start, port: x.Port, values: x.Values}
	ok(t, m.begin(bg, j, x.Digest, nil))
	d, _ := m.Units.Dir(unitID(running, x.UnitIn))
	until(t, "its failure", func() bool { l, _ := unit.Tail(d, 9); return strings.Contains(show(l), "address already in use") })
	time.Sleep(600 * time.Millisecond) // for the list of ports
	for len(asked) > 0 {
		<-asked // the keeper looks whether the port answers
	}
	if !m.state(x.UnitIn).Running() {
		t.Fatal("the test proves nothing")
	}
	refused("the release runs without its port")
}

// A server that is asked a second time often drops its open requests.
func TestDEP07_AskedToEndOnlyOnce(t *testing.T) {
	t.Parallel()
	m := module(t)
	p := folder()
	p.Start = `n=0; trap 'n=$((n+1)); echo asked' TERM; echo up; while [ $n = 0 ]; do sleep 0.1; done; i=0; while [ $i -lt 5 ]; do sleep 0.1; i=$((i+1)); done`
	s := store(t, m, 1, "", p, files(map[string]string{"a": "1"}))
	for i := range 5 {
		u := in(1, fmt.Sprintf("e%d", i))
		_, err := m.Start(bg, release.StartIn{UnitIn: u, Plan: p, Digest: s.Digest, Port: freePort(t)})
		ok(t, err)
		d, _ := m.Units.Dir(unitID(running, u))
		until(t, "up", func() bool { l, _ := unit.Tail(d, 9); return strings.Contains(show(l), `"up"`) })
		_, err = m.Stop(bg, u)
		ok(t, err)
		if l, _ := unit.Tail(d, 50); strings.Count(show(l), `"asked"`) != 1 {
			t.Errorf("%s", show(l))
		}
	}
}

func TestDEP07_RealNode(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no Node.js here")
	}
	m := module(t)
	dir := filepath.Join(m.Runtimes.Root, "node", "22.0.0")
	put(t, dir, map[string]string{".nova-runtime.json": `{"lang":"node","version":"22.0.0"}`, "bin/.x": ""})
	ok(t, os.Symlink(node, dir+"/bin/node"))
	p := folder()
	p.Start, p.Runtimes = "exec node server.js", []release.Runtime{{Lang: "node", Version: "22.0.0"}}
	s := store(t, m, 1, "", p, files(map[string]string{"server.js": `const s=require('http').createServer((q,r)=>setTimeout(()=>r.end('mode '+process.env.NODE_ENV),q.url=='/slow'?1000:0)).listen(process.env.PORT,process.env.HOST);process.on('SIGTERM',()=>s.close(()=>process.exit(0)))`}))
	x := start(t, m, in(1, "live"), p, s.Digest, nil, nil)
	r := check(t, m, x, release.Check{Kind: "address", Path: "/", Word: "mode production"})
	if !r[0].OK || !r[0].Easy {
		t.Errorf("%+v", r)
	}
	answer := make(chan string, 1)
	go func() { answer <- get(x.Port, "/slow") }()
	time.Sleep(300 * time.Millisecond)
	_, err = m.Stop(bg, x.UnitIn)
	ok(t, err)
	if a := <-answer; a != "mode production" {
		t.Error(a)
	}
}
