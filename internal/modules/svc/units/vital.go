package units

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/godbus/dbus/v5"
)

// Classes of vital services.
const (
	SSH     = "ssh"
	Network = "network"
	Names   = "names"
	Time    = "time"
	Core    = "core"   // the system's own parts: nobody could take a mistake back
	Nova    = "nova"   // the timer itself lives here
	Chosen  = "chosen" // protected by the people of this server
)

// Never tells which classes NOVA does not touch at all. The others may be
// restarted with the safety timer.
func Never(class string) bool { return class == Core || class == Nova }

type vitalT struct {
	class    string
	names    []string // stems, as in known
	programs []string // names of started files and of running programs
	bus      []string
}

var vital = []vitalT{
	{SSH, []string{"ssh", "sshd", "ssh@", "sshd@", "dropbear", "ssh-unix-local", "sshd-unix-local"}, []string{"sshd", "dropbear"}, nil},
	{Network, []string{"NetworkManager", "systemd-networkd", "systemd-networkd-wait-online", "systemd-networkd-persistent-storage", "NetworkManager-wait-online", "NetworkManager-dispatcher", "networking", "network", "dhcpcd", "wpa_supplicant", "iwd", "connman", "wicked", "ifup@", "netplan-ovs-cleanup",
		"ufw", "firewalld", "nftables", "iptables", "ip6tables", "netfilter-persistent",
		"wg-quick@", "tailscaled", "openvpn", "openvpn@", "openvpn-server@", "openvpn-client@", "strongswan", "strongswan-starter", "zerotier-one", "cloudflared"},
		[]string{"NetworkManager", "systemd-networkd", "systemd-network", "dhclient", "dhcpcd", "wpa_supplicant", "iwd", "tailscaled", "openvpn", "zerotier-one", "cloudflared", "firewalld", "charon-systemd"},
		[]string{"org.freedesktop.NetworkManager", "org.freedesktop.network1", "fi.w1.wpa_supplicant1", "org.fedoraproject.FirewallD1"}},
	{Names, []string{"systemd-resolved", "resolvconf"}, []string{"systemd-resolved", "systemd-resolve"}, []string{"org.freedesktop.resolve1"}},
	{Time, []string{"systemd-timesyncd", "chrony", "chronyd", "ntp", "ntpd", "ntpsec"}, []string{"systemd-timesyncd", "systemd-timesyn", "chronyd", "ntpd"}, []string{"org.freedesktop.timesync1"}},
	{Core, []string{"dbus", "dbus-broker", "polkit", "user@", "user-runtime-dir@", "getty@", "serial-getty@", "console-getty", "container-getty@", "emergency", "rescue", "init"},
		[]string{"dbus-daemon", "dbus-broker-launch", "dbus-broker-lau", "dbus-broker", "polkitd", "agetty"},
		[]string{"org.freedesktop.DBus", "org.freedesktop.systemd1", "org.freedesktop.login1", "org.freedesktop.PolicyKit1"}},
	{Nova, novaParts, nil, nil},
}

// Vital says whether the server depends on a unit, and by which class. It
// looks at every name, at the service's place on the message bus, at the files
// that it starts and at the programs that run in it, so that neither an alias
// nor a new name hides it. running may be nil.
func Vital(u *Unit, running []string, self string) string {
	hit := ""
	for _, v := range vital {
		if slices.ContainsFunc(u.all(), func(n string) bool { return slices.Contains(v.names, stem(n)) }) ||
			slices.Contains(v.bus, u.BusName) && u.BusName != "" ||
			slices.ContainsFunc(u.Programs, func(p string) bool { return slices.Contains(v.programs, path.Base(p)) }) ||
			slices.ContainsFunc(running, func(p string) bool { return slices.Contains(v.programs, p) }) {
			if hit == "" || Never(v.class) {
				hit = v.class
			}
		}
	}
	if hit != "" {
		return hit
	}
	for _, n := range u.all() {
		switch path.Ext(n) {
		case ".target", ".slice", ".scope", ".mount", ".swap", ".device":
			return Core
		}
		if strings.HasPrefix(n, "systemd-") || strings.HasPrefix(n, "initrd-") || n == "nova.slice" {
			return Core
		}
	}
	for _, p := range u.Programs {
		if strings.HasPrefix(p, "/usr/lib/systemd/") || strings.HasPrefix(p, "/lib/systemd/") {
			return Core
		}
		if self != "" && p == self {
			return Nova
		}
	}
	return ""
}

// Look finds a unit by any of its names. nil means that it does not exist.
type Look func(name string) *Unit

// Judge is asked for the class of one unit.
type Judge func(*Unit) string

// Effect is what an action does to the server besides its target.
type Effect struct {
	// Class is the strongest protection of all units that are concerned, By
	// the unit that has it.
	Class string
	By    string
	// Others are running units that stop or start again as well.
	Others []string
	// Machine is set if the machine itself would stop or restart.
	Machine bool
}

func (e *Effect) add(class, by string) {
	if class != "" && (e.Class == "" || Never(class) && !Never(e.Class)) {
		e.Class, e.By = class, by
	}
}

// most units are followed. With more, the action counts as one on the core of
// the system, because what lies behind them is not known.
const most = 2000

