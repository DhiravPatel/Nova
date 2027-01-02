package sto

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const (
	blkid  = "/usr/sbin/blkid"
	sfdisk = "/usr/sbin/sfdisk"
	partx  = "/usr/bin/partx"
	mountP = "/usr/bin/mount"
	umount = "/usr/bin/umount"
	findmn = "/usr/bin/findmnt"
)

func failed(msg, next string, err error) error {
	return fault.New(500, "STO-FAILED", msg, next).WithDetail(err.Error())
}

func (h *helper) format(c *ops.Call, in stoapi.FormatIn) (*stoapi.Mounted, error) {
	if !h.root {
		return nil, fault.Unsupported("Work on disks")
	}
	if err := checkPlace(in.Place); err != nil {
		return nil, err
	}
	if !slices.Contains(h.kinds(), in.Kind) {
		return nil, fault.Invalid("kind", "This file system cannot be created here.")
	}
	uid, gid := 0, 0
	if in.Account != "" {
		a, why, err := accounts.Here().Usable(in.Account)
		if err != nil || why != "" {
			return nil, fault.Invalid("account", "This account cannot own the folder.")
		}
		uid, gid = a.UID, a.GID
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// The place is looked at first, so that a mistake there costs nothing.
	if _, err := h.place(in.Place, false); err != nil {
		return nil, err
	}
	id := newUUID()
	tab, err := h.table()
	if err != nil {
		return nil, err
	}
	if _, _, err := withDisk(tab, id, string(in.Place), in.Kind, false); err != nil {
		return nil, err
	}
	bs, err := h.devices(c)
	if err != nil {
		return nil, err
	}
	b, err := canFormat(bs, in)
	if err != nil {
		return nil, err
	}
	dev := "/dev/" + b.Name
	pin, err := hold(b)
	if err != nil {
		return nil, err
	}
	defer pin.Close()
	argv := map[string][]string{
		"ext4":  {"/usr/sbin/mkfs.ext4", "-q", "-U", id, dev},
		"xfs":   {"/usr/sbin/mkfs.xfs", "-q", "-m", "uuid=" + id, dev},
		"btrfs": {"/usr/sbin/mkfs.btrfs", "-q", "-U", id, dev},
	}[in.Kind]
	// Once more, directly before: nothing may have changed in between.
	if text("/sys/class/block", b.Name, "diskseq") != b.Seq || !blank(dev, b.Size) {
		return nil, notEmpty(b)
	}
	c.Log.Info("file system created", "device", b.Name, "size", b.Size, "kind", in.Kind, "person", c.Claims.Person)
	if said, err := h.run(c, 10*time.Minute, "", argv...); err != nil {
		return nil, failed("The file system could not be created.", "The disk holds no data. Look at its health and try again.", errors.Join(err, errors.New(said)))
	}
	out := &stoapi.Mounted{Device: b.Name, Size: b.Size, Kind: in.Kind, UUID: id, Place: in.Place}
	return out, h.attach(c, out, b.Dev, false, uid, gid)
}

// hold opens exactly the device that was judged. While it is open, neither its
// name nor its number can be given to another one.
func hold(b *stoapi.Block) (*os.File, error) {
	gone := fault.New(409, "STO-CHANGED", "This disk is not in the state that was shown.", "Look at it again before you decide.")
	f, err := os.OpenFile("/dev/"+b.Name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, gone.WithDetail(err.Error())
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFBLK ||
		fmt.Sprintf("%d:%d", unix.Major(uint64(st.Rdev)), unix.Minor(uint64(st.Rdev))) != b.Dev || //nolint:unconvert // differs between processors
		number("/sys/class/block", b.Name, "size")*sector != b.Size {
		f.Close()
		return nil, gone
	}
	return f, nil
}

func (h *helper) mount(c *ops.Call, in stoapi.MountIn) (*stoapi.Mounted, error) {
	if !h.root {
		return nil, fault.Unsupported("Work on disks")
	}
	if err := checkPlace(in.Place); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.place(in.Place, false); err != nil {
		return nil, err
	}
	bs, err := h.devices(c)
	if err != nil {
		return nil, err
	}
	b, err := canMount(bs, in)
	if err != nil {
		return nil, err
	}
	out := &stoapi.Mounted{Device: b.Name, Size: b.Size, Kind: b.Content, UUID: b.UUID, Place: in.Place}
	return out, h.attach(c, out, b.Dev, true, 0, 0)
}

// place opens the folder that will hold a disk. Every folder on the way
// belongs to root and nobody else may write in it, so nobody can exchange one
// while this goes on. make creates what is missing.
func (h *helper) place(p safefs.Name, create bool) (made []safefs.Name, err error) {
	root, err := safefs.Open("/")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	d, at := root, safefs.Name("/")
	for part := range strings.SplitSeq(strings.TrimPrefix(string(p), "/"), "/") {
		n := safefs.Name(part)
		st, err := d.Lstat(n)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return nil, nil
			}
			if err = d.Mkdir(n, 0o755); err == nil {
				made = append(made, at.Join(n))
			}
		} else if err == nil && st.Kind != safefs.Folder {
			return made, fault.Invalid("place", "There is something that is not a folder on the way to this place.")
		}
		if err != nil {
			return made, safefs.Fault(err, n)
		}
		next, err := d.Sub(n, false)
		if d != root {
			d.Close()
		}
		if err != nil {
			return made, safefs.Fault(err, n)
		}
		d, at = next, at.Join(n)
		if len(made) > 0 && made[len(made)-1] == at {
			if err := unix.Fchmod(d.FD(), 0o755); err != nil { // whatever the mask of the process is
				return made, err
			}
		}
		st, err = d.Stat()
		if err == nil && at != p && (st.UID != 0 || st.Mode&0o022 != 0) {
			err = fault.New(409, "STO-OPEN-PLACE", "Others than the administrator can change the folder “"+at.Display()+"”.", "Choose a place whose folders belong to root, for example below /srv.")
		}
		if err != nil {
			d.Close()
			return made, err
		}
	}
	defer d.Close()
	if t, err := disks.Table(); err == nil && slices.ContainsFunc(t, func(m disks.Mounted) bool { return string(m.At) == string(p) }) {
		return made, fault.New(409, "STO-PLACE-TAKEN", "Another disk belongs to this place already.", "Choose another folder.")
	}
	if empty, err := d.Empty(); err != nil || !empty {
		if err != nil {
			return made, err
		}
		return made, fault.New(409, "STO-PLACE-FULL", "This folder has content, which would be hidden by the disk.", "Choose a new folder, and move the content to the disk afterwards.")
	}
	return made, nil
}

