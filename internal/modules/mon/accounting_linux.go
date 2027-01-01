package mon

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// accounting asks systemd for the traffic of services. systemd only counts it
// for services whose definition says IPAccounting=yes; for the others nobody
// knows it, and the page says so. Used by the collector only.
type accounting struct {
	c      *dbus.Conn
	askAt  time.Duration
	counts map[string]bool // units that are counted
	failed time.Duration
}

const (
	systemd = "org.freedesktop.systemd1"
	// Whether a service is counted changes rarely.
	askEvery = 10 * time.Minute
)

// unitPath is the place of a unit on the bus.
func unitPath(unit string) dbus.ObjectPath {
	var b strings.Builder
	for i := 0; i < len(unit); i++ {
		c := unit[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' && i > 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "_%02x", c)
	}
	return dbus.ObjectPath("/org/freedesktop/systemd1/unit/" + b.String())
}

func (a *accounting) fill(ctx context.Context, gs []meter.Group, clock time.Duration) {
	if a.failed > 0 && clock-a.failed < askEvery {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if a.c == nil {
		c, err := dbus.ConnectSystemBus()
		if err != nil {
			a.failed = clock
			return
		}
		a.c, a.askAt, a.failed = c, 0, 0
	}
	ask := a.askAt == 0 || clock-a.askAt >= askEvery
	if ask {
		a.askAt, a.counts = clock, map[string]bool{}
	}
	get := func(unit, name string) (any, bool) {
		var v dbus.Variant
		err := a.c.Object(systemd, unitPath(unit)).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, systemd+".Service", name).Store(&v)
		return v.Value(), err == nil
	}
	for i := range gs {
		u := procs.UnitOf(gs[i].Path)
		if u.Kind != "service" || !strings.HasSuffix(u.Name, ".service") {
			continue
		}
		if ask {
			if yes, ok := get(u.Name, "IPAccounting"); ok && yes == true {
				a.counts[u.Name] = true
			}
		}
		if !a.counts[u.Name] {
			continue
		}
		in, ok1 := get(u.Name, "IPIngressBytes")
		out, ok2 := get(u.Name, "IPEgressBytes")
		x, ok3 := in.(uint64)
		y, ok4 := out.(uint64)
		if ok1 && ok2 && ok3 && ok4 && x != math.MaxUint64 && y != math.MaxUint64 {
			gs[i].In, gs[i].Out, gs[i].Net = x, y, true
		}
	}
	if ctx.Err() != nil || !a.c.Connected() {
		a.close()
		a.failed = clock
	}
}

func (a *accounting) close() {
	if a.c != nil {
		_ = a.c.Close()
		a.c = nil
	}
}
