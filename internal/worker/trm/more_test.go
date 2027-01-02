package trm

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

const bash = "/bin/bash"

func marked(t *testing.T) {
	t.Helper()
	// bash of macOS is too old for the marks.
	if out, err := exec.Command(bash, "-c", "echo $((BASH_VERSINFO[0]*100+BASH_VERSINFO[1]))").Output(); err != nil || strings.TrimSpace(string(out)) < "404" {
		t.Skip("no bash with marks")
	}
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

// TRM-05: the saved output becomes a file, as text, with colours, or a chosen
// part of it. Nothing else than colours survives.
func TestTRM05_Save(t *testing.T) {
	b := newBench(t)
	i := b.open("ana")
	s := b.attach("ana", i.ID, nil)
	s.typ(`printf '\033[31mred\033[0m \033]52;c;aGk=\007\033[2Jdone%s\n' 1` + "\n")
	s.until(t, "done1\r\n")
	d := t.TempDir()
	folder := safefs.Name(d)
	var text string
	wait(t, "output on the disk", func() bool {
		_ = os.Remove(d + "/out.txt")
		o, err := call[SaveOut](b, "ana", "term.save", SaveIn{OutputIn: OutputIn{ID: i.ID}, Folder: folder, Name: "out.txt"})
		if err != nil || string(o.Path) != d+"/out.txt" {
			t.Fatal(o, err)
		}
		raw, _ := os.ReadFile(d + "/out.txt")
		text = string(raw)
		return strings.Contains(text, "\nred done1\n") || strings.Contains(text, "red done1\n")
	})
	if strings.ContainsAny(text, "\x1b\x07\r") {
		t.Fatalf("%q", text)
	}
	if _, err := call[SaveOut](b, "ana", "term.save", SaveIn{OutputIn: OutputIn{ID: i.ID, Colours: true}, Folder: folder, Name: "col.txt"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(d + "/col.txt")
	if !bytes.Contains(raw, []byte("\x1b[31mred\x1b[0m done1")) || bytes.Contains(raw, []byte("\x1b]")) || bytes.Contains(raw, []byte("\x1b[2J")) {
		t.Fatalf("%q", raw)
	}
	part := "only this\n"
	if _, err := call[SaveOut](b, "ana", "term.save", SaveIn{OutputIn: OutputIn{ID: i.ID}, Folder: folder, Name: "part.txt", Text: &part}); err != nil {
		t.Fatal(err)
	}
	// Never over an existing file, outside of a folder, or for somebody else.
	for _, in := range []SaveIn{
		{OutputIn: OutputIn{ID: i.ID}, Folder: folder, Name: "part.txt"},
		{OutputIn: OutputIn{ID: i.ID}, Folder: folder, Name: "../x"},
		{OutputIn: OutputIn{ID: i.ID}, Folder: "relative", Name: "x"},
	} {
		if _, err := call[SaveOut](b, "ana", "term.save", in); err == nil {
			t.Errorf("saved as %q in %q", in.Name, in.Folder)
		}
	}
	if _, err := call[SaveOut](b, "bob", "term.save", SaveIn{OutputIn: OutputIn{ID: i.ID}, Folder: folder, Name: "bob.txt"}); code(err) != "NOT-FOUND" {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(d + "/part.txt"); string(raw) != part {
		t.Fatalf("%q", raw)
	}
	o, err := call[TailOut](b, "ana", "term.tail", TailIn{ID: i.ID, Lines: 5})
	if err != nil || !slices.ContainsFunc(o.Lines, func(l string) bool { return strings.HasSuffix(l, "red done1") }) || o.Screen {
		t.Fatal(o, err)
	}
	s.typ(`printf '\033[?1049hsecret screen'; sleep 30` + "\n")
	s.until(t, "secret screen")
	wait(t, "the second screen", func() bool {
		o, _ := call[TailOut](b, "ana", "term.tail", TailIn{ID: i.ID, Lines: 5})
		return o.Screen && !slices.Contains(o.Lines, "secret screen")
	})
}

// TRM-07: only what exists becomes a link; in a container the paths are
// translated; a number has to be a commit.
func TestTRM07_Paths(t *testing.T) {
	d := t.TempDir()
	_ = os.MkdirAll(d+"/src/deep", 0o755)
	_ = os.WriteFile(d+"/src/cart.go", []byte("x"), 0o644)
	_ = os.WriteFile(d+"/with space", []byte("x"), 0o644)
	ids := func(l []Target) (out []string) {
		for _, t := range l {
			out = append(out, t.Text+"="+string(t.Path)+":"+t.Kind)
		}
		return
	}
	o, err := findPaths(t.Context(), PathsIn{Folder: safefs.Name(d), Paths: []string{"src/cart.go", "./src/deep/", "with space", "nothing.go", "/dev/null", "a\x00b", "", "../" + filepath.Base(d) + "/src"}})
	if want := []string{"src/cart.go=" + d + "/src/cart.go:file", "./src/deep/=" + d + "/src/deep:folder", "with space=" + d + "/with space:file", "../" + filepath.Base(d) + "/src=" + d + "/src:folder"}; err != nil || !slices.Equal(ids(o.Found), want) {
		t.Fatal(ids(o.Found), err)
	}
	// In a container.
	o, err = findPaths(t.Context(), PathsIn{Folder: "/app/src", Paths: []string{"cart.go", "/app/src/cart.go", "/etc/passwd", "/app2/src/cart.go", "/app/../etc/passwd"}, Mounts: []Mount{{"/app", d}}})
	if want := []string{"cart.go=" + d + "/src/cart.go:file", "/app/src/cart.go=" + d + "/src/cart.go:file"}; err != nil || !slices.Equal(ids(o.Found), want) {
		t.Fatal(ids(o.Found), err)
	}
	if _, err := findPaths(t.Context(), PathsIn{Folder: "x"}); err == nil {
		t.Fatal("a folder that is none")
	}
	if _, err := findPaths(t.Context(), PathsIn{Folder: "/", Paths: make([]string, pathsMax+1)}); err == nil {
		t.Fatal("too many")
	}
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		t.Skip("no git")
	}
	git := func(a ...string) string {
		c := exec.Command("/usr/bin/git", append([]string{"-C", d, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false"}, a...)...)
		b, err := c.Output()
		if err != nil {
			t.Skip("git: ", err)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "x")
	h, tree := git("rev-parse", "HEAD"), git("rev-parse", "HEAD^{tree}")
	o, _ = findPaths(t.Context(), PathsIn{Folder: safefs.Name(d + "/src"), Commits: []string{h[:8], tree, "deadbeef1", "--help", "HEAD"}})
	if !slices.Equal(o.Commits, []string{h[:8]}) {
		t.Fatal(o.Commits)
	}
}

// TRM-08 and TRM-14 with a real bash.
func TestTRM08_History(t *testing.T) {
	marked(t)
	b := newBench(t)
	d := t.TempDir()
	key := bytes.Repeat([]byte{7}, 32)
	i := b.open("ana", func(in *OpenIn) {
		in.Shell, in.History, in.Project, in.Folder, in.Start = bash, key, "shop", safefs.Name(d), "echo from-the-profile"
	})
	s := b.attach("ana", i.ID, nil)
	s.until(t, "from-the-profile\r\n")
	for _, c := range []string{"echo one", " echo hidden", "export API_TOKEN=abcdef123456", "false", "echo one"} {
		s.typ(c + "\n")
		n := 0
		if s.last.Last != nil {
			n = s.last.Last.N
		}
		for s.last.Last == nil || s.last.Last.N <= n {
			if !s.step() {
				t.Fatal(s.err)
			}
		}
	}
	var h HistoryOut
	wait(t, "the history", func() bool {
		h, _ = call[HistoryOut](b, "ana", "term.history", HistoryIn{Key: key, Limit: 50})
		// The last command is written down a moment after its end.
		return len(h.Entries) >= 3 && h.Entries[0].Times == 2
	})
	var cmds []string
	for _, e := range h.Entries {
		cmds = append(cmds, e.Command)
	}
	if !slices.Equal(cmds, []string{"echo one", "false", "echo from-the-profile"}) || h.Entries[0].Times != 2 || h.Entries[1].Code != 1 || h.Entries[0].Project != "shop" {
		t.Fatalf("%+v", h.Entries)
	}
	if h, _ := call[HistoryOut](b, "ana", "term.history", HistoryIn{Key: key, Limit: 50, Good: true, Search: "ECHO o"}); len(h.Entries) != 2 {
		t.Fatalf("%+v", h.Entries)
	}
	if h, _ := call[HistoryOut](b, "ana", "term.history", HistoryIn{Key: key, Limit: 50, Folder: "/elsewhere"}); len(h.Entries) != 0 {
		t.Fatalf("%+v", h.Entries)
	}
	if h, _ := call[HistoryOut](b, "bob", "term.history", HistoryIn{Key: key, Limit: 50}); len(h.Entries) != 0 {
		t.Fatal("somebody else reads the history")
	}
	if o, err := call[ForgetOut](b, "ana", "term.forget", ForgetIn{Key: key, IDs: h.Entries[0].IDs}); err != nil || o.Count != 2 {
		t.Fatal(o, err)
	}
	if _, err := call[ForgetOut](b, "ana", "term.forget", ForgetIn{Key: key, All: true}); err != nil {
		t.Fatal(err)
	}
	if h, _ := call[HistoryOut](b, "ana", "term.history", HistoryIn{Key: key, Limit: 50}); len(h.Entries) != 0 {
		t.Fatalf("%+v", h.Entries)
	}
}

func TestTRM14_T02_NoMarks(t *testing.T) {
	b := newBench(t)
	i := b.open("ana")
	if _, err := call[keep.Info](b, "ana", "term.bell", BellIn{i.ID, &keep.Bell{Finished: true}}); code(err) != "TRM-14-E1" {
		t.Fatal(err)
	}
	if _, err := call[keep.Info](b, "ana", "term.bell", BellIn{i.ID, &keep.Bell{SilentMs: 1000}}); code(err) != "INVALID" {
		t.Fatal(err)
	}
	now, err := call[keep.Info](b, "ana", "term.bell", BellIn{i.ID, &keep.Bell{SilentMs: 5000, Text: "ready"}})
	if err != nil || now.Bell == nil {
		t.Fatal(now, err)
	}
	s := b.attach("ana", i.ID, nil)
	s.typ("echo rea''dy\n")
	for s.last.Rang == nil {
		if !s.step() {
			t.Fatal(s.err)
		}
	}
	if r := s.last.Rang; r.Why != "text" || !r.Seen {
		t.Fatalf("%+v", r)
	}
	if now, err = call[keep.Info](b, "ana", "term.bell", BellIn{i.ID, nil}); err != nil || now.Bell != nil {
		t.Fatal(now, err)
	}
}

// RBK-02 types a whole line, and never into a running program.
func TestRBK02_Type(t *testing.T) {
	marked(t)
	b := newBench(t)
	i := b.open("ana", func(in *OpenIn) { in.Shell = bash })
	s := b.attach("ana", i.ID, nil)
	for !s.last.Marks {
		if !s.step() {
			t.Fatal(s.err)
		}
	}
	// The first prompt of bash starts small programs of its own.
	wait(t, "the line in the shell", func() bool {
		_, err := call[keep.Info](b, "ana", "term.type", TypeIn{i.ID, "echo t''yped; sleep 3; exit 4", "r1"})
		if err != nil && code(err) != "TRM-BUSY" {
			t.Fatal(err)
		}
		return err == nil
	})
	s.until(t, "typed\r\n")
	if _, err := call[keep.Info](b, "ana", "term.type", TypeIn{i.ID, "echo no", "r2"}); code(err) != "TRM-BUSY" {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "a\nb", "a\x1b[b", "a\x03"} {
		if _, err := call[keep.Info](b, "ana", "term.type", TypeIn{i.ID, bad, ""}); err == nil {
			t.Errorf("typed %q", bad)
		}
	}
}

// TRM-16: politely leaves a program that does not listen alone and says so.
func TestTRM16_T02_Refuses(t *testing.T) {
	b := newBench(t)
	i := b.open("ana")
	s := b.attach("ana", i.ID, nil)
	s.typ("trap '' HUP; echo re''ady; while :; do sleep 1; done\n")
	s.until(t, "ready")
	l, err := call[ListOut](b, "ana", "term.list", struct{}{})
	if err != nil || len(l.Shells) != 1 || os.PathSeparator == '/' && l.Shells[0].Memory == 0 && fileExists("/proc/self") {
		t.Fatal(l, err)
	}
	at := time.Now()
	if _, err := call[keep.Info](b, "ana", "term.end", EndIn{ID: i.ID, How: "politely"}); code(err) != "TRM-16-E1" || time.Since(at) < 9*time.Second {
		t.Fatal(err, time.Since(at))
	}
	if _, err := call[keep.Info](b, "ana", "term.end", EndIn{ID: i.ID, How: "gently"}); code(err) != "INVALID" {
		t.Fatal(err)
	}
	now, err := call[keep.Info](b, "ana", "term.end", EndIn{ID: i.ID, How: "now"})
	if err != nil || now.State != keep.Ended || now.Reason != keep.ByPerson {
		t.Fatal(now, err)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestTRM13_T02_FolderGone(t *testing.T) {
	b := newBench(t)
	o, err := call[OpenOut](b, "ana", "term.open", OpenIn{Limit: 5, Lines: 1000, Shell: "/bin/sh", Folder: "/no/such/place", HomeIfGone: true, Profile: "p1"})
	if err != nil || !o.FolderGone || o.Folder != home() || o.Profile != "p1" {
		t.Fatal(o, err)
	}
	for _, in := range []OpenIn{{Start: "a\nb"}, {Start: strings.Repeat("a", startMax+1)}} {
		in.Limit, in.Shell = 5, "/bin/sh"
		if _, err := call[OpenOut](b, "ana", "term.open", in); code(err) != "INVALID" {
			t.Error(err)
		}
	}
}
