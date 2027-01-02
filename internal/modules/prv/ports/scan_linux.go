package ports

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

const (
	stateListen = 10
	attrCgroup  = 21 // INET_DIAG_CGROUP_ID
	attrOnly6   = 11 // INET_DIAG_SKV6ONLY
)

// Listeners asks the kernel for all listening sockets. Where the kernel's
// interface for that is closed (Core may not open it), the same facts without
// the control group are read from /proc.
func Listeners() ([]Listener, error) {
	var out []Listener
	for _, f := range []uint8{unix.AF_INET, unix.AF_INET6} {
		err := ask(f, 1<<stateListen, 0, func(b []byte) {
			if l, ok := message(b); ok {
				out = append(out, l)
			}
		})
		if err != nil {
			return Table()
		}
	}
	return out, nil
}

// ask sends one question of sock_diag(7) for all sockets in some states, and
// hands over each answer.
func ask(family uint8, states uint32, more uint8, each func([]byte)) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 2})
	q := make([]byte, 16+56)
	ne := binary.NativeEndian
	ne.PutUint32(q[0:], uint32(len(q)))
	ne.PutUint16(q[4:], 20) // SOCK_DIAG_BY_FAMILY
	ne.PutUint16(q[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	ne.PutUint32(q[8:], 1)
	q[16], q[17], q[18] = family, unix.IPPROTO_TCP, more
	ne.PutUint32(q[20:], states)
	if err := unix.Sendto(fd, q, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return err
		}
		for b := buf[:n]; len(b) >= 16; {
			size := int(ne.Uint32(b))
			if size < 16 || size > len(b) {
				return errors.New("ports: damaged answer of the kernel")
			}
			switch ne.Uint16(b[4:]) {
			case unix.NLMSG_DONE:
				return nil
			case unix.NLMSG_ERROR:
				return errors.New("ports: the kernel refused the question")
			}
			each(b[16:size])
			b = b[min(len(b), (size+3)&^3):]
		}
	}
}

// message reads struct inet_diag_msg and its attributes.
func message(b []byte) (l Listener, ok bool) {
	if len(b) < 72 {
		return l, false
	}
	ne := binary.NativeEndian
	l.Port = int(binary.BigEndian.Uint16(b[4:]))
	if b[0] == unix.AF_INET {
		l.Address = netip.AddrFrom4([4]byte(b[8:12]))
	} else {
		l.Address = netip.AddrFrom16([16]byte(b[8:24]))
	}
	l.UID, l.Inode = ne.Uint32(b[64:]), uint64(ne.Uint32(b[68:]))
	only := l.Address.Is6() && !l.Address.Is4In6() && !l.Address.IsUnspecified()
	for a := b[72:]; len(a) >= 4; {
		size := int(ne.Uint16(a))
		if size < 4 || size > len(a) {
			break
		}
		switch v := a[4:size]; ne.Uint16(a[2:]) {
		case attrCgroup:
			if len(v) >= 8 {
				l.Cgroup = ne.Uint64(v)
			}
		case attrOnly6:
			only = only || b[0] == unix.AF_INET6 && len(v) > 0 && v[0] != 0
		}
		a = a[min(len(a), (size+3)&^3):]
	}
	l.Only6 = only
	return l, true
}

// Table reads /proc/net/tcp and tcp6, which every account may.
func Table() ([]Listener, error) {
	var out []Listener
	for _, n := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(n)
		if err != nil {
			if n == "/proc/net/tcp6" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		s := bufio.NewScanner(f)
		for s.Scan() {
			if l, ok := line(s.Text()); ok {
				out = append(out, l)
			}
		}
		err = s.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func line(s string) (l Listener, ok bool) {
	w := strings.Fields(s)
	if len(w) < 10 || w[3] != "0A" {
		return l, false
	}
	a, p, ok := strings.Cut(w[1], ":")
	b, err := hex.DecodeString(a)
	port, err2 := strconv.ParseUint(p, 16, 16)
	uid, err3 := strconv.ParseUint(w[7], 10, 32)
	inode, err4 := strconv.ParseUint(w[9], 10, 64)
	if !ok || errors.Join(err, err2, err3, err4) != nil || len(b) != 4 && len(b) != 16 {
		return l, false
	}
	// Words of 32 bits in the order of the processor.
	for i := 0; i < len(b); i += 4 {
		binary.BigEndian.PutUint32(b[i:], binary.NativeEndian.Uint32(b[i:]))
	}
	l.Address, _ = netip.AddrFromSlice(b)
	l.Port, l.UID, l.Inode = int(port), uint32(uid), inode
	l.Only6 = l.Address.Is6() && !l.Address.Is4In6() && !l.Address.IsUnspecified()
	return l, true
}

// holders looks for the sockets among the open files of programs. Programs
// whose files this account may not see are left out.
func holders(all []procs.Program, want map[uint64]bool) map[uint64]int {
	out := map[uint64]int{}
	for i := range all {
		dir := "/proc/" + strconv.Itoa(all[i].ID) + "/fd"
		d, err := os.Open(dir)
		if err != nil {
			continue
		}
		names, _ := d.Readdirnames(-1)
		d.Close()
		for _, n := range names {
			t, err := os.Readlink(filepath.Join(dir, n))
			if err != nil {
				continue
			}
			s, ok := strings.CutPrefix(t, "socket:[")
			if !ok {
				continue
			}
			ino, _ := strconv.ParseUint(strings.TrimSuffix(s, "]"), 10, 64)
			if !want[ino] {
				continue
			}
			// The oldest holder is the program itself, the others are its
			// workers. The manager of the system only holds sockets for
			// services, so it is named last.
			if j, ok := out[ino]; !ok || all[j].ID == 1 || all[i].ID != 1 && all[i].Start < all[j].Start {
				out[ino] = i
			}
		}
	}
	return out
}

// groupPath is the control group of a program and its number.
func groupPath(id int) (string, uint64) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(id) + "/cgroup")
	if err != nil {
		return "", 0
	}
	for l := range strings.Lines(string(b)) {
		if p, ok := strings.CutPrefix(l, "0::"); ok {
			p = strings.TrimSuffix(p, "\n")
			var st unix.Stat_t
			if unix.Stat("/sys/fs/cgroup"+p, &st) != nil {
				return p, 0
			}
			return p, st.Ino
		}
	}
	return "", 0
}

