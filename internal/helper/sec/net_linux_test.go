package sec

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/ticket"
)

// These tests change firewalls and SSH servers for real. They run as root in
// a network and a file tree of their own: the test calls itself again there,
// so the machine keeps its own rules.
func alone(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root in the Linux machine")
	}
	if os.Getenv("NV_SEC_ALONE") == t.Name() {
		scratch(t)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("unshare", "-m", "-n", self, "-test.run", "^"+t.Name()+"$", "-test.v", "-test.timeout", "150s")
	c.Env = append(os.Environ(), "NV_SEC_ALONE="+t.Name())
	out, err := c.CombinedOutput()
	t.Log("\n" + string(out))
	if err != nil {
		t.Fatal(err)
	}
	t.SkipNow() // the work was done inside; the log shows its result
}

// scratch gives the test copies of /etc, /home and /root, and makes the real
// file system read-only for it. Whatever a wrong check does, the machine stays
// as it is. Nothing is written before both are proven.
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
	sh(t, `mount --make-rprivate /
mount -t tmpfs -o mode=1777 none /tmp
mount -t tmpfs none /var/mail
mkdir -m 700 /tmp/nv; mkdir /tmp/nv/home; mkdir -m 700 /tmp/nv/root; cp -a /etc /tmp/nv/etc
mount --bind /tmp/nv/etc /etc; mount --bind /tmp/nv/home /home; mount --bind /tmp/nv/root /root
mount -o remount,bind,ro /`)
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

func sh(t testing.TB, script string) string {
	t.Helper()
	out, err := exec.Command("sh", "-ec", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

// clock stands in for the timer of systemd.
type clock struct {
	h     *helper
	again func(context.Context, string) error
}

func (clock) Arm(context.Context, time.Duration) error { return nil }
func (clock) Disarm(context.Context) error             { return nil }
func (c clock) Unit(ctx context.Context, n string, _ bool) error {
	return c.again(ctx, n)
}
func (clock) Proof(context.Context, time.Time) (string, error) { return "SSH by test", nil }

func call() *ops.Call {
	return &ops.Call{Context: context.Background(), Claims: ticket.Claims{Person: "p1"}, Log: slog.New(slog.DiscardHandler)}
}

func real(t *testing.T) *helper {
	t.Helper()
	s := here()
	dir := t.TempDir()
	h := &helper{system: s, dir: filepath.Join(dir, "firewall"), settle: 300 * time.Millisecond}
	s.big = func(ctx context.Context, argv ...string) (string, error) { return child(ctx, "", argv...) }
	s.again = func(ctx context.Context, u string) error {
		switch u {
		case firewallUnit:
			_, err := child(ctx, "", "/usr/sbin/nft", "-f", h.rulesFile())
			return err
		case ufwUnit:
			_, err := child(ctx, "", "/usr/lib/ufw/ufw-init", "force-reload")
			return err
		}
		return errors.New("unexpected unit " + u)
	}
	s.load = func(context.Context, string) error { return nil }
	s.signedIn = func() ([]netip.Addr, error) { return nil, nil }
	h.keep = &safety.Keeper{Dir: filepath.Join(dir, "safety"), M: clock{h, s.again}, Now: time.Now}
	return h
}

// town builds the surroundings: a stranger in the internet, a neighbour in a
// private network, and a container.
func town(t *testing.T) {
	t.Helper()
	n := "nvsec-out"
	_ = exec.Command("ip", "netns", "del", n).Run()
	_ = exec.Command("ip", "netns", "del", n+"c").Run()
	sh(t, `mount --make-rprivate / ; mkdir -p /run/netns; mount -t tmpfs none /run/netns
ip link set lo up
ip netns add `+n+`; ip netns add `+n+`c
ip link add eth9 type veth peer name out0 netns `+n+`
ip addr add 203.0.113.10/24 dev eth9; ip addr add 10.5.0.1/24 dev eth9; ip addr add 2001:db8:5::1/64 dev eth9 nodad; ip link set eth9 up
ip route add default via 203.0.113.50 2>/dev/null || ip route add default dev eth9
ip -6 route add default dev eth9
ip -n `+n+` link set lo up; ip -n `+n+` addr add 203.0.113.50/24 dev out0; ip -n `+n+` addr add 203.0.113.51/24 dev out0; ip -n `+n+` addr add 10.5.0.2/24 dev out0; ip -n `+n+` addr add 2001:db8:5::2/64 dev out0 nodad; ip -n `+n+` link set out0 up
ip link add docker0 type veth peer name c0 netns `+n+`c
ip addr add 172.17.0.1/16 dev docker0; ip link set docker0 up
ip -n `+n+`c addr add 172.17.0.2/16 dev c0; ip -n `+n+`c link set c0 up; ip -n `+n+`c link set lo up; ip -n `+n+`c route add default via 172.17.0.1
echo 1 > /proc/sys/net/ipv4/ip_forward
iptables -t nat -N DOCKER; iptables -t nat -A PREROUTING -m addrtype --dst-type LOCAL -j DOCKER
iptables -t nat -A DOCKER ! -i docker0 -p tcp --dport 8090 -j DNAT --to-destination 172.17.0.2:80
iptables -N DOCKER; iptables -I FORWARD -o docker0 -j DOCKER; iptables -A DOCKER -d 172.17.0.2/32 ! -i docker0 -o docker0 -p tcp --dport 80 -j ACCEPT`)
	c := exec.Command("ip", "netns", "exec", n+"c", "python3", "-c", "import socket\ns=socket.create_server(('0.0.0.0',80))\nwhile 1:\n c,_=s.accept(); c.close()")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
}

func serve(t *testing.T, addr string) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("x"))
			go func() { b := make([]byte, 1); _, _ = c.Read(b); c.Close() }()
		}
	}()
}