// EffectOf follows the relations of systemd: what stops together with a unit,
// and what a start pushes away.
func EffectOf(u *Unit, action string, look Look, judge Judge) Effect {
	var e Effect
	e.add(judge(u), u.Name)
	alive := func(x *Unit) bool { return x.Active != "inactive" && x.Active != "failed" && x.Active != "" }
	seen, pulled := map[string]bool{u.Name: true}, map[string]bool{u.Name: true}
	stops := func(from *Unit) {
		for q := []*Unit{from}; len(q) > 0 && len(seen) < most; q = q[1:] {
			x := q[0]
			for _, n := range slices.Concat(x.RequiredBy, x.BoundBy, x.ConsistsOf, x.RequisiteOf, x.PropagatesStopTo) {
				if seen[n] {
					continue
				}
				seen[n] = true
				if o := look(n); o != nil && alive(o) {
					seen[o.Name] = true
					e.add(judge(o), o.Name)
					e.Others = append(e.Others, o.Name)
					q = append(q, o)
				}
			}
		}
	}
	switch action {
	case "stop", "restart":
		stops(u)
	case "reload":
		for _, n := range u.PropagatesReloadTo {
			if o := look(n); o != nil && alive(o) {
				e.add(judge(o), o.Name)
				e.Others = append(e.Others, o.Name)
			}
		}
	}
	if action == "start" || action == "restart" {
		for q := []*Unit{u}; len(q) > 0 && len(pulled) < most; q = q[1:] {
			x := q[0]
			if len(x.Actions) > 0 {
				e.Machine = true
			}
			for _, n := range slices.Concat(x.Conflicts, x.ConflictedBy) {
				if o := look(n); o != nil && alive(o) && o.Name != u.Name && !seen[o.Name] {
					seen[o.Name] = true
					e.add(judge(o), o.Name)
					e.Others = append(e.Others, o.Name)
					stops(o)
				}
			}
			for _, n := range slices.Concat(x.Requires, x.Wants, x.BindsTo) {
				if pulled[n] {
					continue
				}
				pulled[n] = true
				if o := look(n); o != nil && !alive(o) {
					q = append(q, o)
				}
			}
		}
	}
	if len(seen) >= most || len(pulled) >= most {
		e.add(Core, u.Name)
	}
	return e
}

// Judged completes a judge: a socket or path that starts a vital service is as
// vital as the service.
func Judged(look Look, base Judge) Judge {
	return func(u *Unit) string {
		if c := base(u); c != "" {
			return c
		}
		if x := path.Ext(u.Name); x == ".socket" || x == ".path" {
			for _, n := range u.Triggers {
				if o := look(n); o != nil {
					if c := base(o); c != "" {
						return c
					}
				}
			}
		}
		return ""
	}
}

// Controllable tells which kinds of units NOVA starts and stops, and which
// characters a name may have.
func Controllable(name string) bool {
	switch path.Ext(name) {
	case ".service", ".socket", ".timer", ".path":
	default:
		return false
	}
	if len(name) > 255 || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") || strings.Contains(name, "@.") {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(`:-_.\@`, c) >= 0) {
			return false
		}
	}
	return true
}

// Resolve finds an existing unit by any of its names. Definitions that were
// never loaded are read; an instance that nobody has made is not.
func (b *Bus) Resolve(ctx context.Context, name string) (*Unit, error) {
	if !Controllable(name) {
		return nil, ErrNoUnit
	}
	u, err := b.Get(ctx, name, false)
	if errors.Is(err, ErrNoUnit) || err == nil && u.Load == "not-found" {
		files, ferr := b.Files(ctx, []string{name})
		if ferr != nil {
			return nil, ferr
		}
		if _, ok := files[name]; !ok {
			return nil, ErrNoUnit
		}
		u, err = b.Get(ctx, name, true)
	}
	if err != nil {
		return nil, err
	}
	if u.Load == "not-found" {
		return nil, ErrNoUnit
	}
	if !Controllable(u.Name) {
		return nil, ErrNoUnit
	}
	return u, nil
}

// Lookup remembers the units of one question. The error of a failed look is
// kept, so that a decision about protection is never made on half of the
// relations.
type Lookup struct {
	b    *Bus
	ctx  context.Context
	seen map[string]*Unit
	Err  error
}

func (b *Bus) Lookup(ctx context.Context) *Lookup {
	return &Lookup{b: b, ctx: ctx, seen: map[string]*Unit{}}
}

func (l *Lookup) Unit(name string) *Unit {
	if u, ok := l.seen[name]; ok {
		return u
	}
	u, err := l.b.Get(l.ctx, name, false)
	if errors.Is(err, ErrNoUnit) { // not in memory, but a start would load it
		u, err = l.b.Get(l.ctx, name, true)
	}
	if err != nil && !errors.Is(err, ErrNoUnit) {
		l.Err = errors.Join(l.Err, err)
	}
	if err != nil {
		u = nil
	}
	l.seen[name] = u
	if u != nil {
		for _, n := range u.all() {
			l.seen[n] = u
		}
	}
	return u
}

// Args reads the start line of a service. Only the helper asks for it, to find
// out which settings file is in use; it is never passed on.
func (b *Bus) Args(ctx context.Context, name string) ([]string, error) {
	var p dbus.ObjectPath
	if err := b.call(ctx, manager, mgr+"GetUnit", name).Store(&p); err != nil {
		return nil, err
	}
	var v dbus.Variant
	if err := b.call(ctx, p, props+"Get", dest+".Service", "ExecStart").Store(&v); err != nil {
		return nil, err
	}
	l, _ := v.Value().([][]any)
	if len(l) == 0 || len(l[0]) < 2 {
		return nil, nil
	}
	a, _ := l[0][1].([]string)
	return a, nil
}
