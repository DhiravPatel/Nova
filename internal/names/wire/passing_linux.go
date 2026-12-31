package wire

import (
	"net/netip"
	"syscall"
	"unsafe"
)

// passing lists addresses of version 6 that are only for connections to the
// outside or not usable (temporary, outdated, not confirmed). A record in a
// domain must not name them, because they disappear after some days.
func passing() (out []netip.Addr) {
	b, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_INET6)
	if err != nil {
		return nil
	}
	l, err := syscall.ParseNetlinkMessage(b)
	if err != nil {
		return nil
	}
	const flags = syscall.IFA_F_TEMPORARY | syscall.IFA_F_DEPRECATED | syscall.IFA_F_TENTATIVE | syscall.IFA_F_DADFAILED
	for _, m := range l {
		if m.Header.Type != syscall.RTM_NEWADDR || len(m.Data) < syscall.SizeofIfAddrmsg {
			continue
		}
		h := (*syscall.IfAddrmsg)(unsafe.Pointer(&m.Data[0])) //nolint:gosec // the length is checked above
		if h.Family != syscall.AF_INET6 || h.Flags&flags == 0 {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			continue
		}
		for _, a := range attrs {
			if x, ok := netip.AddrFromSlice(a.Value); ok && a.Attr.Type == syscall.IFA_ADDRESS {
				out = append(out, clean(x))
			}
		}
	}
	return out
}
