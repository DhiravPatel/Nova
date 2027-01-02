package sec

import (
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

// Inside is what the inner firewall looks like for the cloud link, which
// shows it beside the one of the provider (CLD-03).
type Inside struct {
	Doors []Door
	// Rest says whether the internet reaches a door that nobody has named:
	// yes, no or unknown.
	Rest string
	// SSH and Web are the doors through which people reach the server, Peers
	// and Mine the addresses from which they do it now.
	SSH   []int
	Web   []int
	Peers []netip.Addr
	Mine  []netip.Addr
}

// World tells whether the internet gets to a door: yes, no or unknown.
func (d Door) World() string {
	if d.Inside {
		return "no"
	}
	return world(d.Reach)
}

// InsideOf gives the present state of the doors.
func (m *Module) InsideOf(c *core.Ctx) (Inside, error) {
	f, err := m.recent(c, 20*time.Second)
	if err != nil {
		return Inside{}, err
	}
	me := m.around(c, 0)
	return Inside{Doors: m.view(f, nil).Doors, Rest: world(f.Rest), SSH: f.SSH, Web: me.Web, Peers: f.Peers, Mine: me.Mine}, nil
}

// CameIn tells whether somebody has come in by SSH after a moment, as a proof
// that a change did not shut everybody out.
func (m *Module) CameIn(c *core.Ctx, after time.Time) (bool, error) {
	a, err := core.Call[secapi.Attempts](c, c.Helper(), secapi.OpAttempts, secapi.AttemptsIn{Since: after})
	if err != nil {
		return false, err
	}
	for _, u := range a.Uses {
		if u.Last.After(after) {
			return true, nil
		}
	}
	return false, nil
}
