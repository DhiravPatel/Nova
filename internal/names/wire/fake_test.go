package wire

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// rr is one record of the invented internet. Values: an address, a name, or
// for CAA "tag value" ("!tag value" with the critical flag), for SOA nothing.
type rr struct {
	name, kind string
	ttl        uint32
	value      string
}

type server struct {
	zones map[string][]rr
	// do changes or replaces the answer; nil sends none.
	do    func(q dnsmessage.Question, h dnsmessage.Header, tcp bool, answer []byte) [][]byte
	open  bool // answers for everything from zones[""], as a resolver
	mu    sync.Mutex
	asked []string
	port  string
}

// internet is a tree of name servers with addresses of its own. The part
// believes to speak with these; the connections end at ports of this machine.
type internet struct {
	t    *testing.T
	mu   sync.Mutex
	at   map[string]*server
	seen []string // addresses to which a connection was tried
}

func (n *internet) dial(ctx context.Context, network string, to netip.Addr) (net.Conn, error) {
	n.mu.Lock()
	n.seen = append(n.seen, to.String())
	s := n.at[to.String()]
	n.mu.Unlock()
	if to.Is6() {
		return nil, &net.OpError{Op: "dial", Err: io.ErrClosedPipe} // no version 6 here
	}
	port := "9" // nobody answers
	if s != nil {
		port = s.port
	}
	var d net.Dialer
	return d.DialContext(ctx, network, "127.0.0.1:"+port)
}

func (n *internet) questions() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.seen)
}

func (n *internet) add(address string, s *server) *server {
	n.t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		n.t.Fatal(err)
	}
	l, err := net.Listen("tcp", pc.LocalAddr().String())
	if err != nil {
		n.t.Skip("the port is taken for tcp:", err)
	}
	n.t.Cleanup(func() { pc.Close(); l.Close() })
	_, s.port, _ = net.SplitHostPort(pc.LocalAddr().String())
	go func() {
		b := make([]byte, 4096)
		for {
			k, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			msg := slices.Clone(b[:k])
			go func() {
				for _, a := range s.reply(msg, false) {
					_, _ = pc.WriteTo(a, from)
				}
			}()
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var size [2]byte
				if _, err := io.ReadFull(c, size[:]); err != nil {
					return
				}
				msg := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, err := io.ReadFull(c, msg); err != nil {
					return
				}
				for _, a := range s.reply(msg, true) {
					_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(a))), a...))
				}
			}()
		}
	}()
	n.mu.Lock()
	n.at[address] = s
	n.mu.Unlock()
	return s
}

func (s *server) set(zone string, l ...rr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.zones[zone] = l
}

func (s *server) act(do func(dnsmessage.Question, dnsmessage.Header, bool, []byte) [][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.do = do
}

func (s *server) reply(msg []byte, tcp bool) [][]byte {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	s.mu.Lock()
	s.asked = append(s.asked, plain(q.Name)+" "+strings.TrimPrefix(q.Type.String(), "Type"))
	a := s.answer(h, q)
	do := s.do
	s.mu.Unlock()
	if do != nil {
		return do(q, h, tcp, a)
	}
	return [][]byte{a}
}

func kindOf(s string) dnsmessage.Type {
	return map[string]dnsmessage.Type{"A": dnsmessage.TypeA, "AAAA": dnsmessage.TypeAAAA, "NS": dnsmessage.TypeNS, "CNAME": dnsmessage.TypeCNAME,
		"SOA": dnsmessage.TypeSOA, "TXT": dnsmessage.TypeTXT, "CAA": typeCAA}[s]
}

func (s *server) answer(h dnsmessage.Header, q dnsmessage.Question) []byte {
	name := plain(q.Name)
	zone, found := "", false
	for z := range s.zones {
		if below(name, z) && (!found || len(z) > len(zone)) {
			zone, found = z, true
		}
	}
	if !found {
		return build(h, q, dnsmessage.RCodeRefused, false, nil, nil, nil)
	}
	l := s.zones[zone]
	soa := rr{zone, "SOA", 300, ""}
	if !s.open {
		var ns, glue []rr
		for _, r := range l {
			if r.kind == "NS" && r.name != zone && below(name, r.name) {
				ns = append(ns, r)
				for _, g := range l {
					if g.name == r.value && (g.kind == "A" || g.kind == "AAAA") {
						glue = append(glue, g)
					}
				}
			}
		}
		if len(ns) > 0 {
			return build(h, q, 0, false, nil, ns, glue)
		}
		if name == zone && q.Type == dnsmessage.TypeSOA {
			return build(h, q, 0, true, []rr{soa}, nil, nil)
		}
	}
	var out []rr
	exists := name == zone
	for range 9 {
		alias := ""
		for _, r := range l {
			exists = exists || below(r.name, name)
			if r.name != name {
				continue
			}
			if kindOf(r.kind) == q.Type {
				out = append(out, r)
			} else if r.kind == "CNAME" {
				out, alias = append(out, r), r.value
			}
		}
		if alias == "" || !below(alias, zone) {
			break
		}
		name = alias
	}
	code := dnsmessage.RCodeSuccess
	if !exists {
		code = dnsmessage.RCodeNameError
	}
	if len(out) == 0 {
		return build(h, q, code, !s.open, nil, []rr{soa}, nil)
	}
	return build(h, q, code, !s.open, out, nil, nil)
}

func build(h dnsmessage.Header, q dnsmessage.Question, code dnsmessage.RCode, own bool, answer, authority, further []rr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, RCode: code, Authoritative: own, RecursionDesired: h.RecursionDesired, RecursionAvailable: !own})
	_ = b.StartQuestions()
	_ = b.Question(q)
	put := func(l []rr) {
		for _, r := range l {
			n := dnsmessage.MustNewName(r.name + ".")
			x := dnsmessage.ResourceHeader{Name: n, Class: q.Class, TTL: r.ttl}
			var err error
			switch r.kind {
			case "A":
				err = b.AResource(x, dnsmessage.AResource{A: netip.MustParseAddr(r.value).As4()})
			case "AAAA":
				err = b.AAAAResource(x, dnsmessage.AAAAResource{AAAA: netip.MustParseAddr(r.value).As16()})
			case "NS":
				err = b.NSResource(x, dnsmessage.NSResource{NS: dnsmessage.MustNewName(r.value + ".")})
			case "CNAME":
				err = b.CNAMEResource(x, dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName(r.value + ".")})
			case "TXT":
				err = b.TXTResource(x, dnsmessage.TXTResource{TXT: []string{r.value}})
			case "SOA":
				err = b.SOAResource(x, dnsmessage.SOAResource{NS: n, MBox: n, MinTTL: 60})
			case "CAA":
				tag, value, _ := strings.Cut(r.value, " ")
				flags := byte(0)
				if tag[0] == '!' {
					flags, tag = 0x80, tag[1:]
				}
				err = b.UnknownResource(x, dnsmessage.UnknownResource{Type: typeCAA, Data: append([]byte{flags, byte(len(tag))}, tag+value...)})
			}
			if err != nil {
				panic(err)
			}
		}
	}
	_ = b.StartAnswers()
	put(answer)
	_ = b.StartAuthorities()
	put(authority)
	_ = b.StartAdditionals()
	put(further)
	msg, err := b.Finish()
	if err != nil {
		panic(err)
	}
	return msg
}

