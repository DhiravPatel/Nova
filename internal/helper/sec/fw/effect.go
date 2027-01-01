package fw

import (
	"net/netip"
	"slices"
	"time"
)

// PrivateNets are the networks that never lead through the internet: those of
// homes and offices, of private networks between servers, and the direct
// neighbours of the newer family.
var PrivateNets = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

var inside = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("169.254.0.0/16")}

// IsPrivate tells whether an address never comes through the internet.
func IsPrivate(a netip.Addr) bool { return in(append(slices.Clone(PrivateNets), inside...), a.Unmap()) }

func in(l []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a) })
}

// Who gets in at a door.
const (
	Everyone = "everyone"
	Private  = "private"
	List     = "list"
	Nobody   = "nobody"
	Unsure   = "unknown"
)

// Reach is the effect of all rules together for one door.
type Reach struct {
	Who string `json:"who"`
	// From are the networks that get in although the internet does not.
	From []netip.Prefix `json:"from"`
	// Except are the networks that do not get in although the internet does.
	Except []netip.Prefix `json:"except"`
	// V4 and V6: open, closed, unknown, or empty if the server has no such
	// address in the internet.
	V4 string `json:"v4,omitempty"`
	V6 string `json:"v6,omitempty"`
}

// Examiner asks the rules.
type Examiner struct {
	Rules *Rules
	Links []Link
	Now   time.Time

	spent int // steps of the present question
	from  []origin
}

// origin is a network with one address that stands for it.
type origin struct {
	net netip.Prefix
	src netip.Addr
}

// origins are the two halves of the internet and every network that a rule
// names, the widest first.
func (e *Examiner) origins() []origin {
	if e.from != nil {
		return e.from
	}
	named := append(slices.Clone(PrivateNets), inside...)
	named = append(named, e.Rules.Nets...)
	slices.SortFunc(named, func(a, b netip.Prefix) int {
		if a.Bits() != b.Bits() {
			return a.Bits() - b.Bits()
		}
		return a.Addr().Compare(b.Addr())
	})
	named = slices.Compact(named)
	for _, all := range []string{"0.0.0.0/0", "2000::/3"} {
		n := netip.MustParsePrefix(all)
		src, _ := pick(n, named)
		e.from = append(e.from, origin{n, src})
	}
	for _, n := range named {
		if in(inside, n.Addr()) {
			continue
		}
		// Narrower ones that cover it completely are asked themselves.
		if src, ok := pick(n, named); ok {
			e.from = append(e.from, origin{n, src})
		}
	}
	return e.from
}

func verdict(t Tri) string { return map[Tri]string{Yes: "open", No: "closed", Unknown: "unknown"}[t] }

// pick finds an address of a network that no narrower named network holds.
func pick(n netip.Prefix, named []netip.Prefix) (netip.Addr, bool) {
	narrower := func(a netip.Addr) bool {
		return slices.ContainsFunc(named, func(o netip.Prefix) bool { return o.Bits() > n.Bits() && o.Contains(a) })
	}
	a := n.Addr()
	if n.IsSingleIP() {
		return a, true
	}
	b := a.AsSlice()
	for try := range 100 {
		c := slices.Clone(b)
		// Spread over the network: change bits behind its length.
		x := uint32(try)*2654435761 + 7
		for i := range c {
			free := min(8, max(0, (i+1)*8-n.Bits()))
			if free > 0 {
				c[i] |= byte(x>>(uint(i%4)*8)) & byte(1<<free-1)
			}
		}
		v, _ := netip.AddrFromSlice(c)
		if n.Contains(v) && v != n.Addr() && !narrower(v) {
			return v, true
		}
	}
	return a, false
}

// From tells whether a source gets to a door, over any card that leads to it.
func (e *Examiner) From(src netip.Addr, proto string, port int, listen []netip.Addr) Tri {
	t, _ := e.Ask(src, proto, port, listen)
	return t
}

// Of is the same for a network. way is false if none of the server's own
// addresses could take a connection from there.
func (e *Examiner) Of(n netip.Prefix, proto string, port int, listen []netip.Addr) (t Tri, way bool) {
	src, _ := pick(n, e.Rules.Nets)
	return e.Ask(src, proto, port, listen)
}

