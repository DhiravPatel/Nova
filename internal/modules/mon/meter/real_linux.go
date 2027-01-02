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
	about                           map[string]Disk // what does not change
	killsSeen                       uint64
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
	l.about = map[string]Disk{}
	list, _ := os.ReadDir("/sys/block")
	for _, e := range list {
		n := e.Name()
		// Combined devices would count everything twice.
		if !strings.HasPrefix(n, "loop") && !strings.HasPrefix(n, "ram") && !strings.HasPrefix(n, "zram") && !strings.HasPrefix(n, "dm-") && !strings.HasPrefix(n, "md") {
			l.diskNames[n] = true
			l.about[n] = about(n)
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
		l.killsSeen = now.kills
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
		var r, w, busy, ops, spent float64
		for n, d := range l.diskNow {
			o, ok := l.diskBefore[n]
			if !ok || d.read < o.read || d.write < o.write || d.reads < o.reads || d.writes < o.writes {
				continue
			}
			x := l.about[n]
			x.Read, x.Write = rate(d.read, o.read, s.Span), rate(d.write, o.write, s.Span)
			x.Reads, x.Saves = rate(d.reads, o.reads, s.Span), rate(d.writes, o.writes, s.Span)
			ms := float64(s.Span.Milliseconds() + 1)
			x.Busy = min(100, float64(d.busy-min(o.busy, d.busy))/ms*100)
			x.Queue = float64(d.queue-min(o.queue, d.queue)) / ms
			x.Wait = math.NaN() // nobody asked, so nobody waited
			took := float64(d.spent - min(o.spent, d.spent))
			if n := d.reads - o.reads + d.writes - o.writes; n > 0 {
				x.Wait = took / float64(n)
				ops += float64(n)
				spent += took
			}
			r, w, busy = r+x.Read, w+x.Write, max(busy, x.Busy)
			s.Disks = append(s.Disks, x)
		}
		slices.SortFunc(s.Disks, func(a, b Disk) int { return cmp.Compare(a.Name, b.Name) })
		set(DiskRead, r)
		set(DiskWrite, w)
		set(DiskBusy, busy)
		set(DiskOps, ops/s.Span.Seconds())
		if ops > 0 {
			set(DiskWait, spent/ops)
		}
		set(NetIn, rate(now.in, old.in, s.Span))
		set(NetOut, rate(now.out, old.out, s.Span))
		s.Kills = now.kills - min(old.kills, now.kills)
	}
	l.diskNow, l.diskBefore = l.diskBefore, l.diskNow
	return s, nil
}

// about reads what a disk says of itself.
func about(n string) Disk {
	dir := "/sys/block/" + n + "/"
	text := func(f string) string {
		b, _ := os.ReadFile(dir + f)
		return strings.TrimSpace(string(b))
	}
	d := Disk{Name: n, Model: text("device/model")}
	if b, err := os.ReadFile(dir + "size"); err == nil {
		d.Size = number(b) * 512
	}
	switch {
	case strings.HasPrefix(n, "vd") || strings.HasPrefix(n, "xvd"):
		d.Kind = "virtual"
	case strings.HasPrefix(n, "nvme"):
		d.Kind = "nvme"
	case text("queue/rotational") == "1":
		d.Kind = "hdd"
	default:
		d.Kind = "ssd"
	}
	return d
}

func (l *linux) Killed() bool {
	b, err := l.read(l.vm)
	return err == nil && parseKills(b) > l.killsSeen
}

func (l *linux) Memory() (Memory, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	m := parseMem(b)
	out := Memory{Total: m.total, Available: m.available, Free: m.free, Cache: min(m.cache(), m.total-min(m.free, m.total)), Kernel: m.kernel, Shared: m.shared,
		SwapTotal: m.swapTotal, SwapUsed: m.swapTotal - min(m.swapFree, m.swapTotal)}
	out.Used = m.total - min(m.total, out.Free+out.Cache)
	out.Kernel = min(out.Kernel, out.Used)
	return out, nil
}

// inside tells whether a card only connects parts of this server.
func inside(n string) bool {
	return n == "lo" || strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "podman") || strings.HasPrefix(n, "cni-") || strings.HasPrefix(n, "virbr")
}

