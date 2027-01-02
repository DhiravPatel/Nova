package chain

import (
	"context"
	"encoding/binary"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"
)

// echo asks for a sign of life with the kernel's own socket for it, which needs
// no rights (net.ipv4.ping_group_range). Where the system does not permit it, the
// delay is not known, and the door is tested all the same.
func echo(ctx context.Context, a netip.Addr, limit time.Duration) (time.Duration, bool) {
	family, proto, kind := unix.AF_INET, unix.IPPROTO_ICMP, byte(8)
	var to unix.Sockaddr = &unix.SockaddrInet4{Addr: four(a)}
	if a.Is6() {
		family, proto, kind = unix.AF_INET6, unix.IPPROTO_ICMPV6, 128
		to = &unix.SockaddrInet6{Addr: a.As16()}
	}
	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return 0, false
	}
	defer unix.Close(fd)
	if d, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(d))
	}
	if limit <= 0 {
		return 0, false
	}
	tv := unix.NsecToTimeval(limit.Nanoseconds())
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	q := make([]byte, 16) // type, code, sum, identity, number, 8 bytes of nothing
	q[0] = kind
	binary.BigEndian.PutUint16(q[6:], 1)
	if family == unix.AF_INET {
		s := uint32(0)
		for i := 0; i < len(q); i += 2 {
			s += uint32(binary.BigEndian.Uint16(q[i:]))
		}
		binary.BigEndian.PutUint16(q[2:], ^uint16(s)) //nolint:gosec // too small to overflow
	}
	begun := time.Now()
	if unix.Connect(fd, to) != nil {
		return 0, false
	}
	if _, err := unix.Write(fd, q); err != nil {
		return 0, false
	}
	b := make([]byte, 64)
	n, err := unix.Read(fd, b)
	// An answer to an echo: 0 in the old family, 129 in the new one.
	if err != nil || n < 8 || b[0] != 0 && b[0] != 129 {
		return 0, false
	}
	return time.Since(begun), true
}

func four(a netip.Addr) (b [4]byte) {
	if a = a.Unmap(); a.Is4() {
		b = a.As4()
	}
	return b
}
