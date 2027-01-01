package builder

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

// PackageHosts are the sources of packages that a narrow build may reach.
// Programs that packages load from elsewhere while they install (GitHub, own
// servers) are not among them.
var PackageHosts = []string{
	"registry.npmjs.org", "registry.yarnpkg.com", "repo.yarnpkg.com", "npm.jsr.io",
	"pypi.org", "files.pythonhosted.org",
	"nodejs.org", // headers for modules that are compiled
}

const waysMax = 128

// way leads narrow builds to the sources of packages: a proxy that opens
// connections to PackageHosts at port 443 and to nothing else. It is a border
// only together with the limits of the steps (confine_linux.go): these may
// connect to its port alone. In development it is a mere offer.
type way struct {
	port  int
	l     net.Listener
	slots chan struct{}
	hosts []string
	dial  func(ctx context.Context, network, address string) (net.Conn, error)
}

func openWay() (*way, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !sender.Outside(a.Addr(), false) {
			return syscall.EACCES
		}
		return nil
	}}
	w := &way{port: l.Addr().(*net.TCPAddr).Port, l: l, slots: make(chan struct{}, waysMax), hosts: PackageHosts, dial: d.DialContext}
	go w.serve()
	return w, nil
}

func (w *way) close() { w.l.Close() }

func (w *way) env() (out []string) {
	a := "http://127.0.0.1:" + strconv.Itoa(w.port)
	for _, n := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		out = append(out, n+"="+a)
	}
	return append(out, "NODE_USE_ENV_PROXY=1")
}

func (w *way) serve() {
	for {
		c, err := w.l.Accept()
		if err != nil {
			return
		}
		select {
		case w.slots <- struct{}{}:
			go func() { defer func() { <-w.slots }(); w.one(c) }()
		default:
			c.Close()
		}
	}
}

func (w *way) one(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	b := bufio.NewReaderSize(io.LimitReader(c, 16<<10), 16<<10)
	r, err := http.ReadRequest(b)
	if err != nil {
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if r.Method != http.MethodConnect || err != nil || port != "443" || !slices.Contains(w.hosts, strings.ToLower(strings.TrimSuffix(host, "."))) {
		_, _ = io.WriteString(c, "HTTP/1.1 403 This build may only reach sources of packages\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	to, err := w.dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 The source of packages does not answer\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	defer to.Close()
	_ = c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		return
	}
	// What was read ahead belongs to the other side already.
	if n := b.Buffered(); n > 0 {
		x, _ := b.Peek(n)
		if _, err := to.Write(x); err != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	pass := func(to, from net.Conn) {
		_, _ = io.Copy(to, from)
		if t, ok := to.(*net.TCPConn); ok {
			_ = t.CloseWrite()
		}
		done <- struct{}{}
	}
	go pass(to, c)
	go pass(c, to)
	<-done
	<-done
}
