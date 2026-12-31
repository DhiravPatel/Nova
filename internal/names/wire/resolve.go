package wire

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Limits against domains whose servers send questions in circles or multiply
// them. One wish never puts more than questionsMax questions in total.
const (
	questionsMax = 200
	stepsMax     = 12 // from the root down to one name
	aliasMax     = 8
	nestMax      = 3 // names of name servers whose own servers have to be found
	serversMax   = 8 // of one domain
	orphansMax   = 4 // servers whose addresses are searched if none came along
	hedge        = 300 * time.Millisecond
	keepMax      = time.Hour
)

type resolver struct {
	dial  func(ctx context.Context, network string, to netip.Addr) (net.Conn, error)
	roots []host
	world []open

	mu   sync.Mutex
	kept map[string]cut // only of top-level domains, which seldom change
}

func newResolver() *resolver {
	return &resolver{dial: dialDNS, roots: rootServers, world: openServers, kept: map[string]cut{}}
}

type host struct {
	name  string
	addrs []netip.Addr
}

func reachable(h host) bool { return len(h.addrs) > 0 }

// cut is a zone with the servers that are responsible for it.
type cut struct {
	zone  string
	hosts []host
	until time.Time
}

// walk answers the questions of one wish.
type walk struct {
	r    *resolver
	left atomic.Int32
}

func (r *resolver) walk() *walk {
	w := &walk{r: r}
	w.left.Store(questionsMax)
	return w
}

// failure is an answer that says nothing about the name.
type failure struct{ code dnsmessage.RCode }

func (f failure) Error() string { return "the name server answers " + f.code.String() }

// useful: the server is responsible, or leads further down towards the name.
func useful(rep *reply, zone, name string) error {
	switch {
	case rep.code != dnsmessage.RCodeSuccess && rep.code != dnsmessage.RCodeNameError:
		return failure{rep.code}
	case !rep.own && len(referral(rep, zone, name)) == 0:
		return failure{dnsmessage.RCodeRefused} // knows nothing about the zone
	}
	return nil
}

// referral returns the NS records that lead from zone further down towards name.
func referral(rep *reply, zone, name string) []record {
	var out []record
	for _, r := range rep.authority {
		if r.kind == dnsmessage.TypeNS && r.name != zone && below(r.name, zone) && below(name, r.name) && (len(out) == 0 || out[0].name == r.name) {
			out = append(out, r)
		}
	}
	if rep.own && len(rep.answer) > 0 {
		return nil
	}
	return out
}

// any asks the servers of a zone, a second one if the first hesitates, until
// one gives a useful answer.
func (w *walk) any(ctx context.Context, c cut, q question) (*reply, error) {
	var v4, v6 []netip.Addr
	for _, h := range c.hosts {
		for _, a := range h.addrs {
			if a.Is4() {
				v4 = append(v4, a)
			} else {
				v6 = append(v6, a)
			}
		}
	}
	shuffle := func(l []netip.Addr) { rand.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] }) } //nolint:gosec // only spreads the load
	shuffle(v4)
	shuffle(v6)
	todo := append(v4[:min(len(v4), 5)], v6[:min(len(v6), 5)]...)
	if len(todo) == 0 {
		return nil, errSilent
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		rep *reply
		err error
	}
	results := make(chan result, len(todo))
	err := errSilent
	next, running := 0, 0
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, errSilent
		case <-t.C:
			if next < len(todo) {
				to := todo[next]
				next++
				running++
				go func() {
					rep, err := w.ask(ctx, to, q)
					if err == nil {
						err = useful(rep, c.zone, q.name)
					}
					results <- result{rep, err}
				}()
				t.Reset(hedge)
			}
		case r := <-results:
			running--
			if r.err == nil {
				return r.rep, nil
			}
			// What a server says tells more than one that is silent.
			if f := (failure{}); errors.As(r.err, &f) || errors.Is(err, errSilent) {
				err = r.err
			}
			if next < len(todo) {
				t.Reset(0)
			} else if running == 0 {
				return nil, err
			}
		}
	}
}

