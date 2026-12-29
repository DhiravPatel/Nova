package meter

import (
	"cmp"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const groupRoot = "/sys/fs/cgroup"

// file stays open and is read again from its beginning, which is the cheapest
// way to ask the kernel.
type file struct{ f *os.File }

func open(path string) file {
	f, err := os.Open(path)
	if err != nil {
		return file{}
	}
	return file{f}
}

type linux struct {
	m                               Machine
	stat, mem, load, disks, net, vm file
	pcpu, pmem, pio                 file
	buf                             []byte
	diskNames, netNames             map[string]bool
	namesAt                         time.Duration
	last                            raw
	diskNow, diskBefore             map[string]diskCount
}

type raw struct {
	clock                        time.Duration
	cpu                          cpuTimes
	pcpu, pmem, pmemF, pio, pioF uint64
	in, out                      uint64
	kills                        uint64
}

// New opens the interfaces of the kernel.
func New() (Source, error) {
	l := &linux{stat: open("/proc/stat"), mem: open("/proc/meminfo"), load: open("/proc/loadavg"), disks: open("/proc/diskstats"),
		net: open("/proc/net/dev"), vm: open("/proc/vmstat"), pcpu: open("/proc/pressure/cpu"), pmem: open("/proc/pressure/memory"),
		pio: open("/proc/pressure/io"), buf: make([]byte, 32<<10), diskNow: map[string]diskCount{}, diskBefore: map[string]diskCount{}}
	b, err := l.read(l.stat)
	if err != nil {
		l.Close()
		return nil, err
	}
	for ; len(b) > 0; _, b = line(b) {
		if len(b) > 3 && string(b[:3]) == "cpu" && b[3] != ' ' {
			l.m.Cores++
		}
	}
	b, err = l.read(l.mem)
	if err != nil {
		l.Close()
		return nil, err
	}
	m := parseMem(b)
	l.m.Memory, l.m.Swap = m.total, m.swapTotal
	id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	l.m.Boot = strings.TrimSpace(string(id))
	l.m.Pressure = l.pmem.f != nil
	_, err = os.Stat(groupRoot + "/cgroup.controllers")
	l.m.Groups = err == nil
	return l, nil
}

func (l *linux) Machine() Machine { return l.m }

func (l *linux) Close() {
	for _, f := range []file{l.stat, l.mem, l.load, l.disks, l.net, l.vm, l.pcpu, l.pmem, l.pio} {
		if f.f != nil {
			f.f.Close()
		}
	}
}

func (l *linux) read(f file) ([]byte, error) {
	if f.f == nil {
		return nil, fs.ErrNotExist
	}
	n := 0
	for {
		m, err := f.f.ReadAt(l.buf[n:], int64(n))
		n += m
		if m == 0 || err != nil {
			if n == 0 && err != nil {
				return nil, err
			}
			return l.buf[:n], nil
		}
		if n == len(l.buf) {
			l.buf = append(l.buf, make([]byte, len(l.buf))...)
		}
	}
}

// Clock counts sleep as well and never jumps.
func (l *linux) Clock() time.Duration {
	var t unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &t)
	return time.Duration(t.Nano())
}

func (l *linux) names() {
	l.diskNames, l.netNames = map[string]bool{}, map[string]bool{}
	list, _ := os.ReadDir("/sys/block")
	for _, e := range list {
		n := e.Name()
		// Combined devices would count everything twice.
		if !strings.HasPrefix(n, "loop") && !strings.HasPrefix(n, "ram") && !strings.HasPrefix(n, "zram") && !strings.HasPrefix(n, "dm-") && !strings.HasPrefix(n, "md") {
			l.diskNames[n] = true
		}
	}
	list, _ = os.ReadDir("/sys/class/net")
	for _, e := range list {
		if _, err := os.Stat("/sys/class/net/" + e.Name() + "/device"); err == nil {
			l.netNames[e.Name()] = true
		}
	}
	if len(l.netNames) == 0 { // a machine inside a container has no devices
		for _, e := range list {
			n := e.Name()
			if n != "lo" && !strings.HasPrefix(n, "veth") && !strings.HasPrefix(n, "br-") && !strings.HasPrefix(n, "docker") && !strings.HasPrefix(n, "virbr") {
				l.netNames[n] = true
			}
		}
	}
}

