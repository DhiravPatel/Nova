package dep

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/builder/relocate"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
)

func TestDEP18_T01_StaticSite(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", static("assets"), files(map[string]string{"index.html": "<h1>x", "assets/a-1.js": "1"}))
	dir := string(s.Folder)
	if dir != filepath.Join(m.Root, app, rel(1)) || s.Files != 2 || s.Bytes != 6 || !s.Single || len(s.Digest) != 64 || text(dir, "assets/a-1.js") != "1" {
		t.Fatalf("%+v", s)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o555 {
		t.Error(st.Mode())
	}
	if st, _ := os.Stat(dir + "/index.html"); st.Mode().Perm() != 0o444 {
		t.Error(st.Mode())
	}
	if os.Getuid() != 0 && os.WriteFile(dir+"/new", nil, 0o600) == nil {
		t.Error("a release can be changed")
	}
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: static()}, bytes.NewReader(files(map[string]string{"index.html": "2"}))); code(err) != "DEP-STORED" || text(dir, "index.html") != "<h1>x" {
		t.Errorf("stored twice: %v", err)
	}
	// Two pages are not one application.
	if s := store(t, m, 2, "", static(), files(map[string]string{"index.html": "x", "b.html": "y", "a.js": ""})); s.Single {
		t.Error("single")
	}
	// Plain files come as the whole repository.
	p := release.Plan{Style: release.Static, Method: release.Plain, Dir: "site", Output: "public"}
	s = store(t, m, 3, "", p, files(map[string]string{"index.html": "wrong", "site/public/index.html": "right", "site/notes": "x"}))
	if text(string(s.Folder), "index.html") != "right" || there(string(s.Folder), "site") {
		t.Errorf("%+v", s)
	}
}

func TestDEP18_T02_NoStartPage(t *testing.T) {
	t.Parallel()
	m := module(t)
	_, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: static()}, bytes.NewReader(files(map[string]string{"build/index.html": "x", "readme": "y"})))
	if f := fault.From(err); f == nil || f.Code != "DEP-18-E1" || show(f.Data["folders"]) != `["build"]` {
		t.Fatalf("%+v", f)
	}
	onlyNotes(t, m)
}

