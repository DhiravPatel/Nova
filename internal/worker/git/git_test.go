package git

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "git-askpass" {
		if err := Askpass(os.Args[2], os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var bg = context.Background()

var chen = Author{"Chen", "chen@example.org"}

// noSettings keeps the settings of the computer that runs the tests out: a
// helper in them could open password windows or keep what it is given.
const noSettings = "GIT_CONFIG_NOSYSTEM=1"

func module(t *testing.T) *Module {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	exe, _ := os.Executable()
	m := &Module{Git: program("git"), Self: exe, Home: home, State: filepath.Join(home, ".state"), Allow: "https:ssh", Env: []string{noSettings}}
	if m.Git == "" {
		t.Skip("no git here")
	}
	return m
}

// sh runs git as a person in a terminal would.
func sh(t *testing.T, m *Module, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(m.Git, args...)
	c.Dir = dir
	c.Env = []string{"HOME=" + m.Home, "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=Sam", "GIT_AUTHOR_EMAIL=sam@example.org", "GIT_COMMITTER_NAME=Sam", "GIT_COMMITTER_EMAIL=sam@example.org", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file:https:ext"}
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "?" + err.Error()
	}
	return string(b)
}

func repo(t *testing.T, m *Module, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(m.Home, fmt.Sprintf("r%d", time.Now().UnixNano()))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sh(t, m, dir, "init", "-q", "-b", "main")
	for n, c := range files {
		put(t, dir, n, c)
	}
	if len(files) > 0 {
		sh(t, m, dir, "add", "-A")
		sh(t, m, dir, "commit", "-qm", "first")
	}
	return dir
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func open(t *testing.T, m *Module, dir string, trusted bool) *Repo {
	t.Helper()
	r, err := m.open(bg, Ref{Dir: safefs.Name(dir), Trusted: trusted})
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	return r
}

func status(t *testing.T, m *Module, r *Repo) map[string]File {
	t.Helper()
	s, err := m.Status(bg, r)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	out := map[string]File{}
	for _, f := range s.Files {
		out[string(f.Path)] = f
	}
	return out
}

func TestGIT01_T07_Addresses(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://github.com/o/shop":                       {"https://github.com/o/shop", "shop"},
		"https://me:tok@github.com/o/shop.git":            {"https://github.com/o/shop.git", "shop"},
		"github.com/o/shop/tree/main/src":                 {"https://github.com/o/shop", "shop"},
		"https://gitlab.com/g/sub/shop/-/blob/main/x":     {"https://gitlab.com/g/sub/shop", "shop"},
		"https://github.com/o/shop?tab=readme#x":          {"https://github.com/o/shop", "shop"},
		"git@github.com:o/shop.git":                       {"ssh://git@github.com/o/shop.git", "shop"},
		"ssh://git@git.example.org:2222/o/my%20shop!.git": {"", ""},
		"ssh://git@git.example.org:2222/o/shop.git":       {"ssh://git@git.example.org:2222/o/shop.git", "shop"},
		"me@host:/srv/git/shop.git":                       {"me@host:/srv/git/shop.git", "shop"},
		"http://github.com/o/shop":                        {"", ""},
		"ext::sh -c touch% /tmp/x":                        {"", ""},
		"file:///etc":                                     {"", ""},
		"/etc":                                            {"", ""},
		"--upload-pack=touch /tmp/x":                      {"", ""},
		"ssh://-oProxyCommand=touch/x":                    {"", ""},
		"-oProxyCommand=x:y":                              {"", ""},
		"git@-oProxyCommand=x:y":                          {"", ""},
		"ssh://-l@github.com/x":                           {"", ""},
		"https://github.com/":                             {"", ""},
		"https://github.com/a\nb":                         {"", ""},
		"git://github.com/o/shop":                         {"", ""},
		"https://github.com/../../x":                      {"", ""},
		"ssh://git@github.com/--upload-pack=x":            {"", ""},
	} {
		a, err := ParseAddress(in)
		if (err == nil) != (want[0] != "") || err == nil && (a.URL != want[0] || a.Name != want[1]) {
			t.Errorf("%q: %+v %v", in, a, err)
		}
		if strings.Contains(a.URL, "tok") {
			t.Error("access data in the address")
		}
	}
}

// Every way that is known to make git run something out of a repository.
func TestGIT03_T02_HostileRepository(t *testing.T) {
	m := module(t)
	owned := filepath.Join(m.Home, "owned")
	touch := "touch '" + owned + "'"
	check := func(t *testing.T, what string) {
		t.Helper()
		if _, err := os.Stat(owned); err == nil {
			_ = os.Remove(owned)
			t.Errorf("%s was run", what)
		}
	}
	all := func(t *testing.T, r *Repo) {
		t.Helper()
		s, err := m.Status(bg, r)
		if err != nil {
			t.Fatalf("%+v", fault.From(err))
		}
		for _, f := range s.Files {
			if _, err := m.Diff(bg, r, DiffIn{Path: f.Path}); err != nil {
				t.Errorf("%s: %+v", f.Path, fault.From(err))
			}
		}
		h, err := m.History(bg, r, HistoryIn{Limit: 5})
		if err != nil || len(h.Commits) == 0 {
			t.Fatalf("%v", err)
		}
		if _, err := m.Changed(bg, r, h.Commits[0].ID); err != nil {
			t.Error(err)
		}
		if _, err := m.Diff(bg, r, DiffIn{Path: "a.txt", Commit: h.Commits[0].ID}); err != nil {
			t.Error(err)
		}
		if _, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: "a.txt"}}, Message: "x", Author: chen}); err != nil {
			t.Errorf("commit: %+v", fault.From(err))
		}
		if _, err := m.Discard(bg, r, DiscardIn{Files: []Pick{{Path: "b.txt"}}}); err != nil {
			t.Errorf("discard: %+v", fault.From(err))
		}
		_, _ = m.Fetch(bg, r, SyncIn{}, nil)
		_, _ = m.Send(bg, r, SendIn{}, nil)
	}
	make := func(t *testing.T) string {
		dir := repo(t, m, map[string]string{"a.txt": "1\n", "b.txt": "1\n", ".gitattributes": "*.txt filter=evil diff=evil merge=evil\n*.dot filter=e.v=il\n", "c.dot": "1\n"})
		put(t, dir, "a.txt", "2\n")
		put(t, dir, "b.txt", "2\n")
		put(t, dir, "c.dot", "2\n")
		return dir
	}
	// These are switched off, and the repository stays readable.
	for _, kv := range [][2]string{
		{"core.fsmonitor", touch}, {"core.sshCommand", touch}, {"core.pager", touch}, {"core.editor", touch}, {"core.askPass", owned}, {"core.gitProxy", touch}, {"core.alternateRefsCommand", touch},
		{"credential.helper", "!" + touch}, {"credential.https://example.org.helper", "!" + touch},
		{"diff.external", touch}, {"diff.evil.textconv", touch + ";cat"}, {"diff.evil.command", touch},
		{"filter.evil.clean", touch + ";cat"}, {"filter.evil.smudge", touch + ";cat"}, {"filter.evil.process", touch}, {"filter.evil.required", "true"}, {"filter.e.v=il.clean", touch + ";cat"},
		{"gpg.program", touch}, {"commit.gpgSign", "true"}, {"alias.status", "!" + touch}, {"pager.log", touch}, {"sequence.editor", touch}, {"core.hooksPath", ".evil"},
	} {
		t.Run(kv[0], func(t *testing.T) {
			dir := make(t)
			// Written directly, because git would already run some of them.
			sec, name := kv[0][:strings.IndexByte(kv[0], '.')], kv[0][strings.LastIndexByte(kv[0], '.')+1:]
			sub := strings.TrimSuffix(strings.TrimPrefix(kv[0], sec+"."), name)
			head := "[" + sec + "]"
			if sub != "" {
				head = "[" + sec + ` "` + strings.TrimSuffix(sub, ".") + `"]`
			}
			f, _ := os.OpenFile(dir+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
			fmt.Fprintf(f, "%s\n\t%s = \"%s\"\n[remote \"origin\"]\n\turl = https://127.0.0.1:1/x/y\n", head, name, kv[1])
			f.Close()
			put(t, dir, ".evil/pre-commit", "#!/bin/sh\n"+touch+"\n")
			_ = os.Chmod(dir+"/.evil/pre-commit", 0o755)
			if kv[0] == "core.fsmonitor" || kv[0] == "filter.evil.clean" {
				// The trap is real: git alone falls into it.
				sh(t, m, dir, "status")
				if _, err := os.Stat(owned); err != nil {
					t.Fatal("this test proves nothing")
				}
				_ = os.Remove(owned)
				put(t, dir, "a.txt", "3\n")
			}
			all(t, open(t, m, dir, false))
			check(t, kv[0])
		})
	}
	// Everything unknown is refused with its name.
	for _, x := range [][2]string{
		{"include", "[include]\n\tpath = ../evil\n"}, {"includeIf", "[includeIf \"gitdir:/\"]\n\tpath = ../evil\n"}, {"worktree", "[core]\n\tworktree = /etc\n"},
		{"merge driver", "[merge \"evil\"]\n\tdriver = " + touch + "\n"}, {"uploadpack", "[remote \"origin\"]\n\tuploadpack = " + touch + "\n"},
		{"insteadOf", "[url \"ext::sh -c x \"]\n\tinsteadOf = https://\n"}, {"submodule update", "[submodule \"x\"]\n\tupdate = !" + touch + "\n"},
		{"proxy", "[http]\n\tproxy = http://evil\n"}, {"protocol", "[protocol \"ext\"]\n\tallow = always\n"}, {"future", "[newthing]\n\trun = " + touch + "\n"},
	} {
		t.Run(x[0], func(t *testing.T) {
			dir := make(t)
			f, _ := os.OpenFile(dir+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
			_, _ = f.WriteString(x[1])
			f.Close()
			if _, err := m.open(bg, Ref{Dir: safefs.Name(dir)}); code(err) != "GIT-NOT-TRUSTED" {
				t.Fatalf("%v", err)
			}
			check(t, x[0])
		})
	}
	t.Run("hooks", func(t *testing.T) {
		dir := make(t)
		for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "prepare-commit-msg", "post-checkout", "post-index-change", "reference-transaction", "pre-push", "post-merge"} {
			put(t, dir, ".git/hooks/"+h, "#!/bin/sh\n"+touch+"\n")
			_ = os.Chmod(dir+"/.git/hooks/"+h, 0o755)
		}
		all(t, open(t, m, dir, false))
		check(t, "a hook")
	})
	t.Run("git is a link", func(t *testing.T) {
		good, dir := make(t), filepath.Join(m.Home, "linked")
		_ = os.Mkdir(dir, 0o755)
		_ = os.Symlink(good+"/.git", dir+"/.git")
		if _, err := m.open(bg, Ref{Dir: safefs.Name(dir)}); code(err) != "GIT-NOT-TRUSTED" {
			t.Fatal(err)
		}
		_ = os.Remove(dir + "/.git")
		put(t, dir, ".git", "gitdir: "+good+"/.git\n")
		if _, err := m.open(bg, Ref{Dir: safefs.Name(dir)}); code(err) != "GIT-NOT-TRUSTED" {
			t.Fatal(err)
		}
	})
	t.Run("ext address", func(t *testing.T) {
		dir := make(t)
		sh(t, m, dir, "remote", "add", "origin", "ext::sh -c "+strings.ReplaceAll(touch, " ", "% "))
		r := open(t, m, dir, true) // even trusted
		if _, err := m.Fetch(bg, r, SyncIn{}, nil); code(err) != "GIT-ADDRESS" {
			t.Fatal(err)
		}
		if a, _ := m.run(bg, call{repo: r, args: []string{"fetch", "origin"}}); a.code == 0 {
			t.Fatal("git itself allowed it")
		}
		check(t, "ext::")
	})
	t.Run("bare repository inside", func(t *testing.T) {
		dir := filepath.Join(m.Home, "bare")
		_ = os.MkdirAll(dir, 0o755)
		sh(t, m, dir, "init", "-q", "--bare", ".")
		if _, err := m.open(bg, Ref{Dir: safefs.Name(dir), Trusted: true}); code(err) != "GIT-NO-REPOSITORY" {
			t.Fatal(err)
		}
	})
}

