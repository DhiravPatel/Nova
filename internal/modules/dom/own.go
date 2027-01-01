package dom

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// The address of NOVA itself (INS-08, INS-09, DOM-03-T13) is an address like the
// others: it shares the port, the certificates, the renewals and the alerts.
// It stands in the list, but only the connection settings of NOVA change it.
//
// The web server leads it to the Front Door, which still refuses everybody
// until the connection settings have opened it there. So OwnOpen alone shows
// nothing to strangers.

// Own is the present state of such an address.
type Own struct {
	ID          string       `json:"id"`
	Names       []string     `json:"names"`
	Port        int          `json:"port"` // 443 or the chosen one
	State       string       `json:"state"`
	Problem     *fault.Fault `json:"problem,omitempty"`
	Certificate *Certificate `json:"certificate,omitempty"`
	Fingerprint string       `json:"fingerprint,omitempty"`
	// Shield names a protective service in front of the server.
	Shield string `json:"shield,omitempty"`
	// Good: visitors get a certificate that is valid now.
	Good bool `json:"good"`
}

// OwnLook is what is known before anything is changed.
type OwnLook struct {
	DNS DNS `json:"dns"`
	// Server is the web server that would receive NOVA's visitors, or "".
	Server string `json:"server"`
	// Alone: nobody else has sites there.
	Alone bool `json:"alone"`
	// Holders are programs that keep the ports of a web server.
	Holders []entry.Holder `json:"holders"`
	// Offers are web servers that NOVA could work with.
	Offers []string `json:"offers"`
	// PortUsed names who listens at the chosen port.
	PortUsed string `json:"portUsed,omitempty"`
	Used     *Used  `json:"used,omitempty"`
}

const briefLife = 10 * 24 * time.Hour

// brief certificates live for some days, like those of bare addresses.
func (q *cert) brief() bool {
	return q.issued() && core.ParseTime(q.End).Sub(core.ParseTime(q.Start)) <= briefLife
}

// certified are all names of a certificate, bare addresses too.
func certified(c *x509.Certificate) []string {
	out := slices.Clone(c.DNSNames)
	for _, n := range c.IPAddresses {
		if a, ok := netip.AddrFromSlice(n); ok {
			out = append(out, a.Unmap().String())
		}
	}
	return out
}

func numbers(l []string) bool {
	return len(l) > 0 && !slices.ContainsFunc(l, func(n string) bool { _, err := netip.ParseAddr(n); return err != nil })
}

func (p place) https() int {
	if p.port > 0 {
		return p.port
	}
	return 443
}

func lastDays(left time.Duration) string {
	if left <= 0 {
		return "Browsers show a warning now."
	}
	if left < 48*time.Hour {
		return "You have " + plural(max(1, int(left.Hours())), "hour") + " before browsers show a warning."
	}
	return "You have " + plural(int(left.Hours()/24), "day") + " before browsers show a warning."
}

func ofNova() *fault.Fault {
	return fault.New(409, "DOM-NOVA", "This is the address of NOVA itself.", "Change it in the settings, under Connection.")
}

// OwnNames brings the chosen names into their form: one full name, or bare
// public addresses of this server.
func (m *Module) OwnNames(ctx context.Context, l []string) ([]string, error) {
	if !numbers(l) {
		if len(l) != 1 {
			return nil, fault.Invalid("address", "Enter one full name such as nova.example.com.")
		}
		n, err := tidy(l[0])
		if err != nil {
			return nil, err
		}
		return []string{n}, nil
	}
	self, err := m.selfs(ctx)
	if err != nil {
		return nil, err
	}
	if len(l) > 2 || len(foreign(append(slices.Clone(self.V4), self.V6...), l)) > 0 {
		return nil, fault.Invalid("address", "Choose a public address of this server.")
	}
	return slices.Clone(l), nil
}

// OwnSelf are the public addresses of this server.
func (m *Module) OwnSelf(ctx context.Context) (v4, v6 []string, err error) {
	s, err := m.selfs(ctx)
	return s.V4, s.V6, err
}

// OwnLookAt examines an address for NOVA without changing anything.
func (m *Module) OwnLookAt(c *core.Ctx, l []string, port int) (out OwnLook, err error) {
	out.Holders, out.Offers = []entry.Holder{}, []string{}
	if out.DNS, err = m.dns(c, l); err != nil {
		return out, err
	}
	look, err := m.lookAt(c, true)
	if err != nil {
		return out, err
	}
	out.Offers, out.Holders = append(out.Offers, look.Offers...), append(out.Holders, look.Holders...)
	if e := serving(look); e != nil {
		out.Server, out.Alone = e.Kind, len(e.Sites) == 0
	}
	if u := m.usedBy(c, l, ""); u != nil {
		if r := m.get(u.ID); r == nil || !r.Own {
			out.Used = u
		}
	}
	if port != 443 {
		out.PortUsed = m.holder(port)
	}
	return out, nil
}