const (
	here = "45.0.9.9" // this server, as the invented internet knows it
	old  = "45.0.9.1" // somebody else's
)

// world: the root, com and net on servers of their own, example.com on two
// servers, and two open resolvers.
func world(t *testing.T) (*Part, *internet, *server, *server) {
	t.Helper()
	n := &internet{t: t, at: map[string]*server{}}
	n.add("45.0.0.1", &server{zones: map[string][]rr{"": {
		{"com", "NS", 86400, "ns.nic.com"}, {"ns.nic.com", "A", 86400, "45.0.1.1"},
		{"net", "NS", 86400, "ns.nic.net"}, {"ns.nic.net", "A", 86400, "45.0.1.2"},
	}}})
	n.add("45.0.1.1", &server{zones: map[string][]rr{"com": {
		{"example.com", "NS", 86400, "ns1.example.com"}, {"example.com", "NS", 86400, "ns2.example.com"},
		{"ns1.example.com", "A", 86400, "45.0.2.1"}, {"ns2.example.com", "A", 86400, "45.0.2.2"}, {"ns.nic.com", "A", 86400, "45.0.1.1"},
	}}})
	n.add("45.0.1.2", &server{zones: map[string][]rr{"net": {
		{"provider.net", "NS", 86400, "ns1.provider.net"}, {"ns1.provider.net", "A", 86400, "45.0.3.1"}, {"ns.nic.net", "A", 86400, "45.0.1.2"},
	}}})
	zone := []rr{{"example.com", "NS", 3600, "ns1.example.com"}, {"shop.example.com", "A", 300, here}, {"example.com", "A", 300, here}}
	n.add("45.0.2.1", &server{zones: map[string][]rr{"example.com": zone}})
	n.add("45.0.2.2", &server{zones: map[string][]rr{"example.com": zone}})
	n.add("45.0.3.1", &server{zones: map[string][]rr{"provider.net": {{"edge.provider.net", "A", 60, here}, {"ns1.provider.net", "A", 60, "45.0.3.1"}}}})
	w1 := n.add("45.0.8.1", &server{open: true, zones: map[string][]rr{"": {{"shop.example.com", "A", 200, here}}}})
	w2 := n.add("45.0.8.2", &server{open: true, zones: map[string][]rr{"": {{"shop.example.com", "A", 200, here}}}})
	p := New(Options{Proofs: t.TempDir()})
	p.dns.dial = n.dial
	p.dns.roots = []host{{"root", ips("45.0.0.1")}}
	p.dns.world = []open{{"One", ips("45.0.8.1")}, {"Two", ips("45.0.8.2")}}
	old := udpTimes
	udpTimes = []time.Duration{250 * time.Millisecond, 350 * time.Millisecond}
	t.Cleanup(func() { udpTimes = old })
	return p, n, w1, w2
}
