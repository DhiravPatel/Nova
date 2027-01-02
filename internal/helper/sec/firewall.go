package sec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	firewallUnit  = "nova-firewall.service"
	ufwUnit       = "ufw.service"
	firewalldUnit = "firewalld.service"

	ufwProgram  = "/usr/sbin/ufw"
	firewallCmd = "/usr/bin/firewall-cmd"
)

// toolRule is a rule that NOVA has added in the tool that manages this
// server. Only these are ever removed there.
type toolRule struct {
	Tool  string       `json:"tool"`
	Zone  string       `json:"zone,omitempty"`
	Proto string       `json:"proto"`
	Port  int          `json:"port"`
	From  netip.Prefix `json:"from"` // the zero value is everyone
}

// stored is the file with everything that NOVA has to say.
type stored struct {
	Own  fw.Own     `json:"own"`
	Tool []toolRule `json:"tool"`
}

func (h *helper) stateFile() string { return filepath.Join(h.dir, "state.json") }
func (h *helper) rulesFile() string { return filepath.Join(h.dir, "rules.nft") }

func (h *helper) stored() (s stored, err error) {
	b, err := os.ReadFile(h.stateFile())
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err == nil {
		err = s.Own.Check()
	}
	if err != nil {
		return s, fault.New(500, "SEC-STATE-DAMAGED", "The file with NOVA's own firewall rules is damaged.", "The rules in the kernel stay as they are. Look at the details.").WithDetail(h.stateFile() + ": " + err.Error())
	}
	return s, nil
}

// world is everything that the decision about a change rests on.
type world struct {
	rules   *fw.Rules
	links   []fw.Link
	entries []ports.Entry
	ssh     []int
	peers   []netip.Addr
	stored  stored
	now     time.Time
}

func own(family, table string) bool {
	return family == "inet" && (table == fw.OwnTable || table == fw.BlockTable || table == secapi.IdentityTable)
}

// all are the rules as they are, foreign the same without NOVA's own table.
func (w *world) all() *fw.Examiner { return &fw.Examiner{Rules: w.rules, Links: w.links, Now: w.now} }
func (w *world) foreign() *fw.Examiner {
	return &fw.Examiner{Rules: w.rules.Without(own), Links: w.links, Now: w.now}
}

// rules reads what the kernel does, whichever tool wrote it.
func (h *helper) rules(ctx context.Context) (*fw.Rules, error) {
	r := &fw.Rules{}
	bad := func(out string, err error) error {
		return fault.New(500, "SEC-RULES-UNREADABLE", "The rules of the firewall could not be read.", "Nothing was changed. Look at the details.").WithDetail(said(out, err))
	}
	// Tables that belong to iptables: nft shows only parts of them.
	type key struct{ family, table string }
	done := map[key]bool{{"inet", fw.BlockTable}: true, {"inet", secapi.IdentityTable}: true}
	for _, f := range []struct{ family, name, names string }{{"ip", "iptables", "/proc/net/ip_tables_names"}, {"ip6", "ip6tables", "/proc/net/ip6_tables_names"}} {
		p := h.program("/usr/sbin/"+f.name+"-save", "/sbin/"+f.name+"-save")
		if p == "" {
			continue
		}
		out, err := h.run(ctx, "", p)
		if err != nil { // the old kind needs a right that the helper does not have
			if out, err = h.big(ctx, p); err != nil {
				return nil, bad(out, err)
			}
		}
		for _, t := range r.Saved(f.family, out) {
			done[key{f.family, t}] = true
		}
		// Both kinds can be in use at the same time.
		if b, _ := h.read(f.names); len(strings.TrimSpace(string(b))) > 0 && strings.Contains(out, "nf_tables") {
			if p := h.program("/usr/sbin/"+f.name+"-legacy-save", "/sbin/"+f.name+"-legacy-save"); p != "" {
				out, err := h.big(ctx, p)
				if err != nil {
					return nil, bad(out, err)
				}
				older := &fw.Rules{}
				older.Saved(f.family, out)
				r.Join(older)
			}
		}
	}
	nft := h.nft()
	if nft == "" {
		return r, nil
	}
	out, err := h.run(ctx, "", nft, "-j", "list", "tables")
	if err != nil {
		return nil, bad(out, err)
	}
	var l struct {
		Nftables []struct {
			Table *struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		return nil, bad("", err)
	}
	for _, x := range l.Nftables {
		if x.Table == nil || done[key{x.Table.Family, x.Table.Name}] || !slices.Contains([]string{"ip", "ip6", "inet"}, x.Table.Family) {
			continue
		}
		out, err := h.run(ctx, "", nft, "-j", "list", "table", x.Table.Family, x.Table.Name)
		if err != nil {
			return nil, bad(out, err)
		}
		if err := r.Ruleset([]byte(out), nil); err != nil {
			return nil, bad("", err)
		}
	}
	return r, nil
}

func (h *helper) look(ctx context.Context) (*world, error) {
	w := &world{now: h.now()}
	var err error
	if w.stored, err = h.stored(); err != nil {
		return nil, err
	}
	if w.rules, err = h.rules(ctx); err != nil {
		return nil, err
	}
	if w.links, err = h.links(); err != nil {
		return nil, err
	}
	if w.entries, err = h.listeners(); err != nil {
		return nil, err
	}
	w.ssh = []int{}
	for _, e := range w.entries {
		k := ports.KindOf(e.Program, e.Port)
		if (k.ID == "ssh" || slices.Contains([]string{"ssh", "sshd", "ssh.socket", "sshd.socket", "ssh.service", "sshd.service"}, e.Unit.Name)) && !slices.Contains(w.ssh, e.Port) && !e.Around {
			w.ssh = append(w.ssh, e.Port)
		}
	}
	w.peers, err = h.peers(w.ssh)
	return w, err
}

// listens gives the addresses of a program for the calculation.
func listens(e ports.Entry) (out []netip.Addr) {
	for _, s := range e.Addresses {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a.Unmap())
			if a == netip.IPv6Unspecified() && !e.Only6 {
				out = append(out, netip.IPv4Unspecified())
			}
		}
	}
	return out
}

