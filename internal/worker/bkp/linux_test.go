package bkp

import (
	"os"
	"os/exec"
	"testing"
)

func TestBKP03_OtherDisks(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	b := newBed(t)
	b.put("work/a", "new")
	os.Mkdir(b.dir+"/disk", 0o755)
	if out, err := exec.Command("/usr/bin/mount", "-t", "tmpfs", "tmpfs", b.dir+"/disk").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	defer exec.Command("/usr/bin/umount", "-l", b.dir+"/disk").Run()
	b.put("work/disk/x", "new")
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	if c.why("disk") != "disk" || c.has("disk") || !c.has("a") {
		t.Errorf("%+v", c.left)
	}
	// What comes back goes to the disk that is mounted now, and what is
	// replaced there into the trash of that disk.
	es, data := files("a", "old", "disk/x", "old", "disk/y", "old")
	es = append([]Entry{{Path: "", Kind: "folder", Mode: 0o755}}, es...)
	out, err := b.write(WriteIn{To: Name(b.dir), How: "replace"}, es, data)
	if err != nil || out.FailedN > 0 || len(out.Roots) != 2 || b.get("work/disk/x") != "old" || b.get("work/disk/y") != "old" {
		t.Fatalf("%+v %v", out, err)
	}
	b.undo(out.Steps)
	if b.get("work/disk/x") != "new" || b.get("work/a") != "new" || b.get("work/disk/y") != "(gone)" {
		t.Error("not undone")
	}
	noStage(t, b.home)
}