const (
	world4, world6, lan = "203.0.113.10", "2001:db8:5::1", "10.5.0.1"
)

// gets tells whether a real connection from outside arrives.
func gets(t *testing.T, to, port string) bool {
	t.Helper()
	return exec.Command("ip", "netns", "exec", "nvsec-out", "timeout", "1", "bash", "-c", "exec 3<>/dev/tcp/"+to+"/"+port).Run() == nil
}

func expect(t *testing.T, what, port string, four, six, near bool) {
	t.Helper()
	for to, want := range map[string]bool{world4: four, world6: six, lan: near} {
		if got := gets(t, to, port); got != want {
			t.Errorf("%s: port %s at %s: reachable %v, expected %v", what, port, to, got, want)
		}
	}
}

func reach(t *testing.T, h *helper, port int) secapi.Door {
	t.Helper()
	f, err := h.firewall(call(), struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Doors {
		if d.Port == port {
			return d
		}
	}
	t.Fatalf("door %d is not in the list: %+v", port, f.Doors)
	return secapi.Door{}
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func door(port int, who string, from ...string) fw.Door {
	d := fw.Door{Proto: "tcp", Port: port, Who: who}
	for _, f := range from {
		d.From = append(d.From, netip.MustParsePrefix(f))
	}
	return d
}

func TestSEC02_T01_OwnTable(t *testing.T) {
	alone(t)
	town(t)
	h := real(t)
	serve(t, ":5432")
	serve(t, ":22")
	h.listenersAs(t, 22, "sshd")
	expect(t, "before", "5432", true, true, true)
	if d := reach(t, h, 5432); d.Reach.Who != fw.Everyone {
		t.Errorf("before: %+v", d.Reach)
	}
	if d := reach(t, h, 8090); !d.Container || d.Reach.Who != fw.Everyone || !gets(t, world4, "8090") {
		t.Errorf("container before: %+v", d)
	}

	// An open connection from outside is the person's own.
	mine := exec.Command("ip", "netns", "exec", "nvsec-out", "bash", "-c", "exec 3<>/dev/tcp/"+world4+"/22; read -n1 <&3; sleep 60")
	if err := mine.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mine.Process.Kill(); _ = mine.Wait() }()
	time.Sleep(300 * time.Millisecond)
	_, err := h.firewallSet(call(), secapi.Change{Set: []fw.Door{door(22, fw.Nobody)}, Minutes: 2})
	if code(err) != "SEC-02-E1" {
		t.Fatalf("closing SSH for oneself: %v", err)
	}
	expect(t, "after a refusal", "22", true, true, true)

	on := true
	start := time.Now()
	w, err := h.firewallSet(call(), secapi.Change{Basis: &on, Minutes: 2, Set: []fw.Door{door(5432, fw.Private), door(22, fw.Everyone)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("applied in %v", time.Since(start))
	expect(t, "private", "5432", false, false, true)
	expect(t, "ssh", "22", true, true, true)
	if gets(t, world4, "8090") || !gets(t, lan, "8090") {
		t.Error("the basis does not reach the container")
	}
	if d := reach(t, h, 5432); d.Reach.Who != fw.Private || d.Before.Who != fw.Everyone {
		t.Errorf("private: %+v", d)
	}
	if d := reach(t, h, 8090); d.Reach.Who != fw.Private {
		t.Errorf("container: %+v", d.Reach)
	}
	if !slices.Contains(w.Plan.Closes, secapi.DoorKey{Proto: "tcp", Port: 8090}) {
		t.Errorf("plan: %+v", w.Plan)
	}
	if _, err := h.firewallSet(call(), secapi.Change{Basis: &on, Minutes: 2}); code(err) != "SAFETY-BUSY" {
		t.Errorf("a second change while one waits: %v", err)
	}
	// Nobody confirms: this is what the timer calls.
	if err := h.keep.Settle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	expect(t, "returned", "5432", true, true, true)
	if gets(t, world4, "8090") == false {
		t.Error("the container did not come back")
	}
	if out := sh(t, "nft list tables"); strings.Contains(out, "nova_firewall") {
		t.Error("the table is still there")
	}

	// A list, for a time, and a door that is closed for everybody.
	w, err = h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(5432, fw.List, "203.0.113.50/32"), door(8090, fw.Nobody)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.keep.Confirm(context.Background(), w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	expect(t, "list", "5432", true, false, false)
	expect(t, "nobody", "8090", false, false, false)
	if out := sh(t, "timeout 1 bash -c 'exec 3<>/dev/tcp/127.0.0.1/5432' && echo fine"); !strings.Contains(out, "fine") {
		t.Error("the server itself lost its own door")
	}
	d := door(5432, fw.Everyone)
	end := time.Now().Add(61 * time.Second)
	d.Until = &end
	w, err = h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{d}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.keep.Confirm(context.Background(), w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	expect(t, "for a time", "5432", true, true, true)
	if out, err := h.firewallTidy(call(), struct{}{}); err != nil || len(out.Ended) != 0 || out.Loaded {
		t.Errorf("tidy too early: %+v %v", out, err)
	}
	time.Sleep(time.Until(end) + 300*time.Millisecond)
	expect(t, "after the end, without NOVA", "5432", true, false, false)
	h.now = time.Now
	if out, err := h.firewallTidy(call(), struct{}{}); err != nil || len(out.Ended) != 1 {
		t.Errorf("tidy: %+v %v", out, err)
	}
	// Somebody empties all tables.
	sh(t, "nft flush ruleset")
	if f, _ := h.firewall(call(), struct{}{}); f.Loaded {
		t.Error("the missing table is not noticed")
	}
	if out, err := h.firewallTidy(call(), struct{}{}); err != nil || !out.Loaded {
		t.Errorf("tidy: %+v %v", out, err)
	}
	expect(t, "loaded again", "5432", true, false, false)
}

func (h *helper) listenersAs(t *testing.T, port int, program string) {
	t.Helper()
	scan := h.listeners
	h.listeners = func() (l []ports.Entry, err error) {
		l, err = scan()
		for i := range l {
			if l[i].Port == port {
				l[i].Program = program
			}
		}
		return l, err
	}
}

func TestSEC02_Ufw(t *testing.T) {
	alone(t)
	town(t)
	sh(t, "sed -i s/ENABLED=no/ENABLED=yes/ /etc/ufw/ufw.conf; /usr/lib/ufw/ufw-init start quiet; ufw allow 22/tcp; ufw deny 9999/tcp")
	before := sh(t, "cat /etc/ufw/user.rules")
	h := real(t)
	serve(t, ":5432")
	serve(t, ":22")
	serve(t, ":9999")
	f, err := h.firewall(call(), struct{}{})
	if err != nil || f.Manager != secapi.ByUfw || f.Unread != 0 || f.Rest.Who != fw.Nobody {
		t.Fatalf("%+v %v", f, err)
	}
	expect(t, "before", "5432", false, false, false)
	if d := reach(t, h, 8090); d.Reach.Who != fw.Everyone || !gets(t, world4, "8090") {
		t.Errorf("Docker passes ufw, and the list says %+v", d.Reach)
	}
	start := time.Now()
	w, err := h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(5432, fw.Private), door(8090, fw.Private)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("applied in %v", time.Since(start))
	expect(t, "private", "5432", false, false, true)
	if gets(t, world4, "8090") || !gets(t, lan, "8090") {
		t.Error("the container is not closed")
	}
	if d := reach(t, h, 5432); d.Reach.Who != fw.Private {
		t.Errorf("%+v", d)
	}
	if err := h.keep.Settle(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	expect(t, "returned", "5432", false, false, false)
	if now := sh(t, "cat /etc/ufw/user.rules"); now != before {
		t.Errorf("the rules of ufw differ after the return:\n%s", now)
	}
	// Everyone, confirmed, then taken away again: only NOVA's own rule goes.
	w, err = h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(5432, fw.Everyone)}})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, "everyone", "5432", true, true, true)
	if _, err := h.keep.Confirm(context.Background(), w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	if w, err = h.firewallSet(call(), secapi.Change{Minutes: 2, Forget: []secapi.DoorKey{{Proto: "tcp", Port: 5432}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.keep.Confirm(context.Background(), w.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	expect(t, "forgotten", "5432", false, false, false)
	if now := sh(t, "ufw status"); !strings.Contains(now, "22/tcp") || strings.Contains(now, "5432") {
		t.Errorf("rules afterwards:\n%s", now)
	}
	// A rule of the person that comes first keeps the door closed. NOVA says
	// so and leaves no half change.
	if _, err := h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(9999, fw.Everyone)}}); code(err) != "SEC-STILL-CLOSED" {
		t.Errorf("an earlier rule of ufw: %v", err)
	}
	if now := sh(t, "ufw status"); strings.Contains(now, "9999/tcp                   ALLOW") || !strings.Contains(now, "DENY") {
		t.Errorf("rules after a failure:\n%s", now)
	}
}

func TestSEC02_T03_ForeignRules(t *testing.T) {
	alone(t)
	town(t)
	sh(t, `nft -f - <<'F'
table inet filter {
 chain input {
  type filter hook input priority 0; policy drop
  iifname lo accept
  ct state established,related accept
  tcp dport 22 accept
 }
}
F`)
	h := real(t)
	serve(t, ":5432")
	serve(t, ":22")
	f, err := h.firewall(call(), struct{}{})
	if err != nil || f.Manager != secapi.ByRules {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(5432, fw.Private)}}); code(err) != "SEC-02-E2" {
		t.Errorf("opening past a foreign rule: %v", err)
	}
	if _, err := h.firewallSet(call(), secapi.Change{Minutes: 2, Set: []fw.Door{door(22, fw.Private)}}); err != nil {
		t.Errorf("narrowing: %v", err)
	}
	expect(t, "narrower", "22", false, false, true)
	if out := sh(t, "nft list table inet filter"); !strings.Contains(out, "tcp dport 22 accept") {
		t.Errorf("the foreign rules changed:\n%s", out)
	}
}

func TestSEC06_Blocks(t *testing.T) {
	alone(t)
	town(t)
	h := real(t)
	serve(t, ":22")
	h.listenersAs(t, 22, "sshd")
	n := netip.MustParsePrefix
	out, err := h.block(call(), secapi.Block{})
	if err != nil || out.Present || out.Count != 0 {
		t.Fatalf("%+v %v", out, err)
	}
	out, err = h.block(call(), secapi.Block{Add: []secapi.Blocked{{Net: n("203.0.113.50/32"), Seconds: 600}, {Net: n("2001:db8:5::/64"), Seconds: 600}, {Net: n("10.5.0.2/32"), Seconds: 600}, {Net: n("203.0.113.10/32"), Seconds: 600}}})
	if err != nil || out.Count != 1 || len(out.Left) != 3 {
		// 2001:db8:5::/64 holds the server's own address, 10.5.0.2 is private.
		t.Fatalf("%+v %v", out, err)
	}
	if gets(t, world4, "22") || !gets(t, lan, "22") {
		t.Error("the block has the wrong effect")
	}
	if out, err = h.block(call(), secapi.Block{Add: []secapi.Blocked{{Net: n("203.0.113.50/32"), Seconds: 1}}}); err != nil || out.Count != 1 {
		t.Fatalf("a shorter end: %+v %v", out, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if !gets(t, world4, "22") {
		t.Error("the block did not end by itself")
	}
	if _, err = h.block(call(), secapi.Block{Add: []secapi.Blocked{{Net: n("203.0.113.50/32"), Seconds: 600}}}); err != nil {
		t.Fatal(err)
	}
	if out, err = h.block(call(), secapi.Block{Release: []netip.Prefix{n("203.0.113.50/32"), n("198.18.7.7/32")}}); err != nil || out.Count != 0 || !gets(t, world4, "22") {
		t.Errorf("release: %+v %v", out, err)
	}
	many := secapi.Block{Whole: true}
	for i := range 50_000 {
		many.Add = append(many.Add, secapi.Blocked{Net: netip.PrefixFrom(netip.AddrFrom4([4]byte{45, 1 + byte(i>>16), byte(i >> 8), byte(i)}), 32), Seconds: 3600})
	}
	start := time.Now()
	if out, err = h.block(call(), many); err != nil || out.Count != 50_000 {
		t.Fatalf("50,000: %+v %v", out, err)
	}
	t.Logf("50,000 entries in %v", time.Since(start))
	start = time.Now()
	for range 20 {
		if !gets(t, world4, "22") {
			t.Fatal("no connection with many entries")
		}
	}
	t.Logf("20 connections with 50,000 entries in %v", time.Since(start))
	// An attack from everywhere: strangers are slowed down, known people not.
	if _, err = h.block(call(), secapi.Block{Slow: []int{22}, For: 60, Known: []netip.Prefix{n("203.0.113.51/32")}}); err != nil {
		t.Fatal(err)
	}
	sh(t, "ip netns exec nvsec-out bash -c 'for i in $(seq 60); do (timeout 0.3 bash -c \"exec 3<>/dev/tcp/203.0.113.10/22\" 2>/dev/null &) ; done; sleep 1' || true")
	if gets(t, world4, "22") {
		t.Error("the limit for the whole service does not hold")
	}
	sh(t, "ip netns exec nvsec-out ip addr del 203.0.113.50/24 dev out0; ip netns exec nvsec-out ip addr add 203.0.113.51/24 dev out0 2>/dev/null || true")
	if !gets(t, world4, "22") {
		t.Error("a known person is slowed down")
	}
	for name, in := range map[string]secapi.Block{
		"a whole network": {Add: []secapi.Blocked{{Net: n("45.0.0.0/8"), Seconds: 60}}},
		"everything":      {Add: []secapi.Blocked{{Net: n("0.0.0.0/0"), Seconds: 60}}},
		"no end":          {Add: []secapi.Blocked{{Net: n("45.0.0.1/32"), Seconds: 0}}},
		"too long":        {Add: []secapi.Blocked{{Net: n("45.0.0.1/32"), Seconds: 1 << 30}}},
		"its loop":        {Add: []secapi.Blocked{{Net: n("127.0.0.1/32"), Seconds: 60}}},
		"no value":        {Add: []secapi.Blocked{{Seconds: 60}}},
		"a bad door":      {Slow: []int{0}, For: 60},
		"slow for ever":   {Slow: []int{22}},
	} {
		if _, err := h.block(call(), in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
