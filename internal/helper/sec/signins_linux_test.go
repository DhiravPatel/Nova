package sec

import (
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

// The real journal, which is only read:
// tools/vm testroot ./internal/helper/sec/ -test.run SEC07
func TestSEC07_T07_TheRealRecords(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	h := &helper{system: here()}
	begin := time.Now()
	_ = exec.Command("sudo", "-n", "/usr/bin/id", "nvsec-typed-word").Run()
	time.Sleep(time.Second)
	out, err := h.signins(talk(t), secapi.SigninsIn{Since: begin.Add(-time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(out.Signins, func(s secapi.Signin) bool {
		return s.Kind == secapi.ViaRaise && s.Program == "/usr/bin/id" && !s.Failed && s.Account == "root"
	}) {
		t.Errorf("sudo was not found: %+v", out)
	}
	if !markForm.MatchString(out.Mark) {
		t.Errorf("mark = %q", out.Mark)
	}
	again, err := h.signins(talk(t), secapi.SigninsIn{After: out.Mark})
	if err != nil || slices.ContainsFunc(again.Signins, func(s secapi.Signin) bool { return s.Program == "/usr/bin/id" && s.Account == "root" }) {
		t.Errorf("the mark did not hold: %+v %v", again, err)
	}
	now := time.Now()
	g, err := h.gaps(talk(t), secapi.GapsIn{Spans: []secapi.Span{{From: begin.Add(-time.Minute), To: now}}})
	if err != nil || len(g.Empty) != 0 || g.Since.IsZero() {
		t.Errorf("%+v %v", g, err)
	}
}

// In a network of its own: tools/vm testroot ./internal/helper/sec/ -test.run SEC17
func TestSEC17_T07_TheGuardInTheKernel(t *testing.T) {
	alone.Run(t)
	town(t)
	h := real(t)
	sh(t, `ip addr add 169.254.169.254/32 dev lo`)
	serve(t, "169.254.169.254:80")
	serve(t, "169.254.169.254:53")
	ask := func(who, port string) bool {
		t.Helper()
		argv := []string{"python3", "-c", "import socket;socket.create_connection(('169.254.169.254'," + port + "),2).close()"}
		switch who {
		case "container":
			argv = append([]string{"ip", "netns", "exec", "nvsec-outc"}, argv...)
		case "root":
		default:
			argv = append([]string{"runuser", "-u", who, "--"}, argv...)
		}
		return exec.Command(argv[0], argv[1:]...).Run() == nil
	}
	want := func(step string, l map[string]bool) {
		t.Helper()
		for who, ok := range l {
			if got := ask(who, "80"); got != ok {
				t.Errorf("%s: %s = %v", step, who, got)
			}
		}
	}
	out, err := h.identitySet(talk(t), secapi.IdentitySet{Mode: secapi.IdentityWatch})
	if err != nil || !out.Present || len(out.Seen) != 0 {
		t.Fatalf("%+v %v", out, err)
	}
	want("watch", map[string]bool{"daemon": true, "games": true, "root": true})
	if out, err = h.identity(talk(t), struct{}{}); err != nil || !slices.Equal(out.Seen, []string{"daemon", "games", "root"}) {
		t.Fatalf("seen = %+v %v", out, err)
	}
	if out, err = h.identitySet(talk(t), secapi.IdentitySet{Mode: secapi.IdentityGuard, Accounts: []string{"daemon"}}); err != nil {
		t.Fatal(err)
	}
	want("guard", map[string]bool{"daemon": true, "games": false, "root": true})
	if !ask("games", "53") {
		t.Error("the question for names was blocked as well")
	}
	if out, err = h.identity(talk(t), struct{}{}); err != nil || !slices.Contains(out.Seen, "games") {
		t.Errorf("a refused account was not noted: %+v %v", out, err)
	}
	// The own firewall does not count this table as a foreign one.
	w, err := h.look(t.Context())
	if err != nil || w.rules.Unread != 0 {
		t.Errorf("unread = %v %v", w.rules.Unread, err)
	}
	if out, err = h.identitySet(talk(t), secapi.IdentitySet{Mode: secapi.IdentityOff}); err != nil || out.Present {
		t.Errorf("%+v %v", out, err)
	}
	want("off", map[string]bool{"games": true})
	// Containers go through the server: another machine has the address.
	sh(t, `ip addr del 169.254.169.254/32 dev lo; ip -n nvsec-out addr add 169.254.169.254/32 dev lo; ip route add 169.254.169.254/32 dev eth9; ip -n nvsec-out route add 172.17.0.0/16 via 203.0.113.10; iptables -P FORWARD ACCEPT`)
	c := exec.Command("ip", "netns", "exec", "nvsec-out", "python3", "-c", "import socket\ns=socket.create_server(('0.0.0.0',80))\nwhile 1:\n c,_=s.accept(); c.close()")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	time.Sleep(time.Second)
	want("no guard", map[string]bool{"container": true})
	if _, err = h.identitySet(talk(t), secapi.IdentitySet{Mode: secapi.IdentityGuard}); err != nil {
		t.Fatal(err)
	}
	want("guard", map[string]bool{"container": false, "games": false, "root": true})
	if out, err = h.identity(talk(t), struct{}{}); err != nil || !slices.Equal(out.Inner, []netip.Addr{netip.MustParseAddr("172.17.0.2")}) {
		t.Errorf("inner = %+v %v", out, err)
	}
	if _, err = h.identitySet(talk(t), secapi.IdentitySet{Mode: secapi.IdentityGuard, Containers: true}); err != nil {
		t.Fatal(err)
	}
	want("containers chosen", map[string]bool{"container": true})
	if strings.Contains(identityTable(secapi.IdentityWatch, []int{0}, false), "reject") {
		t.Error("watching refuses somebody")
	}
}
