package sto

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

func code(err error) string {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// server is a disk of a usual cloud image (the first partition lies last), a
// new disk, one from another server, and a volume group.
func server() []stoapi.Block {
	l := func(p ...safefs.Name) []safefs.Name { return append([]safefs.Name{}, p...) }
	return []stoapi.Block{
		{Name: "vda", Kind: "disk", Size: 40 * gib, Content: "partitions", Table: "gpt", Mounts: l()},
		{Name: "vda1", Kind: "part", Parent: "vda", Number: 1, Start: 2 * gib, Size: 18 * gib, FS: 18 * gib, Content: "ext4", UUID: "u1", Mounts: l("/")},
		{Name: "vda15", Kind: "part", Parent: "vda", Number: 15, Start: mib, Size: 100 * mib, Content: "vfat", UUID: "u15", Mounts: l("/boot/efi")},
		{Name: "vdb", Kind: "disk", Size: 20 * gib, Content: "empty", Mounts: l()},
		{Name: "vdc", Kind: "disk", Size: 20 * gib, Content: "xfs", UUID: "uc", Mounts: l()},
		{Name: "vdd", Kind: "disk", Size: 30 * gib, Content: "partitions", Table: "gpt", Mounts: l()},
		{Name: "vdd1", Kind: "part", Parent: "vdd", Number: 1, Start: mib, Size: 10*gib - mib, Content: "lvm", Mounts: l()},
		{Name: "dm-0", Title: "data-store", Kind: "volume", Below: []string{"vdd1"}, Size: 10*gib - 8*mib, FS: 10*gib - 8*mib, Content: "xfs", UUID: "ud", Mounts: l("/srv/data")},
		{Name: "sdz", Kind: "disk", Size: gib, Content: "empty", Remote: true, Mounts: l()},
	}
}

func settled(change func([]stoapi.Block)) []stoapi.Block {
	bs := server()
	if change != nil {
		change(bs)
	}
	settle(bs, nil)
	return bs
}

func TestSTO05_Format(t *testing.T) {
	seen := settled(nil)
	in := func(n string) stoapi.FormatIn {
		b := find(seen, n)
		return stoapi.FormatIn{Device: n, Size: b.Size, Mark: b.Mark}
	}
	for n, want := range map[string]string{"vdb": "", "vda": "STO-SYSTEM-DISK", "vda1": "STO-SYSTEM-DISK", "vda15": "STO-SYSTEM-DISK", "vdc": "STO-05-E1", "vdd": "STO-05-E1", "vdd1": "STO-NOT-A-DISK", "dm-0": "STO-NOT-A-DISK", "sdz": "STO-SHARED"} {
		if _, err := canFormat(seen, in(n)); code(err) != want {
			t.Errorf("%s: %v, want %q", n, err, want)
		}
	}
	// Between the look and the action something happened.
	for what, change := range map[string]func(*stoapi.Block){
		"another disk":  func(b *stoapi.Block) { b.Serial = "other" },
		"another size":  func(b *stoapi.Block) { b.Size += sector },
		"new content":   func(b *stoapi.Block) { b.Content = "ext4" },
		"was plugged":   func(b *stoapi.Block) { b.Seq = "9" },
		"now mounted":   func(b *stoapi.Block) { b.Mounts = []safefs.Name{"/mnt/x"} },
		"now a part in": func(b *stoapi.Block) { b.Name = "vdx" },
	} {
		now := settled(func(bs []stoapi.Block) { change(find(bs, "vdb")) })
		if _, err := canFormat(now, in("vdb")); err == nil || (code(err) != "STO-CHANGED" && code(err) != "STO-NO-DISK") {
			t.Errorf("%s: %v", what, err)
		}
	}
	// Held by something, with the mark of exactly this state.
	now := settled(func(bs []stoapi.Block) { find(bs, "vdb").Above = []string{"md0"} })
	b := find(now, "vdb")
	if _, err := canFormat(now, stoapi.FormatIn{Device: "vdb", Size: b.Size, Mark: b.Mark}); code(err) != "STO-05-E1" {
		t.Error(err)
	}
	for _, bad := range []string{"", "../vdb", "vdb;reboot", "/dev/vdb", "vdb\n"} {
		if _, err := canFormat(seen, stoapi.FormatIn{Device: bad, Size: b.Size, Mark: b.Mark}); code(err) != "STO-NO-DISK" {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestSTO05_Mount(t *testing.T) {
	ask := func(bs []stoapi.Block, n string) error {
		b := find(bs, n)
		_, err := canMount(bs, stoapi.MountIn{Device: n, Size: b.Size, Mark: b.Mark})
		return err
	}
	bs := settled(nil)
	for n, want := range map[string]string{"vdc": "", "vda1": "STO-SYSTEM-DISK", "vdb": "STO-NO-FILES", "dm-0": "STO-IN-USE", "vdd1": "STO-NO-FILES"} {
		if err := ask(bs, n); code(err) != want {
			t.Errorf("%s: %v", n, err)
		}
	}
	twin := settled(func(bs []stoapi.Block) { find(bs, "vdb").Content, find(bs, "vdb").UUID = "xfs", "uc" })
	if err := ask(twin, "vdc"); code(err) != "STO-TWIN" {
		t.Error(err)
	}
}

func TestSTO05_Place(t *testing.T) {
	for _, p := range []safefs.Name{"/srv/data", "/srv", "/data", "/mnt/disk 2", "/var/lib/docker", "/opt/big/ä"} {
		if err := checkPlace(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []safefs.Name{"", "srv", "/", "/etc", "/etc/x", "/srv/../etc", "/srv/", "/srv//x", "/srvx", "/var", "/var/lib", "/var/lib/nova/x", "/usr/x", "/home/a", "/root", "/run/x", "/srv/a\nb", "/srv/a\x00", "/opt", "/media", "/proc/x", safefs.Name("/srv/" + strings.Repeat("a", 300))} {
		if err := checkPlace(p); err == nil {
			t.Errorf("%q was accepted", p)
		}
	}
}

func TestSTO05_Table(t *testing.T) {
	old := "# a word\nLABEL=root / ext4 defaults 0 1\nUUID=gone /old xfs defaults 0 0\n"
	out, fixed, err := withDisk([]byte(old), "abc", "/srv/two words#1", "ext4", false)
	if err != nil || fixed {
		t.Fatal(err)
	}
	want := old + `UUID=abc /srv/two\040words\0431 ext4 defaults,nofail,x-systemd.device-timeout=10s,x-nova.disk 0 2` + "\n"
	if string(out) != want {
		t.Errorf("%s", out)
	}
	// The same again changes nothing, and taking it away brings the old table.
	again, _, err := withDisk(out, "abc", "/srv/two words#1", "ext4", false)
	if err != nil || string(again) != want {
		t.Errorf("%s %v", again, err)
	}
	if back, l, ok := withoutDisk(out, "/srv/two words#1"); !ok || string(back) != old || l.kind != "ext4" {
		t.Errorf("%s", back)
	}
	if _, _, ok := withoutDisk([]byte(old), "/old"); ok {
		t.Error("a line of somebody else was taken away")
	}
	// STO-05-E2: an old line would keep the server waiting for the disk.
	out, fixed, err = withDisk([]byte(old), "gone", "/old", "xfs", true)
	if err != nil || !fixed || !strings.Contains(string(out), "UUID=gone /old xfs defaults,nofail,x-systemd.device-timeout=10s,x-nova.disk 0 0\n") {
		t.Errorf("%s %v", out, err)
	}
	if _, _, err = withDisk([]byte(old), "other", "/old", "xfs", true); code(err) != "STO-PLACE-TAKEN" {
		t.Error(err)
	}
	if _, _, err = withDisk([]byte(old), "gone", "/srv/x", "xfs", true); code(err) != "STO-HAS-PLACE" {
		t.Error(err)
	}
	if out, _, _ = withDisk(nil, "n", "/srv/x", "xfs", true); !strings.HasPrefix(string(out), "UUID=n /srv/x xfs defaults,nosuid,nodev,nofail,") {
		t.Errorf("%q", out)
	}
	sw := withSwap([]byte(old), "/var/lib/nova/swap-a", true)
	if string(sw) != old+"/var/lib/nova/swap-a none swap sw,nofail 0 0\n" || string(withSwap(sw, "/var/lib/nova/swap-a", false)) != old {
		t.Errorf("%s", sw)
	}
}

func TestSTO06_Plan(t *testing.T) {
	grow := func(bs []stoapi.Block, n string) *stoapi.Grow { return find(bs, n).Grow }
	bs := settled(nil)
	if g := grow(bs, "vda1"); g == nil || g.More != 20*gib-mib || !slices.Equal(g.Steps, []string{"partition", "filesystem"}) || g.Way != "" {
		t.Errorf("%+v", g)
	}
	if g := grow(bs, "dm-0"); g == nil || g.More != 20*gib-mib || !slices.Equal(g.Steps, []string{"partition", "volume", "filesystem"}) {
		t.Errorf("%+v", g)
	}
	// STO-06-T02: swap lies behind, and the free space behind that.
	swap := settled(func(bs []stoapi.Block) {
		x := find(bs, "vda15")
		x.Start, x.Size, x.Content = 20*gib, gib, "swap"
	})
	b := find(swap, "vda1")
	if b.Grow == nil || b.Grow.Way != "vda15" || b.Grow.WayKind != "swap" {
		t.Fatalf("%+v", b.Grow)
	}
	if _, err := canGrow(swap, stoapi.GrowIn{Device: "vda1", Mark: b.Mark}); code(err) != "STO-06-E1" || !strings.Contains(err.Error(), "swap partition") {
		t.Error(err)
	}
	for what, c := range map[string]struct {
		change func([]stoapi.Block)
		want   string
	}{
		"nothing more":      {func(bs []stoapi.Block) { find(bs, "vda").Size = 20*gib + 2*mib }, "STO-NOTHING-MORE"},
		"logical partition": {func(bs []stoapi.Block) { find(bs, "vda").Table, find(bs, "vda1").Number = "dos", 5 }, "STO-GROW-BY-HAND"},
		"unknown table":     {func(bs []stoapi.Block) { find(bs, "vda").Table = "bsd" }, "STO-GROW-BY-HAND"},
		"cannot grow":       {func(bs []stoapi.Block) { find(bs, "vda1").Content = "vfat" }, "STO-GROW-BY-HAND"},
		"read only":         {func(bs []stoapi.Block) { find(bs, "vda").ReadOnly = true }, "STO-READ-ONLY"},
	} {
		bs := settled(c.change)
		if _, err := canGrow(bs, stoapi.GrowIn{Device: "vda1", Mark: find(bs, "vda1").Mark}); code(err) != c.want {
			t.Errorf("%s: %v", what, err)
		}
	}
	m := find(bs, "vda1").Mark
	for more, want := range map[int64]string{0: "", 5 * gib: "", -1: "INVALID", 1: "INVALID", 21 * gib: "INVALID"} {
		if _, err := canGrow(bs, stoapi.GrowIn{Device: "vda1", Mark: m, More: more}); code(err) != want {
			t.Errorf("%d: %v", more, err)
		}
	}
	// A disk with a file system and no partitions, enlarged at the provider.
	whole := settled(func(bs []stoapi.Block) { x := find(bs, "vdc"); x.FS, x.Mounts = 10*gib, []safefs.Name{"/srv/c"} })
	if g := grow(whole, "vdc"); g == nil || g.More != 10*gib || !slices.Equal(g.Steps, []string{"filesystem"}) {
		t.Errorf("%+v", g)
	}
	// An old table of partitions ends at two terabytes.
	big := settled(func(bs []stoapi.Block) { find(bs, "vda").Table, find(bs, "vda").Size = "dos", 5000*gib })
	if g := grow(big, "vda1"); g == nil || g.More > 2048*gib-20*gib {
		t.Errorf("%+v", g)
	}
}

func TestSTO06_OnlyLonger(t *testing.T) {
	old := "label: gpt\ndevice: /dev/vda\n\n/dev/vda1 : start=     2048, size=    1000, type=AA, uuid=U1\n/dev/vda15 : start=     100, size=    50, type=BB, uuid=U2\n"
	for what, c := range map[string]struct {
		a, b string
		ok   bool
	}{
		"longer":            {"size=    1000", "size=    9000", true},
		"same":              {"", "", false},
		"shorter":           {"size=    1000", "size=    900", false},
		"start moved":       {"start=     2048, size=    1000", "start=     4096, size=    9000", false},
		"other partition":   {"size=    50", "size=    90", false},
		"identity":          {"uuid=U1", "uuid=U9", false},
		"one is gone":       {"/dev/vda15 :", "#", false},
		"nothing to read":   {old, "", false},
		"not even a number": {"size=    1000", "size=    x", false},
	} {
		if err := onlyLonger(old, strings.Replace(old, c.a, c.b, 1), "/dev/vda", 1, "vda"); (err == nil) != c.ok {
			t.Errorf("%s: %v", what, err)
		}
	}
	nvme := strings.ReplaceAll(old, "/dev/vda", "/dev/nvme0n1p")
	if err := onlyLonger(nvme, strings.Replace(nvme, "1000", "9000", 1), "/dev/nvme0n1", 1, "nvme0n1"); err != nil {
		t.Error(err)
	}
}

func TestSTO08_Swap(t *testing.T) {
	s := stoapi.Swap{Possible: true, Total: 2 * gib, Own: 2 * gib, Used: gib, Memory: 2 * gib, Available: 500 * mib, Free: 5 * gib, Most: swapRoom(20*gib, 5*gib, 2*gib)}
	if s.Most != 6*gib {
		t.Error(s.Most)
	}
	for n, want := range map[int64]string{0: "", 256 * mib: "", 6 * gib: "", 7 * gib: "STO-08-E1", 100 * mib: "INVALID", 9 * gib: "INVALID", -1: "INVALID", 300*mib + 1: "INVALID"} {
		if err := checkSwap(s, stoapi.SwapIn{Size: n}); code(err) != want {
			t.Errorf("%d: %v", n, err)
		}
	}
	if err := checkSwap(stoapi.Swap{Free: 700_000_000, Most: 0}, stoapi.SwapIn{Size: gib}); err == nil || !strings.Contains(err.Error(), "Only 700 MB are free.") {
		t.Error(err)
	}
	if code(emptied(s)) != "STO-SWAP-NEEDED" {
		t.Error("one gigabyte does not fit into half of one")
	}
	if s.Available = 3 * gib; emptied(s) != nil {
		t.Error("it fits")
	}
}