// onlyNotes: a failed attempt leaves nothing behind.
func onlyNotes(t *testing.T, m *Module) {
	t.Helper()
	l, _ := os.ReadDir(filepath.Join(m.Root, app))
	for _, e := range l {
		if e.Name() != notes {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}

func TestDEP18_T03_FormerFilesStayForADay(t *testing.T) {
	t.Parallel()
	m := module(t)
	now := time.Now()
	m.Now = func() time.Time { return now }
	p := static("assets")
	store(t, m, 1, "", p, files(map[string]string{"index.html": "1", "assets/a-1.js": "one", "assets/deep/b-1.js": "b", "assets/same.js": "old"}))
	alone := store(t, m, 9, "", p, files(map[string]string{"index.html": "2", "assets/a-2.js": "two", "assets/same.js": "new"}))
	s := store(t, m, 2, rel(1), p, files(map[string]string{"index.html": "2", "assets/a-2.js": "two", "assets/same.js": "new"}))
	dir := string(s.Folder)
	if text(dir, "assets/a-1.js") != "one" || text(dir, "assets/deep/b-1.js") != "b" || text(dir, "assets/same.js") != "new" || s.Files != 3 {
		t.Fatalf("%+v", s)
	}
	if s.Digest != alone.Digest {
		t.Error("borrowed files change the digest")
	}
	a, _ := os.Stat(dir + "/assets/a-1.js")
	b, _ := os.Stat(filepath.Join(m.Root, app, rel(1), "assets/a-1.js"))
	if !os.SameFile(a, b) {
		t.Error("a copy needs room of its own")
	}
	// The third release has them until their own end, not for a further day.
	now = now.Add(20 * time.Hour)
	three := string(store(t, m, 3, rel(2), p, files(map[string]string{"index.html": "3"})).Folder)
	if !there(three, "assets/a-1.js") || !there(three, "assets/a-2.js") {
		t.Fatal("not handed on")
	}
	now = now.Add(5 * time.Hour)
	again(m).tidy(bg)
	if there(dir, "assets/a-1.js") || there(dir, "assets/deep") || there(three, "assets/a-1.js") || !there(three, "assets/a-2.js") || !there(dir, "assets/a-2.js") {
		t.Error("the wrong files were taken away")
	}
	now = now.Add(25 * time.Hour)
	m.tidy(bg)
	if there(three, "assets") {
		t.Error("the folder made for them stays")
	}
	for _, d := range []string{dir, dir + "/assets", three} {
		if st, _ := os.Stat(d); st.Mode().Perm() != 0o555 {
			t.Errorf("%s: %v", d, st.Mode())
		}
	}
}

func TestDEP18_T04_SecretFilesAreLeftOut(t *testing.T) {
	t.Parallel()
	m := module(t)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"
	s := store(t, m, 1, "", static(), archive(file("index.html", "x"), file(".env", "A=1"), file("a/.env.production", "A=1"), file(".env.example", "A="), file(".git/config", "x"), file("a/.GIT/HEAD", "x"),
		file("id_rsa", key), file("cert.pem", key), file("public.pem", "-----BEGIN CERTIFICATE-----"), file(".npmrc", "token"), tar.Header{Name: "copy", Typeflag: tar.TypeLink, Linkname: ".env"}, tar.Header{Name: "to", Typeflag: tar.TypeSymlink, Linkname: ".env"}))
	dir := string(s.Folder)
	for _, n := range []string{".env", "a/.env.production", ".git", "a/.GIT", "id_rsa", "cert.pem", ".npmrc", "copy"} {
		if there(dir, n) || !has(s.Left, n) {
			t.Errorf("%s: there %v, told %v", n, there(dir, n), s.Left)
		}
	}
	if there(dir, "to") || !there(dir, ".env.example") || !there(dir, "public.pem") {
		t.Error("examples and public parts stay, riddles do not")
	}
}

func TestDEPR3_HostileArchives(t *testing.T) {
	m := module(t)
	out := filepath.Join(m.Home, "outside")
	put(t, out, map[string]string{"f": "safe"})
	page := file("index.html", "x")
	link := func(n, to string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeSymlink, Linkname: to} }
	bad := func(name string, b []byte) {
		t.Helper()
		_, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: static()}, bytes.NewReader(b))
		if c := code(err); c != "DEP-UNSAFE" && c != "DEP-DAMAGED" {
			t.Errorf("%s: %q %v", name, c, err)
		}
		if there(filepath.Join(m.Root, app), rel(1)) {
			t.Errorf("%s: stored", name)
		}
		if text(out, "f") != "safe" || there(out, "new") || there(m.Root, "new") {
			t.Fatalf("%s: wrote outside", name)
		}
		onlyNotes(t, m)
	}
	bad("up", archive(page, file("../new", "x")))
	bad("up inside", archive(page, file("a/../../new", "x")))
	bad("absolute", archive(page, file(out+"/new", "x")))
	bad("absolute link", archive(page, link("a", "/etc/passwd")))
	bad("link up", archive(page, link("a", "../../../outside/f")))
	bad("through a link", archive(page, link("a", "../../../outside"), file("a/new", "x")))
	bad("hard link", archive(page, tar.Header{Name: "a", Typeflag: tar.TypeLink, Linkname: "../../../outside/f"}))
	bad("two links", archive(page, link("d/x", ".."), link("d/y", "x/../../outside"), file("d/y/new", "x")))
	bad("device", archive(page, tar.Header{Name: "a", Typeflag: tar.TypeBlock, Devmajor: 8}))
	bad("pipe", archive(page, tar.Header{Name: "a", Typeflag: tar.TypeFifo}))
	bad("name of NOVA", archive(page, file(seeds+"/x", "x")))
	whole := archive(page, file("big", strings.Repeat("x", 9000)))
	bad("cut off", whole[:5000])
	bad("no archive", []byte(strings.Repeat("hello", 500)))

	old := storeLimits
	defer func() { storeLimits = old }()
	storeLimits.Bytes = 5000
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: static()}, bytes.NewReader(whole)); code(err) != "DEP-TOO-LARGE" {
		t.Error(err)
	}
	storeLimits = old
	storeLimits.Files = 3
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: static()}, bytes.NewReader(archive(page, file("a", ""), file("b", ""), file("c", ""), file("d", "")))); code(err) != "DEP-TOO-LARGE" {
		t.Error(err)
	}
	storeLimits = old
	// The rights of the owner of another system do not come along.
	h := file("run", "x")
	h.Mode = 0o6777
	s := store(t, m, 1, "", static(), archive(page, h, link("sub/l", "../index.html")))
	if st, _ := os.Stat(string(s.Folder) + "/run"); st.Mode() != 0o555 {
		t.Error(st.Mode())
	}
}

