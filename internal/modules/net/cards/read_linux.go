package cards

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

func word(p ...string) string {
	b, err := os.ReadFile(filepath.Join(p...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func number(p ...string) uint64 {
	n, _ := strconv.ParseUint(word(p...), 10, 64)
	return n
}

// Read collects the facts. What cannot be read stays empty.
func Read() (Facts, error) { return read("/") }

func read(root string) (Facts, error) {
	out := Facts{Cards: []More{}, Servers: chain.NameServers(), Search: []string{}}
	out.Host, _ = os.Hostname()
	for l := range strings.Lines(word(root, "etc/resolv.conf") + "\n") {
		if w := strings.Fields(l); len(w) > 1 && (w[0] == "search" || w[0] == "domain") {
			out.Search = append([]string{}, w[1:min(len(w), 7)]...)
		}
	}
	l, err := net.Interfaces()
	if err != nil {
		return out, err
	}
	four, six := gateways4(word(root, "proc/net/route")), gateways6(word(root, "proc/net/ipv6_route"))
	given := flags()
	sys := filepath.Join(root, "sys/class/net")
	for _, c := range l {
		if c.Flags&net.FlagLoopback != 0 {
			continue
		}
		dir := filepath.Join(sys, c.Name)
		x := More{Name: c.Name, State: word(dir, "operstate"), MTU: c.MTU, Hardware: c.HardwareAddr.String(), Gateway4: four[c.Name], Gateway6: six[c.Name], Addresses: []Address{},
			Received: number(dir, "statistics/rx_bytes"), Sent: number(dir, "statistics/tx_bytes"), Errors: number(dir, "statistics/rx_errors") + number(dir, "statistics/tx_errors")}
		if n, err := strconv.Atoi(word(dir, "speed")); err == nil && n > 0 {
			x.SpeedMb = n
		}
		if d, err := os.Readlink(filepath.Join(dir, "device/driver")); err == nil {
			x.Driver = filepath.Base(d)
		}
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || p.Addr().IsLinkLocalUnicast() {
				continue
			}
			f, ok := given[p.Addr()]
			x.Addresses = append(x.Addresses, Address{Address: p.Addr().String(), Bits: p.Bits(), Given: ok && f&unix.IFA_F_PERMANENT == 0,
				Passing: f&(unix.IFA_F_TEMPORARY|unix.IFA_F_DEPRECATED|unix.IFA_F_TENTATIVE|unix.IFA_F_DADFAILED) != 0})
		}
		out.Cards = append(out.Cards, x)
	}
	return out, nil
}

// flags asks the kernel what it notes about each address.
func flags() map[netip.Addr]uint32 {
	out := map[netip.Addr]uint32{}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return out
	}
	defer unix.Close(fd)
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1})
	ne := binary.NativeEndian
	q := make([]byte, 16+8)
	ne.PutUint32(q, uint32(len(q)))
	ne.PutUint16(q[4:], unix.RTM_GETADDR)
	ne.PutUint16(q[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	if unix.Sendto(fd, q, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return out
	}
	buf := make([]byte, 64<<10)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return out
		}
		for b := buf[:n]; len(b) >= 16; {
			size := int(ne.Uint32(b))
			if size < 16 || size > len(b) || ne.Uint16(b[4:]) == unix.NLMSG_DONE || ne.Uint16(b[4:]) == unix.NLMSG_ERROR {
				return out
			}
			if m := b[16:size]; ne.Uint16(b[4:]) == unix.RTM_NEWADDR && len(m) >= 8 {
				address(m, out)
			}
			b = b[min(len(b), (size+3)&^3):]
		}
	}
}

// address reads struct ifaddrmsg and its attributes.
func address(m []byte, out map[netip.Addr]uint32) {
	ne := binary.NativeEndian
	f := uint32(m[2])
	var at, local netip.Addr
	for a := m[8:]; len(a) >= 4; {
		size := int(ne.Uint16(a))
		if size < 4 || size > len(a) {
			break
		}
		switch v := a[4:size]; ne.Uint16(a[2:]) {
		case unix.IFA_ADDRESS:
			at, _ = netip.AddrFromSlice(v)
		case unix.IFA_LOCAL:
			local, _ = netip.AddrFromSlice(v)
		case unix.IFA_FLAGS:
			if len(v) >= 4 {
				f = ne.Uint32(v)
			}
		}
		a = a[min(len(a), (size+3)&^3):]
	}
	if local.IsValid() {
		at = local
	}
	if at.IsValid() {
		out[at] = f
	}
}

// Iface Destination Gateway Flags RefCnt Use Metric Mask …
func gateways4(s string) map[string]string {
	out := map[string]string{}
	for l := range strings.Lines(s) {
		w := strings.Fields(l)
		if len(w) < 8 || w[1] != "00000000" || w[7] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(w[2])
		if err != nil || len(b) != 4 {
			continue
		}
		var x [4]byte
		binary.BigEndian.PutUint32(x[:], binary.NativeEndian.Uint32(b))
		if a := netip.AddrFrom4(x); !a.IsUnspecified() && out[w[0]] == "" {
			out[w[0]] = a.String()
		}
	}
	return out
}

// destination length source length next metric refs use flags card
func gateways6(s string) map[string]string {
	out := map[string]string{}
	for l := range strings.Lines(s) {
		w := strings.Fields(l)
		if len(w) != 10 || w[1] != "00" || strings.Trim(w[0], "0") != "" || w[9] == "lo" {
			continue
		}
		b, err := hex.DecodeString(w[4])
		if err != nil || len(b) != 16 {
			continue
		}
		if a := netip.AddrFrom16([16]byte(b)); !a.IsUnspecified() && out[w[9]] == "" {
			out[w[9]] = a.String()
		}
	}
	return out
}
