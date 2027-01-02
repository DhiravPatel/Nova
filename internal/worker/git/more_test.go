package git

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"golang.org/x/crypto/ssh"
)

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatalf("%+v", fault.From(err))
		}
		return v
	}
}

func commit(t *testing.T, m *Module, dir, name, text, msg string) string {
	t.Helper()
	put(t, dir, name, text)
	sh(t, m, dir, "add", "--", name)
	sh(t, m, dir, "commit", "-qm", msg)
	return sh(t, m, dir, "rev-parse", "HEAD")
}

// fork makes main and "other" change the same line of a.txt.
func fork(t *testing.T, m *Module) string {
	dir := repo(t, m, map[string]string{"a.txt": "one\ntwo\nthree\n", "b.txt": "b\n"})
	sh(t, m, dir, "switch", "-qc", "other")
	commit(t, m, dir, "a.txt", "one\ntheirs\nthree\n", "theirs")
	commit(t, m, dir, "c.txt", "c\n", "new file")
	sh(t, m, dir, "switch", "-q", "main")
	commit(t, m, dir, "a.txt", "one\nmine\nthree\n", "mine")
	return dir
}

func TestGIT06_T01_Branches(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "1\n", "package.json": "{}"})
	r := open(t, m, dir, false)
	sw := must[Switched](t)
	out := sw(m.Switch(bg, r, SwitchIn{Branch: "feature/one", New: true, Author: chen}))
	if out.Before != "main" || out.Branch != "feature/one" {
		t.Fatalf("%+v", out)
	}
	commit(t, m, dir, "package.json", "{\"a\":1}", "packages")
	// A change that is not recorded: refused, put aside, and waiting later.
	put(t, dir, "a.txt", "2\n")
	if _, err := m.Switch(bg, r, SwitchIn{Branch: "main", Changes: "stop", Author: chen}); err == nil {
		t.Fatal("a change was ignored")
	}
	out = sw(m.Switch(bg, r, SwitchIn{Branch: "main", Changes: "aside", Author: chen}))
	if out.Aside == "" || get(t, dir, "a.txt") != "1\n" || !slices.Contains(out.Lists, safefs.Name("package.json")) {
		t.Fatalf("%+v", out)
	}
	l := must[Branches](t)(m.Branches(bg, r, BranchesIn{}))
	if l.Current != "main" || l.Main != "main" || l.All != 2 || len(l.Branches) != 2 {
		t.Fatalf("%+v", l)
	}
	out = sw(m.Switch(bg, r, SwitchIn{Branch: "feature/one", Changes: "aside", Author: chen}))
	if out.Waiting != 1 {
		t.Fatalf("%+v", out)
	}
	sw(m.Switch(bg, r, SwitchIn{Branch: "main", Author: chen}))
	c := must[Compared](t)(m.Compare(bg, r, CompareIn{Branch: "feature/one"}))
	if c.Ahead != 1 || c.Behind != 0 || len(c.Files) != 1 {
		t.Fatalf("%+v", c)
	}
	if err := m.Rename(bg, r, RenameIn{Branch: "feature/one", Name: "feature/two"}); err != nil {
		t.Fatal(err)
	}
	// Removed although it was never merged, and brought back.
	tip := sh(t, m, dir, "rev-parse", "feature/two")
	d := must[Dropped](t)(m.DropBranches(bg, r, DropIn{Branches: []string{"feature/two"}}))
	if len(d.Points) != 1 || m.tip(bg, r, heads+"feature/two") != "" {
		t.Fatalf("%+v", d)
	}
	if _, err := m.DropBranches(bg, r, DropIn{Branches: []string{"main"}}); err == nil {
		t.Fatal("the open branch was removed")
	}
	if _, err := m.Restore(bg, r, d.Points[0]); err != nil || m.tip(bg, r, heads+"feature/two") != tip {
		t.Fatalf("%v", err)
	}
}

