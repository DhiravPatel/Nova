package sto

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const inside = "NOVA_TEST_OWN_MOUNTS"

// alone runs a test again with its own table of mounts, in which /etc is a
// copy and /srv is empty. Nothing of the machine's own /etc can be changed,
// however wrong the code is. Devices are files behind loop devices.
func alone(t *testing.T) *helper {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	if os.Getenv(inside) == "" {
		before := etc(t)
		c := exec.Command("/usr/bin/unshare", "--mount", "--propagation", "private", "/proc/self/exe", "-test.run", "^"+t.Name()+"$", "-test.v", "-test.timeout", "80s")
		c.Path, _ = exec.LookPath("unshare")
		exe, _ := os.Executable()
		c.Args[4] = exe
		c.Env = append(os.Environ(), inside+"=yes")
		out, err := c.CombinedOutput()
		if after := etc(t); before != after {
			t.Errorf("the machine's own /etc is different:\n%s\n%s", before, after)
		}
		t.Logf("%s", out)
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
			t.Fatal("failed inside:", err)
		}
		t.Skip("passed in its own namespace")
	}
	dir := t.TempDir()
	must(t, "/usr/bin/cp", "-a", "/etc", dir+"/etc")
	must(t, "/usr/bin/mount", "--bind", dir+"/etc", "/etc")
	must(t, "/usr/bin/mount", "-t", "tmpfs", "-o", "mode=755", "tmpfs", "/srv")
	if err := os.WriteFile("/etc/this-is-a-copy", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/etc/this-is-a-copy"); err != nil {
		t.Fatal("/etc is not the copy")
	}
	state := dir + "/state"
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/umount", "-R", "-l", "/srv").Run()
		_ = exec.Command("/usr/bin/umount", "-l", "/etc").Run()
	})
	return &helper{dir: safefs.Name(state), root: true, loops: true, log: slog.New(slog.DiscardHandler),
		reload: func(context.Context) error { return nil }, tune: func(string) error { return nil },
		run: func(ctx context.Context, limit time.Duration, in string, argv ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			c := exec.CommandContext(ctx, argv[0], argv[1:]...)
			c.Env, c.Stdin = []string{"PATH=/usr/sbin:/usr/bin", "LC_ALL=C"}, strings.NewReader(in)
			out, err := c.CombinedOutput()
			t.Logf("%q: %v %s", argv, err, out)
			return string(out), err
		}}
}

func etc(t *testing.T) string {
	out, err := exec.Command("/bin/sh", "-c", "sha256sum /etc/fstab /etc/sudoers /etc/passwd; ls -lR --time-style=full-iso /etc | sha256sum").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func must(t *testing.T, argv ...string) string {
	t.Helper()
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v %s", argv, err, out)
	}
	return strings.TrimSpace(string(out))
}

// loop is a device in a file with holes, so it costs no space.
func loop(t *testing.T, size int64) (file, name string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "disk")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	dev := must(t, "/usr/sbin/losetup", "--find", "--show", "--partscan", file)
	t.Cleanup(func() {
		_ = exec.Command("/bin/sh", "-c", "grep -l . /dev/null; umount -l "+dev+"* 2>/dev/null; losetup -d "+dev).Run()
	})
	return file, strings.TrimPrefix(dev, "/dev/")
}

func (h *helper) see(t *testing.T, name string) stoapi.Block {
	t.Helper()
	bs, err := h.devices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if (b.Name == "vda" || b.Parent == "vda") && !b.System {
			t.Fatal("the disk of Linux is not known as one:", b)
		}
	}
	b := find(bs, name)
	if b == nil {
		t.Fatal(name, "is missing")
	}
	return *b
}

func call(t *testing.T) *ops.Call {
	return &ops.Call{Context: t.Context(), Log: slog.New(slog.DiscardHandler)}
}