func (h *helper) table() ([]byte, error) {
	b, err := os.ReadFile("/etc/fstab")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// attach mounts by the new line itself, which is its test for the next start,
// and only then the line is kept.
func (h *helper) attach(c *ops.Call, m *stoapi.Mounted, dev string, foreign bool, uid, gid int) (err error) {
	made, err := h.place(m.Place, true)
	undo := []func(){func() {
		for _, p := range slices.Backward(made) {
			_ = unix.Rmdir(string(p))
		}
	}}
	defer func() {
		if err != nil {
			for _, f := range slices.Backward(undo) {
				f()
			}
		}
	}()
	if err != nil {
		return err
	}
	ctx := context.WithoutCancel(c)
	err = h.retab(ctx, func(old []byte) (now []byte, err error) {
		now, m.Corrected, err = withDisk(old, m.UUID, string(m.Place), m.Kind, foreign)
		return now, err
	}, func(file string) error {
		at := string(m.Place)
		said, err := h.run(ctx, time.Minute, "", mountP, "--fstab", file, "--target", at)
		if err != nil {
			return failed("The disk could not be mounted.", "Its content is unchanged. Look at the message below.", errors.Join(err, errors.New(said)))
		}
		undo = append(undo, func() { _, _ = h.run(ctx, time.Minute, "", umount, at) })
		t, err := disks.Table()
		if err == nil && !slices.ContainsFunc(t, func(x disks.Mounted) bool {
			return string(x.At) == at && (x.ID == dev || base(x.Source) == m.Device)
		}) {
			err = errors.New("another device is mounted at this place")
		}
		if err == nil && uid != 0 {
			var d *safefs.Dir
			if d, err = safefs.Open(safefs.Name(at)); err == nil {
				err = unix.Fchown(d.FD(), uid, gid)
				d.Close()
			}
		}
		if err != nil {
			return failed("The disk could not be mounted.", "Look at the list of disks again.", err)
		}
		return nil
	})
	if err == nil {
		c.Log.Info("disk mounted", "device", m.Device, "place", m.Place.Display(), "person", c.Claims.Person)
	}
	return err
}

// retab changes the table of mounts: the new one is tested, try works with
// it, and then it takes the place of the old one, of which a copy stays.
func (h *helper) retab(ctx context.Context, change func([]byte) ([]byte, error), try func(file string) error) error {
	d, err := safefs.Open("/etc")
	if err != nil {
		return err
	}
	defer d.Close()
	var old []byte
	opts := safefs.WriteOptions{}
	f, st, err := d.OpenFile("fstab")
	switch {
	case err == nil:
		old, err = os.ReadFile(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
		f.Close()
		opts.IfVersion = st.Version()
	case errors.Is(err, fs.ErrNotExist):
		opts.New, opts.Mode, err = true, 0o644, nil
	}
	if err != nil {
		return err
	}
	now, err := change(old)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("/run", "nova-disks-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file, was := filepath.Join(tmp, "fstab"), filepath.Join(tmp, "before")
	if err := errors.Join(os.WriteFile(file, now, 0o600), os.WriteFile(was, old, 0o600)); err != nil {
		return err
	}
	if said, err := h.run(ctx, 30*time.Second, "", findmn, "--verify", "--tab-file", file); err != nil {
		// A table that was wrong before is not made worse.
		if _, e := h.run(ctx, 30*time.Second, "", findmn, "--verify", "--tab-file", was); e == nil || len(old) == 0 {
			return fault.Spec("STO-05-E2").WithStatus(409).WithDetail(said)
		}
	}
	if try != nil {
		if err := try(file); err != nil {
			return err
		}
	}
	if !bytes.Equal(old, now) {
		if s, err := h.open(); err == nil {
			_, err = s.WriteFile("fstab.before", bytes.NewReader(old), safefs.WriteOptions{})
			s.Close()
			if err != nil {
				return err
			}
		}
		if _, err := d.WriteFile("fstab", bytes.NewReader(now), opts); err != nil {
			return safefs.Fault(err, "fstab")
		}
		if err := h.reload(ctx); err != nil {
			h.log.Warn("systemd did not read the table of mounts again", "err", err)
		}
	}
	return nil
}

func (h *helper) unmount(c *ops.Call, in stoapi.UnmountIn) (*stoapi.Mounted, error) {
	if err := checkPlace(in.Place); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	tab, err := h.table()
	if err != nil {
		return nil, err
	}
	_, t, ok := withoutDisk(tab, string(in.Place))
	if !ok {
		return nil, fault.New(409, "STO-NOT-OURS", "NOVA did not mount this disk.", "Unmount it in a terminal.")
	}
	bs, err := h.devices(c)
	if err != nil {
		return nil, err
	}
	out := &stoapi.Mounted{Place: in.Place, Kind: t.kind, UUID: strings.TrimPrefix(t.device, "UUID=")}
	at := string(in.Place)
	ctx := context.WithoutCancel(c)
	for _, b := range bs {
		if !slices.Contains(b.Mounts, safefs.Name(at)) {
			continue
		}
		if b.System {
			return nil, systemDisk()
		}
		out.Device, out.Size = b.Name, b.Size
		if said, err := h.run(ctx, time.Minute, "", umount, at); err != nil {
			f := fault.New(409, "STO-BUSY", "Programs are working on this disk.", "Stop them first.").WithDetail(said)
			if l := users(b.Dev); len(l) > 0 {
				f.Message = "These programs are working on this disk: " + strings.Join(l, ", ") + "."
				f = f.With("programs", l)
			}
			return nil, f
		}
	}
	c.Log.Info("disk unmounted", "device", out.Device, "place", in.Place.Display(), "person", c.Claims.Person)
	return out, h.retab(ctx, func(old []byte) ([]byte, error) { now, _, _ := withoutDisk(old, string(in.Place)); return now, nil }, nil)
}

// users names programs that have something open on a disk, at most ten.
func users(dev string) []string {
	out := []string{}
	on := func(p string) bool {
		var s unix.Stat_t
		return unix.Stat(p, &s) == nil && fmt.Sprintf("%d:%d", unix.Major(uint64(s.Dev)), unix.Minor(uint64(s.Dev))) == dev
	}
	for _, pid := range names("/proc") {
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		at := "/proc/" + pid
		hit := on(at+"/cwd") || on(at+"/root") || on(at+"/exe")
		for _, fd := range names(at + "/fd") {
			hit = hit || on(at+"/fd/"+fd)
		}
		if n := text(at, "comm"); hit && n != "" && !slices.Contains(out, n) {
			if out = append(out, n); len(out) == 10 {
				break
			}
		}
	}
	return out
}

// ---- STO-06 ----------------------------------------------------------------

func toolsFor(steps []string, kind string) []string {
	out := []string{}
	if slices.Contains(steps, "partition") {
		out = append(out, sfdisk, partx)
	}
	if slices.Contains(steps, "volume") {
		out = append(out, "/usr/sbin/pvresize", "/usr/sbin/lvextend")
	}
	switch kind {
	case "ext3", "ext4":
		out = append(out, "/usr/sbin/resize2fs")
	case "xfs":
		out = append(out, "/usr/sbin/xfs_growfs")
	case "btrfs":
		out = append(out, "/usr/bin/btrfs")
	}
	return out
}

func (h *helper) grow(c *ops.Call, in stoapi.GrowIn) (*stoapi.Grown, error) {
	if !h.root {
		return nil, fault.Unsupported("Work on disks")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	bs, err := h.devices(c)
	if err != nil {
		return nil, err
	}
	b, err := canGrow(bs, in)
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(c)
	more := b.Grow.More
	if in.More > 0 {
		more = in.More / mib * mib
	}
	out := &stoapi.Grown{Device: b.Name, Place: b.Mounts[0], Steps: b.Grow.Steps, Before: total(b.Mounts[0])}
	c.Log.Info("disk enlarged", "device", b.Name, "more", more, "steps", b.Grow.Steps, "person", c.Claims.Person)
	part := b
	if b.Kind == "volume" {
		part = find(bs, b.Below[0])
	}
	for _, s := range b.Grow.Steps {
		switch s {
		case "partition":
			by := more
			if in.More == 0 {
				by = 0
			}
			err = h.growPartition(ctx, part, by)
		case "volume":
			if said, e := h.run(ctx, 2*time.Minute, "", "/usr/sbin/pvresize", "/dev/"+part.Name); e != nil {
				err = failed("The volume manager did not take the new space.", "Your data is unchanged.", errors.Join(e, errors.New(said)))
				break
			}
			how := []string{"--extents", "+100%FREE"}
			if in.More > 0 {
				how = []string{"--size", fmt.Sprintf("+%dM", max(1, more/mib-8))} // whole pieces of the volume group
			}
			if said, e := h.run(ctx, 2*time.Minute, "", append(append([]string{"/usr/sbin/lvextend"}, how...), "/dev/mapper/"+b.Title)...); e != nil {
				err = failed("The volume could not be enlarged.", "Your data is unchanged.", errors.Join(e, errors.New(said)))
			}
		case "filesystem":
			argv := map[string][]string{
				"ext3": {"/usr/sbin/resize2fs", "/dev/" + b.Name}, "ext4": {"/usr/sbin/resize2fs", "/dev/" + b.Name},
				"xfs": {"/usr/sbin/xfs_growfs", string(b.Mounts[0])}, "btrfs": {"/usr/bin/btrfs", "filesystem", "resize", "max", string(b.Mounts[0])},
			}[b.Content]
			if said, e := h.run(ctx, 10*time.Minute, "", argv...); e != nil {
				err = failed("The file system did not take the new space.", "Your data is unchanged. Try this step again.", errors.Join(e, errors.New(said)))
			}
		}
		if err != nil {
			return nil, err
		}
	}
	out.After = total(b.Mounts[0])
	if out.After <= out.Before {
		return nil, failed("The disk is not larger than before.", "Look at it again.", errors.New("the file system kept its size"))
	}
	return out, nil
}

func total(p safefs.Name) int64 {
	var s unix.Statfs_t
	if unix.Statfs(string(p), &s) != nil {
		return 0
	}
	return int64(s.Blocks) * int64(s.Frsize)
}

// growPartition moves the end of one partition to the back. Everything else
// in the table is compared before and after, and the old table comes back if
// anything else differs.
func (h *helper) growPartition(ctx context.Context, p *stoapi.Block, more int64) error {
	dev, n := "/dev/"+p.Parent, strconv.Itoa(p.Number)
	dump := func() (string, error) { return h.run(ctx, 30*time.Second, "", sfdisk, "--dump", dev) }
	before, err := dump()
	if err != nil {
		return failed("The table of partitions could not be read.", "Nothing was changed.", err)
	}
	if d, err := h.open(); err == nil {
		_, err = d.WriteFile("partitions.before", strings.NewReader(before), safefs.WriteOptions{})
		d.Close()
		if err != nil {
			return err
		}
	}
	size := "+"
	if more > 0 {
		size = strconv.FormatInt((p.Size+more)/sector, 10)
	}
	said, err := h.run(ctx, time.Minute, ","+size+"\n", sfdisk, "--no-reread", "--no-tell-kernel", "--force", "-N", n, dev)
	after, e := dump()
	if err == nil {
		err = e
	}
	if err == nil {
		err = onlyLonger(before, after, dev, p.Number, p.Parent)
	}
	if err != nil {
		if after != before {
			_, back := h.run(ctx, time.Minute, before+"\n", sfdisk, "--no-reread", "--no-tell-kernel", "--force", dev)
			err = errors.Join(err, back)
		}
		return failed("The partition could not be enlarged.", "The old table of partitions is in place. Your data is unchanged.", errors.Join(err, errors.New(said)))
	}
	if said, err := h.run(ctx, time.Minute, "", partx, "--update", "--nr", n, dev); err != nil {
		return failed("Linux does not use the new size of the partition yet.", "Restart the server, and then enlarge the disk once more.", errors.Join(err, errors.New(said)))
	}
	if now := number("/sys/class/block", p.Name, "size") * sector; now <= p.Size {
		return failed("Linux does not use the new size of the partition yet.", "Restart the server, and then enlarge the disk once more.", errors.New("the kernel kept the size"))
	}
	return nil
}

// ---- STO-08 ----------------------------------------------------------------

var swapNames = []safefs.Name{"swap-a", "swap-b"}

const sysctlFile = "/etc/sysctl.d/60-nova-swap.conf"

func (h *helper) swapPath(i int) string { return string(h.dir.Join(swapNames[i])) }

// setSwap creates, resizes or removes NOVA's own file. Where the disk has room
// for both, the new one is in use before the old one goes.
func (h *helper) setSwap(c *ops.Call, in stoapi.SwapIn) (*stoapi.Swap, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.swap()
	if !s.Possible {
		return nil, fault.New(409, "STO-NO-SWAP", "This file system cannot hold swap space.", "Ordinary disks with ext4, xfs or btrfs can.")
	}
	if err := checkSwap(s, in); err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(c)
	d, err := h.open()
	if err != nil {
		return nil, err
	}
	defer d.Close()
	old, now := -1, 0
	for i, n := range swapNames {
		if _, err := d.Lstat(n); err == nil {
			old, now = i, 1-i
		}
	}
	drop := func(i int) error {
		if slices.Contains(active(), h.swapPath(i)) {
			if said, err := h.run(ctx, 10*time.Minute, "", "/usr/sbin/swapoff", h.swapPath(i)); err != nil {
				return fault.New(409, "STO-SWAP-NEEDED", "The swap space could not be switched off.", "End a large program first, or wait until less is used.").WithDetail(errors.Join(err, errors.New(said)).Error())
			}
		}
		if err := d.Unlink(swapNames[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	c.Log.Info("swap changed", "size", in.Size, "before", s.Own, "rare", in.Rare, "person", c.Claims.Person)
	file := ""
	switch {
	case in.Size == s.Own && old >= 0:
		file = h.swapPath(old)
		if !slices.Contains(active(), file) {
			err = h.swapOn(ctx, file)
		}
	case in.Size == 0:
		if err = emptied(s); err == nil && old >= 0 {
			err = drop(old)
		}
	default:
		together := old < 0 || in.Size <= swapRoom(s.Free*10, s.Free, 0)
		if !together || (old >= 0 && in.Size < s.Own) {
			if err = emptied(s); err != nil {
				return nil, err
			}
		}
		if !together {
			if err = drop(old); err != nil {
				return nil, err
			}
		}
		file = h.swapPath(now)
		if err = h.makeSwap(ctx, d, swapNames[now], in.Size); err == nil {
			if err = h.swapOn(ctx, file); err != nil {
				_ = d.Unlink(swapNames[now])
			}
		}
		switch {
		case err != nil && !together: // the old size comes back
			if e := h.makeSwap(ctx, d, swapNames[old], s.Own); e == nil {
				_ = h.swapOn(ctx, h.swapPath(old))
			}
		case err == nil && together && old >= 0:
			err = drop(old)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := h.retab(ctx, func(t []byte) ([]byte, error) {
		for i := range swapNames {
			t = withSwap(t, h.swapPath(i), false)
		}
		if file != "" {
			t = withSwap(t, file, true)
		}
		return t, nil
	}, nil); err != nil {
		return nil, err
	}
	if err := h.eager(in.Size > 0 && in.Rare); err != nil {
		return nil, err
	}
	s = h.swap()
	return &s, nil
}

func active() []string {
	out := []string{}
	for l := range strings.Lines(text("/proc/swaps")) {
		out = append(out, unfold(strings.Fields(l)[0]))
	}
	return out
}

func (h *helper) makeSwap(ctx context.Context, d *safefs.Dir, n safefs.Name, size int64) error {
	_ = d.Unlink(n)
	f, err := d.Create(n, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if x, e := disks.Of(d.FD()); e == nil && x.Type == "btrfs" {
		// Swap files must not be copied on write there.
		const noCow = 0x00800000
		err = unix.IoctlSetPointerInt(int(f.Fd()), unix.FS_IOC_SETFLAGS, noCow)
	}
	if err == nil {
		err = unix.Fchown(int(f.Fd()), 0, 0)
	}
	if err == nil {
		err = fill(ctx, f, size)
	}
	if err == nil { // the space can be taken without the file looking longer
		err = f.Truncate(size)
	}
	if err == nil {
		var said string
		if said, err = h.run(ctx, time.Minute, "", "/usr/sbin/mkswap", string(h.dir.Join(n))); err != nil {
			err = errors.Join(err, errors.New(said))
		}
	}
	if err != nil {
		_ = d.Unlink(n)
		return failed("The swap file could not be created.", "Nothing else was changed.", err)
	}
	return nil
}

func (h *helper) swapOn(ctx context.Context, file string) error {
	if said, err := h.run(ctx, time.Minute, "", "/usr/sbin/swapon", file); err != nil {
		return failed("The swap space could not be switched on.", "Nothing else was changed.", errors.Join(err, errors.New(said)))
	}
	return nil
}

// eager tells the kernel how early it may use swap: 10 keeps it for
// emergencies. Without NOVA's file the usual setting is back.
func (h *helper) eager(rare bool) error {
	p := sysctlFile
	d, err := safefs.Open(safefs.Name(filepath.Dir(p)))
	if err != nil {
		return err
	}
	defer d.Close()
	n := safefs.Name(filepath.Base(p))
	value := "60"
	if rare {
		value = "10"
		_, err = d.WriteFile(n, strings.NewReader("# Written by NOVA: swap space only in an emergency.\nvm.swappiness = 10\n"), safefs.WriteOptions{})
		if err == nil {
			err = d.Chmod(n, 0o644)
		}
	} else if err = d.Unlink(n); errors.Is(err, fs.ErrNotExist) {
		return nil // it was never changed
	}
	if err != nil {
		return err
	}
	return h.tune(value)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
