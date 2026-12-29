package diag

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nova-desktop/nova/internal/paths"
)

func TestINS12_T07_Address(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:8443": "fits", "localhost:8443/x": "fits", "http://127.0.0.1:8443": "number", "http://[::1]:8443": "number",
		"https://localhost:8443": "https", "http://localhost": "port-missing", "http://203.0.113.9:8443": "not-local", "http://localhost.evil.example:8443": "not-local",
		"": "not-an-address", "http://": "not-an-address", "ftp://localhost:1": "not-an-address", "http://a b": "not-an-address",
	} {
		if l := Address(in, 8443); l.Finding != want {
			t.Errorf("%q: %s, wanted %s", in, l.Finding, want)
		}
	}
}

func TestINS12_T03_TheFirstBrokenLink(t *testing.T) {
	f, n := First([]Link{{ID: "a", State: OK}, {ID: "b", State: Warn}, {ID: "c", State: Broken}, {ID: "d", State: Broken}})
	if n != 2 || f == nil || f.ID != "c" {
		t.Fatal(f, n)
	}
}

func TestINS07_T04_Forwarding(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("d/10.conf", "Port 22\nallowtcpforwarding no\n")
	for text, want := range map[string]string{
		"": "allowed", "AllowTcpForwarding yes\nAllowTcpForwarding no\n": "allowed", "#AllowTcpForwarding no\n": "allowed", "AllowTcpForwarding no\n": "forbidden",
		"AllowTcpForwarding=remote\n": "forbidden", "AllowTcpForwarding local\n": "allowed", "DisableForwarding yes\n": "forbidden",
		"Match User x\nAllowTcpForwarding no\n": "allowed", "Include d/*.conf\nAllowTcpForwarding yes\n": "forbidden",
	} {
		if l := forwarding(write("sshd_config", text)); l.Finding != want {
			t.Errorf("%q: %s, wanted %s", text, l.Finding, want)
		}
	}
	if l := forwarding(filepath.Join(dir, "none")); l.State != Unknown {
		t.Fatal(l)
	}
	if l := forwarding(write("loop", "Include loop\n")); l.State != Unknown {
		t.Fatal("a circle of includes", l)
	}
}

func TestINS12_FrontDoorAndParts(t *testing.T) {
	answer := `{"version":"1"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	port := s.Listener.Addr().(*net.TCPAddr).Port
	if l := frontDoor(context.Background(), port); l.State != OK {
		t.Fatal(l)
	}
	answer = "<html>"
	if l := frontDoor(context.Background(), port); l.Finding != "wrong-answer" {
		t.Fatal(l)
	}
	s.Close()
	if l := frontDoor(context.Background(), port); l.Finding != "refused" {
		t.Fatal(l)
	}
	if l := parts(context.Background(), paths.Dev(t.TempDir())); l.State != Broken || len(l.Data["missing"].([]string)) != 3 {
		t.Fatal(l)
	}
	if l := disk(t.TempDir()); l.State == Unknown {
		t.Fatal(l)
	}
}
