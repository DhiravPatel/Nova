package carry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/vault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func disk(t *testing.T) (dir string, f *folders, open Open) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f = newFolders()
	f.never = []safefs.Name{safefs.Name(dir) + "/system"} // the folder of the test lies in /tmp
	return dir, f, serve(t, newCarrier(f.site))
}

func TestBKP02_Folder(t *testing.T) {
	dir, _, open := disk(t)
	p := Place{Kind: Folder, Folder: dir, Prefix: "one"}
	code(t, New(open, p).Put(t.Context(), "a", nil), "BKP-NOT-MOUNTED")
	if l, _ := os.ReadDir(dir); len(l) != 0 {
		t.Fatal("something was written without a visit")
	}
	l, err := Visit(t.Context(), open, p)
	if err != nil || !l.Deletes || l.Lock != "off" || l.Free <= 0 || l.Total <= 0 || l.Mark == "" || l.Up <= 0 {
		t.Fatalf("%+v %v", l, err)
	}
	st, err := os.Stat(dir + "/nova-copies")
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatal(st, err)
	}
	p.Mark = l.Mark
	behave(t, New(open, p))
	if again, err := Visit(t.Context(), open, Place{Kind: Folder, Folder: dir}); err != nil || again.Mark != l.Mark {
		t.Error("the mark changed", err)
	}
}

func TestBKP02_FolderOfAMissingDisk(t *testing.T) {
	dir, _, open := disk(t)
	p := Place{Kind: Folder, Folder: dir}
	l, err := Visit(t.Context(), open, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Mark = l.Mark
	s := New(open, p)
	if err := os.Rename(dir+"/nova-copies", dir+"/away"); err != nil { // as if the disk was taken out
		t.Fatal(err)
	}
	if f := code(t, s.Put(t.Context(), "a", nil), "BKP-NOT-MOUNTED"); f.Data["again"] != true {
		t.Error(f.Data)
	}
	code(t, s.List(t.Context(), "", nil), "BKP-NOT-MOUNTED")
	_, err = Visit(t.Context(), open, p)
	code(t, err, "BKP-NOT-MOUNTED")
	if _, err := os.Stat(dir + "/nova-copies"); !os.IsNotExist(err) {
		t.Fatal("the folder was made on the wrong disk")
	}
	q := p
	q.Mark = "" // set up anew: another disk
	if _, err := Visit(t.Context(), open, q); err != nil {
		t.Fatal(err)
	}
	code(t, s.Put(t.Context(), "a", nil), "BKP-OTHER-DISK")
}

func TestBKP02_FolderRefusals(t *testing.T) {
	dir, _, open := disk(t)
	for _, n := range []string{"system", "good", "foreign/nova-copies"} {
		if err := os.MkdirAll(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(dir+"/good", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]string{"/": "BKP-SYSTEM-FOLDER", dir + "/system": "BKP-SYSTEM-FOLDER", "/usr/lib": "BKP-SYSTEM-FOLDER", dir + "/link": "BKP-FOLDER-LINK",
		dir + "/none": "BKP-FOLDER", "relative": "INVALID", dir + "/good/../system": "INVALID", "": "INVALID"} {
		_, err := Visit(t.Context(), open, Place{Kind: Folder, Folder: at})
		code(t, err, want)
	}
	real := newFolders()
	for _, at := range []string{"/", "/etc", "/etc/x", "/usr", "/proc/1", "/var/lib/nova", "/var/lib/nova/core", "/home", "/home/anna/x", "/root", "/run/nova", "/tmp"} {
		_, err := real.site(t.Context(), Place{Kind: Folder, Folder: at}, OpLook)
		code(t, err, "BKP-SYSTEM-FOLDER")
	}
	_, err := Visit(t.Context(), open, Place{Kind: S3})
	code(t, err, "BKP-KIND")

	p := Place{Kind: Folder, Folder: dir + "/good"}
	if _, err := Visit(t.Context(), open, p); err != nil {
		t.Fatal(err)
	}
	s := New(open, p)
	// A link inside is never followed.
	if err := os.WriteFile(dir+"/secret", []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	inside := dir + "/good/nova-copies/"
	_ = os.Symlink(dir+"/secret", inside+"a")
	_ = os.Symlink(dir, inside+"up")
	_, err = s.Get(t.Context(), "a", 0, -1)
	code(t, err, "BKP-FOREIGN")
	_, err = s.Get(t.Context(), "up/secret", 0, -1)
	code(t, err, "BKP-FOREIGN")
	code(t, s.Put(t.Context(), "up/new", nil), "BKP-FOREIGN")
	if got := names(t, s, ""); len(got) != 0 {
		t.Error(got)
	}
	if os.Getuid() != 0 {
		if err := s.Put(t.Context(), "k/x", nil); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(inside+"k", 0o500)
		if err := s.Delete(t.Context(), "k/x"); !errors.Is(err, vault.ErrKept) {
			t.Error(err)
		}
		code(t, s.Put(t.Context(), "k/y", nil), "BKP-NO-WRITE")
		_ = os.Chmod(inside+"k", 0o700)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.List(ctx, "", nil); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// The helper asks for a ticket; the kinds of the sender are not for it.
func TestBKP02_HelperOffersFolders(t *testing.T) {
	r := ops.New("helper")
	Register(r)
	if got := strings.Join(r.Names(), " "); got != "carry.delete carry.get carry.list carry.look carry.put" {
		t.Error(got)
	}
}
