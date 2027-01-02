package cld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/sec"
)

// Who gets to a door, as far as one guard is concerned.
const (
	everyone = "everyone"
	list     = "list"
	nobody   = "nobody"
	unknown  = "unknown"
)

const (
	wallFor  = 30 * time.Second // so long a look at the provider counts
	waitFor  = 3 * time.Minute  // for the confirmation of a change that closes a way in
	mostPast = 50
)

var (
	busy  = fault.New(409, "CLD-WAITING", "Another change of the outer firewall waits for its confirmation.", "Confirm it or take it back first.")
	all4  = netip.MustParsePrefix("0.0.0.0/0")
	all6  = netip.MustParsePrefix("::/0")
	world = []netip.Prefix{all4, all6}
)

// Door is one door with both guards, in the order of the way.
type Door struct {
	Proto   string     `json:"proto"`
	Port    int        `json:"port"`
	Program string     `json:"program"`
	Kind    ports.Kind `json:"kind"`
	Listens bool       `json:"listens"`
	// Outer is the guard of the provider, Inner the one of the server.
	Outer string `json:"outer"`
	Inner string `json:"inner"`
	// From are the networks that the provider lets in, if it is a list.
	From []string `json:"from"`
	// Clash: outer (only the provider lets visitors in) or inner (only the
	// server does).
	Clash string `json:"clash,omitempty"`
	// Wide: everybody may try a door for managing the server.
	Wide bool `json:"wide"`
}

// Past is one change with the rules before and after.
type Past struct {
	ID      string   `json:"id"`
	At      string   `json:"at"`
	Name    string   `json:"name"`
	Reason  string   `json:"reason"`
	Group   string   `json:"group"`
	Door    string   `json:"door"`
	Before  []string `json:"before"`
	After   []string `json:"after"`
	Until   string   `json:"until,omitempty"`
	Ends    string   `json:"ends,omitempty"`
	State   string   `json:"state"`
	Trouble string   `json:"trouble,omitempty"`
}

