package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
)

const (
	hookTime  = 10 * time.Second
	hookSlots = 32 // messages that are read or passed on at once
)

// rates gives every key a number of tries that refills over time.
type rates[K comparable] struct {
	perSecond, burst float64
	// open lets keys pass that there is no room for.
	open bool

	mu sync.Mutex
	m  map[K]*bucket
}

func (l *rates[K]) allow(k K, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[K]*bucket{}
	}
	b := l.m[k]
	if b == nil {
		if len(l.m) >= maxKnown {
			for k, v := range l.m {
				if now.Sub(v.at).Seconds() > l.burst/l.perSecond {
					delete(l.m, k)
				}
			}
			if len(l.m) >= maxKnown {
				return l.open
			}
		}
		b = &bucket{tokens: l.burst, at: now}
		l.m[k] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.perSecond)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// messages is the state of the entrance for code hosts.
type messages struct {
	address rates[netip.Addr]
	id      rates[string]
	slots   chan struct{}
}

func newMessages() *messages {
	return &messages{address: rates[netip.Addr]{perSecond: 5, burst: 60}, id: rates[string]{perSecond: 1, burst: 30, open: true}, slots: make(chan struct{}, hookSlots)}
}

// hook takes a message of a code host (DEP-03). Everybody may call it, so it
// looks at no cookie, sets none, and says nothing: a wrong signature, an
// unknown address and a push that was accepted have the same answer. That is
// also given before Core is asked, so that the time tells nothing either.
//
// The name of the action is fixed. Nothing in the request can choose another.
func (s *Server) hook(m *messages) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, now := r.PathValue("id"), time.Now()
		good := release.IDRule.MatchString(id)
		if !m.address.allow(network(clientIP(r)), now) || good && !m.id.allow(id, now) {
			hookBusy(w)
			return
		}
		if r.ContentLength > hook.MaxBody {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		select {
		case m.slots <- struct{}{}:
			defer func() { <-m.slots }()
		default:
			hookBusy(w)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(now.Add(hookTime)) // nobody keeps a slot by sending slowly
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hook.MaxBody))
		_ = rc.SetReadDeadline(time.Time{})
		var long *http.MaxBytesError
		if errors.As(err, &long) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		_ = rc.Flush()
		if err != nil || !good {
			return
		}
		in, err := json.Marshal(hook.In{ID: id, Headers: hook.HeadersOf(r.Header.Get), Body: body})
		if err != nil {
			return
		}
		meta := s.meta(r)
		meta.Device = "" // from a cookie
		// The host has its answer and may be gone.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), hookTime)
		defer cancel()
		if _, err := s.ask(ctx, core.Wish{Action: hook.Action, Input: in, Meta: meta}); err != nil {
			s.Log.Debug("message of a code host was not taken", "err", err)
		}
	}
}

func hookBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	w.WriteHeader(http.StatusTooManyRequests)
}

// network is what one household owns: a whole network of version 6 addresses.
func network(ip netip.Addr) netip.Addr {
	if p, err := ip.Prefix(64); ip.Is6() && !ip.IsLoopback() && err == nil {
		return p.Addr()
	}
	return ip
}