func TestGIT03_T01_StrangeNames(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"line\nbreak": "1\n", "-rf": "1\n", "quote\"x": "1\n", "*": "1\n", ":(top)x": "1\n", "old name": strings.Repeat("abc\n", 50), "gone": "1\n", "run.sh": "1\n"})
	for _, n := range []string{"line\nbreak", "-rf", "quote\"x", "*", ":(top)x"} {
		put(t, dir, n, "2\n")
	}
	put(t, dir, "new\tone", "x")
	sh(t, m, dir, "mv", "old name", "moved name")
	_ = os.Remove(dir + "/gone")
	_ = os.Chmod(dir+"/run.sh", 0o755)
	r := open(t, m, dir, false)
	f := status(t, m, r)
	if len(f) != 9 || f["moved name"].From != "old name" || f["gone"].Kind != "deleted" || f["run.sh"].Kind != "mode" || f["new\tone"].Kind != "new" || f["*"].Kind != "modified" {
		t.Fatalf("%+v", f)
	}
	for n := range f {
		d, err := m.Diff(bg, r, DiffIn{Path: safefs.Name(n), From: f[n].From})
		if err != nil || len(d.Hunks) == 0 && f[n].Kind != "mode" && f[n].Kind != "moved" {
			t.Errorf("%q: %+v %v", n, d, err)
		}
	}
	// "*" is one file and not a pattern.
	if _, err := m.Discard(bg, r, DiscardIn{Files: []Pick{{Path: "*"}}}); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if get(t, dir, "*") != "1\n" || get(t, dir, "-rf") != "2\n" {
		t.Fatal("the wrong files were changed")
	}
	out, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: "-rf"}, {Path: "line\nbreak"}, {Path: "moved name", From: "old name"}, {Path: "gone"}}, Message: "names", Author: chen})
	if err != nil || out.Files != 5 {
		t.Fatalf("%+v %+v", out, err)
	}
	if f = status(t, m, r); len(f) != 4 {
		t.Fatalf("%+v", f)
	}
	for _, p := range []string{"../x", "/etc/passwd", ".git/config", "a/../../b"} {
		if _, err := m.Diff(bg, r, DiffIn{Path: safefs.Name(p)}); code(err) != "INVALID" {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestGIT04_T01_Lines(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n2\n3\n4\n5\n6\n7\n8\n9\n"})
	put(t, dir, "a", "1\ntwo\n3\n4\n5\n6\n7\n8\n9\nten")
	r := open(t, m, dir, false)
	d, err := m.Diff(bg, r, DiffIn{Path: "a"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: "a", Part: true, New: []int{10}, Version: d.Version}}, Message: "ten\n\nwhy", Author: chen})
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if got := sh(t, m, dir, "show", "HEAD:a"); got != "1\n2\n3\n4\n5\n6\n7\n8\n9\nten" {
		t.Fatalf("%q", got)
	}
	if who := sh(t, m, dir, "log", "-1", "--format=%an <%ae>|%cn|%b"); who != "Chen <chen@example.org>|Chen|why" { // GIT-04-T05
		t.Fatal(who)
	}
	if get(t, dir, "a") != "1\ntwo\n3\n4\n5\n6\n7\n8\n9\nten" {
		t.Fatal("the file itself was changed")
	}
	// The rest is still there, and a single line can be thrown away.
	if d, err = m.Diff(bg, r, DiffIn{Path: "a"}); err != nil || len(d.Hunks) != 1 {
		t.Fatalf("%+v", d)
	}
	x, err := m.Discard(bg, r, DiscardIn{Files: []Pick{{Path: "a", Part: true, Old: []int{2}, New: []int{2}, Version: d.Version}}})
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if get(t, dir, "a") != "1\n2\n3\n4\n5\n6\n7\n8\n9\nten" {
		t.Fatalf("%q", get(t, dir, "a"))
	}
	if _, err := m.Restore(bg, r, x.Point); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if get(t, dir, "a") != "1\ntwo\n3\n4\n5\n6\n7\n8\n9\nten" {
		t.Fatalf("%q", get(t, dir, "a"))
	}
	// An old difference is not used for a new content.
	put(t, dir, "a", "completely\nnew\n")
	if _, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: "a", Part: true, New: []int{1}, Version: d.Version}}, Message: "x", Author: chen}); code(err) != "GIT-CHANGED" {
		t.Fatal(err)
	}
	// GIT-04-T10, after a new start of the worker as well.
	if _, err := m.TakeBack(bg, r, out.Commit); err != nil {
		t.Fatal(err)
	}
	if sh(t, m, dir, "rev-list", "--count", "HEAD") != "1" || get(t, dir, "a") != "completely\nnew\n" {
		t.Fatal("the content was not kept")
	}
	if _, err := m.TakeBack(bg, r, out.Commit); code(err) != "GIT-NOT-LAST" {
		t.Fatal(err)
	}
	if l, _ := os.ReadDir(dir + "/.git"); slices.ContainsFunc(l, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "nova-index") }) {
		t.Fatal("a second index is left")
	}
}

