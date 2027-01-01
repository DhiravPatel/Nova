package weak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func folder(t testing.TB, files map[string]string) *safefs.Dir {
	t.Helper()
	dir := t.TempDir()
	for n, c := range files {
		p := filepath.Join(dir, n)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(c), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func find(t *testing.T, l []Package, name string) Package {
	t.Helper()
	i := slices.IndexFunc(l, func(p Package) bool { return p.Name == name })
	if i < 0 {
		t.Fatalf("%s is missing in %d packages", name, len(l))
	}
	return l[i]
}

const manifest = `{"name":"x","version":"1.0.0","dependencies":{"express":"4.17.1","lod":"npm:lodash@4.17.15"},"devDependencies":{"mkdirp":"0.5.1"}}`

// The files in testdata were written by the package managers themselves for
// the same small project.
func TestRUN08_T01_EveryLockFileSaysTheSame(t *testing.T) {
	for file, manager := range map[string]string{"package-lock.json": "npm", "pnpm-lock.yaml": "pnpm", "pnpm7/pnpm-lock.yaml": "pnpm", "yarn.lock": "yarn", "yarn4/yarn.lock": "yarn", "bun.lock": "bun"} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", file))
			if err != nil {
				t.Fatal(err)
			}
			l := Read(folder(t, map[string]string{"package.json": manifest, filepath.Base(file): string(b)}), nil)
			if len(l) != 1 || l[0].Manager != manager || l[0].Problem != "" || len(l[0].Packages) < 45 {
				t.Fatalf("%d lists, %+v", len(l), l)
			}
			p := l[0].Packages
			if x := find(t, p, "express"); !x.Direct || x.Dev || x.Version != "4.17.1" || x.Private || x.Through != nil {
				t.Errorf("%+v", x)
			}
			if x := find(t, p, "lodash"); !x.Direct || x.Dev || x.Version != "4.17.15" || x.Private {
				t.Errorf("an alias: %+v", x)
			}
			if x := find(t, p, "minimist"); x.Direct || !x.Dev || x.Version != "0.0.8" || !slices.Equal(x.Through, []string{"mkdirp"}) {
				t.Errorf("%+v", x)
			}
			if x := find(t, p, "qs"); x.Direct || x.Dev || !slices.Equal(x.Through, []string{"express"}) {
				t.Errorf("%+v", x)
			}
		})
	}
}

func TestRUN08_OldFormOfNpm(t *testing.T) {
	l := Read(folder(t, map[string]string{"package-lock.json": `{"lockfileVersion":1,"requires":true,"dependencies":{
		"a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz","requires":{"b":"^2"},"dependencies":{"b":{"version":"2.0.0","resolved":"https://registry.npmjs.org/b/-/b-2.0.0.tgz"}}},
		"b":{"version":"1.0.0","resolved":"https://registry.npmjs.org/b/-/b-1.0.0.tgz","dev":true}}}`}), nil)
	p := l[0].Packages
	if len(p) != 3 || p[1].Version != "1.0.0" || !p[1].Dev || p[2].Dev {
		t.Fatalf("%+v", p)
	}
}

