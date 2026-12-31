package wire

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/nova-desktop/nova/internal/names"
)

func see(t *testing.T, p *Part, name string) names.Look {
	t.Helper()
	start := time.Now()
	l, err := p.look(t.Context(), names.LookIn{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Error("it took", d)
	}
	return l
}

func TestDOM01_T01_TheNameLeadsHere(t *testing.T) {
	p, n, _, _ := world(t)
	l := see(t, p, "Shop.example.com")
	if l.Zone != "example.com" || !slices.Equal(l.Servers, []string{"ns1.example.com", "ns2.example.com"}) || len(l.Real) != 2 || len(l.World) != 2 || l.Shield != "" || len(l.Allowed) != 0 {
		t.Fatalf("%+v", l)
	}
	for _, a := range append(l.Real, l.World...) {
		if !slices.Equal(a.V4, []string{here}) || a.V6 == nil || len(a.V6) != 0 || a.Failed != "" || a.Missing {
			t.Errorf("%+v", a)
		}
	}
	if l.Real[0].TTL == 0 || l.Real[0].TTL > 300 || l.World[0].Where != "One" || l.World[0].Server != "45.0.8.1" {
		t.Errorf("%+v", l)
	}
	if n.questions() > 40 {
		t.Error("too many questions for an ordinary name:", n.questions())
	}
}

// TestDOM01_T02_T04: the responsible servers already know the new address,
// others still the old one, with the time it lives on.
func TestDOM01_T02_T04_OldAnswersElsewhere(t *testing.T) {
	p, n, w1, w2 := world(t)
	w1.set("", rr{"shop.example.com", "A", 2400, old})
	l := see(t, p, "shop.example.com")
	if l.Real[0].V4[0] != here || l.World[0].V4[0] != old || l.World[0].TTL != 2400 || l.World[1].V4[0] != here {
		t.Fatalf("%+v", l)
	}
	w2.set("", rr{"shop.example.com", "AAAA", 900, "2a00:1::1"}, rr{"shop.example.com", "A", 200, here})
	n.at["45.0.2.1"].set("example.com", rr{"shop.example.com", "A", 300, here}, rr{"shop.example.com", "AAAA", 300, "2a00:1::1"})
	l = see(t, p, "shop.example.com")
	if l.Real[0].V6[0] != "2a00:1::1" || len(l.Real[1].V6) != 0 || l.World[1].V6[0] != "2a00:1::1" { // T03
		t.Fatalf("%+v", l)
	}
}

func TestDOM01_T05_ProtectiveService(t *testing.T) {
	p, n, _, _ := world(t)
	n.at["45.0.2.2"].set("example.com", rr{"shop.example.com", "A", 300, "104.16.1.1"})
	if l := see(t, p, "shop.example.com"); l.Shield != "Cloudflare" {
		t.Fatalf("%+v", l)
	}
	for a, want := range map[string]string{"151.101.1.1": "Fastly", "2606:4700::1": "Cloudflare", "13.32.0.9": "Amazon CloudFront", here: "", "8.8.8.8": ""} {
		if got := shieldOf(ips(a)[0]); got != want {
			t.Error(a, got)
		}
	}
	for s, want := range map[string]string{"ada.ns.cloudflare.com": "Cloudflare", "ns-12.awsdns-34.co.uk": "Amazon Route 53", "ns1.example.com": "", "ns1.name.com": "Name.com",
		"ns1.myname.com": "", "hydrogen.ns.hetzner.com": "Hetzner", "ns1.cloudflare.com.evil.org": ""} {
		if got := providerOf([]string{s}); got != want {
			t.Error(s, got)
		}
	}
}

func TestDOM01_AliasAcrossZones(t *testing.T) {
	p, n, w1, _ := world(t)
	z := []rr{{"www.example.com", "CNAME", 120, "shop.example.com"}, {"shop.example.com", "CNAME", 90, "edge.provider.net"}, {"gone.example.com", "CNAME", 90, "gone.provider.net"},
		{"loop.example.com", "CNAME", 90, "loop2.example.com"}, {"loop2.example.com", "CNAME", 90, "loop.example.com"}, {"empty.example.com", "TXT", 5, "x"}}
	n.at["45.0.2.1"].set("example.com", z...)
	n.at["45.0.2.2"].set("example.com", z...)
	w1.set("", rr{"www.example.com", "CNAME", 100, "shop.example.com"}, rr{"shop.example.com", "CNAME", 80, "edge.provider.net"}, rr{"edge.provider.net", "A", 50, here})
	l := see(t, p, "www.example.com")
	for _, a := range []names.Answer{l.Real[0], l.Real[1], l.World[0]} {
		if a.Alias != "shop.example.com" || !slices.Equal(a.V4, []string{here}) || a.Failed != "" || a.Missing || a.TTL > 60 {
			t.Errorf("%+v", a)
		}
	}
	if a := see(t, p, "gone.example.com").Real[0]; !a.Missing || a.Alias != "gone.provider.net" {
		t.Errorf("%+v", a)
	}
	if a := see(t, p, "loop.example.com").Real[0]; a.Failed == "" || len(a.V4) != 0 {
		t.Errorf("%+v", a)
	}
	if a := see(t, p, "empty.example.com").Real[0]; a.Missing || a.Failed != "" || len(a.V4) != 0 || a.TTL != 60 {
		t.Errorf("no address, but the name exists: %+v", a)
	}
	if a := see(t, p, "nothing.example.com").Real[0]; !a.Missing || a.Failed != "" {
		t.Errorf("%+v", a)
	}
	l = see(t, p, "shop.not-registered.com")
	if l.Zone != "com" || !l.Real[0].Missing {
		t.Errorf("%+v", l)
	}
}

func TestDOM01_NameServersInAnotherDomain(t *testing.T) {
	p, n, _, _ := world(t)
	n.at["45.0.1.1"].set("com", rr{"example.com", "NS", 86400, "ns1.provider.net"},
		// Addresses for names of another domain are not this server's to give.
		rr{"ns1.provider.net", "A", 86400, "45.0.7.7"})
	n.at["45.0.3.1"].set("example.com", rr{"shop.example.com", "A", 300, here}, rr{"example.com", "NS", 300, "ns1.provider.net"})
	l := see(t, p, "shop.example.com")
	if len(l.Real) != 1 || l.Real[0].V4[0] != here || slices.Contains(n.seen, "45.0.7.7") {
		t.Fatalf("%+v %v", l, n.seen)
	}
	// Two domains whose servers partly lie in the other one, as large companies have it.
	n.at["45.0.1.1"].set("com", rr{"example.com", "NS", 86400, "ns1.example.com"}, rr{"ns1.example.com", "A", 60, "45.0.2.1"}, rr{"example.com", "NS", 86400, "a.provider.net"}, rr{"example.com", "NS", 86400, "b.provider.net"})
	n.at["45.0.1.2"].set("net", rr{"provider.net", "NS", 86400, "ns1.provider.net"}, rr{"ns1.provider.net", "A", 60, "45.0.3.1"}, rr{"provider.net", "NS", 86400, "ns1.example.com"}, rr{"provider.net", "NS", 86400, "ns2.example.com"})
	n.at["45.0.3.1"].set("provider.net", rr{"a.provider.net", "A", 60, "45.0.3.1"}, rr{"b.provider.net", "A", 60, "45.0.3.1"}, rr{"ns1.provider.net", "A", 60, "45.0.3.1"})
	n.mu.Lock()
	n.seen = nil
	n.mu.Unlock()
	if l = see(t, p, "shop.example.com"); len(l.Real) != 3 || l.Real[1].V4[0] != here || l.Real[2].V4[0] != here || n.questions() > 60 {
		t.Fatalf("%+v %d", l, n.questions())
	}
	n.at["45.0.1.1"].set("com", rr{"example.com", "NS", 86400, "ns1.provider.net"})
	n.at["45.0.1.2"].set("net", rr{"provider.net", "NS", 86400, "ns1.provider.net"}, rr{"ns1.provider.net", "A", 60, "45.0.3.1"})
	// A zone of its own on the same servers, to which nobody leads.
	n.at["45.0.3.1"].set("shop.example.com", rr{"shop.example.com", "A", 300, old}, rr{"shop.example.com", "NS", 300, "ns1.provider.net"})
	if l = see(t, p, "shop.example.com"); l.Zone != "shop.example.com" || l.Real[0].V4[0] != old {
		t.Fatalf("%+v", l)
	}
}

func TestDOM01_FailuresAreToldApart(t *testing.T) {
	p, n, w1, w2 := world(t)
	fail := func(code dnsmessage.RCode, unless func(dnsmessage.Header) bool) func(dnsmessage.Question, dnsmessage.Header, bool, []byte) [][]byte {
		return func(q dnsmessage.Question, h dnsmessage.Header, _ bool, a []byte) [][]byte {
			if unless != nil && unless(h) {
				return [][]byte{a}
			}
			return [][]byte{build(h, q, code, false, nil, nil, nil)}
		}
	}
	w1.act(fail(dnsmessage.RCodeServerFailure, func(h dnsmessage.Header) bool { return h.CheckingDisabled }))
	w2.act(fail(dnsmessage.RCodeServerFailure, nil))
	n.at["45.0.2.1"].act(fail(dnsmessage.RCodeRefused, nil))
	delete(n.at, "45.0.2.2") // switched off
	l := see(t, p, "shop.example.com")
	if l.World[0].Failed != names.FailedDNSSEC || l.World[1].Failed != names.FailedServer {
		t.Errorf("%+v", l.World)
	}
	if l.Real[0].Failed != names.FailedRefused {
		t.Errorf("%+v", l.Real)
	}
	w1.act(func(dnsmessage.Question, dnsmessage.Header, bool, []byte) [][]byte { return nil })
	if l = see(t, p, "shop.example.com"); l.World[0].Failed != names.FailedSilent {
		t.Errorf("%+v", l.World)
	}
	if _, err := p.look(t.Context(), names.LookIn{Name: "10.0.0.1"}); err == nil {
		t.Error("an address is no name")
	}
}

func TestDOM03_T04_RecordsThatPermitAuthorities(t *testing.T) {
	p, n, _, _ := world(t)
	set := func(l ...rr) {
		l = append(l, rr{"a.b.example.com", "A", 300, here})
		n.at["45.0.2.1"].set("example.com", l...)
		n.at["45.0.2.2"].set("example.com", l...)
	}
	check := func(want string) {
		t.Helper()
		var got []string
		for _, c := range see(t, p, "a.b.example.com").Allowed {
			got = append(got, c.Name+" "+c.Tag+" "+c.Value)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	check("")
	set(rr{"example.com", "CAA", 60, "issue one.example"}, rr{"example.com", "CAA", 60, "iodef mailto:x@example.com"})
	check("example.com issue one.example")
	set(rr{"example.com", "CAA", 60, "issue one.example"}, rr{"b.example.com", "CAA", 60, "issue two.example; x=y"})
	check("b.example.com issue two.example; x=y")
	set(rr{"example.com", "CAA", 60, "issue one.example"}, rr{"b.example.com", "CAA", 60, "issuewild two.example"})
	check("") // the nearest counts, and it says nothing about single names
	set(rr{"b.example.com", "CAA", 60, "!strange x"})
	check("b.example.com strange x")
	set(rr{"b.example.com", "CNAME", 60, "edge.provider.net"})
	n.at["45.0.3.1"].set("provider.net", rr{"edge.provider.net", "CAA", 60, "issue three.example"}, rr{"edge.provider.net", "A", 60, here})
	check("b.example.com issue three.example")
	n.at["45.0.1.1"].set("com", append(n.at["45.0.1.1"].zones["com"], rr{"com", "CAA", 60, "issue four.example"})...)
	set()
	check("com issue four.example")
}

// TestDOM01_HostileServers: a foreign domain can neither lead NOVA into the
// inner network nor make it put many questions.
func TestDOM01_HostileServers(t *testing.T) {
	p, n, _, _ := world(t)
	var evil []rr
	for i, a := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "192.168.1.1", "100.64.0.1", "172.17.0.1", "0.0.0.0"} {
		s := fmt.Sprintf("ns%d.example.com", i)
		evil = append(evil, rr{"example.com", "NS", 86400, s}, rr{s, "A", 86400, a})
	}
	evil = append(evil, rr{"example.com", "NS", 60, "six.example.com"}, rr{"six.example.com", "AAAA", 60, "::1"}, rr{"six.example.com", "AAAA", 60, "::ffff:127.0.0.1"}, rr{"six.example.com", "AAAA", 60, "64:ff9b::a9fe:a9fe"})
	n.at["45.0.1.1"].set("com", evil...)
	l := see(t, p, "shop.example.com")
	if len(l.Real) != 1 || l.Real[0].Failed == "" {
		t.Errorf("%+v", l.Real)
	}
	for _, s := range n.seen {
		if !strings.HasPrefix(s, "45.0.") {
			t.Error("asked", s)
		}
	}

	// Many name servers in domains whose name servers lie again elsewhere.
	n.seen = nil
	var many []rr
	for i := range 13 {
		many = append(many, rr{"example.com", "NS", 60, fmt.Sprintf("a%d.deep%d.com", i, i)})
		for j := range 13 {
			many = append(many, rr{fmt.Sprintf("deep%d.com", i), "NS", 60, fmt.Sprintf("b%d.deep%d.com", j, (i+j+1)%13)})
		}
	}
	n.at["45.0.1.1"].set("com", many...)
	see(t, p, "shop.example.com")
	if n.questions() > questionsMax+10 {
		t.Error(n.questions(), "questions for one name")
	}

	// Each server leads one step further down, without an end.
	n.seen = nil
	n.at["45.0.1.1"].set("com", rr{"example.com", "NS", 60, "ns1.example.com"}, rr{"ns1.example.com", "A", 60, "45.0.2.1"})
	n.at["45.0.2.1"].act(func(q dnsmessage.Question, h dnsmessage.Header, _ bool, _ []byte) [][]byte {
		return [][]byte{build(h, q, 0, false, nil, []rr{{plain(q.Name), "NS", 60, "ns1.example.com"}}, []rr{{"ns1.example.com", "A", 60, "45.0.2.1"}})}
	})
	if l = see(t, p, strings.Repeat("a.", 60)+"example.com"); l.Real[0].Failed == "" {
		t.Errorf("%+v", l.Real)
	}
	if n.questions() > questionsMax+10 {
		t.Error(n.questions(), "questions for one name")
	}
}

func TestDOM01_ForgedCutAndOldAnswers(t *testing.T) {
	p, n, _, _ := world(t)
	s := n.at["45.0.2.1"]
	delete(n.at, "45.0.2.2")
	forged := func(q dnsmessage.Question, h dnsmessage.Header, _ bool, a []byte) [][]byte {
		x := h
		x.ID++
		y := q
		y.Name = dnsmessage.MustNewName("other.example.com.")
		bad := []rr{{plain(q.Name), "A", 9999, old}}
		return [][]byte{build(x, q, 0, true, bad, nil, nil), build(h, y, 0, true, bad, nil, nil), {1, 2, 3}, a}
	}
	s.act(func(q dnsmessage.Question, h dnsmessage.Header, tcp bool, a []byte) [][]byte {
		return forged(q, h, tcp, a)[:2]
	})
	if a := see(t, p, "shop.example.com").Real[0]; a.Failed != names.FailedSilent {
		t.Errorf("only forged answers: %+v", a)
	}
	s.act(func(q dnsmessage.Question, h dnsmessage.Header, tcp bool, a []byte) [][]byte {
		l := forged(q, h, tcp, a)
		return [][]byte{l[0], l[1], l[3]}
	})
	if a := see(t, p, "shop.example.com").Real[0]; !slices.Equal(a.V4, []string{here}) {
		t.Errorf("%+v", a)
	}
	// An answer that does not fit into a datagram comes by TCP.
	s.act(func(_ dnsmessage.Question, _ dnsmessage.Header, tcp bool, a []byte) [][]byte {
		if !tcp {
			a[2] |= 2
		}
		return [][]byte{a}
	})
	if a := see(t, p, "shop.example.com").Real[0]; !slices.Equal(a.V4, []string{here}) {
		t.Errorf("%+v", a)
	}
	// A server that writes all letters small is asked again by TCP.
	s.act(func(q dnsmessage.Question, h dnsmessage.Header, tcp bool, a []byte) [][]byte {
		if !tcp {
			q.Name = dnsmessage.MustNewName(strings.ToLower(q.Name.String()))
			return [][]byte{build(h, q, 0, true, []rr{{plain(q.Name), "A", 9999, old}}, nil, nil)}
		}
		return [][]byte{a}
	})
	if a := see(t, p, "shop.example.com").Real[0]; !slices.Equal(a.V4, []string{here}) {
		t.Errorf("%+v", a)
	}
	// A server from before the extension.
	var k atomic.Int32
	s.act(func(q dnsmessage.Question, h dnsmessage.Header, _ bool, a []byte) [][]byte {
		if k.Add(1)%2 == 1 {
			return [][]byte{build(h, q, dnsmessage.RCodeFormatError, false, nil, nil, nil)}
		}
		return [][]byte{a}
	})
	see(t, p, "shop.example.com")
}

func TestDOM01_OwnAddresses(t *testing.T) {
	p, n, _, _ := world(t)
	p.around = around
	answers := map[string]string{"216.239.32.10": here, "1.1.1.1": here, "208.67.222.222": old}
	for at, a := range answers {
		n.add(at, &server{open: true, zones: map[string][]rr{"": {{"o-o.myaddr.l.google.com", "TXT", 60, a}, {"whoami.cloudflare", "TXT", 60, a}, {"myip.opendns.com", "A", 60, a}}}})
	}
	p.around = func() ([]netip.Addr, []netip.Prefix) { return ips("10.0.0.4", "127.0.0.1", "fe80::1", "fd00::4"), nil }
	s, err := p.self(t.Context())
	if err != nil || !slices.Equal(s.V4, []string{here}) || s.V6 == nil || len(s.V6) != 0 || !s.Behind {
		t.Fatalf("%+v %v", s, err)
	}
	k := n.questions()
	if _, _ = p.self(t.Context()); n.questions() != k {
		t.Error("not kept")
	}
	p.me.until = time.Time{}
	p.around = func() ([]netip.Addr, []netip.Prefix) { return ips(old, "2a00:1::9", "172.17.0.1"), nil }
	if s, _ = p.self(t.Context()); !slices.Equal(s.V4, []string{old}) || !slices.Equal(s.V6, []string{"2a00:1::9"}) || s.Behind {
		t.Fatalf("%+v", s)
	}
	if n.questions() != k {
		t.Error("asked although the cards tell")
	}
}

func FuzzUnpack(f *testing.F) {
	_, id, asked, _ := pack(question{name: "shop.example.com", kind: dnsmessage.TypeA}, true)
	h := dnsmessage.Header{ID: id}
	f.Add(build(h, asked, 0, true, []rr{{"shop.example.com", "A", 1, here}, {"example.com", "CAA", 1, "issue x"}}, []rr{{"example.com", "SOA", 1, ""}}, []rr{{"ns.example.com", "AAAA", 1, "::1"}}))
	f.Fuzz(func(_ *testing.T, b []byte) {
		if rep, _, _, err := unpack(b, id, asked); err == nil {
			for _, r := range rep.answer {
				property(r.data)
			}
			var x found
			follow(rep, "shop.example.com", dnsmessage.TypeA, "example.com", &x)
			referral(rep, "com", "shop.example.com")
		}
	})
}