func TestGIT06_T02_HostileNames(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "1\n"})
	r := open(t, m, dir, false)
	for _, n := range []string{"", "-D", "--upload-pack=touch x", "-", "a b", "a\nb", "a\x00b", "a..b", "a~1", "a^{}", "@{u}", "@", "HEAD", "a.lock", "/a", "a/", "a//b", "a\x1b[2J", "a:b", "a\\b", ".a", "refs/heads/*", strings.Repeat("x", 300)} {
		if _, err := m.Switch(bg, r, SwitchIn{Branch: n, New: true, Author: chen}); err == nil {
			t.Errorf("new branch %q", n)
		}
		if _, err := m.Switch(bg, r, SwitchIn{Branch: n, Author: chen}); err == nil {
			t.Errorf("branch %q", n)
		}
		if err := m.Rename(bg, r, RenameIn{Branch: "main", Name: n}); err == nil {
			t.Errorf("rename to %q", n)
		}
		if _, err := m.DropBranches(bg, r, DropIn{Branches: []string{n}}); err == nil {
			t.Errorf("remove %q", n)
		}
		if _, err := m.Copy(bg, r, CopyIn{Branch: n, New: true}); err == nil {
			t.Errorf("copy %q", n)
		}
		if _, err := m.Combine(bg, r, CombineIn{Branch: n, How: "merge", Author: chen}); err == nil {
			t.Errorf("combine %q", n)
		}
		if n != "" {
			if _, err := m.Switch(bg, r, SwitchIn{Branch: "ok", New: true, From: n, Author: chen}); err == nil && n != "HEAD" && n != "@" {
				t.Errorf("from %q", n)
			}
			_, _ = m.git(bg, r, "switch", "main")
			_, _ = m.git(bg, r, "branch", "-D", "ok")
			for _, what := range []string{"commit", "since"} {
				if _, err := m.Undo(bg, r, UndoIn{What: what, Commit: n, Author: chen}); err == nil {
					t.Errorf("undo %s %q", what, n)
				}
			}
			if _, err := m.Bring(bg, r, BringIn{ID: n, Author: chen}); err == nil {
				t.Errorf("bring %q", n)
			}
		}
		if _, err := m.Compare(bg, r, CompareIn{Branch: n}); err == nil && n != "" && n != "HEAD" && n != "@" {
			t.Errorf("compare %q", n)
		}
	}
	if b := sh(t, m, dir, "branch", "--format=%(refname:short)"); b != "main" {
		t.Fatal(b)
	}
}

func TestGIT06_T03_Copy(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "1\n"})
	r := open(t, m, dir, false)
	c := must[CopyOut](t)(m.Copy(bg, r, CopyIn{Branch: "try", New: true}))
	r2 := open(t, m, string(c.Dir), false)
	if m.current(bg, r2) != "try" {
		t.Fatal(m.current(bg, r2))
	}
	if _, err := m.Switch(bg, r, SwitchIn{Branch: "try", Author: chen}); code(err) != "GIT-ELSEWHERE" {
		t.Fatalf("%v", err)
	}
	// Changes in it stop the removal.
	put(t, string(c.Dir), "new.txt", "x")
	if err := m.DropCopy(bg, r, c.Dir); err == nil {
		t.Fatal("unsaved work was removed")
	}
	_ = os.Remove(string(c.Dir) + "/new.txt")
	for _, bad := range []safefs.Name{safefs.Name(dir), "/", safefs.Name(m.Home), "--force", "../x"} {
		if err := m.DropCopy(bg, r, bad); err == nil {
			t.Fatalf("%s was removed", bad)
		}
	}
	if err := m.DropCopy(bg, r, c.Dir); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	// A folder that claims to be a copy of another repository.
	fake := filepath.Join(m.Home, "fake")
	sh(t, m, dir, "worktree", "add", "-q", "-b", "x", filepath.Join(m.Home, "real"))
	_ = os.Mkdir(fake, 0o755)
	b := get(t, filepath.Join(m.Home, "real"), ".git")
	put(t, fake, ".git", b)
	if _, err := m.open(bg, Ref{Dir: safefs.Name(fake)}); err == nil {
		t.Fatal("a false copy was opened")
	}
}

func TestGIT07_T01_CombineAndSolve(t *testing.T) {
	m := module(t)
	for _, how := range []string{"merge", "on-top", "squash"} {
		for _, take := range []string{"mine", "theirs", "both", "hand"} {
			if how != "merge" && take != "both" {
				continue // the decision is the same code; only the way differs
			}
			t.Run(how+"/"+take, func(t *testing.T) {
				dir := fork(t, m)
				r := open(t, m, dir, false)
				before := sh(t, m, dir, "rev-parse", "HEAD")
				look := must[CombineLook](t)(m.Look(bg, r, CombineIn{Branch: "other", How: how}))
				if look.Count != 2 || look.Mine != 1 || look.Known && len(look.Conflicts) != 1 {
					t.Fatalf("%+v", look)
				}
				c := must[Combined](t)(m.Combine(bg, r, CombineIn{Branch: "other", How: how, Author: chen}))
				if c.Open != 1 || c.Point == "" {
					t.Fatalf("%+v", c)
				}
				if s := must[Status](t)(m.Status(bg, r)); s.Doing == "" {
					t.Fatalf("%+v", s)
				}
				if _, err := m.Finish(bg, r, FinishIn{Author: chen}); err == nil {
					t.Fatal("finished with an open conflict")
				}
				x := must[Conflict](t)(m.Conflict(bg, r, "a.txt"))
				if x.Kind != "text" || x.Total != 1 || x.Sections[1].Mine != "mine\n" || x.Sections[1].Theirs != "theirs\n" {
					t.Fatalf("%+v", x)
				}
				if _, err := m.Solve(bg, r, SolveIn{Path: "a.txt", Version: "old", Choices: []Choice{{N: 1, Take: take}}}); err == nil {
					t.Fatal("an old version was taken")
				}
				if _, err := m.Solve(bg, r, SolveIn{Path: "a.txt", Version: x.Version}); err == nil {
					t.Fatal("solved without an answer")
				}
				must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "a.txt", Version: x.Version, Choices: []Choice{{N: 1, Take: take, Text: "by hand\n"}}}))
				c = must[Combined](t)(m.Finish(bg, r, FinishIn{Author: chen}))
				want := map[string]string{"mine": "mine\n", "theirs": "theirs\n", "both": "mine\ntheirs\n", "hand": "by hand\n"}[take]
				if get(t, dir, "a.txt") != "one\n"+want+"three\n" || get(t, dir, "c.txt") != "c\n" || sh(t, m, dir, "status", "--porcelain") != "" || m.current(bg, r) != "main" {
					t.Fatalf("%+v %q", c, get(t, dir, "a.txt"))
				}
				if n := strings.Count(sh(t, m, dir, "log", "-1", "--format=%P"), " ") + 1; how == "merge" != (n == 2) {
					t.Fatalf("%d parents", n)
				}
				if c.Point == "" {
					t.Fatal("no safety copy")
				}
				must[string](t)("", func() error { _, err := m.Restore(bg, r, c.Point); return err }())
				if sh(t, m, dir, "rev-parse", "HEAD") != before || get(t, dir, "a.txt") != "one\nmine\nthree\n" {
					t.Fatal("the way back leads elsewhere")
				}
			})
		}
	}
}

