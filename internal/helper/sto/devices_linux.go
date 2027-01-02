package sto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

var deviceName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

func text(p ...string) string {
	b, _ := os.ReadFile(filepath.Join(p...))
	return strings.TrimSpace(string(b))
}

func number(p ...string) int64 { n, _ := strconv.ParseInt(text(p...), 10, 64); return n }

func names(dir string) []string {
	l, _ := os.ReadDir(dir)
	out := []string{}
	for _, e := range l {
		out = append(out, e.Name())
	}
	return out
}

// devices reads all devices anew.
func (h *helper) devices(ctx context.Context) ([]stoapi.Block, error) {
	table, err := disks.Table()
	if err != nil {
		return nil, err
	}
	swaps := []string{}
	for l := range strings.Lines(text("/proc/swaps")) {
		if n, ok := strings.CutPrefix(l, "/dev/"); ok {
			dev := strings.Fields(n)[0]
			if to, err := filepath.EvalSymlinks("/dev/" + dev); err == nil {
				dev = filepath.Base(to)
			}
			swaps = append(swaps, dev)
		}
	}
	tab, _ := os.ReadFile("/etc/fstab")
	out := []stoapi.Block{}
	for _, n := range names("/sys/class/block") {
		if !deviceName.MatchString(n) || strings.HasPrefix(n, "ram") || strings.HasPrefix(n, "zram") || strings.HasPrefix(n, "sr") || strings.HasPrefix(n, "fd") ||
			(strings.HasPrefix(n, "loop") && !h.loops) {
			continue
		}
		dir, err := filepath.EvalSymlinks("/sys/class/block/" + n)
		if err != nil {
			continue
		}
		b := stoapi.Block{Name: n, Kind: "disk", Dev: text(dir, "dev"), Size: number(dir, "size") * sector, Seq: text(dir, "diskseq"),
			ReadOnly: number(dir, "ro") == 1, Mounts: []safefs.Name{}, Below: names(filepath.Join(dir, "slaves")), Above: names(filepath.Join(dir, "holders"))}
		if b.Size == 0 {
			continue // an empty reader
		}
		if p := number(dir, "partition"); p > 0 {
			b.Kind, b.Number, b.Start, b.Parent = "part", int(p), number(dir, "start")*sector, filepath.Base(filepath.Dir(dir))
			b.Seq = text(filepath.Dir(dir), "diskseq")
		} else if b.Title = text(dir, "dm/name"); b.Title != "" {
			b.Kind = "other"
			if strings.HasPrefix(text(dir, "dm/uuid"), "LVM-") {
				b.Kind = "volume"
			}
		} else if strings.HasPrefix(n, "md") {
			b.Kind = "other"
		}
		b.Media, b.Model = disks.Hardware(dir)
		b.Serial = serial(dir)
		if b.Kind == "disk" {
			at, _ := filepath.EvalSymlinks(filepath.Join(dir, "device"))
			b.Remote = strings.Contains(at, "/session") || strings.Contains(at, "/rport-") || strings.Contains(at, "nvme-fabrics")
		}
		for _, m := range table {
			if (m.ID == b.Dev || ((m.Kind == "btrfs" || m.Kind == "zfs") && base(m.Source) == n)) && !slices.Contains(b.Mounts, m.At) {
				b.Mounts = append(b.Mounts, m.At)
			}
		}
		h.content(ctx, &b)
		if len(b.Mounts) > 0 {
			b.FS = grown(b)
		}
		for l := range strings.Lines(string(tab)) {
			if t, ok := parseTab(l); ok && b.UUID != "" && t.is(b.UUID) && slices.Contains(t.opts, ours) {
				b.Ours = true
			}
		}
		out = append(out, b)
	}
	settle(out, swaps)
	for i := range out {
		if g := out[i].Grow; g != nil && g.Why == "" && g.Way == "" {
			for _, t := range toolsFor(g.Steps, out[i].Content) {
				if !there(t) {
					g.Why = "tool:" + filepath.Base(t)
				}
			}
		}
	}
	return out, nil
}

