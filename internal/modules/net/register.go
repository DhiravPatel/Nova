// Package nets is the module for the network (NET): which addresses this server
// has and what they are good for, why a connection does not work, and who talks
// with whom. It changes nothing. Core has no contact with the network, so the
// Session Worker of the person looks and tests, and the part for names asks the
// outside (docs/v1/net.md).
package nets

import (
	"context"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/cld"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/rpc"
)

const setAsk = "net.name-for-finding-the-public-address"

// Ways to find the public address.
const (
	askCloud = "cloud-then-look" // the description of the provider, then a look from outside
	askLook  = "look"            // only the look
	askOff   = "off"
)

// Module answers for the network.
type Module struct {
	k   *core.Kernel
	now func() time.Time
	// Replaced in tests: the part that speaks with the outside.
	cards func(context.Context) (names.Cards, error)
	self  func(context.Context) (names.Self, error)

	mu    sync.Mutex
	tests map[string][]time.Time // by person
	long  map[string]bool        // a test over ten minutes runs
	path  *pathState
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	n := names.Client{Dial: rpc.Unix(names.Socket(k.Dirs))}
	m := &Module{k: k, now: time.Now, cards: n.Cards, self: n.Self, tests: map[string][]time.Time{}, long: map[string]bool{}}
	if err := k.Setting(core.SettingDef{Key: setAsk, Kind: core.Choice, Default: askCloud, Options: []string{askCloud, askLook, askOff},
		Changed: func(context.Context) { m.mu.Lock(); m.path = nil; m.mu.Unlock() }}); err != nil {
		return nil, err
	}
	m.registerAddresses()
	m.registerTests()
	m.registerTalks()
	k.Provide("net", m)
	return m, nil
}

// provider is the view of the cloud, if it is known.
func (m *Module) provider() (cld.Facts, bool) {
	if c, ok := core.Use[interface{ Facts() (cld.Facts, bool) }](m.k, "cld"); ok {
		return c.Facts()
	}
	return cld.Facts{}, false
}