func TestRUN08_PrivateNamesStayHere(t *testing.T) {
	lock := `{"lockfileVersion":3,"packages":{"":{"dependencies":{"a":"1","@firm/b":"1","c":"1","@firm/d":"1"}},
		"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"},
		"node_modules/@firm/b":{"version":"1.0.0","resolved":"https://npm.firm.example/b.tgz"},
		"node_modules/c":{"version":"1.0.0","resolved":"git+ssh://git@github.com/firm/c.git#abc"},
		"node_modules/@firm/d":{"version":"1.0.0"}}}`
	names := func(l []Lock) (out []string) {
		for _, p := range l[0].Packages {
			if !p.Private {
				out = append(out, p.Name)
			}
		}
		return out
	}
	if n := names(Read(folder(t, map[string]string{"package-lock.json": lock, ".npmrc": "@firm:registry=https://npm.firm.example/\n"}), nil)); !slices.Equal(n, []string{"a"}) {
		t.Error(n)
	}
	// The same said in the folder of the person.
	home := folder(t, map[string]string{".npmrc": "registry = https://npm.firm.example/\n"})
	if n := names(Read(folder(t, map[string]string{"package-lock.json": lock}), home)); !slices.Equal(n, []string{"a"}) {
		t.Error(n)
	}
	for _, x := range []map[string]string{
		{"requirements.txt": "--extra-index-url https://pypi.firm.example/simple\na==1.0\n"},
		{"Pipfile.lock": `{"_meta":{"sources":[{"name":"firm","url":"https://pypi.firm.example/simple"}]},"default":{"a":{"version":"==1.0","index":"firm"}},"develop":{}}`},
		{"uv.lock": "version = 1\n[[package]]\nname = \"a\"\nversion = \"1.0\"\nsource = { registry = \"https://pypi.firm.example/simple\" }\n"},
		{"poetry.lock": "[[package]]\nname = \"a\"\nversion = \"1.0\"\n\n[package.source]\ntype = \"legacy\"\nurl = \"https://pypi.firm.example/simple\"\n"},
		{"yarn.lock": "a@^1:\n  version \"1.0.0\"\n  resolved \"https://npm.firm.example/a.tgz#1\"\n"},
		{"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      a:\n        specifier: x\n        version: 1.0.0\npackages:\n  a@1.0.0:\n    resolution: {tarball: https://npm.firm.example/a.tgz, integrity: sha512-x}\nsnapshots:\n  a@1.0.0: {}\n"},
	} {
		l := Read(folder(t, x), nil)
		if len(l) != 1 || len(l[0].Packages) != 1 || !l[0].Packages[0].Private {
			t.Errorf("%v: %+v", x, l)
		}
	}
	pip := folder(t, map[string]string{".config/pip/pip.conf": "[global]\nindex-url = https://pypi.firm.example/simple\n"})
	if l := Read(folder(t, map[string]string{"requirements.txt": "a==1.0\n"}), pip); !l[0].Packages[0].Private {
		t.Error("the settings of pip were not read")
	}
}

func TestRUN08_ListsOfPython(t *testing.T) {
	check := func(l []Lock, manager string) {
		t.Helper()
		if len(l) != 1 || l[0].Manager != manager || l[0].Problem != "" {
			t.Fatalf("%+v", l)
		}
		p := l[0].Packages
		if x := find(t, p, "jinja2"); !x.Direct || x.Dev || x.Version != "2.11.2" {
			t.Errorf("%s: %+v", manager, x)
		}
		if x := find(t, p, "markupsafe"); x.Direct || x.Dev || !slices.Equal(x.Through, []string{"jinja2"}) {
			t.Errorf("%s: %+v", manager, x)
		}
		if manager != "pip" {
			if x := find(t, p, "pytest"); !x.Dev {
				t.Errorf("%s: %+v", manager, x)
			}
		}
	}
	check(Read(folder(t, map[string]string{"requirements.txt": "# made by pip-compile\njinja2==2.11.2 \\\n    --hash=sha256:aa \\\n    --hash=sha256:bb\n    # via -r requirements.in\nmarkupsafe==1.1.1\n    # via jinja2\nflask>=2\n-e .\n"}), nil), "pip")
	pkg := func(n, v, more string) string {
		return fmt.Sprintf("[[package]]\nname = %q\nversion = %q\n%s\n", n, v, more)
	}
	src := "source = { registry = \"https://pypi.org/simple\" }"
	check(Read(folder(t, map[string]string{"uv.lock": "version = 1\nrequires-python = \">=3.12\"\n\n" +
		pkg("x", "0.1.0", "source = { virtual = \".\" }\ndependencies = [\n    { name = \"jinja2\" }, # note\n]\n\n[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n\n[package.metadata]\nrequires-dist = [{ name = \"jinja2\", specifier = \"==2.11.2\" }]\n") +
		pkg("jinja2", "2.11.2", src+"\ndependencies = [\n    { name = \"markupsafe\" },\n]\nsdist = { url = \"https://files.pythonhosted.org/x\", hash = \"sha256:aa\", size = 257605 }\nwheels = [\n    { url = \"https://files.pythonhosted.org/y\", size = 125699 },\n]") +
		pkg("markupsafe", "1.1.1", src) + pkg("pytest", "8.0.0", src)}), nil), "uv")
	check(Read(folder(t, map[string]string{"pyproject.toml": "[tool.poetry.dependencies]\npython = \"^3.12\"\njinja2 = \"2.11.2\"\n[tool.poetry.group.dev.dependencies]\npytest = \"*\"\n",
		"poetry.lock": pkg("jinja2", "2.11.2", "description = \"a \\\"b\\\"\"\ngroups = [\"main\"]\nfiles = [\n    {file = \"a\", hash = \"b\"},\n]\n\n[package.dependencies]\nMarkupSafe = \">=0.23\"\n\n[package.extras]\ni18n = [\"Babel (>=0.8)\"]\n") +
			pkg("markupsafe", "1.1.1", "groups = [\"main\"]") + pkg("pytest", "8.0.0", "groups = [\"dev\"]") + "[metadata]\nlock-version = \"2.1\"\n"}), nil), "poetry")
	l := Read(folder(t, map[string]string{"Pipfile.lock": `{"_meta":{"sources":[{"name":"pypi","url":"https://pypi.org/simple"}]},"default":{"jinja2":{"version":"==2.11.2","index":"pypi"}},"develop":{"pytest":{"version":"==8.0.0"}}}`}), nil)
	if p := l[0].Packages; len(p) != 2 || p[0].Dev || p[0].Private || !p[1].Dev {
		t.Errorf("%+v", p)
	}
	if l = Read(folder(t, map[string]string{"requirements.txt": "a==1.0\nb>=1\nc\n-r more.txt\n-r ../../etc/passwd\n", "more.txt": "d==2.0\n"}), nil); l[0].Loose != 2 || len(l[0].Packages) != 2 {
		t.Errorf("%+v", l)
	}
}