func TestGIT07_T02_CancelAndKinds(t *testing.T) {
	m := module(t)
	for _, how := range []string{"merge", "on-top", "squash"} {
		t.Run(how, func(t *testing.T) {
			dir := fork(t, m)
			put(t, dir, "b.txt", "my unsaved work\n")
			r := open(t, m, dir, false)
			before := sh(t, m, dir, "rev-parse", "HEAD")
			c := must[Combined](t)(m.Combine(bg, r, CombineIn{Branch: "other", How: how, Aside: true, Author: chen}))
			if c.Open != 1 {
				t.Fatalf("%+v", c)
			}
			must[Cancelled](t)(m.Cancel(bg, r, FinishIn{Author: chen}))
			if sh(t, m, dir, "rev-parse", "HEAD") != before || get(t, dir, "b.txt") != "my unsaved work\n" || get(t, dir, "a.txt") != "one\nmine\nthree\n" {
				t.Fatal(sh(t, m, dir, "status"))
			}
			if s := must[Status](t)(m.Status(bg, r)); s.Doing != "" {
				t.Fatalf("%+v", s)
			}
		})
	}
	// Removed on one side, changed on the other; a picture on both sides; a
	// text that holds the marks of a conflict itself.
	dir := repo(t, m, map[string]string{"gone.txt": "1\n", "pic": "a\x00", "marks.txt": "x\n=======\n<<<<<<< HEAD\ny\n"})
	sh(t, m, dir, "switch", "-qc", "other")
	sh(t, m, dir, "rm", "-q", "gone.txt")
	put(t, dir, "pic", "b\x00")
	commit(t, m, dir, "marks.txt", "x\n=======\n<<<<<<< HEAD\ntheirs\n>>>>>>> z\n", "other")
	sh(t, m, dir, "commit", "-qam", "pic")
	sh(t, m, dir, "switch", "-q", "main")
	put(t, dir, "gone.txt", "2\n")
	put(t, dir, "pic", "c\x00")
	put(t, dir, "marks.txt", "x\n=======\n<<<<<<< HEAD\nmine\n")
	sh(t, m, dir, "commit", "-qam", "mine")
	r := open(t, m, dir, false)
	c := must[Combined](t)(m.Combine(bg, r, CombineIn{Branch: "other", How: "merge", Author: chen}))
	if c.Open != 3 {
		t.Fatalf("%+v", c)
	}
	con := func(p string) Conflict { return must[Conflict](t)(m.Conflict(bg, r, safefs.Name(p))) }
	g, p, k := con("gone.txt"), con("pic"), con("marks.txt")
	if g.Kind != "theirs-gone" || p.Kind != "whole" || k.Kind != "text" || k.Total != 1 {
		t.Fatalf("%s %s %s %+v", g.Kind, p.Kind, k.Kind, k.Sections)
	}
	must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "gone.txt", Version: g.Version, Take: "theirs"}))
	must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "pic", Version: p.Version, Take: "theirs"}))
	must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "marks.txt", Version: k.Version, Choices: []Choice{{N: 1, Take: "theirs"}}}))
	if err := m.Reopen(bg, r, "pic"); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	p = con("pic")
	must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "pic", Version: p.Version, Take: "mine"}))
	must[Combined](t)(m.Finish(bg, r, FinishIn{Author: chen}))
	if get(t, dir, "pic") != "c\x00" || !strings.HasPrefix(get(t, dir, "gone.txt"), "?") || get(t, dir, "marks.txt") != "x\n=======\n<<<<<<< HEAD\ntheirs\n>>>>>>> z\n" {
		t.Fatalf("%q %q %q", get(t, dir, "pic"), get(t, dir, "gone.txt"), get(t, dir, "marks.txt"))
	}
	for _, bad := range []safefs.Name{"../x", "/etc/passwd", ".git/config", "-x", ""} {
		if _, err := m.Conflict(bg, r, bad); err == nil {
			t.Errorf("%q", bad)
		}
		if _, err := m.Solve(bg, r, SolveIn{Path: bad, Take: "mine"}); err == nil {
			t.Errorf("solve %q", bad)
		}
	}
}

