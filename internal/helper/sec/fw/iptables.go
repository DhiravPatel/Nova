package fw

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

var hooks = map[string]string{"PREROUTING": "prerouting", "INPUT": "input", "FORWARD": "forward", "OUTPUT": "output", "POSTROUTING": "postrouting"}

// The order of the tables of iptables at a hook.
var prios = map[string]int{"raw": -300, "mangle": -150, "nat": -100, "filter": 0, "security": 50}

// words splits a line of iptables-save, which puts quotes around values.
func words(s string) []string {
	var out []string
	var b strings.Builder
	in, quoted, any := false, false, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == '"':
			quoted, in, any = !quoted, true, true
		case c == ' ' && !quoted:
			if in || any {
				out = append(out, b.String())
			}
			b.Reset()
			in, any = false, false
		default:
			b.WriteByte(c)
			in = true
		}
	}
	if in || any {
		out = append(out, b.String())
	}
	return out
}

// Saved adds what iptables-save (family ip) or ip6tables-save (ip6) said, and
// returns the tables that it contained.
func (r *Rules) Saved(family, text string) (tables []string) {
	table := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "*"):
			table = line[1:]
			tables = append(tables, table)
		case strings.HasPrefix(line, ":") && table != "":
			f := strings.Fields(line[1:])
			if len(f) < 2 {
				continue
			}
			c := &Chain{Table: table, Family: family, Name: f[0], Policy: Accept, Prio: prios[table]}
			if f[1] != "-" {
				c.Hook = hooks[f[0]]
				if f[1] == "DROP" {
					c.Policy = Drop
				}
			}
			r.add(c)
		case strings.HasPrefix(line, "-A ") && table != "":
			w := words(line)
			if c := r.chain(family, table, w[1]); c != nil {
				c.Rules = append(c.Rules, r.saved(w[2:]))
			}
		}
	}
	return tables
}

