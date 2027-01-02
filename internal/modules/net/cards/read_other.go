//go:build !linux

package cards

import (
	"net"
	"net/netip"
	"os"

	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

// Read tells what every system tells, for development.
func Read() (Facts, error) {
	out := Facts{Cards: []More{}, Servers: chain.NameServers(), Search: []string{}}
	out.Host, _ = os.Hostname()
	l, err := net.Interfaces()
	if err != nil {
		return out, err
	}
	for _, c := range l {
		if c.Flags&net.FlagLoopback != 0 {
			continue
		}
		x := More{Name: c.Name, State: "unknown", MTU: c.MTU, Hardware: c.HardwareAddr.String(), Addresses: []Address{}}
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLinkLocalUnicast() {
				x.Addresses = append(x.Addresses, Address{Address: p.Addr().String(), Bits: p.Bits()})
			}
		}
		out.Cards = append(out.Cards, x)
	}
	return out, nil
}
