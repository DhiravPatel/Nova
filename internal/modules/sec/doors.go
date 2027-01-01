package sec

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
)

// Doors is what other modules may ask and wish about the firewall:
//
//	if d, ok := core.Use[sec.Doors](k, "sec.doors"); ok { ... }
type Doors interface {
	// Reach tells who gets to a door, by all rules of the server together. The
	// firewall of a provider in front of the server is not part of it.
	Reach(ctx context.Context, proto string, port int) (Reach, error)
	// Set opens or closes a door with the safety timer, exactly like the
	// Security Center. The person needs security.firewall, and the action of the
	// caller must itself be critical with a fresh identity, because the kernel
	// asks for both before the action begins. An interface that only wants to
	// lead there opens the app “security” with { section: 'firewall', port }.
	Set(c *core.Ctx, in DoorIn) (Applied, error)
}

// Reach is the answer for one door.
type Reach struct {
	// World: yes, no or unknown.
	World string `json:"world"`
	// Who is everyone, private, list, nobody or unknown.
	Who string `json:"who"`
	// Listens: a program answers there now.
	Listens bool `json:"listens"`
	// Inside: it answers only to the server itself, whatever the rules say.
	Inside bool `json:"inside"`
	// Container: the door leads into a container, past the rules of ufw.
	Container bool `json:"container"`
}

type doors struct{ m *Module }

func world(r fw.Reach) string {
	switch {
	case toWorld(r):
		return "yes"
	case r.V4 == "unknown" || r.V6 == "unknown" || r.Who == fw.Unsure:
		return "unknown"
	}
	return "no"
}

func (d doors) Reach(ctx context.Context, proto string, port int) (Reach, error) {
	c, cancel := d.m.system(ctx, "security.firewall.get", "SEC-02")
	defer cancel()
	f, err := d.m.recent(c, 20*time.Second)
	if err != nil {
		return Reach{}, err
	}
	for _, x := range f.Doors {
		if x.Proto == proto && x.Port == port {
			r := Reach{World: world(x.Reach), Who: x.Reach.Who, Listens: x.Listens, Inside: x.Inside, Container: x.Container}
			if x.Inside {
				r.World = "no"
			}
			return r, nil
		}
	}
	return Reach{World: world(f.Rest), Who: f.Rest.Who}, nil
}

func (d doors) Set(c *core.Ctx, in DoorIn) (Applied, error) {
	if !c.MayAll("security.firewall") {
		return Applied{}, fault.Forbidden("security.firewall")
	}
	if c.Action.Risk < core.Critical || c.Action.Fresh != core.Yes {
		return Applied{}, fault.New(500, "SEC-WEAK-ACTION", "This action may not change the firewall.", "Change it in the Security Center.")
	}
	if err := in.check(d.m.now()); err != nil {
		return Applied{}, err
	}
	f, err := d.m.recent(c, 10*time.Second)
	if err != nil {
		return Applied{}, err
	}
	ch, err := d.m.change(c, in, f)
	if err != nil {
		return Applied{}, err
	}
	return d.m.apply(c, ch, in.Reason, in.Except)
}