// Ask tells whether a source gets in, and whether there is a way at all.
func (e *Examiner) Ask(src netip.Addr, proto string, port int, listen []netip.Addr) (t Tri, way bool) {
	src = src.Unmap()
	public := !IsPrivate(src)
	best := No
	outer := slices.ContainsFunc(e.Links, func(l Link) bool { return l.Outer && !l.Inner() })
	for _, l := range e.Links {
		if l.Inner() || public && outer && !l.Outer {
			continue
		}
		for _, n := range l.Nets {
			a := n.Addr().Unmap()
			if a.Is4() != src.Is4() || a.IsLinkLocalUnicast() != src.IsLinkLocalUnicast() || !answers(listen, a) {
				continue
			}
			way = true
			switch e.pass(Packet{Proto: proto, Src: src, Dst: a, Port: port, In: l.Name}) {
			case Yes:
				return Yes, true
			case Unknown:
				best = Unknown
			}
		}
	}
	return best, way
}

// answers tells whether a program that listens at some addresses can be
// reached at a. No addresses: everywhere.
func answers(listen []netip.Addr, a netip.Addr) bool {
	return len(listen) == 0 || slices.ContainsFunc(listen, func(l netip.Addr) bool {
		l = l.Unmap()
		// A socket for all addresses of the newer family is listed by the
		// caller with both, if it takes the older one as well.
		return l == a || l.IsUnspecified() && l.Is4() == a.Is4()
	})
}

// Door calculates who gets to a door.
func (e *Examiner) Door(proto string, port int, listen []netip.Addr) Reach {
	e.spent = 0
	out := Reach{From: []netip.Prefix{}, Except: []netip.Prefix{}}
	// First the internet as such.
	world := map[bool]Tri{}
	for _, o := range e.origins()[:2] {
		four := o.src.Is4()
		has := slices.ContainsFunc(e.Links, func(l Link) bool {
			return !l.Inner() && slices.ContainsFunc(l.Nets, func(n netip.Prefix) bool {
				a := n.Addr().Unmap()
				return a.Is4() == four && !a.IsLinkLocalUnicast() && answers(listen, a)
			})
		})
		if !has {
			continue
		}
		world[four] = e.From(o.src, proto, port, listen)
		if four {
			out.V4 = verdict(world[four])
		} else {
			out.V6 = verdict(world[four])
		}
	}
	open := world[true] == Yes || world[false] == Yes
	unsure := world[true] == Unknown || world[false] == Unknown
	allPrivate := true
	for _, o := range e.origins()[2:] {
		n := o.net
		got := e.From(o.src, proto, port, listen)
		private := slices.Contains(PrivateNets, n)
		// The shared range counts only where this server has an address in it.
		if private && got != Yes && n.Addr().Is4() && (n.Addr().IsPrivate() || slices.ContainsFunc(e.Links, func(l Link) bool {
			return slices.ContainsFunc(l.Nets, func(o netip.Prefix) bool { return n.Contains(o.Addr()) })
		})) {
			allPrivate = false
		}
		family := world[n.Addr().Is4()]
		switch {
		case got == Yes && family != Yes && !covered(out.From, n):
			out.From = append(out.From, n)
		case got == No && family == Yes && !private && !covered(out.Except, n):
			out.Except = append(out.Except, n)
		case got == Unknown:
			unsure = true
		}
	}
	switch {
	case open:
		out.Who = Everyone
	case unsure:
		out.Who = Unsure
	case len(out.From) == 0:
		out.Who = Nobody
	case allPrivate && !slices.ContainsFunc(out.From, func(n netip.Prefix) bool { return !IsPrivate(n.Addr()) }):
		out.Who = Private
	default:
		out.Who = List
	}
	return out
}

func covered(l []netip.Prefix, n netip.Prefix) bool {
	return slices.ContainsFunc(l, func(o netip.Prefix) bool { return o.Bits() <= n.Bits() && o.Contains(n.Addr()) })
}

// Forwarded are the doors that only a rule opens: the ones of containers for
// which no program of the engine listens.
func (r *Rules) Forwarded() (out []Forward) {
	for _, c := range r.Chains {
		for _, x := range c.Rules {
			if x.Act != DNAT || len(x.Doors) == 0 || x.At.IsValid() && x.At.Addr().IsLoopback() {
				continue
			}
			proto := x.Proto
			if proto == "" {
				proto = "tcp"
			}
			for _, d := range x.Doors {
				f := Forward{Proto: proto, Port: d, To: netip.AddrPortFrom(x.To, uint16(max(0, min(x.ToPort, 65535))))}
				if x.At.IsValid() && x.At.IsSingleIP() {
					f.At = x.At.Addr()
				}
				if !slices.ContainsFunc(out, func(o Forward) bool { return o.Proto == proto && o.Port == d }) {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// Forward is one of them.
type Forward struct {
	Proto string
	Port  int
	At    netip.Addr // invalid: every address of the server
	To    netip.AddrPort
}
