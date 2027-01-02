package prm

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/helper/session"
)

// drop removes a test account. A session that SSH opened keeps programs of the
// account alive, and userdel refuses while there are any.
func drop(name string) {
	for range 20 {
		_ = exec.Command("pkill", "-KILL", "-u", name).Run()
		_ = exec.Command("userdel", "-r", name).Run()
		if exec.Command("getent", "passwd", name).Run() != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// These checks change accounts for real, in a copy of /etc and with an empty
// /home: tools/vm testroot ./internal/helper/prm/
func TestPRM09_RealAccounts(t *testing.T) {
	alone.Run(t)
	run := func(argv ...string) (string, error) {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	const one, two, team = "prmtest1", "prmtest2", "prmtestteam"
	clean := func() {
		for _, a := range []string{one, two} {
			drop(a)
		}
		_, _ = run("groupdel", team)
		_ = os.Remove("/etc/sudoers.d/prmtest")
	}
	clean()
	t.Cleanup(clean)
	h := &helper{sys: accounts.Here(), run: call, full: session.FullControl}
	if _, err := h.create(ask(), prmapi.CreateIn{Name: one, Full: "Sam Example"}); err != nil {
		t.Fatal(err)
	}
	a, why, err := h.sys.Usable(one)
	if err != nil || why != accounts.Fine || a.Full != "Sam Example" || a.Home != "/home/"+one {
		t.Fatalf("%+v %q %v", a, why, err)
	}
	if out, err := run("runuser", "-u", one, "--", "/bin/sh", "-c", "touch ~/x && stat -c %U ~/x"); err != nil || out != one {
		t.Fatal(out, err)
	}
	_, err = h.create(ask(), prmapi.CreateIn{Name: one})
	refused(t, err, "PRM-01-E2")

	// A locked account cannot sign in, not even with a key. `su` asks the same
	// gate as SSH does (account management).
	enter := func() error { _, err := run("su", one, "-c", "true"); return err }
	if out, err := run("passwd", "-S", one); err != nil {
		t.Fatal(out, err)
	}
	chage := func() string { out, _ := run("chage", "-l", one); return out }
	if out, err := h.lock(ask(), prmapi.LockIn{Account: one}); err != nil || !out.Locked {
		t.Fatal(out, err)
	}
	if s := chage(); !strings.Contains(s, "Jan 02, 1970") {
		t.Error(s)
	}
	if err := enter(); err == nil {
		t.Log("root may enter a locked account with su; SSH asks the end of the account itself")
	}
	if _, err := h.unlock(ask(), prmapi.UnlockIn{Account: one}); err != nil {
		t.Fatal(err)
	}
	if s := chage(); !strings.Contains(s, "never") || strings.Contains(s, "1970") {
		t.Error(s)
	}
	if _, err := os.Stat("/home/" + one + "/x"); err != nil {
		t.Error("a file is gone", err)
	}

	if out, err := run("groupadd", team); err != nil {
		t.Fatal(out)
	}
	if out, err := h.groups(ask(), prmapi.GroupsIn{Account: one, Groups: []string{team}}); err != nil || !slices.Equal(out.Groups, []string{team}) || len(out.FullControl) > 0 {
		t.Fatal(out, err)
	}
	_, err = h.groups(ask(), prmapi.GroupsIn{Account: one, Groups: []string{team, "sudo"}})
	refused(t, err, "PRM-GROUP-STRONG")
	if out, err := h.groups(ask(), prmapi.GroupsIn{Account: one, Groups: []string{team, "sudo"}, Strong: true}); err != nil || len(out.FullControl) == 0 {
		t.Fatal(out, err)
	}
	// The machine may have no other account with full control, and then the
	// last one keeps it.
	if _, err := h.create(ask(), prmapi.CreateIn{Name: two}); err != nil {
		t.Fatal(err)
	}
	if out, err := h.groups(ask(), prmapi.GroupsIn{Account: two, Groups: []string{"sudo"}, Strong: true}); err != nil || len(out.FullControl) == 0 {
		t.Fatal(out, err)
	}
	if out, err := h.groups(ask(), prmapi.GroupsIn{Account: one, Groups: []string{}}); err != nil || len(out.Groups) > 0 || len(out.FullControl) > 0 {
		t.Fatal(out, err)
	}
	// A group that becomes strong only by a rule of sudo.
	if err := os.WriteFile("/etc/sudoers.d/prmtest", []byte("%"+team+" ALL=(ALL) NOPASSWD: ALL\n"), 0o440); err != nil {
		t.Fatal(err)
	}
	_, err = h.groups(ask(), prmapi.GroupsIn{Account: one, Groups: []string{team}})
	refused(t, err, "PRM-GROUP-STRONG")
	if out, _ := run("id", "-nG", one); out != one {
		t.Error("the group stayed: ", out)
	}
}

// The door of SSH itself: a key that works stops working with the lock.
func TestPRM09_T09_KeyStopsWithTheLock(t *testing.T) {
	alone.Run(t)
	const name = "prmtest2"
	run := func(argv ...string) (string, error) {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	// An SSH server of this test, which knows the copied accounts.
	if out, err := run("sh", "-ec", "mkdir -p /run/sshd; /usr/sbin/sshd -t"); err != nil {
		t.Skip("no SSH server here: ", out)
	}
	d := exec.Command("/usr/sbin/sshd", "-D")
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Process.Kill(); _ = d.Wait() })
	drop(name)
	t.Cleanup(func() { drop(name) })
	h := &helper{sys: accounts.Here(), run: call, full: session.FullControl}
	if _, err := h.create(ask(), prmapi.CreateIn{Name: name}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if out, err := run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", dir+"/k"); err != nil {
		t.Skip(out)
	}
	pub, _ := os.ReadFile(dir + "/k.pub")
	home := "/home/" + name + "/.ssh"
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home+"/authorized_keys", pub, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("chown", "-R", name+":"+name, home); err != nil {
		t.Fatal(out)
	}
	ssh := func() error {
		_, err := run("ssh", "-i", dir+"/k", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "ConnectTimeout=5", name+"@127.0.0.1", "true")
		return err
	}
	for i := 0; ssh() != nil; i++ {
		if i == 20 {
			t.Fatal("SSH does not answer with a key")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := h.lock(ask(), prmapi.LockIn{Account: name}); err != nil {
		t.Fatal(err)
	}
	if ssh() == nil {
		t.Error("the key still opens the door")
	}
	if _, err := h.unlock(ask(), prmapi.UnlockIn{Account: name}); err != nil {
		t.Fatal(err)
	}
	if err := ssh(); err != nil {
		t.Error("the way back does not work", err)
	}
}
