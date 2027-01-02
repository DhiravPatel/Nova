package sec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// Door is one door with its effect, in the picture of the whole server.
type Door struct {
	secapi.Door
	Kind ports.Kind `json:"kind"`
	// Danger: a database or a tool for management that the internet reaches.
	Danger bool `json:"danger"`
	// Meant: somebody has said with a reason that it shall be open (PRV-08).
	Meant bool `json:"meant,omitempty"`
}

type Firewall struct {
	secapi.Firewall
	Doors []Door `json:"doors"`
	// Mine is the address from which the person comes, if it is not the tunnel.
	Mine string `json:"mine,omitempty"`
	// Shared are previews that are open to others now, beside the doors.
	Shared []Shared `json:"shared"`
}

// dangerous tells whether nobody in the internet should reach this.
func dangerous(k ports.Kind) bool {
	return k.Class == ports.Database || k.Class == ports.Engine
}

func toWorld(r fw.Reach) bool { return r.V4 == "open" || r.V6 == "open" }

func (m *Module) view(f secapi.Firewall, c *core.Ctx) Firewall {
	out := Firewall{Firewall: f, Doors: []Door{}, Shared: []Shared{}}
	out.Own.Doors, out.SSH, out.Peers = some(f.Own.Doors), some(f.SSH), some(f.Peers)
	out.Rest, out.Cards = full(f.Rest), some(slices.Clone(f.Cards))
	for i := range out.Cards {
		out.Cards[i].Nets = some(out.Cards[i].Nets)
	}
	for _, d := range f.Doors {
		d.Addresses, d.Reach, d.Before = some(d.Addresses), full(d.Reach), full(d.Before)
		k := ports.KindOf(d.Program, d.Port)
		out.Doors = append(out.Doors, Door{Door: d, Kind: k, Danger: d.Listens && !d.Inside && dangerous(k) && toWorld(d.Reach), Meant: m.meant(d.Proto, d.Port)})
	}
	if c == nil {
		return out
	}
	if l := mine(c); len(l) > 0 {
		out.Mine = l[0].String()
	}
	return out
}

// some is the list, and never null.
func some[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func full(r fw.Reach) fw.Reach {
	r.From, r.Except = some(r.From), some(r.Except)
	return r
}

// look reads the doors now.
func (m *Module) look(c *core.Ctx) (secapi.Firewall, error) {
	m.mu.Lock()
	turn := m.wallMine
	m.mu.Unlock()
	f, err := core.Call[secapi.Firewall](c, c.Helper(), secapi.OpFirewall, struct{}{})
	if err != nil {
		return f, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if turn == m.wallMine {
		m.wall, m.wallAt, m.stale = &f, m.now(), false
	}
	return f, nil
}

// recent answers from the last look if it is young enough.
func (m *Module) recent(c *core.Ctx, age time.Duration) (secapi.Firewall, error) {
	m.mu.Lock()
	w, at, stale := m.wall, m.wallAt, m.stale
	m.mu.Unlock()
	if w != nil && !stale && m.now().Sub(at) < age {
		return *w, nil
	}
	return m.look(c)
}

// forgetLook makes the next question look again.
func (m *Module) forgetLook() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stale = true
	m.wallMine++
}

func (m *Module) outdated() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stale
}

func doorName(k secapi.DoorKey) string { return fmt.Sprintf("%d/%s", k.Port, k.Proto) }

// DoorIn is the wish for one door.
type DoorIn struct {
	Proto string `json:"proto"`
	Port  int    `json:"port"`
	// Who is everyone, private, list or nobody. Others takes away what NOVA
	// says, so that only the other rules of the server count.
	Who  string         `json:"who"`
	From []netip.Prefix `json:"from"`
	// Until: then the door goes back to what counted before.
	Until  *time.Time `json:"until,omitempty"`
	Reason string     `json:"reason"`
	// Except adds the person's own address, if the rule would lock them out.
	Except  bool `json:"except,omitempty"`
	Minutes int  `json:"minutes,omitempty"`
}

const others = "others"

func (in DoorIn) Object() core.Object {
	n := doorName(secapi.DoorKey{Proto: in.Proto, Port: in.Port})
	return core.Object{Kind: "firewall", ID: n, Name: n}
}

