package sto

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// large writes a file whose blocks are really taken, quickly.
func large(t *testing.T, p string, size int, age time.Duration) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestSTO03_LevelsAndWhatStays(t *testing.T) {
	d := dir(t)
	s := NewFor(Name(d+"/me"), Name(d+"/srv"))
	c := &ops.Call{Context: context.Background()}
	year := 400 * 24 * time.Hour
	put(t, d+"/me/.cache/a/x", 2<<20)
	put(t, d+"/me/.npm/_cacache/live/main.go", 1<<20) // a project lies inside
	large(t, d+"/me/old/movie.bin", 101<<20, year)
	large(t, d+"/me/old/young.bin", 101<<20, 30*24*time.Hour)
	large(t, d+"/srv/shop/dump.bin", 101<<20, year)
	large(t, d+"/srv/shop/app.log.1", 21<<20, year)
	large(t, d+"/srv/else/app.log.1", 2<<20, year)
	in := stoapi.TidyIn{Mount: Name(d), Projects: []Name{Name(d + "/srv/shop"), Name(d + "/me/.npm/_cacache/live")}}
	look := func(level string) map[string]stoapi.Spare {
		t.Helper()
		in.Level = level
		out, err := s.tidy(c, in)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]stoapi.Spare{}
		for _, x := range out.Items {
			m[x.Kind+" "+x.Path.Base().Display()] = x
		}
		return m
	}
	if m := look(stoapi.Harmless); len(m) != 1 || m["cache .cache"].Level != stoapi.Harmless {
		t.Errorf("harmless: %+v", m)
	}
	if m := look(stoapi.Sensible); len(m) != 3 || m["oldLogs srv"].Files != 1 || m["projectLogs shop"].Stays != "project" {
		t.Errorf("sensible: %+v", m)
	}
	m := look(stoapi.Thorough)
	movie, dump := m["forgotten movie.bin"], m["forgotten dump.bin"]
	if len(m) != 5 || movie.Stays != "" || movie.Owner == "" || movie.Changed.IsZero() || dump.Stays != "project" {
		t.Errorf("thorough: %+v", m)
	}

	// What only stays for information cannot be removed, whoever asks.
	if _, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: in, IDs: []string{dump.ID, m["projectLogs shop"].ID}}); fault.From(err).Code != "STO-NO-GAIN" {
		t.Error("removed something of a project:", err)
	}
	// Changed since it was shown: another file now.
	now := time.Now().Add(-year + time.Hour)
	os.Chtimes(d+"/me/old/movie.bin", now, now)
	if _, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: in, IDs: []string{movie.ID}}); fault.From(err).Code != "STO-NO-GAIN" {
		t.Error("removed a file that had changed:", err)
	}
	movie = look(stoapi.Thorough)["forgotten movie.bin"]
	out, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: in, IDs: []string{movie.ID}})
	if err != nil || out.Freed < 101<<20 || out.Files != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	for p, want := range map[string]bool{"/me/old/movie.bin": false, "/me/old/young.bin": true, "/srv/shop/dump.bin": true, "/srv/shop/app.log.1": true, "/me/.cache/a/x": true} {
		if _, err := os.Stat(d + p); (err == nil) != want {
			t.Errorf("%s: there %v, want %v", p, err == nil, want)
		}
	}
	// A level cannot remove what belongs to a later one.
	in.Level = stoapi.Harmless
	if _, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: in, IDs: []string{m["oldLogs srv"].ID}}); fault.From(err).Code != "STO-NO-GAIN" {
		t.Error("the harmless level removed logs:", err)
	}
	in.Level = stoapi.Sensible
	if _, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: in, IDs: []string{m["cache .cache"].ID, m["oldLogs srv"].ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d + "/me/.npm/_cacache/live/main.go"); err != nil {
		t.Error("a project inside a cache is gone")
	}
}

func TestSTO03_T03_NewAndLargeIsOnlyNamed(t *testing.T) {
	d := dir(t)
	p := d + "/me/new.bin"
	large(t, p, 1, 0)
	f, _ := os.OpenFile(p, os.O_WRONLY, 0)
	b := make([]byte, 8<<20)
	for i := range 130 {
		if _, err := f.WriteAt(b, int64(i)*int64(len(b))); err != nil {
			t.Skip("no room for a large file:", err)
		}
	}
	f.Close()
	s := NewFor(Name(d + "/me"))
	out, err := s.tidy(&ops.Call{Context: context.Background()}, stoapi.TidyIn{Mount: Name(d), Level: stoapi.Thorough})
	if err != nil || len(out.Items) != 1 || out.Items[0].Stays != "new" || out.Items[0].Owner == "" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestSTO03_T05_Unfitting(t *testing.T) {
	d := dir(t)
	s := NewFor(Name(d))
	c := &ops.Call{Context: context.Background()}
	for _, l := range []string{"", "all", "Harmless", "harmless\n", "../x"} {
		if _, err := s.tidy(c, stoapi.TidyIn{Mount: Name(d), Level: l}); fault.From(err).Code != "INVALID" {
			t.Errorf("level %q: %v", l, err)
		}
	}
	for _, m := range []Name{"", "x", "/a/../b", "/\x00"} {
		if _, err := s.tidy(c, stoapi.TidyIn{Mount: m, Level: "harmless"}); err == nil {
			t.Errorf("mount %q was taken", m)
		}
	}
	for _, ids := range [][]string{nil, slices.Repeat([]string{"x"}, mostChosen+1)} {
		if _, err := s.tidyRun(c, stoapi.TidyRunIn{TidyIn: stoapi.TidyIn{Mount: Name(d), Level: "harmless"}, IDs: ids}); fault.From(err).Code != "INVALID" {
			t.Errorf("%d ids: %v", len(ids), err)
		}
	}
}
