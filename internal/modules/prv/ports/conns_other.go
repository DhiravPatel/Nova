//go:build !linux

package ports

import (
	"net"
	"net/netip"

	"github.com/nova-desktop/nova/internal/fault"
)

// Conns needs the interface of Linux.
func Conns() ([]Conn, error) { return nil, fault.Unsupported("The list of connections") }

// Listeners is Table on other systems.
func Listeners() ([]Listener, error) { return Table() }

func holdersOf([]Conn) (func(Conn) holder, map[uint32]string, error) {
	return func(Conn) holder { return holder{} }, map[uint32]string{}, nil
}

func around() (own []netip.Addr, inner []netip.Prefix) {
	l, _ := net.InterfaceAddrs()
	for _, a := range l {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			own = append(own, p.Addr())
		}
	}
	return own, nil
}
