package disks

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func blockSize(s unix.Statfs_t) int64 {
	if s.Frsize > 0 {
		return int64(s.Frsize)
	}
	return int64(s.Bsize)
}

func readOnly(s unix.Statfs_t) bool { return s.Flags&unix.ST_RDONLY != 0 }

func typeOf(s unix.Statfs_t) string {
	switch uint32(s.Type) {
	case unix.EXT4_SUPER_MAGIC:
		return "ext4"
	case unix.XFS_SUPER_MAGIC:
		return "xfs"
	case unix.BTRFS_SUPER_MAGIC:
		return "btrfs"
	case unix.TMPFS_MAGIC:
		return "tmpfs"
	case unix.NFS_SUPER_MAGIC:
		return "nfs"
	case unix.CIFS_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC:
		return "cifs"
	case unix.V9FS_MAGIC:
		return "9p"
	case unix.CEPH_SUPER_MAGIC:
		return "ceph"
	case unix.OVERLAYFS_SUPER_MAGIC:
		return "overlay"
	case unix.FUSE_SUPER_MAGIC:
		return "fuse"
	case unix.PROC_SUPER_MAGIC:
		return "proc"
	case unix.SYSFS_MAGIC:
		return "sysfs"
	case 0x2fc12fc1:
		return "zfs"
	}
	return "0x" + strconv.FormatUint(uint64(uint32(s.Type)), 16)
}

// unescape reads the octal signs of the mount table.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func parseMounts(raw []byte) []mount {
	var out []mount
	for line := range bytes.Lines(raw) {
		// 36 35 98:0 /root /at rw,noatime master:1 - ext4 /dev/sda1 rw
		f := strings.Fields(string(line))
		sep := slices.Index(f, "-")
		if len(f) < 10 || sep < 6 || sep+3 >= len(f) {
			continue
		}
		ro := slices.Contains(strings.Split(f[5], ","), "ro") || slices.Contains(strings.Split(f[sep+3], ","), "ro")
		out = append(out, mount{id: f[2], root: unescape(f[3]), at: safefs.Name(unescape(f[4])), ro: ro, kind: f[sep+1], source: unescape(f[sep+2])})
	}
	return out
}

// Mounts lists all places where a file system begins, also bind mounts.
func Mounts() ([]safefs.Name, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var out []safefs.Name
	for _, m := range parseMounts(raw) {
		out = append(out, m.at)
	}
	return out, nil
}

// List reads all disks that are mounted.
func List() ([]Disk, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	ds := list(parseMounts(raw), statfs)
	for i := range ds {
		describe(&ds[i])
	}
	return ds, nil
}

func text(p ...string) string {
	b, _ := os.ReadFile(filepath.Join(p...))
	return strings.TrimSpace(string(b))
}

func number(p ...string) int64 {
	n, _ := strconv.ParseInt(text(p...), 0, 64)
	return n
}

func describe(d *Disk) {
	d.Health.State = "unknown"
	if Network(d.Type) {
		d.Kind = "network"
		return
	}
	d.Kind = "unknown"
	dir, err := filepath.EvalSymlinks("/sys/dev/block/" + d.ID)
	if err != nil { // btrfs and zfs name the device
		if dir, err = filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(d.Device)); err != nil {
			return
		}
	}
	name := filepath.Base(dir)
	d.Device = name
	if n := text(dir, "dm/name"); n != "" {
		d.Label = n
	}
	d.Kind, d.Model = hardware(dir)
	d.Health = health(d, dir, name)
}

// base goes from a partition or a mapped device to the device below.
func base(dir string) string {
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "partition")); err == nil {
			dir = filepath.Dir(dir)
			continue
		}
		s, _ := os.ReadDir(filepath.Join(dir, "slaves"))
		if len(s) == 0 {
			break
		}
		next, err := filepath.EvalSymlinks(filepath.Join(dir, "slaves", s[0].Name()))
		if err != nil {
			break
		}
		dir = next
	}
	return dir
}

func hardware(dir string) (kind, model string) {
	b := base(dir)
	model = text(b, "device/model")
	name := filepath.Base(b)
	switch {
	case number(b, "removable") == 1:
		kind = "removable"
	case strings.HasPrefix(name, "vd") || strings.HasPrefix(name, "xvd") || strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "zram"):
		kind = "virtual"
	case text(b, "queue/rotational") == "1":
		kind = "hdd"
	case text(b, "queue/rotational") == "0":
		kind = "ssd"
	default:
		kind = "unknown"
	}
	return kind, model
}

