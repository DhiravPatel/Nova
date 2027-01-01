package ins

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/sec"
	dns "github.com/nova-desktop/nova/internal/names"
)

// Results of a finding.
const (
	Fine  = "ok"
	Warns = "warning"
	Stops = "stops"
)

// Finding is one requirement, looked at before anything changes.
type Finding struct {
	ID      string       `json:"id"`
	State   string       `json:"state"`
	Problem *fault.Fault `json:"problem,omitempty"`
}

type Findings struct {
	Hosts    []string  `json:"hosts"`
	Origin   string    `json:"origin"`
	Passkeys bool      `json:"passkeys"` // possible at the new address
	People   []string  `json:"people"`   // without a passkey or an app
	Findings []Finding `json:"findings"`
	// Shield names a protective service whose networks are needed.
	Shield string `json:"shield,omitempty"`
	// Offers are web servers that NOVA could install or work with.
	Offers []string `json:"offers"`
}

func (f *Findings) add(id string, p *fault.Fault, state string) {
	if p == nil {
		state = Fine
	} else {
		p = p.WithStatus(409)
	}
	f.Findings = append(f.Findings, Finding{id, state, p})
}

const mostNets = 100

var (
	mailish  = regexp.MustCompile(`^[^\s@,?&%"]{1,64}@[^\s@,?&%"]{1,189}$`)
	hostish  = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	cardish  = regexp.MustCompile(`^[^\s/]{1,15}$`)
	nearNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7"}
)

// network reads an address or a network in its exact form.
func network(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, err
	}
	return p.Masked(), nil
}

func nets(l []string) []netip.Prefix {
	out := []netip.Prefix{}
	for _, s := range l {
		if p, err := network(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func within(l []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a) })
}

