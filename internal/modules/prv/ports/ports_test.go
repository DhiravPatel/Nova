package ports

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

func ips(s ...string) (l []netip.Addr) {
	for _, x := range s {
		l = append(l, netip.MustParseAddr(x))
	}
	return l
}

func TestPRV01_T01_Reach(t *testing.T) {
	home, open := ips("127.0.0.1", "192.168.1.4", "fe80::1"), ips("10.0.0.3", "203.0.113.7")
	for _, c := range []struct {
		a    string
		own  []netip.Addr
		want string
	}{
		{"127.0.0.1", open, Inside}, {"::1", open, Inside}, {"127.0.0.53", open, Inside}, {"::ffff:127.0.0.1", open, Inside},
		{"0.0.0.0", home, Private}, {"0.0.0.0", open, Public}, {"::", open, Public}, {"10.0.0.3", open, Private},
		{"100.100.1.1", open, Private}, {"203.0.113.7", open, Public}, {"fd00::1", open, Private}, {"2001:db8::1", open, Public},
	} {
		if got := ReachOf(netip.MustParseAddr(c.a), c.own); got != c.want {
			t.Errorf("%s: %s, expected %s", c.a, got, c.want)
		}
	}
}

func TestPRV01_T03_AroundTheFirewall(t *testing.T) {
	l := []Listener{{Address: netip.MustParseAddr("0.0.0.0"), Port: 8080}, {Address: netip.MustParseAddr("::"), Port: 8080}, {Address: netip.MustParseAddr("127.0.0.1"), Port: 8081}}
	out := group(l, ips("203.0.113.7"), func(Listener) Entry { return Entry{ID: 7, Program: "docker-proxy", Certain: true} })
	if len(out) != 2 || !out[0].Around || out[0].Reach != Public || len(out[0].Addresses) != 2 || out[1].Around || out[1].Reach != Inside {
		t.Fatalf("%+v", out)
	}
	if h, in := proxied("/usr/bin/docker-proxy -proto tcp -host-ip 0.0.0.0 -host-port 8080 -container-ip 172.17.0.2 -container-port 80"); h != 8080 || in != 80 {
		t.Fatal(h, in)
	}
}

func TestPRV01_T04_OnlyTheNewerFamily(t *testing.T) {
	v6 := netip.MustParseAddr("::")
	if o := group([]Listener{{Address: v6, Port: 3000, Only6: true}}, nil, func(Listener) Entry { return Entry{} }); !o[0].Only6 {
		t.Fatal("not marked")
	}
	if o := group([]Listener{{Address: v6, Port: 3000, Only6: true}, {Address: netip.MustParseAddr("127.0.0.1"), Port: 3000}}, nil, func(Listener) Entry { return Entry{} }); o[0].Only6 {
		t.Fatal("marked although the older family works")
	}
}

func TestPRV02_InnerAddress(t *testing.T) {
	for _, c := range []struct {
		l     []string
		only6 bool
		want  string
	}{
		{[]string{"127.0.0.1"}, false, "127.0.0.1"}, {[]string{"0.0.0.0"}, false, "127.0.0.1"}, {[]string{"::"}, false, "127.0.0.1"},
		{[]string{"::"}, true, "::1"}, {[]string{"::1"}, true, "::1"}, {[]string{"127.0.0.1", "::1"}, false, "127.0.0.1"},
		{[]string{"192.168.1.4"}, false, ""}, {[]string{"127.0.0.53"}, false, ""}, {[]string{"169.254.169.254"}, false, ""},
	} {
		a, ok := Local(c.l, c.only6)
		if got := a.String(); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%v: %s %v", c.l, got, ok)
		}
	}
}

func TestPRV01_Kinds(t *testing.T) {
	for _, c := range []struct {
		name, want string
		port       int
	}{{"postgres", "postgres", 9999}, {"node", "node", 5432}, {"", "postgres", 5432}, {"docker-proxy", "redis", 6379}, {"thing", "program", 6379}, {"containerd", "engine", 40145}} {
		if k := KindOf(c.name, c.port); k.ID != c.want {
			t.Errorf("%s on %d: %s", c.name, c.port, k.ID)
		}
	}
}

func TestPRV01_T01_OwnProgram(t *testing.T) {
	a, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	port := a.Addr().(*net.TCPAddr).Port
	l, err := Scan()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(e Entry) bool { return e.Port == port })
	if i < 0 || l[i].ID != os.Getpid() || !l[i].Certain || l[i].UID != uint32(os.Getuid()) || l[i].Reach != Inside || l[i].Program == "" {
		t.Fatalf("%+v", l)
	}
	tab, err := Table()
	if err != nil || !slices.ContainsFunc(tab, func(x Listener) bool {
		return x.Port == port && x.Address == netip.MustParseAddr("127.0.0.1") && x.UID == uint32(os.Getuid())
	}) {
		t.Fatalf("%+v %v", tab, err)
	}
	t.Logf("%d ports", len(l))
	for _, e := range l {
		t.Logf("%d %v %s uid=%d %q certain=%v maybe=%v unit=%s only6=%v around=%v->%d", e.Port, e.Addresses, e.Reach, e.UID, e.Program, e.Certain, e.Maybe, e.Unit.ID, e.Only6, e.Around, e.Forwards)
	}
}

// A program that a person has started in a terminal of NOVA lives in the
// control group of the worker and is no part of NOVA.
func TestPRV01_T01_ProgramOfATerminal(t *testing.T) {
	worker, core := procs.UnitOf("/system.slice/system-nova\\x2dworker.slice/nova-worker@robin.service"), procs.UnitOf("/system.slice/nova-web.service")
	if u := theirs(worker, 1000); u.Kind != "session" || u.UID != 1000 {
		t.Errorf("a door in a terminal: %+v", u)
	}
	if u := theirs(core, 999); u.Kind != "nova" {
		t.Errorf("a door of NOVA: %+v", u)
	}
	for name, want := range map[string]string{"node": "session", "nova": "nova", "nova-keeper": "nova", "": "nova"} {
		if u := talker(worker, name, 1000); u.Kind != want {
			t.Errorf("a connection of %q: %+v", name, u)
		}
	}
}
