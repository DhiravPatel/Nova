package gate

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"hash/maphash"
	"log/slog"
	"math"
	"math/bits"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	batchEvery = 10 * time.Second

	// Limits of what is kept until Core has taken it. If Core is away for
	// longer, the oldest minutes are given up and counted as lost.
	keepMinutes = 15
	maxMinutes  = 5_000 // of all sites together
	maxWays     = 5_000
	maxPages    = 500 // of one site
	allPages    = 5_000
	maxOrigins  = 100
	allOrigins  = 1_000
	maxLine     = 64 << 10

	// Pauses between two looks at the port: short after more than few lines,
	// none after many, and slowly longer again while it is calm.
	calmPause  = 100 * time.Millisecond
	shortPause = 30 * time.Millisecond
	few        = 20
	many       = 64
	atOnce     = 256
)

// hit is one request as the web server reported it.
type hit struct {
	key, site     string
	visitor       string // address, shortened by the web server, or ""
	path          string
	origin        string // name of the referring site
	agent         string
	status        int
	bytes, tookMs int64
	port          int // of the target, 0 for none
}

type spot struct {
	site string
	at   int64
}

type wayAt struct {
	spot
	port int
}

type place struct{ site, name string }

// counter adds up reports. Everything is counted into one sum, which Core
// takes every few seconds; if it does not, the sum goes on growing within its
// limits instead of a queue.
type counter struct {
	core  rpc.Dialer
	log   *slog.Logger
	seed  maphash.Seed
	now   func() time.Time
	every time.Duration // between batches

	targets chan *Traffic

	mu      sync.Mutex
	key     string
	minutes map[spot]*Minute
	ways    map[wayAt]*Way
	pages   map[place]*Page
	origins map[place]int64
	// Pages and origins of each site, for the limits.
	nPages, nOrigins map[string]int
	lost             int64
	// seen lives longer than a batch: a visitor counts once in a minute.
	seen   map[spot]*visitors
	robots *robots
}

type visitors struct {
	distinct
	told int64
}

func newCounter(core rpc.Dialer, log *slog.Logger) *counter {
	c := &counter{core: core, log: log, seed: maphash.MakeSeed(), now: time.Now, every: batchEvery, targets: make(chan *Traffic, 1), seen: map[spot]*visitors{}}
	c.robots = newRobots(c.seed)
	c.empty()
	return c
}

func (c *counter) empty() {
	c.ways = map[wayAt]*Way{}
	c.minutes, c.pages, c.origins = map[spot]*Minute{}, map[place]*Page{}, map[place]int64{}
	c.nPages, c.nOrigins, c.lost = map[string]int{}, map[string]int{}, 0
}

// aim says where reports arrive from now on; nil: nowhere.
func (c *counter) aim(t *Traffic) {
	for {
		select {
		case c.targets <- t:
			return
		default:
		}
		select { // only the newest counts
		case <-c.targets:
		default:
		}
	}
}

func (c *counter) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { c.deliver(ctx) })
	var now Traffic
	stop := func() {}
	defer func() { stop() }()
	for {
		var next Traffic
		select {
		case <-ctx.Done():
			return
		case t := <-c.targets:
			if t != nil {
				next = *t
			}
		}
		c.mu.Lock()
		c.key = next.Key
		c.mu.Unlock()
		if next.Port == now.Port {
			continue
		}
		now = next
		stop()
		stop = func() {}
		if now.Port < 1 || now.Port > 65535 {
			continue
		}
		inner, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		stop = func() { cancel(); <-done }
		go func() {
			defer close(done)
			again(inner, c.log, "counting requests", func() error { return c.receive(inner, now.Port) })
		}()
	}
}

