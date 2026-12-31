package carry

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// Needs root: a disk that is mounted, taken away and exchanged.
func TestBKP02_RealMount(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	dir, _, open := disk(t)
	mount := func() {
		t.Helper()
		if err := unix.Mount("tmpfs", dir, "tmpfs", 0, "size=4m"); err != nil {
			t.Fatal(err)
		}
	}
	mount()
	defer func() { _ = unix.Unmount(dir, unix.MNT_DETACH) }()
	p := Place{Kind: Folder, Folder: dir}
	l, err := Visit(t.Context(), open, p)
	if err != nil || l.SameDisk || l.Total != 4<<20 {
		t.Fatalf("%+v %v", l, err)
	}
	p.Mark = l.Mark
	s := New(open, p)
	if err := s.Put(t.Context(), "a", []byte("a")); err != nil {
		t.Fatal(err)
	}
	code(t, s.Put(t.Context(), "big", random(5<<20)), "BKP-FULL")
	if got := names(t, s, ""); len(got) != 1 {
		t.Error(got)
	}
	// No operation holds the disk after its end.
	if err := unix.Unmount(dir, 0); err != nil {
		t.Fatal(err)
	}
	code(t, s.Put(t.Context(), "a", nil), "BKP-NOT-MOUNTED")
	if e, _ := os.ReadDir(dir); len(e) != 0 {
		t.Error("written to the empty folder")
	}
	mount()
	code(t, s.Put(t.Context(), "a", nil), "BKP-NOT-MOUNTED")
	if l, err = Visit(t.Context(), open, Place{Kind: Folder, Folder: dir}); err != nil {
		t.Fatal(err)
	}
	code(t, s.Put(t.Context(), "a", nil), "BKP-OTHER-DISK")

	here, err := os.MkdirTemp("/var", "nova-bkp-carry")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(here)
	if l, err = Visit(t.Context(), open, Place{Kind: Folder, Folder: here}); err != nil || !l.SameDisk {
		t.Errorf("%+v %v", l, err)
	}
	var a, b unix.Stat_t
	if unix.Stat("/", &a) == nil && unix.Stat("/boot", &b) == nil && a.Dev != b.Dev && !sameDisk(uint64(a.Dev), uint64(b.Dev)) {
		t.Error("/boot is not seen on the same disk")
	}
}
