package session

import (
	"context"
	"fmt"

	"github.com/godbus/dbus/v5"
)

// startUnit asks systemd over its own interface and waits for the result.
func startUnit(ctx context.Context, unit string) error {
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer c.Close()
	const mgr = "org.freedesktop.systemd1.Manager"
	if err := c.AddMatchSignalContext(ctx, dbus.WithMatchInterface(mgr), dbus.WithMatchMember("JobRemoved")); err != nil {
		return err
	}
	ch := make(chan *dbus.Signal, 64)
	c.Signal(ch)
	o := c.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	if err := o.CallWithContext(ctx, mgr+".Subscribe", 0).Err; err != nil {
		return err
	}
	var job dbus.ObjectPath
	if err := o.CallWithContext(ctx, mgr+".StartUnit", 0, unit, "replace").Store(&job); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, ok := <-ch:
			if !ok {
				return fmt.Errorf("systemd closed the connection")
			}
			if len(s.Body) != 4 || s.Body[1] != job {
				continue
			}
			if r, _ := s.Body[3].(string); r != "done" {
				return fmt.Errorf("%s: %s", unit, r)
			}
			return nil
		}
	}
}