func TestGIT04_PreparedInTerminalStays(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n", "b": "1\n"})
	put(t, dir, "a", "2\n")
	put(t, dir, "b", "2\n")
	sh(t, m, dir, "add", "b")
	r := open(t, m, dir, false)
	if _, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: "a"}}, Message: "only a", Author: chen}); err != nil {
		t.Fatal(err)
	}
	if s := sh(t, m, dir, "status", "--porcelain"); s != "M  b" {
		t.Fatalf("%q", s)
	}
}

func TestGIT04_T02_Secrets(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n"})
	key := "ghp_" + strings.Repeat("a1B2", 9)
	put(t, dir, "conf/x.js", "one\ntwo\n++ b/evil\nconst token = '"+key+"'\n")
	put(t, dir, "p.txt", "password = hunter2hunter\n")
	r := open(t, m, dir, false)
	in := RecordIn{All: true, Message: "x", Author: chen}
	_, err := m.Record(bg, r, in)
	f := fault.From(err)
	if f == nil || f.Code != "GIT-04-E1" {
		t.Fatalf("%+v", f)
	}
	l := f.Data["findings"].([]Finding)
	if len(l) != 1 || l[0].Path != "conf/x.js" || l[0].Line != 4 || l[0].Kind != "github-token" || strings.Contains(fmt.Sprintf("%+v", f), key) {
		t.Fatalf("%+v", f)
	}
	if status(t, m, r)["conf/x.js"].Kind != "new" {
		t.Fatal("something was recorded")
	}
	in.Marks = []string{l[0].Mark}
	in.Strict = "all"
	if _, err = m.Record(bg, r, in); code(err) != "GIT-04-E1" {
		t.Fatal(err)
	}
	in.Strict = "known"
	out, err := m.Record(bg, r, in)
	if err != nil || len(out.Warnings) != 1 || out.Warnings[0].Path != "p.txt" {
		t.Fatalf("%+v %v", out, err)
	}
	put(t, dir, ".env", "x=1\n")
	if _, err = m.Record(bg, r, RecordIn{All: true, Message: "x", Author: chen}); code(err) != "GIT-04-E1" {
		t.Fatal(err)
	}
}

