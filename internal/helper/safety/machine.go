package safety

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

const (
	timerUnit  = "nova-safety"      // .timer and .service, only in the memory of systemd
	bootUnit   = "nova-safety-boot" // a file that exists only while a change waits
	unitFolder = "/etc/systemd/system"
)

// Linux is the real Machine.
type Linux struct {
	// Program is called with "safety-return", and with "start" behind it at
	// the start of the machine.
	Program string
	// Name replaces nova-safety in tests, Env is passed on in tests.
	Name string
	Env  []string
}

func machine() Machine {
	p, err := os.Executable()
	if err != nil {
		p = "/usr/bin/nova"
	}
	return &Linux{Program: p}
}

func (m *Linux) names() (timer, boot string) {
	if m.Name != "" {
		return m.Name, m.Name + "-boot"
	}
	return timerUnit, bootUnit
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
}

func (m *Linux) bootFile() string {
	env := ""
	for _, e := range m.Env {
		env += "Environment=" + strings.ReplaceAll(quote(e), "$$", "$") + "\n"
	}
	return `# Written by NOVA. It exists only while a change waits for its confirmation,
# and puts the state from before back if the server is started again.
[Unit]
Description=NOVA safety timer: puts the state from before back at the start
DefaultDependencies=no
After=local-fs.target
Before=network-pre.target sysinit.target shutdown.target
Wants=network-pre.target
Conflicts=shutdown.target

[Service]
Type=oneshot
` + env + `ExecStart=` + quote(m.Program) + ` safety-return start
TimeoutStartSec=60
`
}

type property struct {
	Name  string
	Value dbus.Variant
}
type aux struct {
	Name  string
	Props []property
}
type start struct {
	Path   string
	Args   []string
	Ignore bool
}
type monotonic struct {
	Base string
	Usec uint64
}

// clocks are the moments at which the timer runs out, up after systemd started.
// Each time systemd reads its definitions again, for example because a package
// is installed, it counts OnActiveSec from the beginning, so that the old state
// would come back later and later. OnStartupSec names a fixed moment. But a
// moment that passes while systemd reads is skipped; for that there is the
// other one.
func clocks(up, d time.Duration) []monotonic {
	return []monotonic{{"OnStartupSec", uint64((up + d).Microseconds())}, {"OnActiveSec", uint64((d + 5*time.Second).Microseconds())}}
}

// uptime is the time since systemd started, by the clock that nobody can set.
func uptime(ctx context.Context, b *units.Bus) (time.Duration, error) {
	var x dbus.Variant
	err := b.Conn().Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1").CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0,
		"org.freedesktop.systemd1.Manager", "UserspaceTimestampMonotonic").Store(&x)
	if err != nil {
		return 0, err
	}
	began, ok := x.Value().(uint64)
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		return 0, err
	}
	up := time.Duration(now.Nano()) - time.Duration(began)*time.Microsecond
	if !ok || up < 0 {
		return 0, errors.New("the start of systemd is not known")
	}
	return up, nil
}

func v(x any) dbus.Variant { return dbus.MakeVariant(x) }

