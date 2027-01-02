package nets

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/net/cards"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/names"
	worker "github.com/nova-desktop/nova/internal/worker/net"
)

// Uses of an address. The words belong to the interface.
const (
	usePublic     = "public"     // visitors reach it, programs can bind to it
	useOutside    = "outside"    // visitors reach it, but no card here has it
	usePrivate    = "private"    // other machines of the same network
	useTunnel     = "tunnel"     // members of a private network such as Tailscale
	useContainers = "containers" // only containers of this server
	usePassing    = "passing"    // for own connections, and gone after some days
)

// Address is one address and what it is good for.
type Address struct {
	Address string `json:"address"`
	Bits    int    `json:"bits,omitempty"`
	Card    string `json:"card,omitempty"`
	Family  int    `json:"family"` // 4 or 6
	Use     string `json:"use"`
	// Changes: at the next stop of the machine another one may take its place.
	// yes: known; maybe: usual at this provider unless a fixed one was reserved.
	Changes string `json:"changes,omitempty"`
	// Nova: this server is known to NOVA under this address.
	Nova bool `json:"nova"`
	// Inner is the address to which the provider passes its visitors on.
	Inner string `json:"inner,omitempty"`
}

// Card is a network card with everything that is known about it.
type Card struct {
	cards.More
	Kind     string   `json:"kind"` // tailscale, wireguard, tunnel, containers or network
	Up       bool     `json:"up"`
	Internet bool     `json:"internet"` // the way to the internet leads through it
	Devices  []string `json:"devices"`  // neighbours seen there lately
}

// Hint is a finding. The sentence belongs to the interface.
type Hint struct {
	ID   string    `json:"id"`
	Tone string    `json:"tone"` // info, warning
	Data core.Data `json:"data"`
}

// Overview is the page Connections and addresses.
type Overview struct {
	Host      string    `json:"host"`
	Addresses []Address `json:"addresses"`
	Cards     []Card    `json:"cards"`
	Folded    int       `json:"folded"` // cards that are left out
	Servers   []string  `json:"servers"`
	Search    []string  `json:"search"`
	Provider  string    `json:"provider,omitempty"`
	// Path is the last test of the way to the internet. Absent before the first.
	Path  *Path  `json:"path,omitempty"`
	Hints []Hint `json:"hints"`
}

// Path is the way to the internet as it was tested, not as it is set.
type Path struct {
	At string     `json:"at"`
	V4 cards.Path `json:"v4"`
	V6 cards.Path `json:"v6"`
	// Inward6: yes if somebody from outside is connected over the newer family
	// now; otherwise nobody can know it from here.
	Inward6 string       `json:"inward6"`
	V4Seen  []string     `json:"v4Seen"` // public addresses as others see them
	V6Seen  []string     `json:"v6Seen"`
	Behind  bool         `json:"behind"` // somebody in front of the server translates
	Asked   bool         `json:"asked"`  // false if looking from outside is switched off
	Problem *fault.Fault `json:"problem,omitempty"`
}

type pathState struct {
	Path
	at time.Time
}

type showIn struct {
	Show string `json:"show"` // important (start) or all
}

func (in *showIn) check() error {
	if in.Show == "" {
		in.Show = "important"
	}
	if in.Show != "important" && in.Show != "all" {
		return fault.Invalid("show", "Choose the important ones or all.")
	}
	return nil
}

func (m *Module) registerAddresses() {
	core.Handle(m.k, core.Action{Name: "network.get", Feature: "NET-01"}, m.overview)
	core.Handle(m.k, core.Action{Name: "network.path", Feature: "NET-01", Timeout: 20 * time.Second}, m.tested)
}

