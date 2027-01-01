package fw

import (
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func load(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var at = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func nets(l ...string) (out []netip.Prefix) {
	for _, s := range l {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

var cards = []Link{
	{"lo", nets("127.0.0.1/8", "::1/128"), false},
	{"eth0", nets("203.0.113.10/24", "2001:db8:1::10/64", "fe80::1/64"), true},
	{"wg0", nets("10.9.0.1/24"), false},
	{"docker0", nets("172.17.0.1/16"), false},
}

func exam(r *Rules) *Examiner { return &Examiner{Rules: r, Links: cards, Now: at} }

func ufw(t testing.TB) *Rules {
	r := &Rules{}
	r.Saved("ip", string(load(t, "ufw-docker.v4")))
	r.Saved("ip6", string(load(t, "ufw-docker.v6")))
	return r
}

// The rules of ufw and Docker are those that the real programs wrote.
func TestSEC02_T04_ContainersBypassUfw(t *testing.T) {
	r := ufw(t)
	if r.Unread != 0 {
		t.Fatalf("%d rules of ufw are not understood", r.Unread)
	}
	e := exam(r)
	for _, x := range []struct {
		port int
		who  string
		from string
	}{
		{22, Everyone, ""}, {2222, Everyone, ""}, {5432, List, "10.0.0.0/8"}, {3306, Nobody, ""},
		{8080, Everyone, ""}, // ufw says closed, and it is open
		{8081, Nobody, ""},   // published for 127.0.0.1 alone
	} {
		got := e.Door("tcp", x.port, nil)
		if got.Who != x.who || x.from != "" && !slices.Equal(got.From, nets(x.from)) {
			t.Errorf("port %d: %+v, expected %s %s", x.port, got, x.who, x.from)
		}
	}
	if got := e.Door("udp", 22, nil); got.Who != Nobody {
		t.Errorf("udp 22: %+v", got)
	}
	f := r.Forwarded()
	if len(f) != 1 || f[0].Port != 8080 || f[0].To.String() != "172.17.0.2:80" {
		t.Errorf("doors of containers: %+v", f)
	}
}

func TestSEC02_ReadsFirewalld(t *testing.T) {
	r := &Rules{}
	if err := r.Ruleset(load(t, "firewalld.json"), nil); err != nil {
		t.Fatal(err)
	}
	if r.Unread != 0 {
		t.Errorf("%d rules are not understood", r.Unread)
	}
	e := exam(r)
	for port, who := range map[int]string{22: Everyone, 443: Everyone, 5432: List, 3306: Nobody} {
		if got := e.Door("tcp", port, nil); got.Who != who {
			t.Errorf("port %d: %+v", port, got)
		}
	}
	if l := r.Closes(); !slices.Equal(l, []string{"inet firewalld"}) {
		t.Errorf("tables that close: %v", l)
	}
}

func TestSEC02_ReadsItsOwnTable(t *testing.T) {
	r := &Rules{}
	if err := r.Ruleset(load(t, "own.json"), nil); err != nil {
		t.Fatal(err)
	}
	if r.Unread != 0 {
		t.Errorf("%d rules are not understood", r.Unread)
	}
	e := exam(r)
	if got := e.Door("tcp", 5432, nil); got.Who != Everyone {
		t.Errorf("before the end: %+v", got)
	}
	e.Now = at.Add(4 * time.Hour)
	got := e.Door("tcp", 5432, nil)
	if got.Who != List || !slices.Contains(got.From, netip.MustParsePrefix("1.2.3.4/32")) {
		t.Errorf("after the end: %+v", got)
	}
}

func TestSEC02_UnknownIsNeverClosed(t *testing.T) {
	for name, rules := range map[string]string{
		"a set of ipset":  "-A INPUT -p tcp -m set --match-set office src -j ACCEPT\n-A INPUT -j DROP",
		"a strange match": "-A INPUT -p tcp -m bpf --bytecode 4 -j ACCEPT\n-A INPUT -j DROP",
		"a new option":    "-A INPUT -p tcp -m tcp --something 4 -j DROP",
	} {
		r := &Rules{}
		r.Saved("ip", "*filter\n:INPUT ACCEPT [0:0]\n"+rules+"\nCOMMIT\n")
		got := exam(r).Door("tcp", 80, []netip.Addr{netip.IPv4Unspecified()})
		if got.Who != Unsure || r.Unread != 1 {
			t.Errorf("%s: %+v, unread %d", name, got, r.Unread)
		}
	}
	// A comment cannot pretend to be a rule.
	r := &Rules{}
	r.Saved("ip", "*filter\n:INPUT DROP [0:0]\n-A INPUT -m comment --comment \"x\\\" -j ACCEPT\" -j DROP\nCOMMIT\n")
	if got := exam(r).Door("tcp", 80, []netip.Addr{netip.IPv4Unspecified()}); got.Who != Nobody {
		t.Errorf("comment: %+v", got)
	}
}

func TestSEC02_NewerFamilyForgotten(t *testing.T) {
	r := &Rules{}
	r.Saved("ip", "*filter\n:INPUT DROP [0:0]\nCOMMIT\n")
	got := exam(r).Door("tcp", 5432, nil)
	if got.Who != Everyone || got.V4 != "closed" || got.V6 != "open" {
		t.Errorf("%+v", got)
	}
}

func TestSEC02_OwnTextAndHostileValues(t *testing.T) {
	end := at.Add(time.Hour)
	o := Own{Basis: true, Doors: []Door{
		{Proto: "tcp", Port: 22, Who: Everyone},
		{Proto: "tcp", Port: 5432, Who: Private, From: nets("203.0.113.0/24", "10.1.0.0/16")},
		{Proto: "udp", Port: 53, Who: Everyone, Until: &end, Then: &Who{Who: Nobody}},
	}}
	s, err := o.Text([]string{"eth0", "br-0123456789ab", "br-lan"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"udp dport 53 goto udp-53", `meta time < "2027-01-01 13:00:00" accept`, `iifname "br-0123456789ab" accept`, "203.0.113.0/24", "delete table inet nova_firewall"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	for _, not := range []string{"br-*", "br-lan", "10.1.0.0"} {
		if strings.Contains(s, not) {
			t.Errorf("%q must not be in\n%s", not, s)
		}
	}
	if !o.Lets(netip.MustParseAddr("10.1.1.1"), "tcp", 5432, at) || o.Lets(netip.MustParseAddr("198.51.100.1"), "tcp", 8080, at) || !o.Lets(netip.MustParseAddr("10.1.1.1"), "tcp", 8080, at) || o.Lets(netip.MustParseAddr("198.51.100.1"), "udp", 53, end) {
		t.Error("the calculation differs from the rules")
	}
	for name, d := range map[string]Door{
		"protocol":      {Proto: "tcp; flush ruleset", Port: 1, Who: Everyone},
		"port":          {Proto: "tcp", Port: 70000, Who: Everyone},
		"who":           {Proto: "tcp", Port: 1, Who: "friends"},
		"empty list":    {Proto: "tcp", Port: 1, Who: List},
		"whole world":   {Proto: "tcp", Port: 1, Who: List, From: nets("0.0.0.0/0")},
		"not a net":     {Proto: "tcp", Port: 1, Who: List, From: []netip.Prefix{{}}},
		"end alone":     {Proto: "tcp", Port: 1, Who: Everyone, Until: &end},
		"mapped":        {Proto: "tcp", Port: 1, Who: List, From: nets("::ffff:1.2.3.4/128")},
		"host in a net": {Proto: "tcp", Port: 1, Who: List, From: nets("10.0.0.1/8")},
	} {
		if _, err := (Own{Doors: []Door{d}}).Text(nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func BenchmarkDoors(b *testing.B) {
	e := exam(ufw(b))
	for b.Loop() {
		e.Door("tcp", 8080, nil)
	}
}

func FuzzRuleset(f *testing.F) {
	f.Add(load(f, "own.json"))
	f.Fuzz(func(t *testing.T, b []byte) {
		r := &Rules{}
		if r.Ruleset(b, nil) == nil && json.Valid(b) {
			exam(r).Door("tcp", 22, nil)
		}
	})
}

func FuzzSaved(f *testing.F) {
	f.Add(string(load(f, "ufw-docker.v4")))
	f.Fuzz(func(t *testing.T, s string) {
		r := &Rules{}
		r.Saved("ip", s)
		exam(r).Door("tcp", 22, nil)
	})
}
