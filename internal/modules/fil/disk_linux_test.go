package fil

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// These tests need root rights for small disks: tools/vm testroot.

func (b *bed) disk(size string) string {
	b.t.Helper()
	if os.Getuid() != 0 {
		b.t.Skip("needs root (tools/vm testroot)")
	}
	p := b.d + "/disk"
	os.Mkdir(p, 0o755)
	if out, err := exec.Command("/usr/bin/mount", "-t", "tmpfs", "-o", "size="+size, "tmpfs", p).CombinedOutput(); err != nil {
		b.t.Fatalf("%s", out)
	}
	b.t.Cleanup(func() { exec.Command("/usr/bin/umount", "-l", p).Run() })
	return p
}

func TestFIL07_T02_TargetTooSmall(t *testing.T) {
	b := start(t)
	to := b.disk("1m")
	b.put("s/a", strings.Repeat("x", 3<<20))
	f := b.dev.Refused("files.transfer", M{"paths": []string{b.d + "/s"}, "to": to}, "", "FIL-07-E1")
	if !strings.HasPrefix(f.Message, "This needs 3.1 MB, and the target has ") {
		t.Error(f.Message)
	}
	if len(b.names("disk")) != 0 {
		t.Error(b.names("disk"))
	}
}

// Somebody else fills the disk between the plan and the copy.
func TestFIL07_T03_DiskFullInTheMiddle(t *testing.T) {
	b := start(t)
	to := b.disk("4m")
	for i := range 8 {
		b.put("s/f"+string(rune('a'+i)), strings.Repeat("x", 400<<10))
	}
	j := M{"paths": []string{b.d + "/s"}, "to": to, "move": true}
	var plan filapi.Plan
	b.dev.Do("files.transfer.plan", j, "", &plan)
	b.put("disk/other", strings.Repeat("y", 2<<20)) // after the plan would have been enough
	job, err := b.dev.Try("files.transfer", j, "")
	if err == nil {
		t.Fatalf("%s", job)
	}
	for i := range 8 {
		b.want("s/f"+string(rune('a'+i)), strings.Repeat("x", 400<<10))
	}
	if !slices.Equal(b.names("disk"), []string{"other"}) {
		t.Error(b.names("disk"))
	}
}

func TestFIL07_T01_MoveAcrossDisks(t *testing.T) {
	b := start(t)
	to := b.disk("8m")
	b.put("s/a", "a")
	b.put("s/d/b", "b")
	os.Link(b.d+"/s/a", b.d+"/s/hard")
	os.Symlink("a", b.d+"/s/link")
	os.Chown(b.d+"/s/a", 1234, 1235)
	j := b.job("files.transfer", M{"paths": []string{b.d + "/s"}, "to": to, "move": true}, "")
	if j.State != "succeeded" {
		t.Fatal(j.State, j.Error)
	}
	b.want("disk/s/d/b", "b")
	b.want("s/a", "(missing)")
	if o, _ := exec.Command("stat", "-c", "%u:%g:%h", to+"/s/a").Output(); string(o) != "1234:1235:2\n" {
		t.Errorf("%s", o)
	}
	b.undo(result[transferred](t, j).undone.Undo)
	b.want("s/d/b", "b")
	if len(b.names("disk")) != 0 {
		t.Error(b.names("disk"))
	}
}

func TestFIL04_T03_DiskFillsUp(t *testing.T) {
	b := start(t)
	to := b.disk("2m")
	u := b.begin(to, 4, 100, "ask")
	k := strings.Repeat("k", 700<<10)
	out, err := b.pack(u, sent{"1", k, ""}, sent{"2", k, ""}, sent{"3", k, ""}, sent{"4", k, ""})
	if err == nil || !strings.Contains(err.Error(), "ran out of space after 2 of 4 files") {
		t.Fatal(out, err)
	}
	b.want("disk/1", k)
	b.want("disk/2", k)
	if n := b.names("disk"); len(n) != 2 {
		t.Error(n)
	}
	os.Remove(to + "/1")
	os.Remove(to + "/2")
	if _, err := b.pack(u, sent{"3", k, ""}, sent{"4", k, ""}); err != nil {
		t.Error("cannot continue after the clean-up:", err)
	}
	b.dev.Refused("files.upload.check", M{"folder": to, "paths": []string{}, "bytes": 5 << 20}, "", "FIL-07-E1")
}

func TestFIL03_T03_FullDisk(t *testing.T) {
	b := start(t)
	to := b.disk("1m")
	f, _ := os.Create(to + "/fill")
	for buf := make([]byte, 4096); ; {
		if _, err := f.Write(buf); err != nil {
			break
		}
	}
	f.Close()
	if _, err := b.dev.Try("files.create", M{"folder": to, "name": "n", "kind": "template", "template": "readme"}, ""); err == nil || !strings.Contains(err.Error(), "FIL-03-E2") {
		t.Error(err)
	}
	b.dev.Refused("files.trash", M{"paths": []string{to + "/fill"}}, "", "FIL-08-E1")
	if !slices.Equal(b.names("disk"), []string{"fill"}) {
		t.Error(b.names("disk"))
	}
}

func TestFIL08_T01_TrashOfAnotherDisk(t *testing.T) {
	b := start(t)
	b.disk("4m")
	b.put("disk/p/a", "a")
	var out trashed
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/disk/p"}}, "", &out)
	if out.Entries[0].Root != Name(b.d+"/disk/.nova-trash-0") {
		t.Error(out.Entries[0].Root)
	}
	b.undo(out.undone.Undo)
	b.want("disk/p/a", "a")
}

func TestFIL09_T02_ContainsAnotherDisk(t *testing.T) {
	b := start(t)
	b.disk("1m")
	b.put("disk/precious", "p")
	b.put("other", "o")
	var m filapi.Measured
	b.dev.Do("files.measure", M{"paths": []string{b.d}}, "", &m)
	if !slices.Contains(m.Mounts, Name(b.d+"/disk")) {
		t.Error(m.Mounts)
	}
	j := b.job("files.delete", M{"paths": []string{b.d}}, "work")
	out := result[filapi.DeletedOut](t, j)
	if len(out.Mounts) != 1 {
		t.Errorf("%+v", out)
	}
	b.want("disk/precious", "p")
	b.want("other", "(missing)")
}

func TestFIL09_T04_ProtectedForRoot(t *testing.T) {
	b := start(t)
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	os.Symlink("/", b.d+"/r")
	for _, p := range []string{"/", "/etc", "/etc/passwd", "/usr/lib", "/boot", "/var/lib", "/home", "/proc", b.d + "/r/etc"} {
		if _, err := b.dev.Try("files.transfer.plan", M{"paths": []string{p}, "to": b.d, "move": true}, ""); err == nil {
			t.Fatal("would move", p)
		}
	}
	// The same check; tried only with folders that are empty here.
	for _, p := range []string{"/srv", "/media", b.d + "/r/srv"} {
		n := Name(p)
		b.dev.Confirmed().Refused("files.delete", M{"paths": []string{p}}, n.Base().Display(), "FIL-PROTECTED")
		b.dev.Refused("files.trash", M{"paths": []string{p}}, "", "FIL-PROTECTED")
		if _, err := b.dev.Try("files.rename", M{"folder": n.Parent(), "items": []M{{"from": n.Base(), "to": "gone"}}}, ""); err == nil {
			t.Fatal("renamed", p)
		}
	}
}
