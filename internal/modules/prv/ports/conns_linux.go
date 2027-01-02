package ports

import (
	"encoding/binary"
	"net"
	"net/netip"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

const (
	attrInfo = 2 // INET_DIAG_INFO: struct tcp_info
	wantInfo = 1 << (attrInfo - 1)
	allTalks = 0x1fff &^ (1<<stateListen | 1<<7) // all states except listening and unused
)

// Conns asks the kernel for all TCP connections in the network of this server.
// Every account may do that; only the programs of others stay unnamed.
func Conns() ([]Conn, error) {
	var out []Conn
	for _, f := range []uint8{unix.AF_INET, unix.AF_INET6} {
		if err := ask(f, allTalks, wantInfo, func(b []byte) {
			if c, ok := talk(b); ok {
				out = append(out, c)
			}
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func talk(b []byte) (c Conn, ok bool) {
	if len(b) < 72 {
		return c, false
	}
	ne := binary.NativeEndian
	addr := func(x []byte) netip.Addr {
		if b[0] == unix.AF_INET {
			return netip.AddrFrom4([4]byte(x[:4]))
		}
		return netip.AddrFrom16([16]byte(x[:16])).Unmap()
	}
	c.State = stateWord(b[1])
	c.Local = netip.AddrPortFrom(addr(b[8:]), binary.BigEndian.Uint16(b[4:]))
	c.Remote = netip.AddrPortFrom(addr(b[24:]), binary.BigEndian.Uint16(b[6:]))
	c.UID, c.Inode = ne.Uint32(b[64:]), uint64(ne.Uint32(b[68:]))
	for a := b[72:]; len(a) >= 4; {
		size := int(ne.Uint16(a))
		if size < 4 || size > len(a) {
			break
		}
		switch v := a[4:size]; ne.Uint16(a[2:]) {
		case attrCgroup:
			if len(v) >= 8 {
				c.Cgroup = ne.Uint64(v)
			}
		case attrInfo:
			if len(v) >= 136 {
				c.IdleMs = int64(min(ne.Uint32(v[44:]), ne.Uint32(v[52:])))
				c.Sent, c.Received, c.Counted = ne.Uint64(v[120:]), ne.Uint64(v[128:]), true
			}
		}
		a = a[min(len(a), (size+3)&^3):]
	}
	return c, true
}

// holdersOf finds the program of each connection: for the present account by its
// open files, for others by the control group in which the socket was made.
func holdersOf(l []Conn) (func(Conn) holder, map[uint32]string, error) {
	all, _, err := procs.NewScanner().Scan()
	if err != nil {
		return nil, nil, err
	}
	want, groups := map[uint64]bool{}, map[uint64]bool{}
	for _, c := range l {
		if c.Inode != 0 {
			want[c.Inode], groups[c.Cgroup] = true, true
		}
	}
	held := holders(all, want)
	accounts := map[uint32]string{}
	units, names := map[uint64]procs.Unit{}, map[uint64]string{}
	own := make(map[int]procs.Unit, len(held))
	for i := range all {
		p := &all[i]
		accounts[p.UID] = p.Account
		path, n := groupPath(p.ID)
		if n == 0 {
			continue
		}
		own[i] = procs.UnitOf(path)
		if !groups[n] {
			continue
		}
		units[n] = own[i]
		// Only if all programs of the group have one name it is sure.
		if old, ok := names[n]; !ok {
			names[n] = p.Name
		} else if old != p.Name {
			names[n] = ""
		}
	}
	return func(c Conn) holder {
		if i, ok := held[c.Inode]; ok && c.Inode != 0 {
			return holder{all[i].ID, all[i].Start, all[i].Name, talker(own[i], all[i].Name, all[i].UID)}
		}
		return holder{program: names[c.Cgroup], unit: talker(units[c.Cgroup], names[c.Cgroup], c.UID)}
	}, accounts, nil
}

var bridges = regexp.MustCompile(`^(docker\d+|docker_gwbridge|br-[0-9a-f]{12}|podman\d+|cni-podman\d+)$`)

func around() (own []netip.Addr, inner []netip.Prefix) {
	l, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	for _, c := range l {
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			own = append(own, p.Addr().Unmap())
			if bridges.MatchString(c.Name) && !strings.HasPrefix(a.String(), "fe80") {
				inner = append(inner, p.Masked())
			}
		}
	}
	return own, inner
}
