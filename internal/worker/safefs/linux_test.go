//go:build linux

package safefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func root(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
}

func mount(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("/usr/bin/mount", args...).CombinedOutput(); err != nil {
		t.Fatalf("mount %v: %s", args, out)
	}
	to := args[len(args)-1]
	t.Cleanup(func() { exec.Command("/usr/bin/umount", "-l", to).Run() })
}

func TestFIL09_T02_MountsAreLeftOut(t *testing.T) {
	root(t)
	d := tmp(t)
	put(t, d+"/tree/a", "x")
	put(t, d+"/precious/b", "x")
	os.Mkdir(d+"/tree/disk", 0o755)
	os.Mkdir(d+"/tree/bind", 0o755)
	mount(t, "-t", "tmpfs", "tmpfs", d+"/tree/disk")
	put(t, d+"/tree/disk/c", "x")
	mount(t, "--bind", d+"/precious", d+"/tree/bind") // same device number
	kept := map[Name]error{}
	r := &Remover{Ctx: context.Background(), Kept: func(n Name, err error) { kept[n] = err }}
	if err := r.Remove(open(t, d), "tree"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []Name{"tree/disk", "tree/bind"} {
		if !errors.Is(kept[n], ErrOtherDisk) {
			t.Error(n, kept[n])
		}
	}
	if get(t, d+"/precious/b") != "x" || get(t, d+"/tree/disk/c") != "x" {
		t.Error("lost")
	}
}

func TestFIL03_T03_FullDisk(t *testing.T) {
	root(t)
	d := tmp(t)
	mount(t, "-t", "tmpfs", "-o", "size=1m", "tmpfs", d)
	put(t, d+"/keep", "old content")
	big := strings.Repeat("x", 3<<20)
	if _, err := WriteFile(Name(d+"/keep"), strings.NewReader(big), WriteOptions{}); !Full(err) {
		t.Fatal(err)
	}
	if get(t, d+"/keep") != "old content" {
		t.Error("the old content is damaged")
	}
	os.Link(d+"/keep", d+"/second")
	if _, err := WriteFile(Name(d+"/keep"), strings.NewReader(big), WriteOptions{}); !Full(err) || get(t, d+"/keep") != "old content" {
		t.Error("hard link:", err)
	}
	src := tmp(t)
	put(t, src+"/s/big", big)
	c := &Copier{Ctx: context.Background()}
	if err := c.Copy(open(t, src), "s", open(t, d), "s"); !Full(err) {
		t.Error(err)
	}
	if l, _ := os.ReadDir(d + "/s"); len(l) != 0 {
		t.Error("half a file is left")
	}
}

func TestDevicesAndOwners(t *testing.T) {
	root(t)
	d := tmp(t)
	put(t, d+"/src/a", "x")
	os.Chown(d+"/src/a", 1234, 2345)
	unix.Chmod(d+"/src/a", 0o4755)
	if err := unix.Mknod(d+"/src/dev", unix.S_IFBLK|0o600, int(unix.Mkdev(7, 200))); err != nil {
		t.Fatal(err)
	}
	var left []Name
	c := &Copier{Ctx: context.Background(), Left: func(n Name, _ Info, err error) { left = append(left, n) }}
	if err := c.Copy(open(t, d), "src", open(t, d), "dst"); err != nil {
		t.Fatal(err)
	}
	st, _ := open(t, d+"/dst").Lstat("a")
	if st.UID != 1234 || st.GID != 2345 || st.Mode != 0o4755 {
		t.Errorf("%+v", st)
	}
	if len(left) != 1 || left[0] != "src/dev" {
		t.Error(left)
	}
	w, err := WriteFile(Name(d+"/dst/a"), strings.NewReader("new"), WriteOptions{})
	if err != nil || w.UID != 1234 || w.GID != 2345 || w.Mode != 0o4755 {
		t.Errorf("%+v %v", w, err)
	}
}

func TestHundredThousandFiles(t *testing.T) {
	// In memory, because the disk of the test machine is slow and shared.
	d, err := os.MkdirTemp("/dev/shm", "nova-fil")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	dir := open(t, d)
	if err := dir.Mkdir("many", 0o755); err != nil {
		t.Fatal(err)
	}
	many := open(t, d+"/many")
	for i := range 100_000 {
		f, err := many.Create(Name(fmt.Sprintf("file-%d", i)), 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	n := 0
	r := &Remover{Ctx: context.Background(), Gone: func(Name, Info, int64) { n++ }}
	if err := r.Remove(dir, "many"); err != nil || n != 100_001 {
		t.Error(n, err)
	}
}
