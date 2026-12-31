package carry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"math/rand/v2"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

const (
	tries       = 5
	stallTime   = 60 * time.Second
	greetTime   = 20 * time.Second // for agreeing on keys
	idleTime    = 30 * time.Second // connections are kept this long
	longestWait = time.Minute      // that a target may ask for
	slowest     = 20_000           // bytes a second that must still work
)

// line is the way to the outside. It keeps connections for a moment, because
// a copy consists of many objects.
type line struct {
	anywhere bool // tests: the target is this machine
	pause    time.Duration
	stall    time.Duration

	web     [2]*http.Transport // for the internet, and with the own network
	regions sync.Map           // of buckets, as their storage named them

	mu   sync.Mutex
	idle map[string][]*session
}

// newLine trusts the authorities of the system unless others are given.
func newLine(roots *x509.CertPool) *line {
	l := &line{pause: 500 * time.Millisecond, stall: stallTime, idle: map[string][]*session{}}
	for i, own := range []bool{false, true} {
		l.web[i] = &http.Transport{ // no proxy from the environment
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			DialContext:         func(ctx context.Context, network, addr string) (net.Conn, error) { return l.dial(ctx, addr, own) },
			TLSHandshakeTimeout: greetTime, IdleConnTimeout: idleTime, MaxIdleConnsPerHost: transfers,
			ExpectContinueTimeout: 2 * time.Second, DisableCompression: true}
	}
	return l
}

func (l *line) client(own bool) *http.Client {
	t := l.web[0]
	if own {
		t = l.web[1]
	}
	// A signature is meant for one address, so no redirection is followed.
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (l *line) site(ctx context.Context, p Place, op string) (site, error) {
	switch p.Kind {
	case S3:
		return newS3(l, p)
	case SFTP:
		return l.newSFTP(ctx, p, op)
	}
	return nil, otherKind()
}

// dial connects. The address is checked after the name was resolved.
func (l *line) dial(ctx context.Context, addr string, own bool) (net.Conn, error) {
	d := sender.Dialer(own)
	if l.anywhere {
		d.Control = nil
	}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	v := &live{Conn: c, stall: l.stall}
	v.touch()
	return v, nil
}

// retry repeats what may succeed later. fn returns explained errors.
func (l *line) retry(ctx context.Context, fn func() error) error {
	for i := 0; ; i++ {
		err := fn()
		if ctx.Err() != nil && err != nil {
			return ctx.Err()
		}
		if err == nil || !again(err) || i == tries-1 {
			return err
		}
		wait := l.pause << i
		wait += rand.N(wait/2 + 1) //nolint:gosec // only spreads the load
		if after := asked(err); after > longestWait {
			return err
		} else if after > wait {
			wait = after
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// live is a connection that may take as long as it needs, but not stand still.
type live struct {
	net.Conn
	stall time.Duration
	sent  atomic.Int64 // since the other side was last heard
}

// touch gives new time. What was written can still wait in the memory of the
// system, which nobody sees; on a slow line that alone takes minutes.
func (c *live) touch() {
	waiting := time.Duration(min(c.sent.Load(), 4<<20)) * time.Second / slowest
	_ = c.SetDeadline(time.Now().Add(c.stall + waiting))
}

func (c *live) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.sent.Store(0)
		c.touch()
	}
	return n, err
}

func (c *live) Write(p []byte) (n int, err error) {
	for len(p) > 0 && err == nil {
		c.touch()
		var k int
		k, err = c.Conn.Write(p[:min(len(p), 32<<10)])
		c.sent.Add(int64(k))
		n, p = n+k, p[k:]
	}
	c.touch()
	return n, err
}