func (m *Module) overview(c *core.Ctx, in showIn) (out Overview, err error) {
	out = Overview{Addresses: []Address{}, Cards: []Card{}, Servers: []string{}, Search: []string{}, Hints: []Hint{}}
	if err := in.check(); err != nil {
		return out, err
	}
	var facts cards.Facts
	var seen names.Cards
	var bad error
	var wg sync.WaitGroup
	wg.Go(func() { facts, err = core.Call[cards.Facts](c, c.Worker(), worker.OpFacts, struct{}{}) })
	wg.Go(func() { seen, bad = m.cards(c) })
	wg.Wait()
	if err != nil {
		return out, err
	}
	if bad != nil { // the cards are still there, without their kinds
		m.k.Log.Warn("the part for names did not list the cards", "err", bad)
	}
	out.Host, out.Servers, out.Search = facts.Host, append(out.Servers, facts.Servers...), append(out.Search, facts.Search...)
	all := []Card{}
	for _, x := range facts.Cards {
		k := Card{More: x, Kind: "network", Up: x.State != "down", Devices: []string{}}
		for _, s := range seen.Cards {
			if s.Name == x.Name {
				k.Kind, k.Up, k.Internet, k.Devices = s.Kind, s.Up, s.Internet, append(k.Devices, s.Devices...)
			}
		}
		k.Internet = k.Internet || x.Gateway4 != "" || x.Gateway6 != ""
		all = append(all, k)
	}
	slices.SortStableFunc(all, func(a, b Card) int { return cmp.Or(rank(a)-rank(b), cmp.Compare(a.Name, b.Name)) })
	for _, k := range all {
		if in.Show == "important" && (k.Kind == "containers" || !k.Up || len(k.Addresses) == 0) {
			out.Folded++
			continue
		}
		out.Cards = append(out.Cards, k)
	}
	m.mu.Lock()
	if m.path != nil {
		p := m.path.Path
		out.Path = &p
	}
	m.mu.Unlock()
	m.judge(c, &out, all, in.Show == "all")
	return out, nil
}

func rank(c Card) int {
	switch {
	case c.Internet:
		return 0
	case c.Kind == "network":
		return 1
	case c.Kind == "containers":
		return 3
	}
	return 2
}

// temporary tells whether a provider gives another public address after a stop,
// unless somebody has reserved one. These are the known habits of the three
// providers that do so; the others keep the address.
func temporary(provider string) bool {
	return provider == "aws" || provider == "google" || provider == "azure"
}

func (m *Module) judge(c *core.Ctx, out *Overview, all []Card, everything bool) {
	hint := func(id, tone string, d core.Data) {
		if d == nil {
			d = core.Data{}
		}
		out.Hints = append(out.Hints, Hint{id, tone, d})
	}
	cloud, told := m.provider()
	out.Provider = cloud.Name
	known := ""
	if at, ok := core.Use[func(*core.Ctx) (string, int)](m.k, "ins.address"); ok {
		known, _ = at(c)
	}
	have := map[string]bool{}
	var inner4 string
	for _, k := range all {
		for _, x := range k.Addresses {
			a, err := netip.ParseAddr(x.Address)
			if err != nil {
				continue
			}
			have[a.String()] = true
			r := Address{Address: a.String(), Bits: x.Bits, Card: k.Name, Family: family(a), Nova: a.String() == known}
			switch {
			case k.Kind == "containers":
				r.Use = useContainers
			case k.Kind == "tailscale" || k.Kind == "wireguard" || k.Kind == "tunnel":
				r.Use = useTunnel
			case x.Passing:
				r.Use = usePassing
			case ports.ReachOf(a, nil) == ports.Public:
				r.Use = usePublic
			default:
				r.Use = usePrivate
				if a.Is4() && k.Internet && inner4 == "" {
					inner4 = a.String()
				}
			}
			if r.Use == useContainers && !everything {
				continue
			}
			out.Addresses = append(out.Addresses, r)
		}
	}
	// What the provider and the look from outside say, which no card knows.
	var outer []netip.Addr
	if told && m.k.Settings.String(setAsk) == askCloud {
		outer = append(outer, cloud.Self.Public...)
	}
	if out.Path != nil {
		for _, s := range append(slices.Clone(out.Path.V4Seen), out.Path.V6Seen...) {
			if a, err := netip.ParseAddr(s); err == nil {
				outer = append(outer, a)
			}
		}
	}
	for _, a := range outer {
		if a = a.Unmap(); have[a.String()] {
			continue
		}
		have[a.String()] = true
		r := Address{Address: a.String(), Family: family(a), Use: useOutside, Nova: a.String() == known}
		if a.Is4() {
			r.Inner = inner4
		}
		out.Addresses = append(out.Addresses, r)
	}
	order := []string{useOutside, usePublic, useTunnel, usePrivate, usePassing, useContainers}
	slices.SortStableFunc(out.Addresses, func(a, b Address) int {
		return cmp.Or(slices.Index(order, a.Use)-slices.Index(order, b.Use), a.Family-b.Family)
	})
	public4, public6, moving := "", "", ""
	for i := range out.Addresses {
		r := &out.Addresses[i]
		if r.Use != usePublic && r.Use != useOutside {
			continue
		}
		if r.Family == 4 {
			public4 = cmp.Or(public4, r.Address)
			if temporary(cloud.Provider) {
				r.Changes = "maybe"
				moving = cmp.Or(moving, r.Address)
			}
		} else {
			public6 = cmp.Or(public6, r.Address)
		}
	}
	p := out.Path
	switch {
	case p != nil && p.Problem != nil:
		hint("no-internet", "warning", nil)
	case p != nil && p.V4.State != "works" && p.V6.State == "works", p == nil && public4 == "" && public6 != "" && inner4 == "":
		hint("only-newer", "warning", nil)
	case p != nil && p.V4.State == "works" && p.V6.State == "silent":
		// The system believes in a way that swallows everything.
		hint("newer-half", "warning", nil)
	}
	if moving != "" {
		hint("address-changes", "warning", core.Data{"address": moving, "provider": cloud.Name})
	}
	if a, err := netip.ParseAddr(known); err == nil && public4+public6 != "" && !have[a.Unmap().String()] {
		// NOVA tells everybody an address that no longer leads here.
		hint("other-address", "warning", core.Data{"address": known, "now": cmp.Or(public4, public6)})
	}
	if told && public4 != "" && len(cloud.Self.Public) > 0 && p != nil && len(p.V4Seen) > 0 &&
		!slices.ContainsFunc(cloud.Self.Public, func(a netip.Addr) bool { return slices.Contains(p.V4Seen, a.String()) }) {
		hint("provider-differs", "info", core.Data{"provider": cloud.Name, "told": cloud.Self.Public[0].String(), "seen": p.V4Seen[0]})
	}
	if len(out.Servers) == 0 {
		hint("no-name-servers", "warning", nil)
	}
	if public4 != "" && inner4 != "" && slices.ContainsFunc(out.Addresses, func(a Address) bool { return a.Use == useOutside && a.Family == 4 }) {
		hint("behind", "info", core.Data{"public": public4, "private": inner4})
	}
}

