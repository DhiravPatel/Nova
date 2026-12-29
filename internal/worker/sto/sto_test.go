package sto

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

func put(t *testing.T, p string, size int) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(strings.Repeat("0123456789abcde\n", size/16)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func dir(t *testing.T) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mapOf(t *testing.T, p string, least int64) *stoapi.Map {
	t.Helper()
	d, err := safefs.Open(Name(p))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	k := &counter{ctx: context.Background(), m: &stoapi.Map{Path: Name(p)}, least: least, links: map[[2]uint64]struct{}{}, last: time.Now(), tell: func(*stoapi.Map) {}}
	if err := k.whole(d); err != nil {
		t.Fatal(err)
	}
	return k.m
}

func find(n *stoapi.Node, names ...Name) *stoapi.Node {
	for _, x := range names {
		i := slices.IndexFunc(n.Inside, func(c *stoapi.Node) bool { return c.Name == x })
		if i < 0 {
			return nil
		}
		n = n.Inside[i]
	}
	return n
}

func total(n *stoapi.Node) (sum int64) {
	if n.Inside == nil {
		return n.Size
	}
	for _, c := range n.Inside {
		sum += c.Size
	}
	return sum
}

func TestSTO02_T01_NamesTheCulprit(t *testing.T) {
	d := dir(t)
	put(t, d+"/a/deep/big.bin", 8<<20)
	put(t, d+"/.cache/x", 2<<20)
	put(t, d+"/shop/access.log", 3<<20)
	for i := range 300 {
		put(t, fmt.Sprintf("%s/small/%d", d, i), 4096)
	}
	os.Symlink("/", d+"/a/root")
	m := mapOf(t, d, 1<<20)
	if n := find(m.Tree, "a", "deep", "big.bin"); n == nil || n.Size < 8<<20 || n.Kind != "file" {
		t.Fatalf("%+v", n)
	}
	if find(m.Tree, ".cache").Label != "caches" || find(m.Tree, "shop", "access.log").Label != "logs" {
		t.Error("labels")
	}
	if m.Files != 304 || m.Tree.Files != 304 || m.Folders != 6 {
		t.Error(m.Files, m.Tree.Files, m.Folders)
	}
	if s := total(m.Tree); s > m.Tree.Size || s < m.Tree.Size-1<<16 {
		t.Error("parts and whole differ:", s, m.Tree.Size)
	}
	if n := find(m.Tree, "small"); n == nil || n.Inside != nil {
		t.Errorf("small files are named: %+v", n)
	}
}

func TestSTO02_T02_UnreadFolders(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	d := dir(t)
	put(t, d+"/no/x", 4096)
	os.Chmod(d+"/no", 0)
	defer os.Chmod(d+"/no", 0o755)
	if m := mapOf(t, d, 1); m.Unread != 1 || m.UnreadPaths[0] != Name(d+"/no") {
		t.Errorf("%+v", m)
	}
}

func TestSTO02_T03_FirstResultsAreUsable(t *testing.T) {
	k := &counter{m: &stoapi.Map{}, least: 10}
	a, b := &frame{node: &stoapi.Node{Name: "/", Size: 5}}, &frame{node: &stoapi.Node{Name: "open", Size: 1}}
	k.stack = []*frame{a, b}
	add(a, &stoapi.Node{Name: "done", Size: 100}, 10)
	add(b, &stoapi.Node{Name: "part", Size: 50}, 10)
	s := k.snapshot()
	if s.Tree.Size != 156 || find(s.Tree, "open", "part").Size != 50 || a.node.Size != 105 || len(a.node.Inside) != 1 {
		t.Errorf("%+v", s.Tree)
	}
}

func TestSTO02_T04_LinksCountOnce(t *testing.T) {
	d := dir(t)
	put(t, d+"/a/f", 4<<20)
	os.Mkdir(d+"/b", 0o755)
	os.Link(d+"/a/f", d+"/b/f")
	if m := mapOf(t, d, 1<<20); m.Tree.Size > 5<<20 {
		t.Error(m.Tree.Size)
	}
}

func TestSTO02_T07_ManyFiles(t *testing.T) {
	d := dir(t)
	n := 100_000
	if runtime.GOOS != "linux" {
		n = 3000
	}
	for i := range n {
		if i%1000 == 0 {
			os.Mkdir(fmt.Sprintf("%s/%d", d, i/1000), 0o755)
		}
		f, err := os.Create(fmt.Sprintf("%s/%d/%d", d, i/1000, i))
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	at := time.Now()
	m := mapOf(t, d, 1<<20)
	took := time.Since(at)
	runtime.GC()
	runtime.ReadMemStats(&b)
	if m.Files != int64(n) || len(m.Crowded) != min(5, n/1000) {
		t.Error(m.Files, m.Crowded)
	}
	t.Logf("%d files in %v (%.1f s for a million), %d KB kept", n, took, took.Seconds()*1e6/float64(n), (int64(b.HeapAlloc)-int64(a.HeapAlloc))/1024)
}

func bed(t *testing.T) (*Service, string, *ops.Call) {
	d := dir(t)
	os.MkdirAll(d+"/home", 0o755)
	os.MkdirAll(d+"/log", 0o755)
	return NewFor(Name(d+"/home"), Name(d+"/log")), d, &ops.Call{Context: context.Background()}
}

func (s *Service) must(t *testing.T, c *ops.Call, d string) []stoapi.Gain {
	t.Helper()
	l, err := s.gains(c, stoapi.GainsIn{Mount: Name(d)})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestSTO04_T01_ThreeQuickestGains(t *testing.T) {
	s, d, c := bed(t)
	os.MkdirAll(d+"/home/.local/share/nova/trash/files", 0o700)
	os.Chmod(d+"/home/.local/share/nova/trash", 0o700)
	put(t, d+"/home/.local/share/nova/trash/files/abc/x", 5<<20)
	put(t, d+"/home/.cache/y", 3<<20)
	put(t, d+"/home/.npm/_cacache/z", 1<<20)
	put(t, d+"/log/app.log", 40<<20)
	put(t, d+"/log/app.log.1", 2<<20)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(d+"/log/app.log.1", old, old)
	put(t, d+"/log/new.log.1", 2<<20)
	put(t, d+"/home/precious", 1<<20)
	os.Symlink(d+"/home/precious", d+"/home/.cache/link")
	l := s.must(t, c, d)
	if len(l) != 3 || l[0].Kind != "bigLog" || l[1].Kind != "trash" || l[2].Kind != "cache" {
		t.Fatalf("%+v", l)
	}
	out, err := s.clean(c, stoapi.CleanIn{Mount: Name(d), IDs: []string{l[0].ID, l[1].ID, l[2].ID}})
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range out.Done {
		if diff := g.Size - l[i].Size; diff < -64<<10 || diff > 64<<10 {
			t.Errorf("%s: promised %d, freed %d", g.Kind, l[i].Size, g.Size)
		}
	}
	if b, _ := os.ReadFile(d + "/log/app.log"); len(b) > keepTail || len(b) < keepTail-100 || !strings.HasPrefix(string(b), "0123") || !strings.HasSuffix(string(b), "e\n") {
		t.Error("log:", len(b))
	}
	if _, err := os.Stat(d + "/home/precious"); err != nil {
		t.Error("followed a link")
	}
	if _, err := os.Stat(d + "/home/.cache"); err != nil {
		t.Error("the cache folder itself is gone")
	}
	l = s.must(t, c, d)
	if len(l) != 2 || l[0].Kind != "oldLogs" || l[0].Files != 1 {
		t.Fatalf("%+v", l)
	}
	if _, err := s.clean(c, stoapi.CleanIn{Mount: Name(d), IDs: []string{l[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d + "/log/app.log.1"); err == nil {
		t.Error("old log is there")
	}
	if _, err := os.Stat(d + "/log/new.log.1"); err != nil {
		t.Error("a log of today was deleted")
	}
}

func TestSTO04_T05_UnfittingValues(t *testing.T) {
	s, d, c := bed(t)
	put(t, d+"/home/.cache/y", 3<<20)
	for _, ids := range [][]string{nil, {"x"}, {"/etc"}, {"a", "b", "c", "d"}} {
		if _, err := s.clean(c, stoapi.CleanIn{Mount: Name(d), IDs: ids}); err == nil {
			t.Error(ids)
		}
	}
	id := s.must(t, c, d)[0].ID
	// The folder was exchanged for a link after it was offered.
	os.Rename(d+"/home/.cache", d+"/home/other")
	os.Symlink(d+"/home/other", d+"/home/.cache")
	put(t, d+"/victim/v", 1<<20)
	os.Remove(d + "/home/.cache")
	os.Symlink(d+"/victim", d+"/home/.cache")
	if _, err := s.clean(c, stoapi.CleanIn{Mount: Name(d), IDs: []string{id}}); err == nil {
		t.Error("cleaned something else")
	}
	if _, err := os.Stat(d + "/victim/v"); err != nil {
		t.Error("followed a link")
	}
}