// slowly gives a few bytes and then waits for the end of the call.
type slowly struct {
	first  []byte
	cancel func()
}

func (s *slowly) Read(p []byte) (int, error) {
	if len(s.first) > 0 {
		n := copy(p, s.first)
		s.first = s.first[n:]
		return n, nil
	}
	s.cancel()
	return 0, errors.New("the caller has gone")
}

func TestDEPR2_InterruptedOrUnfittingStore(t *testing.T) {
	t.Parallel()
	m := module(t)
	ctx, cancel := context.WithCancel(bg)
	_, err := m.Store(ctx, release.StoreIn{App: app, Release: rel(1), Plan: static()}, &slowly{files(map[string]string{"index.html": strings.Repeat("x", 4000)})[:2000], cancel})
	if err == nil {
		t.Fatal("stored")
	}
	onlyNotes(t, m)
	for _, x := range []release.StoreIn{{App: "../../etc", Release: rel(1)}, {App: app, Release: "../x"}, {App: app, Release: rel(1), Former: "../../x"}} {
		x.Plan = static()
		if _, err := m.Store(bg, x, bytes.NewReader(nil)); code(err) == "" {
			t.Errorf("%+v", x)
		}
	}
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: folder("../x")}, bytes.NewReader(nil)); code(err) == "" {
		t.Error("kept folder outside")
	}
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(1), Plan: folder("a/up")}, bytes.NewReader(archive(tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "b"}, file("b/x", "1")))); code(err) == "" {
		t.Error("a kept folder behind a link")
	}
	onlyNotes(t, m)
}

func TestDEPR2_DigestSeesEveryChange(t *testing.T) {
	t.Parallel()
	m := module(t)
	base := map[string]string{"a": "1", "b/c": "2"}
	first := store(t, m, 1, "", folder(), files(base)).Digest
	if store(t, m, 2, "", folder(), files(base)).Digest != first {
		t.Error("the same files have two digests")
	}
	x := file("a", "1")
	x.Mode = 0o755
	for i, a := range [][]byte{files(map[string]string{"a": "2", "b/c": "2"}), files(map[string]string{"A": "1", "b/c": "2"}), archive(x, file("b/c", "2")), archive(file("a", "1"), file("b/c", "2"), tar.Header{Name: "d", Typeflag: tar.TypeDir}), archive(file("a", "1"), file("b/c", "2"), tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "a"})} {
		if store(t, m, 10+i, "", folder(), a).Digest == first {
			t.Errorf("change %d has the same digest", i)
		}
	}
}

