// Package nets holds operations that the Session Worker does as one account:
// what this server knows about its network, the test of one connection, and the
// list of open connections. None of them changes anything or starts a program.
package nets

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/net/cards"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
)

// Names of the operations.
const (
	OpFacts = "net.facts"
	OpWay   = "net.way"
	OpTest  = "net.test"
	OpTalks = "net.talks"
	OpNames = "net.names"
)

const (
	testsMost = 4 // at the same time
	namesMost = 50
)

// NamesIn asks for the names behind addresses.
type NamesIn struct {
	Addresses []string `json:"addresses"`
}

type NamesOut struct {
	Names map[string]string `json:"names"` // "" if it has none
}

// Register adds the operations.
func Register(r *ops.Registry) {
	w := ports.NewWatcher()
	slots := make(chan struct{}, testsMost)
	book := &book{names: map[string]entry{}, ask: net.DefaultResolver.LookupAddr}
	ops.Handle(r, OpFacts, func(*ops.Call, struct{}) (cards.Facts, error) { return cards.Read() })
	ops.Handle(r, OpWay, func(c *ops.Call, _ struct{}) (cards.Out, error) { return cards.Way(c), nil })
	ops.Handle(r, OpTalks, func(_ *ops.Call, in ports.Search) (ports.Talks, error) {
		if len(in.Text) > 200 {
			return ports.Talks{}, fault.Invalid("text", "This search is too long.")
		}
		return w.Look(in)
	})
	ops.Handle(r, OpTest, func(c *ops.Call, in chain.In) (chain.Out, error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			// Core counts too; this holds even without it.
			return chain.Out{}, fault.New(429, "NET-BUSY", "Some tests are still running.", "Wait until they have ended.")
		}
		t := chain.Tester{Servers: chain.NameServers}
		return t.Test(c, in)
	})
	ops.Handle(r, OpNames, func(c *ops.Call, in NamesIn) (NamesOut, error) {
		if len(in.Addresses) > namesMost {
			return NamesOut{}, fault.Invalid("addresses", "These are too many addresses at once.")
		}
		return NamesOut{book.look(c, in.Addresses)}, nil
	})
}

// book remembers names of addresses.
type book struct {
	mu    sync.Mutex
	names map[string]entry
	ask   func(ctx context.Context, address string) ([]string, error)
}

type entry struct {
	name string
	at   time.Time
}

func (b *book) look(ctx context.Context, l []string) map[string]string {
	out := map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range l {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			continue
		}
		b.mu.Lock()
		e, ok := b.names[s]
		b.mu.Unlock()
		if ok && time.Since(e.at) < time.Hour {
			mu.Lock()
			out[s] = e.name
			mu.Unlock()
			continue
		}
		wg.Go(func() {
			names, err := b.ask(ctx, a.String())
			if err != nil && ctx.Err() != nil {
				return // not known yet
			}
			n := ""
			if len(names) > 0 {
				n = strings.TrimSuffix(names[0], ".")
			}
			// The owner of an address can write any name.
			if h, ok := chain.Host(n); ok {
				n = h
			} else {
				n = ""
			}
			b.mu.Lock()
			if len(b.names) > 5000 {
				clear(b.names)
			}
			b.names[s] = entry{n, time.Now()}
			b.mu.Unlock()
			mu.Lock()
			out[s] = n
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}