func base(source string) string {
	if to, err := filepath.EvalSymlinks(source); err == nil {
		source = to
	}
	return filepath.Base(source)
}

func serial(dir string) string {
	for _, f := range []string{"serial", "wwid", "device/wwid", "device/serial"} {
		if s := text(dir, f); s != "" {
			return strings.ToValidUTF8(s, "")
		}
	}
	return ""
}

func there(p string) bool { i, err := os.Stat(p); return err == nil && i.Mode().IsRegular() }

// content asks blkid, which reads the device itself and no stored answer.
func (h *helper) content(ctx context.Context, b *stoapi.Block) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, blkid, "--probe", "--output", "export", "/dev/"+b.Name)
	c.Env = []string{"LC_ALL=C"}
	raw, err := c.Output()
	v := map[string]string{}
	for l := range bytes.Lines(raw) {
		k, x, _ := strings.Cut(strings.TrimSpace(string(l)), "=")
		v[k] = strings.ToValidUTF8(strings.ReplaceAll(x, `\ `, " "), "")
	}
	b.UUID, b.Label, b.Table = v["UUID"], v["LABEL"], v["PTTYPE"]
	var exit *exec.ExitError
	switch {
	case v["TYPE"] != "":
		b.Content = kindOf(v["TYPE"], v["USAGE"])
		size, _ := strconv.ParseInt(v["FSLASTBLOCK"], 10, 64)
		one, _ := strconv.ParseInt(v["FSBLOCKSIZE"], 10, 64)
		if b.FS = size * one; b.FS == 0 {
			b.FS, _ = strconv.ParseInt(v["FSSIZE"], 10, 64)
		}
	case v["PTTYPE"] != "":
		b.Content = "partitions"
	case errors.As(err, &exit) && exit.ExitCode() == 2:
		b.Content = "unknown"
		if len(b.Above)+len(b.Below)+len(b.Mounts) == 0 && b.Kind == "disk" && blank("/dev/"+b.Name, b.Size) {
			b.Content = "empty"
		}
	default:
		b.Content = "unknown" // several signs at once, or it cannot be read
	}
	if b.Table == "PMBR" {
		b.Table = "gpt"
	}
}

// grown is the size of a file system in use. xfs and btrfs write their own
// size to the device much later than they grow, so the kernel is asked.
func grown(b stoapi.Block) int64 {
	switch b.Content {
	case "btrfs":
		return max(b.FS, total(b.Mounts[0]))
	case "xfs":
		d, err := safefs.Open(b.Mounts[0])
		if err != nil {
			return b.FS
		}
		defer d.Close()
		// struct xfs_fsop_geom_v1: eight numbers of 32 bits, the first is the
		// size of a block, and then the number of blocks with 64 bits.
		const ask = 0x80705864 // XFS_IOC_FSGEOMETRY_V1
		var g [14]uint64
		if _, _, no := unix.Syscall(unix.SYS_IOCTL, uintptr(d.FD()), ask, uintptr(unsafe.Pointer(&g))); no == 0 { //nolint:gosec // g has the size that the kernel fills
			return max(b.FS, int64(binary.NativeEndian.Uint32((*[4]byte)(unsafe.Pointer(&g))[:]))*int64(g[4])) //nolint:gosec // the first four bytes of g
		}
	}
	return b.FS
}

func kindOf(t, usage string) string {
	switch {
	case slices.Contains([]string{"gfs2", "gfs", "ocfs2", "VMFS", "VMFS_volume_member", "ceph_bluestore", "drbd"}, t):
		return "cluster"
	case t == "LVM2_member":
		return "lvm"
	case t == "crypto_LUKS" || t == "BitLocker":
		return "crypt"
	case t == "ntfs3":
		return "ntfs"
	case usage == "raid":
		return "raid"
	case len(t) > 40:
		return "unknown"
	}
	return t // also "swap"
}

