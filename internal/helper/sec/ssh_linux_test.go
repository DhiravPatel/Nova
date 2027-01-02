package sec

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

const host = "127.0.0.1:22"

func newKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey())))
}

func enter(account string, a ...ssh.AuthMethod) (*ssh.Client, error) {
	return ssh.Dial("tcp", host, &ssh.ClientConfig{User: account, Auth: a, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second}) //nolint:gosec // a server of this test
}

func can(account string, a ...ssh.AuthMethod) bool {
	c, err := enter(account, a...)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// gate starts an SSH server with settings, accounts and homes of its own.
func gate(t *testing.T) *helper {
	t.Helper()
	alone.Run(t)
	sh(t, `rm -f /etc/ssh/sshd_config.d/*; mkdir -p /run/sshd
printf 'PasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/50-cloud-init.conf
useradd -m -s /bin/bash nvadmin; usermod -aG sudo nvadmin; useradd -m -s /bin/bash nvbackup; useradd -m -s /bin/bash nvother
printf 'nvadmin:pw-admin\nnvbackup:pw-backup\nnvother:pw-other\n' | chpasswd`)
	d := exec.Command("/usr/sbin/sshd", "-D")
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Process.Kill(); _ = d.Wait() })
	h := real(t)
	h.active = func(context.Context, ...string) ([]string, error) { return []string{"ssh.service"}, nil }
	h.reload = func(context.Context, string) error { return d.Process.Signal(syscall.SIGHUP) }
	h.again = func(ctx context.Context, u string) error { return h.reload(ctx, u) }
	h.keep.M = clock{h, func(ctx context.Context, u string) error {
		err := h.reload(ctx, u)
		time.Sleep(300 * time.Millisecond)
		return err
	}}
	began := time.Now()
	// Only what this test did counts, not the other sign-ins of the machine.
	run := h.run
	h.run = func(ctx context.Context, in string, argv ...string) (string, error) {
		if argv[0] == journalctl {
			argv = slices.Clone(argv)
			for i, a := range argv {
				if strings.HasPrefix(a, "--since=@") {
					argv[i] = "--since=" + began.Format("2006-01-02 15:04:05")
				}
			}
			argv[0] = journalctl
			sh(t, "journalctl --sync")
			out, err := exec.Command(argv[0], argv[1:]...).Output()
			return string(out), err
		}
		return run(ctx, in, argv...)
	}
	for range 50 {
		if can("nvadmin", ssh.Password("pw-admin")) {
			return h
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the SSH server of the test does not answer")
	return nil
}

func TestSEC04_HardenSSH(t *testing.T) {
	h := gate(t)
	ctx := context.Background()
	strict := secapi.Choice{Passwords: "refuse", Root: "refuse", Methods: "modern"}
	st, err := h.ssh(call(), struct{}{})
	if err != nil || !st.Present || st.Passwords != "allow" || len(st.Files) == 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if i := slices.IndexFunc(st.Files, func(f secapi.SSHFile) bool { return f.By == "cloud-init" }); i < 0 {
		t.Errorf("the provider's file is not recognised: %+v", st.Files)
	}
	if _, err := h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2}); code(err) != "SEC-04-E1" && code(err) != "SEC-NO-PROVEN-WAY" {
		t.Fatalf("without any key: %v", err)
	}
	// A key that lies there but was never used proves nothing.
	admin, line := newKey(t)
	if _, err := h.keyAdd(call(), secapi.KeyAdd{Account: "nvadmin", Key: line, Owner: "Asha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2}); code(err) != "SEC-NO-PROVEN-WAY" {
		t.Fatalf("with a key that nobody has used: %v", err)
	}
	old, err := enter("nvadmin", ssh.PublicKeys(admin))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if !can("nvbackup", ssh.Password("pw-backup")) {
		t.Fatal("the password of nvbackup")
	}
	if _, err := h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2}); code(err) != "SEC-04-E1" || !strings.Contains(err.Error(), "nvbackup") {
		t.Fatalf("an account that needs its password: %v", err)
	}
	before := sh(t, "cd /etc/ssh; sha256sum sshd_config sshd_config.d/*")
	strict.Except = []string{"nvbackup"}
	w, err := h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.Plan.Ways, []string{"nvadmin"}) || len(w.Plan.Overruled) != 0 || !slices.Contains(w.Plan.Silent, "nvother") {
		t.Errorf("plan: %+v", w.Plan)
	}
	if can("nvadmin", ssh.Password("pw-admin")) || can("nvother", ssh.Password("pw-other")) {
		t.Error("passwords are still taken")
	}
	if !can("nvbackup", ssh.Password("pw-backup")) || !can("nvadmin", ssh.PublicKeys(admin)) {
		t.Error("the exception or the key does not work")
	}
	if s, err := old.NewSession(); err != nil {
		t.Errorf("the open connection was cut: %v", err)
	} else {
		s.Close()
	}
	if out := sh(t, "/usr/sbin/sshd -T"); !strings.Contains(out, "permitrootlogin no") || strings.Contains(out, "ecdh-sha2-nistp256") {
		t.Errorf("settings:\n%s", out)
	}
	if err := h.keep.Settle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if now := sh(t, "cd /etc/ssh; sha256sum sshd_config sshd_config.d/*"); now != before || !can("nvadmin", ssh.Password("pw-admin")) {
		t.Errorf("after the return:\n%s\nbefore:\n%s", now, before)
	}

	// A main file without the folder, and a file that overrules for somebody.
	sh(t, `sed -i '/^Include/d' /etc/ssh/sshd_config; printf 'Match User nvother\n\tPasswordAuthentication yes\n' >> /etc/ssh/sshd_config`)
	w, err = h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.Plan.Overruled, []string{"nvother"}) || can("nvadmin", ssh.Password("pw-admin")) || !can("nvother", ssh.Password("pw-other")) {
		t.Errorf("plan: %+v", w.Plan)
	}
	if _, err := h.keep.Confirm(ctx, w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	st, err = h.ssh(call(), struct{}{})
	if err != nil || st.Own == nil || st.Passwords != "refuse" || st.Root != "refuse" || st.Methods != "modern" {
		t.Errorf("%+v %v", st, err)
	}
	// A way back by hand: compatible and passwords again.
	w, err = h.sshSet(call(), secapi.SSHSet{Choice: secapi.Choice{Passwords: "allow", Root: "key", Methods: "compatible"}, Minutes: 2})
	if err != nil || !can("nvadmin", ssh.Password("pw-admin")) || !strings.Contains(sh(t, "/usr/sbin/sshd -T"), "ecdh-sha2-nistp256") {
		t.Errorf("back by hand: %+v %v", w, err)
	}
	if _, err := h.keep.Return(ctx, w.ID, "p1", "person"); err != nil {
		t.Fatal(err)
	}
	// Broken settings of somebody else: nothing is changed.
	sh(t, "printf 'Nonsense yes\n' >> /etc/ssh/sshd_config")
	before = sh(t, "cd /etc/ssh; sha256sum sshd_config sshd_config.d/*")
	if _, err := h.sshSet(call(), secapi.SSHSet{Choice: strict, Minutes: 2}); code(err) != "SEC-04-E2" {
		t.Errorf("broken settings: %v", err)
	}
	if now := sh(t, "cd /etc/ssh; sha256sum sshd_config sshd_config.d/*"); now != before {
		t.Error("something was changed")
	}
	for name, c := range map[string]secapi.Choice{
		"words":             {Passwords: "no\nPermitRootLogin yes", Root: "key", Methods: "modern"},
		"root":              {Passwords: "allow", Root: "yes", Methods: "modern"},
		"methods":           {Passwords: "allow", Root: "key", Methods: "3des-cbc"},
		"exception":         {Passwords: "refuse", Root: "key", Methods: "modern", Except: []string{"nvother\n\tPermitRootLogin yes"}},
		"stranger":          {Passwords: "refuse", Root: "key", Methods: "modern", Except: []string{"*"}},
		"root as exception": {Passwords: "refuse", Root: "key", Methods: "modern", Except: []string{"root"}},
		"from everywhere":   {Passwords: "refuse", Root: "refuse", Methods: "modern", RootFrom: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}},
	} {
		if err := h.checkChoice(&c); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSEC05_Keys(t *testing.T) {
	h := gate(t)
	ctx := context.Background()
	admin, adminLine := newKey(t)
	former, formerLine := newKey(t)
	foreign := "# mine\n" + adminLine + " asha@laptop\n\n# Added by Google\n" + formerLine + " former\n"
	sh(t, "install -d -m 700 -o nvadmin -g nvadmin /home/nvadmin/.ssh")
	if err := os.WriteFile("/home/nvadmin/.ssh/authorized_keys", []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, "chown nvadmin:nvadmin /home/nvadmin/.ssh/authorized_keys; cp -a /home/nvadmin/.ssh /home/nvother/.ssh; chown -R nvother:nvother /home/nvother/.ssh")
	if !can("nvadmin", ssh.PublicKeys(admin)) || !can("nvadmin", ssh.PublicKeys(former)) {
		t.Fatal("the keys do not work")
	}
	l, err := h.keys(call(), struct{}{})
	if err != nil || len(l.Keys) != 2 || len(l.Keys[1].Places) != 2 || l.Keys[1].Places[0].By != "google-guest-agent" || l.Keys[0].Places[0].Comment != "asha@laptop" {
		t.Fatalf("%+v %v", l, err)
	}
	mine, gone := ssh.FingerprintSHA256(admin.PublicKey()), ssh.FingerprintSHA256(former.PublicKey())

	// NOVA's own section; the other lines stay byte for byte.
	tunnel, tunnelLine := newKey(t)
	until := time.Now().Add(time.Hour)
	add, err := h.keyAdd(call(), secapi.KeyAdd{Account: "nvadmin", Key: tunnelLine, Owner: "Bruno’s laptop", Tunnel: true, Until: &until, From: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile("/home/nvadmin/.ssh/authorized_keys")
	if !strings.HasPrefix(string(b), foreign) {
		t.Errorf("other lines were changed:\n%s", b)
	}
	c, err := enter("nvadmin", ssh.PublicKeys(tunnel))
	if err != nil {
		t.Fatalf("the key for the tunnel does not work: %v\n%s", err, b)
	}
	if s, err := c.NewSession(); err == nil {
		if out, err := s.Output("id"); err == nil {
			t.Errorf("the key for the tunnel runs commands: %s", out)
		}
	}
	if x, err := c.Dial("tcp", "127.0.0.1:22"); err == nil {
		x.Close()
		t.Error("the tunnel leads to other doors")
	}
	c.Close()
	if _, err := h.keyAdd(call(), secapi.KeyAdd{Account: "nvadmin", Key: tunnelLine, Owner: "Bruno"}); code(err) != "SEC-KEY-THERE" {
		t.Errorf("twice: %v", err)
	}
	if _, err := h.keyDrop(call(), secapi.KeyDrop{Account: "nvadmin", Fingerprint: gone}); code(err) != "SEC-KEY-NOT-OURS" {
		t.Errorf("removing a foreign line: %v", err)
	}
	if _, err := h.keyDrop(call(), secapi.KeyDrop{Account: "nvadmin", Fingerprint: add.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile("/home/nvadmin/.ssh/authorized_keys"); string(b) != foreign {
		t.Errorf("after the removal:\n%q\n%q", b, foreign)
	}

	// The key of a former colleague stops working everywhere.
	out, err := h.refuse(call(), secapi.Refuse{Fingerprint: gone, On: true, Minutes: 2})
	if err != nil || out.Waiting == nil {
		t.Fatalf("%+v %v", out, err)
	}
	if can("nvadmin", ssh.PublicKeys(former)) || can("nvother", ssh.PublicKeys(former)) || !can("nvadmin", ssh.PublicKeys(admin)) {
		t.Error("the list of refused keys has the wrong effect")
	}
	if _, err := h.keep.Confirm(ctx, out.Waiting.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.refuse(call(), secapi.Refuse{Fingerprint: gone}); err != nil || !can("nvadmin", ssh.PublicKeys(former)) {
		t.Errorf("put back: %v", err)
	}
	if out, err = h.refuse(call(), secapi.Refuse{Fingerprint: gone, On: true, Minutes: 2}); err != nil || out.Waiting != nil || can("nvadmin", ssh.PublicKeys(former)) {
		t.Errorf("the second time at once: %+v %v", out, err)
	}
	// nvadmin has also come in with a password at the start of this test, so
	// passwords have to go before its key is the last way.
	w, err := h.sshSet(call(), secapi.SSHSet{Choice: secapi.Choice{Passwords: "refuse", Root: "key", Methods: "compatible"}, Minutes: 2})
	if err != nil {
		t.Fatal(err)
	}
	if can("nvadmin", ssh.PublicKeys(former)) {
		t.Error("new settings have lost the list of refused keys")
	}
	if _, err := h.keep.Confirm(ctx, w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.refuse(call(), secapi.Refuse{Fingerprint: mine, On: true, Minutes: 2}); code(err) != "SEC-05-E1" {
		t.Errorf("the last key: %v", err)
	}

	// Traps that an account can prepare in its own home.
	shadow := sh(t, "sha256sum /etc/shadow")
	for name, trap := range map[string]string{
		"a link as the folder":   "rm -rf /home/nvother/.ssh; ln -s /root /home/nvother/.ssh",
		"a link as the file":     "rm -rf /home/nvother/.ssh; install -d -o nvother /home/nvother/.ssh; ln -s /etc/shadow /home/nvother/.ssh/authorized_keys",
		"a hard link":            "rm -rf /home/nvother/.ssh; install -d -o nvother /home/nvother/.ssh; echo x > /home/foreign; ln /home/foreign /home/nvother/.ssh/authorized_keys",
		"a pipe":                 "rm -rf /home/nvother/.ssh; install -d -o nvother /home/nvother/.ssh; mkfifo /home/nvother/.ssh/authorized_keys",
		"somebody else's folder": "rm -rf /home/nvother/.ssh; install -d -o nvbackup /home/nvother/.ssh",
	} {
		sh(t, trap)
		if _, err := h.keyAdd(call(), secapi.KeyAdd{Account: "nvother", Key: tunnelLine, Owner: "x"}); err == nil {
			t.Errorf("%s was followed", name)
		}
		if _, err := h.keys(call(), struct{}{}); err != nil {
			t.Errorf("%s stops the list: %v", name, err)
		}
	}
	if now := sh(t, "sha256sum /etc/shadow"); now != shadow {
		t.Error("a file outside was changed")
	}
	if _, err := os.Stat("/root/authorized_keys"); err == nil {
		t.Error("a file was written into the home of root")
	}
	sh(t, "rm -rf /home/nvother/.ssh")
	if _, err := h.keyAdd(call(), secapi.KeyAdd{Account: "nvother", Key: tunnelLine, Owner: "x"}); err != nil {
		t.Error(err)
	}
	if got := sh(t, "stat -c '%U %a' /home/nvother/.ssh /home/nvother/.ssh/authorized_keys"); got != "nvother 700\nnvother 600\n" {
		t.Errorf("owner and rights: %s", got)
	}
	for name, k := range map[string]secapi.KeyAdd{
		"two lines":        {Account: "nvadmin", Key: tunnelLine + "\n" + formerLine, Owner: "x"},
		"options":          {Account: "nvadmin", Key: `command="id" ` + formerLine, Owner: "x"},
		"no owner":         {Account: "nvadmin", Key: tunnelLine},
		"owner with lines": {Account: "nvadmin", Key: tunnelLine, Owner: "x\n" + formerLine},
		"system account":   {Account: "daemon", Key: tunnelLine, Owner: "x"},
		"no account":       {Account: "../root", Key: tunnelLine, Owner: "x"},
		"no key":           {Account: "nvadmin", Key: "hello", Owner: "x"},
		"a past end":       {Account: "nvadmin", Key: tunnelLine, Owner: "x", Until: &time.Time{}},
	} {
		if _, err := h.keyAdd(call(), k); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSEC06_ReadsRealFailures(t *testing.T) {
	h := gate(t)
	start := time.Now().Add(-time.Second)
	wrong := ssh.Password("wrong")
	can("nvadmin", wrong)
	can("x from 192.0.2.66 port 1 ssh2", wrong)
	k, _ := newKey(t)
	can("nvadmin", ssh.PublicKeys(k))
	time.Sleep(500 * time.Millisecond)
	out, err := h.attempts(call(), secapi.AttemptsIn{Since: start})
	if err != nil || len(out.Failures) != 1 || out.Failures[0].From.String() != "127.0.0.1" || len(out.Failures[0].At) != 3 || out.Mark == "" {
		t.Fatalf("%+v %v", out, err)
	}
	out, err = h.attempts(call(), secapi.AttemptsIn{After: out.Mark})
	if err != nil || len(out.Failures) != 0 {
		t.Errorf("after the mark: %+v %v", out, err)
	}
	for _, bad := range []string{"--root=/", "s=1 -M x", strings.Repeat("a=1;", 200) + "a=1"} {
		if _, err := h.attempts(call(), secapi.AttemptsIn{After: bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
