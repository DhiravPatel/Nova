// Package meter reads the state of the machine directly from the interfaces
// of the kernel. It never reads output that was written for people and never
// starts a program.
package meter

import (
	"math"
	"time"
)

// The fixed values. The order is part of the format of the history: add at the
// end only.
const (
	CPU       = "cpu"        // percent of all cores that worked
	CPUWait   = "cpu.wait"   // percent of the time in which something waited for a disk
	CPUSteal  = "cpu.steal"  // percent taken by the host of a virtual machine
	Load      = "load"       // programs that want to run, average of one minute
	MemUsed   = "mem.used"   // bytes that cannot be given back at once
	MemCache  = "mem.cache"  // bytes used as a file store, free on demand
	SwapUsed  = "swap.used"  // bytes
	PressCPU  = "press.cpu"  // percent of the time in which a program waited for a processor
	PressMem  = "press.mem"  // the same for memory
	PressMemF = "press.memf" // percent of the time in which all programs waited for memory
	PressIO   = "press.io"   // the same for disks
	PressIOF  = "press.iof"
	DiskRead  = "disk.read"  // bytes per second
	DiskWrite = "disk.write" // bytes per second
	DiskBusy  = "disk.busy"  // percent, the busiest disk
	NetIn     = "net.in"     // bytes per second
	NetOut    = "net.out"
	DiskOps   = "disk.ops"  // reads and writes per second, all disks
	DiskWait  = "disk.wait" // milliseconds that one of them took on average
)

// Fixed lists the fixed values in the order of the history.
var Fixed = []string{CPU, CPUWait, CPUSteal, Load, MemUsed, MemCache, SwapUsed, PressCPU, PressMem, PressMemF, PressIO, PressIOF, DiskRead, DiskWrite, DiskBusy, NetIn, NetOut, DiskOps, DiskWait}

// Percentage tells which values cannot exceed 100.
func Percentage(name string) bool {
	switch name {
	case CPU, CPUWait, CPUSteal, PressCPU, PressMem, PressMemF, PressIO, PressIOF, DiskBusy:
		return true
	}
	return false
}

// FileSystem is one place with a limited space.
type FileSystem struct {
	Device     string `json:"device"`
	Mount      string `json:"mount"`
	Type       string `json:"type"`
	Total      uint64 `json:"total"`
	Used       uint64 `json:"used"`
	Free       uint64 `json:"free"` // for ordinary programs
	Files      uint64 `json:"files"`
	FilesFree  uint64 `json:"filesFree"`
	ReadOnly   bool   `json:"readOnly"`
	NoFileInfo bool   `json:"noFileInfo"` // the file system has no fixed number of files
}

// Percent is the fill level as people know it: without the part reserved for
// the administrator.
func (f FileSystem) Percent() float64 {
	if f.Used+f.Free == 0 {
		return 0
	}
	return 100 * float64(f.Used) / float64(f.Used+f.Free)
}

func (f FileSystem) FilesPercent() float64 {
	if f.NoFileInfo || f.Files == 0 {
		return 0
	}
	return 100 * float64(f.Files-f.FilesFree) / float64(f.Files)
}

// Sample is one look at the machine. A missing value is NaN, never zero.
type Sample struct {
	At     time.Time
	Clock  time.Duration // a clock that never jumps, since the start of the machine
	Span   time.Duration // time to the look before; 0 for the first one
	Values []float64     // in the order of Fixed
	Kills  uint64        // programs stopped by the system because of memory, since Span
	Disks  []Disk        // each one since Span; empty for the first look
}

// Disk is one device. Missing values are NaN.
type Disk struct {
	Name  string
	Kind  string // hdd, ssd, nvme, virtual
	Model string
	Size  uint64
	Read  float64 // bytes per second
	Write float64
	Reads float64 // operations per second
	Saves float64
	Wait  float64 // milliseconds for one operation on average
	Queue float64 // operations that waited or ran at the same time
	Busy  float64 // percent
}

// Memory tells where the memory is, in bytes. Used + Cache + Free is Total;
// Kernel is a part of Used.
type Memory struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"` // what programs can have without trouble
	Used      uint64 `json:"used"`
	Cache     uint64 `json:"cache"` // files kept at hand, given back at once
	Free      uint64 `json:"free"`
	Kernel    uint64 `json:"kernel"`
	Shared    uint64 `json:"shared"` // memory of several programs together, a part of Used
	SwapTotal uint64 `json:"swapTotal"`
	SwapUsed  uint64 `json:"swapUsed"`
}

// Kinds of network cards.
const (
	Internet = "internet" // leads out of the house; may carry private traffic too
	Private  = "private"  // a second network without a way to the internet
	Inside   = "inside"   // between programs and containers of this server
)

// Card is a network card with the bytes since the start of the machine.
type Card struct {
	Name    string
	Kind    string
	In, Out uint64
}

// Hardware is how the machine describes itself. Nothing here is a secret.
type Hardware struct {
	Vendor  string `json:"vendor"`  // Amazon EC2, QEMU, ...
	Product string `json:"product"` // at some providers the kind, such as t3.small
}

func (s Sample) Get(name string) float64 {
	for i, n := range Fixed {
		if n == name && i < len(s.Values) {
			return s.Values[i]
		}
	}
	return math.NaN()
}

// Machine holds what does not change between two looks.
type Machine struct {
	Cores     int    `json:"cores"`
	Memory    uint64 `json:"memory"`
	Swap      uint64 `json:"swap"`
	Boot      string `json:"-"` // changes with every start of the machine
	Pressure  bool   `json:"pressure"`
	Groups    bool   `json:"groups"`
	Simulated bool   `json:"simulated"`
}

// Group is the sum of a control group, as the kernel counts it. Programs that
// live too short to be seen are part of it.
type Group struct {
	Path   string
	CPU    time.Duration // total since the group exists
	Memory uint64        // without the file store
	// Limit is how much memory a container may have; 0 if nobody set one. It is
	// only read for containers.
	Limit uint64
	Read  uint64
	Write uint64
	Kills uint64
	// In and Out are the bytes on the network since the group exists. Net is
	// false if nobody counts them.
	In, Out uint64
	Net     bool
}

// Source is a machine, or an invented one for tests and `nova dev`.
type Source interface {
	Machine() Machine
	// Read must be called by one goroutine.
	Read() (Sample, error)
	FileSystems() ([]FileSystem, error)
	Groups() ([]Group, error)
	Memory() (Memory, error)
	Cards() ([]Card, error)
	Hardware() Hardware
	// Killed tells whether a program was stopped because of memory since the
	// last Read. It costs next to nothing.
	Killed() bool
	Clock() time.Duration
	Close()
}

func rate(now, before uint64, span time.Duration) float64 {
	if now < before || span <= 0 {
		return math.NaN() // the counter began again
	}
	return float64(now-before) / span.Seconds()
}

func share(now, before, total uint64) float64 {
	if now < before || total == 0 {
		return math.NaN()
	}
	return min(100, 100*float64(now-before)/float64(total))
}