func (in DoorIn) check(now time.Time) error {
	switch {
	case in.Proto != "tcp" && in.Proto != "udp":
		return fault.Invalid("proto", "Choose TCP or UDP.")
	case in.Port < 1 || in.Port > 65535:
		return fault.Invalid("port", "Enter a port from 1 to 65535.")
	case !slices.Contains([]string{fw.Everyone, fw.Private, fw.List, fw.Nobody, others}, in.Who):
		return fault.Invalid("who", "Choose everyone, the private network, a list or nobody.")
	case in.Who == fw.List && len(in.From) == 0:
		return fault.Invalid("from", "Enter at least one address or network.")
	case in.Who != fw.List && len(in.From) > 0:
		return fault.Invalid("from", "Addresses belong to the choice “only these”.")
	case len(in.From) > 100:
		return fault.Invalid("from", "These are too many networks.")
	case in.Until != nil && (in.Who == others || in.Until.Before(now.Add(time.Minute)) || in.Until.After(now.AddDate(1, 0, 0))):
		return fault.Invalid("until", "Choose a time within the next year.")
	case in.Minutes < 0 || in.Minutes > 10:
		return fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	case len([]rune(in.Reason)) > 200 || strings.ContainsFunc(in.Reason, func(r rune) bool { return r < ' ' }):
		return fault.Invalid("reason", "Write at most 200 characters in one line.")
	}
	return networks("from", in.From)
}

func networks(field string, l []netip.Prefix) error {
	for _, n := range l {
		if !n.IsValid() || n.Addr().Is4In6() || n != n.Masked() {
			return fault.Invalid(field, "Write a network like 203.0.113.0/24 or a single address like 203.0.113.7/32.")
		}
		if n.Bits() == 0 {
			return fault.Invalid(field, "This network is the whole internet. Choose “everyone” if you mean that.")
		}
	}
	return nil
}

// change translates a wish.
func (m *Module) change(c *core.Ctx, in DoorIn, now secapi.Firewall) (secapi.Change, error) {
	out := m.around(c, in.Minutes)
	key := secapi.DoorKey{Proto: in.Proto, Port: in.Port}
	var old *fw.Door
	for _, d := range now.Own.Doors {
		if d.Proto == in.Proto && d.Port == in.Port {
			old = &d
		}
	}
	if in.Who == others {
		if old == nil {
			return out, fault.New(409, "SEC-NOTHING-SAID", "NOVA has no rule for this door.", "Nothing has to be changed.")
		}
		out.Forget = []secapi.DoorKey{key}
		return out, nil
	}
	// The helper adds what counts after the end, who decided it and when.
	out.Set = []fw.Door{{Proto: in.Proto, Port: in.Port, Who: in.Who, From: append([]netip.Prefix{}, in.From...), Until: in.Until, Reason: strings.TrimSpace(in.Reason)}}
	return out, nil
}

// around adds who asks, so that the helper can protect their way in.
func (m *Module) around(c *core.Ctx, minutes int) secapi.Change {
	out := secapi.Change{Mine: mine(c), Minutes: m.minutes(minutes)}
	if len(out.Mine) > 0 {
		out.Web = []int{443}
		if _, p, err := net.SplitHostPort(c.Meta.Host); err == nil {
			if n, err := strconv.Atoi(p); err == nil && n > 0 && n < 65536 && n != 443 {
				out.Web = []int{n}
			}
		}
	}
	return out
}

// except adds the addresses that would be shut out to the doors concerned.
func except(ch secapi.Change, p secapi.Plan) secapi.Change {
	for _, l := range p.Lost {
		n := netip.PrefixFrom(l.Address, l.Address.BitLen())
		i := slices.IndexFunc(ch.Set, func(d fw.Door) bool { return d.Proto == "tcp" && d.Port == l.Port })
		if i < 0 {
			// The basis closes a door that nobody has named: the door gets a
			// rule of its own, for the private network and this address.
			own := slices.IndexFunc(p.After.Doors, func(d fw.Door) bool { return d.Proto == "tcp" && d.Port == l.Port })
			d := fw.Door{Proto: "tcp", Port: l.Port, Who: fw.Private, From: []netip.Prefix{}, Reason: "the way in of the person who made the rules"}
			if own >= 0 {
				d = p.After.Doors[own]
				d.From = slices.Clone(d.From)
			}
			ch.Set = append(ch.Set, d)
			i = len(ch.Set) - 1
		}
		d := &ch.Set[i]
		if d.Who == fw.Nobody {
			d.Who = fw.List
		}
		if d.Who != fw.Everyone && !slices.Contains(d.From, n) {
			d.From = append(d.From, n)
		}
	}
	return ch
}

