package sec

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	mostBlocked  = 50_000
	longestBlock = 30 * 24 * 3600
	slowRate     = 20 // new connections a minute for all strangers together
)

// The table lies in front of everything else. Its sets are looked up in one
// step, however many entries they have, and entries end by themselves, also
// if NOVA is gone.
const blockTable = `table inet nova_block {
	set v4 { type ipv4_addr; flags timeout; size 65536; }
	set v6 { type ipv6_addr; flags timeout; size 65536; }
	set slow { type inet_service; flags timeout; }
	set known4 { type ipv4_addr; flags interval; }
	set known6 { type ipv6_addr; flags interval; }
	chain block {
		type filter hook prerouting priority -160; policy accept;
		iifname "lo" accept
		ip saddr @v4 drop
		ip6 saddr & ffff:ffff:ffff:ffff:: @v6 drop
		tcp dport @slow ct state new ip saddr != @known4 limit rate over 20/minute burst 20 packets drop
		tcp dport @slow ct state new ip6 saddr != @known6 limit rate over 20/minute burst 20 packets drop
	}
}
`

// unit is what is blocked: one address, or the /64 that one household has
// with the newer family.
func blockUnit(n netip.Prefix) (netip.Prefix, bool) {
	a := n.Addr()
	if !n.IsValid() || a.Is4In6() || a.Zone() != "" || !a.IsGlobalUnicast() {
		return n, false
	}
	if a.Is4() {
		return n, n.Bits() == 32
	}
	return n, n.Bits() == 64 && n == n.Masked()
}

func overlaps(l []netip.Prefix, n netip.Prefix) bool {
	return slices.ContainsFunc(l, func(o netip.Prefix) bool { return o.IsValid() && o.Overlaps(n) })
}

