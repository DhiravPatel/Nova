package dom

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

// What the name servers say about an address, in words that help (DOM-01).
const (
	right     = "right"
	wrong     = "wrong"
	spreading = "spreading"
	missing   = "missing"
	shield    = "shield"
	extra     = "extra"
)

type DNSRecord struct {
	Type  string   `json:"type"` // A, AAAA
	Name  string   `json:"name"`
	Value string   `json:"value"` // what it has to be; "" if it should not exist
	Is    []string `json:"is"`
	State string   `json:"state"`
}

type Provider struct {
	Name string `json:"name"`
	Help string `json:"help"`
}

type DNS struct {
	State    string       `json:"state"`
	Self     names.Self   `json:"self"`
	Records  []DNSRecord  `json:"records"`
	Look     names.Look   `json:"look"` // of the main name
	ReadyAt  string       `json:"readyAt,omitempty"`
	Provider *Provider    `json:"provider,omitempty"`
	Problem  *fault.Fault `json:"problem,omitempty"`
	At       string       `json:"at"`
}

// judged is what the answers for one name mean.
type judged struct {
	state   string
	records []DNSRecord
	problem *fault.Fault
	ready   time.Time
}

func gather(l []names.Answer, six bool) (out []string) {
	for _, a := range l {
		x := a.V4
		if six {
			x = a.V6
		}
		for _, s := range x {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

func same(a, b string) bool {
	x, err1 := netip.ParseAddr(a)
	y, err2 := netip.ParseAddr(b)
	return err1 == nil && err2 == nil && x.Unmap() == y.Unmap()
}

func ours(own []string, s string) bool {
	return slices.ContainsFunc(own, func(o string) bool { return same(o, s) })
}

func foreign(own, l []string) (out []string) {
	for _, s := range l {
		if !ours(own, s) {
			out = append(out, s)
		}
	}
	return out
}

func heard(l []names.Answer) (out []names.Answer) {
	for _, a := range l {
		if a.Failed == "" {
			out = append(out, a)
		}
	}
	return out
}

// judge compares what the responsible name servers say, what the others in the
// world still remember, and where this server is. The responsible ones decide:
// if they are right, only patience helps; if they are wrong, there is a
// mistake to correct.
func judge(name string, self names.Self, l names.Look, now time.Time) judged {
	real, world := heard(l.Real), heard(l.World)
	if len(real) == 0 {
		real = world // better than nothing; the responsible ones may refuse strangers
	}
	v4, v6 := gather(real, false), gather(real, true)
	j := judged{records: []DNSRecord{}}
	add := func(kind string, own, is []string) {
		r := DNSRecord{Type: kind, Name: name, Is: append([]string{}, is...), State: right}
		if len(own) > 0 {
			r.Value = own[0]
		}
		switch {
		case len(is) == 0 && (len(own) == 0 || kind == "AAAA" && len(self.V4) > 0):
			return // the older family is enough
		case len(is) == 0:
			r.State = missing
		case len(foreign(own, is)) > 0:
			r.State = wrong
			if len(own) == 0 || len(foreign(own, is)) < len(is) {
				r.State = extra
			}
		}
		j.records = append(j.records, r)
	}
	add("A", self.V4, v4)
	add("AAAA", self.V6, v6)
	bad4, bad6 := foreign(self.V4, v4), foreign(self.V6, v6)
	switch {
	case len(self.V4)+len(self.V6) == 0 || len(real) == 0:
		j.state = unknown
		j.problem = fault.New(503, "DOM-DNS-SILENT", "The name servers do not answer right now.", "NOVA asks again by itself.")
		if len(real) > 0 {
			j.problem = fault.New(503, "DOM-SELF", "NOVA could not find out the public address of this server.", "NOVA tries again by itself. Look at the network of the server if it stays.")
		}
	case l.Shield != "":
		j.state = shield
		j.records = []DNSRecord{}
	case len(v4)+len(v6) == 0:
		j.state = missing
		j.problem = fault.New(409, "DOM-01-MISSING", "There is no record for “"+shown(name)+"” yet.", "Add the record that is shown here at the provider of your domain. NOVA goes on by itself.")
	case len(bad4) > 0:
		j.state = wrong
		j.problem = fault.Spec("DOM-01-E1").With("name", name).With("is", bad4)
		here := "has no public IPv4 address"
		if len(self.V4) > 0 {
			here = "is " + self.V4[0]
			j.problem = j.problem.With("value", self.V4[0])
		}
		j.problem.Message = fmt.Sprintf("%q leads to %s, but this server %s.", shown(name), strings.Join(bad4, " and "), here)
		j.problem.Next = "Correct the record at the provider of your domain. NOVA goes on by itself."
	case len(bad6) > 0:
		j.state = wrong
		j.problem = fault.Spec("DOM-01-E2").With("name", name).With("is", bad6)
		j.problem.Next = "Remove this AAAA record, because this server has no public IPv6 address. Until then the site fails for a part of the visitors."
		if len(self.V6) > 0 {
			j.problem = j.problem.With("value", self.V6[0])
			j.problem.Next = "Change this AAAA record to " + self.V6[0] + ", or remove it. Until then the site fails for a part of the visitors."
		}
	case len(v4) == 0 && len(self.V6) == 0:
		j.state = missing
	default:
		j.state = right
		// Who still remembers something else, and for how long?
		ttl, late := 0, false
		for _, a := range append(slices.Clone(real), world...) {
			old := len(foreign(self.V4, a.V4))+len(foreign(self.V6, a.V6)) > 0
			if old || a.Missing || len(a.V4)+len(a.V6) == 0 {
				late, ttl = true, max(ttl, a.TTL)
			}
		}
		if late {
			j.state = spreading
			minutes := max(1, (ttl+59)/60)
			j.ready = now.Add(time.Duration(ttl) * time.Second)
			j.problem = fault.Spec("DOM-01-E3").With("minutes", minutes)
			j.problem.Message = strings.Replace(j.problem.Message, "40 minutes", plural(minutes, "minute"), 1)
			if minutes > 180 {
				j.problem.Message = strings.Replace(j.problem.Message, plural(minutes, "minute"), plural((minutes+59)/60, "hour"), 1)
			}
			j.problem.Next = "There is nothing to do. NOVA waits and tells you when it is done."
		}
	}
	return j
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// Worst first.
var gravity = []string{wrong, missing, unknown, spreading, shield, right}

// dns asks about all names of an address and joins the answers.
func (m *Module) dns(ctx context.Context, l []string) (DNS, error) {
	out := DNS{State: right, Records: []DNSRecord{}, At: core.FormatTime(m.now())}
	self, err := m.selfs(ctx)
	if err != nil {
		return out, err
	}
	out.Self = self
	if numbers(l) { // nobody has to be asked where a bare address leads
		out.Look = whole(names.Look{})
		if len(foreign(append(slices.Clone(self.V4), self.V6...), l)) > 0 {
			out.State, out.Problem = wrong, fault.New(409, "DOM-MOVED", "This server has another public address now.", "Choose the address of NOVA anew.")
		}
		return out, nil
	}
	type answer struct {
		look names.Look
		err  error
	}
	got := make([]chan answer, len(l))
	gate := make(chan struct{}, 4)
	for i, n := range l {
		got[i] = make(chan answer, 1)
		go func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			x, err := m.look(ctx, n)
			got[i] <- answer{x, err}
		}()
	}
	var ready time.Time
	for i, n := range l {
		a := <-got[i]
		if a.err != nil {
			return out, a.err
		}
		if i == 0 {
			out.Look = a.look
			if p := providerOf(a.look.Provider); p != nil {
				out.Provider = p
			}
		}
		j := judge(n, self, a.look, m.now())
		out.Records = append(out.Records, j.records...)
		if j.ready.After(ready) {
			ready = j.ready
		}
		if slices.Index(gravity, j.state) < slices.Index(gravity, out.State) {
			out.State, out.Problem = j.state, j.problem
		} else if out.Problem == nil {
			out.Problem = j.problem
		}
	}
	if !ready.IsZero() && out.State == spreading {
		out.ReadyAt = core.FormatTime(ready)
	}
	return out, nil
}

// goes tells whether the way is free for the certificate.
func (d DNS) goes() bool { return d.State == right || d.State == shield }

const (
	lookEvery = 15 * time.Second // for one name, however many people watch
	selfEvery = 10 * time.Minute
)

type lookedUp struct {
	mu   chan struct{} // one question at a time
	at   time.Time
	look names.Look
	err  error
}

func (m *Module) look(ctx context.Context, name string) (names.Look, error) {
	m.lmu.Lock()
	x := m.looks[name]
	if x == nil {
		if len(m.looks) > 2000 {
			clear(m.looks)
		}
		x = &lookedUp{mu: make(chan struct{}, 1)}
		m.looks[name] = x
	}
	m.lmu.Unlock()
	select {
	case x.mu <- struct{}{}:
		defer func() { <-x.mu }()
	case <-ctx.Done():
		return names.Look{}, ctx.Err()
	}
	if m.now().Sub(x.at) < lookEvery {
		return x.look, x.err
	}
	l, err := m.names.Look(ctx, names.LookIn{Name: name})
	if err == nil {
		l = whole(l)
	} else if ctx.Err() != nil {
		return l, err
	}
	x.look, x.err, x.at = l, err, m.now()
	return l, err
}

// whole replaces lists that are null.
func whole(l names.Look) names.Look {
	l.Servers = append([]string{}, l.Servers...)
	l.Allowed = append([]names.CAA{}, l.Allowed...)
	tidy := func(l []names.Answer) []names.Answer {
		out := append([]names.Answer{}, l...)
		for i := range out {
			out[i].V4, out[i].V6 = append([]string{}, out[i].V4...), append([]string{}, out[i].V6...)
		}
		return out
	}
	l.Real, l.World = tidy(l.Real), tidy(l.World)
	return l
}

func (m *Module) selfs(ctx context.Context) (names.Self, error) {
	m.lmu.Lock()
	s, at := m.self, m.selfAt
	m.lmu.Unlock()
	if age := m.now().Sub(at); age < selfEvery && len(s.V4)+len(s.V6) > 0 || age < lookEvery && age >= 0 && !at.IsZero() {
		return s, nil
	}
	x, err := m.names.Self(ctx)
	if err != nil {
		if len(s.V4)+len(s.V6) > 0 {
			return s, nil
		}
		return names.Self{V4: []string{}, V6: []string{}}, err
	}
	x.V4, x.V6 = append([]string{}, x.V4...), append([]string{}, x.V6...)
	m.lmu.Lock()
	m.self, m.selfAt = x, m.now()
	m.lmu.Unlock()
	return x, nil
}

// providers are known by a part of the name that the part for names gives.
var providers = []struct{ part, name, help string }{
	{"cloudflare", "Cloudflare", "Open the domain, then “DNS” and “Records”. Choose the proxy status “DNS only” if visitors should reach this server directly."},
	{"hetzner", "Hetzner", "Open the DNS Console, choose the domain and edit “Records”."},
	{"digitalocean", "DigitalOcean", "Open “Networking”, then “Domains”, and choose the domain."},
	{"route 53", "Amazon Route 53", "Open “Hosted zones”, choose the domain and use “Create record” with a simple routing."},
	{"aws", "Amazon Route 53", "Open “Hosted zones”, choose the domain and use “Create record” with a simple routing."},
	{"google", "Google Cloud DNS", "Open “Network services”, then “Cloud DNS”, choose the zone and use “Add standard”."},
	{"azure", "Azure DNS", "Open “DNS zones”, choose the domain and use “Record set”."},
	{"godaddy", "GoDaddy", "Open “My Products”, then “DNS” beside the domain."},
	{"namecheap", "Namecheap", "Open “Domain List”, then “Manage” and “Advanced DNS”. Write only the part before the domain as host."},
	{"ionos", "IONOS", "Open “Domains & SSL”, choose the domain and then “DNS”."},
	{"strato", "STRATO", "Open “Domains”, then the settings of the domain and “DNS”."},
	{"ovh", "OVHcloud", "Open “Web Cloud”, choose the domain and then “DNS zone”."},
	{"gandi", "Gandi", "Open “Domain”, choose the domain and then “DNS Records”."},
	{"porkbun", "Porkbun", "Open “Domain Management” and “DNS” beside the domain."},
	{"netcup", "netcup", "Open “Domains” in the customer control panel, then the magnifier beside the domain and “DNS”."},
	{"inwx", "INWX", "Open “Nameserver”, then “Nameserver” and choose the domain."},
	{"hostinger", "Hostinger", "Open “Domains”, choose the domain and then “DNS / Name servers”."},
	{"linode", "Linode", "Open “Domains” in the Cloud Manager and choose the domain."},
	{"vultr", "Vultr", "Open “Products”, then “Network” and “DNS”, and choose the domain."},
	{"dnsimple", "DNSimple", "Choose the domain, then “DNS” and “Manage”."},
	{"squarespace", "Squarespace", "Open “Domains”, choose the domain, then “DNS” and “DNS settings”."},
	{"vercel", "Vercel", "Open “Domains”, choose the domain and add a DNS record."},
}

func providerOf(name string) *Provider {
	if name == "" {
		return nil
	}
	low := strings.ToLower(name)
	for _, p := range providers {
		if strings.Contains(low, p.part) {
			return &Provider{p.name, p.help}
		}
	}
	return &Provider{name, "Open the settings of the domain there and look for “DNS” or “Records”."}
}
