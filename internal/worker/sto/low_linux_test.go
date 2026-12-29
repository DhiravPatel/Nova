package sto

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

func TestSTO04_T02_ProgramThatWrites(t *testing.T) {
	d, err := os.MkdirTemp("/var/tmp", "sto") // a real disk, not memory
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	c := exec.Command("/bin/sh", "-c", "while :; do /usr/bin/dd if=/dev/zero of="+d+"/x bs=1M count=8 conv=fsync 2>/dev/null; done")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	p, ok := stat(c.Process.Pid)
	if !ok {
		t.Fatal("no facts")
	}
	in := stoapi.HoldIn{PID: c.Process.Pid, Start: p.start, Name: p.name, Hold: true}
	bad := in
	bad.Start++
	if hold(bad) == nil {
		t.Error("paused another program")
	}
	if os.Getuid() == 0 {
		if hold(in) == nil {
			t.Error("root's programs are not paused by a worker of root")
		}
		return
	}
	if err := hold(in); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if p, _ := stat(in.PID); p.state != 'T' {
		t.Errorf("%c", p.state)
	}
	l, err := writers(t.Context())
	if err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	held := false
	for _, w := range l {
		held = held || (w.PID == in.PID && w.Held)
	}
	if !held {
		t.Errorf("%+v", l)
	}
	in.Hold = false
	if err := hold(in); err != nil {
		t.Fatal(err)
	}
	if hold(stoapi.HoldIn{PID: 1, Start: 1, Hold: true}) == nil {
		t.Error("paused the first program")
	}
}

func TestSTO02_OtherDisksAreLeftOut(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	d := dir(t)
	put(t, d+"/a", 4096)
	os.Mkdir(d+"/disk", 0o755)
	if out, err := exec.Command("/usr/bin/mount", "-t", "tmpfs", "tmpfs", d+"/disk").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	defer exec.Command("/usr/bin/umount", "-l", d+"/disk").Run()
	put(t, d+"/disk/big", 5<<20)
	m := mapOf(t, d, 1)
	if m.Tree.Size > 1<<20 || len(m.OtherDisks) != 1 {
		t.Errorf("%d %v", m.Tree.Size, m.OtherDisks)
	}
}

func TestSTO01_T01_RealDisks(t *testing.T) {
	at := time.Now()
	l, err := disks.List()
	if err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	t.Logf("%d disks in %v", len(l), time.Since(at))
	system := false
	for _, d := range l {
		t.Logf("%+v", d)
		system = system || d.System
		if d.Total != d.Used+d.Free+d.Reserved {
			t.Error("the numbers do not add up")
		}
	}
	if !system {
		t.Error("the disk of Linux is missing")
	}
	t.Logf("%+v", disks.Unmounted())
}

func TestSTO01_T03_DeletedButOpen(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "held")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.Write(make([]byte, 1<<20))
	f.Sync()
	os.Remove(f.Name())
	for _, d := range disks.Deleted() {
		if d.PID == os.Getpid() && string(d.Path) == f.Name() && d.Size >= 1<<20 {
			return
		}
	}
	t.Error("not found")
}
