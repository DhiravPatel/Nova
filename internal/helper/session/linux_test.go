package session

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/paths"
)

// These checks change accounts and units, so they run only with root rights on
// a machine that can be thrown away: tools/vm testroot ./internal/helper/session/
func machine(t *testing.T) func(args ...string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root on a disposable machine")
	}
	return func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
}

func TestPRM02_T02_RealAccounts(t *testing.T) {
	alone.Run(t) // accounts and rules of sudo only in a copy of /etc
	run := machine(t)
	rules := "/etc/sudoers.d/nviam"
	for _, a := range []string{"nviam-plain", "nviam-free", "nviam-group", "nviam-bot"} {
		shell := "/bin/bash"
		if a == "nviam-bot" {
			shell = "/usr/sbin/nologin"
		}
		run("useradd", "-m", "-s", shell, a)
		t.Cleanup(func() { _ = exec.Command("userdel", "-r", a).Run() })
	}
	run("usermod", "-aG", "sudo", "nviam-group")
	t.Cleanup(func() { os.Remove(rules) })
	if err := os.WriteFile(rules, []byte("User_Alias PEOPLE = nviam-free\nPEOPLE ALL=(root) NOPASSWD: /usr/bin/apt\n"), 0o440); err != nil {
		t.Fatal(err)
	}
	run("visudo", "-c")
	raw, err := sudoRules(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r := accounts.Here()
	for name, want := range map[string][]string{"nviam-plain": nil, "nviam-free": {"sudo-without-password"}, "nviam-group": {"sudo"}} {
		a, why, err := r.Usable(name)
		if err != nil || why != accounts.Fine {
			t.Fatal(name, why, err)
		}
		g, err := r.Groups(a)
		if err != nil {
			t.Fatal(err)
		}
		if got := sudoRights(raw, a, g); !slices.Equal(got, want) {
			t.Errorf("%s: %v, wanted %v", name, got, want)
		}
		full := r.FullControl(a)
		if name == "nviam-group" != slices.Contains(full, "group:sudo") || name != "nviam-group" && len(full) > 0 {
			t.Errorf("%s: %v", name, full)
		}
	}
	for name, want := range map[string]accounts.Why{"nviam-bot": accounts.NoShell, "daemon": accounts.System, "nobody": accounts.System, "root": accounts.Root} {
		if _, why, _ := r.Usable(name); why != want {
			t.Errorf("%s: %q", name, why)
		}
	}
}

func TestStartUnit(t *testing.T) {
	run := machine(t)
	const dir = "/run/systemd/system/"
	unit := strings.Replace(Unit("a-b.c"), "nova-worker", "nviam", 1)
	for f, text := range map[string]string{
		"nviam@.socket":  "[Socket]\nListenStream=/run/nviam-%i.sock\nRemoveOnStop=yes\n",
		"nviam@.service": "[Service]\nExecStart=/bin/cat\n",
	} {
		if err := os.WriteFile(dir+f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(dir + f) })
	}
	run("systemctl", "daemon-reload")
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "daemon-reload").Run()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 2 { // the second time it already runs
		if err := startUnit(ctx, unit); err != nil {
			t.Fatal(err)
		}
	}
	run("systemctl", "is-active", unit)
	want, err := exec.Command("systemd-escape", "a-b.c").Output()
	if err != nil || escape("a-b.c") != strings.TrimSpace(string(want)) {
		t.Fatal(string(want), err)
	}
	if err := startUnit(ctx, "nviam-missing.socket"); err == nil {
		t.Fatal("a unit that does not exist was started")
	}
}

func TestINS12_OnUbuntu(t *testing.T) {
	machine(t)
	found := map[string]string{}
	for _, l := range diag.Run(t.Context(), paths.Dirs{State: t.TempDir()}, 22, "") {
		found[l.ID] = l.Finding
	}
	if found["ssh"] != "answers" || found["forwarding"] == "unknown" || found["clock"] == "unknown" || found["disk"] == "unknown" {
		t.Fatal(found)
	}
	t.Log(found)
}
