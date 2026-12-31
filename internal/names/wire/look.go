package wire

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

// lookTime is less than Core's patience of five seconds, so that the servers
// that did answer are always shown.
const lookTime = 4500 * time.Millisecond

func invalid(field, message string) error { return fault.Invalid(field, message) }

// hostname checks the ASCII form of a full name and returns it in small letters.
func hostname(s string) (string, bool) {
	s = strings.ToLower(s)
	labels := strings.Split(s, ".")
	if len(s) > 253 || len(labels) < 2 {
		return "", false
	}
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", false
		}
		for _, c := range []byte(l) {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return "", false
			}
		}
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return "", false
	}
	return s, true
}

func texts(l []netip.Addr) []string {
	l = slices.Clone(l)
	slices.SortFunc(l, netip.Addr.Compare)
	out := []string{}
	for _, a := range slices.Compact(l) {
		out = append(out, a.String())
	}
	return out
}

func reason(err error) string {
	var f failure
	var op *net.OpError // nobody listens there, or no way leads there
	switch {
	case errors.As(err, &f) && f.code == dnsmessage.RCodeServerFailure:
		return names.FailedServer
	case errors.As(err, &f) && f.code == dnsmessage.RCodeRefused:
		return names.FailedRefused
	case errors.Is(err, errSilent) || errors.As(err, &op):
		return names.FailedSilent
	}
	return names.FailedOther
}

func (f found) answer(server, where string) names.Answer {
	a := names.Answer{Server: server, Where: where, V4: texts(f.v4), V6: texts(f.v6), Alias: f.alias, TTL: int(f.ttl), Missing: f.missing}
	if f.ttl >= 1<<31 {
		a.TTL = 0
	}
	if f.err != nil {
		a.Failed = reason(f.err)
	}
	return a
}

func (p *Part) look(ctx context.Context, in names.LookIn) (names.Look, error) {
	name, ok := hostname(in.Name)
	if !ok {
		return names.Look{}, invalid("name", "This is not a full name such as shop.example.com.")
	}
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	w := p.dns.walk()
	z := w.zones(ctx, 0)
	out := names.Look{Servers: []string{}, Real: []names.Answer{}, World: make([]names.Answer, len(p.dns.world)), Allowed: []names.CAA{}}
	var addrs []netip.Addr
	var wg sync.WaitGroup
	others := p.dns.walk() // a domain that uses up all questions must not silence these
	for i, o := range p.dns.world {
		wg.Go(func() { out.World[i] = others.world(ctx, o, name) })
	}
	wg.Go(func() {
		c, err := z(name)
		out.Zone = c.zone
		for _, h := range c.hosts {
			if c.zone != "" { // otherwise not even the first servers answered
				out.Servers = append(out.Servers, h.name)
			}
		}
		slices.Sort(out.Servers)
		out.Provider = providerOf(out.Servers)
		if err != nil {
			out.Real = append(out.Real, found{ttl: 1 << 31, err: err}.answer(strings.Join(out.Servers[:min(len(out.Servers), 1)], ""), ""))
			return
		}
		hosts := c.hosts[:min(len(c.hosts), serversMax)]
		out.Real = make([]names.Answer, len(hosts))
		// An alias into another domain is the same for all servers, so its way is searched once.
		onward := sync.OnceValue(func() found { return w.find(ctx, name, z) })
		var each sync.WaitGroup
		var mu sync.Mutex
		for i, h := range hosts {
			each.Go(func() {
				f := w.real(ctx, c, h, name, onward)
				out.Real[i] = f.answer(h.name, "")
				mu.Lock()
				addrs = append(append(addrs, f.v4...), f.v6...)
				mu.Unlock()
			})
		}
		each.Go(func() { out.Allowed, _ = w.allowed(ctx, name, c, z) })
		each.Wait()
	})
	wg.Wait()
	for _, a := range addrs {
		if s := shieldOf(a); s != "" {
			out.Shield = s
		}
	}
	return out, nil
}