// Outer is the whole page.
type Outer struct {
	Linked   bool   `json:"linked"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// Problem: why the provider could not be asked. Then nothing is claimed
	// about the outer guard.
	Problem *fault.Fault `json:"problem,omitempty"`
	At      string       `json:"at,omitempty"`
	Wall    *cloud.Wall  `json:"wall,omitempty"`
	// InnerProblem: why the own firewall is not known.
	InnerProblem *fault.Fault `json:"innerProblem,omitempty"`
	Doors        []Door       `json:"doors"`
	// Shared is CLD-03-E1 for groups that other machines use as well.
	Shared []*fault.Fault `json:"shared"`
	Past   []Past         `json:"past"`
	Mine   string         `json:"mine,omitempty"`
}

// DoorIn is the wish for one door at the provider.
type DoorIn struct {
	Proto string         `json:"proto"`
	Port  int            `json:"port"`
	Who   string         `json:"who"` // everyone, list, nobody
	From  []netip.Prefix `json:"from"`
	Until *time.Time     `json:"until,omitempty"`
	// Group is where the rule is written; empty if there is only one.
	Group  string `json:"group,omitempty"`
	Shared bool   `json:"shared,omitempty"` // it is known that other machines follow
	Except bool   `json:"except,omitempty"` // add the addresses that would be shut out
	Reason string `json:"reason,omitempty"`
}

func doorName(proto string, port int) string { return strconv.Itoa(port) + "/" + proto }

func (in DoorIn) Object() core.Object {
	return core.Object{Kind: "cloud-firewall", ID: doorName(in.Proto, in.Port), Name: doorName(in.Proto, in.Port)}
}

func (in *DoorIn) check(now time.Time) error {
	if in.Proto != "tcp" && in.Proto != "udp" {
		return fault.Invalid("proto", "Choose TCP or UDP.")
	}
	if in.Port < 1 || in.Port > 65535 {
		return fault.Invalid("port", "Choose a port from 1 to 65535.")
	}
	switch in.Who {
	case everyone, nobody:
		if len(in.From) > 0 {
			return fault.Invalid("from", "Networks belong to the choice “chosen addresses”.")
		}
	case list:
		if len(in.From) == 0 || len(in.From) > 50 {
			return fault.Invalid("from", "Enter 1 to 50 networks.")
		}
	default:
		return fault.Invalid("who", "Choose everyone, chosen addresses or nobody.")
	}
	for i, p := range in.From {
		if !p.IsValid() || p.Addr().Zone() != "" {
			return fault.Invalid("from", "This is not a network.")
		}
		in.From[i] = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
		if !in.From[i].IsValid() {
			return fault.Invalid("from", "This is not a network.")
		}
		if in.From[i].Bits() == 0 {
			return fault.Invalid("from", "This network is the whole internet. Choose “everyone” if you want that.")
		}
	}
	if in.Until != nil {
		if in.Who == nobody {
			return fault.Invalid("until", "Only an open door can have an end.")
		}
		if d := in.Until.Sub(now); d < 5*time.Minute || d > 366*24*time.Hour {
			return fault.Invalid("until", "Choose a time between five minutes and one year.")
		}
	}
	if len([]rune(in.Reason)) > 200 || strings.ContainsFunc(in.Reason, unicode.IsControl) {
		return fault.Invalid("reason", "Use at most 200 characters in one line.")
	}
	return nil
}

// ---- Judging rules ------------------------------------------------------------------

func covers(r cloud.Rule, proto string, port int) bool {
	return r.Proto == "all" || r.Proto == proto && r.From <= port && port <= r.To
}

// outer says who gets past the provider to one door, and from where.
func outer(w *cloud.Wall, proto string, port int) (who string, from []string) {
	from = []string{}
	if w == nil {
		return unknown, from
	}
	if w.Open {
		return everyone, from
	}
	who = nobody
	for _, g := range w.Groups {
		for _, r := range g.Rules {
			if !covers(r, proto, port) {
				continue
			}
			if who == nobody && len(r.Sources)+len(r.Others) > 0 {
				who = list
			}
			for _, p := range r.Sources {
				if p.Bits() == 0 {
					who = everyone
				} else if !slices.Contains(from, p.String()) {
					from = append(from, p.String())
				}
			}
			for _, o := range r.Others {
				if !slices.Contains(from, o) {
					from = append(from, o)
				}
			}
		}
	}
	return who, from
}

// lets tells whether one address gets past the provider.
func lets(w *cloud.Wall, a netip.Addr, proto string, port int) bool {
	if w.Open {
		return true
	}
	for _, g := range w.Groups {
		for _, r := range g.Rules {
			if covers(r, proto, port) && slices.ContainsFunc(r.Sources, func(p netip.Prefix) bool { return p.Contains(a) }) {
				return true
			}
		}
	}
	return false
}

var innerWords = map[string]string{"yes": everyone, "no": nobody, "unknown": unknown}

// managing tells whether a door is one for managing the server.
func managing(d Door, in *sec.Inside) bool {
	return in != nil && slices.Contains(in.SSH, d.Port) && d.Proto == "tcp" || d.Kind.Class == ports.Database || d.Kind.Class == ports.Engine || d.Port == 22 || d.Port == 3389
}

// both joins the two guards. Without one of them its side is unknown.
func both(w *cloud.Wall, in *sec.Inside) []Door {
	out := []Door{}
	add := func(d Door) {
		if slices.ContainsFunc(out, func(x Door) bool { return x.Proto == d.Proto && x.Port == d.Port }) {
			return
		}
		d.Outer, d.From = outer(w, d.Proto, d.Port)
		if d.Listens && d.Inner != unknown && d.Outer != unknown {
			switch {
			case d.Inner == everyone && d.Outer == nobody:
				d.Clash = "inner"
			case d.Inner == nobody && d.Outer != nobody:
				d.Clash = "outer"
			}
		}
		d.Wide = d.Outer == everyone && d.Inner != nobody && managing(d, in)
		out = append(out, d)
	}
	rest := unknown
	if in != nil {
		rest = innerWords[in.Rest]
		for _, x := range in.Doors {
			if x.Inside {
				continue // it answers to the server itself and has no guard
			}
			d := Door{Proto: x.Proto, Port: x.Port, Program: x.Program, Kind: x.Kind, Listens: x.Listens, Inner: innerWords[x.World()]}
			if d.Inner == nobody && (x.Reach.Who == "private" || x.Reach.Who == list) {
				d.Inner = list
			}
			add(d)
		}
	}
	if w != nil {
		for _, g := range w.Groups {
			for _, r := range g.Rules {
				if (r.Proto == "tcp" || r.Proto == "udp") && r.From == r.To && r.From > 0 {
					add(Door{Proto: r.Proto, Port: r.From, Kind: ports.KindOf("", r.From), Inner: rest})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b Door) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Proto, b.Proto)
	})
	return out
}

func sayRules(l []cloud.Rule) []string {
	out := []string{}
	for _, r := range l {
		s := r.Proto
		if r.Proto == "tcp" || r.Proto == "udp" {
			s = strconv.Itoa(r.From)
			if r.To != r.From {
				s += "-" + strconv.Itoa(r.To)
			}
			s += "/" + r.Proto
		}
		f := []string{}
		for _, p := range r.Sources {
			f = append(f, p.String())
		}
		out = append(out, s+" from "+strings.Join(append(f, r.Others...), ", "))
	}
	return out
}

// ---- Looking --------------------------------------------------------------------------

func (m *Module) saw(w cloud.Wall) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wall, m.wallAt = &w, m.now()
}

func (m *Module) forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wall = nil
}

func (m *Module) look(ctx context.Context, age time.Duration) (*cloud.Wall, time.Time, error) {
	m.mu.Lock()
	w, at := m.wall, m.wallAt
	m.mu.Unlock()
	if w != nil && m.now().Sub(at) < age {
		return w, at, nil
	}
	x, err := m.access(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	n, err := call[cloud.Wall](ctx, m, cloud.OpWall, x)
	if err != nil {
		return nil, time.Time{}, err
	}
	m.saw(n)
	return &n, m.now(), nil
}

func (m *Module) own(c *core.Ctx) (*sec.Inside, error) {
	s, ok := m.walls()
	if !ok {
		return nil, fault.Unavailable("The Security Center")
	}
	in, err := s.InsideOf(c)
	if err != nil {
		return nil, err
	}
	return &in, nil
}

func sharedFault(g cloud.Group) *fault.Fault {
	f := *fault.Spec("CLD-03-E1").WithStatus(409)
	switch {
	case g.Machines < 0:
		f.Message = "This group of rules may also be used by other machines."
	case g.Machines == 1:
		f.Message = "This group of rules is also used by 1 other machine."
	default:
		f.Message = fmt.Sprintf("This group of rules is also used by %d other machines.", g.Machines)
	}
	return f.With("group", g.ID).With("name", g.Name).With("machines", g.Machines)
}

func (m *Module) page(c *core.Ctx, _ empty) (Outer, error) {
	p := providerOf(m.hard())
	out := Outer{Provider: p, Name: names[p], Doors: []Door{}, Shared: []*fault.Fault{}, Past: []Past{}}
	l, err := m.link(c)
	if err != nil {
		return out, err
	}
	if l != nil {
		out.Linked, out.Provider, out.Name = true, l.Provider, l.Name
		w, at, err := m.look(c, wallFor)
		if err != nil {
			out.Problem = fault.From(err)
		} else {
			out.Wall, out.At = w, core.FormatTime(at)
			for _, g := range w.Groups {
				if g.Machines != 0 {
					out.Shared = append(out.Shared, sharedFault(g))
				}
			}
		}
	}
	in, err := m.own(c)
	if err != nil {
		out.InnerProblem = fault.From(err)
	} else if len(in.Mine) > 0 {
		out.Mine = in.Mine[0].String()
	}
	out.Doors = both(out.Wall, in)
	out.Past, err = m.past(c, `ORDER BY at DESC LIMIT `+strconv.Itoa(mostPast))
	return out, err
}

func (m *Module) past(ctx context.Context, where string, args ...any) ([]Past, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, at, name, reason, group_name, door, before, after, until, ends, state, trouble FROM cld_change `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Past{}
	for rows.Next() {
		var p Past
		var a, b string
		if err := rows.Scan(&p.ID, &p.At, &p.Name, &p.Reason, &p.Group, &p.Door, &a, &b, &p.Until, &p.Ends, &p.State, &p.Trouble); err != nil {
			return nil, err
		}
		var x, y []cloud.Rule
		if err := errors.Join(json.Unmarshal([]byte(a), &x), json.Unmarshal([]byte(b), &y)); err != nil {
			return nil, err
		}
		p.Before, p.After = sayRules(x), sayRules(y)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Module) pending(ctx context.Context) bool {
	var n int
	_ = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM cld_change WHERE state IN ('sending','waiting')`).Scan(&n)
	return n > 0
}

// ---- Planning ---------------------------------------------------------------------------

// Plan says beforehand what a change does.
type Plan struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	// Shared is CLD-03-E1 if other machines follow.
	Shared *fault.Fault `json:"shared,omitempty"`
	Before []string     `json:"before"`
	After  []string     `json:"after"`
	// Lost are own addresses that would be shut out from a way in.
	Lost []string `json:"lost"`
	// Wider are rules for several doors that stay, so the door is open all the
	// same. NOVA does not split them.
	Wider []string `json:"wider"`
	// Waits: the change returns by itself unless somebody confirms it.
	Waits bool `json:"waits"`

	group    cloud.Group
	rules    []cloud.Rule
	mark     string
	lost     []netip.Addr
	narrower bool
}

// changed are the rules of a group after the wish for one door.
func changed(l []cloud.Rule, in DoorIn) (out []cloud.Rule, wider []cloud.Rule) {
	for _, r := range l {
		exact := r.Proto == in.Proto && r.From == in.Port && r.To == in.Port
		switch {
		case !exact:
			if covers(r, in.Proto, in.Port) {
				wider = append(wider, r)
			}
			out = append(out, r)
		case len(r.Others) > 0:
			// Another group or a label of the provider is no network and stays.
			r.Sources = []netip.Prefix{}
			wider = append(wider, r)
			out = append(out, r)
		}
	}
	if in.Who != nobody {
		from := in.From
		if in.Who == everyone {
			from = world
		}
		from = slices.Clone(from)
		slices.SortFunc(from, netip.Prefix.Compare)
		note := "NOVA"
		if t := strings.TrimSpace(in.Reason); t != "" {
			note += ": " + t
		}
		out = append(out, cloud.Rule{Proto: in.Proto, From: in.Port, To: in.Port, Sources: slices.Compact(from), Others: []string{}, Note: note})
	}
	return out, wider
}

func with(w *cloud.Wall, group string, rules []cloud.Rule) *cloud.Wall {
	n := *w
	n.Groups = slices.Clone(w.Groups)
	for i := range n.Groups {
		if n.Groups[i].ID == group {
			n.Groups[i].Rules = rules
		}
	}
	return &n
}

func (m *Module) plan(c *core.Ctx, in *DoorIn) (Plan, error) {
	p := Plan{Before: []string{}, After: []string{}, Lost: []string{}, Wider: []string{}}
	if err := in.check(m.now()); err != nil {
		return p, err
	}
	w, _, err := m.look(c, 0)
	if err != nil {
		return p, err
	}
	if w.Open {
		return p, fault.New(409, "CLD-NO-WALL", "This server has no firewall at the provider, so every door is open there.", "Make one in the console of the provider and give it to this server. NOVA can change it afterwards.")
	}
	i := slices.IndexFunc(w.Groups, func(g cloud.Group) bool { return g.ID == in.Group || in.Group == "" && len(w.Groups) == 1 })
	if i < 0 {
		return p, fault.Invalid("group", "Choose the group of rules that you want to change.")
	}
	p.group, p.mark = w.Groups[i], w.Mark
	p.Group, p.Name = p.group.ID, p.group.Name
	if p.group.Machines != 0 {
		p.Shared = sharedFault(p.group)
	}
	inner, err := m.own(c)
	if err != nil {
		// Without it NOVA cannot tell whether somebody would be shut out.
		return p, err
	}
	calc := func() {
		var wide []cloud.Rule
		p.rules, wide = changed(p.group.Rules, *in)
		p.Wider = sayRules(wide)
		after := with(w, p.Group, p.rules)
		p.lost = nil
		look := func(addrs []netip.Addr, doors []int) {
			for _, a := range addrs {
				if a = a.Unmap(); a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || slices.Contains(p.lost, a) {
					continue // it does not come past the provider
				}
				for _, d := range doors {
					if in.Proto == "tcp" && d == in.Port && lets(w, a, "tcp", d) && !lets(after, a, "tcp", d) {
						p.lost = append(p.lost, a)
						break
					}
				}
			}
		}
		look(inner.Peers, inner.SSH)
		look(inner.Mine, inner.Web)
		before, _ := outer(w, in.Proto, in.Port)
		p.narrower = in.Proto == "tcp" && before != nobody && (slices.Contains(inner.SSH, in.Port) || slices.Contains(inner.Web, in.Port))
	}
	calc()
	if in.Except && len(p.lost) > 0 {
		for _, a := range p.lost {
			in.From = append(in.From, netip.PrefixFrom(a, a.BitLen()))
		}
		in.Who = list
		calc()
	}
	for _, a := range p.lost {
		p.Lost = append(p.Lost, a.String())
	}
	p.Before, p.After, p.Waits = sayRules(p.group.Rules), sayRules(p.rules), p.narrower
	return p, nil
}

// ---- Changing ---------------------------------------------------------------------------

func (m *Module) change(c *core.Ctx, in DoorIn) (Past, error) {
	if m.pending(c) {
		return Past{}, busy
	}
	p, err := m.plan(c, &in)
	if err != nil {
		return Past{}, err
	}
	if p.Shared != nil && !in.Shared {
		return Past{}, p.Shared
	}
	if len(p.lost) > 0 {
		return Past{}, fault.New(409, "CLD-LOCKED-OUT", "You would shut yourself out with this change.", "Add your own address as an exception.").With("lost", p.Lost)
	}
	ends := ""
	if in.Until != nil {
		ends = core.FormatTime(*in.Until)
	}
	return m.write(c, p.group, p.mark, p.rules, in.Object().Name, strings.TrimSpace(in.Reason), ends, p.narrower)
}

// write has the sender carry out a change. Its record exists before, so that
// it can be taken back even if Core ends in the middle.
func (m *Module) write(c *core.Ctx, g cloud.Group, mark string, rules []cloud.Rule, door, reason, ends string, waits bool) (Past, error) {
	x, err := m.access(c)
	if err != nil {
		return Past{}, err
	}
	a, err := json.Marshal(some(g.Rules))
	if err != nil {
		return Past{}, err
	}
	b, err := json.Marshal(some(rules))
	if err != nil {
		return Past{}, err
	}
	id, who, name := core.NewID(), "", "NOVA"
	if c.Person != nil {
		who, name = c.Person.ID, c.Person.Name
	}
	until := ""
	if waits {
		until = core.FormatTime(m.now().Add(waitFor))
	}
	c.Note("group", g.Name)
	c.Note("before", sayRules(g.Rules))
	c.Note("after", sayRules(rules))
	keep := context.WithoutCancel(c)
	if _, err := m.k.Records.Exec(keep, `INSERT INTO cld_change (id,at,person,name,reason,grp,group_name,door,before,after,until,ends,state) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,'sending')`,
		id, core.FormatTime(m.now()), who, name, reason, g.ID, g.Name, door, string(a), string(b), until, ends); err != nil {
		return Past{}, err
	}
	w, err := call[cloud.Wall](c, m, cloud.OpChange, cloud.ChangeIn{Access: x, Group: g.ID, Mark: mark, Rules: some(rules)})
	m.forget()
	if err != nil {
		// Whether a part of it was done is only known by looking.
		state, why := "broken", fault.From(err).Message
		if now, _, e := m.look(keep, 0); e == nil {
			if now.Mark == mark {
				state = "returned"
			}
		}
		_, e := m.k.Records.Exec(keep, `UPDATE cld_change SET state=?, trouble=? WHERE id=?`, state, why, id)
		return Past{}, errors.Join(err, e)
	}
	m.saw(w)
	state := "done"
	if waits {
		state = "waiting"
	}
	// The proof for a change has to be younger than its effect, not its start.
	if waits {
		until = core.FormatTime(m.now().Add(waitFor))
	}
	if _, err := m.k.Records.Exec(keep, `UPDATE cld_change SET state=?, at=?, until=? WHERE id=?`, state, core.FormatTime(m.now()), until, id); err != nil {
		return Past{}, err
	}
	m.tell(c, g, door, rules)
	l, err := m.past(keep, `WHERE id=?`, id)
	if err != nil || len(l) != 1 {
		return Past{}, errors.Join(err, errors.New("cld: the change has no record"))
	}
	return l[0], nil
}

func some[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func (m *Module) tell(c *core.Ctx, g cloud.Group, door string, rules []cloud.Rule) {
	from := []string{}
	proto, port := "", 0
	if p, t, ok := strings.Cut(door, "/"); ok {
		port, _ = strconv.Atoi(p)
		proto = t
	}
	for _, r := range rules {
		if r.Proto == proto && r.From == port && r.To == port {
			for _, p := range r.Sources {
				from = append(from, p.String())
			}
		}
	}
	c.EmitFor("cloud.firewall-changed", core.Object{Kind: "cloud-firewall", ID: g.ID, Name: g.Name}, core.Data{"door": door, "source": from, "group": g.Name})
}

type idIn struct {
	ID   string `json:"id"`
	Door string `json:"door"`
}

func (in idIn) Object() core.Object {
	return core.Object{Kind: "cloud-firewall", ID: in.ID, Name: in.Door}
}

type row struct {
	id, grp, group, door string
	before, after        []cloud.Rule
	at, until, ends      string
	state                string
}

func (m *Module) rows(ctx context.Context, where string, args ...any) ([]row, error) {
	q, err := m.k.DB().QueryContext(ctx, `SELECT id, grp, group_name, door, before, after, at, until, ends, state FROM cld_change WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	var out []row
	for q.Next() {
		var x row
		var a, b string
		if err := q.Scan(&x.id, &x.grp, &x.group, &x.door, &a, &b, &x.at, &x.until, &x.ends, &x.state); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(a), &x.before), json.Unmarshal([]byte(b), &x.after)); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, q.Err()
}

