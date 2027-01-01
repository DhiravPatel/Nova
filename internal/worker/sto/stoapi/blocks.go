package stoapi

// Operations of the Privileged Helper for devices (chapter 3.5, Disks).
const (
	OpDevices = "sto.devices" // read partitions, mounts and content
	OpFormat  = "sto.format"  // create a file system on an empty device, and mount it for good
	OpMount   = "sto.mount"   // mount a file system that exists, for good
	OpUnmount = "sto.unmount" // never the system disk
	OpGrow    = "sto.grow"    // enlarge a partition and its file system
	OpSwap    = "sto.swap"    // create, enlarge or remove NOVA's own swap file
)

// Block is a disk, a partition or a volume as the kernel sees it now.
type Block struct {
	Name   string `json:"name"`             // vdc1, dm-0
	Title  string `json:"title,omitempty"`  // name of a volume
	Kind   string `json:"kind"`             // disk, part, volume, other
	Parent string `json:"parent,omitempty"` // device below
	Size   int64  `json:"size"`
	Start  int64  `json:"-"`
	Number int    `json:"-"` // of a partition
	Media  string `json:"media"`
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	// Content: empty, a kind of file system, partitions, swap, lvm, raid,
	// crypt, cluster, unknown. "used" where it was not looked at because a
	// program works with it.
	Content string `json:"content"`
	UUID    string `json:"uuid,omitempty"`
	Label   string `json:"label,omitempty"`
	Mounts  []Name `json:"mounts"`
	// System: Linux runs from this disk.
	System   bool `json:"system,omitempty"`
	ReadOnly bool `json:"readOnly,omitempty"`
	// Remote: it comes over a storage network, where other servers may use it.
	Remote bool `json:"remote,omitempty"`
	// Ours: NOVA wrote the entry for the start.
	Ours bool `json:"ours,omitempty"`
	// Mark changes when the device is another one or has other content.
	Mark string `json:"mark"`
	Grow *Grow  `json:"grow,omitempty"`

	Dev   string   `json:"-"` // 254:0
	Seq   string   `json:"-"`
	Below []string `json:"-"`
	Above []string `json:"-"`
	Table string   `json:"-"` // gpt, dos
	// FS is the size of the file system itself, or 0.
	FS int64 `json:"-"`
}

// Grow is the space that a file system could use and does not.
type Grow struct {
	More  int64    `json:"more"`
	Steps []string `json:"steps"` // partition, volume, filesystem
	// Way is what lies behind the partition (STO-06-E1).
	Way     string `json:"way,omitempty"`
	WayKind string `json:"wayKind,omitempty"`
	// Why it cannot be done here: extended, tool:<name>, raid, crypt, filesystem, limit
	Why string `json:"why,omitempty"`
}

type DevicesIn struct {
	// Again asks the devices for their size once more, for a disk that was
	// enlarged at the provider.
	Again bool `json:"again,omitempty"`
}

type Devices struct {
	Blocks []Block  `json:"blocks"`
	Kinds  []string `json:"kinds"` // file systems that can be created, the usual one first
	Swap   Swap     `json:"swap"`
}

type FormatIn struct {
	Device string `json:"device"`
	Size   int64  `json:"size"`
	Mark   string `json:"mark"`
	Kind   string `json:"kind"`
	Place  Name   `json:"place"`
	// Account owns the new folder; empty is root.
	Account string `json:"account,omitempty"`
}

type MountIn struct {
	Device string `json:"device"`
	Size   int64  `json:"size"`
	Mark   string `json:"mark"`
	Place  Name   `json:"place"`
}

type Mounted struct {
	Device string `json:"device"`
	Size   int64  `json:"size"`
	Kind   string `json:"kind"`
	UUID   string `json:"uuid"`
	Place  Name   `json:"place"`
	// Corrected: an older entry would have kept the server from starting
	// without this disk (STO-05-E2), and was changed.
	Corrected bool `json:"corrected,omitempty"`
}

type UnmountIn struct {
	Place Name `json:"place"`
}

type GrowIn struct {
	Device string `json:"device"` // that holds the file system
	Mark   string `json:"mark"`
	// More bytes than now; 0 is everything.
	More int64 `json:"more,omitempty"`
}

type Grown struct {
	Device string   `json:"device"`
	Before int64    `json:"before"`
	After  int64    `json:"after"`
	Place  Name     `json:"place"`
	Steps  []string `json:"steps"`
}

// Swap is what the server has and what NOVA's own file is.
type Swap struct {
	Possible bool   `json:"possible"`
	Why      string `json:"why,omitempty"` // filesystem
	Own      int64  `json:"own"`           // size of NOVA's file, 0: none
	Total    int64  `json:"total"`
	Used     int64  `json:"used"`
	Others   int    `json:"others"` // swap spaces that are not NOVA's
	Memory   int64  `json:"memory"`
	// Available without swapping.
	Available int64 `json:"available"`
	// Eager is the setting of the kernel, 0 to 200.
	Eager int `json:"eager"`
	// Rare: NOVA told the kernel to use it only in an emergency.
	Rare  bool   `json:"rare"`
	Free  int64  `json:"free"`  // on the disk that would hold it
	Media string `json:"media"` // of this disk
	// Most that fits while the disk keeps enough room.
	Most int64 `json:"most"`
}

type SwapIn struct {
	Size int64 `json:"size"` // 0 removes it
	Rare bool  `json:"rare"`
}