// at are the addresses at which a door answers; nil: all.
func (w *world) at(proto string, port int) (out []netip.Addr) {
	if proto != "tcp" {
		return nil
	}
	for _, e := range w.entries {
		if e.Port == port {
			out = append(out, listens(e)...)
		}
	}
	return out
}

func (w *world) doors() []secapi.Door {
	out := []secapi.Door{}
	all, before := w.all(), w.foreign()
	find := func(proto string, port int) int {
		return slices.IndexFunc(out, func(d secapi.Door) bool { return d.Proto == proto && d.Port == port })
	}
	for _, e := range w.entries {
		if i := find("tcp", e.Port); i >= 0 { // a second program at another address
			for _, a := range listens(e) {
				if !slices.Contains(out[i].Addresses, a) {
					out[i].Addresses = append(out[i].Addresses, a)
				}
			}
			continue
		}
		d := secapi.Door{Proto: "tcp", Port: e.Port, Program: e.Program, Unit: e.Unit.Name, Account: e.Account, Addresses: listens(e), Listens: true, Container: e.Program == "docker-proxy"}
		if d.Program == "" && len(e.Maybe) > 0 {
			d.Program = strings.Join(e.Maybe, ", ")
		}
		out = append(out, d)
	}
	for _, f := range w.rules.Forwarded() {
		if i := find(f.Proto, f.Port); i >= 0 {
			out[i].Container = true
			continue
		}
		d := secapi.Door{Proto: f.Proto, Port: f.Port, Addresses: []netip.Addr{netip.IPv4Unspecified()}, Container: true, Listens: true}
		if f.At.IsValid() {
			d.Addresses = []netip.Addr{f.At}
		}
		out = append(out, d)
	}
	for _, x := range w.stored.Own.Doors {
		i := find(x.Proto, x.Port)
		if i < 0 {
			out = append(out, secapi.Door{Proto: x.Proto, Port: x.Port, Addresses: []netip.Addr{}})
			i = len(out) - 1
		}
		out[i].Wish = &x
	}
	for i := range out {
		d := &out[i]
		if d.Inside = len(d.Addresses) > 0 && !slices.ContainsFunc(d.Addresses, func(a netip.Addr) bool { return !a.IsLoopback() }); d.Inside {
			d.Reach = fw.Reach{Who: fw.Nobody, From: []netip.Prefix{}, Except: []netip.Prefix{}}
			d.Before = d.Reach
			continue
		}
		d.Reach = all.Door(d.Proto, d.Port, d.Addresses)
		d.Before = before.Door(d.Proto, d.Port, d.Addresses)
	}
	slices.SortFunc(out, func(a, b secapi.Door) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Proto, b.Proto)
	})
	return out
}