func TestDEP01_PackagesFromLockFiles(t *testing.T) {
	t.Parallel()
	m := module(t)
	s := store(t, m, 1, "", folder(), files(map[string]string{"package-lock.json": `{"packages":{"":{"version":"1"},"node_modules/next":{"version":"16.0.1"},"node_modules/a/node_modules/next":{"version":"1.0.0"},"node_modules/@x/y":{"version":"2.0.0"}}}`}))
	if len(s.Packages) != 2 || s.Packages["next"] != "16.0.1" || s.Packages["@x/y"] != "2.0.0" {
		t.Error(s.Packages)
	}
	for i, x := range []struct{ name, text, key, want string }{
		{"pnpm-lock.yaml", "packages:\n\n  '@x/y@2.1.0':\n    resolution: {}\n\n  next@16.0.1(react@19):\n    resolution: {}\n", "@x/y", "2.1.0"},
		{"yarn.lock", "\"@x/y@^2.0.0\":\n  version \"2.2.0\"\n\nnext@16:\n  version \"16.0.1\"\n", "next", "16.0.1"},
		{"requirements.txt", "Flask_Login==0.6.3 ; python_version > '3'\nrequests>=2\nuvicorn[standard]==0.30.0\n", "flask-login", "0.6.3"},
		{"uv.lock", "[[package]]\nname = \"flask\"\nversion = \"3.1.0\"\n", "flask", "3.1.0"},
	} {
		if s := store(t, m, 10+i, "", folder(), files(map[string]string{x.name: x.text})); s.Packages[x.key] != x.want {
			t.Errorf("%s: %v", x.name, s.Packages)
		}
	}
}

func TestDEP04_CacheGiveTakeClear(t *testing.T) {
	t.Parallel()
	m := module(t)
	give := func() string {
		var b bytes.Buffer
		ok(t, m.CacheGive(bg, release.CacheIn{App: app}, &b))
		return b.String()
	}
	if give() != "" {
		t.Error("something from nothing")
	}
	if n, err := m.CacheTake(bg, release.CacheIn{App: app, MaxMB: 1}, strings.NewReader("one")); n != 3 || err != nil || give() != "one" {
		t.Fatal(n, err)
	}
	// Cut off: the former one stays.
	if _, err := m.CacheTake(bg, release.CacheIn{App: app, MaxMB: 1}, io.MultiReader(strings.NewReader("two"), &slowly{cancel: func() {}})); err == nil || give() != "one" {
		t.Error("half a store was kept")
	}
	if n, err := m.CacheTake(bg, release.CacheIn{App: app, MaxMB: 1}, bytes.NewReader(make([]byte, 1<<20+1))); n != 0 || err != nil || give() != "" {
		t.Error("over the limit", n, err)
	}
	_, _ = m.CacheTake(bg, release.CacheIn{App: app, MaxMB: 1}, strings.NewReader("three"))
	ok(t, m.CacheClear(release.CacheIn{App: app}))
	if give() != "" || m.CacheClear(release.CacheIn{App: app}) != nil || code(m.CacheClear(release.CacheIn{App: "../x"})) == "" {
		t.Error("clear")
	}
}

// pythonHere makes the Python of this computer a version of NOVA.
func pythonHere(t *testing.T, m *Module) (version, dir string) {
	t.Helper()
	p, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no Python here")
	}
	out, err := exec.Command(p, "-c", "import sys,os;print('.'.join(map(str,sys.version_info[:3])));print(os.path.realpath(sys.executable))").Output()
	if err != nil {
		t.Skip("no Python here")
	}
	l := strings.Fields(string(out))
	dir = filepath.Join(m.Runtimes.Root, "python", l[0])
	put(t, dir, map[string]string{".nova-runtime.json": `{"lang":"python","version":"` + l[0] + `"}`, "bin/.x": ""})
	for _, n := range []string{"python3", "python"} {
		if err := os.Symlink(l[1], filepath.Join(dir, "bin", n)); err != nil {
			t.Fatal(err)
		}
	}
	return l[0], dir
}

