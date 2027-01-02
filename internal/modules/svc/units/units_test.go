package units

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func svc(name string, f func(*Unit)) *Unit {
	u := &Unit{Name: name, Names: []string{name}, Load: "loaded", Active: "active", Sub: "running", Type: "simple", Result: "success"}
	if f != nil {
		f(u)
	}
	return u
}

func TestSVC01_T03_States(t *testing.T) {
	armed := func(n string) bool { return n == "x.socket" }
	for _, c := range []struct {
		u    Unit
		want string
	}{
		{Unit{Active: "active", Sub: "running"}, Running}, {Unit{Active: "active", Sub: "exited"}, Done}, {Unit{Active: "reloading"}, Running},
		{Unit{Active: "activating", Sub: "auto-restart"}, Starting}, {Unit{Active: "deactivating"}, Stopping}, {Unit{Active: "failed"}, Failed},
		{Unit{Active: "inactive"}, Off}, {Unit{Active: "inactive", TriggeredBy: []string{"x.socket"}}, Waits}, {Unit{Active: "inactive", TriggeredBy: []string{"y.timer"}}, Off},
		{Unit{Active: "inactive", Type: "oneshot", Result: "success", Ended: time.Now()}, Done}, {Unit{Active: "inactive", Type: "oneshot", Result: "success"}, Off},
		{Unit{Active: "inactive", Load: "masked"}, Masked},
	} {
		if got := c.u.State(armed); got != c.want {
			t.Errorf("%+v: %s, expected %s", c.u, got, c.want)
		}
	}
}

func TestSVC01_Groups(t *testing.T) {
	for _, c := range []struct{ name, file, group, known string }{
		{"nginx.service", "/usr/lib/systemd/system/nginx.service", Applications, "nginx"},
		{"postgresql@16-main.service", "/usr/lib/systemd/system/postgresql@.service", Applications, "postgres"},
		{"shop.service", "/etc/systemd/system/shop.service", Mine, ""},
		{"snap.lxd.daemon.service", "/etc/systemd/system/snap.lxd.daemon.service", Applications, ""},
		{"strange.service", "/usr/lib/systemd/system/strange.service", System, ""},
		{"ssh.service", "/etc/systemd/system/ssh.service", System, "ssh"},
	} {
		u := svc(c.name, func(u *Unit) { u.File = c.file })
		if u.GroupOf() != c.group || u.Known() != c.known {
			t.Errorf("%s: %s %q", c.name, u.GroupOf(), u.Known())
		}
	}
}

func TestSVC11_VitalByFunction(t *testing.T) {
	for _, c := range []struct {
		u       *Unit
		running []string
		want    string
	}{
		{svc("ssh.service", nil), nil, SSH},
		{svc("sshd@12-10.0.0.1:22-10.0.0.2:5.service", nil), nil, SSH},
		{svc("harmless.service", func(u *Unit) { u.Names = []string{"harmless.service", "sshd.service"} }), nil, SSH}, // an alias
		{svc("my-door.service", func(u *Unit) { u.Programs = []string{"/usr/sbin/sshd"} }), nil, SSH},                 // another name
		{svc("my-door.service", func(u *Unit) { u.Programs = []string{"/bin/sh"} }), []string{"sh", "sshd"}, SSH},     // behind a shell
		{svc("net.service", func(u *Unit) { u.BusName = "org.freedesktop.NetworkManager" }), nil, Network},
		{svc("tailscaled.service", nil), nil, Network}, {svc("wg-quick@wg0.service", nil), nil, Network}, {svc("ufw.service", nil), nil, Network},
		{svc("systemd-resolved.service", nil), nil, Names}, {svc("chrony.service", nil), nil, Time},
		{svc("dbus.service", nil), nil, Core}, {svc("systemd-logind.service", nil), nil, Core}, {svc("systemd-anything-new.service", nil), nil, Core},
		{svc("odd.service", func(u *Unit) { u.Programs = []string{"/usr/lib/systemd/systemd-shutdown"} }), nil, Core},
		{svc("user@1000.service", nil), nil, Core}, {svc("multi-user.target", nil), nil, Core},
		{svc("nova-helper.service", nil), nil, Nova}, {svc("copy.service", func(u *Unit) { u.Programs = []string{"/usr/bin/nova"} }), nil, Nova},
		{svc("nova-test-svc-a.service", nil), []string{"sleep"}, ""}, {svc("nginx.service", nil), []string{"nginx"}, ""}, {svc("sshguard.service", nil), nil, ""},
	} {
		if got := Vital(c.u, c.running, "/usr/bin/nova"); got != c.want {
			t.Errorf("%s: %q, expected %q", c.u.Name, got, c.want)
		}
	}
}