// zones finds the zone that holds a name. Questions for the same name share one
// search. Each search for a name server has a zones of its own: servers whose
// names lie in each other's domains would otherwise wait for each other.
type zones func(name string) (cut, error)

func (w *walk) zones(ctx context.Context, nest int) zones {
	var mu sync.Mutex
	known := map[string]func() (cut, error){}
	return func(name string) (cut, error) {
		mu.Lock()
		f, ok := known[name]
		if !ok {
			f = sync.OnceValues(func() (cut, error) { return w.descend(ctx, name, nest) })
			known[name] = f
		}
		mu.Unlock()
		return f()
	}
}

// descend goes from the root down to the zone that holds name.
func (w *walk) descend(ctx context.Context, name string, nest int) (cut, error) {
	c := cut{hosts: w.r.roots}
	w.r.mu.Lock()
	top := name[strings.LastIndexByte(name, '.')+1:]
	if k, ok := w.r.kept[top]; ok && top != name && time.Now().Before(k.until) {
		c = k
	}
	w.r.mu.Unlock()
	for range stepsMax {
		rep, err := w.any(ctx, c, question{name: name, kind: dnsmessage.TypeSOA})
		if err != nil {
			return c, err
		}
		if ns := referral(rep, c.zone, name); len(ns) > 0 {
			next := w.hosts(ctx, c.zone, ns, rep.further, nest)
			if !slices.ContainsFunc(next.hosts, reachable) {
				return next, errSilent
			}
			c = next
			if c.zone == top {
				w.r.mu.Lock()
				w.r.kept[top] = c
				w.r.mu.Unlock()
			}
			continue
		}
		// Parent and child on the same servers: nobody leads from one to the
		// other, but the SOA record tells which zone it is.
		for _, l := range [][]record{rep.answer, rep.authority} {
			for _, r := range l {
				if r.kind != dnsmessage.TypeSOA || r.name == c.zone || !below(r.name, c.zone) || !below(name, r.name) {
					continue
				}
				if own, err := w.any(ctx, c, question{name: r.name, kind: dnsmessage.TypeNS}); err == nil {
					ns := slices.DeleteFunc(own.answer, func(x record) bool { return x.kind != dnsmessage.TypeNS || x.name != r.name })
					if len(ns) > 0 {
						n := w.hosts(ctx, c.zone, ns, own.further, nest)
						if slices.ContainsFunc(n.hosts, reachable) {
							return n, nil
						}
					}
				}
				return cut{zone: r.name, hosts: c.hosts}, nil
			}
		}
		return c, nil
	}
	return c, errBudget
}

// hosts builds the next zone from its NS records. Addresses that came along
// count only for names in the zone whose server has sent them.
func (w *walk) hosts(ctx context.Context, from string, ns, further []record, nest int) cut {
	life := keepMax
	c := cut{zone: ns[0].name}
	for _, r := range ns {
		if len(c.hosts) == 13 || slices.ContainsFunc(c.hosts, func(h host) bool { return h.name == r.target }) {
			continue
		}
		life = min(life, time.Duration(r.ttl)*time.Second)
		h := host{name: r.target}
		if below(r.target, from) {
			for _, g := range further {
				if g.name == r.target && g.addr.IsValid() && len(h.addrs) < 4 {
					h.addrs = append(h.addrs, clean(g.addr))
				}
			}
		}
		c.hosts = append(c.hosts, h)
	}
	c.until = time.Now().Add(life)
	if slices.ContainsFunc(c.hosts, reachable) {
		return c // two domains that name each other's servers would multiply the questions
	}
	orphans := orphansMax
	if nest > 0 {
		orphans /= 2
	}
	var wg sync.WaitGroup
	for i := range c.hosts {
		if h := &c.hosts[i]; len(h.addrs) == 0 && orphans > 0 && nest < nestMax {
			orphans--
			wg.Go(func() { h.addrs = w.address(ctx, h.name, nest+1) })
		}
	}
	wg.Wait()
	return c
}

