package wire

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/nova-desktop/nova/internal/names"
)

const (
	selfKeep  = 5 * time.Minute
	selfAgain = 15 * time.Second // if nobody could tell
	selfTime  = 3 * time.Second
)

// mirrors are name servers that answer with the address of the one who asks.
// Three operators are asked, so that no single one decides.
var mirrors = []struct {
	addrs []netip.Addr // version 4, version 6
	q     question
}{
	{ips("216.239.32.10", "2001:4860:4802:32::a"), question{name: "o-o.myaddr.l.google.com", kind: dnsmessage.TypeTXT}},
	{ips("1.1.1.1", "2606:4700:4700::1111"), question{name: "whoami.cloudflare", kind: dnsmessage.TypeTXT, class: classCHAOS}},
	{ips("208.67.222.222", "2620:119:35::35"), question{name: "myip.opendns.com", kind: dnsmessage.TypeA}},
}

type selfCache struct {
	mu    sync.Mutex
	last  names.Self
	until time.Time
}

func (p *Part) self(caller context.Context) (names.Self, error) {
	p.me.mu.Lock()
	defer p.me.mu.Unlock()
	if time.Now().Before(p.me.until) {
		return p.me.last, nil
	}
	ctx, cancel := context.WithTimeout(caller, selfTime)
	defer cancel()
	own, _ := p.around()
	passing := passing()
	var v4, v6 []netip.Addr
	for _, a := range own {
		switch {
		case !public(a) || slices.Contains(passing, a):
		case a.Is4():
			v4 = append(v4, a)
		default:
			v6 = append(v6, a)
		}
	}
	var o4, o6 netip.Addr
	var wg sync.WaitGroup
	if len(v4) == 0 {
		wg.Go(func() { o4 = p.seen(ctx, false) })
	}
	if len(v6) == 0 {
		wg.Go(func() { o6 = p.seen(ctx, true) })
	}
	wg.Wait()
	if caller.Err() != nil {
		return names.Self{}, caller.Err() // says nothing about the addresses
	}
	behind := false
	for _, a := range []netip.Addr{o4, o6} {
		if !a.IsValid() {
			continue
		}
		if a.Is4() {
			v4 = append(v4, a)
		} else {
			v6 = append(v6, a)
		}
		behind = behind || !slices.Contains(own, a)
	}
	p.me.last = names.Self{V4: texts(v4), V6: texts(v6), Behind: behind}
	p.me.until = time.Now().Add(selfKeep)
	if len(v4)+len(v6) == 0 {
		p.me.until = time.Now().Add(selfAgain)
	}
	return p.me.last, nil
}

// seen asks the mirrors. Two that agree decide at once; otherwise the first
// answer counts, because some networks let only one of them through.
func (p *Part) seen(ctx context.Context, six bool) netip.Addr {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := p.dns.walk()
	results := make(chan netip.Addr, len(mirrors))
	for _, m := range mirrors {
		go func() {
			q, to := m.q, m.addrs[0]
			if six {
				to = m.addrs[1]
				if q.kind == dnsmessage.TypeA {
					q.kind = dnsmessage.TypeAAAA
				}
			}
			q.recurse = true
			var a netip.Addr
			if rep, err := w.ask(ctx, to, q); err == nil && len(rep.answer) > 0 {
				a = rep.answer[0].addr
				if q.kind == dnsmessage.TypeTXT {
					a, _ = netip.ParseAddr(strings.TrimSpace(string(rep.answer[0].data)))
				}
			}
			results <- clean(a)
		}()
	}
	var l []netip.Addr
	for range mirrors {
		a := <-results
		if !a.IsValid() || a.Is6() != six || !public(a) {
			continue
		}
		if slices.Contains(l, a) {
			return a
		}
		l = append(l, a)
	}
	if len(l) == 0 {
		return netip.Addr{}
	}
	return l[0]
}
