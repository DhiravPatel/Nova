package repair

import (
	"context"
	"os/user"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
	"github.com/nova-desktop/nova/internal/updater"
)

type real struct {
	d       paths.Dirs
	version string
}

func newSystem(d paths.Dirs, version string) system { return real{d, version} }

func coreUID() (int, bool) {
	uid, _, err := setup.UID(setup.CoreAccount)
	return uid, err == nil
}

func (real) Account(name string) bool { _, err := user.Lookup(name); return err == nil }

func (real) Enabled(ctx context.Context, unit string) string {
	// It ends with an error for everything that is not on; the word counts.
	out, err := install.Run(ctx, 15*time.Second, nil, "/usr/bin/systemctl", "is-enabled", "--", unit)
	s := strings.TrimSpace(out)
	if s == "" && err != nil && strings.Contains(err.Error(), "No such file") {
		return "not-found"
	}
	return s
}

func (real) Disk(p ...string) string { return diskTrouble(p...) }

func (real) Unpack(ctx context.Context, pkg string, want []string, dir string) (map[string]string, error) {
	return updater.Unpack(ctx, pkg, want, dir)
}
func (real) Fetch(ctx context.Context) error { return updater.StartCheck(ctx, updater.OwnPackage) }
func (real) MakeAccounts(ctx context.Context) error {
	_, err := install.Run(ctx, time.Minute, nil, "/usr/bin/systemd-sysusers", "/usr/lib/sysusers.d/nova.conf")
	return err
}
func (r real) MakeFolders() error { return setup.Run(r.d) }
func (r real) GiveBack() error    { return install.GiveBack(r.d) }

func (real) Units(ctx context.Context, unmask, enable []string) error {
	if _, err := install.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if len(unmask) > 0 {
		if _, err := install.Systemctl(ctx, append([]string{"unmask", "--"}, unmask...)...); err != nil {
			return err
		}
	}
	if len(enable) > 0 {
		if _, err := install.Systemctl(ctx, append([]string{"enable", "--"}, enable...)...); err != nil {
			return err
		}
	}
	return nil
}

func (real) Restart(ctx context.Context, units []string) error {
	if units == nil {
		return install.Restart(ctx, nil)
	}
	// Parts that start on demand and single tasks are only renewed if they run.
	sockets, services := []string{"start", "--"}, []string{"try-restart", "--"}
	for _, u := range units {
		if strings.HasSuffix(u, ".socket") {
			sockets = append(sockets, u)
		} else if strings.HasSuffix(u, ".service") && !strings.HasPrefix(u, "nova-updater") {
			services = append(services, u)
		}
	}
	for _, l := range [][]string{sockets, services} {
		if len(l) > 2 {
			if _, err := install.Systemctl(ctx, l...); err != nil {
				return err
			}
		}
	}
	_, err := install.Systemctl(ctx, append([]string{"start", "--"}, install.Parts...)...)
	return err
}

func (r real) Healthy(ctx context.Context) error {
	return install.WaitHealthy(ctx, r.d, r.version, 45*time.Second)
}