// address finds the addresses of a name server.
func (w *walk) address(ctx context.Context, name string, nest int) []netip.Addr {
	f := w.find(ctx, name, w.zones(ctx, nest))
	return append(f.v4[:min(len(f.v4), 3)], f.v6[:min(len(f.v6), 3)]...)
}

// found is what a name leads to.
type found struct {
	v4, v6  []netip.Addr
	alias   string
	ttl     uint32
	missing bool
	err     error
}

func (f *found) add(o found) {
	// What a cache still holds lives until its last record is forgotten. That
	// there is none of the other kind says nothing.
	switch a, b := len(f.v4)+len(f.v6) > 0, len(o.v4)+len(o.v6) > 0; {
	case a && b:
		f.ttl = max(f.ttl, o.ttl)
	case b:
		f.ttl = o.ttl
	case !a:
		f.ttl = min(f.ttl, o.ttl)
	}
	f.v4, f.v6 = append(f.v4, o.v4...), append(f.v6, o.v6...)
	f.missing = f.missing || o.missing
	if f.alias == "" {
		f.alias = o.alias
	}
	if f.err == nil {
		f.err = o.err
	}
}

// find follows a name to its addresses, asking only responsible servers.
func (w *walk) find(ctx context.Context, name string, z zones) found {
	return both(func(kind dnsmessage.Type) found {
		l, f := w.fetch(ctx, name, kind, z)
		f.take(l)
		return f
	})
}

// both asks for A and AAAA at the same time.
func both(ask func(kind dnsmessage.Type) found) found {
	var a, b found
	var wg sync.WaitGroup
	wg.Go(func() { a = ask(dnsmessage.TypeA) })
	wg.Go(func() { b = ask(dnsmessage.TypeAAAA) })
	wg.Wait()
	a.add(b)
	return a
}

func (f *found) take(l []record) {
	for _, r := range l {
		if a := clean(r.addr); !a.IsValid() || len(f.v4)+len(f.v6) >= 64 {
			continue
		} else if a.Is4() {
			f.v4 = append(f.v4, a)
		} else {
			f.v6 = append(f.v6, a)
		}
	}
}

// fetch returns the records of one kind, following aliases from zone to zone.
func (w *walk) fetch(ctx context.Context, name string, kind dnsmessage.Type, z zones) ([]record, found) {
	f := found{ttl: 1 << 31}
	seen := map[string]bool{}
	for range aliasMax {
		if seen[name] {
			break
		}
		seen[name] = true
		c, err := z(name)
		if err != nil {
			f.err = err
			return nil, f
		}
		rep, err := w.any(ctx, c, question{name: name, kind: kind})
		if err != nil {
			f.err = err
			return nil, f
		}
		l, next := follow(rep, name, kind, c.zone, &f)
		if next == "" {
			return l, f
		}
		name = next
	}
	f.err = errBudget
	return nil, f
}

// follow reads one answer. Records outside of zone are not the server's to
// give; then next is the name with which to go on. "*" as zone believes all.
func follow(rep *reply, name string, kind dnsmessage.Type, zone string, f *found) (l []record, next string) {
	start := name
	for hops := 0; ; hops++ {
		if hops == aliasMax { // most likely a circle
			f.err = errBudget
			return nil, ""
		}
		for _, r := range rep.answer {
			if r.kind == kind && r.name == name {
				f.ttl = min(f.ttl, r.ttl)
				l = append(l, r)
			}
		}
		if len(l) > 0 {
			return l, ""
		}
		a := first(rep.answer, dnsmessage.TypeCNAME, name)
		if a == nil {
			break
		}
		if f.alias == "" {
			f.alias = a.target
		}
		f.ttl = min(f.ttl, a.ttl)
		name = a.target
		if zone != "*" && !below(name, zone) {
			return nil, name
		}
	}
	if rep.code == dnsmessage.RCodeNameError {
		f.missing = true
	} else if zone != "*" && name != start {
		return nil, name
	}
	for _, r := range rep.authority {
		if r.kind == dnsmessage.TypeSOA {
			f.ttl = min(f.ttl, r.ttl, r.least)
		}
	}
	return nil, ""
}
