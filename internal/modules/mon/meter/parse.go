package meter

import (
	"bytes"
	"strconv"
	"strings"
	"time"
)

// Parsing is separate from reading, so that it is tested on every computer.

func number(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + uint64(c-'0')
	}
	return n
}

// field returns the next word and the rest without reserving memory.
func field(b []byte) (word, rest []byte) {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
		i++
	}
	j := i
	for j < len(b) && b[j] != ' ' && b[j] != '\t' && b[j] != '\n' {
		j++
	}
	return b[i:j], b[j:]
}

func line(b []byte) (l, rest []byte) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i], b[i+1:]
	}
	return b, nil
}

type cpuTimes struct{ total, idle, wait, steal uint64 }

// parseStat reads the first line of /proc/stat. Time for guests is already
// part of user and nice.
func parseStat(b []byte) (c cpuTimes) {
	l, _ := line(b)
	w, l := field(l)
	if string(w) != "cpu" {
		return c
	}
	for i := 0; i < 8; i++ {
		w, l = field(l)
		n := number(w)
		c.total += n
		switch i {
		case 3:
			c.idle = n
		case 4:
			c.wait = n
		case 7:
			c.steal = n
		}
	}
	return c
}

type memory struct{ total, free, available, buffers, cached, reclaimable, shared, swapTotal, swapFree, kernel uint64 }

func parseMem(b []byte) (m memory) {
	known := false
	for len(b) > 0 {
		var l []byte
		l, b = line(b)
		k, l := field(l)
		v, _ := field(l)
		n := number(v) * 1024
		switch string(k) {
		case "MemTotal:":
			m.total = n
		case "MemFree:":
			m.free = n
		case "MemAvailable:":
			m.available, known = n, true
		case "Buffers:":
			m.buffers = n
		case "Cached:":
			m.cached = n
		case "SReclaimable:":
			m.reclaimable = n
		case "Shmem:":
			m.shared = n
		case "SUnreclaim:", "KernelStack:", "PageTables:", "Percpu:":
			m.kernel += n
		case "SwapTotal:":
			m.swapTotal = n
		case "SwapFree:":
			m.swapFree = n
		}
	}
	if !known {
		m.available = m.free + m.buffers + m.cached - min(m.shared, m.cached)
	}
	return m
}

// used counts only what cannot be given back. The file store is free memory.
func (m memory) used() uint64 { return m.total - min(m.available, m.total) }
func (m memory) cache() uint64 {
	c := m.buffers + m.cached + m.reclaimable
	return c - min(m.shared, c)
}

// parsePressure reads the sums of a pressure file in microseconds.
func parsePressure(b []byte) (some, full uint64) {
	for len(b) > 0 {
		var l []byte
		l, b = line(b)
		i := bytes.Index(l, []byte("total="))
		if i < 0 {
			continue
		}
		n := number(l[i+6:])
		if bytes.HasPrefix(l, []byte("some")) {
			some = n
		} else if bytes.HasPrefix(l, []byte("full")) {
			full = n
		}
	}
	return some, full
}

// bytes, bytes, milliseconds; then operations, and milliseconds spent on them
type diskCount struct{ read, write, busy, reads, writes, spent, queue uint64 }

func parseDisks(b []byte, want map[string]bool, out map[string]diskCount) {
	clear(out)
	for len(b) > 0 {
		var l, w []byte
		l, b = line(b)
		_, l = field(l)
		_, l = field(l)
		w, l = field(l)
		if !want[string(w)] {
			continue
		}
		name := string(w)
		var d diskCount
		for i := 0; i < 11; i++ {
			w, l = field(l)
			switch n := number(w); i {
			case 0:
				d.reads = n
			case 2:
				d.read = n * 512
			case 3, 7:
				d.spent += n
			case 4:
				d.writes = n
			case 6:
				d.write = n * 512
			case 9:
				d.busy = n
			case 10:
				d.queue = n
			}
		}
		out[name] = d
	}
}

