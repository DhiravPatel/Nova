package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/logline/fields"
)

func lister(dir, pattern string) Lister {
	return func() ([]File, error) {
		d, err := os.Open(dir)
		if err != nil {
			return nil, err
		}
		defer d.Close()
		return Gather(d, func(n string) (*os.File, error) { return os.Open(filepath.Join(dir, n)) }, pattern, 0)
	}
}

func TestLOG07_Base(t *testing.T) {
	for n, want := range map[string]string{"a.log": "a.log", "a.log.1": "a.log", "a.log.12.gz": "a.log", "a.log-20261227.gz": "a.log", "a.log.old": "a.log", "app.gz": "app", "x": "x"} {
		if g := Base(n); g != want {
			t.Errorf("%s: %s", n, g)
		}
	}
}

func TestLOG07_T05_Patterns(t *testing.T) {
	d := t.TempDir()
	for i := range 60 {
		file(t, d, fmt.Sprintf("job-%03d.log", i), "x\n", t0.Add(time.Duration(i)*time.Minute))
	}
	file(t, d, "job-003.log.1.gz", "x\n", t0)
	file(t, d, "secret.key", "x\n", t0)
	l, err := lister(d, "job-*.log")()
	if err != nil || len(l) != mostFiles || l[0].Name != "job-059.log" {
		t.Fatal(err, len(l))
	}
	if l, _ = lister(d, "job-003.log")(); len(l) != 2 {
		t.Error(len(l))
	}
	h, _ := os.Open(d)
	defer h.Close()
	if l, _ = Gather(h, func(n string) (*os.File, error) { return os.Open(filepath.Join(d, n)) }, "job-*.log", 1); len(l) != 0 && time.Since(t0) > 48*time.Hour {
		t.Error("the age does not count", len(l))
	}
}

// Each run reads only what came after the last one, also when the file was
// put aside in between.
func TestLOG05_T04_RunsGoOnWhereTheyEnded(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.log")
	run := func(after string) (found int64, mark string) {
		s, err := New(Query{Group: true, Levels: []string{"error"}}, nil, fields.Reader{}, 0, time.Time{}, func(p Part) error {
			found += p.Found
			if p.Done {
				mark = p.Mark
				if p.Fault != nil {
					t.Error(p.Fault)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error)
		go func() { done <- s.Run(context.Background(), lister(d, "a.log"), "a.log", nil, after) }()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return found, mark
	}
	add := func(n int) {
		f, _ := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		defer f.Close()
		for range n {
			fmt.Fprintf(f, "%s ERROR broken\n", time.Now().UTC().Format(time.RFC3339Nano))
		}
	}
	add(3)
	n, m := run("")
	if n != 3 {
		t.Error(n)
	}
	if n, _ = run(m); n != 0 {
		t.Error("counted twice", n)
	}
	add(2)
	_ = os.Rename(p, p+".1")
	add(4)
	if n, m = run(m); n != 6 {
		t.Error("after a rotation", n)
	}
	_ = os.Truncate(p, 0)
	add(1)
	if n, m = run(m); n != 1 {
		t.Error("after it was cut", n)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("2026-12-27T10:00:00Z ERROR half")
	f.Close()
	if n, m = run(m); n != 0 {
		t.Error("half a line was counted")
	}
	f, _ = os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(" of it\n")
	f.Close()
	if n, _ = run(m); n != 1 {
		t.Error("the other half is missing", n)
	}
}

func TestLOG01_T04_FollowWithTimes(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.log")
	file(t, d, "a.log", lines(t0, 100, time.Second, func(i int) string { return fmt.Sprint("line ", i) }), t0.Add(100*time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	next, stop, err := Follow(ctx, lister(d, "a.log"), "a.log", Place{At: t0.Add(98 * time.Second).UnixNano()})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	want := func(text string, at int64) {
		t.Helper()
		r, err := next()
		if err != nil || !strings.HasSuffix(r.Text, text) || at != 0 && r.At != at {
			t.Fatalf("%v %+v", err, r)
		}
	}
	want("line 98", t0.Add(98*time.Second).UnixNano())
	want("line 99", t0.Add(99*time.Second).UnixNano())
	_ = os.Rename(p, p+".1")
	_ = os.WriteFile(p, []byte("2026-12-27T11:00:00Z new\n"), 0o600)
	want("new", t0.Add(time.Hour).UnixNano())
}

func TestLOG07_Inspect(t *testing.T) {
	d := t.TempDir()
	file(t, d, "a.log", strings.Repeat("10.0.0.5 - - [27/Dec/2026:10:00:00 +0000] \"GET / HTTP/1.1\" 200 5 \"-\" \"x\"\n", 300)+"password=hunter2hunter2\n", t0)
	f, err := Inspect(lister(d, "a.log"), "a.log", Hide{})
	if err != nil || f.Found.Format != fields.Access || f.Files != 1 || !f.Zoned || strings.Contains(strings.Join(f.Sample, ""), "hunter2") {
		t.Errorf("%v %+v", err, f.Found)
	}
	for n, text := range map[string]string{"b.log": "SQLite format 3\x00\x00", "k.log": "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"} {
		file(t, d, n, text, t0)
		if _, err := Inspect(lister(d, n), n, Hide{}); err == nil {
			t.Errorf("%s was accepted", n)
		}
	}
}

func TestLOG01_T03_Zones(t *testing.T) {
	for _, z := range []string{"Europe/Berlin", "+05:30", "UTC"} {
		if l, err := ZoneBy(z); err != nil || l == nil {
			t.Error(z, err)
		}
	}
	for _, z := range []string{"../../etc/passwd", "/etc/passwd", "Nowhere/City", "Local", strings.Repeat("a", 100)} {
		if _, err := ZoneBy(z); err == nil {
			t.Error("accepted", z)
		}
	}
}

// What a mark says must not tell anything about the secret behind it.
func TestLOG03_MarksAreNotSearched(t *testing.T) {
	d := t.TempDir()
	f := file(t, d, "x", "2026-12-27T10:00:00Z login password=mypasswordis7 done\n", t0)
	g := file(t, d, "y", "2026-12-27T10:00:00Z login password=zzzzzzzzzzz7 done\n", t0)
	for _, w := range []string{"passwordis", "mypass", "hidden: pass", "zzzz"} {
		a, b := search(t, Query{Words: []string{w}}, nil, f), search(t, Query{Words: []string{w}}, nil, g)
		if a.Found != b.Found {
			t.Errorf("%q tells them apart: %d %d", w, a.Found, b.Found)
		}
	}
}
