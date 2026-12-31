package core

import (
	"github.com/nova-desktop/nova/internal/rpc"
)

// EventMessage is an event as the browser sees it. The Front Door uses seq as
// the number of the message, so that a browser can continue after a break.
type EventMessage struct {
	Seq int64 `json:"seq"`
	Event
}

// Gap tells the browser that it has to ask for a fresh state.
type Gap struct {
	Gap bool `json:"gap"`
}

func (k *Kernel) eventVisible(c *Ctx, e Event) bool {
	if e.Person != "" {
		return e.Person == c.Person.ID
	}
	p := k.evPerm[e.Module]
	return p != "" && k.Allowed(c.Person, p) && (k.evSee[e.Module] == nil || k.evSee[e.Module](c.Person, e))
}

func (k *Kernel) registerOwn() {
	k.Jobs.register(k)
	Stream(k, Action{Name: "events", Feature: "DSK-07", Permission: SignedIn, Risk: View}, func(c *Ctx, _ struct{}, s *rpc.Stream) error {
		ch, stop := k.Events.watch()
		defer stop()
		last := k.Events.Last(c)
		if c.After != nil && *c.After <= last {
			last = *c.After
		}
		for {
			list, complete, err := k.Events.Since(c, last, 500)
			if err != nil {
				return err
			}
			if !complete {
				if err := s.Send(Gap{true}); err != nil {
					return err
				}
			}
			for _, e := range list {
				last = e.ID
				if k.eventVisible(c, e) {
					if err := s.Send(EventMessage{e.ID, e}); err != nil {
						return err
					}
				}
			}
			if len(list) == 500 {
				continue
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-ch:
			}
		}
	})
}