func family(a netip.Addr) int {
	if a.Is4() {
		return 4
	}
	return 6
}

// tested goes the way to the internet now. It needs up to three seconds, so the
// page asks for it besides the overview.
func (m *Module) tested(c *core.Ctx, _ struct{}) (out Path, err error) {
	m.mu.Lock()
	if m.path != nil && m.now().Sub(m.path.at) < 10*time.Second {
		defer m.mu.Unlock()
		return m.path.Path, nil
	}
	m.mu.Unlock()
	out = Path{V4Seen: []string{}, V6Seen: []string{}, Inward6: "unknown", Asked: m.k.Settings.String(setAsk) != askOff}
	var way cards.Out
	var self names.Self
	var bad error
	var wg sync.WaitGroup
	wg.Go(func() { way, err = core.Call[cards.Out](c, c.Worker(), worker.OpWay, struct{}{}) })
	if out.Asked {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(c, 6*time.Second)
			defer cancel()
			self, bad = m.self(ctx)
		})
	}
	var talks ports.Talks
	wg.Go(func() { talks, _ = core.Call[ports.Talks](c, c.Worker(), worker.OpTalks, ports.Search{}) })
	wg.Wait()
	if err != nil {
		return out, err
	}
	if bad != nil {
		m.k.Log.Warn("the public address was not found", "err", bad)
	}
	out.At, out.V4, out.V6, out.Behind = core.FormatTime(m.now()), way.V4, way.V6, self.Behind
	out.V4Seen, out.V6Seen = append(out.V4Seen, self.V4...), append(out.V6Seen, self.V6...)
	for _, s := range talks.Streams {
		if a, err := netip.ParseAddr(s.Other); err == nil && a.Is6() && !s.Inner && s.Direction == ports.In && s.Open > 0 && ports.ReachOf(a, nil) == ports.Public {
			out.Inward6 = "yes"
		}
	}
	if way.V4.State != "works" && way.V6.State != "works" {
		f := fault.Spec("NET-01-E1")
		out.Problem = f
	}
	m.mu.Lock()
	m.path = &pathState{out, m.now()}
	m.mu.Unlock()
	return out, nil
}

func addr(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(s)
	return a, err == nil
}