// Scan lists everything that listens, with as much about the programs as the
// present account may know.
func Scan() ([]Entry, error) {
	list, err := Listeners()
	if err != nil {
		return nil, err
	}
	all, _, err := procs.NewScanner().Scan()
	if err != nil {
		return nil, err
	}
	want, groups := map[uint64]bool{}, map[uint64]bool{}
	for _, l := range list {
		want[l.Inode], groups[l.Cgroup] = true, true
	}
	held := holders(all, want)
	units := map[uint64]procs.Unit{}
	members := map[uint64][]int{}
	for i := range all {
		p, n := groupPath(all[i].ID)
		if n == 0 || !groups[n] {
			continue
		}
		units[n] = procs.UnitOf(p)
		members[n] = append(members[n], i)
	}
	var own []netip.Addr
	if a, err := net.InterfaceAddrs(); err == nil {
		for _, x := range a {
			if p, err := netip.ParsePrefix(x.String()); err == nil {
				own = append(own, p.Addr())
			}
		}
	}
	accounts := map[uint32]string{}
	for i := range all {
		accounts[all[i].UID] = all[i].Account
	}
	describe := func(p *procs.Program, unit procs.Unit) Entry {
		e := Entry{ID: p.ID, Start: p.Start, Started: p.Started, Program: p.Name, Line: p.Line, Unit: unit, Certain: true}
		if p.Name == "docker-proxy" {
			_, e.Forwards = proxied(p.Line)
		}
		return e
	}
	return named(group(list, own, func(l Listener) Entry {
		if i, ok := held[l.Inode]; ok {
			p, _ := groupPath(all[i].ID)
			return describe(&all[i], theirs(procs.UnitOf(p), l.UID))
		}
		unit := theirs(units[l.Cgroup], l.UID)
		var may []int
		for _, i := range members[l.Cgroup] {
			if all[i].UID == l.UID {
				may = append(may, i)
			}
		}
		if len(may) == 0 {
			may = members[l.Cgroup]
		}
		// The engine's forwarders say in their start line which port they
		// serve.
		for _, i := range may {
			if all[i].Name == "docker-proxy" {
				if h, _ := proxied(all[i].Line); h == l.Port {
					return describe(&all[i], unit)
				}
			}
		}
		own := units[l.Cgroup].InWorker()
		may = slices.DeleteFunc(may, func(i int) bool {
			n := all[i].Name
			return n == "docker-proxy" || own && (n == "nova" || n == "nova-keeper")
		})
		if len(may) == 0 {
			return Entry{Unit: unit}
		}
		slices.SortFunc(may, func(a, b int) int { return int(int64(all[a].Start) - int64(all[b].Start)) })
		var names []string
		for _, i := range may {
			if !slices.Contains(names, all[i].Name) && len(names) < 5 {
				names = append(names, all[i].Name)
			}
		}
		if len(names) == 1 { // one program, perhaps with workers
			return describe(&all[may[0]], unit)
		}
		return Entry{Unit: unit, Maybe: names}
	}), accounts), nil
}

func named(l []Entry, accounts map[uint32]string) []Entry {
	for i := range l {
		if l[i].Account = accounts[l[i].UID]; l[i].Account == "" {
			l[i].Account = strconv.Itoa(int(l[i].UID))
		}
	}
	return l
}

// Leaving tells whether connections of a port that has just been closed still
// wait for late packets. The port is free again by itself soon.
func Leaving(port int) bool {
	for _, n := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(n)
		if err != nil {
			continue
		}
		suffix := ":" + strings.ToUpper(hex.EncodeToString([]byte{byte(port >> 8), byte(port)}))
		for l := range strings.Lines(string(b)) {
			if w := strings.Fields(l); len(w) > 3 && w[3] == "06" && strings.HasSuffix(w[1], suffix) {
				return true
			}
		}
	}
	return false
}
