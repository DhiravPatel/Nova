package gate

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
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	hookTime  = 10 * time.Second
	hookSlots = 32 // messages that are read or passed on at once
	hookKnown = 10_000
)

// rate gives each key a number of tries that refills over time.
type rate[K comparable] struct {
	perSecond, burst float64
	// open lets keys pass for which there is no room.
	open bool

	mu   sync.Mutex
	keys map[K]*level
}

type level struct {
	left float64
	at   time.Time
}

func (r *rate[K]) allow(k K, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == nil {
		r.keys = map[K]*level{}
	}
	l := r.keys[k]
	if l == nil {
		if len(r.keys) >= hookKnown {
			for k, l := range r.keys {
				if now.Sub(l.at).Seconds()*r.perSecond > r.burst {
					delete(r.keys, k)
				}
			}
			if len(r.keys) >= hookKnown {
				return r.open
			}
		}
		l = &level{r.burst, now}
		r.keys[k] = l
	}
	l.left = min(r.burst, l.left+now.Sub(l.at).Seconds()*r.perSecond)
	l.at = now
	if l.left < 1 {
		return false
	}
	l.left--
	return true
}

type messages struct {
	address rate[netip.Addr]
	id      rate[string]
	slots   chan struct{}
}

// The limits are those of the Front Door (internal/web/hook.go).
func (m *messages) init() {
	m.address.perSecond, m.address.burst = 5, 60
	m.id.perSecond, m.id.burst, m.id.open = 1, 30, true
	m.slots = make(chan struct{}, hookSlots)
}

// hook takes a message of a code host at an address of an application
// (DEP-03), for a NOVA that nobody reaches from outside. The answer is given
// before Core is asked. So neither it nor its time tells whether an id exists or
// a signature was right.
func (g *Gate) hook(w http.ResponseWriter, r *http.Request, id string) {
	m, now := &g.hooks, time.Now()
	if r.Method != http.MethodPost {
		plain(w, http.StatusNotFound)
		return
	}
	good := release.IDRule.MatchString(id)
	at, _ := netip.ParseAddr(address(r))
	from := at
	if p, err := at.Prefix(64); at.Is6() && err == nil {
		from = p.Addr() // one household has a whole network of them
	}
	if !m.address.allow(from, now) || good && !m.id.allow(id, now) {
		hookBusy(w)
		return
	}
	if r.ContentLength > hook.MaxBody {
		plain(w, http.StatusRequestEntityTooLarge)
		return
	}
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	default:
		hookBusy(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hook.MaxBody))
	var long *http.MaxBytesError
	if errors.As(err, &long) {
		plain(w, http.StatusRequestEntityTooLarge)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	_ = http.NewResponseController(w).Flush()
	if err != nil || !good {
		return
	}
	in, err := json.Marshal(hook.In{ID: id, Headers: hook.HeadersOf(r.Header.Get), Body: body})
	if err != nil {
		return
	}
	// Nothing in the request can choose another action.
	wish, err := json.Marshal(core.Wish{Action: hook.Action, Input: in, Meta: core.Meta{IP: at, Host: r.Host, Origin: "https://" + r.Host, TLS: true}})
	if err != nil {
		return
	}
	// The host has its answer and may be gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), hookTime)
	defer cancel()
	if _, err := rpc.Do(ctx, g.core, rpc.Request{Op: core.OpWish, Params: wish}); err != nil {
		g.log.Debug("a message of a code host was not taken", "err", err)
	}
}

func hookBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	plain(w, http.StatusTooManyRequests)
}