// RUN-08-T05: files that somebody wrote on purpose.
func TestRUN08_T05_HostileFiles(t *testing.T) {
	for n, s := range map[string]string{
		"package-lock.json": `{"packages":`, "pnpm-lock.yaml": "a: [", "bun.lock": `{"packages":{"a":[]}}`, "yarn.lock": "garbage", "poetry.lock": "[[package", "uv.lock": "a = [[[[", "Pipfile.lock": "[]",
	} {
		l := Read(folder(t, map[string]string{n: s}), nil)
		if len(l) != 1 || l[0].Problem != "unreadable" || l[0].Packages == nil {
			t.Errorf("%s: %+v", n, l)
		}
	}
	if l := Read(folder(t, map[string]string{"bun.lockb": "\x00\x01"}), nil); len(l) != 1 || l[0].Problem != "binary" {
		t.Errorf("%+v", l)
	}
	// Names and versions that are none are never sent or shown, and circles end.
	l := Read(folder(t, map[string]string{"package-lock.json": `{"packages":{"":{"dependencies":{"a":"1"}},
		"node_modules/a":{"version":"1.0.0","dependencies":{"b":"1"}},"node_modules/b":{"version":"1.0.0","dependencies":{"a":"1"}},
		"node_modules/../../x":{"version":"1.0.0"},"node_modules/c":{"version":"1 0;rm"},"node_modules/<script>":{"version":"1.0.0"}}}`}), nil)
	if len(l[0].Packages) != 2 {
		t.Errorf("%+v", l[0].Packages)
	}
	deep := strings.Repeat("a = { ", 100000)
	if _, err := toml(deep); err == nil {
		t.Error("without an end")
	}
	if err := os.Symlink("/etc/passwd", "x"); err == nil {
		_ = os.Remove("x")
	}
	d := folder(t, nil)
	p, _ := d.Path()
	_ = os.Symlink("/etc/passwd", filepath.Join(string(p), "requirements.txt"))
	if l := Read(d, nil); len(l) != 0 {
		t.Errorf("a link was followed: %+v", l)
	}
}

