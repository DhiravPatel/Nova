package logs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func run(t *testing.T, in logapi.SearchIn) (hits []logline.Raw, last scan.Part) {
	t.Helper()
	in.Seconds = 20
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := search(&ops.Call{Context: ctx}, in, func(p scan.Part) error { hits, last = append(hits, p.Hits...), p; return nil }); err != nil {
		t.Fatal(err)
	}
	return hits, last
}

func TestLOG03_FilesOfThePerson(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	w := func(n, s string) { _ = os.WriteFile(filepath.Join(d, n), []byte(s), 0o600) }
	w("a.log", "2026-12-27T10:00:00Z one\n2026-12-27T10:00:01Z two\n")
	w("a.log.1", "2026-12-26T10:00:00Z one\n")
	_ = os.Symlink(filepath.Join(d, "a.log"), filepath.Join(d, "current.log"))
	path := func(n string) logapi.Target {
		return logapi.Target{Kind: logapi.Path, Path: safefs.Name(filepath.Join(d, n))}
	}
	for n, want := range map[string]int{"a.log": 2, "current.log": 1, "a*.log": 2} {
		if h, p := run(t, logapi.SearchIn{Targets: []logapi.Target{path(n)}, Query: scan.Query{Words: []string{"one"}}}); len(h) != want || p.Fault != nil {
			t.Errorf("%s: %+v %v", n, h, p.Fault)
		} else if a, err := around(logapi.AroundIn{Target: path(n), Pos: h[0].Pos, Behind: 1}); err != nil || a.At != 0 || a.Lines[0].Text != h[0].Text {
			t.Errorf("%s: %v %+v", n, err, a)
		}
	}
	if _, p := run(t, logapi.SearchIn{Targets: []logapi.Target{path("none.log")}}); p.Fault == nil {
		t.Error("a file that is not there")
	}
	for _, x := range []logapi.Target{{Kind: "service", Name: "ssh.service"}, {Kind: "path", Path: "relative.log"}, {Kind: "path", Path: "/a/../b"}} {
		if err := search(&ops.Call{Context: context.Background()}, logapi.SearchIn{Targets: []logapi.Target{x}, Seconds: 1}, func(scan.Part) error { return nil }); err == nil {
			t.Errorf("accepted: %+v", x)
		}
	}
	if _, err := around(logapi.AroundIn{Target: path("a.log"), Pos: "../../etc/passwd:0"}); err == nil {
		t.Error("another file was opened")
	}
}

func TestLOG03_OutputOfPrograms(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NOVA_DEV_ROOT", root)
	d := filepath.Join(root, "state", "units", "project01-main")
	_ = os.MkdirAll(d, 0o700)
	var b strings.Builder
	for i := range 10 {
		fmt.Fprintf(&b, "%d %d o ERROR number %d\n", i+1, 1_800_000_000_000+i, i)
	}
	_ = os.WriteFile(filepath.Join(d, "log"), []byte(b.String()), 0o600)
	x := logapi.Target{Kind: logapi.Program, Name: "project01-main"}
	h, p := run(t, logapi.SearchIn{Targets: []logapi.Target{x}})
	if len(h) != 10 || h[0].Text != "ERROR number 9" || h[0].At != 1_800_000_000_009e6 || p.Mark != "10" {
		t.Errorf("%+v %q", h, p.Mark)
	}
	x.After = "8"
	if h, _ = run(t, logapi.SearchIn{Targets: []logapi.Target{x}}); len(h) != 2 {
		t.Error(len(h))
	}
	if a, err := around(logapi.AroundIn{Target: x, Pos: "5", Before: 2, Behind: 1}); err != nil || a.At != 2 || len(a.Lines) != 4 {
		t.Errorf("%v %+v", err, a)
	}
	n := 0
	if err := program(&ops.Call{Context: context.Background()}, logapi.FileIn{Program: "project01-main", Place: logapi.Place{Lines: 3, Limit: 3}}, func(b logline.Batch) error { n += len(b.Lines); return nil }); err != nil || n != 3 {
		t.Error(err, n)
	}
	if _, err := output("../../../etc"); err == nil {
		t.Error("a folder outside")
	}
}

func TestLOG07_T01_Find(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	w := func(n, s string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o700)
		_ = os.WriteFile(filepath.Join(d, n), []byte(s), 0o600)
	}
	w("storage/logs/app.log", "x\n")
	w("storage/logs/app.log.1", "x\n")
	w("node_modules/x/x.log", "x\n")
	w("main.go", "x\n")
	w("bad.log", "\x00\x01")
	for i := range 20 {
		w(fmt.Sprintf("jobs/job-%d.log", i), "x\n")
	}
	l := find(&ops.Call{Context: context.Background()}, []safefs.Name{safefs.Name(d)})
	got := map[string]int{}
	for _, c := range l {
		if r, ok := strings.CutPrefix(c.Path, d+"/"); ok {
			got[r] = c.Like
		}
	}
	if len(got) != 2 || got["storage/logs/app.log"] != 1 || got["jobs/job-*.log"] != 20 {
		t.Errorf("%+v", got)
	}
}
