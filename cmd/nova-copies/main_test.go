package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/vault"
)

type disk struct{ folder }

func (d disk) Put(_ context.Context, name string, b []byte) error {
	p := d.path(name)
	return errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, b, 0o600))
}

func TestReadsWithoutNOVA(t *testing.T) {
	k, err := vault.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	s := vault.NewSecret()
	s.Password = "extra"
	d := disk{folder(t.TempDir())}
	key, _ := k.Close(s, time.Now())
	if err := d.Put(t.Context(), vault.KeyName(k.ID()), key); err != nil {
		t.Fatal(err)
	}
	w, err := k.Write(t.Context(), &vault.Target{Store: d, Index: vault.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	l := w.List()
	ids, n, _ := w.Content(strings.NewReader("hello"))
	mtime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, f := range []vault.File{
		{Path: "", Kind: "folder", Mode: 0o755}, {Path: "src", Kind: "folder", Mode: 0o500, MTime: mtime.UnixNano()}, {Path: "src/a.txt", Kind: "file", Mode: 0o4640, MTime: mtime.UnixNano(), Size: n, Pieces: ids},
		{Path: "src/link", Kind: "link", Link: "/etc/passwd"}, {Path: "../out", Kind: "file", Size: n, Pieces: ids}, {Path: "src/link/x", Kind: "file", Size: n, Pieces: ids}, {Path: "src/lost", Kind: "file", Error: "denied"},
	} {
		if err := l.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := l.End()
	c := vault.Copy{ID: vault.NewCopyID(mtime), At: mtime, Name: "box", Parts: []vault.Part{{Kind: "project", Name: "shop", Files: 1, List: list}}}
	if err := w.Finish(c); err != nil {
		t.Fatal(err)
	}
	good := func(password bool) (vault.Secret, error) {
		if !password {
			t.Error("the password is not asked for")
		}
		return s, nil
	}
	do := func(args ...string) (string, error) {
		o, rest, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = run(t.Context(), o, rest, &out, good)
		return out.String(), err
	}
	f := string(d.folder)
	if out, err := do(f); err != nil || !strings.Contains(out, c.ID) || !strings.Contains(out, "box") {
		t.Error(out, err)
	}
	if out, err := do(f, "latest", "shop", "src"); err != nil || !strings.Contains(out, `"src/a.txt"`) || !strings.Contains(out, "denied") {
		t.Error(out, err)
	}
	if out, err := do("-c", f, "latest", "1", "src/a.txt"); err != nil || out != "hello" {
		t.Error(out, err)
	}
	if out, err := do("-t", f, c.ID); err != nil || !strings.Contains(out, "in order") {
		t.Error(out, err)
	}
	to := filepath.Join(t.TempDir(), "back")
	out, err := do("-x", to, f, "latest", "shop")
	if err == nil || !strings.Contains(out, "denied") || !strings.Contains(out, "../out") {
		t.Error(out, err)
	}
	b, _ := os.ReadFile(to + "/src/a.txt")
	i, err := os.Stat(to + "/src/a.txt")
	if err != nil || string(b) != "hello" || i.Mode() != 0o640 || !i.ModTime().Equal(mtime) {
		t.Error(string(b), i, err)
	}
	if _, err := os.Lstat(filepath.Dir(to) + "/out"); err == nil {
		t.Error("something was written outside")
	}
	_ = os.Chmod(to+"/src", 0o700)

	if err := run(t.Context(), options{}, []string{f}, &bytes.Buffer{}, func(bool) (vault.Secret, error) { return vault.NewSecret(), nil }); !errors.Is(err, vault.ErrKey) {
		t.Error(err)
	}
	// Damage is reported, not restored.
	_ = filepath.WalkDir(f+"/packs", func(p string, e os.DirEntry, _ error) error {
		if !e.IsDir() {
			b, _ := os.ReadFile(p)
			b[40] ^= 1
			_ = os.WriteFile(p, b, 0o600)
		}
		return nil
	})
	if out, err := do("-t", f, "latest"); err == nil || !strings.Contains(out, "damaged") {
		t.Error(out, err)
	}
}
