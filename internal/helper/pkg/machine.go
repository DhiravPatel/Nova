package pkg

import (
	"bufio"
	"context"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// machine is this server, seen with full rights.
type machine struct{}

func (machine) busy() string {
	if exists("/usr/bin/apt-get") {
		return holder("/var/lib/dpkg/lock-frontend", "/var/lib/dpkg/lock", "/var/lib/apt/lists/lock", "/var/cache/apt/archives/lock")
	}
	return holder("/usr/lib/sysimage/rpm/.rpm.lock", "/var/lib/rpm/.rpm.lock")
}

var watched = []string{"*.service", "docker-*.scope", "libpod-*.scope"}

// passing units come and go with people and with NOVA's own parts.
var passing = regexp.MustCompile(`^(user@|user-runtime-dir@|getty@|serial-getty@|session-|nova-|run-|systemd-(fsck|growfs|coredump)|packagekit|fwupd|apt-daily|unattended|dnf-|motd-news|man-db|update-notifier|ua-|esm-)`)

func (machine) running(ctx context.Context) ([]string, error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	l, err := b.Find(ctx, []string{"active"}, watched)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, u := range l {
		if u.Sub == "running" && !passing.MatchString(u.Name) {
			out = append(out, u.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (machine) broken(ctx context.Context, before []string) ([]string, error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	out := []string{}
	for end := time.Now().Add(45 * time.Second); ; {
		out = out[:0:0]
		coming := false
		for _, n := range before {
			u, err := b.Get(ctx, n, false)
			switch {
			case units.Missing(err):
				// A container is gone with its scope, and comes back with it
				// when its engine has started again.
				if strings.HasSuffix(n, ".scope") {
					coming = true
					out = append(out, n)
				}
				continue
			case err != nil:
				return nil, err
			case u.Load == "not-found" || u.Active == "active" || u.Active == "reloading":
				continue
			case u.Active == "activating" || u.Active == "deactivating":
				coming = true
				out = append(out, n)
			case u.Active == "failed":
				out = append(out, n)
			// One that ends when nobody asks for it is quiet and not broken.
			case u.Type != "dbus" && len(u.TriggeredBy) == 0 && strings.HasPrefix(u.FileState, "enabled"):
				out = append(out, n)
			}
		}
		if !coming || time.Now().After(end) {
			return out, nil
		}
		before = out // the others run
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// known reads the folders of systemd. Asking systemd for the same list keeps
// it busy for seconds.
func (machine) known(context.Context) ([]string, error) {
	out := []string{}
	for _, d := range []string{"/usr/lib/systemd/system", "/lib/systemd/system", "/etc/systemd/system", "/run/systemd/system", "/run/systemd/generator.late", "/usr/local/lib/systemd/system"} {
		l, err := os.ReadDir(d)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, f := range l {
			if strings.HasSuffix(f.Name(), ".service") {
				out = append(out, f.Name())
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (machine) runs(ctx context.Context, unit string) bool {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return false
	}
	defer b.Close()
	u, err := b.Get(ctx, unit, false)
	return err == nil && (u.Active == "active" || u.Active == "activating" || u.Active == "reloading")
}

func (machine) stop(ctx context.Context, unit string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_, err = b.Act(ctx, "StopUnit", unit)
	return err
}

// ports are the ones that services of the system listen on. Programs in
// people's sessions come and go by themselves.
func (machine) ports() ([]int, error) {
	l, err := ports.Scan()
	if err != nil {
		return nil, err
	}
	out := []int{}
	for _, e := range l {
		if (e.Unit.Kind == "service" || e.Unit.Kind == "system") && e.Port < 32768 && !slices.Contains(out, e.Port) {
			out = append(out, e.Port)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ssh asks the SSH server for its ports and opens a new connection to one.
func (machine) ssh(ctx context.Context) string {
	if !exists("/usr/sbin/sshd") {
		return ""
	}
	out := &outside.Tail{Most: 64 << 10}
	if err := outside.Child(ctx, nil, outside.Command{Path: "/usr/sbin/sshd", Args: []string{"-T"}}, nil, out); err != nil {
		return "failed" // it would not start with its settings
	}
	seen := []string{}
	for l := range strings.Lines(string(out.B)) {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "port "); ok {
			if n, err := strconv.Atoi(p); err == nil {
				seen = append(seen, strconv.Itoa(n))
			}
		}
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return ""
	}
	defer b.Close()
	up := false
	for _, n := range []string{"ssh.service", "sshd.service", "ssh.socket", "sshd.socket"} {
		if u, err := b.Get(ctx, n, false); err == nil && u.Active != "inactive" {
			up = true
		}
	}
	if !up {
		return "" // it is switched off on purpose
	}
	for range 5 {
		for _, p := range seen {
			c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("localhost", p))
			if err != nil {
				continue
			}
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			s, _ := bufio.NewReaderSize(c, 512).ReadString('\n')
			c.Close()
			if strings.HasPrefix(s, "SSH-") {
				return "ok"
			}
		}
		time.Sleep(time.Second)
	}
	return "failed"
}

type property struct {
	Name  string
	Value dbus.Variant
}
type start struct {
	Path   string
	Args   []string
	Ignore bool
}

// begin starts the run as a service of its own.
func begin(ctx context.Context, id string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_ = b.ResetFailed(ctx, runUnit)
	v := func(x any) dbus.Variant { return dbus.MakeVariant(x) }
	env := []string{}
	if r := os.Getenv("NOVA_DEV_ROOT"); r != "" {
		env = append(env, "NOVA_DEV_ROOT="+r)
	}
	return b.Transient(ctx, runUnit, []property{
		{"Description", v("NOVA: a change of packages")}, {"Type", v("exec")}, {"CollectMode", v("inactive-or-failed")},
		{"ExecStart", v([]start{{self, []string{self, RunRole, id}, false}})}, {"StandardInput", v("null")}, {"Environment", v(env)},
		// At a stop of the server the package manager is not interrupted;
		// only after this time nothing else helps.
		{"KillMode", v("mixed")}, {"TimeoutStopUSec", v(uint64(30 * time.Minute / time.Microsecond))}, {"SendSIGHUP", v(false)},
	}, []struct {
		Name  string
		Props []property
	}{})
}
