package wire

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/names"
)

const mostDevices = 50 // named for each card

// cards lists the network cards. What cannot be read stays empty.
func cards() names.Cards {
	out := names.Cards{Cards: []names.Card{}}
	l, err := net.Interfaces()
	if err != nil {
		return out
	}
	away := ways("/proc/self/net/route", ways4)
	for k := range ways("/proc/self/net/ipv6_route", ways6) {
		away[k] = true
	}
	near := devices("/proc/self/net/arp")
	for _, c := range l {
		if c.Flags&net.FlagLoopback != 0 {
			continue
		}
		x := names.Card{Name: c.Name, Up: c.Flags&net.FlagUp != 0, Addresses: []string{}, Internet: away[c.Name], Devices: append([]string{}, near[c.Name]...)}
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLinkLocalUnicast() {
				x.Addresses = append(x.Addresses, clean(p.Addr()).String())
			}
		}
		kind, _ := os.ReadFile(filepath.Join("/sys/class/net", c.Name, "uevent"))
		x.Kind = cardKind(c.Name, string(kind), c.Flags)
		out.Cards = append(out.Cards, x)
	}
	return out
}

func cardKind(name, uevent string, f net.Flags) string {
	switch {
	case strings.HasPrefix(name, "tailscale"):
		return "tailscale"
	case strings.Contains(uevent, "DEVTYPE=wireguard\n"):
		return "wireguard"
	case bridge.MatchString(name) || strings.HasPrefix(name, "veth"):
		return "containers"
	case f&net.FlagPointToPoint != 0:
		return "tunnel"
	}
	return "network"
}

// ways returns the cards to which a table of routes sends everything.
func ways(file string, card func([]string) string) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(file)
	if err != nil {
		return out
	}
	defer f.Close()
	s := bufio.NewScanner(io.LimitReader(f, 4<<20))
	for s.Scan() {
		if n := card(strings.Fields(s.Text())); n != "" && n != "lo" {
			out[n] = true
		}
	}
	return out
}

// Iface Destination Gateway Flags RefCnt Use Metric Mask …
func ways4(l []string) string {
	if len(l) > 7 && l[1] == "00000000" && l[7] == "00000000" {
		return l[0]
	}
	return ""
}

// destination length source length next metric refs use flags card
func ways6(l []string) string {
	if len(l) == 10 && l[1] == "00" && strings.Trim(l[0], "0") == "" {
		return l[9]
	}
	return ""
}

// devices reads the table of neighbours: address, type, flags, hardware
// address, mask, card. Flag 0x0 is a question without an answer.
func devices(file string) map[string][]string {
	out := map[string][]string{}
	f, err := os.Open(file)
	if err != nil {
		return out
	}
	defer f.Close()
	s := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for s.Scan() {
		l := strings.Fields(s.Text())
		if len(l) != 6 || l[2] == "0x0" || len(out[l[5]]) >= mostDevices {
			continue
		}
		if a, err := netip.ParseAddr(l[0]); err == nil && !slices.Contains(out[l[5]], a.String()) {
			out[l[5]] = append(out[l[5]], a.String())
		}
	}
	return out
}