// planned asks the helper what a change does, and adds the exception if the
// person wants it.
func (m *Module) planned(c *core.Ctx, ch secapi.Change, add bool) (secapi.Change, secapi.Plan, error) {
	p, err := core.Call[secapi.Plan](c, c.Helper(), secapi.OpFirewallPlan, ch)
	if err != nil || !add || len(p.Lost) == 0 || ch.Whole != nil {
		return ch, p, err
	}
	ch = except(ch, p)
	p, err = core.Call[secapi.Plan](c, c.Helper(), secapi.OpFirewallPlan, ch)
	return ch, p, err
}

// Applied is a change that waits for its confirmation.
type Applied struct {
	ID    string      `json:"id"`
	Until string      `json:"until"`
	Left  int         `json:"left"`
	Plan  secapi.Plan `json:"plan"`
}

func (m *Module) apply(c *core.Ctx, ch secapi.Change, reason string, add bool) (Applied, error) {
	ch, p, err := m.planned(c, ch, add)
	if err != nil {
		return Applied{}, err
	}
	c.Note("before", sayOwn(p.Before))
	c.Note("after", sayOwn(p.After))
	c.Note("minutes", ch.Minutes)
	m.forgetLook()
	w, err := core.Call[secapi.Waiting](c, c.Helper(), secapi.OpFirewallSet, ch)
	m.forgetLook()
	if err != nil {
		m.askChanges(context.WithoutCancel(c))
		return Applied{}, err
	}
	c.Note("change", w.ID)
	if err := m.keep(c, w.ID, kindFirewall, reason, w.Plan.Before, w.Plan.After); err != nil {
		// Without its record nobody could confirm it in NOVA. It goes back.
		_, back := core.Call[struct{}](c, c.Helper(), "safety.return", map[string]string{"id": w.ID})
		return Applied{}, errors.Join(err, back)
	}
	m.askChanges(context.WithoutCancel(c))
	m.announce(c, w.ID, kindFirewall, false)
	return Applied{ID: w.ID, Until: core.FormatTime(w.Until), Left: max(0, int(w.Until.Sub(m.now())/time.Second)), Plan: w.Plan}, nil
}

// sayOwn writes rules for the audit log, in the words of the interface.
func sayOwn(o fw.Own) []string {
	out := []string{}
	if o.Basis {
		out = append(out, "all others: closed for the internet")
	}
	for i, d := range o.Doors {
		if i == 40 {
			return append(out, fmt.Sprintf("and %d more", len(o.Doors)-i))
		}
		s := doorName(secapi.DoorKey{Proto: d.Proto, Port: d.Port}) + ": " + d.Who
		if len(d.From) > 0 {
			l := texts(d.From)
			if len(l) > 10 {
				l = append(l[:10], fmt.Sprintf("%d more", len(d.From)-10))
			}
			s += " " + strings.Join(l, ", ")
		}
		if d.Until != nil {
			s += ", until " + core.FormatTime(*d.Until)
		}
		out = append(out, s)
	}
	return out
}

// BasisIn closes everything for the internet that is not named.
type BasisIn struct {
	On bool `json:"on"`
	// Open are doors that stay open for everyone.
	Open    []secapi.DoorKey `json:"open"`
	Except  bool             `json:"except,omitempty"`
	Minutes int              `json:"minutes,omitempty"`
}

func (BasisIn) Object() core.Object { return wallObject }

