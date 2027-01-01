package pkg

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
	"syscall"
)

// routes are the IPv4 ranges of all tables of the kernel, without the default
// route and without those of bridges that a container engine made.
func routes() ([]netip.Prefix, error) {
	b, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_INET)
	if err != nil {
		return nil, err
	}
	l, err := syscall.ParseNetlinkMessage(b)
	if err != nil {
		return nil, err
	}
	bridges := map[uint32]bool{}
	if all, err := net.Interfaces(); err == nil {
		for _, i := range all {
			if i.Name == "docker0" || strings.HasPrefix(i.Name, "br-") || strings.HasPrefix(i.Name, "podman") {
				bridges[uint32(i.Index)] = true //nolint:gosec // small
			}
		}
	}
	out := []netip.Prefix{}
	for i := range l {
		m := &l[i]
		if m.Header.Type != syscall.RTM_NEWROUTE || len(m.Data) < syscall.SizeofRtMsg || m.Data[1] == 0 || m.Data[1] > 32 {
			continue // 0 bits is the default route
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(m)
		if err != nil {
			return nil, err
		}
		var to netip.Addr
		own := false
		for _, a := range attrs {
			switch {
			case a.Attr.Type == syscall.RTA_DST && len(a.Value) == 4:
				to = netip.AddrFrom4([4]byte(a.Value))
			case a.Attr.Type == syscall.RTA_OIF && len(a.Value) == 4:
				own = bridges[binary.NativeEndian.Uint32(a.Value)]
			}
		}
		if to.IsValid() && !own && !to.IsLoopback() && !to.IsMulticast() {
			out = append(out, netip.PrefixFrom(to, int(m.Data[1])).Masked())
		}
	}
	return uniq(out), nil
}
