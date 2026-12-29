package diag

import (
	"context"

	"github.com/godbus/dbus/v5"
)

// clock asks systemd whether the time was compared with a time source.
func clock(ctx context.Context) Link {
	l := Link{ID: "clock", State: Unknown, Finding: "unknown"}
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return l
	}
	defer c.Close()
	var v dbus.Variant
	err = c.Object("org.freedesktop.timedate1", "/org/freedesktop/timedate1").
		CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.freedesktop.timedate1", "NTPSynchronized").Store(&v)
	if err != nil {
		return l
	}
	if yes, ok := v.Value().(bool); ok {
		l.State, l.Finding = Warn, "not-compared"
		if yes {
			l.State, l.Finding = OK, "compared"
		}
	}
	return l
}