// holder names who listens at a port, except NOVA's own site there.
func (m *Module) holder(port int) string {
	for _, r := range m.list() {
		if r.Own && r.State != off && r.Port == port {
			return ""
		}
	}
	l, err := m.table()
	if err != nil {
		return ""
	}
	i := slices.IndexFunc(l, func(x ports.Listener) bool { return x.Port == port })
	if i < 0 {
		return ""
	}
	if x, ok := m.portsOf(); ok {
		if _, name, ok := x.PortOf(port); ok {
			return name
		}
	}
	return fmt.Sprintf("another program at %s", l[i].Address)
}

// OwnOpen adds an address for NOVA beside what is there. Its certificate is
// requested at once if it is a bare address, and otherwise as soon as the
// records of the domain lead here. A former one of the same names is used
// again, because authorities count.
func (m *Module) OwnOpen(c *core.Ctx, l []string, port int) (string, error) {
	if port == 443 {
		port = 0
	}
	if u := m.usedBy(c, l, ""); u != nil {
		if r := m.get(u.ID); r != nil && r.Own && r.Port == port && slices.Equal(r.Names, l) {
			return r.ID, nil
		}
		return "", usedFault(u)
	}
	if port != 0 {
		if h := m.holder(port); h != "" {
			return "", fault.New(409, "DOM-PORT", fmt.Sprintf("Port %d is used by %s.", port, h), "Choose another port.").With("field", "port")
		}
	}
	id := core.NewID()
	for _, r := range m.list() {
		if r.Own && r.State == off && slices.Equal(r.Names, l) {
			id = r.ID
		}
	}
	err := m.exchange(c, func(d *draft) error {
		for _, n := range l {
			if o := d.user(n); o != nil && o.ID != id {
				return usedFault(&Used{By: "address", Target: shown(o.name()), ID: o.ID})
			}
		}
		var x *record
		if d.all[id] != nil {
			var err error
			if x, err = d.edit(id); err != nil {
				return err
			}
		} else {
			now := core.Now()
			x = &record{ID: id, Names: slices.Clone(l), State: waiting, Since: now, Notice: none, Protection: protection{Kind: none}, Own: true,
				Routes: []Route{{ID: core.NewID(), Path: "/", Target: Target{Kind: door}}}, At: now, By: d.by}
			if c.Person != nil {
				x.Person = c.Person.ID
			}
			d.add(x)
		}
		x.Port, x.Told = port, false
		switch q := d.certs[x.Certificate]; {
		case q.good(m.now()) && q.fits(l):
			x.become(works, nil)
		case numbers(l):
			x.become(preparing, nil)
		default:
			x.become(waiting, nil)
		}
		if q := d.cert(x.Certificate); q != nil && !q.good(m.now()) {
			q.Next = ""
		}
		d.versions[id] = "Address of NOVA"
		return nil
	})
	if err != nil {
		return "", err
	}
	m.lookedOn(m.get(id))
	m.hurry()
	return id, nil
}

// OwnSee tells how far it is. While somebody asks, the records of the domain
// are looked at again and again.
func (m *Module) OwnSee(ctx context.Context, id string) (Own, bool) {
	r := m.get(id)
	if r == nil || !r.Own {
		return Own{}, false
	}
	m.lookedOn(r)
	o := Own{ID: id, Names: slices.Clone(r.Names), Port: r.Port, State: r.State, Problem: r.Problem, Certificate: m.certificateView(r), Shield: r.Shield}
	if o.Port == 0 {
		o.Port = 443
	}
	q := m.certOf(r)
	o.Good = q.good(m.now()) && q.fits(r.Names)
	if q.issued() && q.Problem != nil {
		o.Problem = q.Problem
	}
	if q != nil && q.Leaf != "" {
		if leaf, err := leafOf(q.Leaf); err == nil {
			o.Fingerprint = digest(string(leaf.Raw))
		}
	}
	return o, true
}

// OwnClose takes an address of NOVA out of the web server. It succeeds without
// a web server, too.
func (m *Module) OwnClose(c *core.Ctx, id string) error {
	r := m.get(id)
	if r == nil || !r.Own || r.State == off {
		return nil
	}
	return m.exchange(c, func(d *draft) error {
		d.loose = true
		x, err := d.edit(id)
		if err == nil {
			x.become(off, nil)
		}
		return err
	})
}

// OwnContact sets the mail address that the authority gets, if one is given.
func (m *Module) OwnContact(ctx context.Context, mail string) error {
	in := authorityIn{Authority: "default", Contact: mail}
	if err := in.fits(); err != nil {
		return fault.Invalid("email", "Enter one mail address, or nothing.")
	}
	if in.Contact == "" {
		return nil
	}
	_, err := m.k.Records.Exec(ctx, `INSERT INTO dom_authority VALUES (1,'','','','',?) ON CONFLICT DO UPDATE SET contact=excluded.contact`, in.Contact)
	return err
}
