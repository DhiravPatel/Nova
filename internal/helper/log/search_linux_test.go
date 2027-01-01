package logs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
)

type result struct {
	hits   []logline.Raw
	groups []scan.Group
	found  int64
	looked int64
	mark   string
	fault  error
}

func run(t *testing.T, in logapi.SearchIn) map[int]*result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	in.Seconds = 50
	out := map[int]*result{}
	err := search(&ops.Call{Context: ctx}, in, func(p scan.Part) error {
		r := out[p.Source]
		if r == nil {
			r = &result{}
			out[p.Source] = r
		}
		r.hits, r.groups = append(r.hits, p.Hits...), append(r.groups, p.Groups...)
		r.found += p.Found
		r.looked += p.Looked
		if p.Done {
			r.mark = p.Mark
			if p.Fault != nil {
				r.fault = p.Fault
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLOG03_T01_Journal(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	say := func(unit, script string) {
		if err := exec.Command("/usr/bin/systemd-run", "--wait", "--quiet", "--unit="+unit, "/bin/sh", "-c", script).Run(); err != nil {
			t.Skip("no systemd: ", err)
		}
		_ = exec.Command("/usr/bin/journalctl", "--sync").Run()
	}
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/systemctl", "reset-failed", "nv-log-a.service", "nv-log-b.service").Run()
	})
	from := time.Now().UnixNano()
	say("nv-log-a", `for i in 1 2 3 4 5; do echo "line $i of a"; done; echo "ERROR no card for user 17"; echo "ERROR no card for user 18"; echo "password=hunter2hunter2"`)
	say("nv-log-b", `echo "line 1 of b"`)
	hour := time.Now().Add(-time.Hour).UnixNano()
	both := []logapi.Target{{Kind: "service", Name: "nv-log-a.service"}, {Kind: "service", Name: "nv-log-b.service"}, {Kind: "journal"}}
	r := run(t, logapi.SearchIn{Targets: both, Query: scan.Query{From: from, Words: []string{"line"}}})
	for i := range both {
		if r[i].fault != nil {
			t.Fatal(r[i].fault)
		}
	}
	if r[0].found < 5 || r[1].found < 1 || r[2].found < 6 {
		t.Errorf("%+v %+v %+v", r[0], r[1], r[2])
	}
	for _, h := range r[1].hits {
		if h.Unit != "nv-log-b.service" {
			t.Errorf("%+v", h)
		}
	}
	// The newest ones first.
	if h := r[0].hits; h[0].Text != "line 5 of a" {
		t.Errorf("%+v", h[0])
	}
	if r := run(t, logapi.SearchIn{Targets: both[:1], Query: scan.Query{From: hour, Words: []string{"hunter2"}}}); r[0].found != 0 {
		t.Error("a secret can be searched")
	}
	pos := ""
	for _, h := range r[0].hits {
		if h.Text == "line 3 of a" {
			pos = h.Pos
		}
	}
	c := &ops.Call{Context: context.Background()}
	a, err := around(c, logapi.AroundIn{Target: both[0], Pos: pos, Before: 1, Behind: 2})
	if err != nil || a.At != 1 || len(a.Lines) != 4 || a.Lines[0].Text != "line 2 of a" || a.Lines[3].Text != "line 5 of a" {
		t.Errorf("%v %+v", err, a)
	}
	if a, err = around(c, logapi.AroundIn{Target: both[2], Pos: pos, Full: true, Before: 5}); err != nil || len(a.Lines) != 1 || a.Lines[0].Text != "line 3 of a" {
		t.Errorf("%v %+v", err, a)
	}
	// Runs go on where the last one ended.
	q := scan.Query{From: from, Group: true, Levels: []string{"error"}}
	x := run(t, logapi.SearchIn{Targets: both[2:], Query: q})[0]
	n := int64(0)
	for _, g := range x.groups {
		if g.Unit == "nv-log-a.service" && strings.HasPrefix(g.Title, "ERROR") {
			n += g.Count
		}
	}
	if n != 2 || x.mark == "" {
		t.Errorf("%+v", x)
	}
	say("nv-log-b", `echo "ERROR again"`)
	both[2].After = x.mark
	y := run(t, logapi.SearchIn{Targets: both[2:], Query: q})[0]
	n = 0
	for _, g := range y.groups {
		if strings.HasPrefix(g.Unit, "nv-log-") && strings.HasPrefix(g.Title, "ERROR") {
			n += g.Count
		}
	}
	if n != 1 || y.mark == x.mark || y.fault != nil {
		t.Errorf("%+v", y)
	}
	both[2].After = "s=00000000000000000000000000000000;i=1;b=00000000000000000000000000000000;m=1;t=1;x=1"
	z := run(t, logapi.SearchIn{Targets: both[2:], Query: q})[0]
	t.Logf("an unknown place: %v, %d lines", z.fault, z.looked)
	start := time.Now()
	all := run(t, logapi.SearchIn{Targets: []logapi.Target{{Kind: "journal"}}, Query: scan.Query{Words: []string{"nowhere to be found"}}})[0]
	t.Logf("%d entries in %v", all.looked, time.Since(start))
}

func TestLOG07_T01_AddedFiles(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	d := "/srv/nv-log-test/logs"
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll("/srv/nv-log-test") })
	w := func(n, s string) { _ = os.WriteFile(filepath.Join(d, n), []byte(s), 0o600) }
	w("app.log", "2026-12-27T10:00:00Z ERROR needle\n")
	w("app.log.1", "2026-12-26T10:00:00Z needle\n")
	w("data.log", "\x00\x01needle")
	w("key.log", "-----BEGIN PRIVATE KEY-----\nneedle\n")
	_ = os.Symlink("/etc/shadow", filepath.Join(d, "link.log"))
	_ = os.Symlink("/srv/nv-log-test/logs", "/srv/nv-log-test/log")
	_ = os.Link(filepath.Join(d, "data.log"), filepath.Join(d, "second.log"))
	added := func(p string) logapi.SearchIn {
		return logapi.SearchIn{Targets: []logapi.Target{{Kind: "added", Name: p}}, Query: scan.Query{}}
	}
	if r := run(t, added(d+"/app.log"))[0]; r.found != 2 || r.fault != nil {
		t.Errorf("%+v", r)
	}
	if r := run(t, added(d+"/*.log"))[0]; r.found != 2 {
		t.Errorf("%+v", r)
	}
	c := &ops.Call{Context: context.Background()}
	if l, err := look(c, logapi.LookIn{Name: d + "/app.log"}); err != nil || l.Files != 2 || l.Newest != "app.log" {
		t.Errorf("%v %+v", err, l)
	}
	for _, n := range []string{d + "/link.log", "/srv/nv-log-test/log/app.log", d + "/data.log", d + "/key.log", d + "/absent.log", "/var/log"} {
		if l, err := look(c, logapi.LookIn{Name: n}); err == nil {
			t.Errorf("%s: %+v", n, l)
		} else {
			t.Log(n, err)
		}
		if n != "/var/log" {
			if r := run(t, added(n))[0]; r.found != 0 {
				t.Errorf("%s: %+v", n, r)
			}
		}
	}
}
