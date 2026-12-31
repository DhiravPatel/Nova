// Command outside plays the internet for a trial of domains: root servers, the
// provider of a zone, open resolvers and the servers that tell somebody their
// own address. It runs in a network of its own (see outside.sh), so NOVA runs
// unchanged and no question leaves the machine.
//
//	outside RECORDS   a file with lines "name TYPE value", read anew for each
//	                  question; all names have to be below "example"
package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type rr struct{ name, kind, value string }

const (
	typeCAA  = dnsmessage.Type(257)
	top      = "192.5.6.30" // the name server of "example"
	provider = "192.5.6.31" // the name server of the zones below it
	ttl      = 5
)

var open = []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "208.67.222.222", "86.54.11.100", "94.140.14.140", "223.5.5.5"}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "outside RECORDS")
		os.Exit(2)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		panic(err)
	}
	n := 0
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil || !p.Addr().Is4() || p.Addr().IsLoopback() {
			continue
		}
		serve(p.Addr().String())
		n++
	}
	fmt.Println("answers on", n, "addresses")
	select {}
}

func serve(own string) {
	pc, err := net.ListenPacket("udp4", net.JoinHostPort(own, "53"))
	if err != nil {
		panic(err)
	}
	l, err := net.Listen("tcp4", net.JoinHostPort(own, "53"))
	if err != nil {
		panic(err)
	}
	go func() {
		b := make([]byte, 4096)
		for {
			k, from, err := pc.ReadFrom(b)
			if err != nil {
				panic(err)
			}
			if a := reply(own, from, b[:k]); a != nil {
				_, _ = pc.WriteTo(a, from)
			}
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				panic(err)
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				for {
					var size [2]byte
					if _, err := io.ReadFull(c, size[:]); err != nil {
						return
					}
					msg := make([]byte, binary.BigEndian.Uint16(size[:]))
					if _, err := io.ReadFull(c, msg); err != nil {
						return
					}
					a := reply(own, c.RemoteAddr(), msg)
					if a == nil {
						return
					}
					if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(a))), a...)); err != nil { //nolint:gosec // a message is short
						return
					}
				}
			}()
		}
	}()
}

// records reads the file; the first two levels are always there.
func records() []rr {
	l := []rr{{"example", "NS", "ns.nic.example"}, {"ns.nic.example", "A", top}}
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		return l
	}
	zones := map[string]bool{}
	for line := range strings.Lines(string(b)) {
		f := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(f) != 3 || !strings.HasSuffix(f[0], ".example") {
			continue
		}
		l = append(l, rr{f[0], f[1], f[2]})
		p := strings.Split(f[0], ".")
		zones[strings.Join(p[len(p)-2:], ".")] = true
	}
	for z := range zones {
		l = append(l, rr{z, "NS", "ns.host.example"})
	}
	return append(l, rr{"ns.host.example", "A", provider})
}

func below(name, zone string) bool {
	return zone == "" || name == zone || strings.HasSuffix(name, "."+zone)
}

func reply(own string, from net.Addr, msg []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil || h.Response {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	switch name {
	case "o-o.myaddr.l.google.com", "whoami.cloudflare", "myip.opendns.com":
		who, _, _ := net.SplitHostPort(from.String())
		kind := "TXT"
		if name == "myip.opendns.com" {
			kind = "A"
		}
		return build(h, q, 0, true, []rr{{name, kind, who}}, nil, nil)
	}
	all := records()
	for _, a := range open {
		if own == a {
			return answer(h, q, name, "", all, false)
		}
	}
	zone, cut := "", "example"
	if own == top || own == provider {
		if !below(name, "example") {
			return build(h, q, dnsmessage.RCodeRefused, false, nil, nil, nil)
		}
		p := strings.Split(name, ".")
		zone, cut = "example", ""
		if len(p) >= 2 {
			second := strings.Join(p[len(p)-2:], ".")
			if own == provider {
				zone = second
			} else {
				cut = second
			}
		}
	}
	if cut != "" && below(name, cut) {
		var ns, glue []rr
		for _, r := range all {
			if r.name != cut || r.kind != "NS" {
				continue
			}
			ns = append(ns, r)
			for _, g := range all {
				if g.name == r.value && g.kind == "A" {
					glue = append(glue, g)
				}
			}
		}
		if ns != nil {
			return build(h, q, 0, false, nil, ns, glue)
		}
	}
	return answer(h, q, name, zone, all, true)
}

func answer(h dnsmessage.Header, q dnsmessage.Question, name, zone string, all []rr, own bool) []byte {
	soa := rr{zone, "SOA", ""}
	if own && name == zone && q.Type == dnsmessage.TypeSOA {
		return build(h, q, 0, true, []rr{soa}, nil, nil)
	}
	var out []rr
	exists := name == zone
	for range 9 {
		alias := ""
		for _, r := range all {
			exists = exists || below(r.name, name)
			if r.name != name {
				continue
			}
			if kinds[r.kind] == q.Type {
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
	switch {
	case len(out) > 0:
		return build(h, q, 0, own, out, nil, nil)
	case exists:
		return build(h, q, 0, own, nil, []rr{soa}, nil)
	}
	return build(h, q, dnsmessage.RCodeNameError, own, nil, []rr{soa}, nil)
}

var kinds = map[string]dnsmessage.Type{"A": dnsmessage.TypeA, "NS": dnsmessage.TypeNS, "CNAME": dnsmessage.TypeCNAME, "TXT": dnsmessage.TypeTXT, "CAA": typeCAA}

func build(h dnsmessage.Header, q dnsmessage.Question, code dnsmessage.RCode, own bool, answer, authority, further []rr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, RCode: code, Authoritative: own, RecursionDesired: h.RecursionDesired, RecursionAvailable: !own})
	b.EnableCompression()
	must(b.StartQuestions())
	must(b.Question(q))
	put := func(l []rr) {
		for _, r := range l {
			n := dnsmessage.MustNewName(r.name + ".")
			x := dnsmessage.ResourceHeader{Name: n, Class: q.Class, TTL: ttl}
			switch r.kind {
			case "A":
				must(b.AResource(x, dnsmessage.AResource{A: netip.MustParseAddr(r.value).As4()}))
			case "NS":
				must(b.NSResource(x, dnsmessage.NSResource{NS: dnsmessage.MustNewName(r.value + ".")}))
			case "CNAME":
				must(b.CNAMEResource(x, dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName(r.value + ".")}))
			case "TXT":
				must(b.TXTResource(x, dnsmessage.TXTResource{TXT: []string{r.value}}))
			case "SOA":
				must(b.SOAResource(x, dnsmessage.SOAResource{NS: n, MBox: n, MinTTL: ttl}))
			case "CAA":
				tag, value, _ := strings.Cut(r.value, " ")
				must(b.UnknownResource(x, dnsmessage.UnknownResource{Type: typeCAA, Data: append([]byte{0, byte(len(tag))}, tag+value...)})) //nolint:gosec // a tag is short
			}
		}
	}
	must(b.StartAnswers())
	put(answer)
	must(b.StartAuthorities())
	put(authority)
	must(b.StartAdditionals())
	put(further)
	msg, err := b.Finish()
	must(err)
	return msg
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
