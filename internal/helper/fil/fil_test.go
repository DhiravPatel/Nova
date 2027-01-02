package fil

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/ops"
)

func call(t *testing.T) *ops.Call {
	return &ops.Call{Context: t.Context(), Log: slog.New(slog.DiscardHandler)}
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func testing1(t *testing.T) (*helper, string) {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &helper{dir: t.TempDir(), now: time.Now, run: func(context.Context, map[string]string, string, ...string) (string, error) { return "", nil },
		reload: func(context.Context) error { return nil }}, d
}

func put(t *testing.T, p, s string) string {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFIL13_RefusedPlaces(t *testing.T) {
	for _, p := range []string{"/etc/shadow", "/etc/passwd", "/etc/pam.d/sudo", "/proc/1/environ", "/dev/vda", "/boot/grub/grub.cfg", "/root/.ssh/authorized_keys", "/home/a/.ssh/id_ed25519",
		"/home/a/.gnupg/x", "/etc/ssh/ssh_host_ed25519_key", "/var/lib/nova/records.db", "/etc/nova/x", "/usr/lib/nova/nova", "/etc/ssl/private/site.key", "/usr/bin/sudo",
		"/etc/systemd/system/nova-core.service", "/etc/systemd/system/nova-helper.service.d/override.conf", "/usr/lib/systemd/system/nova@.service"} {
		if refused(p) == "" {
			t.Errorf("%s is handed over", p)
		}
	}
	for _, p := range []string{"/etc/nginx/nginx.conf", "/etc/ssh/sshd_config", "/etc/sudoers", "/etc/fstab", "/etc/systemd/system/shop.service", "/etc/systemd/system/novation.service", "/srv/a/.env"} {
		if why := refused(p); why != "" {
			t.Errorf("%s is refused: %s", p, why)
		}
	}
}

func TestFIL13_HostileValues(t *testing.T) {
	h, d := testing1(t)
	p := put(t, d+"/a.conf", "one\n")
	c := call(t)
	for _, bad := range []string{"", "/", "a.conf", "./a.conf", d + "/../x", d + "//a.conf", d + "/a.conf/", d + "/a\x00b", "-rf"} {
		if _, err := h.read(c, protapi.ReadIn{Path: bad}); code(err) != "INVALID" {
			t.Errorf("read %q: %v", bad, err)
		}
	}
	f, err := h.read(c, protapi.ReadIn{Path: p})
	if err != nil || string(f.Content) != "one\n" {
		t.Fatal(f, err)
	}
	good := protapi.WriteIn{Path: p, Version: f.Version, Content: []byte("two\n"), By: "Ada", Reason: "why", Keep: 20}
	for name, turn := range map[string]func(*protapi.WriteIn){
		"INVALID line in reason": func(w *protapi.WriteIn) { w.Reason = "a\nb" }, "INVALID name": func(w *protapi.WriteIn) { w.By = "a\x1b[2J" },
		"INVALID keep": func(w *protapi.WriteIn) { w.Keep = 0 }, "FIL-NO-TEXT": func(w *protapi.WriteIn) { w.Content = []byte("a\x00") },
		"FIL-TOO-LARGE": func(w *protapi.WriteIn) { w.Content = make([]byte, protapi.Most+1) }, "FIL-REFUSED key": func(w *protapi.WriteIn) { w.Content = []byte("-----BEGIN PRIVATE KEY-----") },
		"FIL-13-E2": func(w *protapi.WriteIn) { w.Version = "older" }, "FIL-GONE none": func(w *protapi.WriteIn) { w.Path, w.Version = d+"/new.conf", "" },
	} {
		w := good
		turn(&w)
		want, _, _ := strings.Cut(name, " ")
		if _, err := h.write(c, w); code(err) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "one\n" {
		t.Errorf("changed to %q", b)
	}
	// A link is never written through, neither the file nor a folder above.
	for _, l := range [][2]string{{d + "/a.conf", d + "/link.conf"}, {d, d + "/folder"}} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, via := range []string{d + "/link.conf", d + "/folder/a.conf"} {
		w := good
		w.Path = via
		if _, err := h.write(c, w); err == nil {
			t.Errorf("written through %s", via)
		}
		// Reading follows it and says where the file really is.
		if f, err := h.read(c, protapi.ReadIn{Path: via}); err != nil || f.Path != p {
			t.Errorf("read through %s: %+v %v", via, f, err)
		}
	}
	if _, err := h.restore(c, protapi.RestoreIn{Path: p, ID: "../../etc/passwd", Version: f.Version, Keep: 20}); code(err) != "INVALID" {
		t.Error(err)
	}
}

func TestFIL13_T01_T09_KeepsAndRestores(t *testing.T) {
	h, d := testing1(t)
	p := put(t, d+"/a.conf", "line 0\n")
	c := call(t)
	f, err := h.read(c, protapi.ReadIn{Path: p})
	if err != nil {
		t.Fatal(err)
	}
	v := f.Version
	for i := 1; i <= 8; i++ {
		w, err := h.write(c, protapi.WriteIn{Path: p, Version: v, Content: []byte("line " + strings.Repeat("x", i) + "\n"), By: "Ada", Reason: "turn", Keep: 5})
		if err != nil {
			t.Fatal(err)
		}
		v = w.Version
	}
	l, err := h.versions(c, protapi.ReadIn{Path: p})
	if err != nil || len(l) != 5 || l[0].By != "Ada" || l[0].Reason != "turn" {
		t.Fatalf("%+v %v", l, err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode())
	}
	if _, err := h.restore(c, protapi.RestoreIn{Path: p, ID: l[0].ID, Version: v, Reason: "back", By: "Bo", Keep: 5}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "line xxxxxxx\n" {
		t.Errorf("restored %q", b)
	}
	// Somebody else changes the file in between.
	put(t, p, "other")
	_, err = h.write(c, protapi.WriteIn{Path: p, Version: v, Content: []byte("mine"), Keep: 5})
	if code(err) != "FIL-13-E2" || !strings.Contains(err.Error(), "ago") {
		t.Error(err)
	}
}

// Without a way back that lasts nothing is changed.
func TestFIL13_T01_TheWayBackIsOnTheDisk(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read every folder")
	}
	h, d := testing1(t)
	p := put(t, d+"/a.conf", "old\n")
	c := call(t)
	f, err := h.read(c, protapi.ReadIn{Path: p})
	if err != nil {
		t.Fatal(err)
	}
	// Files can be made in this folder, but it cannot be opened to write it to the disk.
	kept := h.folder(p)
	if err := os.Mkdir(kept, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(kept, 0o700) })
	if _, err := h.write(c, protapi.WriteIn{Path: p, Version: f.Version, Content: []byte("new\n"), Keep: 5}); err == nil {
		t.Error("changed although the version before may be lost")
	}
	if b, _ := os.ReadFile(p); string(b) != "old\n" {
		t.Errorf("%q", b)
	}
	_ = os.Chmod(kept, 0o700)
	if l := ids(kept); len(l) != 0 {
		t.Errorf("a version stayed of a change that never was: %v", l)
	}
}

func TestFIL13_T10_DifferenceHidesSecrets(t *testing.T) {
	d := difference("/etc/app.conf", []byte("a\npassword = hunter2hunter2\nc\n"), []byte("a\npassword = correct-horse-battery\nc\nd\n"))
	if strings.Contains(d, "hunter2") || strings.Contains(d, "horse") || !strings.Contains(d, "+4 d") || !strings.Contains(d, "-2 ") {
		t.Errorf("difference %q", d)
	}
	if d := difference("/srv/a/.env", []byte("K=secretvalue\n"), []byte("K=othervalue\n")); strings.Contains(d, "value") {
		t.Errorf("difference %q", d)
	}
}

func TestFIL13_T04_StartStays(t *testing.T) {
	old := "UUID=1 / ext4 defaults 0 1\nUUID=2 /data ext4 defaults 0 2\n"
	for content, want := range map[string]string{
		old: "", old + "UUID=3 /more ext4 defaults,nofail 0 2\n": "", old + "# x\n/swap none swap sw 0 0\n": "",
		old + "UUID=3 /more ext4 defaults 0 2\n": "FIL-LOCKOUT", "UUID=2 /data ext4 defaults 0 2\n": "FIL-LOCKOUT", old + "UUID=3\n": "FIL-13-E1",
	} {
		if err := startStays([]byte(old), []byte(content)); code(err) != want {
			t.Errorf("%q: %v, expected %q", content, err, want)
		}
	}
}

// Nobody among the known people had full rights before, for example because the
// account has a number below 1000. That must not switch the check off.
func TestFIL13_T04_NobodyKnownIsNoPermission(t *testing.T) {
	h, _ := testing1(t)
	h.run = func(context.Context, map[string]string, string, ...string) (string, error) {
		return `{"User_Specs": []}`, nil
	}
	if err := h.sudoStays(t.Context(), map[string]string{"/etc/sudoers": "/tmp/new"}); err == nil || (code(err) != "FIL-LOCKOUT" && code(err) != "FIL-CHECK-FAILED") {
		t.Errorf("accepted: %v", err)
	}
}