// Arm starts a timer that belongs to systemd and writes the unit for a start
// of the machine.
func (m *Linux) Arm(ctx context.Context, d time.Duration) error {
	timer, boot := m.names()
	// First the part that has to survive a power cut.
	want := filepath.Join(unitFolder, "sysinit.target.wants")
	if err := os.MkdirAll(want, 0o755); err != nil {
		return err
	}
	file := filepath.Join(unitFolder, boot+".service")
	if err := Place(file, []byte(m.bootFile()), 0o644, 0, 0); err != nil {
		return err
	}
	link := filepath.Join(want, boot+".service")
	_ = os.Remove(link)
	if err := os.Symlink(file, link); err != nil {
		return err
	}
	if err := SyncDir(want); err != nil {
		return err
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_ = b.Queue(ctx, "StopUnit", timer+".timer")
	for _, n := range []string{timer + ".timer", timer + ".service"} {
		_ = b.ResetFailed(ctx, n) // of an earlier change
	}
	up, err := uptime(ctx, b)
	if err != nil {
		return err
	}
	service := []property{{"Description", v("NOVA safety timer: puts the state from before back")}, {"Type", v("oneshot")}, {"CollectMode", v("inactive-or-failed")},
		{"ExecStart", v([]start{{m.Program, []string{m.Program, "safety-return"}, false}})}}
	if len(m.Env) > 0 {
		service = append(service, property{"Environment", v(m.Env)})
	}
	props := []property{{"Description", v("NOVA safety timer")}, {"CollectMode", v("inactive-or-failed")}, {"RemainAfterElapse", v(false)}, {"AccuracyUSec", v(uint64(100_000))},
		{"TimersMonotonic", v(clocks(up, d))}}
	for try := 0; ; try++ {
		err = b.Transient(ctx, timer+".timer", props, []aux{{timer + ".service", service}})
		var e dbus.Error
		if err == nil || try > 20 || !errors.As(err, &e) || !strings.HasSuffix(e.Name, "UnitExists") {
			break
		}
		time.Sleep(100 * time.Millisecond) // the one before is still being removed
	}
	if err != nil {
		return err
	}
	u, err := b.Get(ctx, timer+".timer", false)
	if err != nil {
		return err
	}
	if u.Active != "active" {
		return fmt.Errorf("the timer is %s", u.Active)
	}
	return nil
}

func (m *Linux) Disarm(ctx context.Context) error {
	timer, boot := m.names()
	var out error
	for _, p := range []string{filepath.Join(unitFolder, "sysinit.target.wants", boot+".service"), filepath.Join(unitFolder, boot+".service")} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			out = errors.Join(out, err)
		}
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return errors.Join(out, err)
	}
	defer b.Close()
	// If the timer stays by mistake, it finds nothing to do.
	if err := b.Queue(ctx, "StopUnit", timer+".timer"); err != nil && !units.Missing(err) {
		out = errors.Join(out, err)
	}
	return out
}

// Load has systemd read its definitions again.
func (m *Linux) Load(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	return b.Reload(ctx)
}

// Unit does not wait for the job: during the start of the machine the job is
// only carried out after this program has ended.
func (m *Linux) Unit(ctx context.Context, name string, again bool) error {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_ = b.ResetFailed(ctx, name)
	if again {
		return b.Queue(ctx, "RestartUnit", name)
	}
	return b.Queue(ctx, "StartUnit", name)
}

// Proof looks for a sign-in after a moment, by SSH or at the console. systemd
// notes them all; a connection from before the change does not count, because
// the kernel keeps it alive even if no new one were possible.
func (m *Linux) Proof(ctx context.Context, after time.Time) (string, error) {
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return "", err
	}
	defer c.Close()
	const login = "org.freedesktop.login1"
	var l []struct {
		ID   string
		UID  uint32
		User string
		Seat string
		Path dbus.ObjectPath
	}
	if err := c.Object(login, "/org/freedesktop/login1").CallWithContext(ctx, login+".Manager.ListSessions", 0).Store(&l); err != nil {
		return "", err
	}
	for _, s := range l {
		var p map[string]dbus.Variant
		if c.Object(login, s.Path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, login+".Session").Store(&p) != nil {
			continue // it has just ended
		}
		str := func(k string) string { x, _ := p[k].Value().(string); return x }
		at, _ := p["Timestamp"].Value().(uint64)
		if how := witness(str("Class"), str("Service"), str("TTY"), s.Seat, str("State")); how != "" && time.UnixMicro(int64(at)).After(after) {
			return how + " by " + s.User, nil
		}
	}
	return "", nil
}

// witness tells which sign-ins prove that a person can get in. Work that the
// server starts by itself (cron, su) does not.
func witness(class, service, tty, seat, state string) string {
	switch {
	case class != "user" || state == "closing":
		return ""
	case service == "sshd" || service == "ssh" || service == "dropbear":
		return "SSH"
	case service == "login" && (seat != "" || strings.HasPrefix(tty, "tty") || strings.HasPrefix(tty, "hvc") || strings.HasPrefix(tty, "/dev/tty")):
		return "console"
	}
	return ""
}

// Run is `nova safety-return [start]`, called by systemd.
func Run(ctx context.Context, args []string) error {
	if os.Getuid() != 0 {
		return fault.New(403, "ROOT-ONLY", "This works only with root rights.", "Run it with sudo.")
	}
	early := len(args) > 0 && args[0] == "start"
	return Here().Settle(ctx, early)
}