// world asks one open resolver.
func (w *walk) world(ctx context.Context, o open, name string) names.Answer {
	to := o.addrs[0]
	f := both(func(kind dnsmessage.Type) found {
		f := found{ttl: 1 << 31}
		q := question{name: name, kind: kind, recurse: true}
		rep, at, err := w.either(ctx, o.addrs, q)
		if err == nil && rep.code == dnsmessage.RCodeServerFailure {
			// The same answer without the check of signatures tells whose fault it is.
			q.unchecked = true
			if again, err := w.ask(ctx, at, q); err == nil && (again.code == dnsmessage.RCodeSuccess || again.code == dnsmessage.RCodeNameError) {
				f.err = errSignature
				return f
			}
		}
		if err == nil && rep.code != dnsmessage.RCodeSuccess && rep.code != dnsmessage.RCodeNameError {
			err = failure{rep.code}
		}
		if err != nil {
			f.err = err
			return f
		}
		l, _ := follow(rep, name, kind, "*", &f)
		f.take(l)
		return f
	})
	a := f.answer(to.String(), o.where)
	if errors.Is(f.err, errSignature) {
		a.Failed = names.FailedDNSSEC
	}
	return a
}

var errSignature = errors.New("the signatures of the domain are wrong")

// either asks the first address that can be reached at all from here. A server
// that is silent is not asked by another way: that would only take time.
func (w *walk) either(ctx context.Context, l []netip.Addr, q question) (rep *reply, at netip.Addr, err error) {
	for _, at = range l {
		if rep, err = w.ask(ctx, at, q); err == nil || errors.Is(err, errSilent) || errors.Is(err, errBudget) {
			return rep, at, err
		}
	}
	return rep, at, err
}

// real asks one responsible server.
func (w *walk) real(ctx context.Context, c cut, h host, name string, onward func() found) found {
	if len(h.addrs) == 0 {
		h.addrs = w.address(ctx, h.name, 1)
	}
	if len(h.addrs) == 0 {
		return found{ttl: 1 << 31, err: errSilent}
	}
	leads := make([]bool, 2)
	f := both(func(kind dnsmessage.Type) found {
		f := found{ttl: 1 << 31}
		rep, _, err := w.either(ctx, h.addrs, question{name: name, kind: kind})
		if err == nil {
			err = useful(rep, c.zone, name)
		}
		if err != nil {
			f.err = err
			return f
		}
		l, next := follow(rep, name, kind, c.zone, &f)
		f.take(l)
		if kind == dnsmessage.TypeA {
			leads[0] = next != ""
		} else {
			leads[1] = next != ""
		}
		return f
	})
	if leads[0] || leads[1] {
		o := onward()
		o.alias = "" // the server's own answer counts
		f.v4, f.v6 = nil, nil
		f.add(o)
	}
	return f
}

// allowed finds the CAA records that count: those of the name itself, or of
// the nearest domain above that has any (RFC 8659). Core only asks for single
// names, so "issuewild" plays no part.
func (w *walk) allowed(ctx context.Context, name string, c cut, z zones) ([]names.CAA, error) {
	labels := strings.Split(name, ".")
	type level struct {
		l   []record
		err error
	}
	levels := make([]level, len(labels))
	near := func(n string) (cut, error) { // what lies in the zone needs no new search
		if c.zone != "" && below(n, c.zone) && below(name, n) {
			return c, nil
		}
		return z(n)
	}
	var wg sync.WaitGroup
	for i := range labels {
		wg.Go(func() {
			l, f := w.fetch(ctx, strings.Join(labels[i:], "."), typeCAA, near)
			levels[i] = level{l, f.err}
		})
	}
	wg.Wait()
	out := []names.CAA{}
	for i, v := range levels {
		if v.err != nil {
			return out, v.err // what stands above does not count for sure
		}
		if len(v.l) == 0 {
			continue
		}
		for _, r := range v.l {
			critical, tag, value, ok := property(r.data)
			if ok && (tag == "issue" || critical && tag != "issuewild" && tag != "iodef") {
				out = append(out, names.CAA{Name: strings.Join(labels[i:], "."), Tag: tag, Value: value})
			}
		}
		break
	}
	return out, nil
}

// property reads one CAA record: flags, length of the tag, tag, value.
func property(b []byte) (critical bool, tag, value string, ok bool) {
	if len(b) < 2 || int(b[1]) == 0 || len(b) < 2+int(b[1]) {
		return false, "", "", false
	}
	n := 2 + int(b[1])
	return b[0]&0x80 != 0, strings.ToLower(printable(string(b[2:n]), 15)), printable(string(b[n:]), 255), true
}

// printable cuts and cleans text that comes from outside.
func printable(s string, most int) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 || r == 0xfffd || r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, " "))
	if len(s) > most {
		s = strings.ToValidUTF8(s[:most], "") + "…"
	}
	return strings.TrimSpace(s)
}