func tidyNets(field string, l []string) ([]string, error) {
	out := []string{}
	for _, s := range l {
		if strings.TrimSpace(s) == "" {
			continue
		}
		p, err := network(s)
		if err != nil {
			return nil, fault.Invalid(field, fmt.Sprintf("“%.60s” is not an address such as 203.0.113.7 or a network such as 203.0.113.0/24.", s))
		}
		if p.Bits() == 0 {
			return nil, fault.Invalid(field, "“"+p.String()+"” is the whole internet. Choose “anywhere” if you mean that.")
		}
		text := p.String()
		if p.IsSingleIP() {
			text = p.Addr().String()
		}
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	if len(out) > mostNets {
		return nil, fault.Invalid(field, fmt.Sprintf("Enter at most %d addresses.", mostNets))
	}
	return out, nil
}

// allowed are the networks that may connect; empty means everybody.
func (p *Plan) allowed() []string {
	switch {
	case p.Mode == private:
		// The card decides, and the part itself refuses every public address.
		if p.Who == "list" {
			return p.Allow
		}
		return nil
	case p.Who == "list":
		return p.Allow
	case p.Who == private:
		return nearNets
	}
	return nil
}

// tidy refuses what does not fit, field by field.
func (p *Plan) tidy() (err error) {
	p.Name, p.Email, p.Card = strings.ToLower(strings.TrimSpace(p.Name)), strings.TrimSpace(p.Email), strings.TrimSpace(p.Card)
	switch p.Mode {
	case domain, number, private:
	case tunnel:
		return fault.Invalid("mode", "The SSH tunnel is always open. Use “Only through the tunnel” to close the other ways.")
	case "cloud":
		return fault.Invalid("mode", "The session tunnel of a cloud provider comes with a later version.")
	default:
		return fault.Invalid("mode", "Choose an own domain, a bare IP address or a private network.")
	}
	if p.Port == 0 {
		p.Port = map[bool]int{true: 8443, false: 443}[p.Mode == private]
	}
	if p.Port < 1 || p.Port > 65535 {
		return fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	if p.Port == 80 {
		return fault.Invalid("port", "Port 80 is needed for the check of the certificate authority.")
	}
	if p.Mode == private && p.Port < 1024 {
		return fault.Invalid("port", "Choose a port from 1024 to 65535. The part for the private network runs without special rights.")
	}
	if p.Who == "" {
		p.Who = "anyone"
	}
	if p.Who != "anyone" && p.Who != "list" && p.Who != private {
		return fault.Invalid("who", "Choose anywhere, a list of addresses or the private network only.")
	}
	if p.Allow, err = tidyNets("allow", p.Allow); err != nil {
		return err
	}
	if p.Who != "list" {
		p.Allow = []string{}
	} else if len(p.Allow) == 0 {
		return fault.Invalid("allow", "Enter at least one address.")
	}
	if p.Proxies, err = tidyNets("proxies", p.Proxies); err != nil {
		return err
	}
	if p.Email != "" && !mailish.MatchString(p.Email) {
		return fault.Invalid("email", "Enter one mail address, or nothing.")
	}
	if p.Mode != number {
		p.Family, p.Fixed = "", false
	}
	if p.Mode != private {
		p.Card, p.Source = "", ""
	}
	switch p.Mode {
	case domain:
		if p.Name == "" {
			return fault.Invalid("name", "Enter one full name such as nova.example.com.")
		}
	case number:
		p.Name, p.Proxies = "", []string{}
		if p.Family == "" {
			p.Family = "v4"
		}
		if p.Family != "v4" && p.Family != "v6" && p.Family != "both" {
			return fault.Invalid("family", "Choose IPv4, IPv6 or both.")
		}
	case private:
		p.Email, p.Proxies = "", []string{}
		if !cardish.MatchString(p.Card) {
			return fault.Invalid("card", "Choose one of the private networks that were found.")
		}
		if p.Name != "" && (len(p.Name) > 253 || !hostish.MatchString(p.Name) || strings.IndexAny(p.Name[strings.LastIndex(p.Name, ".")+1:], "0123456789") == 0 || p.Name == "localhost" || strings.HasSuffix(p.Name, ".localhost")) {
			return fault.Invalid("name", "Enter the name of this server in the private network, or nothing.")
		}
		if p.Source != "network" && p.Source != "own" && p.Source != "self" {
			return fault.Invalid("source", "Choose the private network, an own authority or a self-made certificate.")
		}
	}
	return nil
}

func family(f string, v4, v6 []string) []string {
	out := []string{}
	if f != "v6" && len(v4) > 0 {
		out = append(out, v4[0])
	}
	if f != "v4" && len(v6) > 0 {
		out = append(out, v6[0])
	}
	if f == "both" && len(out) < 2 {
		return nil
	}
	return out
}

// you are the addresses at which the person who asks may be. Through the
// tunnel only the SSH connections are known, of everybody.
func (r *roads) you(c *core.Ctx) []netip.Addr {
	if iam.Public(c.Meta) {
		return []netip.Addr{c.Meta.IP.Unmap().WithZone("")}
	}
	_, port := r.m.address(c)
	return r.peers(port)
}

// examine looks at the requirements and changes nothing.
func (r *roads) examine(c *core.Ctx, p Plan) (out Findings, x *row, err error) {
	out = Findings{Hosts: []string{}, People: []string{}, Findings: []Finding{}, Offers: []string{}}
	if err := p.tidy(); err != nil {
		return out, nil, err
	}
	x = &row{Profile: Profile{Plan: p}}
	if p.Mode == private {
		err = r.examinePrivate(c, x, &out)
	} else {
		err = r.examinePublic(c, x, &out)
	}
	if err != nil {
		return out, nil, err
	}
	out.Hosts = x.Hosts
	if len(x.Hosts) > 0 {
		x.Origin = origin(x.Hosts[0], x.Port)
		out.Origin = x.Origin
		_, e := netip.ParseAddr(x.Hosts[0])
		out.Passkeys = e != nil && strings.Contains(x.Hosts[0], ".")
	}
	if l := nets(x.allowed()); len(l) > 0 {
		// Through the tunnel it is only known who is connected by SSH. If none
		// of them is on the list, the person is not either.
		you := r.you(c)
		var f *fault.Fault
		if len(you) > 0 && !slices.ContainsFunc(you, func(a netip.Addr) bool { return within(l, a) }) {
			f = fault.Spec("INS-06-E3").With("you", texts(you))
		}
		out.add("list", f, Stops)
	}
	return out, x, nil
}

func texts(l []netip.Addr) []string {
	out := []string{}
	for _, a := range l {
		out = append(out, a.String())
	}
	return out
}

func (r *roads) examinePublic(c *core.Ctx, x *row, out *Findings) error {
	e, err := r.engine()
	if err != nil {
		return err
	}
	want := []string{x.Name}
	if x.Mode == number {
		v4, v6, err := e.OwnSelf(c)
		if err != nil {
			return err
		}
		if want = family(x.Family, v4, v6); len(want) == 0 {
			return fault.Invalid("family", "This server has no public address of this kind.")
		}
	}
	if x.Hosts, err = e.OwnNames(c, want); err != nil {
		return err
	}
	if x.Mode == domain {
		if _, err := netip.ParseAddr(x.Hosts[0]); err == nil {
			return fault.Invalid("name", "Enter one full name such as nova.example.com.")
		}
	}
	look, err := e.OwnLookAt(c, x.Hosts, x.Port)
	if err != nil {
		return err
	}
	out.Offers, out.Shield = append(out.Offers, look.Offers...), look.DNS.Look.Shield
	// INS-08-E3: one forgotten account with a simple password is enough.
	for _, p := range r.weak(c) {
		out.People = append(out.People, p.Name)
	}
	var f *fault.Fault
	if len(out.People) > 0 {
		f = fault.Spec("INS-08-E3").With("people", out.People)
	}
	out.add("people", f, Stops)
	out.add("server", noServer(look.Server, x.Port, look.Holders, len(look.Offers) > 0), Stops)
	f = nil
	if look.Used != nil {
		f = fault.New(409, "INS-NAME-USED", "“"+x.Hosts[0]+"” is used by another address on this server.", "Choose a name of its own for NOVA, such as nova."+x.Hosts[0]+".")
	}
	out.add("name", f, Stops)
	f = nil
	switch {
	case look.PortUsed != "":
		f = fault.New(409, "INS-PORT-USED", fmt.Sprintf("Port %d is used by %s.", x.Port, look.PortUsed), "Choose another port.").With("owner", look.PortUsed)
	case x.Mode == number && x.Port == 443 && look.Server != "" && !look.Alone:
		f = fault.New(409, "INS-PORT-SHARED", "Port 443 shows websites, and a visitor who only knows the number would get one of them.", "Choose another port for NOVA, such as 8443.")
	}
	out.add("port", f, Stops)
	out.add("firewall", r.shutPort(c, x), Warns)
	if x.Mode == number {
		out.add("fixed", unfixed(r.maker(), x.Fixed), Stops)
		out.add("passkeys", fault.New(409, "INS-NO-PASSKEYS", "Passkeys need an address with a name and do not work at a bare number.", "Everybody signs in with a password and an authenticator app there."), Warns)
		return nil
	}
	f = nil
	if out.Shield != "" && len(x.Proxies) == 0 {
		f = fault.New(409, "INS-SHIELD", "This name leads to the protective service "+out.Shield+".", "Enter the address ranges of the service, as its own page lists them. Only then NOVA believes what it says about a visitor.").With("shield", out.Shield)
	}
	out.add("shield", f, Stops)
	f = nil
	if p := look.DNS.Problem; p != nil && f == nil && out.Shield == "" {
		f = ofDomain(x, p)
	}
	out.add("domain", f, Warns) // it waits, and the page shows what to correct
	return nil
}

// noServer is INS-08-E4 if somebody else has the port.
func noServer(server string, port int, holders []entry.Holder, offers bool) *fault.Fault {
	if server != "" {
		return nil
	}
	if len(holders) > 0 {
		who := []string{}
		for _, h := range holders {
			who = append(who, h.Program)
		}
		f := *fault.Spec("INS-08-E4")
		f.Next = "It belongs to " + strings.Join(who, ", ") + ". NOVA can publish itself through that web server: open the app Domains and let NOVA work with it."
		return f.With("holders", who).With("port", port)
	}
	next := "Open the app Domains and set one up there. Then come back."
	if !offers {
		next = "NOVA knows nginx, Caddy and Apache. Install one of them, or use the tunnel."
	}
	return fault.New(409, "INS-NO-SERVER", "No web server works with NOVA on this server yet.", next)
}

// shutPort warns if the firewall of this server itself keeps visitors out.
func (r *roads) shutPort(c *core.Ctx, x *row) *fault.Fault {
	d, ok := core.Use[sec.Doors](r.m.k, "sec.doors")
	if !ok {
		return nil
	}
	ports := []int{x.Port}
	if x.public() {
		ports = append(ports, 80)
	}
	for _, port := range ports {
		y, err := d.Reach(c, "tcp", port)
		if err != nil || y.World != "no" || y.Who == "list" && len(x.allowed()) > 0 {
			continue
		}
		if x.Mode == private && y.Who == private {
			continue
		}
		who := "everyone"
		if x.Mode == private {
			who = "the private network"
		}
		return fault.New(409, "INS-FIREWALL", fmt.Sprintf("The firewall of this server closes port %d.", port), "Open the port for "+who+" in the Security Center, under Firewall.").With("port", port)
	}
	return nil
}

// Providers that give another address after a stop unless it was reserved.
var unfixedAt = []struct{ find, name, how string }{
	{"amazon", "Amazon Web Services", "Allocate an Elastic IP address and connect it with this server. Amazon charges a small amount per hour for each public IPv4 address."},
	{"google", "Google Cloud", "Reserve the address as static under “VPC network”, “IP addresses”. In use it costs about as much as before; unused it costs more."},
	{"azure", "Microsoft Azure", "Set the public address to “Static” in its configuration. Azure charges a small amount per hour for it."},
}

func loose(maker string) string {
	maker = strings.ToLower(maker)
	for _, u := range unfixedAt {
		if strings.Contains(maker, u.find) {
			return u.name
		}
	}
	return ""
}

// unfixed is INS-09-E1. Without the link to the provider NOVA cannot see
// whether the address was reserved, so the person says so.
func unfixed(maker string, sure bool) *fault.Fault {
	name := loose(maker)
	if name == "" || sure {
		return nil
	}
	f := *fault.Spec("INS-09-E1")
	for _, u := range unfixedAt {
		if u.name == name {
			f.Next = name + " does this unless the address is reserved. " + u.how + " If you have done that, tick “The address is reserved”. The SSH tunnel needs no fixed address."
		}
	}
	return f.With("provider", name)
}

// maker is how the machine describes itself. Hyper-V and Azure have the same
// maker, and only Azure this number.
func maker() string {
	read := func(n string) string {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + n)
		return strings.TrimSpace(string(b))
	}
	if read("chassis_asset_tag") == "7783-7084-3265-9085-8269-3286-77" {
		return "azure"
	}
	return read("sys_vendor")
}

// ---- Private networks

func (r *roads) nets(ctx context.Context) ([]Net, error) {
	l, err := r.cards(ctx)
	if err != nil {
		return nil, err
	}
	out := []Net{}
	for _, c := range l {
		if c.Kind == "containers" {
			continue
		}
		n := Net{Card: c, Problem: unfit(c)}
		if c.Kind == "tailscale" && n.Problem == nil {
			n.Given, n.Issues = r.mesh.name(ctx)
		}
		out = append(out, n)
	}
	return out, nil
}

func inner(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && within(nets(nearNets), a)
}

// unfit tells why a card cannot carry NOVA.
func unfit(c dns.Card) *fault.Fault {
	switch {
	case c.Internet || slices.ContainsFunc(c.Addresses, func(a string) bool { return !inner(a) }):
		f := *fault.Spec("INS-10-E2").WithStatus(409)
		f.Next = "Use an own domain instead, or choose another network."
		return f.With("card", c.Name)
	case !c.Up || len(c.Addresses) == 0:
		return fault.Spec("INS-10-E1").WithStatus(409).With("card", c.Name)
	}
	return nil
}

func (r *roads) examinePrivate(c *core.Ctx, x *row, out *Findings) error {
	l, err := r.cards(c)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(n dns.Card) bool { return n.Name == x.Card && n.Kind != "containers" })
	if i < 0 {
		return fault.Invalid("card", "This private network was not found.")
	}
	f := unfit(l[i])
	out.add("card", f, Stops)
	x.Hosts = hostsOf(x, l[i])
	if x.Source == "network" {
		var f *fault.Fault
		if name, issues := r.mesh.name(c); l[i].Kind != "tailscale" || !issues || name != x.Name {
			f = fault.New(409, "INS-NO-ISSUER", "This private network gives no certificate for this name.", "In Tailscale, switch on HTTPS certificates for your network and allow the account nova-core to use them (TS_PERMIT_CERT_UID). Or choose an own authority.")
		}
		out.add("certificate", f, Stops)
	}
	f = nil
	if x.Name == "" || !strings.Contains(x.Name, ".") {
		f = fault.New(409, "INS-NO-PASSKEYS", "Passkeys need an address with a full name.", "Without one, people sign in with a password and an authenticator app.")
	}
	out.add("passkeys", f, Warns)
	out.add("firewall", r.shutPort(c, x), Warns)
	return nil
}

// hostsOf is what stands in the browser: the name, or the number of the card.
func hostsOf(x *row, c dns.Card) []string {
	if x.Name != "" {
		return []string{x.Name}
	}
	for _, six := range []bool{false, true} {
		for _, s := range c.Addresses {
			if inner(s) && strings.Contains(s, ":") == six {
				return []string{s}
			}
		}
	}
	return []string{}
}