func TestGIT08_T01_Aside(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "1\n2\n3\n", "b.txt": "b\n"})
	r := open(t, m, dir, false)
	put(t, dir, "a.txt", "1\n2\n3\nmore\n")
	put(t, dir, "new.txt", "n\n")
	for _, bad := range []string{"a\nb", "a\x1b[2J", strings.Repeat("x", 2000)} {
		if _, err := m.PutAside(bg, r, AsideIn{Name: bad, New: true, Author: chen}); err == nil {
			t.Fatalf("name %q", bad)
		}
	}
	a := must[Aside](t)(m.PutAside(bg, r, AsideIn{Name: "--include-untracked", New: true, Author: chen}))
	if sh(t, m, dir, "status", "--porcelain") != "" {
		t.Fatal(sh(t, m, dir, "status", "--porcelain"))
	}
	l := must[[]Aside](t)(m.Asides(bg, r))
	if len(l) != 1 || l[0].Total != 2 || l[0].Branch != "main" || l[0].Name != "--include-untracked" {
		t.Fatalf("%+v", l)
	}
	f := must[[]File](t)(m.AsideFiles(bg, r, a.ID))
	if len(f) != 2 {
		t.Fatalf("%+v", f)
	}
	must[Diff](t)(m.AsideDiff(bg, r, a.ID, "a.txt"))
	// One file, and the entry stays.
	b := must[Brought](t)(m.Bring(bg, r, BringIn{ID: a.ID, Files: []safefs.Name{"new.txt"}, Keep: true, Author: chen}))
	if !b.Kept || get(t, dir, "new.txt") != "n\n" || get(t, dir, "a.txt") != "1\n2\n3\n" {
		t.Fatalf("%+v", b)
	}
	_ = os.Remove(dir + "/new.txt")
	// The same place was changed: refused first, then decided.
	commit(t, m, dir, "a.txt", "1\n2\n3\nother\n", "other")
	if _, err := m.Bring(bg, r, BringIn{ID: a.ID, Author: chen}); code(err) != "GIT-08-E1" {
		t.Fatalf("%v", err)
	}
	if get(t, dir, "a.txt") != "1\n2\n3\nother\n" || sh(t, m, dir, "status", "--porcelain") != "" {
		t.Fatal("something was changed in spite of it")
	}
	b = must[Brought](t)(m.Bring(bg, r, BringIn{ID: a.ID, Conflicts: true, Author: chen}))
	if len(b.Conflicts) != 1 || !b.Kept {
		t.Fatalf("%+v", b)
	}
	x := must[Conflict](t)(m.Conflict(bg, r, "a.txt"))
	must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "a.txt", Version: x.Version, Choices: []Choice{{N: 1, Take: "both"}}}))
	if s := get(t, dir, "a.txt"); s != "1\n2\n3\nother\nmore\n" {
		t.Fatalf("%q", s)
	}
	p := must[string](t)(m.DropAside(bg, r, a.ID, 30))
	if l = must[[]Aside](t)(m.Asides(bg, r)); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	if _, err := m.Restore(bg, r, p); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if l = must[[]Aside](t)(m.Asides(bg, r)); len(l) != 1 {
		t.Fatalf("%+v", l)
	}
}

func TestGIT09_T01_OriginAndPast(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "one\ntwo\n"})
	first := sh(t, m, dir, "rev-parse", "HEAD")
	second := commit(t, m, dir, "a.txt", "one\n  two\n", "form only")
	put(t, dir, "a.txt", "one\n  two\nnot recorded\n")
	r := open(t, m, dir, false)
	o := must[Origins](t)(m.Origin(bg, r, OriginIn{Path: "a.txt"}))
	if len(o.Blocks) != 3 || o.Blocks[0].Commit != first || o.Blocks[1].Commit != second || o.Blocks[2].Commit != "" {
		t.Fatalf("%+v", o)
	}
	if err := m.Skip(bg, r, SkipIn{Commit: second}); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	o = must[Origins](t)(m.Origin(bg, r, OriginIn{Path: "a.txt"}))
	if o.Skipped != 1 || o.Blocks[0].Commit != first || o.Blocks[0].Count != 2 {
		t.Fatalf("%+v", o)
	}
	f := must[Then](t)(m.FileThen(bg, r, ThenIn{Path: "a.txt", Commit: first}))
	if f.Text != "one\ntwo\n" {
		t.Fatalf("%+v", f)
	}
	for _, bad := range []string{"--output=/tmp/x", "HEAD:a.txt", "-L1", "main..x", ""} {
		if _, err := m.FileThen(bg, r, ThenIn{Path: "a.txt", Commit: bad}); err == nil {
			t.Errorf("then %q", bad)
		}
		if err := m.Skip(bg, r, SkipIn{Commit: bad}); err == nil {
			t.Errorf("skip %q", bad)
		}
	}
	for _, bad := range []safefs.Name{"../x", "/etc/passwd", ".git/config", ""} {
		if _, err := m.Origin(bg, r, OriginIn{Path: bad}); err == nil {
			t.Errorf("origin %q", bad)
		}
		if _, err := m.FileThen(bg, r, ThenIn{Path: bad, Commit: first}); err == nil {
			t.Errorf("then %q", bad)
		}
	}
	h := must[History](t)(m.History(bg, r, HistoryIn{Limit: 10, Author: "--all"}))
	if len(h.Commits) != 0 {
		t.Fatalf("%+v", h)
	}
}