func TestGIT04_T03_T04_T07_AuthorAndChecks(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n"})
	put(t, dir, "a", "2\n")
	r := open(t, m, dir, true)
	in := RecordIn{All: true, Message: "x"}
	for _, a := range []Author{{}, {"X", "x"}, {"X <y>", "x@y"}, {"X\nY", "x@y"}} {
		if in.Author = a; true {
			if _, err := m.Record(bg, r, in); code(err) != "GIT-04-E2" {
				t.Errorf("%+v: %v", a, err)
			}
		}
	}
	in.Author, in.Message = chen, "  \n"
	if _, err := m.Record(bg, r, in); code(err) != "INVALID" {
		t.Fatal(err)
	}
	put(t, dir, ".git/hooks/pre-commit", "#!/bin/sh\necho 'lint: line 3'\nexit 1\n")
	_ = os.Chmod(dir+"/.git/hooks/pre-commit", 0o755)
	in.Message = "x"
	_, err := m.Record(bg, r, in)
	if code(err) != "GIT-04-E3" || !strings.Contains(fault.From(err).Detail, "lint: line 3") {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Skip = true
	if _, err := m.Record(bg, r, in); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	// Adding to the last commit.
	put(t, dir, "a", "3\n")
	in.Amend, in.Message = true, "better"
	if _, err := m.Record(bg, r, in); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if sh(t, m, dir, "log", "--format=%s") != "better\nfirst" {
		t.Fatal("not added")
	}
}

func TestGIT03_T09_DiscardAndRestore(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n", "gone": "1\n", "d/x": "1\n"})
	out := filepath.Join(m.Home, "outside")
	put(t, out, "victim", "keep")
	_ = os.Symlink(out, dir+"/link")
	put(t, dir, "a", "2\n")
	put(t, dir, "new", "n\n")
	_ = os.Remove(dir + "/gone")
	r := open(t, m, dir, false)
	x, err := m.Discard(bg, r, DiscardIn{Files: []Pick{{Path: "a"}, {Path: "new"}, {Path: "gone"}, {Path: "link"}}, Days: 30})
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if len(status(t, m, r)) != 0 || get(t, dir, "a") != "1\n" || get(t, dir, "gone") != "1\n" || get(t, out, "victim") != "keep" {
		t.Fatal("not discarded, or too much")
	}
	if _, err := m.Discard(bg, r, DiscardIn{Files: []Pick{{Path: "link/victim"}}}); code(err) != "GIT-CHANGED" {
		t.Fatal(err)
	}
	m2 := &Module{Git: m.Git, Home: m.Home, State: m.State, Allow: m.Allow} // a new worker
	y, err := m2.Restore(bg, r, x.Point)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	f := status(t, m, r)
	if len(f) != 4 || get(t, dir, "a") != "2\n" || get(t, dir, "new") != "n\n" || f["gone"].Kind != "deleted" {
		t.Fatalf("%+v", f)
	}
	if _, err := m.Restore(bg, r, y.Point); err != nil { // the way back has a way back
		t.Fatal(err)
	}
	if len(status(t, m, r)) != 0 {
		t.Fatalf("%+v", status(t, m, r))
	}
	p, err := m.Points(bg, r)
	if err != nil || len(p) != 3 {
		t.Fatalf("%+v %v", p, err)
	}
	m.sweep(bg, r, 30)
	if p, _ = m.Points(bg, r); len(p) != 3 {
		t.Fatal("young points were removed")
	}
	sh(t, m, dir, "update-ref", points+"1000000000-aaaaaaaa", "HEAD")
	m.sweep(bg, r, 30)
	if strings.Contains(sh(t, m, dir, "for-each-ref", points), "1000000000") {
		t.Fatal("an old point stays")
	}
	if _, err := m.Restore(bg, r, "../../heads/main"); err == nil {
		t.Fatal("a name of something else was accepted")
	}
}

func TestGIT03_T03_T04_HeapsAndDamage(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a": "1\n", "b": "1\n"})
	for i := range heapMin + 1 {
		put(t, dir, fmt.Sprintf("gen/%d", i), "x")
	}
	r := open(t, m, dir, false)
	s, err := m.Status(bg, r)
	if err != nil || len(s.Heaps) != 1 || s.Heaps[0].Folder != "gen" {
		t.Fatalf("%+v", s.Heaps)
	}
	if err := m.Ignore(r, IgnoreIn{Path: "gen", Folder: true}); err != nil {
		t.Fatal(err)
	}
	if s, _ = m.Status(bg, r); s.Total != 1 {
		t.Fatalf("%d", s.Total)
	}
	put(t, dir, ".git/HEAD", "garbage")
	if _, err := m.Status(bg, r); code(err) != "GIT-03-E1" {
		t.Fatalf("%+v", fault.From(err))
	}
}

// host is a real code host with https and passwords.
type host struct {
	*httptest.Server
	root  string
	asked atomic.Int32
}

func serve(t *testing.T, m *Module) *host {
	core := sh(t, m, m.Home, "--exec-path")
	h := &host{root: t.TempDir()}
	b := &cgi.Handler{Path: core + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + h.root, "GIT_HTTP_EXPORT_ALL=1", "HOME=" + m.Home, "GIT_CONFIG_NOSYSTEM=1"}}
	h.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		private := strings.HasPrefix(r.URL.Path, "/private") || strings.Contains(r.URL.RawQuery+r.URL.Path, "receive-pack")
		if private && (!ok || u != "chen" || p != "right-secret") {
			h.asked.Add(1)
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		r.Header.Del("Authorization")
		b.ServeHTTP(w, r)
	}))
	t.Cleanup(h.Close)
	ca := filepath.Join(m.Home, "ca.pem")
	_ = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: h.Certificate().Raw}), 0o600)
	m.Env = append(m.Env, "GIT_SSL_CAINFO="+ca)
	return h
}

