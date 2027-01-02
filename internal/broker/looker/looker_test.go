package looker

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func put(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestCTR19_FilesStayInside(t *testing.T) {
	v, out := t.TempDir(), t.TempDir()
	put(t, out+"/secret", "no")
	put(t, v+"/a/b.txt", "one")
	_ = os.Symlink(out, v+"/way")
	_ = os.Symlink("../../../../etc/passwd", v+"/pass")
	for _, p := range []string{"way/secret", "pass", "../secret", Bin, Bin + "/x", "a\x00"} {
		var b bytes.Buffer
		if err := read(v, In{Path: p}, &b); err != nil {
			t.Fatal(err)
		}
		var o Out
		if json.Unmarshal(b.Bytes(), &o); o.Error == "" {
			t.Errorf("%q was read: %s", p, b.String())
		}
	}
	for _, p := range []string{"way/new", Bin + "/x", ".", "way"} {
		if _, err := write(v, In{Path: p, Size: 1}, strings.NewReader("x")); err == nil {
			t.Errorf("%q was written", p)
		}
		if _, err := rename(v, In{Path: "a", To: p}); err == nil {
			t.Errorf("a was moved to %q", p)
		}
	}
	if l, _ := os.ReadDir(out); len(l) != 1 {
		t.Fatal("something was written outside")
	}
	l, err := list(v, In{})
	if err != nil || l.Total != 3 || l.Entries[0].Kind != "folder" || l.Entries[2].Target != out {
		t.Fatalf("%+v %v", l, err)
	}
	if l, _ := list(v, In{From: 99}); len(l.Entries) != 0 {
		t.Fatal("more than there is")
	}
}

func TestCTR19_WriteAndUndo(t *testing.T) {
	v := t.TempDir()
	put(t, v+"/a.txt", "one")
	o, err := write(v, In{Path: "b.txt", Size: 3}, strings.NewReader("new"))
	if err != nil || o.Undo != "" {
		t.Fatal(err)
	}
	if _, err := write(v, In{Path: "b.txt", Size: 3}, strings.NewReader("two")); codeOf(err).Error != "exists" {
		t.Fatal(err)
	}
	if _, err := write(v, In{Path: "b.txt", Size: 3, Version: "x"}, strings.NewReader("two")); codeOf(err).Error != "changed" {
		t.Fatal(err)
	}
	if _, err := write(v, In{Path: "b.txt", Size: 9, Version: o.Version}, strings.NewReader("two")); err == nil {
		t.Fatal("half a file was accepted")
	}
	if o, err = write(v, In{Path: "b.txt", Size: 3, Version: o.Version}, strings.NewReader("two")); err != nil {
		t.Fatal(err)
	}
	if _, err = undo(v, In{Path: "b.txt", Version: o.Undo}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(v + "/b.txt"); string(b) != "new" {
		t.Fatalf("%s", b)
	}
	o, err = remove(v, In{Path: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := undo(v, In{Path: "../a.txt", Version: "../" + o.Undo}); err == nil {
		t.Fatal("a strange word was accepted")
	}
	if _, err := undo(v, In{Path: "a.txt", Version: o.Undo}); err != nil {
		t.Fatal(err)
	}
	if l, _ := filepath.Glob(v + "/.nova-part-*"); len(l) > 0 {
		t.Fatal("a part was left")
	}
}

func TestCTR18_See(t *testing.T) {
	for name, files := range map[string][]string{"postgresql": {"18/docker/PG_VERSION", "18/docker/global/1"}, "redis": {"dump.rdb"}, "mariadb": {"ibdata1", "aria_log_control"}, "": {"index.html"}} {
		v := t.TempDir()
		for _, f := range files {
			put(t, v+"/"+f, "18\n")
		}
		if s := See(v); s.Kind != name || s.Empty || !s.Sure || name == "postgresql" && s.Major != "18" {
			t.Errorf("%s: %+v", name, s)
		}
	}
	if s := See(t.TempDir()); !s.Empty {
		t.Error("an empty one is not empty")
	}
}

// shutFS cannot be read at one place.
type shutFS struct {
	fs.FS
	at string
}

func (f shutFS) ReadDir(n string) ([]fs.DirEntry, error) {
	if n == f.at {
		return nil, &fs.PathError{Op: "readdir", Path: n, Err: syscall.EIO}
	}
	return fs.ReadDir(f.FS, n)
}

// An empty volume is removed without asking for its data, so one that cannot
// be read must not count as empty.
func TestCTR18_WhatCannotBeReadIsNotEmpty(t *testing.T) {
	v := t.TempDir()
	put(t, v+"/a/x", "1")
	for _, at := range []string{".", "a"} {
		s := Seen{Sure: true}
		s.count(shutFS{os.DirFS(v), at}, func(string) bool { return false })
		if s.Empty || s.Sure {
			t.Errorf("%s: %+v", at, s)
		}
	}
}

func TestCTR18_Copy(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put(t, a+"/d/x", "hello")
	_ = os.Link(a+"/d/x", a+"/twin")
	_ = os.Symlink("d/x", a+"/link")
	_ = os.Chmod(a+"/d", 0o711)
	o, err := copyAll(context.Background(), a, b)
	if err != nil || o.Files != 1 {
		t.Fatalf("%+v %v", o, err)
	}
	x, _ := os.Stat(b + "/d/x")
	y, _ := os.Stat(b + "/twin")
	d, _ := os.Stat(b + "/d")
	if l, _ := os.Readlink(b + "/link"); !os.SameFile(x, y) || l != "d/x" || d.Mode().Perm() != 0o711 || x.Mode().Perm() != 0o640 {
		t.Fatal("the copy differs")
	}
	if _, err := copyAll(context.Background(), a, b); codeOf(err).Error != "exists" {
		t.Fatal("a copy went into a full volume")
	}
}

func TestCTR20_Reach(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	host, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	if l := Reach(context.Background(), host, port); len(l) != 3 || l[2].Detail != "web 404" {
		t.Fatalf("%+v", l)
	}
	s.Close()
	if l := Reach(context.Background(), host, port); len(l) != 2 || l[1].Why != "refused" {
		t.Fatalf("%+v", l)
	}
	if l := Reach(context.Background(), "no-such-name.invalid", 1); len(l) != 1 || l[0].Good {
		t.Fatalf("%+v", l)
	}
}