func TestGIT10_T01_Undo(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	first := sh(t, m, dir, "rev-parse", "HEAD")
	second := commit(t, m, dir, "a.txt", "2\n", "second")
	commit(t, m, dir, "b.txt", "2\n", "third")
	r := open(t, m, dir, false)
	look := must[UndoLook](t)(m.LookUndo(bg, r, UndoIn{What: "last"}))
	if look.Way != "take-back" || look.Sent || look.Count != 1 {
		t.Fatalf("%+v", look)
	}
	u := must[Undone](t)(m.Undo(bg, r, UndoIn{What: "last", Author: chen}))
	if sh(t, m, dir, "rev-parse", "HEAD") != second || get(t, dir, "b.txt") != "2\n" || u.Point == "" {
		t.Fatalf("%+v", u)
	}
	sh(t, m, dir, "commit", "-qam", "third again")
	tip := sh(t, m, dir, "rev-parse", "HEAD")
	// In the middle: a new commit that reverses, and the history stays.
	u = must[Undone](t)(m.Undo(bg, r, UndoIn{What: "commit", Commit: second, Message: "Back to 1", Author: chen}))
	if get(t, dir, "a.txt") != "1\n" || get(t, dir, "b.txt") != "2\n" || sh(t, m, dir, "rev-parse", "HEAD^") != tip || sh(t, m, dir, "log", "-1", "--format=%s %an") != "Back to 1 Chen" {
		t.Fatalf("%+v", u)
	}
	u = must[Undone](t)(m.Undo(bg, r, UndoIn{What: "since", Commit: first, Author: chen}))
	if get(t, dir, "b.txt") != "1\n" || sh(t, m, dir, "rev-list", "--count", "HEAD") != "5" {
		t.Fatalf("%+v %s", u, sh(t, m, dir, "log", "--oneline"))
	}
	u = must[Undone](t)(m.Undo(bg, r, UndoIn{What: "file", Commit: tip, Path: "b.txt", Author: chen}))
	if get(t, dir, "b.txt") != "2\n" {
		t.Fatalf("%+v", u)
	}
	sh(t, m, dir, "checkout", "-q", "--", ".")
	// A later commit changed the same line.
	sh(t, m, dir, "reset", "-q", "--hard", tip)
	commit(t, m, dir, "a.txt", "3\n", "fourth")
	u = must[Undone](t)(m.Undo(bg, r, UndoIn{What: "commit", Commit: second, Author: chen}))
	if u.Open != 1 {
		t.Fatalf("%+v", u)
	}
	must[Cancelled](t)(m.Cancel(bg, r, FinishIn{Author: chen}))
	if get(t, dir, "a.txt") != "3\n" {
		t.Fatal(get(t, dir, "a.txt"))
	}
	if f := must[[]Former](t)(m.Formers(bg, r)); len(f) == 0 || !slices.ContainsFunc(f, func(x Former) bool { return x.Lost }) {
		t.Fatalf("%+v", f)
	}
}

func TestGIT10_T02_SentStays(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	url := h.add(t, m, "private/x.git", repo(t, m, map[string]string{"a.txt": "1\n"}))
	c := must[Cloned](t)(m.Clone(bg, CloneIn{Address: url, Parent: "p", Name: "x", Access: Access{User: "chen", Secret: "right-secret"}}, nil))
	r, dir := open(t, m, string(c.Path), false), string(c.Path)
	commit(t, m, dir, "a.txt", "2\n", "second")
	must[Sent](t)(m.Send(bg, r, SendIn{SyncIn: SyncIn{Access: Access{User: "chen", Secret: "right-secret"}}}, nil))
	tip := sh(t, m, dir, "rev-parse", "HEAD")
	look := must[UndoLook](t)(m.LookUndo(bg, r, UndoIn{What: "last"}))
	if look.Way != "reverse" || !look.Sent {
		t.Fatalf("%+v", look)
	}
	must[Undone](t)(m.Undo(bg, r, UndoIn{What: "last", Author: chen}))
	if sh(t, m, dir, "rev-parse", "HEAD^") != tip || get(t, dir, "a.txt") != "1\n" {
		t.Fatal("what others have was rewritten")
	}
}

