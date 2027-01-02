// Package fw understands what the packet filter of Linux really does. It
// reads the rules as the kernel has them, whichever tool wrote them, and
// calculates for a door of this server who gets in. It changes nothing.
//
// A rule that it cannot read is never passed over in silence: the answer is
// then "unknown" wherever that rule could make a difference.
package fw

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Tri is an answer that may be missing.
type Tri uint8

const (
	No Tri = iota
	Yes
	Unknown
)

func is(b bool) Tri {
	if b {
		return Yes
	}
	return No
}

func (t Tri) not() Tri {
	switch t {
	case Yes:
		return No
	case No:
		return Yes
	}
	return Unknown
}

// Packet is the first one of a new connection from outside.
type Packet struct {
	Proto    string // tcp or udp
	Src, Dst netip.Addr
	Port     int // the door
	In, Out  string
	Mark     uint32
	markOdd  bool
	dnat     bool
	now      time.Time
	isLocal  func(netip.Addr) bool
}

type Cond func(*Packet) Tri

type Act uint8

const (
	None Act = iota // a counter, a log: the next rule follows
	Accept
	Drop
	Jump
	Goto
	Return
	DNAT
	SetMark
	Odd // does something that is not understood
)

type Rule struct {
	If     []Cond
	Act    Act
	Target string // of a jump
	To     netip.Addr
	ToPort int
	Mark   uint32
	Mask   uint32 // the bits of the mark that are set

	// of a DNAT: the doors that it serves, and its address on this server
	Doors []int
	Proto string
	At    netip.Prefix
}

type Chain struct {
	Table, Family, Name string
	Hook                string // empty: only reached by a jump
	Prio                int
	Policy              Act
	Rules               []Rule
}

// Rules are all rules of the server.
type Rules struct {
	Chains []*Chain
	// Nets are the networks that some rule names as a source.
	Nets []netip.Prefix
	// Unread counts the rules with a part that is not understood.
	Unread int
	// Cut: more networks are named than are looked at.
	Cut bool

	index map[string]*Chain
}

const mostNets = 1500

func (r *Rules) net(p netip.Prefix) {
	if !p.IsValid() || p.Bits() == 0 {
		return
	}
	p = p.Masked()
	if len(r.Nets) >= mostNets {
		r.Cut = true
		return
	}
	r.Nets = append(r.Nets, p)
}

func (r *Rules) add(c *Chain) {
	if r.index == nil {
		r.index = map[string]*Chain{}
	}
	r.Chains = append(r.Chains, c)
	r.index[c.Family+"/"+c.Table+"/"+c.Name] = c
}

func (r *Rules) chain(family, table, name string) *Chain { return r.index[family+"/"+table+"/"+name] }

// Without leaves out the tables for which drop says so.
func (r *Rules) Without(drop func(family, table string) bool) *Rules {
	out := &Rules{Nets: r.Nets, Unread: r.Unread, Cut: r.Cut}
	for _, c := range r.Chains {
		if !drop(c.Family, c.Table) {
			out.add(c)
		}
	}
	return out
}

// Has tells whether a table exists.
func (r *Rules) Has(family, table string) bool {
	return slices.ContainsFunc(r.Chains, func(c *Chain) bool { return c.Family == family && c.Table == table })
}

// HasChain tells whether a chain of this name exists anywhere.
func (r *Rules) HasChain(name string) bool {
	return slices.ContainsFunc(r.Chains, func(c *Chain) bool { return c.Name == name })
}

// Closes names the tables that can refuse packets to this server.
func (r *Rules) Closes() []string {
	var out []string
	for _, c := range r.Chains {
		if c.Hook != "input" && c.Hook != "prerouting" {
			continue
		}
		t := c.Family + " " + c.Table
		if !slices.Contains(out, t) && r.canDrop(c, map[*Chain]bool{}) {
			out = append(out, t)
		}
	}
	return out
}

func (r *Rules) canDrop(c *Chain, seen map[*Chain]bool) bool {
	if c == nil || seen[c] {
		return false
	}
	seen[c] = true
	if c.Policy == Drop {
		return true
	}
	return slices.ContainsFunc(c.Rules, func(x Rule) bool {
		return x.Act == Drop || (x.Act == Jump || x.Act == Goto) && r.canDrop(r.chain(c.Family, c.Table, x.Target), seen)
	})
}

// what may have happened to a packet, as a set
type outcome uint8

const (
	accepted outcome = 1 << iota
	dropped
	onward
)

// A question ends after so many steps with "unknown". Real rules need a few
// hundred for a packet.
const mostSteps = 100_000

type walk struct {
	r     *Rules
	steps int
}

