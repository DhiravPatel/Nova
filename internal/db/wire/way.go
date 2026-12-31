package wire

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/db"
)

const (
	dialTime = 8 * time.Second
	// dropTime is how long a statement may take to stop when it is told to.
	// Then the connection is given up. It is shorter than Core's patience.
	dropTime = 8 * time.Second
	// repeatTime: a request to stop that comes before the statement has begun
	// has no effect, so it is repeated.
	repeatTime = 300 * time.Millisecond
)

var errForbidden = errors.New("NOVA makes no connections to this address")

// Addresses at which clouds hand out secrets of the machine, beside the
// link-local ones, and ranges that are no machine.
var forbidden = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("100.100.100.200/32"), netip.MustParsePrefix("192.0.0.192/32"),
	netip.MustParsePrefix("fd00:ec2::/32"), netip.MustParsePrefix("fd20:ce::254/128"), netip.MustParsePrefix("fec0::/10"),
}

// Addresses of version 4 can hide in these.
var embedded = []struct {
	in netip.Prefix
	at int
}{{netip.MustParsePrefix("64:ff9b::/96"), 12}, {netip.MustParsePrefix("64:ff9b:1::/48"), 12}, {netip.MustParsePrefix("2002::/16"), 2}, {netip.MustParsePrefix("::/96"), 12}}

// allowed: databases are on this machine, in private networks and outside.
func allowed(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	if a.IsLoopback() {
		return true
	}
	if a.Is6() {
		b := a.As16()
		for _, e := range embedded {
			if e.in.Contains(a) {
				return allowed(netip.AddrFrom4([4]byte(b[e.at : e.at+4])))
			}
		}
	}
	return !slices.ContainsFunc(forbidden, func(p netip.Prefix) bool { return p.Contains(a) })
}

// dialer looks at the address that is really used, after the name was resolved.
func dialer() *net.Dialer {
	return &net.Dialer{Timeout: dialTime, Control: func(_, address string, _ syscall.RawConn) error {
		if a, err := netip.ParseAddrPort(address); err != nil || !allowed(a.Addr()) {
			return errForbidden
		}
		return nil
	}}
}

// way leads to one database server, directly or through another machine. All
// connections of a session take it, also the one that stops a statement.
type way struct {
	a      db.Address
	target string // host:port
	tls    *tls.Config
	cert   *seen
	ssh    *ssh.Client
	ready  net.Conn // already connected, by a test
}

func check(a db.Address) error {
	wrong := func(m string) error { return &db.Failure{Class: db.FailOther, Message: m} }
	if a.Kind != db.Postgres && a.Kind != db.MySQL && a.Kind != db.MariaDB {
		return wrong("this kind of database is not known")
	}
	// A path would be a socket of this machine, a list would be several servers.
	if a.Host == "" || strings.ContainsAny(a.Host, " /@%,\\\r\n\t\x00") {
		return &db.Failure{Class: db.FailName, Message: "this is not the name of a server"}
	}
	if _, err := netip.ParseAddr(a.Host); err != nil && strings.Contains(a.Host, ":") {
		return &db.Failure{Class: db.FailName, Message: "the name of the server contains a colon"}
	}
	if a.Port < 1 || a.Port > 65535 {
		return &db.Failure{Class: db.FailPort, Message: "the port is not between 1 and 65535"}
	}
	if a.User == "" {
		return &db.Failure{Class: db.FailPassword, Message: "the name of the account is missing"}
	}
	if strings.ContainsRune(a.User+a.Database+a.Password, 0) {
		return wrong("the access data contain a character that no database allows")
	}
	return nil
}

func newWay(a db.Address) (*way, error) {
	if err := check(a); err != nil {
		return nil, err
	}
	w := &way{a: a, target: net.JoinHostPort(a.Host, strconv.Itoa(a.Port)), cert: &seen{}}
	var err error
	w.tls, err = w.cert.config(a)
	return w, err
}

// open makes the connection to the machine in between, if there is one.
func (w *way) open(ctx context.Context) error {
	if w.a.Via == nil {
		return nil
	}
	c, err := through(ctx, *w.a.Via)
	w.ssh = c
	return err
}

func (w *way) close() {
	if w.ready != nil {
		w.ready.Close()
	}
	if w.ssh != nil {
		w.ssh.Close()
	}
}

// dial connects to the server. address is target, or what a former connection
// had: a statement has to be stopped at the server where it runs.
func (w *way) dial(ctx context.Context, address string) (net.Conn, error) {
	if c := w.ready; c != nil {
		w.ready = nil
		return c, nil
	}
	if w.ssh == nil {
		c, err := dialer().DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, err
		}
		return &line{Conn: c}, nil
	}
	// The name is resolved over there, so only a plain address can be checked.
	if a, err := netip.ParseAddr(w.a.Host); err == nil && !allowed(a) {
		return nil, errForbidden
	}
	ctx, cancel := context.WithTimeout(ctx, dialTime)
	defer cancel()
	c, err := w.ssh.DialContext(ctx, "tcp", w.target)
	if err != nil {
		return nil, err
	}
	return &line{Conn: c, address: tunnelled(w.target)}, nil
}

type tunnelled string

func (tunnelled) Network() string  { return "tcp" }
func (t tunnelled) String() string { return string(t) }

// line is a connection that counts what it receives. Channels of SSH know no
// deadlines; there the connection is closed instead, which ends every waiting.
type line struct {
	net.Conn
	address tunnelled // only through another machine
	got     atomic.Int64
	timer   atomic.Pointer[time.Timer]
}

func (l *line) Read(b []byte) (int, error) {
	n, err := l.Conn.Read(b)
	l.got.Add(int64(n))
	return n, err
}

func (l *line) RemoteAddr() net.Addr {
	if l.address != "" {
		return l.address
	}
	return l.Conn.RemoteAddr()
}

func (l *line) SetDeadline(t time.Time) error {
	if l.address == "" {
		return l.Conn.SetDeadline(t)
	}
	var next *time.Timer
	if !t.IsZero() {
		next = time.AfterFunc(time.Until(t), func() { l.Conn.Close() })
	}
	if old := l.timer.Swap(next); old != nil {
		old.Stop()
	}
	return nil
}

func (l *line) SetReadDeadline(t time.Time) error {
	if l.address == "" {
		return l.Conn.SetReadDeadline(t)
	}
	return l.SetDeadline(t)
}

func (l *line) SetWriteDeadline(t time.Time) error {
	if l.address == "" {
		return l.Conn.SetWriteDeadline(t)
	}
	return l.SetDeadline(t)
}

func (l *line) Close() error {
	if old := l.timer.Swap(nil); old != nil {
		old.Stop()
	}
	return l.Conn.Close()
}
