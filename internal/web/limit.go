package web

import (
	"net/netip"
	"sync"
	"time"
)

const (
	perSecond = 100
	burst     = 400
	maxKnown  = 10000
)

type bucket struct {
	tokens float64
	at     time.Time
}

// limiter gives every address a number of requests that refills over time.
type limiter struct {
	mu sync.Mutex
	m  map[netip.Addr]*bucket
}

func (l *limiter) allow(ip netip.Addr, cost float64) bool {
	if ip.Is6() {
		// One household owns a whole network of version 6 addresses.
		if p, err := ip.Prefix(64); err == nil && !ip.IsLoopback() {
			ip = p.Addr()
		}
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[netip.Addr]*bucket{}
	}
	b := l.m[ip]
	if b == nil {
		if len(l.m) >= maxKnown {
			for k, v := range l.m {
				if now.Sub(v.at) > burst/perSecond*time.Second {
					delete(l.m, k)
				}
			}
			if len(l.m) >= maxKnown {
				return false
			}
		}
		b = &bucket{tokens: burst, at: now}
		l.m[ip] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*perSecond)
	b.at = now
	if b.tokens < cost {
		return false
	}
	b.tokens -= cost
	return true
}