// run follows a chain. A rule of which it is not known whether it applies
// leaves both possibilities open.
func (w *walk) run(c *Chain, p *Packet, depth int) outcome {
	w.steps++
	if c == nil || depth > 40 || w.steps > mostSteps {
		return accepted | dropped | onward
	}
	var out outcome
	for i := range c.Rules {
		if w.steps++; w.steps > mostSteps {
			return accepted | dropped | onward
		}
		x := &c.Rules[i]
		fits := Yes
		for _, f := range x.If {
			switch f(p) {
			case No:
				fits = No
			case Unknown:
				fits = Unknown
			}
			if fits == No {
				break
			}
		}
		if fits == No {
			continue
		}
		var now outcome
		switch x.Act {
		case None:
			continue
		case SetMark:
			p.Mark, p.markOdd = p.Mark&^x.Mask^x.Mark, p.markOdd || fits == Unknown
			continue
		case Accept:
			now = accepted
		case Drop:
			now = dropped
		case Return:
			now = onward
		case Odd:
			now = accepted | dropped | onward
		case DNAT:
			if fits == Unknown {
				now = accepted | dropped
			} else {
				now = accepted
				if x.To.IsValid() {
					p.Dst, p.dnat = x.To, true
				}
				if x.ToPort > 0 {
					p.Port, p.dnat = x.ToPort, true
				}
			}
		case Jump, Goto:
			now = w.run(w.r.chain(c.Family, c.Table, x.Target), p, depth+1)
			if x.Act == Jump && now&onward != 0 {
				out |= now &^ onward
				continue
			}
		}
		out |= now
		if fits == Yes {
			return out
		}
	}
	return out | onward
}

// hook follows all chains of one hook in their order. An accept ends only its
// own chain, a drop is final.
func (w *walk) hook(hook string, p *Packet) Tri {
	family := "ip"
	if p.Src.Is6() {
		family = "ip6"
	}
	var l []*Chain
	for _, c := range w.r.Chains {
		if c.Hook == hook && (c.Family == family || c.Family == "inet") {
			l = append(l, c)
		}
	}
	slices.SortStableFunc(l, func(a, b *Chain) int { return a.Prio - b.Prio })
	pass := Yes
	for _, c := range l {
		o := w.run(c, p, 0)
		if o&onward != 0 {
			o &^= onward
			if c.Policy == Drop {
				o |= dropped
			} else {
				o |= accepted
			}
		}
		switch {
		case o == dropped:
			return No
		case o&dropped != 0:
			pass = Unknown
		}
	}
	return pass
}

// Link is a network card of this server.
type Link struct {
	Name string         `json:"name"`
	Nets []netip.Prefix `json:"nets"` // its own addresses with their networks
	// Outer: the way to the internet leads through it.
	Outer bool `json:"outer"`
}

// Inner tells whether a card belongs to the server itself: its loop and the
// networks of containers.
func (l Link) Inner() bool { return InnerName(l.Name) }

// InnerName knows the names that container engines give to their networks.
func InnerName(n string) bool {
	if n == "lo" || n == "docker0" || strings.HasPrefix(n, "podman") || strings.HasPrefix(n, "cni-podman") || strings.HasPrefix(n, "veth") {
		return true
	}
	id, ok := strings.CutPrefix(n, "br-")
	return ok && len(id) == 12 && strings.Trim(id, "0123456789abcdef") == ""
}

// pass sends one packet through the rules.
func (e *Examiner) pass(p Packet) Tri {
	if e.spent > 50*mostSteps {
		return Unknown
	}
	p.now, p.isLocal = e.Now, e.local
	w := &walk{r: e.Rules}
	defer func() { e.spent += w.steps }()
	before := w.hook("prerouting", &p)
	if before == No || p.markOdd && before == Unknown {
		return before
	}
	var then Tri
	if e.local(p.Dst) {
		then = w.hook("input", &p)
	} else {
		for _, l := range e.Links {
			if slices.ContainsFunc(l.Nets, func(n netip.Prefix) bool { return n.Contains(p.Dst) }) {
				p.Out = l.Name
			}
		}
		then = w.hook("forward", &p)
	}
	if then == Yes {
		return before
	}
	return then
}

func (e *Examiner) local(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || slices.ContainsFunc(e.Links, func(l Link) bool {
		return slices.ContainsFunc(l.Nets, func(n netip.Prefix) bool { return n.Addr().Unmap() == a })
	})
}

// Join adds the rules of another reading, behind the present ones.
func (r *Rules) Join(o *Rules) {
	for _, c := range o.Chains {
		c.Table += " (legacy)" // the same names exist in both kinds
		r.add(c)
	}
	for _, n := range o.Nets {
		r.net(n)
	}
	r.Unread += o.Unread
}
