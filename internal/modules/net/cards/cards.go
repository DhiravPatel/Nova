// Package cards reads what the system knows about its network cards and its way
// to the outside (NET-01). It runs in the Session Worker: all of this is open to
// every account, so no action of the Privileged Helper is needed.
package cards

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

// More is what the part for names does not tell about a card.
type More struct {
	Name     string `json:"name"`
	State    string `json:"state"`   // up, down, unknown
	SpeedMb  int    `json:"speedMb"` // 0 if the card does not tell, as in most clouds
	MTU      int    `json:"mtu"`
	Hardware string `json:"hardware"`
	Driver   string `json:"driver"`
	Received uint64 `json:"received"` // since the start of the system
	Sent     uint64 `json:"sent"`
	Errors   uint64 `json:"errors"`
	// Gateway4 and Gateway6 are the next stations on the way to the internet.
	Gateway4  string    `json:"gateway4,omitempty"`
	Gateway6  string    `json:"gateway6,omitempty"`
	Addresses []Address `json:"addresses"`
}

type Address struct {
	Address string `json:"address"`
	Bits    int    `json:"bits"` // size of its network
	// Given: it was given for a time by a router or provider. Passing: a
	// temporary or outdated one.
	Given   bool `json:"given"`
	Passing bool `json:"passing"`
}

type Facts struct {
	Host    string   `json:"host"`
	Cards   []More   `json:"cards"`
	Servers []string `json:"servers"` // that answer for names
	Search  []string `json:"search"`  // what is added to short names
}

// Out is a test of the way to the internet, for each family of addresses.
type Out struct {
	V4 Path `json:"v4"`
	V6 Path `json:"v6"`
}

type Path struct {
	// State: works, no-way (the system has none), silent.
	State string  `json:"state"`
	Ms    float64 `json:"ms"`
	From  string  `json:"from,omitempty"` // own address that is used for it
}

// far are public name servers of two operators. They are only knocked at.
var far = [2][]string{{"1.1.1.1:53", "9.9.9.9:53"}, {"[2606:4700:4700::1111]:53", "[2620:fe::fe]:53"}}

// Way knocks at known servers, because a way that is set is not yet one that
// works. Nothing is sent over the connection.
func Way(ctx context.Context) (out Out) { return way(ctx, far) }

func way(ctx context.Context, to [2][]string) (out Out) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { out.V4 = try(ctx, to[0]) })
	wg.Go(func() { out.V6 = try(ctx, to[1]) })
	wg.Wait()
	return out
}

func try(ctx context.Context, l []string) Path {
	out := Path{State: "no-way"}
	u, err := net.Dial("udp", l[0]) // only looks for the way
	if err != nil {
		return out
	}
	if p, err := netip.ParseAddrPort(u.LocalAddr().String()); err == nil {
		out.From = p.Addr().Unmap().WithZone("").String()
	}
	u.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	begun := time.Now()
	res := make(chan error, len(l))
	for _, a := range l {
		go func() {
			var d net.Dialer
			c, err := d.DialContext(ctx, "tcp", a)
			if err == nil {
				c.Close()
			}
			res <- err
		}()
	}
	out.State = "silent"
	for range l {
		if <-res == nil {
			out.State, out.Ms = "works", float64(time.Since(begun).Microseconds())/1000
			break
		}
	}
	return out
}
