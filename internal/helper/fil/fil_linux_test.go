package fil

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/fil/rights"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// These tests run with tools/vm testroot. None of them may write a file of the
// machine below /etc: one did, and a mistake in the check took sudo away from
// everybody. They work on a copy of /etc in a folder of the test. The programs
// that test the settings see this copy at its usual place, in a mount namespace
// of their own.
func real(t *testing.T) *helper {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root (tools/vm testroot)")
	}
	root, err := os.MkdirTemp("/var/tmp", "nvfil") // programs of a service do not see /tmp
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if out, err := exec.Command("/usr/bin/cp", "-a", "/etc", root+"/etc").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, d := range []string{"usr", "bin", "sbin", "lib", "var"} {
		if err := os.Symlink("/"+d, root+"/"+d); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(root+"/srv", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/etc/sudoers", "/etc/ssh/sshd_config", "/etc/fstab"} {
		before, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if now, err := os.ReadFile(p); err != nil || !bytes.Equal(before, now) {
				t.Errorf("the test changed %s of the machine: %v", p, err)
			}
		})
	}
	return &helper{dir: t.TempDir(), root: root, now: time.Now, run: func(ctx context.Context, over map[string]string, like string, argv ...string) (string, error) {
		all := map[string]string{"/etc": root + "/etc"}
		maps.Copy(all, over)
		return outside.Run(ctx, 20*time.Second, outside.As{Over: all, Like: like}, argv...)
	}, reload: func(context.Context) error { return nil }}
}

