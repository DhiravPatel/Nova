package iam

import (
	"hash/maphash"
	"math/bits"
	"net/netip"
	"sync"
	"time"
)

// guard slows down guessing (IAM-09). It counts wrong attempts in separate
// columns:
//
//   - person and network: the usual case, somebody tries from one place.
//   - person alone: an attack that changes its address with every attempt. The
//     pause of this column is short, because it could hit the real person.
//     The tunnel has its own column, so that no attack from the internet can
//     reach somebody who comes through SSH.
//   - device: a browser in which the person has signed in before is judged only
//     by its own mistakes. This is what keeps the Owner from being locked out.
//   - network alone: one place that tries many accounts is blocked.
//
// An attempt is counted before the password is looked at and taken back after
// a success, so that a hundred attempts at the same moment do not all pass
// before the first one has failed. Memory is fixed: columns that strangers can
// fill are tables with a fixed number of places. Two strangers may share a
// place, which makes the pause longer for both and never shorter.
//
// Times are measured from the start of the program with the clock that nobody
// can set, so that a changed system clock neither ends nor lengthens a pause.
type guard struct {
	mu    sync.Mutex
	seed  maphash.Seed
	tick  func() time.Duration
	exact map[string]*count // people that exist; bounded by their number
	loose [8192]count
	nets  [4096]netCount
	pace  func() pace
}

type count struct {
	failures int
	last     time.Duration
	seen     bool
}

type netCount struct {
	count
	targets, winners uint64 // small sets: one bit for each hash
}

type pace struct{ first, longest time.Duration }

var paces = map[string]pace{
	"gentle": {time.Second, 5 * time.Minute},
	"normal": {2 * time.Second, 15 * time.Minute},
	"strict": {5 * time.Second, time.Hour},
}

const (
	free         = 3  // attempts without a pause
	freeAccount  = 10 // the same for a person from all networks together
	longAccount  = 30 * time.Second
	forget       = 24 * time.Hour
	netFailures  = 40 // of one network, more if many people sign in there
	netTargets   = 8  // different accounts tried from one network
	maxDeviceBad = 10 // then the browser is a stranger again
)

func newGuard(tick func() time.Duration, p func() pace) *guard {
	return &guard{seed: maphash.MakeSeed(), tick: tick, exact: map[string]*count{}, pace: p}
}

// who describes one attempt.
type who struct {
	login  string // as typed, tidied
	person string // empty for unknown names; must not change the answer
	device string // of this person, otherwise empty
	net    netip.Prefix
	public bool
}

type attempt struct {
	g       *guard
	w       who
	counted []*count
	net     *netCount
	over    bool
}

// verdict after a failure.
type verdict struct {
	failures     int  // of this person from this network or device
	block        bool // the network has to be blocked
	attack       bool // many failures against one person
	forgetDevice bool
	targets      int
}

func (g *guard) hash(s string) uint64 { return maphash.String(g.seed, s) }

func (g *guard) at(key string, exact bool) *count {
	if exact {
		c := g.exact[key]
		if c == nil {
			c = &count{}
			g.exact[key] = c
		}
		return c
	}
	return &g.loose[g.hash(key)%uint64(len(g.loose))]
}

func (c *count) age(now time.Duration) {
	if c.seen && now-c.last > forget {
		*c = count{}
	}
}

// wait is the rest of the pause. The pause doubles with each failure.
func (c *count) wait(now time.Duration, unpaused int, p pace) time.Duration {
	n := c.failures - unpaused
	if n < 0 || !c.seen {
		return 0
	}
	d := p.longest
	if n < 30 {
		d = min(p.longest, p.first<<n)
	}
	return max(0, c.last+d-now)
}

func zone(public bool) string {
	if public {
		return "public"
	}
	return "tunnel"
}

// begin counts the attempt or says how long to wait. Nothing expensive has
// happened up to here.
func (g *guard) begin(w who) (*attempt, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now, p := g.tick(), g.pace()
	a := &attempt{g: g, w: w}
	known := w.person != ""
	name := w.person
	if !known {
		name = "?" + w.login
	}
	var wait time.Duration
	if w.device != "" && known {
		c := g.at("device\x00"+w.device, true)
		c.age(now)
		wait = c.wait(now, free, p)
		a.counted = []*count{c}
	} else {
		pair := g.at("pair\x00"+name+"\x00"+w.net.String(), known && !w.public)
		all := g.at("all\x00"+zone(w.public)+"\x00"+name, known)
		pair.age(now)
		all.age(now)
		wait = max(pair.wait(now, free, p), all.wait(now, freeAccount, pace{time.Second, longAccount}))
		a.counted = []*count{pair, all}
	}
	if wait > 0 {
		return nil, wait
	}
	for _, c := range a.counted {
		c.failures++
		c.last, c.seen = now, true
	}
	if w.public && w.device == "" {
		n := &g.nets[g.hash("net\x00"+w.net.String())%uint64(len(g.nets))]
		if n.seen && now-n.last > forget {
			*n = netCount{}
		}
		n.failures++
		n.last, n.seen = now, true
		n.targets |= 1 << (g.hash("target\x00"+w.login) & 63)
		a.net = n
	}
	return a, 0
}

// failed leaves the attempt counted.
func (a *attempt) failed() verdict {
	g := a.g
	g.mu.Lock()
	defer g.mu.Unlock()
	a.over = true
	v := verdict{failures: a.counted[0].failures}
	if a.w.device != "" {
		v.forgetDevice = v.failures >= maxDeviceBad
		return v
	}
	v.attack = a.counted[1].failures == 2*freeAccount
	if n := a.net; n != nil {
		won := bits.OnesCount64(n.winners)
		v.targets = bits.OnesCount64(n.targets)
		if n.failures >= netFailures*(1+won) || v.targets >= netTargets*(1+won) && n.failures >= netTargets*(1+won) {
			v.block = true
			*n = netCount{winners: n.winners}
		}
	}
	return v
}

// release takes the attempt back: neither right nor wrong, such as a right
// password whose second factor is still missing.
func (a *attempt) release() {
	g := a.g
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.over {
		return
	}
	a.over = true
	for _, c := range a.counted {
		c.failures = max(0, c.failures-1)
	}
	if a.net != nil {
		a.net.failures = max(0, a.net.failures-1)
	}
}

// succeeded forgets the mistakes of the real person.
func (a *attempt) succeeded() {
	g := a.g
	g.mu.Lock()
	defer g.mu.Unlock()
	a.over = true
	for _, c := range a.counted {
		*c = count{}
	}
	if a.net != nil {
		a.net.failures = max(0, a.net.failures-1)
		a.net.winners |= 1 << (g.hash("winner\x00"+a.w.person) & 63)
	}
}

// forgetDevice drops the column of a device that is no longer known.
func (g *guard) forgetDevice(id string) {
	g.mu.Lock()
	delete(g.exact, "device\x00"+id)
	g.mu.Unlock()
}

// network is the unit that is counted: one version 4 address, or the /64 that
// one household has with version 6.
func network(ip netip.Addr) netip.Prefix {
	ip = ip.Unmap().WithZone("")
	if ip.IsLoopback() {
		// A browser may change between ::1 and 127.0.0.1 with every connection.
		return netip.MustParsePrefix("127.0.0.1/32")
	}
	n := 32
	if ip.Is6() {
		n = 64
	}
	p, err := ip.Prefix(n)
	if err != nil {
		return netip.Prefix{}
	}
	return p
}