// spare is a door that no rule names.
func (w *world) spare() int {
	for p := 47; ; p++ {
		named := slices.ContainsFunc(w.entries, func(e ports.Entry) bool { return e.Port == p }) ||
			slices.ContainsFunc(w.rules.Chains, func(c *fw.Chain) bool {
				return slices.ContainsFunc(c.Rules, func(r fw.Rule) bool { return slices.Contains(r.Doors, p) })
			})
		if !named || p > 900 {
			return p
		}
	}
}

// manager finds out by the effect who closes doors here. A tool whose rules
// close nothing in general, such as one that blocks single addresses, does
// not manage the firewall.
func (w *world) manager() (kind, name string) {
	r := w.rules
	switch {
	case r.Has("inet", "firewalld") || r.HasChain("INPUT_direct") && r.HasChain("INPUT_ZONES"):
		return secapi.ByFirewalld, "firewalld"
	case r.HasChain("ufw-user-input"):
		return secapi.ByUfw, "ufw"
	}
	if w.foreign().Door("tcp", w.spare(), nil).Who != fw.Everyone && len(r.Without(own).Closes()) > 0 {
		switch {
		case r.HasChain("LOCALINPUT"):
			name = "csf"
		case r.HasChain("net-fw") || r.HasChain("net2fw"):
			name = "Shorewall"
		}
		return secapi.ByRules, name
	}
	if r.Has("inet", fw.OwnTable) {
		return secapi.ByNova, ""
	}
	return secapi.ByNobody, ""
}

func (h *helper) firewall(c *ops.Call, _ struct{}) (out secapi.Firewall, err error) {
	w, err := h.look(c)
	if err != nil {
		return out, err
	}
	out.Manager, out.Name = w.manager()
	out.Usable, out.Own, out.Unread, out.Cut = h.nft() != "", w.stored.Own, w.rules.Unread, w.rules.Cut
	if out.Own.Doors == nil {
		out.Own.Doors = []fw.Door{}
	}
	out.Loaded = !w.missing()
	out.Doors, out.SSH, out.Peers, out.Cards = w.doors(), w.ssh, w.peers, w.links
	out.Rest = w.all().Door("tcp", w.spare(), nil)
	return out, nil
}

// missing: somebody has emptied the tables, for example by starting
// nftables.service again.
func (w *world) missing() bool {
	o := w.stored.Own
	return (o.Basis || len(o.Doors) > 0) && !w.rules.Has("inet", fw.OwnTable)
}

// next calculates NOVA's rules after a change.
func (w *world) next(in secapi.Change, person string) (fw.Own, error) {
	o := fw.Own{Basis: w.stored.Own.Basis, Doors: slices.Clone(w.stored.Own.Doors)}
	if in.Whole != nil {
		if in.Basis != nil || len(in.Set) > 0 || len(in.Forget) > 0 {
			return o, fault.Invalid("whole", "Choose either an earlier state or single changes.")
		}
		o = fw.Own{Basis: in.Whole.Basis, Doors: slices.Clone(in.Whole.Doors)}
	}
	if in.Basis != nil {
		o.Basis = *in.Basis
	}
	before := w.all()
	for _, d := range in.Set {
		if d.Proto != "tcp" && d.Proto != "udp" || d.Port < 1 || d.Port > 65535 {
			return o, fault.Invalid("door", "Choose a door from 1 to 65535.")
		}
		i := slices.IndexFunc(o.Doors, func(x fw.Door) bool { return x.Proto == d.Proto && x.Port == d.Port })
		if d.Until != nil {
			if !d.Until.After(w.now.Add(time.Minute)) || d.Until.After(w.now.Add(366*24*time.Hour)) {
				return o, fault.Invalid("until", "Choose a time from now to one year.")
			}
			end := d.Until.UTC().Truncate(time.Second)
			d.Until = &end
			if i >= 0 {
				// A door that is open for a time and gets more of it goes back to
				// what counted before both, never to the first exception.
				then := o.Doors[i].Now(w.now)
				if t := o.Doors[i].Then; t != nil {
					then = *t
				}
				d.Then = &then
			} else {
				was := before.Door(d.Proto, d.Port, w.at(d.Proto, d.Port))
				d.Then = &fw.Who{Who: was.Who, From: was.From}
				if was.Who == fw.Unsure || was.Who == fw.List && len(was.From) == 0 {
					d.Then.Who = fw.Nobody
				}
			}
		} else {
			d.Then = nil
		}
		if d.From == nil {
			d.From = []netip.Prefix{}
		}
		d.By, d.At = person, w.now.UTC()
		if i >= 0 {
			o.Doors[i] = d
		} else {
			o.Doors = append(o.Doors, d)
		}
	}
	for _, k := range in.Forget {
		o.Doors = slices.DeleteFunc(o.Doors, func(d fw.Door) bool { return d.Proto == k.Proto && d.Port == k.Port })
	}
	if o.Doors == nil {
		o.Doors = []fw.Door{}
	}
	if err := o.Check(); err != nil {
		return o, fault.Invalid("who", "Choose everyone, private networks, a list of at most "+strconv.Itoa(fw.MostFrom)+" networks, or nobody.").WithDetail(err.Error())
	}
	return o, nil
}

