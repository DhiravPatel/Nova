package sec

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// Names of accounts in the records are typed by strangers.
func TestSEC06_ForgedNames(t *testing.T) {
	now := time.Now()
	var l []line
	for _, s := range []string{
		"Failed password for invalid user x from 192.0.2.66 port 1 ssh2 from 198.51.100.7 port 4000 ssh2",
		"Failed password for root from 198.51.100.7 port 4000 ssh2",
		"Connection closed by authenticating user root 198.51.100.7 port 4000 [preauth]", // the same connection
		"Connection closed by invalid user admin 192.0.2.66 port 9 [preauth] 198.51.100.7 port 4001 [preauth]",
		"Disconnected from authenticating user root 2001:db8::7 port 4002 [preauth]",
		"Failed password for root from nonsense port 4000 ssh2",
		"Accepted password for x from 192.0.2.66 port 1 ssh2 from 198.51.100.7 port 4000 ssh2",
		"Failed none for invalid user x from 198.51.100.7 port 4003 ssh2",
		"Invalid user Accepted password for root from 192.0.2.1 port 2 ssh2 from 198.51.100.7 port 4004",
	} {
		l = append(l, line{"m", now, s})
	}
	f, u := count(l)
	if len(u) != 0 {
		t.Errorf("a sign-in was forged: %+v", u)
	}
	if len(f) != 2 || f[0].From.String() != "198.51.100.7" || len(f[0].At) != 3 || f[1].From.String() != "2001:db8::7" {
		t.Errorf("%+v", f)
	}
	u = addUse(nil, now, "Accepted publickey for asha from 203.0.113.9 port 51000 ssh2: ED25519 SHA256:F/58PoiRDJCJ5SjWt/fibSrlVaOH98Zc+CUbK4yxIt0")
	u = addUse(u, now.Add(time.Minute), "Accepted keyboard-interactive/pam for asha from 203.0.113.9 port 51000 ssh2")
	if len(u) != 2 || u[0].Fingerprint == "" || u[1].Method != "keyboard-interactive" {
		t.Errorf("%+v", u)
	}
}