func (m *Module) basis(c *core.Ctx, in BasisIn, now secapi.Firewall) (secapi.Change, error) {
	out := m.around(c, in.Minutes)
	if len(in.Open) > 100 || in.Minutes < 0 || in.Minutes > 10 {
		return out, fault.Invalid("open", "These are too many doors at once.")
	}
	out.Basis = &in.On
	if !in.On {
		return out, nil
	}
	for _, k := range in.Open {
		d := DoorIn{Proto: k.Proto, Port: k.Port, Who: fw.Everyone}
		if err := d.check(m.now()); err != nil {
			return out, err
		}
		// A door with a rule of its own keeps it.
		if !slices.ContainsFunc(now.Own.Doors, func(x fw.Door) bool { return x.Proto == k.Proto && x.Port == k.Port }) {
			out.Set = append(out.Set, fw.Door{Proto: k.Proto, Port: k.Port, Who: fw.Everyone, From: []netip.Prefix{}})
		}
	}
	return out, nil
}

// Past is an earlier change, which can be the way back.
type Past struct {
	ID     string           `json:"id"`
	At     string           `json:"at"`
	Name   string           `json:"name"`
	Reason string           `json:"reason"`
	State  string           `json:"state"`
	Before *fw.Own          `json:"before,omitempty"`
	After  *fw.Own          `json:"after,omitempty"`
	Old    *secapi.Choice   `json:"old,omitempty"`
	New    *secapi.Choice   `json:"new,omitempty"`
	Doors  []map[string]any `json:"doors"`
}

type historyIn struct {
	Kind string `json:"kind"`
}

type restoreIn struct {
	ID      string `json:"id"`
	Minutes int    `json:"minutes,omitempty"`
}

func (restoreIn) Object() core.Object { return wallObject }