const live = "sk_li" + "ve_4eC39HqLyjWDarjtT1zdp7dc" // no real key

func TestGIT12_T01_Secrets(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	url := h.add(t, m, "private/x.git", repo(t, m, map[string]string{"a.txt": "1\n"}))
	acc := Access{User: "chen", Secret: "right-secret"}
	c := must[Cloned](t)(m.Clone(bg, CloneIn{Address: url, Parent: "p", Name: "x", Access: acc}, nil))
	r, dir := open(t, m, string(c.Path), false), string(c.Path)
	// Recorded in a terminal and then removed: the history still has it.
	commit(t, m, dir, "pay.js", "const key = \""+live+"\"\n", "pay")
	commit(t, m, dir, "pay.js", "const key = process.env.KEY\n", "better")
	_, err := m.Send(bg, r, SendIn{SyncIn: SyncIn{Access: acc}}, nil)
	if code(err) != "GIT-12-E1" {
		t.Fatalf("%v", err)
	}
	b, _ := json.Marshal(fault.From(err))
	if strings.Contains(string(b), live) {
		t.Fatal("the message holds the value")
	}
	s := must[Scanned](t)(m.Scan(bg, r, ScanIn{}, nil))
	if len(s.Findings) != 1 || s.Findings[0].Commit == "" || !s.Full || !s.Whole {
		t.Fatalf("%+v", s)
	}
	if b, _ = json.Marshal(s); strings.Contains(string(b), live) {
		t.Fatal("the list holds the value")
	}
	if _, err = m.Send(bg, r, SendIn{SyncIn: SyncIn{Access: acc}, Marks: []string{s.Findings[0].Mark}}, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}

	// Out of the file, with a reference in its place.
	put(t, dir, "new.js", "a()\nconst key = \""+live+"\"\nb()\n")
	_, err = m.Record(bg, r, RecordIn{Files: []Pick{{Path: "new.js"}}, Message: "x", Author: chen})
	l, _ := fault.From(err).Data["findings"].([]Finding)
	if len(l) != 1 || l[0].Line != 2 {
		t.Fatalf("%+v", fault.From(err))
	}
	in := MoveIn{Path: "new.js", Mark: l[0].Mark, Name: "PAY_KEY"}
	o := must[MoveOut](t)(m.Move(r, in))
	if o.Value != live {
		t.Fatalf("%q", o.Value)
	}
	in.Write = true
	o = must[MoveOut](t)(m.Move(r, in))
	if o.Value != "" || get(t, dir, "new.js") != "a()\nconst key = process.env.PAY_KEY\nb()\n" {
		t.Fatalf("%+v %q", o, get(t, dir, "new.js"))
	}
	if _, err = m.Move(r, in); code(err) != "GIT-CHANGED" {
		t.Fatalf("%v", err)
	}
	for _, n := range []string{"", "a b", "A;rm", "1A", "A\nB"} {
		in.Name = n
		if _, err := m.Move(r, in); code(err) == "GIT-CHANGED" || err == nil {
			t.Errorf("name %q", n)
		}
	}
}

func TestGIT16_T01_Ignore(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"package.json": "{}", "src/a.js": "1", "logs/old.log": "1"})
	put(t, dir, "node_modules/x/i.js", "1")
	put(t, dir, "new.log", "1")
	put(t, dir, ":(top)*.log", "1")
	r := open(t, m, dir, false)
	l := must[IgnoreLook](t)(m.LookIgnore(bg, r, IgnoreLookIn{}))
	if !slices.Contains(l.Stacks, "node") || !slices.ContainsFunc(l.Entries, func(e IgnoreEntry) bool { return e.Entry == "node_modules/" && !e.Has }) {
		t.Fatalf("%+v", l)
	}
	if _, err := m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{"*.log"}}); code(err) != "GIT-RECORDED" {
		t.Fatalf("%v", err)
	}
	if _, err := m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{"src/"}}); code(err) != "GIT-16-E1" && code(err) != "GIT-RECORDED" {
		t.Fatalf("%v", err)
	}
	s := must[IgnoreSet](t)(m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{"*.log", "node_modules/"}, Recorded: "remove"}))
	if s.Dropped != 1 || get(t, dir, "logs/old.log") != "1" {
		t.Fatalf("%+v", s)
	}
	w := must[Why](t)(m.WhyIgnored(bg, r, "new.log"))
	if !w.Ignored || w.Entry != "*.log" || w.List != ".gitignore" || w.Mine {
		t.Fatalf("%+v", w)
	}
	must[IgnoreSet](t)(m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{"own.txt"}, Mine: true}))
	put(t, dir, "own.txt", "1")
	if w = must[Why](t)(m.WhyIgnored(bg, r, "own.txt")); !w.Ignored || !w.Mine {
		t.Fatalf("%+v", w)
	}
	for _, bad := range []string{"", "*", "a\nb", "#x", " x", "**/", "!", strings.Repeat("a", 600)} {
		if _, err := m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{bad}, Anyway: true, Recorded: "leave"}); err == nil {
			t.Errorf("entry %q", bad)
		}
	}
	// The list is a link to somewhere else.
	other := filepath.Join(m.Home, "victim")
	_ = os.WriteFile(other, []byte("keep"), 0o600)
	_ = os.Remove(dir + "/.gitignore")
	_ = os.Symlink(other, dir+"/.gitignore")
	_, _ = m.SetIgnore(bg, r, IgnoreSetIn{Add: []string{"x1"}})
	if text(other) != "keep" {
		t.Fatal("a file outside was changed")
	}
}