type world map[string]*Unit

func (w world) look(n string) *Unit { return w[n] }

func judge(u *Unit) string { return Vital(u, nil, "/usr/bin/nova") }

func TestSVC11_EffectsFollowTheRelations(t *testing.T) {
	w := world{}
	add := func(name string, f func(*Unit)) *Unit { u := svc(name, f); w[name] = u; return u }
	add("ssh.service", nil)
	add("dbus.service", func(u *Unit) { u.ConflictedBy = []string{"odd.service"} })
	add("app.service", func(u *Unit) { u.BoundBy = []string{"part.service"} })
	add("part.service", func(u *Unit) { u.ConsistsOf = []string{"app.service"} })
	add("base.service", func(u *Unit) { u.RequiredBy = []string{"middle.service"} })
	add("middle.service", func(u *Unit) { u.ConsistsOf = []string{"ssh.service"} })
	add("pusher.service", func(u *Unit) { u.Active, u.Requires = "inactive", []string{"helper.service"} })
	add("helper.service", func(u *Unit) { u.Active, u.Conflicts = "inactive", []string{"dbus.service"} })
	add("off.service", func(u *Unit) { u.Active, u.Requires = "inactive", []string{"shutdown.target"} })
	add("shutdown.target", func(u *Unit) { u.Active, u.ConflictedBy = "inactive", []string{"ssh.service", "app.service"} })
	add("bomb.service", func(u *Unit) { u.Active, u.Actions = "inactive", []string{"reboot-force"} })
	for _, c := range []struct {
		name, action, class string
		others              []string
		machine             bool
	}{
		{"app.service", "stop", "", []string{"part.service"}, false},
		{"base.service", "stop", SSH, []string{"middle.service", "ssh.service"}, false},
		{"base.service", "restart", SSH, []string{"middle.service", "ssh.service"}, false},
		{"pusher.service", "start", Core, []string{"dbus.service"}, false},
		{"off.service", "start", SSH, []string{"ssh.service", "app.service", "part.service"}, false},
		{"bomb.service", "start", "", nil, true},
		{"bomb.service", "stop", "", nil, false},
	} {
		e := EffectOf(w[c.name], c.action, w.look, judge)
		slices.Sort(e.Others)
		slices.Sort(c.others)
		if e.Class != c.class || !slices.Equal(e.Others, c.others) || e.Machine != c.machine {
			t.Errorf("%s %s: %+v", c.action, c.name, e)
		}
	}
}

func TestSVC_UnitOfPath(t *testing.T) {
	if got := UnitOfPath("/org/freedesktop/systemd1/unit/nova_2dtest_2dsvc_40a_2eservice"); got != "nova-test-svc@a.service" {
		t.Fatal(got)
	}
	if itoa(0) != "0" || itoa(1000) != "1000" {
		t.Fatal()
	}
}

func TestSVC_TooManyRelationsCountAsCore(t *testing.T) {
	judge := func(*Unit) string { return "" }
	for _, action := range []string{"stop", "start"} {
		// A chain that is longer than what is followed.
		look := func(n string) *Unit {
			u := &Unit{Name: n + "x", RequiredBy: []string{n + "xx"}, Requires: []string{n + "xx"}, Active: "active"}
			if action == "start" {
				u.Active = "inactive"
			}
			return u
		}
		u := &Unit{Name: "a", RequiredBy: []string{"ax"}, Requires: []string{"ax"}, Active: "active"}
		if e := EffectOf(u, action, look, judge); e.Class != Core {
			t.Errorf("%s: %q", action, e.Class)
		}
	}
}

func TestSVC_UpdateCheckTellsItself(t *testing.T) {
	for n, want := range map[string]bool{"nova-updater-check@all.service": true, "nova-updater.service": false, "nova-core.service": false, "check@all.service": false} {
		if TellsItself(n) != want {
			t.Errorf("%s: want %v", n, want)
		}
	}
}

// Every service of the package belongs to NOVA, so none of them is offered as
// one that can be stopped without a thought (SVC-11).
func TestSVC11_EveryPartOfThePackageIsKnown(t *testing.T) {
	files, err := os.ReadDir("../../../../packaging/systemd")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if n := f.Name(); (strings.HasSuffix(n, ".service") || strings.HasSuffix(n, ".socket")) && svc(n, nil).Known() != "nova" {
			t.Error(n)
		}
	}
}