func TestDEP01_RealPythonEnvironmentIsMoved(t *testing.T) {
	t.Parallel()
	m := module(t)
	version, dir := pythonHere(t, m)
	p := folder()
	p.Runtimes = []release.Runtime{{Lang: "python", Version: version}}
	p.Start = "exec .venv/bin/python app.py"
	src := filepath.Join(m.Home, "build")
	put(t, src, map[string]string{"app.py": "import sys\nprint(sys.prefix)\n"})
	if out, err := exec.Command(dir+"/bin/python3", "-m", "venv", "--without-pip", src+"/.venv").CombinedOutput(); err != nil {
		t.Skipf("no venv here: %s", out)
	}
	put(t, src, map[string]string{".venv/bin/tool": "#!" + src + "/.venv/bin/python\nimport sys\nprint('tool', sys.prefix)\n"})
	_ = os.Chmod(src+"/.venv/bin/tool", 0o755)
	cfg := regexp.MustCompile(`(?m)^home = .*$`).ReplaceAllString(text(src, ".venv/pyvenv.cfg"), "home = "+dir+"/bin")
	put(t, src, map[string]string{".venv/pyvenv.cfg": cfg})
	// As if it had been made by the Builder, at its place and with its Python.
	ok(t, relocate.Relocate(src, src, builder.AppDir(p)))
	ok(t, relocate.Relocate(src, dir, builder.RuntimeDir("python")))
	l := []tar.Header{}
	_ = filepath.Walk(src, func(f string, st os.FileInfo, _ error) error {
		n, _ := filepath.Rel(src, f)
		if st.Mode().IsRegular() {
			h := file(n, text(src, n))
			h.Mode = int64(st.Mode().Perm())
			l = append(l, h)
		}
		return nil
	})
	store(t, m, 1, "", p, archive(l...))
	got := []string{}
	ok(t, m.Once(bg, release.OnceIn{UnitIn: in(1, "live"), Plan: p, Step: release.Step{ID: "x", Command: ".venv/bin/python app.py && .venv/bin/tool"}, Limit: time.Minute}, func(n release.News) error {
		for _, x := range n.Lines {
			got = append(got, x.Text)
		}
		return nil
	}))
	want := filepath.Join(m.Root, app, rel(1), ".venv")
	if !has(got, want) || !has(got, "tool "+want) {
		t.Errorf("%q", got)
	}
	// Without the version nothing pretends to work.
	p.Runtimes[0].Version = "3.1.1"
	if _, err := m.Store(bg, release.StoreIn{App: app, Release: rel(2), Plan: p}, bytes.NewReader(archive(l...))); code(err) != "DEP-NO-RUNTIME" {
		t.Error(err)
	}
}

func TestDEP02_RuntimeArchive(t *testing.T) {
	t.Parallel()
	m := module(t)
	d := filepath.Join(m.Runtimes.Root, "node", "22.1.0")
	put(t, d, map[string]string{".nova-runtime.json": `{"lang":"node","version":"22.1.0"}`, "bin/node": "x", "lib/a": "y"})
	_ = os.Symlink("../lib/a", d+"/bin/npm")
	_ = syscall.Mkfifo(d+"/lib/pipe", 0o600)
	var b bytes.Buffer
	ok(t, m.Runtime(bg, release.Runtime{Lang: "node", Version: "22.1.0"}, &b))
	names := []string{}
	for r := tar.NewReader(&b); ; {
		h, err := r.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
	}
	if show(names) != `["bin/","bin/node","bin/npm","lib/","lib/a"]` {
		t.Error(names)
	}
	for _, x := range []release.Runtime{{Lang: "node", Version: "22.1.1"}, {Lang: "node", Version: "../.."}, {Lang: "../..", Version: "1"}} {
		if err := m.Runtime(bg, x, io.Discard); code(err) != "DEP-NO-RUNTIME" {
			t.Errorf("%+v %v", x, err)
		}
	}
}