// None of the new steps wakes a program of a foreign repository.
func TestGIT06_T04_HooksSleep(t *testing.T) {
	m := module(t)
	dir := fork(t, m)
	owned := filepath.Join(m.Home, "owned")
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "prepare-commit-msg", "post-checkout", "post-index-change", "reference-transaction", "pre-merge-commit", "post-merge", "pre-rebase", "post-rewrite", "applypatch-msg", "pre-auto-gc"} {
		put(t, dir, ".git/hooks/"+h, "#!/bin/sh\ntouch '"+owned+"'\n")
		_ = os.Chmod(dir+"/.git/hooks/"+h, 0o755)
	}
	touch := "touch '" + owned + "'"
	put(t, dir, ".git/info/attributes", "*.txt filter=evil diff=evil\n")
	f, _ := os.OpenFile(dir+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("[filter \"evil\"]\n\tclean = \"" + touch + ";cat\"\n\tsmudge = \"" + touch + ";cat\"\n[core]\n\tfsmonitor = \"" + touch + "\"\n\teditor = \"" + touch + "\"\n[commit]\n\tgpgSign = true\n[gpg]\n\tprogram = \"" + touch + "\"\n[diff \"evil\"]\n\ttextconv = \"" + touch + ";cat\"\n")
	f.Close()
	r := open(t, m, dir, false)
	check := func(what string) {
		t.Helper()
		if _, err := os.Stat(owned); err == nil {
			_ = os.Remove(owned)
			t.Errorf("%s has run a program", what)
		}
	}
	id := m.head(bg, r)
	_, err := m.Switch(bg, r, SwitchIn{Branch: "other", Author: chen})
	must[int](t)(0, err)
	must[Switched](t)(m.Switch(bg, r, SwitchIn{Branch: "main", Author: chen}))
	check("switch")
	c := must[CopyOut](t)(m.Copy(bg, r, CopyIn{Branch: "copy", New: true}))
	must[int](t)(0, m.DropCopy(bg, r, c.Dir))
	check("copy")
	for _, how := range []string{"merge", "on-top", "squash"} {
		must[Combined](t)(m.Combine(bg, r, CombineIn{Branch: "other", How: how, Author: chen}))
		x := must[Conflict](t)(m.Conflict(bg, r, "a.txt"))
		must[Solved](t)(m.Solve(bg, r, SolveIn{Path: "a.txt", Version: x.Version, Take: "theirs"}))
		must[Combined](t)(m.Finish(bg, r, FinishIn{Author: chen}))
		check(how)
		must[int](t)(0, func() error { _, err := m.Undo(bg, r, UndoIn{What: "last", Author: chen}); return err }())
		check("undo after " + how)
		_, _ = m.git(bg, r, "reset", "--hard", id)
		_, _ = m.git(bg, r, "clean", "-fdq")
	}
	must[Undone](t)(m.Undo(bg, r, UndoIn{What: "commit", Commit: id, Author: chen}))
	check("undo")
	put(t, dir, "a.txt", "aside\n")
	a := must[Aside](t)(m.PutAside(bg, r, AsideIn{New: true, Author: chen}))
	must[Brought](t)(m.Bring(bg, r, BringIn{ID: a.ID, Author: chen}))
	check("aside")
	must[Origins](t)(m.Origin(bg, r, OriginIn{Path: "a.txt"}))
	must[Scanned](t)(m.Scan(bg, r, ScanIn{}, nil))
	_, _ = m.FileThen(bg, r, ThenIn{Path: "a.txt", Commit: id})
	_, _ = m.Compare(bg, r, CompareIn{Branch: "other"})
	check("looking")
}