func prefixOf(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

// name compares the name of a card; end is the sign for "begins with".
func nameFits(pattern, name, end string) bool {
	if p, ok := strings.CutSuffix(pattern, end); ok && end != "" {
		return strings.HasPrefix(name, p)
	}
	return pattern == name
}

func portList(s string) (out [][2]int) {
	for x := range strings.SplitSeq(s, ",") {
		a, b, two := strings.Cut(x, ":")
		if !two {
			b = a
		}
		lo, err1 := strconv.Atoi(a)
		hi, err2 := strconv.Atoi(b)
		if a == "" {
			lo, err1 = 0, nil
		}
		if b == "" {
			hi, err2 = 65535, nil
		}
		if err1 != nil || err2 != nil {
			return nil
		}
		out = append(out, [2]int{lo, hi})
	}
	return out
}

func within(l [][2]int, n int) bool {
	return slices.ContainsFunc(l, func(x [2]int) bool { return n >= x[0] && n <= x[1] })
}

func unknown(*Packet) Tri { return Unknown }

func markCond(s string) Cond {
	v, m, masked := strings.Cut(s, "/")
	value, err := strconv.ParseUint(v, 0, 32)
	mask := uint64(0xffffffff)
	if masked && err == nil {
		mask, err = strconv.ParseUint(m, 0, 32)
	}
	if err != nil {
		return unknown
	}
	return func(p *Packet) Tri {
		if p.markOdd {
			return Unknown
		}
		return is(uint64(p.Mark)&mask == value)
	}
}

func stateCond(l []string) Cond {
	return func(p *Packet) Tri {
		for _, s := range l {
			if s = strings.ToLower(s); s == "new" || s == "dnat" && p.dnat {
				return Yes
			}
		}
		return No
	}
}

func typeCond(kind string) Cond {
	return func(p *Packet) Tri {
		local := p.isLocal(p.Dst)
		switch strings.ToLower(kind) {
		case "local":
			return is(local)
		case "unicast":
			return is(!local)
		}
		return No
	}
}

// saved reads one rule.
func (r *Rules) saved(w []string) Rule {
	var x Rule
	odd, not := false, false
	add := func(c Cond) {
		if not {
			inner := c
			c = func(p *Packet) Tri { return inner(p).not() }
		}
		x.If = append(x.If, c)
		not = false
	}
	match := ""
	for i := 0; i < len(w); i++ {
		next := func() string {
			if i+1 < len(w) {
				i++
				return w[i]
			}
			return ""
		}
		switch a := w[i]; a {
		case "!":
			not = true
		case "-p":
			v := next()
			if !not && (v == "tcp" || v == "udp") {
				x.Proto = v
			}
			add(func(p *Packet) Tri { return is(v == "all" || v == p.Proto) })
		case "-s", "-d":
			v, ok := prefixOf(next())
			if !ok {
				odd = true
				add(unknown)
				continue
			}
			if a == "-s" {
				r.net(v)
				add(func(p *Packet) Tri { return is(v.Contains(p.Src)) })
			} else {
				if !not {
					x.At = v
				}
				add(func(p *Packet) Tri { return is(v.Contains(p.Dst)) })
			}
		case "-i", "-o":
			v := next()
			add(func(p *Packet) Tri {
				if a == "-i" {
					return is(nameFits(v, p.In, "+"))
				}
				return is(nameFits(v, p.Out, "+"))
			})
		case "-f":
			add(func(*Packet) Tri { return No })
		case "-m":
			match = next()
			switch match {
			case "tcp", "udp", "conntrack", "state", "multiport", "comment", "limit", "hashlimit", "connlimit", "recent", "addrtype", "mark", "iprange", "set", "physdev", "connmark", "icmp", "icmp6", "ipv6header", "rt", "hl", "ttl", "socket", "rpfilter", "mac":
			default:
				odd = true
				add(unknown)
			}
		case "--dport", "--dports", "--ports":
			l := portList(next())
			if l == nil {
				odd = true
				add(unknown)
				continue
			}
			if !not {
				for _, p := range l {
					if p[1]-p[0] < 100 {
						for n := p[0]; n <= p[1]; n++ {
							x.Doors = append(x.Doors, n)
						}
					}
				}
			}
			add(func(p *Packet) Tri { return is(within(l, p.Port)) })
		case "--sport", "--sports":
			l := portList(next())
			// People come from a high port that nobody knows beforehand.
			if len(l) == 1 && l[0][0] <= 1024 && l[0][1] == 65535 {
				add(func(*Packet) Tri { return Yes })
			} else {
				add(func(*Packet) Tri { return No })
			}
		case "--ctstate", "--state", "--ctstatus":
			add(stateCond(strings.Split(next(), ",")))
		case "--ctdir":
			v := next()
			add(func(*Packet) Tri { return is(v == "ORIGINAL") })
		case "--tcp-flags":
			mask, set := next(), next()
			syn := slices.Contains(strings.Split(mask, ","), "SYN") || mask == "ALL"
			add(func(p *Packet) Tri { return is(p.Proto == "tcp" && (syn && set == "SYN" || !syn && set == "NONE")) })
		case "--syn":
			add(func(p *Packet) Tri { return is(p.Proto == "tcp") })
		case "--dst-type":
			add(typeCond(next()))
		case "--src-type":
			v := next()
			add(func(*Packet) Tri { return is(v == "UNICAST") })
		case "--mark":
			if match == "connmark" {
				next()
				odd = true
				add(unknown)
				continue
			}
			add(markCond(next()))
		case "--src-range", "--dst-range":
			lo, hi, ok := strings.Cut(next(), "-")
			from, err1 := netip.ParseAddr(lo)
			to, err2 := netip.ParseAddr(hi)
			if !ok || err1 != nil || err2 != nil {
				odd = true
				add(unknown)
				continue
			}
			if a == "--src-range" {
				r.net(netip.PrefixFrom(from, from.BitLen()))
				r.net(netip.PrefixFrom(to, to.BitLen()))
			}
			add(func(p *Packet) Tri {
				v := p.Src
				if a == "--dst-range" {
					v = p.Dst
				}
				return is(v.BitLen() == from.BitLen() && from.Compare(v) <= 0 && v.Compare(to) <= 0)
			})
		case "--match-set", "--physdev-in", "--physdev-out", "--mac-source", "--uid-owner":
			next()
			if a == "--match-set" {
				next()
			}
			odd = true
			add(unknown)
		// A first connection is below every limit.
		case "--limit", "--hashlimit-upto", "--connlimit-upto":
			next()
			add(func(*Packet) Tri { return Yes })
		case "--hashlimit-above", "--connlimit-above", "--update", "--rcheck", "--remove":
			if strings.HasSuffix(a, "above") {
				next()
			}
			add(func(*Packet) Tri { return No })
		case "--set":
			not = false
		case "--icmp-type", "--icmpv6-type", "--rt-type", "--hl-eq", "--ttl-eq":
			next()
			add(func(*Packet) Tri { return No })
		case "--invert": // of rpfilter: the packet came the wrong way
			add(func(*Packet) Tri { return No })
		case "--transparent": // of socket: a connection that exists
			add(func(*Packet) Tri { return No })
		case "-g":
			x.Act, x.Target = Goto, next()
		case "-j":
			switch v := next(); v {
			case "ACCEPT":
				x.Act = Accept
			case "DROP", "REJECT":
				x.Act = Drop
			case "RETURN":
				x.Act = Return
			case "LOG", "NFLOG", "ULOG", "MASQUERADE", "SNAT", "CT", "TCPMSS", "CONNMARK", "CHECKSUM", "TRACE", "NOTRACK", "SET", "DSCP", "TTL", "HL", "CLASSIFY", "AUDIT":
				x.Act = None
			case "DNAT", "REDIRECT":
				x.Act = DNAT
			case "MARK":
				x.Act = SetMark
			case "TARPIT", "TPROXY", "QUEUE", "NFQUEUE", "NETMAP":
				x.Act, odd = Odd, true
			default:
				x.Act, x.Target = Jump, v
			}
		case "--to-destination":
			v := next()
			if ap, err := netip.ParseAddrPort(v); err == nil {
				x.To, x.ToPort = ap.Addr(), int(ap.Port())
			} else if a, err := netip.ParseAddr(strings.Trim(v, "[]")); err == nil {
				x.To = a
			} else { // a range of addresses: the first one stands for all
				first, _, _ := strings.Cut(v, "-")
				if ap, err := netip.ParseAddrPort(first); err == nil {
					x.To, x.ToPort = ap.Addr(), int(ap.Port())
				} else {
					x.Act, odd = Odd, true
				}
			}
		case "--to-ports":
			x.ToPort, _ = strconv.Atoi(next())
		case "--set-xmark", "--set-mark", "--or-mark", "--and-mark", "--xor-mark":
			v, m, masked := strings.Cut(next(), "/")
			n, _ := strconv.ParseUint(v, 0, 32)
			x.Mark, x.Mask = uint32(n), 0xffffffff
			if masked {
				n, _ = strconv.ParseUint(m, 0, 32)
				x.Mask = uint32(n)
			}
		case "--comment", "--name", "--reject-with", "--mask", "--seconds", "--hitcount", "--limit-burst", "--connlimit-mask", "--nfmask", "--ctmask", "--zone", "--helper", "--set-mss", "--set-dscp", "--add-set", "--del-set":
			next()
		case "--rsource", "--rdest", "--rttl", "--reap", "--connlimit-saddr", "--connlimit-daddr", "--random", "--random-fully", "--persistent", "--nowildcard", "--loose", "--validmark", "--accept-local", "--restore-mark", "--save-mark", "--clamp-mss-to-pmtu", "--exist", "--notrack":
			not = false
		default:
			if strings.HasPrefix(a, "--log-") || strings.HasPrefix(a, "--nflog-") || strings.HasPrefix(a, "--hashlimit-") {
				if !strings.HasSuffix(a, "-options") && !strings.HasSuffix(a, "-sequence") && !strings.HasSuffix(a, "-uid") {
					next()
				}
				not = false
			} else if strings.HasPrefix(a, "-") {
				odd = true
				add(unknown)
			}
		}
	}
	if odd {
		r.Unread++
	}
	return x
}
