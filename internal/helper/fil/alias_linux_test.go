package fil

import (
	"os"
	"os/exec"
	"sync/atomic"
	"testing"

	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// Folders and files that are mounted a second time. Here the helper works on
// "/" itself, which is a copy in a mount namespace of the test.
func TestFIL13_MountedTwice(t *testing.T) {
	alone.Run(t)
	h, _ := testing1(t)
	sh := func(s string) {
		t.Helper()
		if out, err := exec.Command("sh", "-ec", s).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	state := func() string {
		out, err := exec.Command("sh", "-c", "sha256sum /etc/shadow /etc/passwd /etc/sudoers /etc/fstab /etc/ssh/sshd_config /etc/pam.d/sudo /root/.ssh/authorized_keys /etc/systemd/system/nova-core.service").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	sh(`mkdir -p /tmp/e /tmp/keys /tmp/app /root/.ssh; echo x > /root/.ssh/authorized_keys; echo "[Service]" > /etc/systemd/system/nova-core.service
touch /tmp/one /tmp/app/app.conf; mount --bind /etc /tmp/e; mount --bind /etc/sudoers /tmp/one; mount --bind /root/.ssh /tmp/keys; mkdir /tmp/ssh; mount --bind /etc/ssh /tmp/ssh`)
	before := state()
	for _, p := range []string{"/tmp/e/shadow", "/tmp/e/passwd", "/tmp/e/pam.d/sudo", "/tmp/e/sudoers", "/tmp/e/fstab", "/tmp/e/ssh/sshd_config", "/tmp/e/systemd/system/nova-core.service", "/tmp/one", "/tmp/keys/authorized_keys", "/tmp/ssh/sshd_config"} {
		if _, err := h.read(call(t), protapi.ReadIn{Path: p}); code(err) != "FIL-REFUSED" {
			t.Errorf("read %s: %v", p, err)
		}
		if err := h.tryPath(t, p); code(err) != "FIL-REFUSED" {
			t.Errorf("write %s: %v", p, err)
		}
	}
	if now := state(); now != before {
		t.Errorf("changed:\n%s\n%s", before, now)
	}
	// Something harmless that is mounted twice stays usable.
	if err := h.tryPath(t, "/tmp/app/app.conf"); err != nil {
		t.Error(err)
	}
	// Owner and mode, by way of a permitted place.
	sh(`mkdir -p /home/nv; mount --bind /etc /home/nv`)
	if _, err := change(t, filapi.RightsIn{Paths: []Name{"/home/nv/hostname"}, Owner: "nobody"}); err == nil || owner1(t, "/etc/hostname") != 0 {
		t.Errorf("a file of /etc was given away: %v", err)
	}
}

// Whoever owns the folder exchanges it, or the file in it, while root writes.
func TestFIL13_AnAttackerExchangesWhileRootWrites(t *testing.T) {
	alone.Run(t)
	h, _ := testing1(t)
	victims := []string{"/etc/victim", "/etc/shadow"}
	put(t, victims[0], "mine\n")
	shadow, err := os.ReadFile(victims[1])
	if err != nil {
		t.Fatal(err)
	}
	base := "/tmp/app"
	must(t, os.Mkdir(base, 0o777))
	must(t, os.Mkdir(base+"/d", 0o777))
	put(t, base+"/d/victim", "start\n")
	put(t, base+"/d/shadow", "start\n")
	must(t, os.Symlink("/etc", base+"/link"))
	var stop atomic.Bool
	over := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			// The folder becomes a link, and the file a second name or a link.
			_ = os.Rename(base+"/d", base+"/aside")
			_ = os.Rename(base+"/link", base+"/d")
			_ = os.Rename(base+"/d", base+"/link")
			_ = os.Rename(base+"/aside", base+"/d")
			_ = os.Link("/tmp/nv/etc/shadow", base+"/hard") // the same file, in the mount of /tmp
			_ = os.Rename(base+"/hard", base+"/d/shadow")
			_ = os.Remove(base + "/d/victim")
			_ = os.Symlink("/etc/victim", base+"/d/victim")
			_ = os.Remove(base + "/d/victim")
			_ = os.WriteFile(base+"/d/victim", []byte("start\n"), 0o600)
			n++
		}
		over <- n
	}()
	wrote := 0
	for range 2000 {
		for _, n := range []string{"victim", "shadow"} {
			p := base + "/d/" + n
			f, err := h.read(call(t), protapi.ReadIn{Path: p})
			if err != nil {
				continue
			}
			if _, err := h.write(call(t), protapi.WriteIn{Path: p, Version: f.Version, Content: []byte("broken\n"), Keep: 5}); err == nil {
				wrote++
			}
		}
	}
	stop.Store(true)
	n := <-over
	t.Logf("%d exchanges, %d writes went to the attacker's own files", n, wrote)
	if b, _ := os.ReadFile(victims[0]); string(b) != "mine\n" {
		t.Errorf("/etc/victim is now %q", b)
	}
	if b, _ := os.ReadFile(victims[1]); string(b) != string(shadow) {
		t.Error("/etc/shadow was changed")
	}
	if n < 100 {
		t.Errorf("only %d exchanges", n)
	}
}
