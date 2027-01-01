package pkg

import (
	"context"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// The system's own mechanisms for automatic updates are only read here. Their
// settings are files, and writing these is no action of the closed list.

var setting = regexp.MustCompile(`^(\S+?)(::)? "(.*)";$`)

// automatic reads unattended-upgrades.
func (a *apt) automatic(ctx context.Context, there bool) pkgapi.Auto {
	out := pkgapi.Auto{Mechanism: "unattended-upgrades", Package: "unattended-upgrades", Installed: there, Skips: []string{}, Last: []string{}, Unit: "apt-daily-upgrade.timer"}
	if !there {
		return out
	}
	s, err := a.s.ask(ctx, aptConfig, "dump")
	if err != nil {
		return out
	}
	readAuto(s, &out)
	on, next := timer(ctx, out.Unit)
	out.On = out.On && on
	if out.On {
		out.NextAt = next
	}
	readAutoLog(a.tail("/var/log/unattended-upgrades/unattended-upgrades.log", 512<<10), &out)
	return out
}

func readAuto(s string, out *pkgapi.Auto) {
	origins := []string{}
	for l := range strings.Lines(s) {
		m := setting.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil || m[3] == "" {
			continue
		}
		yes := m[3] == "true" || m[3] == "1" || m[3] == "yes"
		switch strings.ToLower(m[1]) {
		case "apt::periodic::unattended-upgrade":
			out.On = m[3] != "0"
		case "apt::periodic::enable":
			if m[3] == "0" {
				defer func() { out.On = false }()
			}
		case "unattended-upgrade::allowed-origins", "unattended-upgrade::origins-pattern":
			origins = append(origins, m[3])
		case "unattended-upgrade::package-blacklist":
			out.Skips = append(out.Skips, m[3])
		case "unattended-upgrade::automatic-reboot":
			out.Restart = yes
		case "unattended-upgrade::automatic-reboot-time":
			out.RestartAt = m[3]
		}
	}
	out.Which = pkgapi.Security
	for _, o := range origins {
		low := strings.ToLower(o)
		if strings.HasSuffix(low, "-updates") || strings.HasSuffix(low, "label=debian") || strings.HasSuffix(low, "-proposed") || strings.HasSuffix(low, "-backports") {
			out.Which = "all"
		}
	}
	if !slices.ContainsFunc(origins, func(o string) bool { return strings.Contains(strings.ToLower(o), "security") }) {
		out.Which = "custom"
	}
}

// readAutoLog looks at the last run in the log of unattended-upgrades.
func readAutoLog(s string, out *pkgapi.Auto) {
	i := strings.LastIndex(s, "Starting unattended upgrades script")
	if i < 0 {
		return
	}
	i = strings.LastIndexByte(s[:i], '\n') + 1
	run := s[i:]
	if len(run) >= 19 {
		if t, err := time.ParseInLocation(time.DateTime, run[:19], time.Local); err == nil {
			out.LastAt = t
		}
	}
	for l := range strings.Lines(run) {
		if _, v, ok := strings.Cut(l, "Packages that will be upgraded: "); ok {
			out.Last = strings.Fields(v)
		}
	}
	if strings.Contains(run, " ERROR ") || strings.Contains(run, "Installing the upgrades failed") {
		out.Failed = cause(run)
	}
}

func cause(s string) string {
	switch {
	case strings.Contains(s, "No space left") || strings.Contains(s, "free space"):
		return "disk"
	case strings.Contains(s, "dpkg --configure -a") || strings.Contains(s, "interrupted"):
		return "interrupted"
	case strings.Contains(s, "fetch") || strings.Contains(s, "resolving") || strings.Contains(s, "connect"):
		return "sources"
	}
	return "unknown"
}

// automatic reads dnf-automatic.
func (d *dnf) automatic(ctx context.Context, there bool) pkgapi.Auto {
	out := pkgapi.Auto{Mechanism: "dnf-automatic", Package: "dnf-automatic", Installed: there, Skips: []string{}, Last: []string{}, Unit: "dnf-automatic.timer"}
	if !there {
		return out
	}
	conf := map[string]string{}
	for l := range strings.Lines(d.at.read("/etc/dnf/automatic.conf")) {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && !strings.HasPrefix(k, "#") {
			conf[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	out.Which = "all"
	if conf["upgrade_type"] == "security" {
		out.Which = pkgapi.Security
	}
	out.Restart = conf["reboot"] != "" && conf["reboot"] != "never"
	on, next := timer(ctx, out.Unit)
	out.On = on && (conf["apply_updates"] == "yes" || conf["apply_updates"] == "true" || conf["apply_updates"] == "1")
	if other, n := timer(ctx, "dnf-automatic-install.timer"); other { // installs whatever the file says
		out.On, out.Unit, next = true, "dnf-automatic-install.timer", n
	}
	if out.On {
		out.NextAt = next
	}
	for l := range strings.Lines(d.at.read("/etc/dnf/dnf.conf")) {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && (strings.TrimSpace(k) == "excludepkgs" || strings.TrimSpace(k) == "exclude") {
			out.Skips = append(out.Skips, strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' })...)
		}
	}
	return out
}

// timer asks systemd whether a timer is armed, and when it fires.
func timer(ctx context.Context, unit string) (bool, time.Time) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return false, time.Time{}
	}
	defer b.Close()
	u, err := b.Get(ctx, unit, false)
	if err != nil || u.Active != "active" {
		return false, time.Time{}
	}
	const systemd = "org.freedesktop.systemd1"
	var p dbus.ObjectPath
	var x dbus.Variant
	if b.Conn().Object(systemd, "/org/freedesktop/systemd1").CallWithContext(ctx, systemd+".Manager.GetUnit", 0, unit).Store(&p) == nil {
		_ = b.Conn().Object(systemd, p).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, systemd+".Timer", "NextElapseUSecRealtime").Store(&x)
	}
	usec, _ := x.Value().(uint64)
	if usec == 0 || usec == 1<<64-1 {
		return true, time.Time{}
	}
	return true, time.UnixMicro(int64(usec)) //nolint:gosec // a time
}

// tail reads the end of a file that may be long.
func (r at) tail(p string, most int64) string {
	f, err := os.Open(r.path(p))
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > most {
		_, _ = f.Seek(-most, io.SeekEnd)
	}
	b, _ := io.ReadAll(io.LimitReader(f, most))
	return string(b)
}
