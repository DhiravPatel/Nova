// Package units speaks with systemd over D-Bus. Core reads with it, without
// any rights; the Privileged Helper changes with it. What a service means and
// whether the server depends on it is decided here, once for both.
package units

import (
	"path"
	"slices"
	"strings"
	"time"
)

// Unit is one unit of systemd with the facts that NOVA needs. Start lines and
// environments are left out on purpose, because they can contain secrets.
type Unit struct {
	Name        string
	Names       []string // aliases
	Description string
	Load        string // loaded, not-found, masked, error, bad-setting
	Active      string
	Sub         string
	Type        string   // simple, notify, oneshot, ...
	File        string   // of the definition
	FileState   string   // enabled, disabled, static, ...
	DropIns     []string // files with additions, in the order of their effect
	Stale       bool     // the files have changed since systemd read them
	Main        uint32
	Memory      uint64 // 0 if not measured
	Since       time.Time
	Ended       time.Time // of the last run
	Began       time.Time // the present or last run
	ExitCode    int
	ExitSignal  bool // ExitCode is the number of a signal
	Result      string
	Restarts    uint32
	Limit       bool // was started too often
	CanReload   bool
	Account     string
	Group       string // control group
	BusName     string
	Programs    []string // files that are started

	TriggeredBy, Triggers                             []string
	RequiredBy, BoundBy, ConsistsOf, RequisiteOf      []string
	Requires, Wants, BindsTo, Conflicts, ConflictedBy []string
	WantedBy                                          []string
	PropagatesStopTo, PropagatesReloadTo              []string
	Actions                                           []string // of the machine, for example reboot
	StopWhenGone                                      bool
}

// States of the life cycle, and two that systemd does not tell apart.
const (
	Off      = "off"
	Starting = "starting"
	Running  = "running"
	Failed   = "failed"
	Stopping = "stopping"
	Waits    = "waits" // starts when something asks for it
	Done     = "done"  // has done its work and ended
	Masked   = "masked"
)

// State gives the meaning. armed tells which triggers of the unit are active.
func (u *Unit) State(armed func(string) bool) string {
	switch u.Active {
	case "active", "reloading", "refreshing":
		if u.Sub == "exited" {
			return Done
		}
		return Running
	case "activating":
		return Starting // also between two attempts of a restart rule
	case "deactivating":
		return Stopping
	case "failed":
		return Failed
	}
	if u.Load == "masked" {
		return Masked
	}
	if armed != nil && slices.ContainsFunc(u.TriggeredBy, armed) {
		return Waits
	}
	if u.Type == "oneshot" && u.Result == "success" && !u.Ended.IsZero() {
		return Done
	}
	return Off
}

// Groups of the list.
const (
	Mine         = "mine"
	Applications = "applications"
	System       = "system"
	Personal     = "personal"
)

type knownT struct {
	id, group string
	names     []string // without .service; "x@" stands for all instances
}

