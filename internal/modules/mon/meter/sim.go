package meter

import (
	"math"
	"os"
	"strconv"
	"sync"
	"time"
)

// Sim is an invented machine whose values follow only from its clock. It is
// for tests and for `nova dev` on computers without a Linux kernel, and is
// marked as simulated everywhere.
type Sim struct {
	mu    sync.Mutex
	now   func() time.Time
	start time.Time
	last  time.Duration
	kills uint64
	boot  string

	// Force replaces single values, for tests.
	Force map[string]float64
	Disks []FileSystem
	Units []Group
	Load  bool // the units use much
	Nets  []Card
	Mem   *Memory
	Hard  Hardware
}

const gib = 1 << 30

// NewSim begins at the time of now, which may be nil.
func NewSim(now func() time.Time) *Sim {
	if now == nil {
		now = time.Now
	}
	t := now()
	return &Sim{now: now, start: t.Add(-time.Hour), boot: "sim-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(t.UnixNano(), 36), Force: map[string]float64{}, Disks: []FileSystem{
		{Device: "/dev/sim1", Mount: "/", Type: "ext4", Total: 40 * gib, Used: 17 * gib, Free: 21 * gib, Files: 2_600_000, FilesFree: 2_200_000},
		{Device: "/dev/sim2", Mount: "/srv", Type: "xfs", Total: 100 * gib, Used: 61 * gib, Free: 39 * gib, Files: 52_000_000, FilesFree: 51_000_000}}}
}

func (s *Sim) Machine() Machine {
	return Machine{Cores: 2, Memory: 4 * gib, Swap: 1 * gib, Boot: s.boot, Pressure: true, Groups: true, Simulated: true}
}
func (s *Sim) Close()               {}
func (s *Sim) Clock() time.Duration { return s.now().Sub(s.start) }

// Set forces a value, as a test needs it.
func (s *Sim) Set(name string, v float64) { s.mu.Lock(); s.Force[name] = v; s.mu.Unlock() }
func (s *Sim) Kill()                      { s.mu.Lock(); s.kills++; s.mu.Unlock() }
func (s *Sim) SetDisks(d ...FileSystem)   { s.mu.Lock(); s.Disks = d; s.mu.Unlock() }

func (s *Sim) Read() (Sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.now()
	c := at.Sub(s.start)
	t := float64(at.UnixMilli()) / 1000
	w := func(period, phase float64) float64 { return (math.Sin(t/period*2*math.Pi+phase) + 1) / 2 }
	peak := math.Pow(w(610, 0), 12)
	v := map[string]float64{
		CPU: 6 + 14*w(300, 0) + 5*w(17, 1) + 55*peak, CPUWait: 1 + 2*w(70, 2), CPUSteal: 0.2 * w(40, 0), Load: 0.3 + 1.6*w(300, 0),
		MemUsed: 1.35*gib + 0.35*gib*w(1800, 0), MemCache: 1.6 * gib, SwapUsed: 0.05 * gib,
		PressCPU: 2*w(300, 0) + 14*peak, PressMem: 0.1 * w(500, 0), PressMemF: 0, PressIO: 1.5 * w(200, 0), PressIOF: 0.4 * w(200, 0),
		DiskRead: 2e5 * w(90, 0), DiskWrite: 9e5*w(60, 1) + 2e7*peak, DiskBusy: 3 + 6*w(60, 1), NetIn: 4e4 + 3e5*w(120, 2), NetOut: 9e4 + 1.4e6*w(120, 2),
		DiskOps: 20 + 300*w(60, 1), DiskWait: 0.6 + 0.8*w(60, 1),
	}
	out := Sample{At: at, Clock: c, Values: make([]float64, len(Fixed)), Kills: s.kills}
	s.kills = 0
	if s.last > 0 {
		out.Span = c - s.last
	}
	s.last = c
	for i, n := range Fixed {
		out.Values[i] = v[n]
		if f, ok := s.Force[n]; ok {
			out.Values[i] = f
		}
	}
	if out.Span > 0 {
		g := func(n string) float64 { return out.Get(n) }
		out.Disks = []Disk{{Name: "sim1", Kind: "virtual", Size: 140 * gib, Read: g(DiskRead), Write: g(DiskWrite), Reads: g(DiskOps) / 4, Saves: g(DiskOps) * 3 / 4, Wait: g(DiskWait), Queue: g(DiskBusy) / 100, Busy: g(DiskBusy)}}
	}
	return out, nil
}

func (s *Sim) Killed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.kills > 0 }

func (s *Sim) Hardware() Hardware { s.mu.Lock(); defer s.mu.Unlock(); return s.Hard }

func (s *Sim) Memory() (Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Mem != nil {
		return *s.Mem, nil
	}
	return Memory{Total: 4 * gib, Available: 2500 << 20, Used: 1500 << 20, Cache: 1640 << 20, Free: 956 << 20, Kernel: 150 << 20, Shared: 50 << 20, SwapTotal: gib, SwapUsed: 50 << 20}, nil
}

func (s *Sim) Cards() ([]Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Nets != nil {
		return append([]Card{}, s.Nets...), nil
	}
	t := uint64(s.now().Sub(s.start).Seconds())
	return []Card{{Name: "lo", Kind: Inside, In: t * 9000, Out: t * 9000}, {Name: "eth0", Kind: Internet, In: t * 190_000, Out: t * 790_000}}, nil
}

func (s *Sim) FileSystems() ([]FileSystem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]FileSystem{}, s.Disks...), nil
}

func (s *Sim) Groups() ([]Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Units != nil {
		return append([]Group{}, s.Units...), nil
	}
	c := s.now().Sub(s.start)
	return []Group{
		{Path: "/system.slice/nginx.service", CPU: c / 50, Memory: 24 << 20},
		{Path: "/system.slice/postgresql.service", CPU: c / 12, Memory: 380 << 20, Read: uint64(c.Seconds()) * 50_000, Write: uint64(c.Seconds()) * 200_000},
		{Path: "/system.slice/ssh.service", CPU: c / 5000, Memory: 6 << 20},
	}, nil
}