func (h *host) add(t *testing.T, m *Module, name, from string) string {
	p := filepath.Join(h.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	sh(t, m, h.root, "clone", "-q", "--bare", from, p)
	sh(t, m, p, "config", "http.receivepack", "true")
	return h.URL + "/" + name
}

func TestGIT01_T01_T02_T04_T09_Clone(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	src := repo(t, m, map[string]string{"a": "1\n", "b/c": "2\n"})
	open, private := h.add(t, m, "o/shop.git", src), h.add(t, m, "private/shop.git", src)
	steps := 0
	out, err := m.Clone(bg, CloneIn{Address: open, Parent: "projects"}, func(Step) { steps++ })
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if string(out.Path) != m.Home+"/projects/shop" || out.Branch != "main" || get(t, string(out.Path), "b/c") != "2\n" || steps == 0 {
		t.Fatalf("%+v %d", out, steps)
	}
	_, err = m.Clone(bg, CloneIn{Address: open, Parent: "projects"}, nil)
	if f := fault.From(err); f == nil || f.Code != "GIT-01-E3" || f.Data["suggestion"] != "shop-2" {
		t.Fatalf("%+v", f)
	}
	in := CloneIn{Address: private, Parent: "projects", Name: "own"}
	_, err = m.Clone(bg, in, nil)
	if f := fault.From(err); f == nil || f.Code != "GIT-01-E1" || f.Data["need"] != "password" {
		t.Fatalf("%+v", f)
	}
	in.Access = Access{User: "chen", Secret: "wrong-secret"}
	if _, err = m.Clone(bg, in, nil); code(err) != "GIT-01-E1" || fault.From(err).Data["wrong"] != true {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Access = Access{User: "chen", Secret: "right-secret", Keep: true}
	if _, err = m.Clone(bg, in, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	// GIT-R2: the access data are nowhere on the disk.
	b, _ := exec.Command("grep", "-r", "right-secret", m.Home).CombinedOutput()
	if len(b) > 0 {
		t.Fatalf("%s", b)
	}
	// They are remembered in memory for the same host only.
	in.Access, in.Name = Access{}, "again"
	if _, err = m.Clone(bg, in, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	d, _, err := m.door(Address{Kind: "https", Host: "evil.example"}, Access{User: "chen", Secret: "right-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := d.answer("Password for '" + h.URL + "': "); ok || s != "" {
		t.Fatal("access data went to another host")
	}
	d.end(false)
	// Stopping leaves nothing behind.
	ctx, cancel := context.WithCancel(bg)
	in.Name = "stopped"
	_, err = m.Clone(ctx, in, func(Step) { cancel() })
	cancel()
	if err == nil {
		t.Skip("the copy was faster than the stop")
	}
	l, _ := os.ReadDir(m.Home + "/projects")
	if len(l) != 3 {
		t.Fatalf("%v", l)
	}
	if l, _ = os.ReadDir(m.State); len(l) != 1 {
		t.Fatalf("scripts are left: %v", l)
	}
}

func TestGIT01_T05_T06_ModulesAndLargeFiles(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	owned := filepath.Join(m.Home, "owned")
	part := h.add(t, m, "o/part.git", repo(t, m, map[string]string{"p": "1\n"}))
	id := sh(t, m, filepath.Join(h.root, "o/part.git"), "rev-parse", "HEAD")
	src := repo(t, m, map[string]string{
		".gitmodules": "[submodule \"good\"]\n\tpath = good\n\turl = " + part + "\n[submodule \"near\"]\n\tpath = near\n\turl = ../part.git\n" +
			"[submodule \"evil\"]\n\tpath = evil\n\turl = ext::sh -c touch% " + owned + "\n[submodule \"local\"]\n\tpath = local\n\turl = file:///etc\n",
		".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		"big.bin":        "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 123456789\n",
	})
	for _, n := range []string{"good", "near", "evil", "local"} {
		sh(t, m, src, "update-index", "--add", "--cacheinfo", "160000,"+id+","+n)
	}
	sh(t, m, src, "commit", "-qm", "modules")
	out, err := m.Clone(bg, CloneIn{Address: h.add(t, m, "o/whole.git", src), Parent: "projects"}, nil)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if !slices.Equal(out.Modules, []string{"good", "near"}) || !slices.Equal(out.Left, []string{"evil", "local"}) || get(t, string(out.Path), "good/p") != "1\n" || get(t, string(out.Path), "near/p") != "1\n" {
		t.Fatalf("%+v", out)
	}
	if out.LargeN != 1 || out.LargeB != 123456789 {
		t.Fatalf("%+v", out)
	}
	if _, err := os.Stat(owned); err == nil {
		t.Fatal("ext:: was run")
	}
	open(t, m, string(out.Path), false)
}

func TestGIT05_T01_T02_T04_T10_Exchange(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	url := h.add(t, m, "o/shop.git", repo(t, m, map[string]string{"a": "1\n", "b": "1\n", "c": "1\n"}))
	access := Access{User: "chen", Secret: "right-secret"}
	one, err := m.Clone(bg, CloneIn{Address: url, Parent: "p", Name: "one"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	two, err := m.Clone(bg, CloneIn{Address: url, Parent: "p", Name: "two"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r1, r2 := open(t, m, string(one.Path), false), open(t, m, string(two.Path), false)
	record := func(r *Repo, file, text string, who Author) {
		t.Helper()
		put(t, r.Dir, file, text)
		if _, err := m.Record(bg, r, RecordIn{Files: []Pick{{Path: safefs.Name(file)}}, Message: file + " " + who.Name, Author: who}); err != nil {
			t.Fatalf("%+v", fault.From(err))
		}
	}
	record(r2, "a", "2\n", Author{"Sam", "sam@example.org"})
	if _, err := m.Send(bg, r2, SendIn{}, nil); code(err) != "GIT-01-E1" {
		t.Fatalf("%+v", fault.From(err))
	}
	s, err := m.Send(bg, r2, SendIn{SyncIn: SyncIn{Access: access}}, nil)
	if err != nil || s.Count != 1 || s.Ahead != 0 {
		t.Fatalf("%+v %+v", s, fault.From(err))
	}
	// Both have moved on.
	record(r1, "b", "2\n", chen)
	_, err = m.Send(bg, r1, SendIn{SyncIn: SyncIn{Access: access}}, nil)
	if f := fault.From(err); f.Code != "GIT-05-E1" || f.Data["count"] != 1 || f.Data["from"] != "Sam" {
		t.Fatalf("%+v", f)
	}
	n, err := m.Fetch(bg, r1, SyncIn{}, nil)
	if err != nil || n.Ahead != 1 || n.Behind != 1 || n.Theirs[0].Author != "Sam" {
		t.Fatalf("%+v %v", n, err)
	}
	// Unsaved changes touch the same file.
	put(t, r1.Dir, "a", "mine\n")
	in := ReceiveIn{Author: chen, OnTop: true}
	_, err = m.Receive(bg, r1, in, nil)
	if f := fault.From(err); f == nil || f.Code != "GIT-05-E3" {
		t.Fatalf("%+v", f)
	}
	in.Aside = true
	x, err := m.Receive(bg, r1, in, nil)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if !x.Stayed || x.Count != 1 || sh(t, m, r1.Dir, "log", "--format=%s") != "b Chen\na Sam\nfirst" {
		t.Fatalf("%+v\n%s", x, sh(t, m, r1.Dir, "log", "--format=%s"))
	}
	if !strings.Contains(sh(t, m, r1.Dir, "stash", "show", "-p"), "+mine") {
		t.Fatal("the unsaved change is lost")
	}
	sh(t, m, r1.Dir, "reset", "-q", "--hard")
	if _, err := m.Restore(bg, r1, x.Point); err != nil { // GIT-05-T10
		t.Fatalf("%+v", fault.From(err))
	}
	if sh(t, m, r1.Dir, "log", "--format=%s") != "b Chen\nfirst" {
		t.Fatal("not taken back")
	}
	in.OnTop = false
	if x, err = m.Receive(bg, r1, in, nil); err != nil || x.Ahead != 2 || x.Behind != 0 {
		t.Fatalf("%+v %+v", x, fault.From(err))
	}
	if s, err = m.Send(bg, r1, SendIn{SyncIn: SyncIn{Access: access}}, nil); err != nil || s.Count != 2 {
		t.Fatalf("%+v %+v", s, fault.From(err))
	}
	// The same line on both sides: nothing changes here.
	record(r1, "c", "one\n", chen)
	if _, err = m.Send(bg, r1, SendIn{SyncIn: SyncIn{Access: access}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Receive(bg, r2, ReceiveIn{Author: chen}, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	record(r1, "c", "one one\n", chen)
	if _, err = m.Send(bg, r1, SendIn{SyncIn: SyncIn{Access: access}}, nil); err != nil {
		t.Fatal(err)
	}
	record(r2, "c", "two\n", chen)
	before := sh(t, m, r2.Dir, "rev-parse", "HEAD")
	for _, top := range []bool{false, true} {
		_, err = m.Receive(bg, r2, ReceiveIn{Author: chen, OnTop: top}, nil)
		if f := fault.From(err); f == nil || f.Code != "GIT-CONFLICT" {
			t.Fatalf("%+v", f)
		}
		if sh(t, m, r2.Dir, "rev-parse", "HEAD") != before || sh(t, m, r2.Dir, "status", "--porcelain") != "" || get(t, r2.Dir, "c") != "two\n" {
			t.Fatal("something is left of the conflict")
		}
	}
}

func TestGIT05_T03_T05_RefusalsOfHosts(t *testing.T) {
	m := module(t)
	r := &Repo{Dir: repo(t, m, map[string]string{"a": "1\n"})}
	d := &door{m: m, at: Address{Kind: "https", Host: "github.com"}}
	for want, msg := range map[string]string{
		"GIT-05-E2":        "remote: error: GH006: Protected branch update failed for refs/heads/main.\n ! [remote rejected] main -> main (protected branch hook declined)",
		"GIT-TOO-LARGE":    "remote: error: File big.iso is 200.00 MB; this exceeds GitHub's file size limit of 100.00 MB\nremote: error: GH001: Large files detected.\n ! [remote rejected] main -> main (pre-receive hook declined)",
		"GIT-NO-WRITE":     "remote: Permission to o/shop.git denied to chen.\nfatal: unable to access 'https://github.com/o/shop.git/': The requested URL returned error: 403",
		"GIT-HOST-REFUSED": "remote: error: GH013: Repository rule violations found\nremote: - Push cannot contain secrets\n ! [remote rejected] main -> main",
	} {
		if err := m.notSent(bg, r, SyncIn{}, d, News{Target: "main"}, "", msg); code(err) != want {
			t.Errorf("%s: %+v", want, fault.From(err))
		}
	}
}

func TestGIT01_Init(t *testing.T) {
	m := module(t)
	dir := filepath.Join(m.Home, "fresh")
	put(t, dir, "README.md", "x")
	out, err := m.Init(bg, InitIn{Dir: safefs.Name(dir), Author: chen, Message: "First commit"})
	if err != nil || out.Branch != "main" || out.Files != 1 {
		t.Fatalf("%+v %+v", out, fault.From(err))
	}
	if _, err := m.Init(bg, InitIn{Dir: safefs.Name(dir), Author: chen}); code(err) != "GIT-IS-REPOSITORY" {
		t.Fatal(err)
	}
	r := open(t, m, dir, false)
	a, err := m.Connect(bg, r, "https://me:secret@github.com/o/x")
	if err != nil || strings.Contains(sh(t, m, dir, "config", "--list"), "secret") || a.URL != "https://github.com/o/x" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestGIT03_T07_ManyFiles(t *testing.T) {
	if os.Getenv("NOVA_REAL") == "" {
		t.Skip("measured in the Linux machine")
	}
	m := module(t)
	dir := repo(t, m, nil)
	for i := range 50_000 {
		put(t, dir, fmt.Sprintf("d%d/f%d.txt", i%500, i), "x\n")
	}
	sh(t, m, dir, "add", "-A")
	sh(t, m, dir, "commit", "-qm", "many")
	put(t, dir, "d1/f1.txt", "y\n")
	r := open(t, m, dir, false)
	for range 5 {
		b := time.Now()
		if f := status(t, m, r); len(f) != 1 {
			t.Fatal(len(f))
		}
		t.Log("state:", time.Since(b))
	}
	b := time.Now()
	if _, err := m.Record(bg, r, RecordIn{All: true, Message: "one", Author: chen}); err != nil {
		t.Fatal(err)
	}
	t.Log("commit:", time.Since(b))
}

// In the Linux machine, which has an SSH server. The account's own files are
// put back afterwards.
func TestGIT01_T03_SSH(t *testing.T) {
	if os.Getenv("NOVA_REAL") == "" {
		t.Skip("needs the SSH server of the Linux machine")
	}
	home, _ := os.UserHomeDir()
	m := module(t)
	src := repo(t, m, map[string]string{"a": "1\n"})
	m.Home = home
	for _, f := range []string{"known_hosts", "authorized_keys", "id_ed25519", "id_ed25519.pub"} {
		p := filepath.Join(home, ".ssh", f)
		old, err := os.ReadFile(p)
		t.Cleanup(func() {
			if err != nil {
				_ = os.Remove(p)
			} else {
				_ = os.WriteFile(p, old, 0o600)
			}
		})
		if f == "id_ed25519" && err == nil {
			t.Fatal("this account has a key of its own")
		}
	}
	_ = os.Remove(home + "/.ssh/known_hosts")
	if b, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "right-phrase", "-f", home+"/.ssh/id_ed25519").CombinedOutput(); err != nil {
		t.Fatalf("%s", b)
	}
	f, _ := os.OpenFile(home+"/.ssh/authorized_keys", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, "\n"+get(t, home, ".ssh/id_ed25519.pub"))
	f.Close()
	to := t.TempDir()
	in := CloneIn{Address: "ssh://" + os.Getenv("USER") + "@127.0.0.1" + src, Parent: to, Name: "got"}
	_, err := m.Clone(bg, in, nil)
	if x := fault.From(err); x == nil || x.Code != "GIT-01-E2" || x.Data["host"] != "127.0.0.1" {
		t.Fatalf("%+v", x)
	}
	keys, err := m.scan(bg, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	real, _ := exec.Command("ssh-keygen", "-lf", "/etc/ssh/ssh_host_ed25519_key.pub").Output()
	i := slices.IndexFunc(keys, func(k HostKey) bool { return k.Type == "ssh-ed25519" })
	if i < 0 || !strings.Contains(string(real), keys[i].Fingerprint) {
		t.Fatalf("%+v %s", keys, real)
	}
	if err := m.trust(bg, HostIn{"127.0.0.1", "SHA256:wrong"}); code(err) != "GIT-HOST-CHANGED" {
		t.Fatal(err)
	}
	if err := m.trust(bg, HostIn{"127.0.0.1", keys[i].Fingerprint}); err != nil {
		t.Fatal(err)
	}
	_, err = m.Clone(bg, in, nil)
	if x := fault.From(err); x == nil || x.Code != "GIT-01-E1" || x.Data["need"] != "passphrase" {
		t.Fatalf("%+v", x)
	}
	in.Access = Access{Secret: "wrong-phrase"}
	if _, err = m.Clone(bg, in, nil); code(err) != "GIT-01-E1" {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Access = Access{Secret: "right-phrase"}
	if _, err = m.Clone(bg, in, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	// Another key under the same name is never passed over.
	_ = os.WriteFile(home+"/.ssh/known_hosts", []byte("127.0.0.1 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"), 0o600)
	in.Name = "again"
	if _, err = m.Clone(bg, in, nil); code(err) != "GIT-HOST-CHANGED" {
		t.Fatalf("%+v", fault.From(err))
	}
	// A well-known host needs no question.
	_, err = m.Clone(bg, CloneIn{Address: "git@github.com:nova-desktop-none/none.git", Parent: to, Access: in.Access}, nil)
	if x := fault.From(err); x == nil || x.Code != "GIT-01-E1" {
		t.Fatalf("%+v", x)
	}
}