func (c *counter) receive(ctx context.Context, port int) error {
	l, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return err
	}
	defer l.Close()
	defer context.AfterFunc(ctx, func() { l.Close() })()
	// Room for a burst; the system may give less.
	_ = l.SetReadBuffer(4 << 20)
	raw, err := l.SyscallConn()
	if err != nil {
		return err
	}
	buf, pause := make([]byte, maxLine), shortPause
	for {
		n := 0
		var failed error
		// Reads what is there and waits only if that is nothing.
		err := raw.Read(func(fd uintptr) bool {
			for n < atOnce {
				k, err := syscall.Read(int(fd), buf)
				switch err {
				case nil:
					n++
					c.line(buf[:k])
				case syscall.EINTR:
				case syscall.EAGAIN:
					return n > 0
				default:
					failed = err
					return true
				}
			}
			return true
		})
		if err = errors.Join(err, failed); err != nil {
			return err
		}
		// Waking up costs ten times as much as counting one line, so lines
		// are gathered. The system keeps some hundreds meanwhile; what a jump
		// to thousands in a second loses in the first moment, is lost.
		if n > few {
			pause = shortPause
		} else {
			pause = min(pause+pause/8, calmPause)
		}
		if n < many {
			time.Sleep(pause)
		}
	}
}

func (c *counter) miss() {
	c.mu.Lock()
	c.lost++
	c.mu.Unlock()
}

func (c *counter) line(b []byte) {
	h, ok := parse(b)
	if !ok {
		c.miss()
		return
	}
	c.add(h)
}

func (c *counter) add(h hit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Only the web server knows the key. Other programs on this server can
	// reach the port as well and must not invent requests.
	if c.key == "" || subtle.ConstantTimeCompare([]byte(c.key), []byte(h.key)) != 1 ||
		h.site == "" || len(h.site) > 64 || h.status < 100 || h.status > 599 {
		c.lost++
		return
	}
	now := c.now().Unix()
	at := spot{h.site, now - now%60}
	m := c.minutes[at]
	if m == nil {
		if len(c.minutes) >= maxMinutes {
			c.lost++
			return
		}
		m = &Minute{Site: h.site, At: at.at}
		c.minutes[at] = m
	}
	var who uint64
	if h.visitor != "" {
		who = maphash.String(c.seed, h.visitor)
		v := c.seen[at]
		if v == nil {
			v = &visitors{}
			c.seen[at] = v
		}
		v.add(who)
	}
	if c.robots.is(h, who, at.at) {
		m.Robots++
	} else {
		m.People++
	}
	took, size := max(h.tookMs, 0), max(h.bytes, 0)
	m.Status[h.status/100-1]++
	m.Bytes += min(size, math.MaxInt64-m.Bytes)
	i := 0
	for i < len(TimeBounds) && took > TimeBounds[i] {
		i++
	}
	m.Times[i]++
	if x := c.way(wayAt{at, h.port}); x != nil {
		x.Requests++
		if h.status >= 500 {
			x.Failed++
		}
		x.Times[i]++
	}
	c.page(h, took)
	if h.origin != "" {
		c.origin(h.site, h.origin)
	}
}

// way returns the place to count, or nil if there are too many.
func (c *counter) way(k wayAt) *Way {
	w := c.ways[k]
	if w == nil && len(c.ways) < maxWays {
		w = &Way{Site: k.site, Port: k.port, At: k.at}
		c.ways[k] = w
	}
	return w
}

func (c *counter) page(h hit, took int64) {
	k := place{h.site, cover(h.path)}
	p := c.pages[k]
	if p == nil {
		if k.name != "" && (c.nPages[h.site] >= maxPages || len(c.pages) >= allPages) {
			k.name = ""
			p = c.pages[k]
		}
		if p == nil {
			// The rest has its own place beyond the limits.
			p = &Page{Site: h.site, Path: k.name}
			c.pages[k] = p
			c.nPages[h.site]++
		}
	}
	p.Count++
	switch {
	case h.status == 404 || h.status == 410:
		p.Missing++
	case h.status >= 500:
		p.Failed++
	}
	p.TotalMs += min(took, math.MaxInt64-p.TotalMs)
	p.MaxMs = max(p.MaxMs, took)
}

