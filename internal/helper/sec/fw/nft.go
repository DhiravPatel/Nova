package fw

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

type set struct{ items []any }

type parser struct {
	r    *Rules
	sets map[string]*set
	// the table that is being read
	family, table string
	odd           bool
}

// Ruleset adds the rules that `nft -j list ruleset` or `list table` gave.
// skip leaves out tables that were read in another way: of those that belong
// to iptables, nft shows only parts.
func (r *Rules) Ruleset(b []byte, skip func(family, table string) bool) error {
	var all struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return fmt.Errorf("nft: %w", err)
	}
	p := &parser{r: r, sets: map[string]*set{}}
	type named struct {
		Family string          `json:"family"`
		Table  string          `json:"table"`
		Name   string          `json:"name"`
		Chain  string          `json:"chain"`
		Hook   string          `json:"hook"`
		Prio   int             `json:"prio"`
		Policy string          `json:"policy"`
		Type   json.RawMessage `json:"type"`
		Elem   []any           `json:"elem"`
		Expr   []object        `json:"expr"`
	}
	read := func(raw json.RawMessage) (n named, ok bool, err error) {
		err = json.Unmarshal(raw, &n)
		return n, err == nil && (skip == nil || !skip(n.Family, n.Table)), err
	}
	// Chains and sets first: a rule may name one that is listed later.
	for _, o := range all.Nftables {
		for kind, raw := range o {
			switch kind {
			case "chain":
				n, ok, err := read(raw)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				c := &Chain{Table: n.Table, Family: n.Family, Name: n.Name, Hook: n.Hook, Prio: n.Prio, Policy: Accept}
				if n.Policy == "drop" {
					c.Policy = Drop
				}
				r.add(c)
			case "set", "map":
				n, ok, err := read(raw)
				if err != nil {
					return err
				}
				if ok {
					p.sets[n.Family+"/"+n.Table+"/"+n.Name] = &set{n.Elem}
				}
			}
		}
	}
	for _, o := range all.Nftables {
		raw, ok := o["rule"]
		if !ok {
			continue
		}
		n, ok, err := read(raw)
		if err != nil {
			return err
		}
		c := r.chain(n.Family, n.Table, n.Chain)
		if !ok || c == nil {
			continue
		}
		p.family, p.table, p.odd = n.Family, n.Table, false
		c.Rules = append(c.Rules, p.rule(n.Expr)...)
		if p.odd {
			r.Unread++
		}
	}
	return nil
}

// rule reads one rule. A rule with a map of verdicts becomes several.
func (p *parser) rule(expr []object) []Rule {
	var x Rule
	out := []Rule{}
	for _, e := range expr {
		for kind, raw := range e {
			v, _ := raw.(object)
			switch kind {
			case "counter", "log", "masquerade", "snat", "notrack", "comment", "meter", "quota", "synproxy", "flow", "ct helper", "ct timeout", "ct expectation":
			case "limit":
				over, _ := v["inv"].(bool)
				x.If = append(x.If, func(*Packet) Tri { return is(!over) })
			case "ct count":
				over, _ := v["inv"].(bool)
				x.If = append(x.If, func(*Packet) Tri { return is(!over) })
			case "match":
				x.If = append(x.If, p.match(&x, v))
			case "accept":
				x.Act = Accept
			case "drop", "reject":
				x.Act = Drop
			case "return":
				x.Act = Return
			case "continue":
			case "jump", "goto":
				x.Act = Jump
				if kind == "goto" {
					x.Act = Goto
				}
				x.Target, _ = v["target"].(string)
			case "dnat", "redirect":
				x.Act = DNAT
				p.nat(&x, v)
			case "mangle":
				p.mangle(&x, v)
			case "vmap":
				out = append(out, p.vmap(x, v)...)
				return out
			default: // also xt: a part that only iptables itself can show
				if t, _ := v["type"].(string); kind == "xt" && t == "target" {
					if n, _ := v["name"].(string); n == "LOG" || n == "NFLOG" || n == "MASQUERADE" || n == "SNAT" || n == "TCPMSS" || n == "CHECKSUM" {
						continue
					}
					x.Act, p.odd = Odd, true
					continue
				}
				p.odd = true
				x.If = append(x.If, unknown)
			}
		}
	}
	return append(out, x)
}