// blank proves that a device holds nothing: nobody has it open for itself, no
// program knows a sign on it, and the beginning, the end and many places in
// between are only zeros, as a new disk of a provider is.
func blank(dev string, size int64) bool {
	f, err := os.OpenFile(dev, os.O_RDONLY|unix.O_EXCL|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	const piece = mib
	buf, zero := make([]byte, piece), make([]byte, piece)
	look := func(at int64) bool {
		n, err := f.ReadAt(buf, at)
		return (err == nil || errors.Is(err, io.EOF)) && bytes.Equal(buf[:n], zero[:n])
	}
	for i := range int64(8) {
		if !look(min(i*piece, size)) || !look(max(0, size-(i+1)*piece)) {
			return false
		}
	}
	for i := range int64(128) {
		if !look(size / 128 * i) {
			return false
		}
	}
	return true
}

// rescan asks SCSI disks for their size again. Other kinds tell it by
// themselves.
func rescan() {
	for _, n := range names("/sys/class/block") {
		p := "/sys/class/block/" + n + "/device/rescan"
		if strings.HasPrefix(n, "sd") && text("/sys/class/block", n, "partition") == "" {
			if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
				_, _ = f.WriteString("1")
				f.Close()
			}
		}
	}
}

// swap tells what the server has now.
func (h *helper) swap() stoapi.Swap {
	s := stoapi.Swap{Eager: int(number("/proc/sys/vm/swappiness")), Media: "unknown"}
	mem := map[string]int64{}
	for l := range strings.Lines(text("/proc/meminfo")) {
		if f := strings.Fields(l); len(f) > 1 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			mem[f[0]] = n * 1024
		}
	}
	s.Total, s.Memory, s.Available = mem["SwapTotal:"], mem["MemTotal:"], mem["MemAvailable:"]
	s.Used = s.Total - mem["SwapFree:"]
	for l := range strings.Lines(text("/proc/swaps")) {
		f := strings.Fields(l)
		if len(f) < 4 || f[0] == "Filename" {
			continue
		}
		if slices.Contains([]string{h.swapPath(0), h.swapPath(1)}, unfold(f[0])) {
			continue
		}
		s.Others++
	}
	raw, _ := os.ReadFile(sysctlFile)
	s.Rare = len(raw) > 0
	d, err := h.open()
	if err != nil {
		return s
	}
	defer d.Close()
	for _, n := range swapNames {
		if i, err := d.Lstat(n); err == nil && i.Kind == safefs.File {
			s.Own = max(s.Own, i.Size)
		}
	}
	x, err := disks.Of(d.FD())
	if err != nil {
		return s
	}
	if st, err := d.Stat(); err == nil {
		if dir, err := filepath.EvalSymlinks("/sys/dev/block/" + strconv.Itoa(int(unix.Major(st.Dev))) + ":" + strconv.Itoa(int(unix.Minor(st.Dev)))); err == nil {
			s.Media, _ = disks.Hardware(dir)
		}
	}
	s.Free, s.Most = x.Free, swapRoom(x.Total, x.Free, s.Own)
	s.Possible = h.root && slices.Contains([]string{"ext4", "xfs", "btrfs"}, x.Type)
	if !s.Possible {
		s.Why = "filesystem"
	}
	return s
}

func (h *helper) kinds() []string {
	out := []string{}
	for _, k := range []string{"ext4", "xfs", "btrfs"} {
		if there("/usr/sbin/mkfs." + k) {
			out = append(out, k)
		}
	}
	if rel := text("/etc/os-release"); slices.Contains(out, "xfs") && regexp.MustCompile(`(?m)^ID(_LIKE)?=.*\b(rhel|centos|rocky|almalinux|ol)\b`).MatchString(rel) {
		out = append([]string{"xfs"}, slices.DeleteFunc(out, func(k string) bool { return k == "xfs" })...)
	}
	return out
}

func (h *helper) readDevices(ctx context.Context, in stoapi.DevicesIn) (*stoapi.Devices, error) {
	if !h.root {
		return nil, fault.Unsupported("Work on disks")
	}
	if in.Again {
		rescan()
	}
	bs, err := h.devices(ctx)
	if err != nil {
		return nil, err
	}
	return &stoapi.Devices{Blocks: bs, Kinds: h.kinds(), Swap: h.swap()}, nil
}
