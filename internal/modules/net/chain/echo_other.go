//go:build !linux

package chain

import (
	"context"
	"net/netip"
	"time"
)

func echo(context.Context, netip.Addr, time.Duration) (time.Duration, bool) { return 0, false }
