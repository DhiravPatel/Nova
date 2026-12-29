package safefs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func put(t testing.TB, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(t testing.TB, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func open(t testing.TB, p string) *Dir {
	t.Helper()
	d, err := Open(Name(p))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func tmp(t testing.TB) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestFIL01_T06_NamesSurviveJSON(t *testing.T) {
	for _, n := range []Name{"plain", "größe.txt", "a\xffb", "\xc3", "line\nbreak", "<script>alert(1)</script>", "\u202egnp.exe", "日本", "a\xed\xa0\x80", "\x01\x7f"} {
		b, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		var back Name
		if err := json.Unmarshal(b, &back); err != nil || back != n {
			t.Errorf("%q came back as %q (%v) by %s", n, back, err, b)
		}
		for _, r := range n.Display() {
			if r < 0x20 || r == 0x202e {
				t.Errorf("display of %q is not safe", n)
			}
		}
	}
	for _, bad := range []string{"a\x00", "a\x00f", "a\x00FF", "a\x00zz", "a\x0061", "\x00c3\x00a4"} {
		if n, err := FromWire(bad); err == nil {
			t.Errorf("%q was read as %q", bad, n)
		}
	}
}

func TestFIL01_HostilePaths(t *testing.T) {
	for _, p := range []Name{"", "a", "../a", "/a/../b", "/a/", "//a", "/a/./b", "/a\x00b", "/..", Name("/" + strings.Repeat("a/", 3000))} {
		if p.CheckPath() == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	for _, n := range []Name{"", ".", "..", "a/b", "/", "a\x00", Name(strings.Repeat("x", 256))} {
		if n.Check() == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	for _, n := range []Name{"", "/a", "a/../b", "../a", "a//b", "a/"} {
		if n.CheckRelative() == nil {
			t.Errorf("relative path %q accepted", n)
		}
	}
}

func TestWriteKeepsWhatMatters(t *testing.T) {
	d := tmp(t)
	f := filepath.Join(d, "a.conf")
	put(t, f, "old")
	os.Chmod(f, 0o640)
	attr := "user.nova"
	hasAttr := unix.Setxattr(f, attr, []byte("kept"), 0) == nil
	os.Symlink("a.conf", filepath.Join(d, "ln"))
	w, err := WriteFile(Name(d+"/ln"), strings.NewReader("new content"), WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if w.InPlace || w.Created || get(t, f) != "new content" {
		t.Fatalf("%+v %q", w, get(t, f))
	}
	if to, _ := os.Readlink(d + "/ln"); to != "a.conf" {
		t.Error("the link was replaced")
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode())
	}
	b := make([]byte, 10)
	if n, err := unix.Getxattr(f, attr, b); hasAttr && (err != nil || string(b[:n]) != "kept") {
		t.Error("extended attribute lost")
	}
	// Hard links stay connected.
	os.Link(f, d+"/second")
	if w, err = WriteFile(Name(f), strings.NewReader("third"), WriteOptions{}); err != nil || !w.InPlace {
		t.Fatal(w, err)
	}
	if get(t, d+"/second") != "third" {
		t.Error("the hard link was broken")
	}
	// Versions.
	if _, err = WriteFile(Name(f), strings.NewReader("x"), WriteOptions{IfVersion: "wrong"}); !errors.Is(err, ErrChanged) {
		t.Error(err)
	}
	if _, err = WriteFile(Name(f), strings.NewReader("x"), WriteOptions{IfVersion: w.Version()}); err != nil {
		t.Error(err)
	}
	if _, err = WriteFile(Name(f), strings.NewReader("x"), WriteOptions{New: true}); !errors.Is(err, fs.ErrExist) {
		t.Error(err)
	}
	if _, err = WriteFile(Name(d+"/gone"), strings.NewReader("x"), WriteOptions{IfVersion: "1"}); !errors.Is(err, ErrChanged) {
		t.Error(err)
	}
	// Nothing unfinished stays.
	if l, _ := filepath.Glob(d + "/.nova*"); len(l) > 0 {
		t.Error(l)
	}
}

func TestWriteReadOnlyFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everything")
	}
	d := tmp(t)
	put(t, d+"/a", "old")
	os.Chmod(d+"/a", 0o444)
	if _, err := WriteFile(Name(d+"/a"), strings.NewReader("x"), WriteOptions{}); !errors.Is(err, fs.ErrPermission) {
		t.Error(err)
	}
	// A folder without write access: the file itself may be changed.
	os.Chmod(d+"/a", 0o644)
	os.Chmod(d, 0o555)
	defer os.Chmod(d, 0o755)
	w, err := WriteFile(Name(d+"/a"), strings.NewReader("new"), WriteOptions{})
	if err != nil || !w.InPlace || get(t, d+"/a") != "new" {
		t.Error(w, err)
	}
}

func TestFIFOsDoNotBlock(t *testing.T) {
	d := tmp(t)
	if err := syscall.Mkfifo(d+"/pipe", 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		dir := open(t, d)
		if _, _, err := dir.OpenFile("pipe"); !errors.Is(err, ErrSpecial) {
			t.Error(err)
		}
		if _, err := WriteFile(Name(d+"/pipe"), strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrSpecial) {
			t.Error(err)
		}
		if _, err := WriteFile("/dev/null", strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrSpecial) {
			t.Error(err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waits for a FIFO")
	}
}

// A folder inside the deleted tree is exchanged for a link again and again.
// Nothing outside may disappear.
func TestFIL09_T01_LinkSwappedDuringDeletion(t *testing.T) {
	d := tmp(t)
	out := d + "/outside"
	for i := range 200 {
		put(t, fmt.Sprintf("%s/f%d", out, i), "precious")
	}
	var stop atomic.Bool
	defer stop.Store(true)
	deadline := time.Now().Add(1500 * time.Millisecond)
	rounds := 0
	for ; time.Now().Before(deadline); rounds++ {
		tree := d + "/tree"
		for i := range 5 {
			put(t, fmt.Sprintf("%s/s%d/x", tree, i), "x")
		}
		stop.Store(false)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; !stop.Load(); i++ {
				s := fmt.Sprintf("%s/s%d", tree, i%5)
				if os.Rename(s, s+"-moved") == nil {
					os.Symlink(out, s)
				}
				runtime.Gosched()
			}
		}()
		r := &Remover{Ctx: context.Background()}
		if err := r.Remove(open(t, d), "tree"); err != nil {
			t.Fatal(err)
		}
		stop.Store(true)
		<-done
		_ = r.Remove(open(t, d), "tree")
		if l, _ := os.ReadDir(out); len(l) != 200 {
			t.Fatalf("round %d: %d of 200 files outside are left", rounds, len(l))
		}
	}
	t.Log(rounds, "rounds")
}

func TestFIL07_T01_LinkSwappedDuringCopy(t *testing.T) {
	d := tmp(t)
	put(t, d+"/outside/secret", "secret")
	var stop atomic.Bool
	for i := range 20 {
		put(t, fmt.Sprintf("%s/tree/s%d/x", d, i), "x")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; !stop.Load(); i++ {
			s := fmt.Sprintf("%s/tree/s%d", d, i%20)
			if os.Rename(s, s+"-m") == nil {
				os.Symlink(d+"/outside", s)
				os.Remove(s)
				os.Rename(s+"-m", s)
			}
		}
	}()
	for i := range 60 {
		n := Name(fmt.Sprintf("copy%d", i))
		c := &Copier{Ctx: context.Background()}
		if err := c.Copy(open(t, d), "tree", open(t, d), n); err != nil {
			t.Fatal(err)
		}
		if err := filepath.WalkDir(d+"/"+string(n), func(p string, e fs.DirEntry, err error) error {
			if e.Name() == "secret" {
				t.Fatal("the copy followed a link to", p)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	stop.Store(true)
	<-done
}

func TestFIL07_T01_CopyKeepsEverything(t *testing.T) {
	d := tmp(t)
	put(t, d+"/src/a", "hello")
	if runtime.GOOS == "linux" {
		put(t, d+"/src/bad\xffname", "raw") // APFS refuses such names
	}
	os.Chmod(d+"/src/a", 0o751)
	os.Link(d+"/src/a", d+"/src/b")
	os.Symlink("/etc/passwd", d+"/src/ln")
	syscall.Mkfifo(d+"/src/pipe", 0o600)
	old := time.Date(2001, 2, 3, 4, 5, 6, 789, time.UTC)
	os.Chtimes(d+"/src/a", old, old)
	f, _ := os.Create(d + "/src/holes")
	f.WriteAt([]byte("end"), 50<<20)
	f.Close()
	os.Chtimes(d+"/src", old, old)
	for _, verify := range []bool{false, true} {
		dst := fmt.Sprintf("dst%v", verify)
		var left []string
		c := &Copier{Ctx: context.Background(), Verify: verify, Left: func(r Name, _ Info, err error) { left = append(left, r.Display()+": "+err.Error()) }}
		if err := c.Copy(open(t, d), "src", open(t, d), Name(dst)); err != nil {
			t.Fatal(err)
		}
		dd := open(t, d+"/"+dst)
		a, _ := dd.Lstat("a")
		b, _ := dd.Lstat("b")
		if a.Mode != 0o751 || !a.Modified.Equal(old) || !a.Same(b) {
			t.Errorf("%+v %+v", a, b)
		}
		if to, _ := dd.Readlink("ln"); to != "/etc/passwd" {
			t.Error(to)
		}
		if st, _ := open(t, d).Lstat(Name(dst)); !st.Modified.Equal(old) {
			t.Error("time of the folder:", st.Modified)
		}
		h, _ := dd.Lstat("holes")
		if h.Size != 50<<20+3 {
			t.Error("size", h.Size)
		}
		if runtime.GOOS == "linux" {
			if !verify && h.Used > 1<<20 {
				t.Errorf("holes were filled: %d bytes", h.Used)
			}
			if p, err := dd.Lstat("pipe"); err != nil || p.Kind != FIFO {
				t.Error("pipe", err)
			}
			if get(t, d+"/"+dst+"/bad\xffname") != "raw" || len(left) > 0 {
				t.Error("left:", left)
			}
		}
	}
}

func TestFIL07_T03_ResumeAndStop(t *testing.T) {
	d := tmp(t)
	for i := range 100 {
		put(t, fmt.Sprintf("%s/src/%d", d, i), strings.Repeat("x", 1000))
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	c := &Copier{Ctx: ctx, Done: func(Name) {
		if n++; n == 40 {
			cancel()
		}
	}}
	if err := c.Copy(open(t, d), "src", open(t, d), "part"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	before, _ := open(t, d+"/part").Lstat("0")
	c = &Copier{Ctx: context.Background(), Resume: true}
	if err := c.Copy(open(t, d), "src", open(t, d), "part"); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.ReadDir(d + "/part"); len(l) != 100 {
		t.Error(len(l))
	}
	if after, err := open(t, d+"/part").Lstat("0"); before.Ino != 0 && (err != nil || !after.Same(before)) {
		t.Error("a finished file was copied again")
	}
}

func TestFIL07_T06_MergePolicies(t *testing.T) {
	for _, p := range []Policy{Skip, KeepBoth, Replace} {
		d := tmp(t)
		put(t, d+"/src/same.txt", "new")
		put(t, d+"/src/deep/x", "new")
		put(t, d+"/dst/same.txt", "old")
		put(t, d+"/dst/deep/y", "old")
		put(t, d+"/aside/x", "")
		aside := open(t, d+"/aside")
		c := &Copier{Ctx: context.Background(), Inside: p, Aside: func(dd *Dir, n Name) error { return dd.Rename(n, aside, n) }}
		if err := c.Merge(open(t, d), "src", open(t, d), "dst"); err != nil {
			t.Fatal(err)
		}
		if get(t, d+"/dst/deep/x") != "new" || get(t, d+"/dst/deep/y") != "old" {
			t.Error(p, "merge")
		}
		want := map[Policy]string{Skip: "old", KeepBoth: "old", Replace: "new"}[p]
		if get(t, d+"/dst/same.txt") != want {
			t.Error(p, get(t, d+"/dst/same.txt"))
		}
		if p == KeepBoth && get(t, d+"/dst/same (2).txt") != "new" {
			t.Error("both were not kept")
		}
		if p == Replace && get(t, d+"/aside/same.txt") != "old" {
			t.Error("the old one was not put away")
		}
	}
}

func TestFIL09_T04_Protected(t *testing.T) {
	home := tmp(t) + "/me"
	put(t, home+"/work/a", "x")
	g := NewGuard(Name(home))
	os.Symlink("/", home+"/work/root")
	for _, p := range []Name{"/etc", "/usr", "/usr/bin", "/bin", "/usr/bin/env", "/dev/null", "/var", "/tmp", Name(home), Name(home).Parent(), Name(home) + "/work/root/etc", Name(home) + "/work/root/usr/lib"} {
		d, n, err := Locate(p)
		if err != nil {
			t.Fatal(p, err)
		}
		if err := g.Check(d, n); !errors.Is(err, ErrProtected) {
			t.Errorf("%s is not protected: %v", p, err)
		}
		d.Close()
	}
	if _, _, err := Locate("/"); err == nil {
		t.Error("the root was located")
	}
	for _, p := range []Name{Name(home) + "/work", Name(home) + "/work/a", Name(home) + "/work/root"} {
		d, n, err := Locate(p)
		if err != nil {
			t.Fatal(err)
		}
		if p.Base() != "root" { // a link to the root: only the link would go
			if err := g.Check(d, n); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		} else if err := g.Check(d, n); err != nil {
			t.Errorf("a link to a protected folder may be deleted: %v", err)
		}
		d.Close()
	}
}

func TestDeepTreeAndManyFiles(t *testing.T) {
	d := tmp(t)
	cur := open(t, d)
	for range 600 { // longer than any path may be
		if err := cur.Mkdir("a-long-name-of-a-folder", 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := cur.Sub("a-long-name-of-a-folder", true)
		if err != nil {
			t.Fatal(err)
		}
		cur.Close()
		cur = next
	}
	cur.Close()
	r := &Remover{Ctx: context.Background(), Kept: func(n Name, err error) { t.Error(len(n), err) }}
	if err := r.Remove(open(t, d), "a-long-name-of-a-folder"); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.ReadDir(d); len(l) != 0 {
		t.Error("something is left")
	}
}

func TestRemoveKeepsAndReports(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may delete everything")
	}
	d := tmp(t)
	put(t, d+"/tree/locked/a", "x")
	put(t, d+"/tree/open/b", "x")
	os.Chmod(d+"/tree/locked", 0o555)
	defer os.Chmod(d+"/tree/locked", 0o755)
	var kept []string
	r := &Remover{Ctx: context.Background(), Kept: func(n Name, err error) { kept = append(kept, string(n)) }}
	if err := r.Remove(open(t, d), "tree"); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0] != "tree/locked/a" {
		t.Error(kept)
	}
	if _, err := os.Stat(d + "/tree/open"); err == nil {
		t.Error("the rest was not deleted")
	}
}

func TestNewItemsFitTheFolder(t *testing.T) {
	d := tmp(t)
	for mode, want := range map[os.FileMode][2]os.FileMode{0o755: {0o755, 0o644}, 0o700: {0o700, 0o600}, 0o775: {0o775, 0o664}, 0o777: {0o775, 0o664}} {
		p := fmt.Sprintf("%s/%o", d, mode)
		os.Mkdir(p, 0o755)
		os.Chmod(p, mode)
		dir := open(t, p)
		if err := dir.NewFolder("d"); err != nil {
			t.Fatal(err)
		}
		if _, err := dir.NewFile("f", nil); err != nil {
			t.Fatal(err)
		}
		a, _ := dir.Lstat("d")
		b, _ := dir.Lstat("f")
		if a.Mode != uint32(want[0]) || b.Mode != uint32(want[1]) {
			t.Errorf("in %o: folder %o, file %o", mode, a.Mode, b.Mode)
		}
		if _, err := dir.NewFile("f", nil); !errors.Is(err, fs.ErrExist) {
			t.Error(err)
		}
	}
}

func TestFreeName(t *testing.T) {
	d := tmp(t)
	put(t, d+"/a.tar.gz", "")
	put(t, d+"/a (2).tar.gz", "")
	put(t, d+"/.env", "")
	long := strings.Repeat("ä", 125) + ".txt"
	put(t, d+"/"+long, "")
	dir := open(t, d)
	for n, want := range map[Name]Name{"a.tar.gz": "a (3).tar.gz", ".env": ".env (2)"} {
		if got, err := dir.FreeName(n); got != want || err != nil {
			t.Error(n, got, err)
		}
	}
	if n, err := dir.FreeName(Name(long)); err != nil || len(n) > 255 || n.Check() != nil {
		t.Error(n, err)
	}
}