func TestRUN08_BranchWith(t *testing.T) {
	m := module(t)
	dir := repo(t, m, map[string]string{"package.json": "{}", "a.txt": "1\n"})
	put(t, dir, "a.txt", "unsaved\n")
	r := open(t, m, dir, false)
	in := BranchWithIn{Branch: "upgrade", Message: "Upgrade x", Author: chen, Files: []FileText{{"package.json", "{\"x\":2}"}}}
	b := must[BranchMade](t)(m.BranchWith(bg, r, in))
	if m.current(bg, r) != "main" || get(t, dir, "a.txt") != "unsaved\n" || get(t, dir, "package.json") != "{}" {
		t.Fatal("the working folder was changed")
	}
	if s := sh(t, m, dir, "show", "--name-only", "--format=%s", b.Commit); s != "Upgrade x\n\npackage.json" {
		t.Fatal(s)
	}
	if b = must[BranchMade](t)(m.BranchWith(bg, r, in)); b.Branch != "upgrade-2" {
		t.Fatalf("%+v", b)
	}
	for _, p := range []safefs.Name{"../x", ".git/config", "/etc/x", "a/../../b", ""} {
		in.Files[0].Path = p
		if _, err := m.BranchWith(bg, r, in); err == nil {
			t.Errorf("%q", p)
		}
	}
}

func TestGIT02_T01_TestOfAccess(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	src := repo(t, m, map[string]string{"a.txt": "1\n"})
	sh(t, m, src, "branch", "two")
	url := h.add(t, m, "private/x.git", src)
	in := TestIn{Address: url, Write: true, Access: Access{User: "chen", Secret: "right-secret"}}
	o := must[TestOut](t)(m.Test(bg, in))
	if o.Branches != 2 || !o.CanWrite {
		t.Fatalf("%+v", o)
	}
	if s := sh(t, m, h.root+"/private/x.git", "branch", "--format=%(refname:short)"); s != "main\ntwo" {
		t.Fatalf("the test left something: %s", s)
	}
	in.Access.Secret = "wrong-secret"
	_, err := m.Test(bg, in)
	if err == nil {
		t.Fatal("accepted")
	}
	if b, _ := json.Marshal(fault.From(err)); strings.Contains(string(b), "wrong-secret") {
		t.Fatal(string(b))
	}
	// The certificate of an own authority counts for this host only, and comes
	// with the connection.
	ca, _ := os.ReadFile(filepath.Join(m.Home, "ca.pem"))
	m.Env = slices.DeleteFunc(m.Env, func(s string) bool { return strings.HasPrefix(s, "GIT_SSL_CAINFO=") })
	in.Access = Access{User: "chen", Secret: "right-secret"}
	if _, err = m.Test(bg, in); err == nil {
		t.Fatal("an unknown certificate was accepted")
	}
	in.Access.CA = string(ca)
	must[TestOut](t)(m.Test(bg, in))
	// An access for one host never goes to another.
	in.Access = Access{User: "chen", Secret: "right-secret", Host: "git.example.org"}
	n := h.asked.Load()
	if _, err = m.Test(bg, in); code(err) != "GIT-OTHER-HOST" || h.asked.Load() != n {
		t.Fatalf("%v", err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, _ := ssh.MarshalPrivateKey(priv, "")
	in.Access = Access{Key: string(pem.EncodeToMemory(block))}
	if _, err = m.Test(bg, in); code(err) != "GIT-KEY-NEEDS-SSH" {
		t.Fatalf("%v", err)
	}
}

func TestGIT02_T02_Approval(t *testing.T) {
	m := module(t)
	n, page := 0, ""
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_id") != "client-1" {
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		switch r.URL.Path {
		case "/login/device/code":
			_, _ = w.Write([]byte(`{"device_code":"dev-1","user_code":"AB-12","verification_uri":"` + page + `","expires_in":900,"interval":5}`))
		case "/login/oauth/access_token":
			n++
			_, _ = w.Write([]byte([]string{`{"error":"authorization_pending"}`, `{"error":"slow_down"}`, `{"access_token":"tok-1"}`, `{"error":"access_denied"}`}[min(n-1, 3)]))
		}
	}))
	defer s.Close()
	name := strings.TrimPrefix(s.URL, "https://")
	in := ApproveIn{Host: name, Kind: "github", Client: "client-1", CA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))}
	for _, p := range []string{"javascript:alert(1)", "https://evil.example/", "http://" + name + "/x"} {
		page = p
		if _, err := m.Approve(bg, in); code(err) != "GIT-NO-APPROVAL" {
			t.Fatalf("%s: %v", p, err)
		}
	}
	page = s.URL + "/login/device"
	o := must[ApproveOut](t)(m.Approve(bg, in))
	if o.Shown != "AB-12" || o.Code != "dev-1" || o.Page != page {
		t.Fatalf("%+v", o)
	}
	in.Code = o.Code
	for _, want := range []string{"waiting", "slower", "done", "refused"} {
		if o = must[ApproveOut](t)(m.Approve(bg, in)); o.State != want || want == "done" && o.Token != "tok-1" {
			t.Fatalf("%s %+v", want, o)
		}
	}
	in.Client, in.Code = "other", ""
	if _, err := m.Approve(bg, in); code(err) != "GIT-NO-APPROVAL" {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "a/b", "a@b", "-x", "a b", "a\nb"} {
		in.Host = bad
		if _, err := m.Approve(bg, in); err == nil {
			t.Errorf("%q", bad)
		}
	}
}
