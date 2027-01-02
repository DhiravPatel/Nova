package sto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// What follows decides without touching anything, so that it can be tested
// with invented devices.

const (
	mib     = 1 << 20
	gib     = 1 << 30
	worth   = 64 * mib  // less unused space is not worth a change
	least   = 100 * mib // smallest disk that is prepared
	sector  = 512
	dosMost = int64(1<<32-1) * sector // what an old table of partitions can name
)

// fileSystems can be mounted and, where a way is named, grown while in use.
var fileSystems = []string{"ext4", "ext3", "ext2", "xfs", "btrfs", "vfat", "exfat", "ntfs"}

// systemPlaces make their disk the one that Linux runs from.
var systemPlaces = []string{"/", "/boot", "/usr", "/var", "/etc", "/home", "/nix", "/run", "/tmp"}

func find(bs []stoapi.Block, name string) *stoapi.Block {
	if i := slices.IndexFunc(bs, func(b stoapi.Block) bool { return b.Name == name }); i >= 0 {
		return &bs[i]
	}
	return nil
}

// below collects everything that a device stands on, itself included.
func below(bs []stoapi.Block, name string) []string {
	out := []string{name}
	for i := 0; i < len(out) && len(out) < 1000; i++ {
		b := find(bs, out[i])
		if b == nil {
			continue
		}
		next := slices.Clone(b.Below)
		if b.Parent != "" {
			next = append(next, b.Parent)
		}
		for _, n := range next {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

func isSystem(p safefs.Name) bool {
	return slices.Contains(systemPlaces, string(p)) || strings.HasPrefix(string(p), "/boot/") || strings.HasPrefix(string(p), "/usr/")
}

// settle fills in what follows from all devices together.
func settle(bs []stoapi.Block, swaps []string) {
	system := map[string]bool{}
	for _, b := range bs {
		if slices.ContainsFunc(b.Mounts, isSystem) || slices.Contains(swaps, b.Name) {
			for _, n := range below(bs, b.Name) {
				system[n] = true
			}
		}
	}
	for i := range bs {
		b := &bs[i]
		for _, n := range below(bs, b.Name) {
			b.System = b.System || system[n]
			if x := find(bs, n); x != nil {
				b.Remote, b.ReadOnly = b.Remote || x.Remote, b.ReadOnly || x.ReadOnly
			}
		}
		b.Mark = mark(*b)
	}
	for i := range bs {
		if len(bs[i].Mounts) > 0 && slices.Contains(fileSystems, bs[i].Content) {
			bs[i].Grow = plan(bs, &bs[i])
		}
	}
}

// mark changes as soon as the device under this name is another one, or holds
// something else than what was shown.
func mark(b stoapi.Block) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%q", []string{b.Name, b.Dev, b.Seq, b.Serial, strconv.FormatInt(b.Size, 10), strconv.FormatInt(b.Start, 10), b.Content, b.UUID, fmt.Sprint(b.Mounts)}))
	return hex.EncodeToString(h[:12])
}

// plan says how much a mounted file system could gain, and what has to grow
// for it, from the bottom to the top.
func plan(bs []stoapi.Block, fs *stoapi.Block) *stoapi.Grow {
	g := &stoapi.Grow{Steps: []string{}}
	if fs.FS > 0 {
		g.More = max(0, fs.Size-fs.FS)
	}
	part := fs
	if fs.Kind == "volume" {
		if len(fs.Below) != 1 {
			if g.More < worth {
				return nil
			}
			part = nil // the file system can still fill its volume
		} else if part = find(bs, fs.Below[0]); part != nil && part.Content != "lvm" {
			g.Why = part.Content // raid or crypt
			part = nil
		}
	}
	if part != nil && part.Kind == "part" {
		if disk := find(bs, part.Parent); disk != nil {
			free, next := behind(bs, disk, part)
			switch {
			case free >= worth && disk.Table == "dos" && part.Number > 4:
				g.More, g.Why = g.More+free, "extended"
			case free >= worth && disk.Table != "dos" && disk.Table != "gpt":
				g.More, g.Why = g.More+free, "table"
			case free >= worth:
				g.More, g.Steps = g.More+free, append(g.Steps, "partition")
			case next != nil:
				if rest := unused(bs, disk); rest >= worth {
					g.Way, g.WayKind = next.Name, next.Content
					if g.More < worth {
						g.More = rest // shown with the obstacle
						return g
					}
				}
			}
		}
	}
	if fs.Kind == "volume" && part != nil && (len(g.Steps) > 0 || part.Size-sum(bs, part.Name) >= worth) {
		if len(g.Steps) == 0 {
			g.More += part.Size - sum(bs, part.Name)
		}
		g.Steps = append(g.Steps, "volume")
	}
	if g.More < worth {
		return nil
	}
	g.Steps = append(g.Steps, "filesystem")
	if g.Why == "" && !slices.Contains([]string{"ext4", "ext3", "xfs", "btrfs"}, fs.Content) {
		g.Why = "filesystem"
	}
	return g
}

// sum is what the volumes on a device take. An LVM volume takes about as much
// of the device as its own size.
func sum(bs []stoapi.Block, name string) (n int64) {
	for _, b := range bs {
		if slices.Contains(b.Below, name) {
			n += b.Size
		}
	}
	return n
}

// behind is the unused space directly after a partition, or what lies there.
func behind(bs []stoapi.Block, disk, part *stoapi.Block) (free int64, next *stoapi.Block) {
	end := usable(disk)
	for i := range bs {
		b := &bs[i]
		if b.Parent == disk.Name && b.Kind == "part" && b.Start > part.Start && (next == nil || b.Start < next.Start) {
			next = b
		}
	}
	if next != nil {
		end = next.Start
	}
	return max(0, (end-part.Start-part.Size)/mib*mib), next
}

// usable ends before the copy of the table that GPT keeps at the end.
func usable(disk *stoapi.Block) int64 {
	if disk.Table == "dos" {
		return min(disk.Size, dosMost)
	}
	return disk.Size - mib
}

func unused(bs []stoapi.Block, disk *stoapi.Block) int64 {
	var last int64
	for _, b := range bs {
		if b.Parent == disk.Name && b.Kind == "part" {
			last = max(last, b.Start+b.Size)
		}
	}
	return max(0, usable(disk)-last)
}

// canFormat is the whole proof that nothing is lost: the device was shown in
// this state, nobody uses it, and nothing stands on it.
func canFormat(bs []stoapi.Block, in stoapi.FormatIn) (*stoapi.Block, error) {
	b, err := same(bs, in.Device, in.Size, in.Mark)
	switch {
	case err != nil:
		return nil, err
	case b.System:
		return nil, systemDisk()
	case b.Kind != "disk":
		return nil, fault.New(409, "STO-NOT-A-DISK", "Only a whole disk can be prepared here.", "Choose a disk without partitions.")
	case b.ReadOnly:
		return nil, fault.New(409, "STO-READ-ONLY", "This disk can only be read.", "Look at its settings at the provider.")
	case b.Remote || b.Content == "cluster":
		return nil, shared()
	case b.Content != "empty" || len(b.Mounts) > 0 || len(b.Above) > 0 || slices.ContainsFunc(bs, func(x stoapi.Block) bool { return x.Parent == b.Name }):
		return nil, notEmpty(b)
	case b.Size < least:
		return nil, fault.New(409, "STO-TOO-SMALL", "This disk is too small to be used.", "It needs at least 100 MB.")
	}
	return b, nil
}

func canMount(bs []stoapi.Block, in stoapi.MountIn) (*stoapi.Block, error) {
	b, err := same(bs, in.Device, in.Size, in.Mark)
	switch {
	case err != nil:
		return nil, err
	case b.System:
		return nil, systemDisk()
	case b.Content == "cluster":
		return nil, shared()
	case len(b.Mounts) > 0 || len(b.Above) > 0 || b.Content == "used":
		return nil, fault.New(409, "STO-IN-USE", "This disk is in use already.", "Look at the list again.")
	case !slices.Contains(fileSystems, b.Content) || b.UUID == "":
		return nil, fault.New(409, "STO-NO-FILES", "There is no file system here that Linux can show.", "If the content is known, open it in a terminal.").With("content", b.Content)
	case slices.ContainsFunc(bs, func(x stoapi.Block) bool { return x.Name != b.Name && x.UUID == b.UUID }):
		return nil, fault.New(409, "STO-TWIN", "Another disk here has the same identity. This one is probably a copy of it.", "Linux cannot tell the two apart at its start. Give one of them a new identity in a terminal.")
	}
	return b, nil
}

func same(bs []stoapi.Block, name string, size int64, seen string) (*stoapi.Block, error) {
	b := find(bs, name)
	if b == nil {
		return nil, fault.New(404, "STO-NO-DISK", "This disk is not there any more.", "Look at the list of disks again.")
	}
	if b.Mark != seen || (size != 0 && b.Size != size) {
		return nil, fault.New(409, "STO-CHANGED", "This disk is not in the state that was shown.", "Look at it again before you decide.")
	}
	return b, nil
}

func systemDisk() error {
	return fault.New(409, "STO-SYSTEM-DISK", "Linux runs from this disk.", "Choose another one.")
}
func shared() error {
	return fault.New(409, "STO-SHARED", "Several servers may use this disk at the same time.", "An ordinary file system would be destroyed by that. Set it up with the tools of your storage.")
}
func notEmpty(b *stoapi.Block) error {
	f := fault.Spec("STO-05-E1").WithStatus(409).With("content", b.Content)
	f.Message = "This disk contains data."
	if slices.Contains(fileSystems, b.Content) {
		f.Message = "This disk contains data from another server."
	}
	f.Next = "You can mount it without formatting, if it holds a file system."
	return f
}

// placeRoots may hold a new disk. Everything else belongs to the system.
var placeRoots = []string{"/srv", "/mnt", "/media", "/data", "/opt", "/var/backups", "/var/lib/docker", "/var/lib/containers", "/var/lib/postgresql", "/var/lib/mysql"}

// checkPlace looks only at the text of the path.
func checkPlace(p safefs.Name) error {
	if err := p.CheckPath(); err != nil {
		return err
	}
	s := string(p)
	if s != path.Clean(s) || len(s) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r == 0xfffd }) || !slices.ContainsFunc(placeRoots, func(r string) bool { return s == r || strings.HasPrefix(s, r+"/") }) {
		return fault.Invalid("place", "Choose a folder below /srv, /mnt, /media, /opt or /data.")
	}
	if s == "/opt" || s == "/media" {
		return fault.Invalid("place", "Choose a folder inside "+s+".")
	}
	return nil
}

