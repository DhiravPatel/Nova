package scr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func version(t *testing.T, dir, file string) string {
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	i, err := d.Lstat(safefs.Name(file))
	if err != nil {
		t.Fatal(err)
	}
	return i.Version()
}

func TestPRJ06_T03_Create(t *testing.T) {
	dir := t.TempDir()
	in := CreateIn{FileIn{safefs.Name(dir), ".env.local"}, "A=1\n"}
	if err := create(in); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dir + "/.env.local")
	i, _ := os.Stat(dir + "/.env.local")
	g, _ := os.ReadFile(dir + "/.gitignore")
	if string(b) != "A=1\n" || i.Mode().Perm() != 0o600 || string(g) != ".env.local\n" {
		t.Fatalf("%q %v %q", b, i.Mode(), g)
	}
	if err := create(in); fault.From(err).Code != "SCR-FILE-THERE" {
		t.Fatal(err)
	}
	in.File = "../x"
	if err := create(in); err == nil {
		t.Fatal("a file outside was written")
	}
}

func TestSCR05_PutAwayAndBack(t *testing.T) {
	t.Setenv("NOVA_DEV_ROOT", t.TempDir())
	dir := t.TempDir()
	write(t, dir+"/.env", "A=1\n")
	write(t, dir+"/.gitignore", "dist")
	at := FileIn{safefs.Name(dir), ".env"}
	if _, err := away(AwayIn{at, "old", true}, time.Now()); fault.From(err).Code != "SCR-FILE-CHANGED" {
		t.Fatal(err)
	}
	v := version(t, dir, ".env")
	out, err := away(AwayIn{at, v, true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/.env"); err == nil {
		t.Error("the file is still there")
	}
	if b, _ := os.ReadFile(dir + "/.gitignore"); string(b) != "dist\n.env\n" {
		t.Errorf("%q", b)
	}
	for _, bad := range []BackIn{{at, "../x.env"}, {FileIn{at.Dir, "a"}, out.Kept}, {at, "none.env"}} {
		if back(bad) == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if err := back(BackIn{at, out.Kept}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dir + "/.env"); string(b) != "A=1\n" {
		t.Errorf("%q", b)
	}
	// After a week it is gone.
	if out, err = away(AwayIn{at, version(t, dir, ".env"), true}, time.Now().Add(-Kept-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dir + "/.gitignore"); strings.Count(string(b), ".env") != 1 {
		t.Errorf("%q", b)
	}
	if err := tidy(time.Now()); err != nil {
		t.Fatal(err)
	}
	if fault.From(back(BackIn{at, out.Kept})).Code != "SCR-FILE-GONE" {
		t.Error("it is kept for longer than a week")
	}
}

func TestSCR07_FindsCopies(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/conf/backup.conf", "a\nb = 'correct horse battery'\n")
	write(t, dir+"/node_modules/x/index.js", "correct horse battery")
	write(t, dir+"/pic", "\x00correct horse battery")
	write(t, dir+"/key.txt", "-----BEGIN\nabcdef\n-----END\n")
	p := redact.NewPrints()
	p.Add("one", "correct horse battery")
	p.Add("two", "-----BEGIN\nabcdef\n-----END")
	out, err := find(context.Background(), FindIn{safefs.Name(dir), *p})
	if err != nil || !out.Whole || len(out.Copies) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	for _, c := range out.Copies {
		if c.Kind == "one" && (c.File != "conf/backup.conf" || c.Line != 2) || c.Kind == "two" && c.File != "key.txt" {
			t.Errorf("%+v", c)
		}
	}
}

func TestSCR05_WhichFiles(t *testing.T) {
	for n, want := range map[string]bool{".env": true, ".env.production": true, ".env.example": false, ".envrc": false, "x.env": false, ".env/../x": false} {
		if envFile(n) != want {
			t.Error(n)
		}
	}
}