// health uses only what the kernel has counted itself.
func health(d *Disk, dir, name string) Health {
	h := Health{State: "unknown"}
	if strings.HasPrefix(d.Type, "ext") {
		if _, err := os.Stat("/sys/fs/ext4/" + name + "/errors_count"); err == nil {
			h.State = "good"
			h.Errors += number("/sys/fs/ext4", name, "errors_count")
		}
	}
	b := base(dir)
	if s := text(b, "device/state"); s != "" {
		if s == "running" || s == "live" {
			h.State = "good"
		} else {
			h.State, h.Errors = "errors", h.Errors+1
		}
	}
	if h.Errors > 0 {
		h.State = "errors"
	}
	return h
}

// Unmounted lists devices and partitions that nobody uses right now.
func Unmounted() []Part {
	out := []Part{}
	raw, _ := os.ReadFile("/proc/self/mountinfo")
	used := map[string]bool{}
	for _, m := range parseMounts(raw) {
		used[m.id] = true
		if m.kind == "btrfs" {
			used[text("/sys/class/block", filepath.Base(m.source), "dev")] = true
		}
	}
	swaps, _ := os.ReadFile("/proc/swaps")
	list, _ := os.ReadDir("/sys/class/block")
	for _, e := range list {
		dir, err := filepath.EvalSymlinks("/sys/class/block/" + e.Name())
		if err != nil || used[text(dir, "dev")] || bytes.Contains(swaps, []byte("/dev/"+e.Name()+" ")) {
			continue
		}
		size := number(dir, "size") * 512
		if size < 1<<20 || strings.HasPrefix(e.Name(), "loop") || strings.HasPrefix(e.Name(), "ram") || strings.HasPrefix(e.Name(), "zram") {
			continue
		}
		if h, _ := os.ReadDir(filepath.Join(dir, "holders")); len(h) > 0 {
			continue // part of something bigger
		}
		if parts, _ := filepath.Glob(filepath.Join(dir, "*", "partition")); len(parts) > 0 {
			continue
		}
		p := Part{Device: e.Name(), Size: size}
		p.Kind, p.Model = hardware(dir)
		out = append(out, p)
	}
	return out
}

// OpenDeleted is a file that is gone but still takes space.
type OpenDeleted struct {
	Program string      `json:"program"`
	PID     int         `json:"pid"`
	Path    safefs.Name `json:"path"`
	Size    int64       `json:"size"`
	Dev     string      `json:"disk"`
}

// Deleted finds files that a program holds open after they were deleted. An
// ordinary account sees only its own programs.
func Deleted() []OpenDeleted {
	out := []OpenDeleted{}
	seen := map[[2]uint64]bool{}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		fds, _ := os.ReadDir("/proc/" + p.Name() + "/fd")
		for _, f := range fds {
			at := "/proc/" + p.Name() + "/fd/" + f.Name()
			to, err := os.Readlink(at)
			if err != nil || !strings.HasPrefix(to, "/") || !strings.HasSuffix(to, " (deleted)") {
				continue
			}
			var s unix.Stat_t
			if unix.Stat(at, &s) != nil || s.Mode&unix.S_IFMT != unix.S_IFREG || s.Nlink > 0 || s.Blocks == 0 {
				continue
			}
			k := [2]uint64{uint64(s.Dev), s.Ino}
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, OpenDeleted{Program: text("/proc", p.Name(), "comm"), PID: pid, Path: safefs.Name(strings.TrimSuffix(to, " (deleted)")),
				Size: int64(s.Blocks) * 512, Dev: strconv.Itoa(int(unix.Major(uint64(s.Dev)))) + ":" + strconv.Itoa(int(unix.Minor(uint64(s.Dev))))})
		}
	}
	slices.SortFunc(out, func(a, b OpenDeleted) int { return int(min(1, max(-1, b.Size-a.Size))) })
	return out
}

// Mounted is one line of the kernel's table of mounts.
type Mounted struct {
	ID, Source, Kind string
	At               safefs.Name
}

// Table lists everything that is mounted, for the Privileged Helper.
func Table() ([]Mounted, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	out := []Mounted{}
	for _, m := range parseMounts(raw) {
		out = append(out, Mounted{ID: m.id, Source: m.source, Kind: m.kind, At: m.at})
	}
	return out, nil
}

// Hardware tells kind and model of the device that a folder of /sys describes.
func Hardware(dir string) (kind, model string) { return hardware(dir) }