func (c *counter) origin(site, host string) {
	if !hostLike(host) {
		return
	}
	k := place{site, host}
	if _, ok := c.origins[k]; !ok {
		if c.nOrigins[site] >= maxOrigins || len(c.origins) >= allOrigins {
			return // the smallest ones are missing in the list, nothing else
		}
		c.nOrigins[site]++
	}
	c.origins[k]++
}

func hostLike(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for i := range len(s) {
		if ch := s[i]; !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '.' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}

// take hands out the sum and begins a new one.
func (c *counter) take() (Batch, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now().Unix()
	if len(c.minutes) == 0 && c.lost == 0 {
		c.old(now)
		return Batch{}, false
	}
	b := Batch{Minutes: make([]Minute, 0, len(c.minutes)), Pages: make([]Page, 0, len(c.pages)), Origins: make([]Origin, 0, len(c.origins)), Lost: c.lost}
	for at, m := range c.minutes {
		if v := c.seen[at]; v != nil {
			// Core adds, so only those that came since the last batch.
			if n := v.count(); n > v.told {
				m.Visitors += n - v.told
				v.told = n
			}
		}
		b.Minutes = append(b.Minutes, *m)
	}
	for _, w := range c.ways {
		b.Ways = append(b.Ways, *w)
	}
	for _, p := range c.pages {
		b.Pages = append(b.Pages, *p)
	}
	for k, n := range c.origins {
		b.Origins = append(b.Origins, Origin{k.site, k.name, n})
	}
	c.empty()
	c.old(now)
	return b, true
}

// old replaces the visitors of minutes that are over by their number.
func (c *counter) old(now int64) {
	for at, v := range c.seen {
		if now-at.at < 60 {
			continue
		}
		if m := c.minutes[at]; m != nil {
			m.Visitors += max(v.count()-v.told, 0)
		}
		delete(c.seen, at)
	}
}

// trim gives up the oldest minutes while Core is away.
func (c *counter) trim() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now().Unix()
	c.old(now)
	for at, m := range c.minutes {
		if at.at < now-keepMinutes*60 {
			c.lost += m.People + m.Robots
			delete(c.minutes, at)
		}
	}
	for k := range c.ways {
		if k.at < now-keepMinutes*60 {
			delete(c.ways, k)
		}
	}
}

// deliver keeps a stream to Core and sends the sum. While there is none, the
// sum stays here.
func (c *counter) deliver(ctx context.Context) {
	var call *rpc.Call
	var over chan struct{}
	hang := func() {
		if call != nil {
			call.Close()
			call = nil
		}
	}
	send := func(ctx context.Context) {
		if call != nil {
			select {
			case <-over:
				hang()
			default:
			}
		}
		if !c.any() {
			return
		}
		if call == nil {
			// Not bound to ctx, which has ended already for the last batch.
			n, err := rpc.Open(context.WithoutCancel(ctx), c.core, rpc.Request{Op: "internal." + OpTraffic, Params: json.RawMessage("{}")})
			if err != nil {
				c.trim()
				return
			}
			call, over = n, make(chan struct{})
			go func(done chan struct{}) {
				defer close(done)
				_, err := n.Result() // Core only speaks when it is over
				c.log.Debug("core ended the stream of numbers", "err", err)
			}(over)
			// A refusal comes at once. Without this look the first batch
			// after each attempt would be gone.
			select {
			case <-over:
				hang()
				c.trim()
				return
			case <-time.After(settle):
			}
		}
		if b, ok := c.take(); ok {
			if err := call.Send(b); err != nil {
				c.back(b)
				hang()
				c.trim()
			}
		}
	}
	t := time.NewTicker(c.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			last := make(chan struct{})
			go func() {
				defer close(last)
				defer hang()
				send(ctx)
				if call != nil {
					_ = call.CloseSend()
					select { // until Core has read it
					case <-over:
					case <-time.After(time.Second):
					}
				}
			}()
			select {
			case <-last:
			case <-time.After(3 * time.Second):
			}
			return
		case <-t.C:
			send(ctx)
		}
	}
}

