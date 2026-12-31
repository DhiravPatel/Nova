//go:build !linux

package wire

import "net/netip"

func passing() []netip.Addr { return nil }