// person adds an account with full rights to the copy.
func (h *helper) person(t *testing.T) {
	t.Helper()
	for f, l := range map[string]string{"/etc/passwd": "nvada:x:1977:1977::/home/nvada:/bin/bash\n", "/etc/group": "nvada:x:1977:\n", "/etc/sudoers": "\nroot ALL=(ALL:ALL) ALL\nnvada ALL=(ALL:ALL) ALL\n"} {
		b, err := os.ReadFile(h.at(f))
		if err == nil {
			err = os.WriteFile(h.at(f), append(b, l...), 0o440)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// judge calls only the check for a real file.
func (h *helper) judge(t *testing.T, p string, change func([]byte) []byte) error {
	t.Helper()
	o, err := h.open(Name(p), true)
	if err != nil {
		t.Fatal(err)
	}
	defer o.close()
	old, err := o.content()
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.check(t.Context(), o, old, protapi.WriteIn{Path: p, Content: change(old)})
	return err
}

func (h *helper) try(t *testing.T, p string, change func([]byte) []byte) error {
	t.Helper()
	before, err := os.ReadFile(h.at(p))
	if err != nil {
		t.Fatal(err)
	}
	f, err := h.read(call(t), protapi.ReadIn{Path: p})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.write(call(t), protapi.WriteIn{Path: f.Path, Version: f.Version, Content: change(before), Reason: "test", By: "test", Keep: 20})
	if err != nil {
		if now, _ := os.ReadFile(h.at(p)); !bytes.Equal(before, now) {
			t.Errorf("%s was changed in spite of %v", p, err)
		}
	}
	return err
}

func add(s string) func([]byte) []byte {
	return func(b []byte) []byte { return append(slices.Clone(b), s...) }
}

func TestFIL13_T02_T04_RealCheckers(t *testing.T) {
	h := real(t)
	h.person(t)
	for _, c := range []struct {
		name, file, want string
		change           func([]byte) []byte
	}{
		{"broken sudoers", "/etc/sudoers", "FIL-13-E1", add("\nthis is (not a rule\n")},
		{"nobody is root", "/etc/sudoers", "FIL-LOCKOUT", func([]byte) []byte { return []byte("Defaults env_reset\n") }},
		{"only root", "/etc/sudoers", "FIL-LOCKOUT", func([]byte) []byte { return []byte("root ALL=(ALL:ALL) ALL\n") }},
		{"root has no rule", "/etc/sudoers", "FIL-LOCKOUT", func([]byte) []byte { return []byte("nvada ALL=(ALL:ALL) ALL\n") }},
		{"a good rule", "/etc/sudoers", "", add("\nDefaults:nvada !lecture\n")},
		{"broken sshd", "/etc/ssh/sshd_config", "FIL-13-E1", func(b []byte) []byte { return append([]byte("NoSuchWord yes\n"), b...) }},
		{"no way in", "/etc/ssh/sshd_config", "FIL-LOCKOUT", func(b []byte) []byte {
			return append([]byte("PubkeyAuthentication no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n"), b...)
		}},
		{"nobody comes in", "/etc/ssh/sshd_config", "FIL-LOCKOUT", func(b []byte) []byte { return append([]byte("AllowUsers no-such-account\n"), b...) }},
		{"start", "/etc/fstab", "FIL-LOCKOUT", add("\nUUID=00000000-0000-0000-0000-000000000000 /mnt/x ext4 defaults 0 2\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := h.judge(t, c.file, c.change)
			if code(err) != c.want {
				t.Errorf("%v, expected %s", err, c.want)
			}
			if c.want == "FIL-13-E1" && !strings.Contains(err.Error(), "line") {
				t.Errorf("no line in %q", err)
			}
		})
	}
}

// A unit with a mistake, and one without, at its real place.
func TestFIL13_T01_RealUnit(t *testing.T) {
	h := real(t)
	p := "/etc/systemd/system/fil-trial.service"
	if err := os.WriteFile(h.at(p), []byte("[Service]\nExecStart=/usr/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.try(t, p, func([]byte) []byte { return []byte("[Service]\nExecStart=relative/path\n") }); code(err) != "FIL-13-E1" {
		t.Errorf("a mistake is accepted: %v", err)
	}
	if err := h.try(t, p, func([]byte) []byte { return []byte("[Service]\nExecStart=/usr/bin/true\nUser=nobody\n") }); err != nil {
		t.Errorf("a good unit: %v", err)
	}
	if b, _ := os.ReadFile(h.at(p)); !strings.Contains(string(b), "nobody") {
		t.Errorf("content %q", b)
	}
	if a := h.about("/etc/sudoers"); a.Special != "sudo" || a.Package != "sudo" || a.Beside != "/etc/sudoers.d/local" {
		t.Errorf("about sudoers: %+v", a)
	}
}

func TestFIL13_KeepsOwnerModeAndAttributes(t *testing.T) {
	h := real(t)
	d := h.root + "/srv"
	p := put(t, d+"/x.conf", "a\n")
	if err := os.Chown(p, 33, 4); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setxattr(p, "user.note", []byte("keep me"), 0); err != nil {
		t.Logf("no attributes here: %v", err)
	}
	if err := h.try(t, "/srv/x.conf", add("b\n")); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	s := st.Sys().(*syscall.Stat_t)
	if s.Uid != 33 || s.Gid != 4 || st.Mode().Perm() != 0o640 {
		t.Errorf("owner %d:%d mode %v", s.Uid, s.Gid, st.Mode())
	}
	// A second name in a folder that somebody else owns may point anywhere.
	if err := os.Chown(d, 33, 33); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, d+"/second"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.read(call(t), protapi.ReadIn{Path: "/srv/second"}); code(err) != "FIL-REFUSED" {
		t.Errorf("a second name was read: %v", err)
	}
}

func change(t *testing.T, in filapi.RightsIn) (*rights.Work, error) {
	t.Helper()
	ch, err := rights.Check(in)
	if err != nil {
		return nil, err
	}
	w := &rights.Work{Ctx: t.Context(), Root: true, Allow: mayChange, Old: func([]filapi.OldRights) error { return nil }, Told: func(Name, int64) {}}
	return w, w.Do(ch)
}

func owner1(t *testing.T, p string) uint32 {
	t.Helper()
	st, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Sys().(*syscall.Stat_t).Uid
}

// An attacker owns the folder and exchanges a folder for a link while root
// works in it. Nothing behind the link may change.
func TestFIL11_AnAttackerExchangesALink(t *testing.T) {
	real(t)
	base, err := os.MkdirTemp("/srv", "nvfil")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	victim := t.TempDir()
	put(t, victim+"/f", "x")
	_ = os.Chmod(base, 0o777)
	_ = os.MkdirAll(base+"/in/sub", 0o777)
	put(t, base+"/in/sub/f", "x")
	if err := os.Symlink(victim, base+"/link"); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	over := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			if exec.Command("/usr/bin/mv", "--exchange", base+"/in/sub", base+"/link").Run() != nil {
				_ = os.Rename(base+"/in/sub", base+"/aside")
				_ = os.Rename(base+"/link", base+"/in/sub")
				_ = os.Rename(base+"/in/sub", base+"/link")
				_ = os.Rename(base+"/aside", base+"/in/sub")
			}
			n++
		}
		over <- n
	}()
	for range 300 {
		_, _ = change(t, filapi.RightsIn{Paths: []Name{Name(base + "/in")}, Inside: true, Owner: "nobody"})
		_, _ = change(t, filapi.RightsIn{Paths: []Name{Name(base + "/in/sub/f")}, Owner: "nobody"})
	}
	stop.Store(true)
	if n := <-over; n < 10 {
		t.Errorf("only %d exchanges", n)
	}
	if owner1(t, victim+"/f") != 0 || owner1(t, victim) != 0 {
		t.Fatal("something behind the link was changed")
	}
}

func TestFIL11_OnlyPermittedPlaces(t *testing.T) {
	real(t)
	base, err := os.MkdirTemp("/srv", "nvfil")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	p := put(t, base+"/f", "x")
	if w, err := change(t, filapi.RightsIn{Paths: []Name{Name(p)}, Owner: "nobody"}); err != nil || w.Out.Changed != 1 || owner1(t, p) == 0 {
		t.Errorf("%+v %v", w, err)
	}
	// These belong to the machine, so only the decision is asked for.
	homes, _ := filepath.Glob("/home/*")
	for _, bad := range append([]string{"/srv", "/etc/hostname", "/usr/bin/true", "/tmp", "/var/lib/nova", "/home"}, homes...) {
		d, err := safefs.Open(Name(bad).Parent())
		if err != nil {
			t.Fatal(err)
		}
		if mayChange(d, Name(bad).Base(), safefs.Info{}, true) == nil {
			t.Errorf("%s could be given away", bad)
		}
		d.Close()
	}
	// Programs with the rights of root, and files with a second name.
	suid := put(t, base+"/suid", "x")
	_ = os.Chmod(suid, 0o755|os.ModeSetuid)
	other, err := os.MkdirTemp("/srv", "nvfil")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(other)
	put(t, other+"/f", "x")
	if err := os.Link(other+"/f", base+"/second"); err != nil {
		t.Fatal(err)
	}
	w, _ := change(t, filapi.RightsIn{Paths: []Name{Name(base)}, Inside: true, Owner: "nobody"})
	if owner1(t, suid) != 0 || owner1(t, other+"/f") != 0 || w.Out.LeftCount != 2 {
		t.Errorf("%+v", w.Out)
	}
}
