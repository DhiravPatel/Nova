package svc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Power restarts the machine or switches it off.
type Power struct {
	Action string `json:"action"` // restart or off
	// Look only says what stands in the way.
	Look bool `json:"look,omitempty"`
}

// Hindrance is something that must not be interrupted.
type Hindrance struct {
	Who string `json:"who"`
	Why string `json:"why"`
}

type Powered struct {
	Hindrances []Hindrance `json:"hindrances"`
}

var packageLocks = []string{"/var/lib/dpkg/lock-frontend", "/var/lib/dpkg/lock", "/usr/lib/sysimage/rpm/.rpm.lock", "/var/lib/rpm/.rpm.lock"}

// updating are units that change the system or NOVA while they run.
var updating = []string{"nova-updater.service", "nova-updater-resume.service", "packagekit-offline-update.service", "dpkg-configure.service"}

func (a *actor) power(ctx context.Context, in Power) (Powered, error) {
	out := Powered{Hindrances: []Hindrance{}}
	if in.Action != "restart" && in.Action != "off" {
		return out, fault.Invalid("action", "Choose restart or switch off.")
	}
	l, err := a.hindrances(ctx)
	out.Hindrances = l
	if err != nil || in.Look {
		return out, err
	}
	if len(l) > 0 {
		f := fault.Spec("SVC-13-E1").With("who", l[0].Who)
		f.Next = "Wait until “" + l[0].Who + "” has ended."
		return out, f
	}
	syscall.Sync()
	return out, a.last(ctx, in.Action)
}

// hindrances asks whoever could be damaged, immediately before.
func (a *actor) hindrances(ctx context.Context) ([]Hindrance, error) {
	out := []Hindrance{}
	for _, p := range a.locks {
		if who := holder(p); who != "" {
			out = append(out, Hindrance{who, "Packages are being installed or removed."})
			break
		}
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return out, err
	}
	defer b.Close()
	busy, err := b.Find(ctx, []string{"active", "activating"}, updating)
	if err != nil {
		return out, err
	}
	for _, u := range busy {
		out = append(out, Hindrance{u.Name, "It changes the system."})
	}
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return out, units.Silent(err)
	}
	defer c.Close()
	var held []struct {
		What, Who, Why, Mode string
		UID, PID             uint32
	}
	if err := c.Object(login, "/org/freedesktop/login1").CallWithContext(ctx, login+".Manager.ListInhibitors", 0).Store(&held); err != nil {
		return out, units.Silent(err)
	}
	for _, h := range held {
		if strings.HasPrefix(h.Mode, "block") && slices.Contains(strings.Split(h.What, ":"), "shutdown") {
			out = append(out, Hindrance{short(h.Who), short(h.Why)})
		}
	}
	return out, nil
}

func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = strings.ToValidUTF8(s[:120], "") + "…"
	}
	return s
}

const login = "org.freedesktop.login1"

// last is the last call. The manager of sessions ends everything in order;
// if it does not answer, systemd does the same by itself.
func last(ctx context.Context, action string) error {
	method, target := "Reboot", "reboot.target"
	if action == "off" {
		method, target = "PowerOff", "poweroff.target"
	}
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err == nil {
		defer c.Close()
		if err = c.Object(login, "/org/freedesktop/login1").CallWithContext(ctx, login+".Manager."+method, 0, false).Err; err == nil {
			return nil
		}
	}
	b, berr := units.OpenRoot(ctx)
	if berr != nil {
		return units.Silent(err)
	}
	defer b.Close()
	return units.Silent(b.Conn().Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1").
		CallWithContext(ctx, "org.freedesktop.systemd1.Manager.StartUnit", 0, target, "replace-irreversibly").Err)
}

// holder names the program that holds a lock of the package manager.
func holder(p string) string {
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	l := syscall.Flock_t{Type: syscall.F_WRLCK}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &l); err != nil || l.Type == syscall.F_UNLCK {
		return ""
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(l.Pid)), "comm"))
	if err != nil {
		return "another program"
	}
	return strings.TrimSpace(string(b))
}