func TestRUN08_OrderOfVersions(t *testing.T) {
	for eco, l := range map[string][]string{
		NPM:  {"x", "0.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.2.3", "1.10.0"},
		PyPI: {"x", "1.0.dev1", "1.0a1", "1.0a2.dev1", "1.0a2", "1.0b1", "1.0rc1", "1.0", "1.0.post1", "1.0.1", "1.10", "1!0.5"},
	} {
		for i := range l {
			for j := range l {
				if c := Compare(eco, l[i], l[j]); c < 0 != (i < j) || c > 0 != (i > j) {
					t.Errorf("%s: %s and %s: %d", eco, l[i], l[j], c)
				}
			}
		}
	}
	if Compare(PyPI, "1.0", "1.0.0") != 0 || Compare(PyPI, "1.0-rc1", "1.0c1") != 0 || Compare(NPM, "v1.0.0+5", "1.0.0") != 0 {
		t.Error("the same version in two forms")
	}
	for v, want := range map[string]float64{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H": 9.8, "CVSS:3.1/AV:N/AC:L/PR:H/UI:N/S:U/C:H/I:H/A:H": 7.2, "CVSS:3.0/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N": 6.1, "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N": 0} {
		if f, ok := score(v); !ok || f != want {
			t.Errorf("%s: %v", v, f)
		}
	}
	if _, ok := score("CVSS:3.1/AV:N"); ok {
		t.Error("half a vector")
	}
}

// fake is a stand-in for OSV and CISA.
type fake struct {
	*httptest.Server
	vulns map[string]string   // description by name
	hits  map[string][]string // "name version" to names
	sent  atomic.Value        // last question
	reads atomic.Int32
	down  atomic.Bool
	page  bool
}