const settle = 100 * time.Millisecond

func (c *counter) any() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.minutes) == 0 && c.lost == 0 {
		c.old(c.now().Unix())
		return false
	}
	return true
}

// back adds a batch that did not reach Core to what was counted meanwhile.
func (c *counter) back(b Batch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lost += b.Lost
	for _, m := range b.Minutes {
		at := spot{m.Site, m.At}
		if v := c.seen[at]; v != nil {
			v.told -= m.Visitors
			m.Visitors = 0
		}
		n := c.minutes[at]
		if n == nil {
			c.minutes[at] = &m
			continue
		}
		n.People += m.People
		n.Robots += m.Robots
		n.Visitors += m.Visitors
		n.Bytes += min(m.Bytes, math.MaxInt64-n.Bytes)
		for i := range m.Status {
			n.Status[i] += m.Status[i]
		}
		for i := range m.Times {
			n.Times[i] += m.Times[i]
		}
	}
	for _, w := range b.Ways {
		n := c.way(wayAt{spot{w.Site, w.At}, w.Port})
		if n == nil {
			continue
		}
		n.Requests += w.Requests
		n.Failed += w.Failed
		for i := range w.Times {
			n.Times[i] += w.Times[i]
		}
	}
	for _, p := range b.Pages {
		k := place{p.Site, p.Path}
		n := c.pages[k]
		if n == nil {
			if p.Path != "" && (c.nPages[p.Site] >= maxPages || len(c.pages) >= allPages) {
				k.name, p.Path = "", ""
				n = c.pages[k]
			}
			if n == nil {
				c.pages[k] = &p
				c.nPages[p.Site]++
				continue
			}
		}
		n.Count += p.Count
		n.Missing += p.Missing
		n.Failed += p.Failed
		n.TotalMs += min(p.TotalMs, math.MaxInt64-n.TotalMs)
		n.MaxMs = max(n.MaxMs, p.MaxMs)
	}
	for _, o := range b.Origins {
		k := place{o.Site, o.Host}
		if _, ok := c.origins[k]; !ok {
			if c.nOrigins[o.Site] >= maxOrigins || len(c.origins) >= allOrigins {
				continue
			}
			c.nOrigins[o.Site]++
		}
		c.origins[k] += o.Count
	}
}

// distinct counts different values: exactly while they are few, then by
// HyperLogLog with an error of about two percent and a fixed size.
type distinct struct {
	few  map[uint64]struct{}
	many []uint8
}

const (
	exactly  = 256
	register = 11
)

func (d *distinct) add(h uint64) {
	if d.many == nil {
		if d.few == nil {
			d.few = map[uint64]struct{}{}
		}
		d.few[h] = struct{}{}
		if len(d.few) <= exactly {
			return
		}
		d.many = make([]uint8, 1<<register)
		for h := range d.few {
			d.mark(h)
		}
		d.few = nil
		return
	}
	d.mark(h)
}

func (d *distinct) mark(h uint64) {
	i := h >> (64 - register)
	r := uint8(bits.LeadingZeros64(h<<register|1<<(register-1)) + 1)
	d.many[i] = max(d.many[i], r)
}

func (d *distinct) count() int64 {
	if d.many == nil {
		return int64(len(d.few))
	}
	const m = 1 << register
	sum, none := 0.0, 0
	for _, r := range d.many {
		sum += 1 / float64(uint64(1)<<r)
		if r == 0 {
			none++
		}
	}
	e := 0.7213 / (1 + 1.079/m) * m * m / sum
	if e <= 2.5*m && none > 0 {
		e = m * math.Log(float64(m)/float64(none))
	}
	return int64(math.Round(e))
}

// oneAddress brings an address into one form, so that the same visitor is
// not counted twice.
func oneAddress(s string) string {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().String()
	}
	return ""
}