// kept are the networks that are never blocked, whatever Core says.
func (h *helper) kept(never []netip.Prefix) ([]netip.Prefix, error) {
	out := append(slices.Clone(fw.PrivateNets), never...)
	l, err := h.links()
	if err != nil {
		return nil, err
	}
	for _, x := range l {
		for _, n := range x.Nets {
			a := n.Addr().Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	e, err := h.listeners()
	if err != nil {
		return nil, err
	}
	var doors []int
	for _, x := range e {
		if x.Program == "sshd" || strings.HasPrefix(x.Unit.Name, "ssh") {
			doors = append(doors, x.Port)
		}
	}
	p, err := h.peers(doors)
	if err != nil {
		return nil, err
	}
	// An open connection may be of somebody who is still guessing. Only who
	// has come in counts, and those are the ones with a session.
	in, err := h.signedIn()
	if err != nil {
		return nil, err
	}
	for _, a := range p {
		if slices.Contains(in, a) {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return out, nil
}

func (h *helper) block(c *ops.Call, in secapi.Block) (out secapi.Blocks, err error) {
	out.Left, out.Doormen = []netip.Prefix{}, []secapi.Doorman{}
	if len(in.Add) > mostBlocked || len(in.Release) > mostBlocked || len(in.Never) > 1000 || len(in.Known) > 1000 || len(in.Slow) > 10 || in.For < 0 || in.For > 24*3600 || len(in.Slow) > 0 && in.For == 0 {
		return out, fault.Invalid("add", "These are too many values at once.")
	}
	nft := h.nft()
	out.Doormen = h.doormen(c)
	if out.Usable = nft != ""; !out.Usable {
		return out, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	said0, err := h.run(c, "", nft, "-j", "-t", "list", "table", "inet", fw.BlockTable)
	out.Present = err == nil && strings.Contains(said0, `"known6"`)
	if !in.Whole && len(in.Add) == 0 && len(in.Release) == 0 && len(in.Slow) == 0 {
		out.Count, err = h.blocked(c, nft, out.Present)
		return out, err
	}
	never, err := h.kept(in.Never)
	if err != nil {
		return out, err
	}
	var b strings.Builder
	if in.Whole || !out.Present {
		b.WriteString("table inet nova_block { }\ndelete table inet nova_block\n" + blockTable)
	}
	set := func(a netip.Addr) string { return word(a.Is4(), "v4", "v6") }
	for _, n := range in.Release {
		u, ok := blockUnit(n)
		if !ok {
			return out, fault.Invalid("release", "This is not an address that can be blocked.")
		}
		// Adding first makes sure that the removal finds something.
		if !in.Whole {
			fmt.Fprintf(&b, "add element inet nova_block %s { %s timeout 60s }\ndelete element inet nova_block %s { %s }\n", set(u.Addr()), u.Addr(), set(u.Addr()), u.Addr())
		}
	}
	lists := map[bool][]string{}
	seen := map[netip.Prefix]bool{}
	for _, x := range in.Add {
		u, ok := blockUnit(x.Net)
		if !ok || x.Seconds < 1 || x.Seconds > longestBlock {
			return out, fault.Invalid("add", "Only single addresses of the internet can be blocked, for at most 30 days.")
		}
		if overlaps(never, u) {
			out.Left = append(out.Left, u)
			continue
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		four := u.Addr().Is4()
		lists[four] = append(lists[four], u.Addr().String()+" timeout "+strconv.Itoa(x.Seconds)+"s")
		if !in.Whole { // an entry that exists keeps its old end otherwise
			fmt.Fprintf(&b, "add element inet nova_block %s { %s timeout 60s }\ndelete element inet nova_block %s { %s }\n", set(u.Addr()), u.Addr(), set(u.Addr()), u.Addr())
		}
	}
	for four, l := range lists {
		for part := range slices.Chunk(l, 1000) {
			fmt.Fprintf(&b, "add element inet nova_block %s { %s }\n", word(four, "v4", "v6"), strings.Join(part, ", "))
		}
	}
	if len(in.Slow) > 0 {
		b.WriteString("flush set inet nova_block slow\nflush set inet nova_block known4\nflush set inet nova_block known6\n")
		for _, p := range in.Slow {
			if p < 1 || p > 65535 {
				return out, fault.Invalid("slow", "Choose a door from 1 to 65535.")
			}
			fmt.Fprintf(&b, "add element inet nova_block slow { %d timeout %ds }\n", p, in.For)
		}
		known := append(slices.Clone(never), in.Known...)
		slices.SortFunc(known, func(a, b netip.Prefix) int { return a.Bits() - b.Bits() })
		var done []netip.Prefix
		for _, n := range known {
			if !n.IsValid() || n.Bits() == 0 || n.Addr().Is4In6() || overlaps(done, n) {
				continue
			}
			done = append(done, n)
			fmt.Fprintf(&b, "add element inet nova_block known%s { %s }\n", word(n.Addr().Is4(), "4", "6"), n.Masked())
		}
	}
	if text, err := h.run(c, b.String(), nft, "-f", "-"); err != nil {
		return out, fault.New(500, "SEC-BLOCK-FAILED", "The kernel did not take over the list of blocked addresses.", "Look at the details.").WithDetail(said(text, err))
	}
	if len(in.Add)+len(in.Release) < 100 {
		for _, x := range in.Add {
			c.Log.Info("address blocked", "net", x.Net.String(), "seconds", x.Seconds, "person", c.Claims.Person)
		}
		for _, n := range in.Release {
			c.Log.Info("address released", "net", n.String(), "person", c.Claims.Person)
		}
	}
	out.Count, err = h.blocked(c, nft, true)
	return out, err
}

func (h *helper) blocked(ctx context.Context, nft string, present bool) (n int, err error) {
	if !present {
		return 0, nil
	}
	for _, s := range []string{"v4", "v6"} {
		out, err := h.run(ctx, "", nft, "-j", "list", "set", "inet", fw.BlockTable, s)
		if err != nil {
			return 0, fault.New(500, "SEC-BLOCK-FAILED", "The list of blocked addresses could not be read.", "Look at the details.").WithDetail(said(out, err))
		}
		var x struct {
			Nftables []struct {
				Set *struct {
					Elem []json.RawMessage `json:"elem"`
				} `json:"set"`
			} `json:"nftables"`
		}
		if err := json.Unmarshal([]byte(out), &x); err != nil {
			return 0, err
		}
		for _, y := range x.Nftables {
			if y.Set != nil {
				n += len(y.Set.Elem)
			}
		}
	}
	return n, nil
}

const fail2ban = "/usr/bin/fail2ban-client"

// doormen finds other tools that block attackers. Their lists are shown and
// never changed.
func (h *helper) doormen(ctx context.Context) []secapi.Doorman {
	out := []secapi.Doorman{}
	l, err := h.active(ctx, "fail2ban.service", "crowdsec.service", "sshguard.service", "denyhosts.service")
	if err != nil {
		return out
	}
	for _, u := range l {
		d := secapi.Doorman{Name: strings.TrimSuffix(u, ".service"), List: []netip.Addr{}}
		if d.Name == "fail2ban" && h.program(fail2ban) != "" {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if s, err := h.run(ctx, "", fail2ban, "banned"); err == nil {
				d.List = addresses(s)
			}
			cancel()
		}
		if p := h.program("/usr/bin/cscli"); d.Name == "crowdsec" && p != "" {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if s, err := h.run(ctx, "", p, "decisions", "list", "--output", "json"); err == nil {
				d.List = addresses(s)
			}
			cancel()
		}
		out = append(out, d)
	}
	return out
}

// addresses picks the addresses out of a list in any form.
func addresses(s string) []netip.Addr {
	out := []netip.Addr{}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" \t\n\r'\"[]{}(),", r) }) {
		if a, err := netip.ParseAddr(w); err == nil && len(out) < 5000 && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}