func stand(t testing.TB) *fake {
	f := &fake{vulns: map[string]string{}, hits: map[string][]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/querybatch", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Queries []struct {
				Package struct{ Name, Ecosystem string }
				Version string
				Page    string `json:"page_token"`
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		f.sent.Store(q.Queries)
		out := []map[string]any{}
		for _, x := range q.Queries {
			l := f.hits[x.Package.Name+" "+x.Version]
			m := []map[string]string{}
			for i, id := range l {
				if f.page && (i == 0) != (x.Page == "") {
					continue
				}
				m = append(m, map[string]string{"id": id, "modified": "2026-01-01T00:00:00Z"})
			}
			a := map[string]any{"vulns": m}
			if f.page && len(l) > 1 && x.Page == "" {
				a["next_page_token"] = "more"
			}
			out = append(out, a)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	})
	mux.HandleFunc("GET /v1/vulns/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.reads.Add(1)
		v, ok := f.vulns[r.PathValue("id")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(v))
	})
	mux.HandleFunc("GET /kev", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"dateReleased":"2026-12-31T16:00:17Z","vulnerabilities":[{"cveID":"CVE-2021-23337","dateAdded":"2026-02-03"}]}`))
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fake) source(dir string) *Source {
	s := New(dir)
	s.OSV, s.KEV = f.URL, f.URL+"/kev"
	return s
}

func vuln(id, name, eco, severity string, aliases []string, events ...string) string {
	ev := []map[string]string{}
	for i := 0; i < len(events); i += 2 {
		ev = append(ev, map[string]string{events[i]: events[i+1]})
	}
	b, _ := json.Marshal(map[string]any{"id": id, "summary": "Problem in " + name, "aliases": aliases, "modified": "2026-01-01T00:00:00.5Z", "database_specific": map[string]any{"severity": severity},
		"affected": []any{map[string]any{"package": map[string]string{"name": name, "ecosystem": eco}, "ranges": []any{map[string]any{"type": "SEMVER", "events": ev}}}}})
	return string(b)
}

func nothing(string, int, int) {}

func TestRUN08_T01_ComparesAndNamesTheSmallestUpgrade(t *testing.T) {
	f := stand(t)
	f.page = true
	f.hits["lodash 4.17.15"] = []string{"GHSA-aaaa", "GHSA-bbbb", "PYSEC-1"}
	f.vulns["GHSA-aaaa"] = vuln("GHSA-aaaa", "lodash", NPM, "HIGH", []string{"CVE-2021-23337"}, "introduced", "0", "fixed", "4.17.21")
	f.vulns["GHSA-bbbb"] = vuln("GHSA-bbbb", "lodash", NPM, "MODERATE", nil, "introduced", "4.0.0", "fixed", "4.17.19")
	// The same weakness from another database, without a severity.
	f.vulns["PYSEC-1"] = vuln("PYSEC-1", "lodash", NPM, "", []string{"CVE-2021-23337"}, "introduced", "0", "fixed", "4.17.21")
	f.hits["left 1.0.0"] = []string{"GHSA-cccc"}
	f.vulns["GHSA-cccc"] = vuln("GHSA-cccc", "left", NPM, "CRITICAL", nil, "introduced", "0")
	f.hits["evil 1.0.0"] = []string{"MAL-2026-1"}
	f.vulns["MAL-2026-1"] = vuln("MAL-2026-1", "evil", NPM, "", nil, "introduced", "0")
	s := f.source(t.TempDir())
	list := []Package{{Eco: NPM, Name: "lodash", Version: "4.17.15"}, {Eco: NPM, Name: "left", Version: "1.0.0"}, {Eco: NPM, Name: "evil", Version: "1.0.0"}, {Eco: NPM, Name: "@firm/secret", Version: "1.0.0", Private: true}, {Eco: NPM, Name: "fine", Version: "1.0.0"}}
	r, err := s.Compare(context.Background(), list, nothing)
	if err != nil {
		t.Fatal(err)
	}
	if r.Asked != 4 || r.Private != 1 || r.Unknown != 0 || r.Offline != "" || len(r.Findings) != 4 {
		t.Fatalf("%+v", r)
	}
	a := r.Findings[0]
	if a.ID != "GHSA-aaaa" || a.Severity != "high" || a.Attacked != "2026-02-03" || a.Fixed != "4.17.21" || a.To != "4.17.21" || !slices.Contains(a.Names, "PYSEC-1") {
		t.Errorf("%+v", a)
	}
	if b := r.Findings[1]; b.Fixed != "4.17.19" || b.To != "4.17.21" || b.Attacked != "" {
		t.Errorf("%+v", b)
	}
	if c := r.Findings[2]; c.Fixed != "" || c.To != "" || c.Severity != "critical" { // RUN-08-T03
		t.Errorf("%+v", c)
	}
	if e := r.Findings[3]; !e.Malicious || e.Severity != "critical" {
		t.Errorf("%+v", e)
	}
	if b, _ := json.Marshal(f.sent.Load()); strings.Contains(string(b), "firm") {
		t.Error("a private name was sent")
	}
	// The second time nothing is read again that has not changed.
	n := f.reads.Load()
	if _, err = s.Compare(context.Background(), list, nothing); err != nil || f.reads.Load() != n {
		t.Errorf("%v, %d more", err, f.reads.Load()-n)
	}
}

func TestRUN08_T02_OldDataAreUsedWithTheirAge(t *testing.T) {
	f := stand(t)
	f.hits["a 1.0.0"] = []string{"GHSA-aaaa"}
	f.vulns["GHSA-aaaa"] = vuln("GHSA-aaaa", "a", NPM, "HIGH", nil, "introduced", "0", "fixed", "2.0.0")
	dir := t.TempDir()
	s := f.source(dir)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return day }
	a, b := Package{Eco: NPM, Name: "a", Version: "1.0.0"}, Package{Eco: NPM, Name: "b", Version: "1.0.0"}
	f.down.Store(true)
	if _, err := s.Compare(context.Background(), []Package{a}, nothing); !errors.Is(err, ErrNever) {
		t.Fatal(err)
	}
	f.down.Store(false)
	if _, err := s.Compare(context.Background(), []Package{a}, nothing); err != nil {
		t.Fatal(err)
	}
	f.down.Store(true)
	s = f.source(dir) // after a restart
	s.Now = func() time.Time { return day.AddDate(0, 0, 9) }
	r, err := s.Compare(context.Background(), []Package{a, b}, nothing)
	if err != nil || !r.At.Equal(day) || r.Offline == "" || len(r.Findings) != 1 || r.Asked != 1 || r.Unknown != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	// A description that could not be loaded is not silently left out.
	f.down.Store(false)
	f.hits["b 1.0.0"] = []string{"GHSA-gone"}
	if r, err = s.Compare(context.Background(), []Package{a, b}, nothing); err != nil || r.Unknown != 1 || r.Offline == "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRUN08_FixesInSeveralLines(t *testing.T) {
	e := entry{ID: "x"}
	_ = json.Unmarshal([]byte(`{"id":"x","affected":[{"package":{"name":"a","ecosystem":"npm"},"ranges":[{"type":"SEMVER","events":[{"introduced":"3.0.0"},{"fixed":"3.2.0"},{"introduced":"0"},{"fixed":"2.5.0"}]}]},
		{"package":{"name":"other","ecosystem":"npm"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]},
		{"package":{"name":"b","ecosystem":"npm"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"last_affected":"1.0.0"}]}]}]}`), &e)
	for v, want := range map[string]string{"1.0.0": "2.5.0", "3.0.0": "3.2.0", "2.5.0": "", "3.2.0": ""} {
		hit, fixed := e.fix(NPM, "a", v)
		if hit != (want != "") || fixed != want {
			t.Errorf("%s: %v %q", v, hit, fixed)
		}
	}
	if hit, fixed := e.fix(NPM, "b", "1.0.0"); !hit || fixed != "" {
		t.Error(hit, fixed)
	}
	if hit, _ := e.fix(NPM, "b", "1.0.1"); hit {
		t.Error("the last one was 1.0.0")
	}
}

// RUN-08-T07: 2,000 packages in less than five seconds, with an answer of the
// source after 50 ms each and nothing known from before.
func TestRUN08_T07_TwoThousandPackages(t *testing.T) {
	f := stand(t)
	pk := map[string]any{}
	deps := map[string]string{}
	for i := range 2000 {
		n := fmt.Sprintf("p%d", i)
		deps[n] = "1.0.0"
		pk["node_modules/"+n] = map[string]any{"version": "1.0.0", "resolved": "https://registry.npmjs.org/" + n + "/-/x.tgz", "dependencies": map[string]string{fmt.Sprintf("p%d", (i*7+1)%2000): "1"}}
		if i%10 == 0 {
			id := fmt.Sprintf("GHSA-%d", i)
			f.hits[n+" 1.0.0"] = []string{id}
			f.vulns[id] = vuln(id, n, NPM, "HIGH", nil, "introduced", "0", "fixed", "1.0.1")
		}
	}
	pk[""] = map[string]any{"dependencies": deps}
	b, _ := json.Marshal(map[string]any{"packages": pk})
	d := folder(t, map[string]string{"package-lock.json": string(b)})
	h := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(50 * time.Millisecond); h.ServeHTTP(w, r) })
	began := time.Now()
	l := Read(d, nil)
	r, err := f.source(t.TempDir()).Compare(context.Background(), l[0].Packages, nothing)
	took := time.Since(began)
	if err != nil || len(r.Findings) != 200 || r.Asked != 2000 {
		t.Fatalf("%v %d %d", err, len(r.Findings), r.Asked)
	}
	t.Log(took)
	if took > 5*time.Second {
		t.Errorf("took %s", took)
	}
}

func FuzzLocks(f *testing.F) {
	for _, n := range []string{"yarn.lock", "bun.lock", "pnpm-lock.yaml"} {
		b, _ := os.ReadFile("testdata/" + n)
		f.Add(b)
	}
	f.Add([]byte("[[package]]\nname = \"a\"\n"))
	f.Fuzz(func(_ *testing.T, b []byte) {
		r := registry{public: true}
		for _, fn := range []func([]byte) (*graph, int, error){r.npm, r.pnpm, r.bun, uv, pipenv, func(b []byte) (*graph, int, error) { return r.yarn(b, []byte(manifest)) }, func(b []byte) (*graph, int, error) { return poetry(b, b) }} {
			if g, _, err := fn(b); err == nil {
				g.packages("x", "x")
			}
		}
	})
}
