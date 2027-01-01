package sto

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestSTO04_T07_Reserve(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	d := t.TempDir()
	if out, err := exec.Command("/usr/bin/mount", "-t", "tmpfs", "-o", "size=100m", "tmpfs", d).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	defer exec.Command("/usr/bin/umount", "-l", d).Run()
	h := &helper{dir: safefs.Name(d), root: true}
	c := &ops.Call{Context: context.Background()}
	r, err := h.build(c, struct{}{})
	if err != nil || r.Want > 2_100_000 || r.Want < 2_000_000 || r.Size < r.Want {
		t.Fatal(r, err)
	}
	st, err := os.Lstat(d + "/emergency-reserve")
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	// The disk is full: the reserve can still be released.
	f, _ := os.Create(d + "/fill")
	for buf := make([]byte, 4096); ; {
		if _, err := f.Write(buf); err != nil {
			break
		}
	}
	f.Close()
	if err := os.WriteFile(d+"/x", make([]byte, 8192), 0o600); err == nil {
		t.Fatal("the disk is not full")
	}
	if r, err = h.release(c, struct{}{}); err != nil || r.Size != 0 {
		t.Fatal(r, err)
	}
	if err := os.WriteFile(d+"/x", make([]byte, 1_000_000), 0o600); err != nil {
		t.Error("no room after the release:", err)
	}
	if _, err := h.build(c, struct{}{}); err == nil {
		t.Error("built on a nearly full disk")
	}
	os.Remove(d + "/fill")
	os.Symlink("/etc/passwd", d+"/emergency-reserve")
	if r, err = h.build(c, struct{}{}); err != nil || r.Size < r.Want {
		t.Error("a link in the way:", r, err)
	}
	if h.root = false; h.root {
		return
	}
	if _, err := h.build(c, struct{}{}); err == nil {
		t.Error("built without rights")
	}
}
