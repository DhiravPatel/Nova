package unit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"
)

type property struct {
	Name  string
	Value dbus.Variant
}

type extra struct {
	Name  string
	Props []property
}

type command struct {
	Path   string
	Args   []string
	Ignore bool
}

func bus() string {
	return "/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"
}

// linger makes sure that the person's own systemd stays without a sign-in.
// Every account may decide this for itself; without it all programs would end
// with the last SSH connection.
func linger(ctx context.Context) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	if _, err := os.Stat("/var/lib/systemd/linger/" + filepath.Base(u.Username)); err != nil {
		c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
		if err != nil {
			return err
		}
		defer c.Close()
		if err := c.Object("org.freedesktop.login1", "/org/freedesktop/login1").
			CallWithContext(ctx, "org.freedesktop.login1.Manager.SetUserLinger", 0, uint32(os.Getuid()), true, false).Err; err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		if _, err := os.Stat(bus()); err == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the account has no message bus")
}

func manager(ctx context.Context) (*dbus.Conn, dbus.BusObject, error) {
	c, err := dbus.Connect("unix:path="+bus(), dbus.WithContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	return c, c.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1"), nil
}

// systemd starts the keeper as a transient unit of the account's own manager.
func (u *Units) systemd(s Spec, dir, hand string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := linger(ctx); err != nil {
		return "", err
	}
	c, m, err := manager(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	name := "nova-part-" + s.ID + ".service"
	p := append(u.program(), dir)
	v := func(n string, x any) property { return property{n, dbus.MakeVariant(x)} }
	props := []property{
		v("Description", "NOVA: "+s.Title),
		v("Type", "exec"),
		v("ExecStart", []command{{p[0], p, false}}),
		v("Environment", append(keepEnv(), "NOVA_UNIT="+name, handVar+"="+hand)),
		v("WorkingDirectory", "/"),
		v("KillMode", "mixed"),
		v("TimeoutStopUSec", uint64((polite+3*time.Second)/time.Microsecond)),
		v("CollectMode", "inactive-or-failed"),
		v("OOMPolicy", "continue"),
		v("OOMScoreAdjust", int32(300)),
	}
	if s.Memory > 0 {
		props = append(props, v("MemoryMax", uint64(s.Memory)), v("MemorySwapMax", uint64(s.Memory)))
	}
	if s.Tasks > 0 {
		props = append(props, v("TasksMax", uint64(s.Tasks)))
	}
	if s.Once && s.Limit > 0 {
		// The keeper ends the program in time; this holds also without it.
		props = append(props, v("RuntimeMaxUSec", uint64((s.Limit+polite+10*time.Second)/time.Microsecond)))
	}
	if s.Weight > 0 {
		props = append(props, v("CPUWeight", uint64(s.Weight)), v("IOWeight", uint64(s.Weight)))
	}
	if s.Nice > 0 {
		props = append(props, v("Nice", int32(min(s.Nice, 19))))
	}
	if s.Low {
		props = append(props, v("CPUWeight", uint64(30)), v("IOWeight", uint64(30)))
	}
	const iface = "org.freedesktop.systemd1.Manager."
	_ = m.CallWithContext(ctx, iface+"ResetFailedUnit", 0, name).Err
	var job dbus.ObjectPath
	if err := m.CallWithContext(ctx, iface+"StartTransientUnit", 0, name, "fail", props, []extra{}).Store(&job); err != nil {
		return "", fmt.Errorf("systemd: %w", err)
	}
	return name, nil
}

func stopUnit(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, m, err := manager(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return m.CallWithContext(ctx, "org.freedesktop.systemd1.Manager.KillUnit", 0, name, "all", int32(9)).Err
}