// known services. Their names and explanations belong to the interface, under
// known.<id>.
var known = []knownT{
	{"nginx", Applications, []string{"nginx"}}, {"apache", Applications, []string{"apache2", "httpd"}}, {"caddy", Applications, []string{"caddy"}},
	{"haproxy", Applications, []string{"haproxy"}}, {"traefik", Applications, []string{"traefik"}}, {"varnish", Applications, []string{"varnish"}},
	{"postgres", Applications, []string{"postgresql", "postgresql@"}}, {"mysql", Applications, []string{"mysql", "mysqld", "mariadb"}},
	{"redis", Applications, []string{"redis-server", "redis", "valkey", "valkey-server"}}, {"mongodb", Applications, []string{"mongod", "mongodb"}},
	{"memcached", Applications, []string{"memcached"}}, {"elastic", Applications, []string{"elasticsearch", "opensearch"}}, {"rabbitmq", Applications, []string{"rabbitmq-server"}},
	{"docker", Applications, []string{"docker"}}, {"containerd", Applications, []string{"containerd"}}, {"podman", Applications, []string{"podman", "podman-auto-update"}},
	{"kubernetes", Applications, []string{"kubelet", "k3s", "k3s-agent", "microk8s"}}, {"libvirt", Applications, []string{"libvirtd", "virtqemud"}},
	{"php", Applications, []string{"php-fpm", "php8.1-fpm", "php8.2-fpm", "php8.3-fpm", "php8.4-fpm", "php8.5-fpm"}}, {"tomcat", Applications, []string{"tomcat9", "tomcat10", "tomcat"}},
	{"grafana", Applications, []string{"grafana-server"}}, {"prometheus", Applications, []string{"prometheus", "prometheus-node-exporter", "node_exporter", "alertmanager"}},
	{"jenkins", Applications, []string{"jenkins"}}, {"gitlab-runner", Applications, []string{"gitlab-runner"}}, {"postfix", Applications, []string{"postfix", "postfix@", "exim4", "sendmail"}},
	{"dovecot", Applications, []string{"dovecot"}}, {"samba", Applications, []string{"smbd", "nmbd", "smb"}}, {"nfs", Applications, []string{"nfs-server", "nfs-kernel-server"}},
	{"certbot", Applications, []string{"certbot", "certbot-renew"}}, {"fail2ban", Applications, []string{"fail2ban"}}, {"crowdsec", Applications, []string{"crowdsec"}}, {"minio", Applications, []string{"minio"}},
	{"supervisor", Applications, []string{"supervisor", "supervisord"}}, {"bind", Applications, []string{"named", "bind9"}}, {"dnsmasq", Applications, []string{"dnsmasq"}}, {"unbound", Applications, []string{"unbound"}},

	{"ssh", System, []string{"ssh", "sshd", "ssh@", "sshd@", "dropbear"}}, {"cron", System, []string{"cron", "crond", "cronie", "anacron"}}, {"at", System, []string{"atd"}},
	{"dbus", System, []string{"dbus", "dbus-broker"}}, {"polkit", System, []string{"polkit"}}, {"journald", System, []string{"systemd-journald", "systemd-journal-flush", "systemd-journal-catalog-update"}},
	{"logind", System, []string{"systemd-logind"}}, {"udevd", System, []string{"systemd-udevd", "systemd-udev-trigger", "systemd-udev-settle"}},
	{"networkd", System, []string{"systemd-networkd", "systemd-networkd-wait-online"}}, {"networkmanager", System, []string{"NetworkManager", "NetworkManager-dispatcher", "NetworkManager-wait-online"}}, {"networking", System, []string{"networking", "network"}},
	{"dhcp", System, []string{"dhcpcd", "isc-dhcp-client"}}, {"wifi", System, []string{"wpa_supplicant", "iwd"}}, {"modem", System, []string{"ModemManager"}}, {"resolved", System, []string{"systemd-resolved", "resolvconf"}},
	{"time", System, []string{"systemd-timesyncd", "chrony", "chronyd", "ntp", "ntpd", "ntpsec"}}, {"oomd", System, []string{"systemd-oomd", "earlyoom"}},
	{"rsyslog", System, []string{"rsyslog", "syslog-ng"}}, {"logrotate", System, []string{"logrotate"}}, {"firewall", System, []string{"ufw", "firewalld", "nftables", "iptables", "netfilter-persistent"}},
	{"apparmor", System, []string{"apparmor", "snapd.apparmor"}}, {"selinux", System, []string{"selinux-autorelabel", "setroubleshootd"}}, {"audit", System, []string{"auditd"}},
	{"updates", System, []string{"unattended-upgrades", "apt-daily", "apt-daily-upgrade", "dnf-automatic", "dnf-makecache", "packagekit"}}, {"snap", System, []string{"snapd", "snapd.seeded", "snapd.autoimport", "snapd.recovery-chooser-trigger", "snapd.core-fixup", "snapd.system-shutdown", "snapd.aa-prompt-listener", "snapd.snap-repair"}},
	{"firmware", System, []string{"fwupd", "fwupd-refresh"}}, {"cloud-init", System, []string{"cloud-init", "cloud-init-local", "cloud-config", "cloud-final", "cloud-init-network", "cloud-init-main"}},
	{"guest", System, []string{"qemu-guest-agent", "open-vm-tools", "vmtoolsd", "hv-kvp-daemon", "amazon-ssm-agent", "google-guest-agent", "walinuxagent", "waagent"}},
	{"vpn", System, []string{"tailscaled", "wg-quick@", "openvpn", "openvpn@", "openvpn-server@", "openvpn-client@", "strongswan", "strongswan-starter", "zerotier-one", "cloudflared"}},
	{"console", System, []string{"getty@", "serial-getty@", "console-getty", "console-setup", "keyboard-setup", "setvtrgb"}}, {"session", System, []string{"user@", "user-runtime-dir@"}},
	{"disks", System, []string{"udisks2", "smartd", "smartmontools", "multipathd", "lvm2-monitor", "lvm2-lvmpolld", "blk-availability", "mdmonitor", "e2scrub_reap", "e2scrub_all", "fstrim", "iscsid", "open-iscsi", "systemd-fsck@", "systemd-fsck-root", "systemd-growfs@", "systemd-remount-fs"}},
	{"boot", System, []string{"plymouth-quit", "plymouth-quit-wait", "plymouth-read-write", "plymouth-start", "finalrd", "grub-common", "grub-initrd-fallback", "kmod-static-nodes", "kmod", "systemd-modules-load", "systemd-binfmt", "systemd-random-seed", "systemd-sysctl", "systemd-tmpfiles-setup", "systemd-tmpfiles-clean", "systemd-tmpfiles-setup-dev", "systemd-tmpfiles-setup-dev-early", "systemd-sysusers", "systemd-update-utmp", "systemd-update-utmp-runlevel", "systemd-update-done", "systemd-user-sessions", "systemd-machine-id-commit", "systemd-hwdb-update", "ldconfig"}},
	{"crashes", System, []string{"apport", "apport-autoreport", "kdump-tools", "kdump", "abrtd", "systemd-coredump@"}}, {"statistics", System, []string{"sysstat", "sysstat-collect", "sysstat-summary", "irqbalance", "thermald", "tuned", "power-profiles-daemon", "motd-news", "ua-timer", "ubuntu-advantage", "update-notifier-download", "man-db", "dpkg-db-backup"}},
	{"nova", System, novaParts},
}

