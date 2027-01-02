package svc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// These tests change services of a real systemd, which runs in a container of its
// own. They need root and Docker: tools/vm testroot ./internal/helper/svc

const mark = "nova-test-svc-"

func TestMain(m *testing.M) {
	// systemd calls this program as `... safety-return [start]`.
	if d := os.Getenv("NOVA_TEST_SVC_SAFETY"); d != "" {
		k := &safety.Keeper{Dir: d, M: &safety.Linux{Name: mark + "safety"}, Now: time.Now}
		if err := k.Settle(context.Background(), slices.Contains(os.Args, "start")); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(alone.Main(m))
}

func sh(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Logf("%v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func state(t *testing.T, u string) string { return sh2("systemctl", "is-active", mark+u) }
func sh2(args ...string) string {
	b, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	return strings.TrimSpace(string(b))
}

func setup(t *testing.T, files map[string]string) *actor {
	alone.NeedsSystem(t)
	const dir = "/etc/systemd/system/"
	clean := func() {
		l, _ := filepath.Glob(dir + mark + "*")
		w, _ := filepath.Glob(dir + "*.wants/" + mark + "*")
		for _, p := range l {
			if x := filepath.Ext(p); x == ".timer" || x == ".socket" {
				sh2("systemctl", "stop", filepath.Base(p))
			}
		}
		for _, p := range l {
			sh2("systemctl", "stop", filepath.Base(p))
		}
		for _, p := range append(l, w...) {
			os.Remove(p)
		}
		sh2("systemctl", "daemon-reload")
		sh2("systemctl", "reset-failed", mark+"*")
	}
	clean()
	t.Cleanup(clean)
	for n, c := range files {
		if to, ok := strings.CutPrefix(c, "-> "); ok {
			if err := os.Symlink(dir+mark+to, dir+mark+n); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(dir+mark+n, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh(t, "systemctl", "daemon-reload")
	self, _ := os.Executable()
	d := t.TempDir()
	m := &safety.Linux{Program: self, Name: mark + "safety", Env: []string{"NOVA_TEST_SVC_SAFETY=" + d}}
	return &actor{keep: &safety.Keeper{Dir: d, M: quick{m}, Now: time.Now}, list: filepath.Join(d, "protected.json"), self: "/usr/bin/nova", after: 300 * time.Millisecond}
}

// quick has the same timer, only shorter.
type quick struct{ *safety.Linux }

func (q quick) Arm(ctx context.Context, d time.Duration) error { return q.Linux.Arm(ctx, d/20) }

func service(run, more string) string {
	return "[Unit]\nDescription=NOVA test\n" + more + "\n[Service]\nExecStart=" + run + "\n"
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func TestSVC02_T01_T10_RealService(t *testing.T) {
	a := setup(t, map[string]string{
		"a.service":     service("/bin/sleep infinity", "") + "ExecReload=/bin/true\n",
		"alias.service": "-> a.service",
		"plain.service": service("/bin/sleep infinity", ""),
		"wake.service":  service("/bin/cat", "") + "StandardInput=socket\n", "wake.socket": "[Socket]\nListenStream=/run/" + mark + "wake\nAccept=no\n",
		"dies.service": service("/bin/false", "StartLimitBurst=2\nStartLimitIntervalSec=60"),
		"t@.service":   service("/bin/sleep infinity", ""),
	})
	ctx := context.Background()
	do := func(u, act string, also ...string) (Done, error) {
		return a.control(ctx, Control{Unit: u, Action: act, Also: also})
	}
	for _, act := range []string{"start", "reload", "restart", "stop", "start"} {
		began := time.Now()
		d, err := do(mark+"alias.service", act)
		if err != nil || d.Result != "done" || d.Unit != mark+"a.service" {
			t.Fatal(act, d, err)
		}
		want := "active"
		if act == "stop" {
			want = "inactive"
		}
		if s := state(t, "a.service"); s != want {
			t.Fatal(act, s)
		}
		t.Log(act, time.Since(began))
	}
	if _, err := do(mark+"plain.service", "reload"); code(err) != "SVC-NO-RELOAD" {
		t.Fatal(err)
	}
	// T07: values that do not fit, also sent directly.
	for _, x := range [][2]string{{mark + "a.service", "kill"}, {mark + "a.service", ""}, {mark + "none.service", "start"}, {mark + "t@new.service", "start"}, {mark + "t@.service", "start"},
		{"multi-user.target", "stop"}, {"-.mount", "stop"}, {"../a.service", "start"}, {"/etc/passwd", "start"}, {mark + "a", "stop"}, {mark + "*.service", "stop"}, {"", "stop"}} {
		if _, err := do(x[0], x[1]); err == nil {
			t.Error("accepted", x)
		} else {
			t.Log(x, code(err))
		}
	}
	// T05: what wakes it can be stopped too, nothing else.
	sh(t, "systemctl", "start", mark+"wake.socket")
	if _, err := do(mark+"a.service", "stop", mark+"wake.socket"); code(err) != "INVALID" {
		t.Fatal(err)
	}
	if _, err := do(mark+"wake.service", "start", mark+"wake.socket"); code(err) != "INVALID" {
		t.Fatal(err)
	}
	if d, err := do(mark+"wake.service", "stop", mark+"wake.socket"); err != nil || state(t, "wake.socket") != "inactive" {
		t.Fatal(d, err)
	}
	// T06
	for range 4 {
		sh2("systemctl", "start", mark+"dies.service")
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	d, err := do(mark+"dies.service", "start")
	t.Log("too often:", d, err)
	if err != nil || !d.Reset {
		t.Error("the count was not reset")
	}
}

// SVC-02-T04, SVC-11: nothing here is carried out, only examined, so a mistake
// cannot hurt the machine.
func TestSVC02_T04_Protected(t *testing.T) {
	a := setup(t, map[string]string{
		"lure.service":   service("/bin/sleep infinity", "Conflicts=ssh.service ssh.socket"),
		"way.service":    service("/usr/sbin/sshd -D -p 2299", ""),
		"off.service":    "[Unit]\nDescription=x\nSuccessAction=poweroff\n[Service]\nType=oneshot\nExecStart=/bin/true\n",
		"wants.service":  service("/bin/sleep infinity", "Requires="+mark+"off.service"),
		"chosen.service": service("/bin/sleep infinity", ""),
	})
	ctx := context.Background()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	look := func(u, act, want string) {
		t.Helper()
		x, e, err := a.examine(ctx, b, u, act)
		if x == nil && code(err) == "SVC-GONE" {
			t.Log("not here:", u)
			return
		}
		got := e.Class
		if err != nil {
			got = code(err)
		}
		if got != want {
			t.Errorf("%s %s: %q %v, expected %q", act, u, got, err, want)
		}
	}
	look("ssh.service", "stop", units.SSH)
	look("sshd.service", "stop", units.SSH) // an alias
	look("ssh.socket", "stop", units.SSH)
	look("systemd-networkd.service", "restart", units.Network)
	look("dbus-org.freedesktop.network1.service", "stop", units.Network)
	look("systemd-resolved.service", "stop", units.Names)
	look("dbus.service", "stop", units.Core)
	look("dbus.socket", "stop", units.Core)
	look("systemd-logind.service", "restart", units.Core)
	look("systemd-journald.service", "restart", units.Core)
	look(mark+"lure.service", "start", units.SSH)
	look(mark+"way.service", "stop", units.SSH)
	look(mark+"off.service", "start", "SVC-MACHINE")
	look(mark+"wants.service", "start", "SVC-MACHINE")
	look("systemd-poweroff.service", "start", "SVC-MACHINE")
	look("cron.service", "stop", "")
	look(mark+"chosen.service", "stop", "")
	if _, err := a.protect(ctx, Protect{mark + "chosen.service", true}); err != nil {
		t.Fatal(err)
	}
	look(mark+"chosen.service", "stop", units.Chosen)
	if _, err := a.protect(ctx, Protect{"ssh.service", false}); code(err) != "SVC-MINIMUM" {
		t.Error(err)
	}
	if _, err := a.control(ctx, Control{Unit: mark + "chosen.service", Action: "stop"}); code(err) != "SVC-02-E3" {
		t.Error(err)
	}
	for _, u := range []string{"systemd-journald.service"} {
		if _, err := a.vital(ctx, "p", Vital{u, "restart", 1}); code(err) != "SVC-02-E3" {
			t.Error(u, err)
		}
	}
	if _, err := a.vital(ctx, "p", Vital{mark + "chosen.service", "stop", 1}); code(err) != "INVALID" {
		t.Error(err)
	}
	if l, _ := a.keep.List(); len(l) != 0 {
		t.Error("something began", l)
	}
}

// The timer with a stand-in: nothing of the real ways in is touched.
func TestSVC11_T01_T02_T04_RealTimer(t *testing.T) {
	a := setup(t, map[string]string{"way.service": service("/bin/sleep infinity", ""), "bad.service": service("/bin/sleep infinity", "")})
	ctx := context.Background()
	unit := mark + "way.service"
	if _, err := a.protect(ctx, Protect{unit, true}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.vital(ctx, "sam", Vital{unit, "restart", 1}); code(err) != "SVC-NOT-RUNNING" {
		t.Fatal(err)
	}
	sh(t, "systemctl", "start", unit)
	for _, n := range []int{0, 11, -1} {
		if _, err := a.vital(ctx, "sam", Vital{unit, "restart", n}); code(err) != "INVALID" {
			t.Fatal(n, err)
		}
	}
	// T02: nobody confirms. The stand-in dies in the meantime, as a server
	// with wrong settings would.
	c, err := a.vital(ctx, "sam", Vital{unit, "restart", 1})
	if err != nil || c.State != safety.Waiting || c.Took.IsZero() {
		t.Fatalf("%+v %v", c, err)
	}
	const boot = "/etc/systemd/system/" + mark + "safety-boot.service"
	want := "/etc/systemd/system/sysinit.target.wants/" + mark + "safety-boot.service"
	if to, _ := os.Readlink(want); to != boot {
		t.Fatal("no unit for the start of the machine", to)
	}
	if o := sh2("systemd-analyze", "verify", boot); strings.Contains(o, mark) {
		t.Error("the unit for the start:", o)
	}
	if _, err := a.vital(ctx, "sam", Vital{unit, "restart", 1}); code(err) != "SAFETY-BUSY" {
		t.Fatal(err)
	}
	if _, err := a.keep.Confirm(ctx, c.ID, "sam"); code(err) != "SAFETY-NO-PROOF" {
		t.Fatal(err)
	}
	sh(t, "systemctl", "stop", unit)
	began := time.Now()
	for state(t, "way.service") != "active" && time.Since(began) < 15*time.Second {
		time.Sleep(100 * time.Millisecond)
	}
	l, err := a.keep.List()
	if err != nil || len(l) != 1 || l[0].State != safety.Returned || l[0].Reason != "timer" || state(t, "way.service") != "active" {
		t.Fatalf("%+v %v %s", l, err, sh2("journalctl", "-n", "10", "--no-pager", "-u", mark+"safety.service"))
	}
	t.Log("the timer brought it back", time.Since(began), "after it had stopped")
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Lstat(boot); err == nil {
		t.Error("the unit for the start is still there")
	}
	if s := sh2("systemctl", "is-active", mark+"safety.timer"); s == "active" {
		t.Error("the timer still runs")
	}

	// T04: the machine starts again during the timer. Its unit for the start
	// is run by hand; the timer itself is gone, as after a restart.
	if c, err = a.vital(ctx, "sam", Vital{unit, "restart", 10}); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl", "stop", mark+"safety.timer", unit)
	sh(t, "systemctl", "daemon-reload")
	sh(t, "systemctl", "start", mark+"safety-boot.service")
	time.Sleep(300 * time.Millisecond)
	if l, _ = a.keep.List(); l[0].State != safety.Returned || l[0].Reason != "start" || state(t, "way.service") != "active" {
		t.Fatalf("%+v %s", l[0], state(t, "way.service"))
	}

	// By hand.
	if c, err = a.vital(ctx, "sam", Vital{unit, "restart", 1}); err != nil {
		t.Fatal(err)
	}
	if c, err = a.keep.Return(ctx, c.ID, "sam", "person"); err != nil || c.State != safety.Returned {
		t.Fatal(c, err)
	}

	// T01: a new connection, made to an SSH server of this test alone.
	if c, err = a.vital(ctx, "sam", Vital{unit, "restart", 10}); err != nil {
		t.Fatal(err)
	}
	if !signIn(t) {
		t.Log("no SSH server here, the proof was not tried")
	} else if c, err = a.keep.Confirm(ctx, c.ID, "sam"); err != nil || c.State != safety.Confirmed || !strings.HasPrefix(c.Proof, "SSH by ") {
		t.Errorf("%+v %v", c, err)
	} else {
		t.Log("proof:", c.Proof)
	}
	if _, err := os.Lstat(boot); err == nil && c.State == safety.Confirmed {
		t.Error("still armed")
	}
	_ = (&safety.Linux{Name: mark + "safety"}).Disarm(ctx)

	// It does not come back: the old state is tried at once.
	bad := mark + "bad.service"
	sh(t, "systemctl", "start", bad)
	if _, err := a.protect(ctx, Protect{bad, true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("/etc/systemd/system/"+bad, []byte(service("/bin/false", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl", "daemon-reload")
	if c.State == safety.Waiting {
		_, _ = a.keep.Return(ctx, c.ID, "", "person")
	}
	c, err = a.vital(ctx, "sam", Vital{bad, "restart", 1})
	if code(err) != "SVC-VITAL-FAILED" || c.State != safety.Returned {
		t.Errorf("%+v %v", c, err)
	}
}

func signIn(t *testing.T) bool {
	if _, err := os.Stat("/usr/sbin/sshd"); err != nil {
		return false
	}
	d, err := os.MkdirTemp("/root", ".nova-test-svc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	sh(t, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", d+"/key")
	conf := "Port 22991\nListenAddress 127.0.0.1\nHostKey " + d + "/key\nAuthorizedKeysFile " + d + "/key.pub\nPermitRootLogin yes\nUsePAM yes\nPidFile none\nPasswordAuthentication no\n"
	if err := os.WriteFile(d+"/conf", []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	// Its own unit, because a sign-in inside another session gets none.
	sh(t, "systemd-run", "--quiet", "--collect", "--unit="+mark+"sshd", "/usr/sbin/sshd", "-D", "-e", "-f", d+"/conf")
	t.Cleanup(func() { sh2("systemctl", "stop", mark+"sshd.service") })
	time.Sleep(500 * time.Millisecond)
	in := exec.Command("ssh", "-i", d+"/key", "-p", "22991", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "BatchMode=yes", "root@127.0.0.1", "true")
	b, err := in.CombinedOutput()
	if err != nil {
		t.Logf("sign-in: %v %s", err, b)
		return false
	}
	keep := exec.Command("ssh", "-i", d+"/key", "-p", "22991", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "BatchMode=yes", "root@127.0.0.1", "sleep 5")
	if err := keep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keep.Process.Kill(); _ = keep.Wait() })
	time.Sleep(1500 * time.Millisecond)
	t.Log(sh2("loginctl", "list-sessions", "--no-legend"))
	return true
}

func TestSVC02_T02_SettingsTest(t *testing.T) {
	setup(t, nil)
	if _, err := os.Stat("/usr/sbin/sshd"); err != nil {
		t.Skip("no sshd")
	}
	// The test of the real settings, which changes nothing.
	ctx := context.Background()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	u, err := b.Resolve(ctx, "ssh.service")
	if err != nil {
		t.Skip(err)
	}
	began := time.Now()
	tested, err := check(ctx, b, u)
	t.Log("ssh settings: tested", tested, err, time.Since(began))
	if !tested {
		t.Error("not tested")
	}
	// The same way with settings that are wrong, in a file of this test.
	p := filepath.Join(t.TempDir(), "conf")
	_ = os.WriteFile(p, []byte("Port 22\nNonsense yes\n"), 0o600)
	keep := tests
	defer func() { tests = keep }()
	tests = []test{{"SSH", []string{"sshd"}, []string{"/usr/sbin/sshd"}, []string{"-t", "-f", p}, p}}
	u.Programs = []string{"/usr/sbin/sshd"}
	tested, err = check(ctx, b, u)
	if !tested || code(err) != "SVC-02-E1" || !strings.Contains(err.Error()+fault.From(err).Message, "line 2") {
		t.Errorf("%v %+v", tested, err)
	}
	if l, _ := filepath.Glob("/run/nova-check-*"); len(l) > 0 {
		t.Error("left behind", l)
	}
}