func (l *linux) Read() (Sample, error) {
	now := raw{clock: l.Clock()}
	if l.diskNames == nil || now.clock-l.namesAt > time.Minute {
		l.names()
		l.namesAt = now.clock
	}
	s := Sample{At: time.Now(), Clock: now.clock, Values: make([]float64, len(Fixed))}
	for i := range s.Values {
		s.Values[i] = math.NaN()
	}
	set := func(name string, v float64) { s.Values[slices.Index(Fixed, name)] = v }

	b, err := l.read(l.stat)
	if err != nil {
		return s, err
	}
	now.cpu = parseStat(b)
	if b, err = l.read(l.mem); err != nil {
		return s, err
	}
	m := parseMem(b)
	l.m.Memory, l.m.Swap = m.total, m.swapTotal
	set(MemUsed, float64(m.used()))
	set(MemCache, float64(m.cache()))
	set(SwapUsed, float64(m.swapTotal-min(m.swapFree, m.swapTotal)))
	if b, err = l.read(l.load); err == nil {
		set(Load, parseUptime(b).Seconds()) // the same form: a number first
	}
	if b, err = l.read(l.pcpu); err == nil {
		now.pcpu, _ = parsePressure(b)
	}
	if b, err = l.read(l.pmem); err == nil {
		now.pmem, now.pmemF = parsePressure(b)
	}
	if b, err = l.read(l.pio); err == nil {
		now.pio, now.pioF = parsePressure(b)
	}
	if b, err = l.read(l.disks); err == nil {
		parseDisks(b, l.diskNames, l.diskNow)
	}
	if b, err = l.read(l.net); err == nil {
		now.in, now.out = parseNet(b, l.netNames)
	}
	if b, err = l.read(l.vm); err == nil {
		now.kills = parseKills(b)
	}

	old := l.last
	l.last = now
	if old.clock > 0 {
		s.Span = now.clock - old.clock
		total := now.cpu.total - min(old.cpu.total, now.cpu.total)
		if idle := share(now.cpu.idle+now.cpu.wait, old.cpu.idle+old.cpu.wait, total); !math.IsNaN(idle) {
			set(CPU, 100-idle)
		}
		set(CPUWait, share(now.cpu.wait, old.cpu.wait, total))
		set(CPUSteal, share(now.cpu.steal, old.cpu.steal, total))
		if l.m.Pressure {
			us := uint64(s.Span.Microseconds())
			set(PressCPU, share(now.pcpu, old.pcpu, us))
			set(PressMem, share(now.pmem, old.pmem, us))
			set(PressMemF, share(now.pmemF, old.pmemF, us))
			set(PressIO, share(now.pio, old.pio, us))
			set(PressIOF, share(now.pioF, old.pioF, us))
		}
		var r, w, busy float64
		for n, d := range l.diskNow {
			if o, ok := l.diskBefore[n]; ok && d.read >= o.read && d.write >= o.write {
				r += rate(d.read, o.read, s.Span)
				w += rate(d.write, o.write, s.Span)
				busy = max(busy, min(100, float64(d.busy-min(o.busy, d.busy))/float64(s.Span.Milliseconds()+1)*100))
			}
		}
		set(DiskRead, r)
		set(DiskWrite, w)
		set(DiskBusy, busy)
		set(NetIn, rate(now.in, old.in, s.Span))
		set(NetOut, rate(now.out, old.out, s.Span))
		s.Kills = now.kills - min(old.kills, now.kills)
	}
	l.diskNow, l.diskBefore = l.diskBefore, l.diskNow
	return s, nil
}

func (l *linux) FileSystems() ([]FileSystem, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	out := []FileSystem{}
	for _, m := range parseMounts(b) {
		var st unix.Statfs_t
		if unix.Statfs(m.point, &st) != nil || st.Blocks == 0 {
			continue
		}
		size := uint64(st.Frsize)
		if size == 0 {
			size = uint64(st.Bsize)
		}
		f := FileSystem{Device: m.source, Mount: m.point, Type: m.kind, Total: st.Blocks * size, Used: (st.Blocks - st.Bfree) * size,
			Free: st.Bavail * size, Files: st.Files, FilesFree: st.Ffree, ReadOnly: m.ro}
		f.NoFileInfo = f.Files == 0 || m.kind == "btrfs"
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b FileSystem) int { return cmp.Compare(a.Mount, b.Mount) })
	return out, nil
}

// Groups reads the groups that stand for something people know: services,
// containers and sessions. It looks into slices, and into the personal
// service managers, but not into the inner groups of a service.
func (l *linux) Groups() ([]Group, error) {
	if !l.m.Groups {
		return nil, nil
	}
	var out []Group
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		list, err := os.ReadDir(groupRoot + rel)
		if err != nil || depth > 8 {
			return
		}
		for _, e := range list {
			if !e.IsDir() {
				continue
			}
			p := rel + "/" + e.Name()
			if Inner(p) {
				walk(p, depth+1)
				continue
			}
			g := Group{Path: p}
			b, err := os.ReadFile(filepath.Join(groupRoot, p, "cpu.stat"))
			if err != nil {
				continue // it has just gone
			}
			g.CPU = time.Duration(parseKey(b, "usage_usec")) * time.Microsecond
			if b, err = os.ReadFile(filepath.Join(groupRoot, p, "memory.current")); err == nil {
				g.Memory = number(b)
			}
			if b, err = os.ReadFile(filepath.Join(groupRoot, p, "memory.stat")); err == nil {
				g.Memory -= min(g.Memory, parseKey(b, "inactive_file")+parseKey(b, "active_file"))
			}
			if b, err = os.ReadFile(filepath.Join(groupRoot, p, "io.stat")); err == nil {
				g.Read, g.Write = parseIO(b)
			}
			if b, err = os.ReadFile(filepath.Join(groupRoot, p, "memory.events")); err == nil {
				g.Kills = parseKey(b, "oom_kill")
			}
			out = append(out, g)
		}
	}
	walk("", 0)
	return out, nil
}

// Inner tells whether a group only holds other groups.
func Inner(path string) bool {
	n := path[strings.LastIndexByte(path, '/')+1:]
	return strings.HasSuffix(n, ".slice") || strings.HasPrefix(n, "user@") || n == "docker" || n == "podman" || n == "libpod" || n == "machine"
}