func parseNet(b []byte, want map[string]bool) (in, out uint64) {
	for len(b) > 0 {
		var l []byte
		l, b = line(b)
		i := bytes.IndexByte(l, ':')
		if i < 0 || !want[string(bytes.TrimSpace(l[:i]))] {
			continue
		}
		l = l[i+1:]
		for n := 0; n < 9; n++ {
			var w []byte
			w, l = field(l)
			switch n {
			case 0:
				in += number(w)
			case 8:
				out += number(w)
			}
		}
	}
	return in, out
}

// parseCards reads all cards of /proc/net/dev in the order of the file.
func parseCards(b []byte) (out []Card) {
	for len(b) > 0 {
		var l []byte
		l, b = line(b)
		i := bytes.IndexByte(l, ':')
		if i < 0 {
			continue
		}
		c := Card{Name: string(bytes.TrimSpace(l[:i]))}
		l = l[i+1:]
		for n := 0; n < 9; n++ {
			var w []byte
			w, l = field(l)
			switch n {
			case 0:
				c.In = number(w)
			case 8:
				c.Out = number(w)
			}
		}
		out = append(out, c)
	}
	return out
}

// parseWays finds the cards through which the way to everywhere leads, from
// /proc/net/route and /proc/net/ipv6_route.
func parseWays(v4, v6 []byte) map[string]bool {
	out := map[string]bool{}
	for l := range bytes.Lines(v4) {
		if f := bytes.Fields(l); len(f) > 7 && string(f[1]) == "00000000" && string(f[7]) == "00000000" {
			out[string(f[0])] = true
		}
	}
	for l := range bytes.Lines(v6) {
		f := bytes.Fields(l)
		// The kernel keeps a refusing way at the loopback card.
		if len(f) == 10 && string(f[1]) == "00" && string(f[3]) == "00" && string(f[9]) != "lo" {
			out[string(f[9])] = true
		}
	}
	return out
}

// parseKills finds the number of emergency stops in /proc/vmstat.
func parseKills(b []byte) uint64 {
	i := bytes.Index(b, []byte("\noom_kill "))
	if i < 0 {
		return 0
	}
	return number(b[i+10:])
}

// parseKey reads "name value" files such as cpu.stat and memory.stat.
func parseKey(b []byte, key string) uint64 {
	for len(b) > 0 {
		var l []byte
		l, b = line(b)
		k, l := field(l)
		if string(k) == key {
			v, _ := field(l)
			return number(v)
		}
	}
	return 0
}

func parseIO(b []byte) (read, write uint64) {
	for _, w := range bytes.Fields(b) {
		if v, ok := bytes.CutPrefix(w, []byte("rbytes=")); ok {
			read += number(v)
		} else if v, ok := bytes.CutPrefix(w, []byte("wbytes=")); ok {
			write += number(v)
		}
	}
	return read, write
}

func parseUptime(b []byte) time.Duration {
	w, _ := field(b)
	f, _ := strconv.ParseFloat(string(w), 64)
	return time.Duration(f * float64(time.Second))
}

type mount struct {
	dev, point, kind, source string
	ro                       bool
}

// parseMounts keeps places on real disks. Network places are left out, since
// asking them can take for ever.
func parseMounts(b []byte) (out []mount) {
	seen := map[string]int{}
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSuffix(l, "\n")
		a, z, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(a), strings.Fields(z)
		if !ok || len(f) < 6 || len(g) < 2 {
			continue
		}
		m := mount{dev: f[2], point: unescape(f[4]), kind: g[0], source: unescape(g[1])}
		for o := range strings.SplitSeq(f[5], ",") {
			m.ro = m.ro || o == "ro"
		}
		switch m.kind {
		case "zfs", "btrfs", "bcachefs":
		case "squashfs", "iso9660", "erofs", "fuse.snapfuse":
			continue // always full by nature
		default:
			if !strings.HasPrefix(m.source, "/dev/") || strings.HasPrefix(m.source, "/dev/loop") {
				continue
			}
		}
		key := m.dev
		if m.kind == "btrfs" || m.kind == "zfs" {
			key = m.source // several numbers for one space
		}
		// The same device can be mounted at many places; the shortest counts.
		if i, dup := seen[key]; dup {
			if len(m.point) < len(out[i].point) {
				out[i] = m
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, m)
	}
	return out
}

// unescape resolves \040 and the like.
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
