package web

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/web/ways"
)

// The part nova-private answers on the network cards that Core names (INS-10).
// It follows the card and not the number: if the card is away, it waits and
// listens nowhere else, and if the card gets another address, it moves there.

const cardPause = 250 * time.Millisecond

// cardAddrs lists the addresses of a card that is up; replaced in tests.
var cardAddrs = func(name string) []netip.Addr {
	c, err := net.InterfaceByName(name)
	if err != nil || c.Flags&net.FlagUp == 0 {
		return nil
	}
	l, err := c.Addrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, x := range l {
		if p, err := netip.ParsePrefix(x.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}

var shared = netip.MustParsePrefix("100.64.0.0/10") // of meshes such as Tailscale

// Inner tells whether an address belongs to a private network.
func Inner(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || shared.Contains(a)
}

// usable are the addresses at which a card may answer: none, if one of them is
// public, because then the card also leads to the internet (INS-10-E2).
func usable(l []netip.Addr) (out []netip.Addr) {
	for _, a := range l {
		switch {
		case Inner(a):
			out = append(out, a)
		case a.IsLinkLocalUnicast():
		default:
			return nil
		}
	}
	return out
}

type spot struct {
	card string
	at   netip.AddrPort
}

// ServePrivate answers on network cards until ctx ends.
func (s *Server) ServePrivate(ctx context.Context) {
	news := make(chan struct{}, 1)
	e := &entries{changed: func([]ways.Way) {
		select {
		case news <- struct{}{}:
		default:
		}
	}}
	var wg sync.WaitGroup
	wg.Go(func() { s.follow(ctx, ways.Private, e) })
	h := s.behind(e, func(r *http.Request) netip.Addr {
		a, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !Inner(a.Addr()) {
			return netip.Addr{}
		}
		return a.Addr().Unmap().WithZone("")
	})
	running := map[spot]context.CancelFunc{}
	t := time.NewTicker(cardPause)
	defer t.Stop()
	said := ""
	for {
		want := map[spot]bool{}
		for _, w := range e.all() {
			for _, a := range usable(cardAddrs(w.Card)) {
				want[spot{w.Card, netip.AddrPortFrom(a, uint16(w.Port))}] = true //nolint:gosec // Core has checked it, and 0 to 65535 is asked for again by the kernel
			}
		}
		for x, stop := range running {
			if !want[x] {
				stop()
				delete(running, x)
			}
		}
		for x := range want {
			if running[x] != nil {
				continue
			}
			l, err := listenAt(ctx, x)
			if err != nil {
				if m := x.at.String() + err.Error(); m != said {
					s.Log.Warn("the private address cannot be opened yet", "card", x.card, "address", x.at, "err", err)
					said = m
				}
				continue
			}
			said = ""
			c, cancel := context.WithCancel(ctx)
			running[x] = cancel
			cfg := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: e.certificate(x)}
			wg.Go(func() {
				if err := s.serve(c, h, tls.NewListener(l, cfg)); err != nil && c.Err() == nil {
					s.Log.Warn("a private address was closed", "address", x.at, "err", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-news:
		case <-t.C:
		}
	}
}

// certificate shows that of the way at a place. A newer one is used from the
// next connection on, and open ones stay.
func (e *entries) certificate(x spot) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	var mu sync.Mutex
	var last string
	var pair *tls.Certificate
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		l := e.all()
		i := slices.IndexFunc(l, func(w ways.Way) bool { return w.Card == x.card && w.Port == int(x.at.Port()) })
		if i < 0 {
			return nil, errClosed
		}
		mu.Lock()
		defer mu.Unlock()
		if l[i].Chain != last || pair == nil {
			c, err := tls.X509KeyPair([]byte(l[i].Chain), []byte(l[i].Key))
			if err != nil {
				return nil, err
			}
			pair, last = &c, l[i].Chain
		}
		return pair, nil
	}
}

func listenAt(ctx context.Context, x spot) (net.Listener, error) {
	c := net.ListenConfig{Control: onCard(x.card)}
	return c.Listen(ctx, "tcp", net.JoinHostPort(x.at.Addr().String(), strconv.Itoa(int(x.at.Port()))))
}
