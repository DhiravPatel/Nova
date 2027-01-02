package fil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// town is a helper whose / is a folder of the test, with files that matter.
func town(t *testing.T) (*helper, string) {
	t.Helper()
	h, _ := testing1(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.root = root
	for _, d := range []string{"/etc/sudoers.d", "/etc/ssh/sshd_config.d", "/etc/pam.d", "/etc/nginx", "/srv/app", "/var/lib/docker", "/usr/bin"} {
		if err := os.MkdirAll(root+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"/etc/sudoers", "/etc/shadow", "/etc/passwd", "/etc/fstab", "/etc/ssh/sshd_config", "/etc/sudoers.d/team", "/etc/pam.d/sudo", "/etc/nginx/nginx.conf", "/srv/app/app.conf", "/var/lib/docker/x", "/usr/bin/visudo"} {
		put(t, root+f, "as it was\n")
	}
	return h, root
}

// write tries to change a file by a path, with the version that is there.
func (h *helper) tryPath(t *testing.T, p string) error {
	t.Helper()
	v := ""
	if d, n, err := safefs.Resolve(Name(h.root + p)); err == nil {
		if st, err := d.Lstat(n); err == nil {
			v = st.Version()
		}
		d.Close()
	}
	_, err := h.write(call(t), protapi.WriteIn{Path: p, Version: v, Content: []byte("broken by the test\n"), Unchecked: true, Keep: 20})
	return err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFIL13_OtherNamesOfProtectedFiles(t *testing.T) {
	h, root := town(t)
	must(t, os.Symlink("../../etc/shadow", root+"/srv/app/link"))
	must(t, os.Symlink("../../etc", root+"/srv/app/folder"))
	must(t, os.Link(root+"/etc/shadow", root+"/srv/app/hard"))
	must(t, os.Link(root+"/etc/sudoers", root+"/srv/app/hard-sudo"))
	must(t, os.Link(root+"/etc/sudoers.d/team", root+"/srv/app/hard-team"))
	for _, p := range []string{"/etc/shadow", "/etc/passwd", "/etc/pam.d/sudo", "/var/lib/docker/x", "/usr/bin/visudo",
		"/srv/app/link", "/srv/app/folder/shadow", "/srv/app/folder/pam.d/sudo", "/srv/app/folder/sudoers", "/srv/app/hard", "/srv/app/hard-sudo", "/srv/app/hard-team",
		"/srv/app/../../etc/shadow", "/srv/./app/hard", "//etc/shadow", "/etc/sudoers/../shadow"} {
		if err := h.tryPath(t, p); err == nil {
			t.Errorf("%s was written", p)
		}
	}
	for _, p := range []string{"/srv/app/link", "/srv/app/folder/shadow", "/srv/app/hard", "/srv/app/hard-sudo", "/srv/app/folder/pam.d/sudo"} {
		if _, err := h.read(call(t), protapi.ReadIn{Path: p}); code(err) != "FIL-REFUSED" {
			t.Errorf("%s was read: %v", p, err)
		}
	}
	// Without its checker a file that decides who gets in is not saved, also
	// if the request says that no test is wanted.
	for _, p := range []string{"/etc/ssh/sshd_config", "/etc/sudoers", "/etc/fstab"} {
		must(t, os.RemoveAll(root+"/usr/bin/visudo"))
		if err := h.tryPath(t, p); code(err) != "FIL-NO-CHECK" && code(err) != "FIL-13-E1" && code(err) != "FIL-REFUSED" {
			t.Errorf("%s without a test: %v", p, err)
		}
	}
	for _, f := range []string{"/etc/sudoers", "/etc/shadow", "/etc/passwd", "/etc/fstab", "/etc/ssh/sshd_config", "/etc/sudoers.d/team", "/etc/pam.d/sudo", "/var/lib/docker/x"} {
		if b, err := os.ReadFile(root + f); err != nil || string(b) != "as it was\n" {
			t.Errorf("%s is now %q %v", f, b, err)
		}
	}
	// An ordinary file is still written.
	if err := h.tryPath(t, "/srv/app/app.conf"); err != nil {
		t.Error(err)
	}
}

// The administrator keeps a file somewhere else, and the system has a link to
// it. It has the same rules there.
func TestFIL13_SpecialFileBehindALink(t *testing.T) {
	h, root := town(t)
	must(t, os.Rename(root+"/etc/sudoers.d/team", root+"/srv/app/team"))
	must(t, os.Symlink("/srv/app/team", root+"/etc/sudoers.d/team"))
	// The link is absolute, so it has to lead into the folder of the test.
	must(t, os.Remove(root+"/etc/sudoers.d/team"))
	must(t, os.Symlink(root+"/srv/app/team", root+"/etc/sudoers.d/team"))
	o, err := h.open("/srv/app/team", false)
	must(t, err)
	defer o.close()
	if o.as != "/etc/sudoers.d/team" || h.aboutOpened(o).Special != "sudo" {
		t.Errorf("as %q, %+v", o.as, h.aboutOpened(o))
	}
	must(t, os.Remove(root+"/usr/bin/visudo"))
	if err := h.tryPath(t, "/srv/app/team"); code(err) != "FIL-NO-CHECK" {
		t.Errorf("saved without a test: %v", err)
	}
	// A store on another disk.
	must(t, os.Rename(root+"/var/lib/docker", root+"/srv/docker"))
	must(t, os.Symlink(root+"/srv/docker", root+"/var/lib/docker"))
	if err := h.tryPath(t, "/srv/docker/x"); code(err) != "FIL-REFUSED" {
		t.Errorf("the store of Docker: %v", err)
	}
}

// Somebody who owns the folder exchanges it while the test of the content runs.
func TestFIL13_FolderReplacedDuringTheTest(t *testing.T) {
	h, root := town(t)
	h.run = nil // an ordinary file has no test; the exchange comes before the write
	p := "/srv/app/app.conf"
	o, err := h.open(Name(p), false)
	must(t, err)
	v := o.st.Version()
	must(t, os.Rename(root+"/srv/app", root+"/srv/aside"))
	must(t, os.Symlink(root+"/etc", root+"/srv/app"))
	was := o.path
	must(t, h.place(o))
	if o.path == was {
		t.Error("the move is not noticed")
	}
	o.close()
	if _, err := h.write(call(t), protapi.WriteIn{Path: p, Version: v, Content: []byte("x\n"), Keep: 20}); err == nil {
		t.Error("written through the new link")
	}
	if b, _ := os.ReadFile(root + "/srv/aside/app.conf"); string(b) != "as it was\n" {
		t.Errorf("now %q", b)
	}
}

// An addition for a service whose folder does not exist yet.
func TestFIL13_AdditionInANewFolder(t *testing.T) {
	h, root := town(t)
	must(t, os.MkdirAll(root+"/etc/systemd/system", 0o755))
	put(t, root+"/etc/systemd/system/shop.service", "[Service]\n")
	put(t, root+"/etc/systemd/system/nova-core.service", "[Service]\n")
	add := func(p string) error {
		_, err := h.write(call(t), protapi.WriteIn{Path: p, Content: []byte("[Service]\nNice=5\n"), Keep: 20})
		return err
	}
	if err := add("/etc/systemd/system/shop.service.d/override.conf"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(root + "/etc/systemd/system/shop.service.d"); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("%v %v", st, err)
	}
	for _, p := range []string{"/etc/systemd/system/nova-core.service.d/override.conf", "/etc/systemd/system/none.service.d/override.conf", "/etc/new/x.conf", "/etc/pam.d/new"} {
		if err := add(p); err == nil {
			t.Errorf("%s was made", p)
		}
		if _, err := os.Stat(filepath.Dir(root + p)); err == nil && filepath.Base(filepath.Dir(p)) != "pam.d" {
			t.Errorf("a folder was left for %s", p)
		}
	}
}

func TestFIL13_NamesByMounts(t *testing.T) {
	const list = `25 1 254:1 / / rw,relatime shared:1 - ext4 /dev/vda1 rw
30 25 0:25 / /run rw - tmpfs tmpfs rw
40 25 254:1 /etc /srv/e rw - ext4 /dev/vda1 rw
41 25 254:1 /etc/sudoers /srv/one rw - ext4 /dev/vda1 rw
42 25 254:1 /root/.ssh /mnt/my\040keys rw - ext4 /dev/vda1 rw
43 25 254:16 / /data rw - ext4 /dev/vdb rw
44 25 254:1 /etc /etc rw - ext4 /dev/vda1 rw
`
	for _, c := range []struct {
		id, path string
		want     []string
	}{
		{"40", "/srv/e/shadow", []string{"/etc/shadow"}},
		{"44", "/etc/shadow", []string{"/srv/e/shadow"}},
		{"25", "/etc/sudoers", []string{"/srv/e/sudoers", "/srv/one"}},
		{"42", "/mnt/my keys/authorized_keys", []string{"/root/.ssh/authorized_keys"}},
		{"43", "/data/etc/shadow", nil},
		{"25", "/srv/app/x", nil},
		{"40", "/srv/e/ssh/ssh_host_rsa_key", []string{"/etc/ssh/ssh_host_rsa_key"}},
	} {
		got, ok := aliases(list, c.id, c.path)
		slices.Sort(got)
		got = slices.Compact(got)
		if !ok || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q %v, expected %q", c.path, got, ok, c.want)
		}
	}
	for _, id := range []string{"", "99", "40"} {
		if _, ok := aliases(list, id, "/etc/shadow"); ok {
			t.Errorf("mount %q gave an answer", id)
		}
	}
}
