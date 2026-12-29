// Package disks reads facts about disks, partitions and mounts from the
// kernel: /proc, /sys and statfs. It never runs a program and never reads
// text that was written for people. The Privileged Helper, the Session Worker
// and Core use it.
package disks

import (
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Health struct {
	State  string `json:"state"` // good, errors, readOnly, unknown
	Errors int64  `json:"errors"`
}

// Disk is a mounted file system.
type Disk struct {
	ID       string        `json:"id"`     // stays the same while the server runs
	Device   string        `json:"device"` // for example vda1, or the address of a share
	Label    string        `json:"label,omitempty"`
	Mount    safefs.Name   `json:"mount"`
	Also     []safefs.Name `json:"also,omitempty"` // other places of the same file system
	Type     string        `json:"type"`           // ext4, nfs4, ...
	Kind     string        `json:"kind"`           // ssd, hdd, virtual, removable, network, memory, unknown
	Model    string        `json:"model,omitempty"`
	System   bool          `json:"system"` // Linux runs from it
	ReadOnly bool          `json:"readOnly"`
	// Total = Used + Free + Reserved.
	Total    int64 `json:"total"`
	Used     int64 `json:"used"`
	Free     int64 `json:"free"`     // for ordinary accounts
	Reserved int64 `json:"reserved"` // for the administrator
	// Files can run out as well. 0 where the file system has no limit.
	Files     int64  `json:"files"`
	FilesFree int64  `json:"filesFree"`
	Silent    bool   `json:"silent,omitempty"` // a share that does not answer
	Health    Health `json:"health"`
}

// Percent of the space that is not available any more, as people see it.
func (d Disk) Percent() float64 {
	if d.Used+d.Free <= 0 {
		return 0
	}
	return float64(d.Used) * 100 / float64(d.Used+d.Free)
}

// NoMoreFiles: there is space, but no room for more files.
func (d Disk) NoMoreFiles() bool {
	return d.Files > 0 && d.FilesFree*100 < d.Files && d.Percent() < 98
}

// Part is a device without a mount.
type Part struct {
	Device string `json:"device"`
	Size   int64  `json:"size"`
	Kind   string `json:"kind"`
	Model  string `json:"model,omitempty"`
}

type mount struct {
	id, root, source, kind string
	at                     safefs.Name
	ro                     bool
}

var (
	networkTypes = []string{"nfs", "nfs4", "cifs", "smb3", "smbfs", "ceph", "glusterfs", "fuse.sshfs", "fuse.rclone", "9p", "virtiofs", "afs", "fuse.s3fs", "webdav", "fuse.glusterfs"}
	diskTypes    = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "vfat", "exfat", "ntfs", "ntfs3", "fuseblk", "jfs", "reiserfs", "bcachefs", "hfsplus", "apfs", "udf"}
)

func Network(fsType string) bool { return slices.Contains(networkTypes, fsType) }

// list turns mounts into disks: one for each file system, at its best place.
func list(mounts []mount, stat func(safefs.Name) (unix.Statfs_t, error)) []Disk {
	by := map[string]*Disk{}
	whole := map[string]bool{}
	order := []string{}
	for _, m := range mounts {
		if !Network(m.kind) && !slices.Contains(diskTypes, m.kind) {
			continue
		}
		key := m.id
		if m.kind == "btrfs" || m.kind == "zfs" {
			key = m.source // parts of one pool have their own numbers
		}
		d := by[key]
		if d == nil {
			d = &Disk{ID: key, Device: strings.TrimPrefix(m.source, "/dev/"), Mount: m.at, Type: m.kind, ReadOnly: m.ro}
			by[key], whole[key] = d, m.root == "/"
			order = append(order, key)
			continue
		}
		// The place that shows the whole file system wins, then the shorter.
		if w := m.root == "/"; (w && !whole[key]) || (w == whole[key] && len(m.at) < len(d.Mount)) {
			d.Also = append(d.Also, d.Mount)
			d.Mount, d.ReadOnly, whole[key] = m.at, m.ro, w || whole[key]
		} else {
			d.Also = append(d.Also, m.at)
		}
	}
	out := make([]Disk, 0, len(order))
	for _, k := range order {
		d := by[k]
		d.System = d.Mount == "/"
		s, err := patient(d.Mount, stat)
		if err != nil {
			d.Silent = true
		} else {
			fill(d, s)
		}
		if err == nil && d.Total == 0 {
			continue
		}
		out = append(out, *d)
	}
	slices.SortStableFunc(out, func(a, b Disk) int { return strings.Compare(string(a.Mount), string(b.Mount)) })
	return out
}

func fill(d *Disk, s unix.Statfs_t) {
	bs := blockSize(s)
	d.Total = int64(s.Blocks) * bs
	d.Free = int64(s.Bavail) * bs
	d.Used = int64(s.Blocks-s.Bfree) * bs
	d.Reserved = max(0, d.Total-d.Used-d.Free)
	d.Files, d.FilesFree = int64(s.Files), int64(s.Ffree)
}

// patient does not wait longer than two seconds for a share that is gone.
func patient(p safefs.Name, stat func(safefs.Name) (unix.Statfs_t, error)) (unix.Statfs_t, error) {
	type res struct {
		s   unix.Statfs_t
		err error
	}
	c := make(chan res, 1)
	go func() { s, err := stat(p); c <- res{s, err} }()
	select {
	case r := <-c:
		return r.s, r.err
	case <-time.After(2 * time.Second):
		return unix.Statfs_t{}, unix.ETIMEDOUT
	}
}

func statfs(p safefs.Name) (s unix.Statfs_t, err error) {
	for {
		if err = unix.Statfs(string(p), &s); err != unix.EINTR {
			return s, err
		}
	}
}

// Space is what an opened folder knows about its own disk.
type Space struct {
	Total, Used, Free int64
	Type              string
	ReadOnly          bool
}

func (s Space) Network() bool { return Network(s.Type) }

// Percent as in Disk.
func (s Space) Percent() float64 { return Disk{Used: s.Used, Free: s.Free}.Percent() }

// Of asks for the disk of an opened folder or file.
func Of(fd int) (Space, error) {
	var s unix.Statfs_t
	for {
		err := unix.Fstatfs(fd, &s)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return Space{}, err
		}
		var d Disk
		fill(&d, s)
		return Space{Total: d.Total, Used: d.Used, Free: d.Free, Type: typeOf(s), ReadOnly: readOnly(s)}, nil
	}
}
