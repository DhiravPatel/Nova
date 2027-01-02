package alone

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

const inside = "NOVA_TEST_ALONE"

// Run begins every root test that changes accounts, settings in /etc, the
// firewall or an SSH server. The test calls itself again in mount and network
// namespaces of its own; there Run returns, and outside of them the test ends
// with the result from inside.
//
// Inside, /etc, /home, /root, /tmp and /var/mail are copies or empty, and all
// other files of the system can only be read. /run is still that of the
// machine, and systemd sees nothing of it.
func Run(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root in the Linux machine")
	}
	if os.Getenv(inside) == t.Name() {
		scratch(t)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("unshare", "-m", "-n", self, "-test.run", "^"+t.Name()+"$", "-test.v", "-test.timeout", "150s")
	c.Env = append(os.Environ(), inside+"="+t.Name())
	out, err := c.CombinedOutput()
	t.Log("\n" + string(out))
	if err != nil {
		t.Fatal(err)
	}
	t.SkipNow() // the work was done inside; the log shows its result
}

// scratch makes the copies. Nothing else happens before they are proven.
func scratch(t *testing.T) {
	t.Helper()
	space := func(pid string) string {
		s, err := os.Readlink("/proc/" + pid + "/ns/mnt")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if space("self") == space("1") {
		t.Fatal("this test would change the real machine: it has no file tree of its own")
	}
	if out, err := exec.Command("sh", "-ec", `mount --make-rprivate /
mount -t tmpfs -o mode=1777 none /tmp
mount -t tmpfs none /var/mail
mkdir -m 700 /tmp/nv; mkdir /tmp/nv/home; mkdir -m 700 /tmp/nv/root; cp -a /etc /tmp/nv/etc
mount --bind /tmp/nv/etc /etc; mount --bind /tmp/nv/home /home; mount --bind /tmp/nv/root /root
mount -o remount,bind,ro /
ip link set lo up`).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	device := func(p string) uint64 {
		var s unix.Stat_t
		if err := unix.Stat(p, &s); err != nil {
			t.Fatal(err)
		}
		return uint64(s.Dev) //nolint:unconvert // differs between processors
	}
	var fs unix.Statfs_t
	if err := unix.Statfs("/usr", &fs); err != nil {
		t.Fatal(err)
	}
	if fs.Flags&unix.ST_RDONLY == 0 {
		t.Fatal("the real files can still be written")
	}
	for _, p := range []string{"/etc", "/home", "/root"} {
		if device(p) != device("/tmp") {
			t.Fatalf("%s is the real one", p)
		}
	}
}
