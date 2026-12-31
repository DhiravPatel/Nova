package wire

import (
	"net"
	"net/netip"
	"regexp"
	"slices"

	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

// public: an address on the open internet. Name servers and web addresses that
// a foreign domain names must have one, or they could lead into the network of
// this server.
func public(a netip.Addr) bool { return sender.Outside(a, false) }

// clean makes addresses comparable.
func clean(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

// Names that container engines give to the bridges of their networks. A bridge
// with another name may be the network of the house, so it does not count.
var bridge = regexp.MustCompile(`^(docker\d+|docker_gwbridge|br-[0-9a-f]{12}|podman\d+|cni-podman\d+)$`)

// around lists the addresses of this machine and its container networks.
func around() (own []netip.Addr, containers []netip.Prefix) {
	cards, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	for _, c := range cards {
		l, err := c.Addrs()
		if err != nil {
			continue
		}
		for _, x := range l {
			p, err := netip.ParsePrefix(x.String())
			if err != nil {
				continue
			}
			own = append(own, clean(p.Addr()))
			if bridge.MatchString(c.Name) && p.Addr().IsPrivate() {
				containers = append(containers, p.Masked())
			}
		}
	}
	return own, containers
}

// inner is the address by which this machine speaks with the outside. A router
// or cloud passes visitors on to it.
func inner(v6 bool) netip.Addr {
	to := "1.1.1.1:53"
	if v6 {
		to = "[2606:4700:4700::1111]:53"
	}
	c, err := net.Dial("udp", to) // only looks for the way and sends nothing
	if err != nil {
		return netip.Addr{}
	}
	defer c.Close()
	p, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return netip.Addr{}
	}
	return clean(p.Addr())
}

func inside(l []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a) })
}