func (l *linux) Cards() ([]Card, error) {
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	v4, _ := os.ReadFile("/proc/net/route")
	v6, _ := os.ReadFile("/proc/net/ipv6_route")
	ways := parseWays(v4, v6)
	out := []Card{}
	for _, c := range parseCards(b) {
		_, err := os.Stat("/sys/class/net/" + c.Name + "/device")
		switch {
		case inside(c.Name):
			c.Kind = Inside
		// Tunnels and bridges over a card would be counted twice.
		case err != nil && !ways[c.Name] || l.virtual(c.Name, ways):
			continue
		case ways[c.Name]:
			c.Kind = Internet
		default:
			c.Kind = Private
		}
		out = append(out, c)
	}
	return out, nil
}

// virtual: a card without a device of its own, such as a tunnel, while a real
// one leads outside as well.
func (l *linux) virtual(n string, ways map[string]bool) bool {
	real := func(n string) bool { _, err := os.Stat("/sys/class/net/" + n + "/device"); return err == nil }
	if real(n) {
		return false
	}
	for w := range ways {
		if w != n && real(w) {
			return true
		}
	}
	return false
}

func (l *linux) Hardware() Hardware {
	read := func(f string) string {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + f)
		return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
	}
	return Hardware{Vendor: read("sys_vendor"), Product: read("product_name")}
}

// cardsOf reads the network cards that the programs of a group see.
func cardsOf(group string) []Card {
	b, err := os.ReadFile(groupRoot + group + "/cgroup.procs")
	if err == nil && len(b) == 0 { // the programs are in an inner group
		list, _ := os.ReadDir(groupRoot + group)
		for _, e := range list {
			if e.IsDir() && len(b) == 0 {
				b, _ = os.ReadFile(groupRoot + group + "/" + e.Name() + "/cgroup.procs")
			}
		}
	}
	pid, _ := line(b)
	if len(pid) == 0 || string(pid) == "0" {
		return nil
	}
	if b, err = os.ReadFile("/proc/" + string(pid) + "/net/dev"); err != nil {
		return nil
	}
	return parseCards(b)
}

// ownCards adds up the cards of a container. ok is false if it uses those of
// the server, whose counters then lie between two looks at the server's.
func ownCards(l []Card, before, after map[string]Card) (in, out uint64, ok bool) {
	same := true
	for _, c := range l {
		if c.Name == "lo" {
			continue
		}
		in, out, ok = in+c.In, out+c.Out, true
		x, y := before[c.Name], after[c.Name]
		same = same && y.Name != "" && c.In >= x.In && c.In <= y.In && c.Out >= x.Out && c.Out <= y.Out
	}
	return in, out, ok && !same
}

func hostCards() map[string]Card {
	b, _ := os.ReadFile("/proc/net/dev")
	out := map[string]Card{}
	for _, c := range parseCards(b) {
		out[c.Name] = c
	}
	return out
}

// containerGroup: only containers have a network of their own.
func containerGroup(p string) bool {
	n := strings.TrimSuffix(p[strings.LastIndexByte(p, '/')+1:], ".scope")
	return len(n) >= 64 && strings.Trim(n[len(n)-64:], "0123456789abcdef") == ""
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
	cards := map[int][]Card{}
	before := hostCards()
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
			if containerGroup(p) {
				if b, err = os.ReadFile(filepath.Join(groupRoot, p, "memory.max")); err == nil {
					g.Limit = number(b) // "max" is no number and becomes 0
				}
				cards[len(out)] = cardsOf(p)
			}
			out = append(out, g)
		}
	}
	walk("", 0)
	if len(cards) > 0 {
		after := hostCards()
		seen := map[[2]uint64]bool{}
		for i := range out {
			in, o, ok := ownCards(cards[i], before, after)
			if k := [2]uint64{in, o}; ok && !seen[k] { // two containers can share one network
				seen[k] = true
				out[i].In, out[i].Out, out[i].Net = in, o, true
			}
		}
	}
	return out, nil
}

// Inner tells whether a group only holds other groups.
func Inner(path string) bool {
	n := path[strings.LastIndexByte(path, '/')+1:]
	return strings.HasSuffix(n, ".slice") || strings.HasPrefix(n, "user@") || n == "docker" || n == "podman" || n == "libpod" || n == "machine"
}