func prefix(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func TestSEC02_ToolCommands(t *testing.T) {
	u := toolRule{Tool: "ufw", Proto: "tcp", Port: 5432, From: prefix("10.0.0.0/8")}
	if got := strings.Join(u.command(true)[0], " "); got != "/usr/sbin/ufw allow proto tcp from 10.0.0.0/8 to any port 5432 comment NOVA" {
		t.Error(got)
	}
	f := toolRule{Tool: "firewalld", Zone: "public", Proto: "udp", Port: 53, From: prefix("fc00::/7")}
	if got := f.command(false); len(got) != 2 || got[0][3] != `--remove-rich-rule=rule family="ipv6" source address="fc00::/7" port port="53" protocol="udp" accept` {
		t.Error(got)
	}
	for _, z := range []string{"", "-x", "a b", "../etc", "public\nx"} {
		if validZone(z) {
			t.Errorf("zone %q was accepted", z)
		}
	}
}

func quiet() *world {
	return &world{rules: &fw.Rules{}, now: time.Now(), ssh: []int{22}, peers: []netip.Addr{netip.MustParseAddr("203.0.113.9")},
		links:   []fw.Link{{Name: "eth0", Nets: []netip.Prefix{netip.MustParsePrefix("198.51.100.1/24")}, Outer: true}},
		entries: []ports.Entry{{Port: 22, Program: "sshd", Addresses: []string{"0.0.0.0", "::"}, Only6: true}, {Port: 443, Program: "caddy", Addresses: []string{"::"}}}}
}

// SEC-02-T02 and the way out that the screen offers.
func TestSEC02_T02_OwnWayIn(t *testing.T) {
	w := quiet()
	mine, web := []netip.Addr{netip.MustParseAddr("192.0.2.9")}, []int{443}
	lost := func(d ...fw.Door) []secapi.Lost {
		o, err := w.next(secapi.Change{Set: d}, "p")
		if err != nil {
			t.Fatal(err)
		}
		return w.lost(o, mine, web)
	}
	tcp := func(p int, who string, from ...string) fw.Door {
		d := fw.Door{Proto: "tcp", Port: p, Who: who}
		for _, f := range from {
			d.From = append(d.From, prefix(f))
		}
		return d
	}
	if l := lost(tcp(22, fw.Private), tcp(443, fw.Nobody)); len(l) != 2 {
		t.Errorf("%+v", l)
	}
	if l := lost(tcp(22, fw.Private, "203.0.113.9/32"), tcp(443, fw.List, "192.0.2.0/24")); len(l) != 0 {
		t.Errorf("with the exception: %+v", l)
	}
	basis := true
	o, _ := w.next(secapi.Change{Basis: &basis}, "p")
	if l := w.lost(o, mine, web); len(l) != 2 {
		t.Errorf("the basis alone: %+v", l)
	}
	// Open for an hour, and then closed while nobody looks.
	end := w.now.Add(time.Hour)
	w.stored.Own.Doors = []fw.Door{tcp(22, fw.Nobody)}
	d := tcp(22, fw.Everyone)
	d.Until = &end
	if l := lost(d); len(l) != 1 {
		t.Errorf("the end shuts the person out without a word: %+v", l)
	}
	for name, in := range map[string]secapi.Change{
		"protocol":  {Set: []fw.Door{{Proto: "icmp", Port: 1, Who: fw.Everyone}}},
		"port":      {Set: []fw.Door{tcp(0, fw.Everyone)}},
		"who":       {Set: []fw.Door{tcp(1, "office")}},
		"past":      {Set: []fw.Door{{Proto: "tcp", Port: 1, Who: fw.Everyone, Until: &w.now}}},
		"two kinds": {Whole: &fw.Own{}, Basis: &basis},
		"host bits": {Set: []fw.Door{tcp(1, fw.List, "10.0.0.1/8")}},
	} {
		if _, err := w.next(in, "p"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSEC04_TextAndSections(t *testing.T) {
	s := settings{"kexalgorithms": {"curve25519-sha256,ecdh-sha2-nistp256"}, "ciphers": {"aes128-ctr,3des-cbc"}, "macs": {"hmac-sha1"}}
	text := sshText(&secapi.Choice{Passwords: "refuse", Root: "refuse", Methods: "modern", Except: []string{"backup"}, RootFrom: []netip.Prefix{prefix("203.0.113.0/24")}}, s, true)
	for _, want := range []string{"PasswordAuthentication no", "KbdInteractiveAuthentication no", "PermitRootLogin no", "KexAlgorithms curve25519-sha256\n", "Ciphers aes128-ctr\n", "Match User backup\n\tPasswordAuthentication yes", "Match User root Address 203.0.113.0/24", "RevokedKeys /etc/ssh/nova_refused_keys", "\nMatch all\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "MACs") {
		t.Error("an empty list of methods would close the server")
	}
	before, lines, after := split("a\n" + sectionStart + "\nk1\n\nk2\n" + sectionEnd + "\nb\n" + sectionStart + "\nnot ours\n")
	if before != "a\n" || !slices.Equal(lines, []string{"k1", "k2"}) || after != "b\n"+sectionStart+"\nnot ours\n" {
		t.Errorf("%q %q %q", before, lines, after)
	}
	for v, want := range map[string]bool{"20200101": true, "202001011200": true, "20200101120000Z": true, "x": false, "2020": false} {
		if _, ok := expiry(v); ok != want {
			t.Errorf("end %q: %v", v, ok)
		}
	}
}

func TestSEC05_ThousandsOfKeys(t *testing.T) {
	var b strings.Builder
	for range 5000 {
		b.WriteString("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGJlbmNobWFyay1rZXktb2YtMzItYnl0ZXMtLS0tLS0t x\n")
	}
	h := &helper{system: &system{now: time.Now}}
	start := time.Now()
	n := len(h.keysIn([]byte(b.String()), "a", "f"))
	if d := time.Since(start); d > time.Second {
		t.Errorf("%d keys in %v", n, d)
	}
}

// A door that gets more time still goes back to what counted before both wishes.
func TestSEC02_MoreTimeKeepsTheEnd(t *testing.T) {
	w := quiet()
	yes := true
	o, err := w.next(secapi.Change{Basis: &yes, Set: []fw.Door{{Proto: "tcp", Port: 8080, Who: fw.Nobody}}}, "dana")
	if err != nil {
		t.Fatal(err)
	}
	w.stored.Own = o
	for i := 1; i <= 3; i++ {
		end := w.now.Add(time.Duration(i) * time.Hour)
		if o, err = w.next(secapi.Change{Set: []fw.Door{{Proto: "tcp", Port: 8080, Who: fw.Everyone, Until: &end}}}, "dana"); err != nil {
			t.Fatal(err)
		}
		w.stored.Own = o
		d := o.Doors[0]
		if len(o.Doors) != 1 || d.Then == nil || d.Then.Who != fw.Nobody || d.Now(end).Who != fw.Nobody || d.Now(w.now).Who != fw.Everyone {
			t.Fatalf("after wish %d: %+v, then %+v", i, d, d.Then)
		}
	}
	// Also when the time was over but the record is still there.
	w.now = w.now.Add(5 * time.Hour)
	end := w.now.Add(time.Hour)
	if o, err = w.next(secapi.Change{Set: []fw.Door{{Proto: "tcp", Port: 8080, Who: fw.Everyone, Until: &end}}}, "dana"); err != nil || o.Doors[0].Then.Who != fw.Nobody {
		t.Fatalf("%+v %v", o, err)
	}
}