func (p *parser) nat(x *Rule, v object) {
	switch a := v["addr"].(type) {
	case nil:
	case string:
		x.To, _ = netip.ParseAddr(a)
		if !x.To.IsValid() {
			x.Act, p.odd = Odd, true
		}
	default:
		x.Act, p.odd = Odd, true
	}
	switch n := v["port"].(type) {
	case nil:
	case float64:
		x.ToPort = int(n)
	default:
		x.Act, p.odd = Odd, true
	}
}

func (p *parser) mangle(x *Rule, v object) {
	k, _ := v["key"].(object)
	m, _ := k["meta"].(object)
	if key, _ := m["key"].(string); key != "mark" {
		return
	}
	if n, ok := v["value"].(float64); ok {
		x.Act, x.Mark, x.Mask = SetMark, uint32(n), 0xffffffff
		return
	}
	if o, ok := v["value"].(object); ok { // meta mark | 0x40000, also with &
		if l, ok := o["|"].([]any); ok && len(l) == 2 {
			if n, ok := l[1].(float64); ok {
				x.Act, x.Mark, x.Mask = SetMark, uint32(n), uint32(n)
				return
			}
		}
		if c, ok := o["ct"].(object); ok && c["key"] == "mark" {
			return // a new connection has none
		}
	}
	x.Act, p.odd = Odd, true
}

func (p *parser) vmap(base Rule, v object) []Rule {
	l, ok := p.items(v["data"])
	if !ok {
		p.odd = true
		base.Act = Odd
		return []Rule{base}
	}
	var out []Rule
	for _, it := range l {
		pair, _ := it.([]any)
		if len(pair) != 2 {
			p.odd = true
			continue
		}
		x := base
		x.If = append(slices.Clone(base.If), p.compare(&x, v["key"], pair[0], "=="))
		verdict, _ := pair[1].(object)
		last := p.rule([]object{verdict})
		x.Act, x.Target = last[0].Act, last[0].Target
		out = append(out, x)
	}
	return out
}

// items gives the contents of a set, by itself or by its name.
func (p *parser) items(v any) ([]any, bool) {
	switch x := v.(type) {
	case string:
		if name, ok := strings.CutPrefix(x, "@"); ok {
			if s := p.sets[p.family+"/"+p.table+"/"+name]; s != nil {
				return s.items, true // one without contents is empty
			}
			return nil, false
		}
		return []any{x}, true
	case []any:
		return x, true
	case object:
		if s, ok := x["set"]; ok {
			if l, ok := s.([]any); ok {
				return l, true
			}
			return []any{s}, true
		}
		return []any{x}, true
	case nil:
		return nil, false
	}
	return []any{v}, true
}

func (p *parser) match(x *Rule, v object) Cond {
	op, _ := v["op"].(string)
	return p.compare(x, v["left"], v["right"], op)
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	}
	return 0, false
}

// one compares a single value: text, a number, an address, a range or a net.
// The second result is false if the value is of a kind that is not known.
func one(got any, want any) (fits, known bool) {
	if o, ok := want.(object); ok {
		if e, ok := o["elem"].(object); ok { // with a time limit or a counter
			return one(got, e["val"])
		}
		if f, ok := o["prefix"].(object); ok {
			a, _ := f["addr"].(string)
			n, _ := f["len"].(float64)
			net, err := netip.ParsePrefix(a + "/" + strconv.Itoa(int(n)))
			g, isAddr := got.(netip.Addr)
			return err == nil && isAddr && net.Contains(g), err == nil && isAddr
		}
		if l, ok := o["range"].([]any); ok && len(l) == 2 {
			if g, ok := got.(netip.Addr); ok {
				lo, err1 := netip.ParseAddr(fmt.Sprint(l[0]))
				hi, err2 := netip.ParseAddr(fmt.Sprint(l[1]))
				return err1 == nil && err2 == nil && lo.BitLen() == g.BitLen() && lo.Compare(g) <= 0 && g.Compare(hi) <= 0, err1 == nil && err2 == nil
			}
			g, ok1 := got.(float64)
			lo, ok2 := number(l[0])
			hi, ok3 := number(l[1])
			return ok1 && ok2 && ok3 && lo <= g && g <= hi, ok1 && ok2 && ok3
		}
		return false, false
	}
	switch g := got.(type) {
	case netip.Addr:
		a, err := netip.ParseAddr(fmt.Sprint(want))
		return err == nil && a == g, err == nil
	case float64:
		n, ok := number(want)
		if !ok { // a name such as "ssh"
			if s, isText := want.(string); isText && services[s] > 0 {
				return float64(services[s]) == g, true
			}
		}
		return ok && n == g, ok
	case string:
		s, ok := want.(string)
		return ok && nameFits(s, g, "*"), ok
	}
	return false, false
}