// ---- the table of mounts ---------------------------------------------------

const (
	ours    = "x-nova.disk" // mount and systemd ignore words with x-
	patient = "x-systemd.device-timeout=10s"
)

type tabLine struct {
	device, place, kind string
	opts                []string
	rest                []string
}

func parseTab(l string) (t tabLine, ok bool) {
	f := strings.Fields(l)
	if len(f) < 3 || strings.HasPrefix(f[0], "#") {
		return t, false
	}
	t = tabLine{device: f[0], place: unfold(f[1]), kind: f[2]}
	if len(f) > 3 {
		t.opts, t.rest = strings.Split(f[3], ","), f[4:]
	}
	return t, true
}

func (t tabLine) String() string {
	return strings.Join(append([]string{t.device, fold(t.place), t.kind, strings.Join(t.opts, ",")}, t.rest...), " ")
}

func (t tabLine) is(uuid string) bool {
	v, ok := strings.CutPrefix(t.device, "UUID=")
	return (ok && strings.Trim(v, `"`) == uuid) || t.device == "/dev/disk/by-uuid/"+uuid
}

// fold writes a path as the table wants it.
func fold(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c == '\\' || c == '#' || c == '"' || c == '\'' || c >= 0x7f {
			fmt.Fprintf(&b, `\%03o`, c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unfold(s string) string {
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

// withDisk adds a disk. An older line for the same disk and place stays with
// its settings, but never keeps the server from starting (STO-05-E2).
func withDisk(old []byte, uuid, place, kind string, foreign bool) (out []byte, corrected bool, err error) {
	lines := strings.Split(strings.TrimRight(string(old), "\n"), "\n")
	for i, l := range lines {
		t, ok := parseTab(l)
		switch {
		case !ok:
		case t.is(uuid) && t.place == place:
			if !slices.Contains(t.opts, "nofail") {
				corrected = true
				t.opts = append(slices.DeleteFunc(t.opts, func(o string) bool { return o == "" }), "nofail", patient)
			}
			if !slices.Contains(t.opts, ours) {
				t.opts = append(t.opts, ours)
			}
			t.opts = slices.DeleteFunc(t.opts, func(o string) bool { return o == "noauto" })
			if len(t.rest) == 0 {
				t.rest = []string{"0", "0"}
			}
			lines[i] = t.String()
			return []byte(strings.Join(lines, "\n") + "\n"), corrected, nil
		case t.place == place:
			return nil, false, fault.New(409, "STO-PLACE-TAKEN", "Another disk belongs to this place already.", "Choose another folder.")
		case t.is(uuid) && !slices.Contains(t.opts, ours):
			return nil, false, fault.New(409, "STO-HAS-PLACE", "The server has a place for this disk already: "+safefs.Name(t.place).Display()+".", "Mount it there.").With("place", safefs.Name(t.place))
		case t.is(uuid):
			lines[i] = "" // an older place of ours
		}
	}
	o := []string{"defaults", "nofail", patient, ours}
	if foreign { // programs of another server get no rights here
		o = []string{"defaults", "nosuid", "nodev", "nofail", patient, ours}
	}
	pass := "0"
	if strings.HasPrefix(kind, "ext") {
		pass = "2"
	}
	lines = slices.DeleteFunc(lines, func(l string) bool { return l == "" })
	lines = append(lines, tabLine{"UUID=" + uuid, place, kind, o, []string{"0", pass}}.String())
	return []byte(strings.Join(lines, "\n") + "\n"), false, nil
}

// withoutDisk takes away only a line that NOVA wrote.
func withoutDisk(old []byte, place string) (out []byte, t tabLine, ok bool) {
	lines := strings.SplitAfter(string(old), "\n")
	for i, l := range lines {
		if x, good := parseTab(l); good && x.place == place && slices.Contains(x.opts, ours) && x.kind != "swap" {
			return []byte(strings.Join(slices.Delete(lines, i, i+1), "")), x, true
		}
	}
	return old, t, false
}

func withSwap(old []byte, file string, on bool) []byte {
	lines := strings.Split(strings.TrimRight(string(old), "\n"), "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool { t, ok := parseTab(l); return ok && t.kind == "swap" && unfold(t.device) == file })
	if on {
		lines = append(lines, tabLine{fold(file), "none", "swap", []string{"sw", "nofail"}, []string{"0", "0"}}.String())
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// ---- swap ------------------------------------------------------------------

const (
	swapLeast = 256 * mib
	swapMost  = 8 * gib
)

// swapRoom is the largest file that leaves enough room on the disk: one
// gigabyte, or a tenth of it if that is less. The old file counts as free.
func swapRoom(total, free, own int64) int64 {
	return max(0, min(swapMost, (free+own-min(gib, total/10))/mib*mib))
}

func checkSwap(s stoapi.Swap, in stoapi.SwapIn) error {
	if in.Size != 0 && (in.Size < swapLeast || in.Size > swapMost || in.Size%mib != 0) {
		return fault.Invalid("size", "Choose 256 MB to 8 GB.")
	}
	if in.Size > s.Most {
		f := fault.Spec("STO-08-E1").WithStatus(409).With("free", s.Free).With("most", s.Most)
		f.Message = "Only " + human(s.Free) + " are free."
		if s.Most >= swapLeast {
			f.Next = "Choose at most " + human(s.Most) + ", or clean up first."
		} else {
			f.Next = "Clean up first."
		}
		return f
	}
	return nil
}

// emptied says whether the memory can take back what lies in NOVA's file.
func emptied(s stoapi.Swap) error {
	if need := min(s.Used, s.Own) - max(0, s.Total-s.Own-max(0, s.Used-s.Own)); s.Own > 0 && need > 0 && s.Available < need+128*mib {
		return fault.New(409, "STO-SWAP-NEEDED", "The memory has no room for what lies in the swap space now.", "End a large program first, or wait until less is used.").With("used", s.Used).With("available", s.Available)
	}
	return nil
}

func human(n int64) string {
	if n >= 1_000_000_000 {
		return strings.TrimSuffix(strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64), ".0") + " GB"
	}
	return strconv.FormatInt(n/1_000_000, 10) + " MB"
}

// ---- growing ---------------------------------------------------------------

func canGrow(bs []stoapi.Block, in stoapi.GrowIn) (*stoapi.Block, error) {
	b, err := same(bs, in.Device, 0, in.Mark)
	if err != nil {
		return nil, err
	}
	switch g := b.Grow; {
	case len(b.Mounts) == 0:
		return nil, fault.New(409, "STO-NOT-MOUNTED", "This disk is not mounted.", "Mount it first; then it can grow while it is used.")
	case b.ReadOnly:
		return nil, fault.New(409, "STO-READ-ONLY", "This disk can only be read.", "Look at its health first.")
	case g == nil:
		return nil, fault.New(409, "STO-NOTHING-MORE", "There is no unused space behind this disk.", "Enlarge it at the provider first.")
	case g.Way != "":
		f := fault.Spec("STO-06-E1").WithStatus(409).With("device", g.Way).With("kind", g.WayKind)
		if g.WayKind != "swap" {
			f.Message = "Another partition (" + g.Way + ") lies behind this one."
		}
		return nil, f
	case g.Why != "":
		return nil, fault.New(409, "STO-GROW-BY-HAND", "This disk cannot be enlarged here.", "The way around it is described beside the disk.").With("why", g.Why)
	case in.More != 0 && !slices.Contains(g.Steps, "partition") && !slices.Contains(g.Steps, "volume"):
		return nil, fault.Invalid("more", "This space can only be used as a whole.")
	case in.More != 0 && (in.More < worth || in.More > g.More):
		return nil, fault.Invalid("more", "Choose between 64 MB and "+human(g.More)+".")
	}
	return b, nil
}

// onlyLonger compares two listings of sfdisk. Exactly one partition may have a
// new size, and only a larger one; starts, kinds and names stay.
func onlyLonger(before, after, dev string, number int, disk string) error {
	read := func(s string) (parts map[string]map[string]string) {
		parts = map[string]map[string]string{}
		for l := range strings.Lines(s) {
			name, rest, ok := strings.Cut(l, " : ")
			if !ok || !strings.HasPrefix(name, dev) {
				continue
			}
			v := map[string]string{}
			for f := range strings.SplitSeq(rest, ",") {
				k, x, _ := strings.Cut(strings.TrimSpace(f), "=")
				v[strings.TrimSpace(k)] = strings.TrimSpace(x)
			}
			parts[strings.TrimSpace(name)] = v
		}
		return parts
	}
	a, b := read(before), read(after)
	if len(a) == 0 || len(a) != len(b) {
		return fmt.Errorf("the number of partitions changed from %d to %d", len(a), len(b))
	}
	name := "/dev/" + disk
	if c := disk[len(disk)-1]; c >= '0' && c <= '9' {
		name += "p"
	}
	name += strconv.Itoa(number)
	for p, x := range a {
		y := b[p]
		for k, v := range x {
			if k == "size" && p == name {
				was, e1 := strconv.ParseInt(v, 10, 64)
				now, e2 := strconv.ParseInt(y[k], 10, 64)
				if e1 != nil || e2 != nil || now <= was {
					return fmt.Errorf("%s would not be larger: %s and %s", p, v, y[k])
				}
				continue
			}
			if y[k] != v {
				return fmt.Errorf("%s of %s changed from %q to %q", k, p, v, y[k])
			}
		}
	}
	if _, ok := a[name]; !ok {
		return fmt.Errorf("%s is missing", name)
	}
	return nil
}
