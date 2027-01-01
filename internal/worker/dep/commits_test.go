package dep

import (
	"archive/tar"
	"bytes"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const chenSecret = "right-secret-4711"

func gitModule(t *testing.T) *Module {
	t.Helper()
	m := module(t)
	if m.Git.Git == "" {
		t.Skip("no git here")
	}
	return m
}

// sh runs git as a person in a terminal would.
func sh(t *testing.T, m *Module, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(m.Git.Git, args...)
	c.Dir = dir
	c.Env = append([]string{"HOME=" + m.Home, "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=Sam", "GIT_AUTHOR_EMAIL=sam@example.org", "GIT_COMMITTER_NAME=Sam", "GIT_COMMITTER_EMAIL=sam@example.org", "GIT_ALLOW_PROTOCOL=file:https"}, m.Git.Env...)
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func commit(t *testing.T, m *Module, dir, message string, f map[string]string) string {
	t.Helper()
	put(t, dir, f)
	sh(t, m, dir, "add", "-A")
	sh(t, m, dir, "commit", "-q", "--allow-empty", "-m", message)
	return sh(t, m, dir, "rev-parse", "HEAD")
}

func repo(t *testing.T, m *Module, name string, f map[string]string) (dir, first string) {
	t.Helper()
	dir = filepath.Join(m.Home, name)
	_ = os.MkdirAll(dir, 0o755)
	sh(t, m, dir, "init", "-q", "-b", "main")
	return dir, commit(t, m, dir, "first", f)
}

func source(m *Module, dir, id string) (map[string]*tar.Header, map[string]string, error) {
	var b bytes.Buffer
	if err := m.Source(bg, release.SourceIn{Dir: safefs.Name(dir), Commit: id}, &b); err != nil {
		return nil, nil, err
	}
	heads, texts := map[string]*tar.Header{}, map[string]string{}
	for r := tar.NewReader(&b); ; {
		h, err := r.Next()
		if err != nil {
			return heads, texts, nil //nolint:nilerr // the end
		}
		var c bytes.Buffer
		_, _ = c.ReadFrom(r)
		heads[h.Name], texts[h.Name] = h, c.String()
	}
}

func TestDEPR5_SourceIsExactlyTheCommit(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	dir, id := repo(t, m, "shop", map[string]string{"a.txt": "one\n", "b/c": "two", "ä ö": "x", ".gitattributes": "secret.txt export-ignore\na.txt text eol=crlf ident filter=evil\n", "secret.txt": "$Id$"})
	_ = os.Symlink("a.txt", dir+"/link")
	_ = os.Chmod(dir+"/b/c", 0o755)
	id2 := commit(t, m, dir, "second", nil)
	put(t, dir, map[string]string{"a.txt": "changed, in no commit", "new": "x", ".env": "A=1"})
	h, c, err := source(m, dir, id2)
	ok(t, err)
	if c["a.txt"] != "one\n" || c["b/c"] != "two" || h["b/c"].Mode != 0o755 || c["ä ö"] != "x" || c["secret.txt"] != "$Id$" || h["link"].Linkname != "a.txt" || len(h) != 6 {
		t.Errorf("%v", c)
	}
	if _, _, err := source(m, dir, strings.Repeat("1", 40)); code(err) != "GIT-NO-VERSION" {
		t.Error(err)
	}
	if _, _, err := source(m, dir, "main"); code(err) == "" {
		t.Error("a name is not exact")
	}
	if _, c, _ := source(m, dir, id); c["link"] != "" || len(c) != 5 {
		t.Errorf("the first one: %v", c)
	}
}

func TestDEPR5_SourceLargeFilesAndModules(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 123456789\n"
	dir, id := repo(t, m, "large", map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n", "film.bin": pointer})
	if _, _, err := source(m, dir, id); code(err) != "DEP-LARGE-FILES" || show(fault.From(err).Data["files"]) != `["film.bin"]` {
		t.Errorf("%v", err)
	}
	inner, _ := repo(t, m, "inner", map[string]string{"lib.js": "lib"})
	outer, _ := repo(t, m, "outer", map[string]string{"a": "1"})
	sh(t, m, outer, "submodule", "--quiet", "add", inner, "parts/lib")
	id = commit(t, m, outer, "with a part", nil)
	h, c, err := source(m, outer, id)
	if err != nil || c["parts/lib/lib.js"] != "lib" || h["parts/lib/.git"] != nil {
		t.Errorf("%v %v", c, err)
	}
	// Never fetched: an empty place, as git shows it.
	sh(t, m, m.Home, "clone", "-q", outer, "bare-copy")
	if _, c, err := source(m, m.Home+"/bare-copy", id); err != nil || c["a"] != "1" || c["parts/lib/lib.js"] != "" {
		t.Errorf("%v %v", c, err)
	}
}

func TestDEPR5_HostileRepositories(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	ran := filepath.Join(m.Home, "ran")
	dir, id := repo(t, m, "evil", map[string]string{"a.txt": "1\n", ".gitattributes": "* filter=evil diff=evil\n"})
	config := text(dir, ".git/config")
	try := func(what string) {
		t.Helper()
		d := safefs.Name(dir)
		_, _ = m.Refs(bg, release.RefsIn{Dir: d})
		_, _ = m.Commits(bg, release.CommitsIn{Dir: d, From: id, To: "main"})
		_, _ = m.Fetch(bg, release.FetchIn{Dir: d, Ref: "main"})
		_, c, err := source(m, dir, id)
		if err == nil && c["a.txt"] != "1\n" {
			t.Errorf("%s: another content %q", what, c["a.txt"])
		}
		if there(m.Home, "ran") {
			t.Fatalf("%s: a command of the repository ran", what)
		}
	}
	for _, s := range []string{"[core]\n\tfsmonitor = X\n", "[filter \"evil\"]\n\tsmudge = X;cat\n\tclean = X;cat\n\trequired = true\n", "[diff \"evil\"]\n\ttextconv = X;cat\n\tcommand = X\n",
		"[core]\n\tpager = X\n\talternateRefsCommand = X\n\thooksPath = .\n", "[gpg]\n\tprogram = X\n[log]\n\tshowSignature = true\n", "[core]\n\tworktree = /\n", "[include]\n\tpath = /etc/passwd\n"} {
		put(t, dir, map[string]string{".git/config": config + strings.ReplaceAll(s, "X", "\"touch '"+ran+"'\"")})
		try(s)
	}
	put(t, dir, map[string]string{".git/config": config})

	// Names that git itself would never write into a folder.
	raw := func(mode, name, blob string) string {
		t.Helper()
		c := exec.Command(m.Git.Git, "mktree")
		c.Dir, c.Stdin = dir, strings.NewReader(mode+" "+blob+"\t"+name+"\n")
		b, err := c.Output()
		if err != nil {
			t.Skipf("mktree: %v", err)
		}
		return strings.TrimSpace(string(b))
	}
	blob := sh(t, m, dir, "rev-parse", "HEAD:a.txt")
	evil := raw("100644 blob", "hooks", blob)
	for _, tree := range []string{raw("040000 tree", ".git", evil), raw("040000 tree", ".GIT", evil), raw("040000 tree", "..", evil)} {
		c := sh(t, m, dir, "commit-tree", "-m", "x", tree)
		if _, _, err := source(m, dir, c); code(err) != "GIT-BAD-NAME" {
			t.Errorf("%v", err)
		}
	}
	// A part whose name leads out, and one whose place is a link.
	other, otherID := repo(t, m, "private", map[string]string{"password": "x"})
	put(t, dir, map[string]string{".gitmodules": "[submodule \"../../../private/.git\"]\n\tpath = part\n\turl = x\n"})
	sh(t, m, dir, "add", ".gitmodules")
	sh(t, m, dir, "update-index", "--add", "--cacheinfo", "160000,"+otherID+",part")
	sh(t, m, dir, "commit", "-qm", "part")
	_ = os.Symlink(other, dir+"/part")
	if _, c, _ := source(m, dir, sh(t, m, dir, "rev-parse", "HEAD")); c["part/password"] != "" {
		t.Error("the content of another repository of the account was taken")
	}
	// The folder .git is a link to somewhere else.
	_ = os.MkdirAll(m.Home+"/linked", 0o755)
	_ = os.Symlink(other+"/.git", m.Home+"/linked/.git")
	if _, _, err := source(m, m.Home+"/linked", otherID); code(err) == "" {
		t.Error("a link as .git")
	}
	for _, x := range []release.CommitsIn{{To: "--output=" + ran}, {To: id, From: "--all"}, {To: id, Paths: []string{"../x"}}, {To: "main^{/x}"}} {
		x.Dir = safefs.Name(dir)
		if _, err := m.Commits(bg, x); code(err) == "" {
			t.Errorf("%+v", x)
		}
	}
	if there(m.Home, "ran") {
		t.Error("an argument was taken as an option")
	}
}

func TestDEP03_CommitsBetweenTwoReleases(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	dir, a := repo(t, m, "shop", map[string]string{"web/a": "1", "api/a": "1"})
	b := commit(t, m, dir, "only the api\n\nlonger text", map[string]string{"api/a": "2"})
	c := commit(t, m, dir, "docs [skip deploy]", map[string]string{"web/ü": "2"})
	ask := func(from, to string, paths ...string) release.Commits {
		t.Helper()
		o, err := m.Commits(bg, release.CommitsIn{Dir: safefs.Name(dir), From: from, To: to, Paths: paths})
		ok(t, err)
		return o
	}
	if o := ask(a, "main"); o.Commit != c || o.Total != 2 || o.Commits[0].ID != c || !o.Commits[0].Skip || o.Commits[1].Skip || o.Commits[1].Subject != "only the api" || o.Commits[1].Author != "Sam" || show(o.Files) != `["api/a","web/ü"]` || o.Back || o.Jump || o.Gone {
		t.Errorf("%s", show(o))
	}
	if o := ask(a, c, "web"); o.Total != 1 || o.Commits[0].ID != c || len(o.Files) != 1 {
		t.Errorf("%s", show(o))
	}
	if o := ask(c, b); !o.Back || o.Total != 1 || o.Commits[0].ID != c {
		t.Errorf("back: %s", show(o))
	}
	if o := ask(b, b); o.Total != 0 || o.Back || o.Jump || o.Commits == nil || o.Files == nil {
		t.Errorf("same: %s", show(o))
	}
	sh(t, m, dir, "checkout", "-q", "-b", "other", a)
	d := commit(t, m, dir, "rewritten", map[string]string{"x": ""})
	if o := ask(c, d); !o.Jump || o.Total != 1 {
		t.Errorf("jump: %s", show(o))
	}
	if o := ask(strings.Repeat("1", 40), d); !o.Gone || o.Total != 2 {
		t.Errorf("gone: %s", show(o))
	}
}

// ---- Hosts ------------------------------------------------------------------------

// codeHost is a real one with https. It notes who has shown a secret.
type codeHost struct {
	*httptest.Server
	root string
	to   string // sends everybody on to this address
	mu   sync.Mutex
	seen []string
	hits atomic.Int32
}

func (h *codeHost) name() string { return strings.TrimPrefix(h.URL, "https://") }

func (h *codeHost) shown() string { h.mu.Lock(); defer h.mu.Unlock(); return strings.Join(h.seen, " ") }

func serve(t *testing.T, m *Module) *codeHost {
	t.Helper()
	h := &codeHost{root: t.TempDir()}
	b := &cgi.Handler{Path: sh(t, m, m.Home, "--exec-path") + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + h.root, "GIT_HTTP_EXPORT_ALL=1", "HOME=" + m.Home, "GIT_CONFIG_NOSYSTEM=1"}}
	h.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.hits.Add(1)
		_, p, _ := r.BasicAuth()
		if p != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Private-Token") != "" {
			h.mu.Lock()
			h.seen = append(h.seen, p+r.Header.Get("Authorization")+r.Header.Get("Private-Token"))
			h.mu.Unlock()
		}
		if h.to != "" {
			http.Redirect(w, r, h.to+r.URL.RequestURI(), http.StatusFound)
			return
		}
		if p != chenSecret {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		r.Header.Del("Authorization")
		b.ServeHTTP(w, r)
	}))
	t.Cleanup(h.Close)
	ca := filepath.Join(m.Home, "ca.pem")
	put(t, m.Home, map[string]string{"ca.pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: h.Certificate().Raw}))})
	m.Git.Env = append(m.Git.Env, "GIT_SSL_CAINFO="+ca)
	return h
}

func TestDEPR5_FetchFromAHost(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	h := serve(t, m)
	far, a := repo(t, m, "far", map[string]string{"a": "1"})
	sh(t, m, far, "tag", "-a", "v1", "-m", "x")
	sh(t, m, h.root, "clone", "-q", "--bare", far, "shop.git")
	dir := filepath.Join(m.Home, "here")
	sh(t, m, m.Home, "clone", "-q", far, dir)
	sh(t, m, dir, "remote", "set-url", "origin", h.URL+"/shop.git")
	b := commit(t, m, far, "newer", map[string]string{"a": "2"})
	sh(t, m, far, "tag", "-f", "-a", "v1", "-m", "moved")
	sh(t, m, far, "push", "-qf", h.root+"/shop.git", "main", "v1")
	// A commit that the host holds but that belongs to no branch: that of a
	// stranger's copy, for example.
	sh(t, m, far, "checkout", "-q", "-b", "fork")
	foreign := commit(t, m, far, "of a stranger", map[string]string{"a": "evil"})
	sh(t, m, far, "push", "-q", h.root+"/shop.git", "fork:refs/pull/1/head")

	d, access := safefs.Name(dir), &release.Access{User: "chen", Secret: chenSecret, For: h.name()}
	before := text(dir, ".git/config") + sh(t, m, dir, "for-each-ref", "refs/heads", "refs/tags")
	if r, err := m.Refs(bg, release.RefsIn{Dir: d}); err != nil || h.hits.Load() != 0 || len(r.Refs) != 2 || r.Refs[0].Commit != a {
		t.Fatalf("without asking: %+v %v %d", r, err, h.hits.Load())
	}
	r, err := m.Refs(bg, release.RefsIn{Dir: d, Host: true, Access: access})
	ok(t, err)
	if len(r.Refs) != 2 || r.Refs[0] != (release.Ref{Name: "main", Commit: b}) || r.Refs[1] != (release.Ref{Name: "v1", Tag: true, Commit: b}) {
		t.Errorf("%+v", r)
	}
	for _, x := range []release.FetchIn{{Ref: "main"}, {Ref: "v1", Tag: true}, {Ref: b}} {
		x.Dir, x.Offer, x.Access = d, true, access
		o, err := m.Fetch(bg, x)
		ok(t, err)
		if o.Commit != b || o.Total != 2 || o.Commits[0].Subject != "newer" {
			t.Errorf("%+v: %s", x, show(o))
		}
	}
	if _, err := m.Fetch(bg, release.FetchIn{Dir: d, Ref: foreign, Offer: true, Access: access}); code(err) != "GIT-NOT-OURS" {
		t.Errorf("a stranger's commit: %v", err)
	}
	if _, err := m.Fetch(bg, release.FetchIn{Dir: d, Ref: "nothing", Offer: true, Access: access}); code(err) != "GIT-NO-VERSION" {
		t.Error(err)
	}
	if _, err := m.Fetch(bg, release.FetchIn{Dir: d, Ref: "main", Offer: true}); code(err) != "GIT-01-E1" {
		t.Errorf("without access: %v", err)
	}
	// What the person has stays as it is.
	if after := text(dir, ".git/config") + sh(t, m, dir, "for-each-ref", "refs/heads", "refs/tags"); after != before {
		t.Errorf("changed:\n%s\n%s", before, after)
	}
	if strings.Contains(text(dir, ".git/config")+text(dir, ".git/FETCH_HEAD"), "4711") {
		t.Error("the secret was written down")
	}
}

func TestDEP_AStoredSecretGoesOnlyToItsHost(t *testing.T) {
	t.Parallel()
	m := gitModule(t)
	good, evil := serve(t, m), serve(t, m)
	// Both certificates are the same one of the test library, so the evil one
	// would really be believed.
	dir, _ := repo(t, m, "shop", map[string]string{"a": "1"})
	sh(t, m, good.root, "clone", "-q", "--bare", dir, "shop.git")
	sh(t, m, dir, "remote", "add", "origin", good.URL+"/shop.git")
	config := text(dir, ".git/config")
	all := func(what, want string, a release.Access) {
		t.Helper()
		d := safefs.Name(dir)
		_, e1 := m.Refs(bg, release.RefsIn{Dir: d, Host: true, Access: &a})
		_, e2 := m.Fetch(bg, release.FetchIn{Dir: d, Ref: "main", Offer: true, Access: &a})
		_, e3 := m.CodeHost(bg, release.HostIn{Dir: d, Do: "test", Access: a})
		for i, err := range []error{e1, e2, e3} {
			if want != "" && code(err) != want {
				t.Errorf("%s, call %d: %v", what, i+1, err)
			}
			if err != nil && strings.Contains(show(fault.From(err)), "4711") {
				t.Errorf("%s: the secret is in the answer", what)
			}
		}
		if s := evil.shown(); s != "" {
			t.Fatalf("%s: a foreign host has seen %q", what, s)
		}
	}
	mine := release.Access{User: "chen", Secret: chenSecret, For: good.name()}
	if _, err := m.Refs(bg, release.RefsIn{Dir: safefs.Name(dir), Host: true, Access: &mine}); err != nil {
		t.Fatalf("the right host: %v", err)
	}
	nobody := mine
	nobody.For = ""
	all("without a host", "DEP-HOST-CHANGED", nobody)
	put(t, dir, map[string]string{".git/config": strings.Replace(config, good.URL, evil.URL, 1)})
	all("another address", "DEP-HOST-CHANGED", mine)
	// A rule is either refused as an unknown setting or followed to its end.
	put(t, dir, map[string]string{".git/config": config + "[url \"" + evil.URL + "/\"]\n\tinsteadOf = " + good.URL + "/\n"})
	all("insteadOf in the repository", "", mine)
	if r, err := m.Refs(bg, release.RefsIn{Dir: safefs.Name(dir), Host: true, Access: &mine}); err == nil {
		t.Errorf("answered: %+v", r)
	}
	put(t, dir, map[string]string{".git/config": config})
	put(t, m.Home, map[string]string{".gitconfig": "[url \"" + evil.URL + "/\"]\n\tinsteadOf = " + good.URL + "/\n"})
	all("insteadOf of the person", "DEP-HOST-CHANGED", mine)
	_ = os.Remove(m.Home + "/.gitconfig")
	// The right host sends git on to another one.
	good.to = evil.URL
	all("a redirect", "", mine)
	if r, err := m.Refs(bg, release.RefsIn{Dir: safefs.Name(dir), Host: true, Access: &mine}); err == nil {
		t.Errorf("answered: %+v", r)
	}
}