// nft writes numbers unless it is told otherwise; these are for old versions.
var services = map[string]int{"ssh": 22, "domain": 53, "http": 80, "https": 443, "smtp": 25, "postgresql": 5432, "mysql": 3306, "http-alt": 8080}

// compare builds the condition for one comparison.
func (p *parser) compare(x *Rule, left, right any, op string) Cond {
	odd := func() Cond { p.odd = true; return unknown }
	l, _ := left.(object)
	items, ok := p.items(right)
	if !ok {
		return odd()
	}
	if len(l) != 1 {
		return odd()
	}
	negate := op == "!="
	// first is the only value of a comparison that takes one.
	var first any
	if len(items) > 0 {
		first = items[0]
	}
	// value of the packet; absent: this packet has no such field
	set := func(get func(*Packet) (v any, absent bool)) Cond {
		for _, w := range items { // find what cannot be read before it counts
			if _, known := one(sample(get), w); !known {
				p.odd = true
			}
		}
		return func(pk *Packet) Tri {
			v, absent := get(pk)
			if absent {
				return No
			}
			some := false
			for _, w := range items {
				fits, known := one(v, w)
				if fits {
					return is(!negate)
				}
				some = some || !known
			}
			if some {
				return Unknown
			}
			return is(negate)
		}
	}
	states := func() Cond {
		var s []string
		for _, w := range items {
			if t, ok := w.(string); ok {
				s = append(s, t)
			} else {
				return odd()
			}
		}
		c := stateCond(s)
		if negate {
			return func(pk *Packet) Tri { return c(pk).not() }
		}
		return c
	}
	for kind, raw := range l {
		v, _ := raw.(object)
		switch kind {
		case "payload":
			proto, _ := v["protocol"].(string)
			field, _ := v["field"].(string)
			switch {
			case (proto == "ip" || proto == "ip6") && (field == "saddr" || field == "daddr"):
				if field == "saddr" {
					for _, w := range items {
						p.mention(w)
					}
				}
				return set(func(pk *Packet) (any, bool) {
					a := pk.Src
					if field == "daddr" {
						a = pk.Dst
					}
					return a, a.Is4() != (proto == "ip")
				})
			case (proto == "ip" && field == "protocol") || (proto == "ip6" && field == "nexthdr"):
				return set(func(pk *Packet) (any, bool) { return pk.Proto, pk.Src.Is4() != (proto == "ip") })
			case field == "dport" && (proto == "tcp" || proto == "udp" || proto == "th"):
				if proto != "th" {
					x.Proto = proto
				}
				if !negate {
					for _, w := range items {
						if n, ok := number(w); ok {
							x.Doors = append(x.Doors, int(n))
						}
					}
				}
				return set(func(pk *Packet) (any, bool) { return float64(pk.Port), proto != "th" && pk.Proto != proto })
			case field == "sport":
				return func(pk *Packet) Tri { return No } // people come from a high port that nobody knows
			case proto == "tcp" && field == "flags":
				return func(pk *Packet) Tri {
					if pk.Proto != "tcp" {
						return No
					}
					fits, _ := one("syn", first)
					return is(fits != negate)
				}
			case proto == "icmp" || proto == "icmpv6" || proto == "arp" || proto == "ether" || proto == "vlan" || proto == "udplite" || proto == "sctp" || proto == "dccp" || proto == "esp" || proto == "ah":
				if proto == "ether" {
					return odd()
				}
				return func(*Packet) Tri { return No }
			}
			return odd()
		case "&":
			pair, _ := raw.([]any)
			if len(pair) != 2 {
				return odd()
			}
			of, _ := pair[0].(object)
			if m, _ := of["meta"].(object); m != nil && m["key"] == "mark" {
				mask, ok1 := number(pair[1])
				want, ok2 := number(first)
				if !ok1 || !ok2 {
					return odd()
				}
				return func(pk *Packet) Tri {
					if pk.markOdd {
						return Unknown
					}
					return is((pk.Mark&uint32(mask) == uint32(want)) != negate)
				}
			}
			if f, _ := of["payload"].(object); f != nil && f["field"] == "flags" && f["protocol"] == "tcp" {
				fits, _ := one("syn", first) // the mask always looks at syn in practice
				if mask := fmt.Sprint(pair[1]); !strings.Contains(mask, "syn") {
					return odd()
				}
				return func(pk *Packet) Tri { return is(pk.Proto == "tcp" && fits != negate) }
			}
			return odd()
		case "meta":
			key, _ := v["key"].(string)
			switch key {
			case "iifname", "iif", "oifname", "oif":
				return set(func(pk *Packet) (any, bool) {
					if key[0] == 'i' {
						return pk.In, false
					}
					return pk.Out, false
				})
			case "l4proto":
				return set(func(pk *Packet) (any, bool) { return pk.Proto, false })
			case "nfproto", "protocol":
				return set(func(pk *Packet) (any, bool) {
					switch {
					case key == "nfproto" && pk.Src.Is4():
						return "ipv4", false
					case key == "nfproto":
						return "ipv6", false
					case pk.Src.Is4():
						return "ip", false
					}
					return "ip6", false
				})
			case "mark":
				return func(pk *Packet) Tri {
					if pk.markOdd {
						return Unknown
					}
					return set(func(pk *Packet) (any, bool) { return float64(pk.Mark), false })(pk)
				}
			case "pkttype":
				return set(func(*Packet) (any, bool) { return "host", false })
			case "time":
				at, err := time.Parse(time.DateTime, fmt.Sprint(first))
				if err != nil || op != "<" && op != ">=" && op != ">" && op != "<=" {
					return odd()
				}
				return func(pk *Packet) Tri { return is(pk.now.Before(at) == (op[0] == '<')) }
			}
			return odd()
		case "ct":
			switch key, _ := v["key"].(string); key {
			case "state", "status":
				return states()
			case "direction":
				return set(func(*Packet) (any, bool) { return "original", false })
			case "mark":
				return set(func(*Packet) (any, bool) { return float64(0), false })
			}
			return odd()
		case "fib":
			res, _ := v["result"].(string)
			flags := fmt.Sprint(v["flags"])
			if res == "type" && strings.Contains(flags, "daddr") {
				return set(func(pk *Packet) (any, bool) {
					if pk.isLocal(pk.Dst) {
						return "local", false
					}
					return "unicast", false
				})
			}
			if res == "type" && strings.Contains(flags, "saddr") {
				return set(func(*Packet) (any, bool) { return "unicast", false })
			}
			if strings.Contains(flags, "saddr") { // the way back exists and is the same
				return func(*Packet) Tri { return is((first == true) != negate) }
			}
			return odd()
		}
	}
	return odd()
}

// sample calls a getter with an ordinary packet, only for the kind of value.
func sample(get func(*Packet) (any, bool)) any {
	p := &Packet{Proto: "tcp", Src: netip.AddrFrom4([4]byte{198, 51, 100, 1}), Dst: netip.AddrFrom4([4]byte{198, 51, 100, 2}), Port: 1, In: "x", Out: "x", isLocal: func(netip.Addr) bool { return true }}
	v, _ := get(p)
	return v
}

// mention notes a network that a rule names.
func (p *parser) mention(w any) {
	switch x := w.(type) {
	case string:
		if n, ok := prefixOf(x); ok {
			p.r.net(n)
		}
	case object:
		if e, ok := x["elem"].(object); ok {
			p.mention(e["val"])
		}
		if f, ok := x["prefix"].(object); ok {
			n, _ := f["len"].(float64)
			if q, ok := prefixOf(fmt.Sprint(f["addr"]) + "/" + strconv.Itoa(int(n))); ok {
				p.r.net(q)
			}
		}
		if l, ok := x["range"].([]any); ok {
			for _, a := range l {
				p.mention(a)
			}
		}
	}
}