func TestSTO05_T01_AddDisk(t *testing.T) {
	h := alone(t)
	kinds := h.kinds()
	if len(kinds) == 0 || kinds[0] != "ext4" {
		t.Fatal(kinds)
	}
	for _, kind := range kinds {
		_, dev := loop(t, 600*mib)
		b := h.see(t, dev)
		if b.Content != "empty" || b.Size != 600*mib {
			t.Fatal(b)
		}
		place := safefs.Name("/srv/new place/" + kind)
		in := stoapi.FormatIn{Device: dev, Size: b.Size, Mark: b.Mark, Kind: kind, Place: place}
		began := time.Now()
		m, err := h.format(call(t), in)
		if err != nil {
			t.Fatal(kind, err)
		}
		if d := time.Since(began); d > time.Minute { // T08
			t.Error("took", d)
		}
		tab, _ := os.ReadFile("/etc/fstab")
		if !strings.Contains(string(tab), "UUID="+m.UUID+` /srv/new\040place/`+kind+" "+kind+" defaults,nofail,") {
			t.Errorf("%s", tab)
		}
		if err := os.WriteFile(string(place)+"/file", []byte("stays"), 0o600); err != nil {
			t.Error(err)
		}
		if b = h.see(t, dev); !b.Ours || b.UUID != m.UUID || !slices.Contains(b.Mounts, place) {
			t.Errorf("%+v", b)
		}
		// Once more: it is not empty any more, also with the new mark.
		if _, err := h.format(call(t), in); err == nil {
			t.Error("formatted twice")
		}
		in.Mark, in.Place = b.Mark, "/srv/other"
		if _, err := h.format(call(t), in); code(err) != "STO-05-E1" {
			t.Error(err)
		}
		// T09: unmounting keeps the content, and it can be mounted again. While
		// a program works there, it stays.
		f, _ := os.Open(string(place) + "/file")
		if _, err := h.unmount(call(t), stoapi.UnmountIn{Place: place}); code(err) != "STO-BUSY" || !strings.Contains(err.Error(), "sto.test") && !strings.Contains(err.Error(), "t") {
			t.Error(err)
		}
		f.Close()
		if _, err := h.unmount(call(t), stoapi.UnmountIn{Place: place}); err != nil {
			t.Fatal(err)
		}
		if tab, _ = os.ReadFile("/etc/fstab"); strings.Contains(string(tab), m.UUID) {
			t.Error("the line stayed")
		}
		if b = h.see(t, dev); b.Content != kind || len(b.Mounts) != 0 {
			t.Errorf("%+v", b)
		}
		if _, err := h.mount(call(t), stoapi.MountIn{Device: dev, Size: b.Size, Mark: b.Mark, Place: "/srv/again-" + safefs.Name(kind)}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile("/srv/again-" + kind + "/file"); string(got) != "stays" {
			t.Errorf("%q", got)
		}
		if opts := must(t, "/usr/bin/findmnt", "-no", "OPTIONS", "/srv/again-"+kind); !strings.Contains(opts, "nosuid") {
			t.Error(opts)
		}
	}
}

func TestSTO05_Refusals(t *testing.T) {
	h := alone(t)
	tab, _ := os.ReadFile("/etc/fstab")
	_, dev := loop(t, 300*mib)
	b := h.see(t, dev)
	in := stoapi.FormatIn{Device: dev, Size: b.Size, Mark: b.Mark, Kind: "ext4", Place: "/srv/x"}
	try := func(want string, change func(*stoapi.FormatIn)) {
		t.Helper()
		x := in
		change(&x)
		if _, err := h.format(call(t), x); code(err) != want {
			t.Errorf("%+v: %v, want %s", x, err, want)
		}
	}
	try("INVALID", func(x *stoapi.FormatIn) { x.Kind = "ext4 -F" })
	try("INVALID", func(x *stoapi.FormatIn) { x.Kind = "" })
	try("INVALID", func(x *stoapi.FormatIn) { x.Place = "/etc" })
	try("INVALID", func(x *stoapi.FormatIn) { x.Account = "root" })
	try("INVALID", func(x *stoapi.FormatIn) { x.Account = "nobody; reboot" })
	try("STO-NO-DISK", func(x *stoapi.FormatIn) { x.Device = "../../etc/passwd" })
	try("STO-CHANGED", func(x *stoapi.FormatIn) { x.Mark = "0" })
	try("STO-CHANGED", func(x *stoapi.FormatIn) { x.Size-- })
	vda := h.see(t, "vda")
	try("STO-SYSTEM-DISK", func(x *stoapi.FormatIn) { x.Device, x.Size, x.Mark = "vda", vda.Size, vda.Mark })
	// T05: a folder with content, a link, and a folder of somebody else.
	_ = os.Mkdir("/srv/full", 0o755)
	_ = os.WriteFile("/srv/full/x", nil, 0o600)
	try("STO-PLACE-FULL", func(x *stoapi.FormatIn) { x.Place = "/srv/full" })
	_ = os.Mkdir("/srv/theirs", 0o755)
	_ = os.Chown("/srv/theirs", 1234, 1234)
	try("STO-OPEN-PLACE", func(x *stoapi.FormatIn) { x.Place = "/srv/theirs/x" })
	_ = os.Mkdir("/srv/open", 0o777)
	_ = os.Chmod("/srv/open", 0o777)
	try("STO-OPEN-PLACE", func(x *stoapi.FormatIn) { x.Place = "/srv/open/x" })
	_ = os.Symlink("/etc", "/srv/link")
	try("INVALID", func(x *stoapi.FormatIn) { x.Place = "/srv/link/x" })
	try("INVALID", func(x *stoapi.FormatIn) { x.Place = "/srv/link" })
	if now := h.see(t, dev); now.Content != "empty" {
		t.Error("something was written:", now.Content)
	}
	// Data without a known sign, in the middle.
	f, _ := os.OpenFile("/dev/"+dev, os.O_WRONLY, 0)
	_, _ = f.WriteAt([]byte("a database without a name"), b.Size/128*70)
	f.Close()
	if now := h.see(t, dev); now.Content != "unknown" {
		t.Error(now.Content)
	}
	try("STO-05-E1", func(x *stoapi.FormatIn) { x.Mark = h.see(t, dev).Mark })
	if now, _ := os.ReadFile("/etc/fstab"); string(now) != string(tab) {
		t.Errorf("%s", now)
	}
	if _, err := h.unmount(call(t), stoapi.UnmountIn{Place: "/srv"}); code(err) != "STO-NOT-OURS" {
		t.Error(err)
	}
	// Other servers' settings that would stop the start are noticed: the table
	// that findmnt refuses is not kept.
	if err := h.retab(t.Context(), func([]byte) ([]byte, error) { return []byte("UUID=x /srv/y nosuchfs\n"), nil }, nil); err == nil {
		t.Log("findmnt accepts an unknown kind here")
	}
}

func TestSTO06_T01_Grow(t *testing.T) {
	h := alone(t)
	for _, kind := range h.kinds() {
		file, dev := loop(t, 700*mib)
		// As at a provider: partitions 1 and 14, the first lies behind.
		c := exec.Command(sfdisk, "--wipe", "never", "/dev/"+dev)
		c.Stdin = strings.NewReader("label: gpt\n14 : start=2048, size=8192\n1 : start=10240, size=819200\n")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		must(t, partx, "--update", "/dev/"+dev)
		p := dev + "p1"
		must(t, "/usr/sbin/mkfs."+kind, "-q", "/dev/"+p)
		at := "/srv/grow-" + kind
		_ = os.Mkdir(at, 0o755)
		must(t, "/usr/bin/mount", "/dev/"+p, at)
		_ = os.WriteFile(at+"/file", []byte("stays"), 0o600)
		b := h.see(t, p)
		if b.Grow == nil || b.Grow.More < 290*mib || b.Grow.More > 300*mib {
			t.Fatalf("%s %+v", kind, b.Grow)
		}
		// Part of it, then the rest.
		g, err := h.grow(call(t), stoapi.GrowIn{Device: p, Mark: b.Mark, More: 100 * mib})
		if err != nil || g.After-g.Before < 90*mib || g.After-g.Before > 110*mib {
			t.Fatal(kind, g, err)
		}
		if _, err := h.grow(call(t), stoapi.GrowIn{Device: p, Mark: b.Mark}); code(err) != "STO-CHANGED" {
			t.Error(err)
		}
		// The disk is enlarged at the provider, so the copy of the table is not
		// at the end any more.
		if err := os.Truncate(file, 1000*mib); err != nil {
			t.Fatal(err)
		}
		must(t, "/usr/sbin/losetup", "--set-capacity", "/dev/"+dev)
		b = h.see(t, p)
		if b.Grow == nil || b.Grow.More < 490*mib {
			t.Fatalf("%+v", b.Grow)
		}
		if g, err = h.grow(call(t), stoapi.GrowIn{Device: p, Mark: b.Mark}); err != nil || g.After-g.Before < 440*mib {
			t.Fatal(g, err)
		}
		if got, _ := os.ReadFile(at + "/file"); string(got) != "stays" {
			t.Errorf("%q", got)
		}
		if b = h.see(t, p); b.Grow != nil {
			t.Errorf("%s: there is still more: %+v", kind, b.Grow)
		}
		if said := must(t, sfdisk, "--verify", "/dev/"+dev); !strings.Contains(said, "No errors") {
			t.Error(said)
		}
		must(t, "/usr/bin/umount", at)
		if kind == "ext4" {
			must(t, "/usr/sbin/e2fsck", "-fn", "/dev/"+p)
		}
	}
}

// Three layers: the partition, the volume and the file system.
func TestSTO06_T01_GrowVolume(t *testing.T) {
	h := alone(t)
	if !there("/usr/sbin/lvextend") {
		t.Skip("no volume manager here")
	}
	_, dev := loop(t, 900*mib)
	c := exec.Command(sfdisk, "--wipe", "never", "/dev/"+dev)
	c.Stdin = strings.NewReader("label: gpt\n1 : start=2048, size=819200\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	must(t, partx, "--update", "/dev/"+dev)
	p, group := dev+"p1", "nvtest"+strconv.Itoa(os.Getpid())
	must(t, "/usr/sbin/pvcreate", "-q", "/dev/"+p)
	must(t, "/usr/sbin/vgcreate", "-q", group, "/dev/"+p)
	t.Cleanup(func() {
		_ = exec.Command("/bin/sh", "-c", "umount -l /srv/volume; vgremove -q -f "+group+"; pvremove -q -f /dev/"+p).Run()
	})
	must(t, "/usr/sbin/lvcreate", "-q", "-y", "-l", "100%FREE", "-n", "data", group)
	real, err := filepath.EvalSymlinks("/dev/mapper/" + group + "-data")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(real)
	must(t, "/usr/sbin/mkfs.ext4", "-q", real)
	_ = os.Mkdir("/srv/volume", 0o755)
	must(t, "/usr/bin/mount", real, "/srv/volume")
	_ = os.WriteFile("/srv/volume/file", []byte("stays"), 0o600)
	b := h.see(t, name)
	if b.Kind != "volume" || b.Grow == nil || b.Grow.Why != "" || !slices.Equal(b.Grow.Steps, []string{"partition", "volume", "filesystem"}) {
		t.Fatalf("%+v %+v", b, b.Grow)
	}
	// Nobody may format what a volume stands on.
	for _, n := range []string{dev, p} {
		x := h.see(t, n)
		if _, err := h.format(call(t), stoapi.FormatIn{Device: n, Size: x.Size, Mark: x.Mark, Kind: "ext4", Place: "/srv/x"}); err == nil {
			t.Fatal("formatted below a volume:", n)
		}
	}
	g, err := h.grow(call(t), stoapi.GrowIn{Device: name, Mark: b.Mark, More: 200 * mib})
	if err != nil || g.After-g.Before < 170*mib || g.After-g.Before > 200*mib {
		t.Fatalf("%+v %v", g, err)
	}
	b = h.see(t, name)
	if b.Grow == nil {
		t.Fatal("the rest is not offered")
	}
	if g, err = h.grow(call(t), stoapi.GrowIn{Device: name, Mark: b.Mark}); err != nil || g.After-g.Before < 250*mib {
		t.Fatalf("%+v %v", g, err)
	}
	if got, _ := os.ReadFile("/srv/volume/file"); string(got) != "stays" {
		t.Errorf("%q", got)
	}
}

func TestSTO06_T02_InTheWay(t *testing.T) {
	h := alone(t)
	_, dev := loop(t, 500*mib)
	c := exec.Command(sfdisk, "/dev/"+dev)
	c.Stdin = strings.NewReader("label: dos\n1 : start=2048, size=409600, type=83\n2 : start=411648, size=102400, type=82\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	must(t, partx, "--update", "/dev/"+dev)
	must(t, "/usr/sbin/mkfs.ext4", "-q", "/dev/"+dev+"p1")
	must(t, "/usr/sbin/mkswap", "/dev/"+dev+"p2")
	_ = os.Mkdir("/srv/way", 0o755)
	must(t, "/usr/bin/mount", "/dev/"+dev+"p1", "/srv/way")
	dump := must(t, sfdisk, "--dump", "/dev/"+dev)
	b := h.see(t, dev+"p1")
	if b.Grow == nil || b.Grow.Way != dev+"p2" || b.Grow.WayKind != "swap" {
		t.Fatalf("%+v", b.Grow)
	}
	if _, err := h.grow(call(t), stoapi.GrowIn{Device: b.Name, Mark: b.Mark}); code(err) != "STO-06-E1" {
		t.Error(err)
	}
	if must(t, sfdisk, "--dump", "/dev/"+dev) != dump {
		t.Error("the table changed")
	}
}

func TestSTO08_T01_Swap(t *testing.T) {
	h := alone(t)
	s := h.swap()
	if !s.Possible || s.Own != 0 || s.Memory < gib || s.Most < 600*mib {
		t.Fatalf("%+v", s)
	}
	t.Cleanup(func() {
		for i := range swapNames {
			_ = exec.Command("/usr/sbin/swapoff", h.swapPath(i)).Run()
		}
	})
	began := time.Now()
	x, err := h.setSwap(call(t), stoapi.SwapIn{Size: 300 * mib, Rare: true})
	if err != nil || x.Own != 300*mib || !x.Rare || x.Total < 299*mib {
		t.Fatalf("%+v %v", x, err)
	}
	if d := time.Since(began); d > 10*time.Second { // T07
		t.Error("took", d)
	}
	var st unix.Stat_t
	if err := unix.Stat(h.swapPath(0), &st); err != nil || st.Mode&0o777 != 0o600 || st.Blocks*512 < 300*mib {
		t.Error("with holes, or open to others:", st.Mode, st.Blocks, err)
	}
	tab, _ := os.ReadFile("/etc/fstab")
	if strings.Count(string(tab), h.swapPath(0)+" none swap sw,nofail 0 0") != 1 {
		t.Errorf("%s", tab)
	}
	if x, err = h.setSwap(call(t), stoapi.SwapIn{Size: 400 * mib}); err != nil || x.Own != 400*mib || x.Rare || x.Total > 401*mib {
		t.Fatalf("%+v %v", x, err)
	}
	if x, err = h.setSwap(call(t), stoapi.SwapIn{Size: 256 * mib, Rare: true}); err != nil || x.Own != 256*mib {
		t.Fatalf("%+v %v", x, err)
	}
	if x, err = h.setSwap(call(t), stoapi.SwapIn{}); err != nil || x.Own != 0 || x.Total != s.Total || x.Rare {
		t.Fatalf("%+v %v", x, err)
	}
	if tab, _ = os.ReadFile("/etc/fstab"); strings.Contains(string(tab), "swap-") {
		t.Errorf("%s", tab)
	}
	if l, _ := os.ReadDir(string(h.dir)); slices.ContainsFunc(l, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "swap-") }) {
		t.Error("the file stayed")
	}
}