func (m *Module) history(c *core.Ctx, kind string) ([]Past, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id, at, name, reason, state, before, after FROM sec_change WHERE kind = ? ORDER BY at DESC, id LIMIT 50`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Past{}
	for rows.Next() {
		p := Past{Doors: []map[string]any{}}
		var a, b string
		if err := rows.Scan(&p.ID, &p.At, &p.Name, &p.Reason, &p.State, &a, &b); err != nil {
			return nil, err
		}
		if kind == kindSSH {
			err = errors.Join(json.Unmarshal([]byte(a), &p.Old), json.Unmarshal([]byte(b), &p.New))
		} else {
			err = errors.Join(json.Unmarshal([]byte(a), &p.Before), json.Unmarshal([]byte(b), &p.After))
			if err == nil {
				p.Doors = append(p.Doors, differences(*p.Before, *p.After)...)
			}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Module) registerFirewall() {
	read := core.Action{Feature: "SEC-02", Permission: "security.read", Risk: core.View}
	named := func(a core.Action, name string) core.Action { a.Name = name; return a }
	core.Handle(m.k, named(read, "security.firewall.get"), func(c *core.Ctx, _ empty) (Firewall, error) {
		f, err := m.look(c)
		if err != nil {
			return Firewall{}, err
		}
		out := m.view(f, c)
		out.Shared = m.shared()
		names := map[string]string{}
		for i, d := range out.Doors {
			if d.Wish == nil || d.Wish.By == "" {
				continue
			}
			if _, ok := names[d.Wish.By]; !ok {
				if p, err := m.k.IDs.Person(c, d.Wish.By); err == nil {
					names[d.Wish.By] = p.Name
				}
			}
			w := *d.Wish // the helper knows only the identity
			w.By = names[w.By]
			out.Doors[i].Wish = &w
		}
		return out, nil
	})
	core.Handle(m.k, named(read, "security.history"), func(c *core.Ctx, in historyIn) ([]Past, error) {
		if in.Kind != kindFirewall && in.Kind != kindSSH {
			return nil, fault.Invalid("kind", "Choose the firewall or SSH.")
		}
		return m.history(c, in.Kind)
	})
	plan := core.Action{Feature: "SEC-02", Risk: core.View}
	set := core.Action{Feature: "SEC-02", Timeout: 2 * time.Minute}

	door := func(c *core.Ctx, in DoorIn) (secapi.Change, error) {
		if err := in.check(m.now()); err != nil {
			return secapi.Change{}, err
		}
		f, err := m.recent(c, 10*time.Second)
		if err != nil {
			return secapi.Change{}, err
		}
		return m.change(c, in, f)
	}
	core.Handle(m.k, named(plan, "security.firewall.plan"), func(c *core.Ctx, in DoorIn) (secapi.Plan, error) {
		ch, err := door(c, in)
		if err != nil {
			return secapi.Plan{}, err
		}
		_, p, err := m.planned(c, ch, in.Except)
		return p, err
	})
	core.Handle(m.k, named(set, "security.firewall.set"), func(c *core.Ctx, in DoorIn) (Applied, error) {
		ch, err := door(c, in)
		if err != nil {
			return Applied{}, err
		}
		return m.apply(c, ch, in.Reason, in.Except)
	})

	basis := func(c *core.Ctx, in BasisIn) (secapi.Change, error) {
		f, err := m.recent(c, 10*time.Second)
		if err != nil {
			return secapi.Change{}, err
		}
		return m.basis(c, in, f)
	}
	core.Handle(m.k, named(plan, "security.firewall.basis-plan"), func(c *core.Ctx, in BasisIn) (secapi.Plan, error) {
		ch, err := basis(c, in)
		if err != nil {
			return secapi.Plan{}, err
		}
		_, p, err := m.planned(c, ch, in.Except)
		return p, err
	})
	core.Handle(m.k, named(set, "security.firewall.basis"), func(c *core.Ctx, in BasisIn) (Applied, error) {
		ch, err := basis(c, in)
		if err != nil {
			return Applied{}, err
		}
		return m.apply(c, ch, "", in.Except)
	})
	core.Handle(m.k, named(set, "security.firewall.restore"), func(c *core.Ctx, in restoreIn) (Applied, error) {
		var b string
		if m.k.DB().QueryRowContext(c, `SELECT before FROM sec_change WHERE id = ? AND kind = 'firewall' AND state = 'confirmed'`, in.ID).Scan(&b) != nil {
			return Applied{}, fault.NotFound()
		}
		if in.Minutes < 0 || in.Minutes > 10 {
			return Applied{}, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
		}
		ch := m.around(c, in.Minutes)
		ch.Whole = new(fw.Own)
		if err := json.Unmarshal([]byte(b), ch.Whole); err != nil {
			return Applied{}, err
		}
		// Ends that have passed meanwhile would never have been loaded.
		for i, d := range ch.Whole.Doors {
			if d.Until != nil && d.Then != nil && !m.now().Before(*d.Until) {
				ch.Whole.Doors[i].Who, ch.Whole.Doors[i].From, ch.Whole.Doors[i].Until, ch.Whole.Doors[i].Then = d.Then.Who, d.Then.From, nil, nil
			}
		}
		return m.apply(c, ch, "back to an earlier state", false)
	})
}

// tidy ends doors whose time is over and brings a table back that somebody has
// emptied.
func (m *Module) tidy(ctx context.Context) {
	c, cancel := m.system(ctx, "security.firewall.ended", "SEC-02")
	defer cancel()
	t, err := core.Call[secapi.Tidied](c, c.Helper(), secapi.OpFirewallTidy, struct{}{})
	if err != nil {
		m.k.Log.Debug("the firewall was not looked after", "err", err)
		return
	}
	if len(t.Ended) == 0 && !t.Loaded {
		return
	}
	m.forgetLook()
	for _, k := range t.Ended {
		c.EmitFor("firewall.changed", wallObject, core.Data{"door": doorName(k), "port": k.Port, "proto": k.Proto, "who": others, "from": []string{}, "reason": "its time is over"})
	}
	doors := []string{}
	for _, k := range t.Ended {
		doors = append(doors, doorName(k))
	}
	c.Target = wallObject
	if err := c.Record("done", core.Data{"ended": doors, "loaded": t.Loaded}); err != nil {
		m.k.Log.Error("the end of a door is not in the audit log", "err", err)
	}
}

// lookAtDoors keeps the picture fresh for the alerts and the checks.
func (m *Module) lookAtDoors(ctx context.Context) {
	c, cancel := m.system(ctx, "security.firewall.get", "SEC-02")
	defer cancel()
	if _, err := m.look(c); err != nil {
		m.k.Log.Debug("the doors were not looked at", "err", err)
	}
}

var hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?)+$`)