// novaParts are the units of the package, without .service. Other names that
// begin with "nova-" belong to somebody else.
var novaParts = []string{"nova-core", "nova-web", "nova-private", "nova-preview", "nova-helper", "nova-broker", "nova-sender", "nova-data", "nova-names", "nova-builder", "nova-builder@", "nova-builder-narrow", "nova-builder-narrow@", "nova-builder-border", "nova-setup", "nova-worker@", "nova-updater", "nova-updater-resume",
	"nova-updater-watch", "nova-updater-check@", "nova-entrance-return", "nova-firewall", "nova-safety", "nova-safety-boot"}

// TellsItself says that another part of NOVA reports the failure of this unit:
// the page of updates shows when the lists could not be fetched, and why.
func TellsItself(name string) bool { return stem(name) == "nova-updater-check@" }

// stem removes the kind and the instance: "x@y.service" becomes "x@".
func stem(name string) string {
	n := strings.TrimSuffix(name, path.Ext(name))
	if i := strings.IndexByte(n, '@'); i >= 0 {
		return n[:i+1]
	}
	return n
}

func lookup(names []string) *knownT {
	for _, n := range names {
		s := stem(n)
		for i := range known {
			if slices.Contains(known[i].names, s) {
				return &known[i]
			}
		}
	}
	return nil
}

func (u *Unit) all() []string { return append([]string{u.Name}, u.Names...) }

// Known names the explanation of a service, or "".
func (u *Unit) Known() string {
	if k := lookup(u.all()); k != nil {
		return k.id
	}
	return ""
}

// GroupOf sorts a service into the list.
func (u *Unit) GroupOf() string {
	if k := lookup(u.all()); k != nil {
		return k.group
	}
	if strings.HasPrefix(u.Name, "snap.") {
		return Applications
	}
	// Definitions in these folders were written by the people of this server,
	// not by packages.
	if d := path.Dir(u.File); d == "/etc/systemd/system" || d == "/usr/local/lib/systemd/system" || d == "/run/systemd/system" || d == "/run/systemd/transient" {
		return Mine
	}
	return System
}