// needed are the sources that have to get past the tool that manages this
// server so that a wish comes true, now and after its end.
func (w *world) needed(d fw.Door) (everyone bool, nets []netip.Prefix) {
	l := []fw.Who{d.Now(w.now)}
	if d.Until != nil && d.Then != nil && w.now.Before(*d.Until) {
		l = append(l, *d.Then)
	}
	for _, x := range l {
		everyone = everyone || x.Who == fw.Everyone
		if x.Who == fw.Private {
			for _, n := range fw.PrivateNets {
				if w.has(n) {
					nets = append(nets, n)
				}
			}
		}
		nets = append(nets, x.From...)
	}
	return everyone, nets
}

// has tells whether a private network can lead to this server. The three
// usual ones may come through a router; the others need an address in them.
// Neighbours without any configured address are left to NOVA's own table.
func (w *world) has(n netip.Prefix) bool {
	if n.Addr().Is4() && n.Addr().IsPrivate() {
		return true
	}
	return !n.Addr().IsLinkLocalUnicast() && slices.ContainsFunc(w.links, func(l fw.Link) bool {
		return !l.Inner() && slices.ContainsFunc(l.Nets, func(o netip.Prefix) bool { return n.Contains(o.Addr()) })
	})
}

// taken looks for a rule of a person in ufw for the same door and source. ufw
// would replace it instead of adding NOVA's, and foreign rules are not touched.
func (h *helper) taken(t toolRule) (bool, error) {
	for _, f := range []string{"/etc/ufw/user.rules", "/etc/ufw/user6.rules"} {
		b, err := h.read(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		for l := range strings.Lines(string(b)) {
			// ### tuple ### deny tcp 9999 0.0.0.0/0 any 0.0.0.0/0 in
			w := strings.Fields(strings.TrimPrefix(l, "### tuple ###"))
			if !strings.HasPrefix(l, "### tuple ###") || len(w) < 7 || strings.HasPrefix(w[0], "allow") && !strings.Contains(w[0], "_") || w[0] == "route:allow" || w[1] != t.Proto && w[1] != "any" || w[2] != strconv.Itoa(t.Port) {
				continue
			}
			if src, ok := netip.ParsePrefix(w[5]); ok == nil && (src.Bits() == 0 && !t.From.IsValid() || src == t.From) {
				return true, nil
			}
			if a, err := netip.ParseAddr(w[5]); err == nil && t.From.IsSingleIP() && t.From.Addr() == a {
				return true, nil
			}
		}
	}
	return false, nil
}

// toolRules are the rules that the tool needs besides, and whether a rule is
// missing that NOVA cannot add because it does not know the tool.
func (w *world) toolRules(next fw.Own, zone string) (out []toolRule, blocked []secapi.DoorKey) {
	kind, _ := w.manager()
	outer := w.foreign()
	for _, d := range next.Doors {
		had := func(n netip.Prefix) bool {
			return slices.ContainsFunc(w.stored.Tool, func(t toolRule) bool {
				return t.Proto == d.Proto && t.Port == d.Port && t.From == n && t.Tool == kind
			})
		}
		add := func(n netip.Prefix) {
			if kind != secapi.ByUfw && kind != secapi.ByFirewalld {
				if k := (secapi.DoorKey{Proto: d.Proto, Port: d.Port}); !slices.Contains(blocked, k) {
					blocked = append(blocked, k)
				}
				return
			}
			t := toolRule{Tool: kind, Zone: zone, Proto: d.Proto, Port: d.Port, From: n}
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
		listen := w.at(d.Proto, d.Port)
		everyone, nets := w.needed(d)
		if everyone {
			r := outer.Door(d.Proto, d.Port, listen)
			if had(netip.Prefix{}) || r.V4 == "closed" || r.V6 == "closed" {
				add(netip.Prefix{})
				continue
			}
			if r.Who == fw.Everyone {
				continue
			}
		}
		for _, n := range nets {
			if t, way := outer.Of(n, d.Proto, d.Port, listen); had(n) || way && t == fw.No {
				add(n)
			}
		}
	}
	return out, blocked
}

// lost finds own addresses that get in now and would not afterwards.
func (w *world) lost(next fw.Own, mine []netip.Addr, web []int) []secapi.Lost {
	out := []secapi.Lost{}
	now := w.all()
	look := func(l []netip.Addr, doors []int) {
		for _, a := range l {
			if a = a.Unmap(); !a.IsValid() || a.IsLoopback() {
				continue
			}
			for _, p := range doors {
				if now.From(a, "tcp", p, w.at("tcp", p)) != fw.No && !next.Lets(a, "tcp", p, w.now) {
					out = append(out, secapi.Lost{Address: a, Port: p})
				}
			}
		}
	}
	look(w.peers, w.ssh)
	look(mine, web)
	// The end of a door for a time comes without anybody watching.
	for _, d := range next.Doors {
		if d.Until == nil || d.Then == nil || d.Proto != "tcp" {
			continue
		}
		later := *d.Until
		for _, a := range append(slices.Clone(w.peers), mine...) {
			isSSH, isWeb := slices.Contains(w.ssh, d.Port) && slices.Contains(w.peers, a), slices.Contains(web, d.Port) && slices.Contains(mine, a)
			x := secapi.Lost{Address: a.Unmap(), Port: d.Port}
			if (isSSH || isWeb) && !a.IsLoopback() && !next.Lets(a, "tcp", d.Port, later) && !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	return out
}

func (w *world) plan(in secapi.Change, next fw.Own, tool []toolRule, blocked []secapi.DoorKey) secapi.Plan {
	p := secapi.Plan{Lost: w.lost(next, in.Mine, in.Web), Blocked: blocked, Closes: []secapi.DoorKey{}, Opens: []secapi.DoorKey{}, Before: w.stored.Own, After: next}
	if p.Blocked == nil {
		p.Blocked = []secapi.DoorKey{}
	}
	if p.Before.Doors == nil {
		p.Before.Doors = []fw.Door{}
	}
	if len(tool) > 0 {
		p.Tool = tool[0].Tool
	}
	stranger4, stranger6 := netip.MustParseAddr("198.18.0.1"), netip.MustParseAddr("2001:2::1")
	for _, d := range w.doors() {
		if d.Inside {
			continue
		}
		k := secapi.DoorKey{Proto: d.Proto, Port: d.Port}
		lets := next.Lets(stranger4, d.Proto, d.Port, w.now) || next.Lets(stranger6, d.Proto, d.Port, w.now)
		added := slices.ContainsFunc(tool, func(t toolRule) bool { return t.Proto == d.Proto && t.Port == d.Port && !t.From.IsValid() })
		after := lets && (d.Before.Who == fw.Everyone || added)
		switch {
		case d.Reach.Who == fw.Everyone && !after:
			p.Closes = append(p.Closes, k)
		case d.Reach.Who != fw.Everyone && after:
			p.Opens = append(p.Opens, k)
		}
	}
	return p
}

// prepare does everything except the change itself.
func (h *helper) prepare(ctx context.Context, in secapi.Change, person string) (w *world, next stored, p secapi.Plan, err error) {
	if len(in.Set) > fw.MostDoors || len(in.Forget) > fw.MostDoors || len(in.Mine) > 50 || len(in.Web) > 10 {
		return nil, next, p, fault.Invalid("doors", "These are too many doors at once.")
	}
	if h.nft() == "" {
		return nil, next, p, errNoNft()
	}
	if w, err = h.look(ctx); err != nil {
		return nil, next, p, err
	}
	if next.Own, err = w.next(in, person); err != nil {
		return nil, next, p, err
	}
	zone := ""
	if kind, _ := w.manager(); kind == secapi.ByFirewalld {
		if zone, err = h.zone(ctx, w); err != nil {
			return nil, next, p, err
		}
	}
	var blocked []secapi.DoorKey
	next.Tool, blocked = w.toolRules(next.Own, zone)
	for _, t := range next.Tool {
		if t.Tool != secapi.ByUfw || slices.Contains(w.stored.Tool, t) {
			continue
		}
		if there, err := h.taken(t); err != nil {
			return nil, next, p, err
		} else if there {
			return nil, next, p, stillClosed(t.Port)
		}
	}
	return w, next, w.plan(in, next.Own, next.Tool, blocked), nil
}

func stillClosed(port int) error {
	return fault.New(409, "SEC-STILL-CLOSED", fmt.Sprintf("Another rule keeps door %d closed.", port), "Nothing of it was changed. Look for the rule in the tool that wrote it.").With("port", port)
}

func errNoNft() error {
	return fault.New(409, "SEC-NO-NFT", "This server has no program to write rules for its firewall.", "Install the package “nftables”, then try again.").With("package", "nftables")
}

func (h *helper) firewallPlan(c *ops.Call, in secapi.Change) (secapi.Plan, error) {
	_, _, p, err := h.prepare(c, in, c.Claims.Person)
	return p, err
}

func (h *helper) zone(ctx context.Context, w *world) (string, error) {
	for _, l := range w.links {
		if l.Outer && !l.Inner() {
			if out, err := h.big(ctx, firewallCmd, "--get-zone-of-interface="+l.Name); err == nil && validZone(strings.TrimSpace(out)) {
				return strings.TrimSpace(out), nil
			}
		}
	}
	out, err := h.big(ctx, firewallCmd, "--get-default-zone")
	if z := strings.TrimSpace(out); err == nil && validZone(z) {
		return z, nil
	}
	return "", fault.New(500, "SEC-TOOL-FAILED", "firewalld did not say which zone this server uses.", "Nothing was changed.").WithDetail(said(out, err))
}

func validZone(s string) bool {
	return s != "" && len(s) < 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == "" && s[0] != '-'
}

// command is how a tool adds or removes one of NOVA's rules.
func (t toolRule) command(add bool) [][]string {
	if t.Tool == secapi.ByUfw {
		from := "any"
		if t.From.IsValid() {
			from = t.From.String()
		}
		a := []string{ufwProgram}
		if !add {
			a = append(a, "delete")
		}
		a = append(a, "allow", "proto", t.Proto, "from", from, "to", "any", "port", strconv.Itoa(t.Port))
		if add {
			a = append(a, "comment", "NOVA")
		}
		return [][]string{a}
	}
	rule := "rule "
	if t.From.IsValid() {
		family := "ipv4"
		if t.From.Addr().Is6() {
			family = "ipv6"
		}
		rule += fmt.Sprintf(`family="%s" source address="%s" `, family, t.From)
	}
	rule += fmt.Sprintf(`port port="%d" protocol="%s" accept`, t.Port, t.Proto)
	option := "--add-rich-rule="
	if !add {
		option = "--remove-rich-rule="
	}
	return [][]string{{firewallCmd, "--permanent", "--zone=" + t.Zone, option + rule}, {firewallCmd, "--zone=" + t.Zone, option + rule}}
}

func (h *helper) tool(ctx context.Context, t toolRule, add bool) error {
	for _, a := range t.command(add) {
		if out, err := h.big(ctx, a...); err != nil {
			return fault.New(500, "SEC-TOOL-FAILED", t.Tool+" did not accept the rule.", "The earlier rules are back. Look at the details.").WithDetail(said(out, err))
		}
	}
	return nil
}

// steps are the way back: the files as they are now, then the units that load
// them.
func (h *helper) steps(ctx context.Context, before, next stored) ([]safety.Step, error) {
	files, units := []string{h.stateFile(), h.rulesFile()}, []string{firewallUnit}
	if !slices.Equal(before.Tool, next.Tool) {
		for _, t := range append(slices.Clone(before.Tool), next.Tool...) {
			switch {
			case t.Tool == secapi.ByUfw && !slices.Contains(units, ufwUnit):
				files = append(files, h.path("/etc/ufw/user.rules"), h.path("/etc/ufw/user6.rules"))
				units = append(units, ufwUnit)
				// Its start does nothing if the rules are already there, so the
				// return needs a unit that systemd takes for running.
				if err := h.load(ctx, ufwUnit); err != nil {
					return nil, err
				}
			case t.Tool == secapi.ByFirewalld:
				if f := h.path("/etc/firewalld/zones/" + t.Zone + ".xml"); !slices.Contains(files, f) {
					files = append(files, f)
				}
				if !slices.Contains(units, firewalldUnit) {
					units = append(units, firewalldUnit)
				}
			}
		}
	}
	var out []safety.Step
	for _, f := range files {
		s, err := h.keep.Keep(f)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	// The tools first: NOVA's own table only makes doors narrower.
	slices.Reverse(units)
	for _, u := range units {
		out = append(out, safety.Again(u))
	}
	return out, nil
}

// write brings NOVA's table to the disk and into the kernel, through the same
// unit that loads it when the server starts.
func (h *helper) write(ctx context.Context, s stored, cards []string) error {
	text, err := s.Own.Text(cards)
	if err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := place(h.stateFile(), b, 0o600); err != nil {
		return err
	}
	if err := place(h.rulesFile(), []byte(text), 0o600); err != nil {
		return err
	}
	return h.again(ctx, firewallUnit)
}

// folder makes sure that the folder and an empty table exist, so that the way
// back always has a file to load.
func (h *helper) folder() error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(h.rulesFile()); errors.Is(err, fs.ErrNotExist) {
		text, err := (fw.Own{}).Text(nil)
		if err != nil {
			return err
		}
		return place(h.rulesFile(), []byte(text), 0o600)
	}
	return nil
}

// try has nft examine the rules without loading them.
func (h *helper) try(ctx context.Context, o fw.Own, cards []string) error {
	text, err := o.Text(cards)
	if err != nil {
		return err
	}
	if out, err := h.run(ctx, text, h.nft(), "-c", "-f", "-"); err != nil {
		return fault.New(409, "SEC-RULES-REFUSED", "The kernel of this server refuses these rules.", "Nothing was changed. Look at the details.").WithDetail(said(out, err))
	}
	return nil
}

func names(l []fw.Link) (out []string) {
	for _, x := range l {
		out = append(out, x.Name)
	}
	return out
}

func (h *helper) firewallSet(c *ops.Call, in secapi.Change) (out secapi.Waiting, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if in.Minutes < 1 || in.Minutes > 10 {
		return out, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	w, next, p, err := h.prepare(c, in, c.Claims.Person)
	if err != nil {
		return out, err
	}
	switch {
	case len(p.Lost) > 0:
		return out, fault.Spec("SEC-02-E1").With("lost", p.Lost)
	case len(p.Blocked) > 0:
		return out, fault.Spec("SEC-02-E2").With("blocked", p.Blocked)
	}
	cards := names(w.links)
	if err := h.try(c, next.Own, cards); err != nil {
		return out, err
	}
	if err := h.folder(); err != nil {
		return out, err
	}
	steps, err := h.steps(c, w.stored, next)
	if err != nil {
		return out, err
	}
	x, err := h.keep.Begin(c, safety.Change{What: secapi.WhatFirewall, Object: "firewall", Person: c.Claims.Person, After: time.Duration(in.Minutes) * time.Minute, Steps: steps})
	if err != nil {
		return out, err
	}
	// From here on the connection of the caller may be the one that breaks.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 90*time.Second)
	defer cancel()
	if err := h.carry(ctx, w.stored, next, in, cards); err != nil {
		if _, back := h.keep.Return(ctx, x.ID, "", "failed"); back != nil {
			return out, fault.New(500, "SEC-RETURN-BROKEN", "The new rules failed, and the earlier ones could not be restored completely.", "Do not close your present connections. Open the provider's console.").WithDetail(errors.Join(err, back).Error())
		}
		return out, err
	}
	if x, err = h.keep.Took(x.ID); err != nil {
		return out, err
	}
	c.Log.Info("firewall changed", "person", c.Claims.Person, "basis", next.Own.Basis, "doors", len(next.Own.Doors), "change", x.ID)
	return secapi.Waiting{ID: x.ID, Until: x.Until, Plan: p}, nil
}

// carry makes the change and looks whether it has the wished effect.
func (h *helper) carry(ctx context.Context, before, next stored, in secapi.Change, cards []string) error {
	// Narrower first: no door is wide open between two steps.
	if err := h.write(ctx, next, cards); err != nil {
		return fault.New(500, "SEC-NOT-LOADED", "The new rules could not be loaded.", "The earlier rules are back. Look at the details.").WithDetail(err.Error())
	}
	for _, t := range next.Tool {
		if !slices.Contains(before.Tool, t) {
			if err := h.tool(ctx, t, true); err != nil {
				return err
			}
		}
	}
	for _, t := range before.Tool {
		if !slices.Contains(next.Tool, t) {
			if err := h.tool(ctx, t, false); err != nil {
				return err
			}
		}
	}
	w, err := h.look(ctx)
	if err != nil {
		return err
	}
	if w.missing() {
		return fault.New(500, "SEC-NOT-LOADED", "The new rules could not be loaded.", "The earlier rules are back.")
	}
	for _, d := range in.Set {
		r := w.all().Door(d.Proto, d.Port, w.at(d.Proto, d.Port))
		switch {
		case d.Who != fw.Everyone && (r.V4 == "open" || r.V6 == "open"):
			return fault.New(500, "SEC-STILL-OPEN", fmt.Sprintf("Door %d would still be open to everyone.", d.Port), "The earlier rules are back.")
		case d.Who == fw.Everyone && (r.V4 == "closed" || r.V6 == "closed"):
			return stillClosed(d.Port)
		}
		_, nets := w.needed(fw.Door{Who: d.Who, From: d.From})
		for _, n := range nets {
			if t, way := w.all().Of(n, d.Proto, d.Port, w.at(d.Proto, d.Port)); way && t == fw.No {
				return stillClosed(d.Port)
			}
		}
	}
	return nil
}

// firewallTidy takes away doors whose time is over and loads the table again
// if somebody has emptied the kernel's tables. It takes no value, and it only
// restores what a person has confirmed before.
func (h *helper) firewallTidy(c *ops.Call, _ struct{}) (out secapi.Tidied, err error) {
	out.Ended = []secapi.DoorKey{}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.stored()
	if err != nil || !s.Own.Basis && len(s.Own.Doors) == 0 || h.nft() == "" {
		return out, err
	}
	l, err := h.keep.List()
	if slices.ContainsFunc(l, func(x safety.Change) bool { return x.State == safety.Waiting }) || err != nil && len(l) == 0 {
		return out, nil // the state is open until somebody decides
	}
	w, err := h.look(c)
	if err != nil {
		return out, err
	}
	next := stored{Own: fw.Own{Basis: s.Own.Basis, Doors: slices.Clone(s.Own.Doors)}}
	for i, d := range next.Own.Doors {
		if d.Until != nil && !w.now.Before(*d.Until) {
			next.Own.Doors[i].Who, next.Own.Doors[i].From, next.Own.Doors[i].Until, next.Own.Doors[i].Then = d.Then.Who, d.Then.From, nil, nil
			out.Ended = append(out.Ended, secapi.DoorKey{Proto: d.Proto, Port: d.Port})
		}
	}
	out.Loaded = w.missing()
	if len(out.Ended) == 0 && !out.Loaded {
		return out, nil
	}
	// Only rules of ended doors go; nothing is added in another tool.
	for _, t := range s.Tool {
		keep := !slices.Contains(out.Ended, secapi.DoorKey{Proto: t.Proto, Port: t.Port})
		for _, d := range next.Own.Doors {
			if d.Proto == t.Proto && d.Port == t.Port && !keep {
				all, nets := w.needed(d)
				keep = all && !t.From.IsValid() || slices.Contains(nets, t.From)
			}
		}
		if keep {
			next.Tool = append(next.Tool, t)
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 60*time.Second)
	defer cancel()
	if err := h.write(ctx, next, names(w.links)); err != nil {
		return out, err
	}
	for _, t := range s.Tool {
		if !slices.Contains(next.Tool, t) {
			if err := h.tool(ctx, t, false); err != nil {
				return out, err
			}
		}
	}
	c.Log.Info("firewall tidied", "ended", len(out.Ended), "loaded", out.Loaded)
	return out, nil
}