// exact tells whether a rule is about one door only.
func exact(r cloud.Rule, door string) bool {
	return (r.Proto == "tcp" || r.Proto == "udp") && r.From == r.To && doorName(r.Proto, r.From) == door
}

// returned are the present rules with one door as it was before a change.
// Everything that somebody did at other doors meanwhile stays.
func returned(now, before []cloud.Rule, door string) []cloud.Rule {
	out := []cloud.Rule{}
	for _, r := range now {
		if !exact(r, door) {
			out = append(out, r)
		}
	}
	for _, r := range before {
		if exact(r, door) {
			out = append(out, r)
		}
	}
	return out
}

func sameRules(a, b []cloud.Rule) bool {
	x, y := sayRules(a), sayRules(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// back brings one door back to what it was before a change.
func (m *Module) back(c *core.Ctx, x row, state string) error {
	w, _, err := m.look(c, 0)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(w.Groups, func(g cloud.Group) bool { return g.ID == x.grp })
	if i < 0 {
		return fault.New(409, "CLD-GROUP-GONE", "This group of rules does not belong to the server any more.", "Look at the rules in the console of the provider.")
	}
	g := w.Groups[i]
	rules := returned(g.Rules, x.before, x.door)
	c.Note("group", g.Name)
	c.Note("before", sayRules(g.Rules))
	c.Note("after", sayRules(rules))
	if !sameRules(g.Rules, rules) {
		a, err := m.access(c)
		if err != nil {
			return err
		}
		n, err := call[cloud.Wall](c, m, cloud.OpChange, cloud.ChangeIn{Access: a, Group: g.ID, Mark: w.Mark, Rules: rules})
		m.forget()
		if err != nil {
			return err
		}
		m.saw(n)
		m.tell(c, g, x.door, rules)
	}
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `UPDATE cld_change SET state=?, trouble='' WHERE id=?`, state, x.id)
	return err
}

// expire takes back what nobody has confirmed, and closes doors whose time is
// over. What fails is tried again and says so on the page.
func (m *Module) expire(ctx context.Context) {
	now := core.FormatTime(m.now())
	l, err := m.rows(ctx, `state='waiting' AND until<>'' AND until<=? OR state='sending' AND at<? OR state IN ('done','waiting') AND ends<>'' AND ends<=?`,
		now, core.FormatTime(m.now().Add(-2*time.Minute)), now)
	if err != nil {
		m.k.Log.Error("changes of the outer firewall could not be read", "err", err)
		return
	}
	for _, x := range l {
		if last := m.state(ctx, "tried "+x.id); last != "" {
			if t, err := time.Parse(time.RFC3339Nano, last); err == nil && m.now().Sub(t) < time.Minute {
				continue
			}
		}
		state := "returned"
		if x.state == "done" || x.ends != "" && x.ends <= now {
			state = "ended"
		}
		work, cancel := context.WithTimeout(ctx, time.Minute)
		c := m.k.System(work, "cloud.firewall.returned", "CLD-03")
		c.Target = core.Object{Kind: "cloud-firewall", ID: x.grp, Name: x.group}
		err := m.back(c, x, state)
		d := core.Data{"door": x.door, "group": x.group, "state": state}
		if err != nil {
			_ = m.setState(ctx, "tried "+x.id, now)
			_, _ = m.k.Records.Exec(ctx, `UPDATE cld_change SET trouble=? WHERE id=?`, fault.From(err).Message, x.id)
			d["error"] = fault.From(err).Code
			_ = c.Record("failed", d)
		} else {
			_, _ = m.k.Records.Exec(ctx, `DELETE FROM cld_state WHERE key=?`, "tried "+x.id)
			_ = c.Record("done", d)
		}
		cancel()
	}
}

type ownIn struct {
	Group string `json:"group"`
	Name  string `json:"name"` // of the shared group, as the list shows it
}

func (in ownIn) Object() core.Object {
	return core.Object{Kind: "cloud-firewall", ID: in.Group, Name: in.Name}
}

func (m *Module) doors() {
	core.Handle(m.k, core.Action{Name: "cloud.firewall.get", Feature: "CLD-03", Risk: core.View, Timeout: time.Minute}, m.page)
	core.Handle(m.k, core.Action{Name: "cloud.firewall.plan", Feature: "CLD-03", Risk: core.View, Timeout: time.Minute}, func(c *core.Ctx, in DoorIn) (Plan, error) { return m.plan(c, &in) })
	core.Handle(m.k, core.Action{Name: "cloud.firewall.set", Feature: "CLD-03", Timeout: 2 * time.Minute}, m.change)
	core.Handle(m.k, core.Action{Name: "cloud.firewall.own", Feature: "CLD-03", Timeout: 2 * time.Minute}, func(c *core.Ctx, in ownIn) (empty, error) {
		if m.pending(c) {
			return empty{}, busy
		}
		w, _, err := m.look(c, 0)
		if err != nil {
			return empty{}, err
		}
		i := slices.IndexFunc(w.Groups, func(g cloud.Group) bool { return g.ID == in.Group && g.Name == in.Name })
		if i < 0 {
			return empty{}, fault.Invalid("group", "This group of rules does not belong to this server.")
		}
		if w.Groups[i].Machines == 0 {
			return empty{}, fault.New(409, "CLD-OWN-ALREADY", "Only this server uses this group.", "You can change its rules.")
		}
		x, err := m.access(c)
		if err != nil {
			return empty{}, err
		}
		name := "nova-" + strings.ToLower(strings.TrimPrefix(x.Server, "i-")) + "-" + m.now().UTC().Format("20060102150405")
		c.Note("group", in.Name)
		c.Note("new", name)
		n, err := call[cloud.Wall](c, m, cloud.OpOwn, cloud.OwnIn{Access: x, Group: in.Group, Mark: w.Mark, Name: name})
		m.forget()
		if err != nil {
			return empty{}, err
		}
		m.saw(n)
		c.Emit("cloud.firewall-changed", core.Data{"door": "all", "source": []string{}, "group": name})
		return empty{}, nil
	})
	core.Handle(m.k, core.Action{Name: "cloud.firewall.back", Feature: "CLD-03", Timeout: 2 * time.Minute}, func(c *core.Ctx, in idIn) (empty, error) {
		l, err := m.rows(c, `id=? AND door=? AND state IN ('done','ended','returned','broken')`, in.ID, in.Door)
		if err != nil {
			return empty{}, err
		}
		if len(l) != 1 {
			return empty{}, fault.NotFound()
		}
		if m.pending(c) {
			return empty{}, busy
		}
		w, _, err := m.look(c, 0)
		if err != nil {
			return empty{}, err
		}
		x := l[0]
		i := slices.IndexFunc(w.Groups, func(g cloud.Group) bool { return g.ID == x.grp })
		if i < 0 {
			return empty{}, fault.New(409, "CLD-GROUP-GONE", "This group of rules does not belong to the server any more.", "Look at the rules in the console of the provider.")
		}
		// The way back is a change like any other: nobody may be shut out.
		rules := returned(w.Groups[i].Rules, x.before, x.door)
		if err := m.safe(c, w, x.grp, rules); err != nil {
			return empty{}, err
		}
		_, err = m.write(c, w.Groups[i], w.Mark, rules, x.door, "Back to the rules before", "", m.vital(c, x.door))
		return empty{}, err
	})
	// Neither needs a fresh identity: one keeps what was decided with it, the
	// other gives back the state from before.
	settle := core.Action{Feature: "CLD-03", Risk: core.Change, Fresh: core.No, Timeout: 2 * time.Minute}
	settle.Name = "cloud.firewall.confirm"
	core.Handle(m.k, settle, func(c *core.Ctx, in idIn) (empty, error) {
		x, err := m.waits(c, in)
		if err != nil {
			return empty{}, err
		}
		if err := m.proven(c, x); err != nil {
			return empty{}, err
		}
		_, err = m.k.Records.Exec(c, `UPDATE cld_change SET state='done' WHERE id=? AND state='waiting'`, x.id)
		return empty{}, err
	})
	settle.Name = "cloud.firewall.take-back"
	core.Handle(m.k, settle, func(c *core.Ctx, in idIn) (empty, error) {
		x, err := m.waits(c, in)
		if err != nil {
			return empty{}, err
		}
		return empty{}, m.back(c, x, "returned")
	})
}

func (m *Module) waits(c *core.Ctx, in idIn) (row, error) {
	l, err := m.rows(c, `id=? AND state='waiting'`, in.ID)
	if err != nil {
		return row{}, err
	}
	if len(l) != 1 {
		return row{}, fault.NotFound()
	}
	c.Note("door", l[0].door)
	return l[0], nil
}

// proven demands a way in that began after the change. Connections from
// before go on at most providers although no new one is possible.
func (m *Module) proven(c *core.Ctx, x row) error {
	t, err := time.Parse(time.RFC3339Nano, x.at)
	if err != nil {
		return err
	}
	if c.Session != nil && c.Meta.Public {
		var at string
		if u, ok := core.Use[interface {
			SessionBegan(ctx context.Context, id string) (time.Time, error)
		}](m.k, "iam"); ok {
			if s, err := u.SessionBegan(c, c.Session.ID); err == nil && s.After(t) {
				at = core.FormatTime(s)
			}
		}
		if at != "" {
			c.Note("proof", "a new sign-in")
			return nil
		}
	}
	if s, ok := m.walls(); ok {
		if in, err := s.CameIn(c, t); err == nil && in {
			c.Note("proof", "a new connection by SSH")
			return nil
		}
	}
	return fault.New(409, "CLD-NOT-PROVEN", "Nobody has come in since the change.", "Open a new SSH connection, or sign in to NOVA in a private window and confirm there. Otherwise the old rules return.")
}

func (m *Module) vital(c *core.Ctx, door string) bool {
	in, err := m.own(c)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(slices.Concat(in.SSH, in.Web), func(p int) bool { return doorName("tcp", p) == door })
}

func (m *Module) safe(c *core.Ctx, w *cloud.Wall, group string, rules []cloud.Rule) error {
	in, err := m.own(c)
	if err != nil {
		return err
	}
	after, lost := with(w, group, rules), []string{}
	look := func(addrs []netip.Addr, doors []int) {
		for _, a := range addrs {
			a = a.Unmap()
			for _, d := range doors {
				if !a.IsPrivate() && !a.IsLoopback() && lets(w, a, "tcp", d) && !lets(after, a, "tcp", d) && !slices.Contains(lost, a.String()) {
					lost = append(lost, a.String())
				}
			}
		}
	}
	look(in.Peers, in.SSH)
	look(in.Mine, in.Web)
	if len(lost) > 0 {
		return fault.New(409, "CLD-LOCKED-OUT", "You would shut yourself out with this change.", "Add your own address as an exception.").With("lost", lost)
	}
	return nil
}

// ---- For other modules --------------------------------------------------------------------

// Reach tells who gets past the provider to a door: everyone, list, nobody,
// or unknown without a link. It uses the last look of up to five minutes.
func (m *Module) Reach(ctx context.Context, proto string, port int) string {
	w, _, err := m.look(ctx, 5*time.Minute)
	if err != nil {
		return unknown
	}
	who, _ := outer(w, proto, port)
	return who
}

// Newer has the description service answer only to the protected question
// (SEC-17). The caller is a critical action of the Security Center.
func (m *Module) Newer(c *core.Ctx) error {
	if c.Action.Risk < core.Critical || c.Action.Fresh != core.Yes {
		return fault.New(500, "CLD-WEAK-ACTION", "This action may not change the machine.", "")
	}
	x, err := m.access(c)
	if err != nil {
		return err
	}
	if _, err := call[cloud.None](c, m, cloud.OpNewer, x); err != nil {
		return err
	}
	m.ask(c)
	return nil
}
