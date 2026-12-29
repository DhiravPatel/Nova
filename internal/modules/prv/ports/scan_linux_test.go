package ports

import (
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPRV01_TableLine(t *testing.T) {
	l, ok := line("   1: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 34567 1 0000 100 0 0 10 0")
	if !ok || l.Port != 8080 || l.Address != netip.MustParseAddr("127.0.0.1") || l.UID != 1000 || l.Inode != 34567 {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := line("   1: 0100007F:1F90 0200007F:1234 01 0 0 0 1000 0 1"); ok {
		t.Fatal("an open connection is not a listener")
	}
	if _, err := hex.DecodeString("xx"); err == nil {
		t.Fatal()
	}
}

func TestPRV01_T04_RealOnly6(t *testing.T) {
	for _, only := range []int{0, 1} {
		lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) { _ = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, only) })
		}}
		// A name for the family keeps Go from choosing the option itself.
		s, err := lc.Listen(context.Background(), "tcp6", "[::]:0")
		if err != nil {
			t.Skip("no version 6 here")
		}
		port := s.Addr().(*net.TCPAddr).Port
		l, err := Listeners()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(l, func(x Listener) bool { return x.Port == port })
		if i < 0 || l[i].Only6 != (only == 1) || l[i].Cgroup == 0 || l[i].UID != uint32(os.Getuid()) {
			t.Fatalf("only=%d %+v", only, l[max(i, 0)])
		}
		s.Close()
	}
}

// With root rights: a program of another account is found although the helper
// may not look into its open files (its unit has no CAP_SYS_PTRACE).
func TestPRV01_T02_ProgramOfAnotherAccount(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	const port = 18643
	c := exec.Command("/usr/bin/systemd-run", "--quiet", "--collect", "--unit=prv-test-port", "--uid=65534", "/usr/bin/python3", "-m", "http.server", "--bind", "127.0.0.1", "18643")
	if out, err := c.CombinedOutput(); err != nil {
		t.Skipf("%v %s", err, out)
	}
	defer exec.Command("/usr/bin/systemctl", "stop", "prv-test-port.service").Run()
	find := func() (Entry, bool) {
		l, err := Scan()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(l, func(e Entry) bool { return e.Port == port })
		if i < 0 {
			return Entry{}, false
		}
		return l[i], true
	}
	var e Entry
	ok := false
	for i := 0; i < 100 && !ok; i++ {
		time.Sleep(50 * time.Millisecond)
		e, ok = find()
	}
	if !ok || !e.Certain || e.UID != 65534 || e.Unit.Name != "prv-test-port.service" || e.Program != "python3" {
		t.Fatalf("%v %+v", ok, e)
	}
	// Without the right to look into other programs, only the group remains.
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var d [2]unix.CapUserData
	if err := unix.Capget(&hdr, &d[0]); err != nil {
		t.Fatal(err)
	}
	for i := range d {
		d[i].Effective = 0
	}
	done := make(chan Entry)
	go func() {
		// This thread is thrown away afterwards, so nothing is given back.
		runtimeLock()
		if err := unix.Capset(&hdr, &d[0]); err != nil {
			t.Error(err)
		}
		e, _ := find()
		done <- e
	}()
	if e = <-done; !e.Certain || e.Program != "python3" || e.ID == 0 {
		t.Fatalf("without rights: %+v", e)
	}
}

func BenchmarkScan(b *testing.B) {
	for b.Loop() {
		if _, err := Scan(); err != nil {
			b.Fatal(err)
		}
	}
}
