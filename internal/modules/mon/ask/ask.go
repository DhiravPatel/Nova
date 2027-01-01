// Package ask puts one question to an address and measures each part of the
// answer (MON-13). It runs in the sender, because Core has no contact with
// the network (docs/decisions/checks.md).
//
// The address comes from a person, and the name behind it from a foreign name
// server. So every address is judged at the moment of connecting, for each
// redirection again. Nothing of the answer leaves this package except numbers
// and a reason, so a check cannot be used to read something.
package ask

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Op is the only operation.
const Op = "check.ask"

// Kinds of questions.
const (
	Web         = "web"
	Port        = "port"
	Name        = "name"
	Certificate = "certificate"
)

// In is one question.
type In struct {
	Kind string `json:"kind"`
	// Target is a complete address for web, otherwise a name or number.
	Target string `json:"target"`
	Port   int    `json:"port"`
	// Expect is a text that the page must contain, or for a name an address
	// that it must lead to.
	Expect string `json:"expect"`
	// Inner also permits private networks and all ports of this machine. Core
	// sets it only for people who look after the whole server.
	Inner   bool  `json:"inner"`
	Timeout int64 `json:"timeoutMs"`
}

// Reasons of a failure.
const (
	BadName     = "name"        // there is no such name
	NoName      = "resolver"    // the name server does not answer
	Refused     = "refused"     // nobody listens
	Timeout     = "timeout"     // no answer in time
	Unreachable = "unreachable" // no way to it
	BadCert     = "certificate" // not valid
	BadStatus   = "status"      // the answer is an error
	Robots      = "robots"      // protection against robots
	SignIn      = "sign-in"     // a sign-in is needed
	BadContent  = "content"     // the expected text is missing
	Inside      = "inside"      // leads to a place that may not be asked
	Loop        = "loop"        // it passes on too often
	Broken      = "broken"      // the answer ended or is none
)

// Out is the answer. Times are in milliseconds.
type Out struct {
	OK      bool    `json:"ok"`
	Reason  string  `json:"reason,omitempty"`
	Status  int     `json:"status,omitempty"`
	Name    float64 `json:"name"`
	Connect float64 `json:"connect"`
	Encrypt float64 `json:"encrypt"`
	Wait    float64 `json:"wait"` // until the first byte
	Read    float64 `json:"read"`
	Total   float64 `json:"total"`
	Ends    string  `json:"ends,omitempty"` // of the certificate
	Moved   int     `json:"moved,omitempty"`
}

const (
	most      = 256 << 10 // of a page
	redirects = 5
	longest   = 30 * time.Second
	shortest  = time.Second
	Usual     = 10 * time.Second
)

var errInside = errors.New("address inside")

// Asker is the running part. The zero value is the strict one.
type Asker struct {
	roots    *x509.CertPool
	permit   func(netip.AddrPort, bool) bool // replaced in tests
	resolver *net.Resolver

	mu   sync.Mutex
	own  []netip.Addr
	seen time.Time
}

// Handlers are the operations for the sender.
func Handlers() map[string]rpc.Handler {
	a := &Asker{}
	return map[string]rpc.Handler{Op: func(ctx context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(r.Params, &in); err != nil {
			return nil, err
		}
		return a.Ask(ctx, in)
	}}
}

func clean(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

// itself tells whether an address belongs to this machine.
func (a *Asker) itself(x netip.Addr) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.seen) > 10*time.Second {
		a.own, a.seen = nil, time.Now()
		l, err := net.InterfaceAddrs()
		if err != nil {
			return true // whoever does not know asks nobody
		}
		for _, n := range l {
			if p, err := netip.ParsePrefix(n.String()); err == nil {
				a.own = append(a.own, clean(p.Addr()))
			}
		}
	}
	return slices.Contains(a.own, x)
}

// Allowed decides about one address. The own public one may be asked at the
// doors for visitors, which are open to everybody anyway. Everything else of
// this machine and its private networks needs inner. The description service
// of cloud providers hands out keys and is never asked.
func Allowed(to netip.AddrPort, own, inner bool) bool {
	x := clean(to.Addr())
	if !x.IsValid() || to.Port() == 0 {
		return false
	}
	if sender.Outside(x, false) {
		return !own || inner || to.Port() == 80 || to.Port() == 443
	}
	if !inner {
		return false
	}
	return x == netip.MustParseAddr("127.0.0.1") || x == netip.IPv6Loopback() || sender.Outside(x, true)
}

func (a *Asker) control(inner bool) func(string, string, syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		p, err := netip.ParseAddrPort(address)
		if err != nil {
			return errInside
		}
		ok := false
		if a.permit != nil {
			ok = a.permit(p, inner)
		} else {
			ok = Allowed(p, a.itself(clean(p.Addr())), inner)
		}
		if !ok {
			return errInside
		}
		return nil
	}
}

var host = regexp.MustCompile(`^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$`)

// Check tells whether a question has a sensible form. Core asks the same
// before it stores one.
func Check(in In) error {
	if in.Timeout != 0 && (in.Timeout < shortest.Milliseconds() || in.Timeout > longest.Milliseconds()) {
		return fault.Invalid("timeout", "Choose between 1 and 30 seconds.")
	}
	if len(in.Expect) > 200 || strings.ContainsAny(in.Expect, "\x00\r\n") {
		return fault.Invalid("expect", "Use at most 200 characters in one line.")
	}
	if in.Kind == Web {
		u, err := url.Parse(in.Target)
		if err != nil || len(in.Target) > 2000 || u.Scheme != "http" && u.Scheme != "https" || u.Opaque != "" || strings.ContainsFunc(in.Target, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return fault.Invalid("target", "Enter a complete address that begins with https:// or http://.")
		}
		if u.User != nil {
			return fault.Invalid("target", "Leave out the name and the password. Use an address that needs no sign-in.")
		}
		if p := u.Port(); p != "" {
			if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
				return fault.Invalid("target", "This port does not exist.")
			}
		}
		return where(u.Hostname())
	}
	if !slices.Contains([]string{Port, Name, Certificate}, in.Kind) {
		return fault.Invalid("kind", "Choose a web address, a port, a name or a certificate.")
	}
	if in.Kind != Name && (in.Port < 1 || in.Port > 65535) {
		return fault.Invalid("port", "Choose a port from 1 to 65535.")
	}
	if in.Kind == Name {
		if _, err := netip.ParseAddr(in.Target); err == nil {
			return fault.Invalid("target", "Enter a name, not a number.")
		}
		if in.Expect != "" {
			if _, err := netip.ParseAddr(in.Expect); err != nil {
				return fault.Invalid("expect", "Enter the address to which the name must lead.")
			}
		}
	}
	return where(in.Target)
}

func where(h string) error {
	if a, err := netip.ParseAddr(h); err == nil && a.Zone() == "" {
		return nil
	}
	if len(h) > 253 || !host.MatchString(h) {
		return fault.Invalid("target", "Enter the name of a server, such as shop.example.org.")
	}
	return nil
}

func ms(d time.Duration) float64 { return max(0, float64(d.Microseconds())/1000) }

// Ask asks once. A failure of the other side is an answer and no error.
func (a *Asker) Ask(ctx context.Context, in In) (Out, error) {
	if err := Check(in); err != nil {
		return Out{}, err
	}
	d := Usual
	if in.Timeout > 0 {
		d = time.Duration(in.Timeout) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	at := time.Now()
	var out Out
	switch in.Kind {
	case Web:
		out = a.web(ctx, in)
	case Port:
		out = a.port(ctx, in)
	case Name:
		out = a.name(ctx, in)
	case Certificate:
		out = a.certificate(ctx, in)
	}
	out.Total = ms(time.Since(at))
	out.OK = out.Reason == ""
	return out, nil
}

func reason(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var n net.Error
	switch {
	case errors.Is(err, errInside):
		return Inside
	case errors.As(err, &dns) && dns.IsNotFound:
		return BadName
	case errors.As(err, &dns):
		return NoName
	case errors.As(err, &cert):
		return BadCert
	case errors.Is(err, syscall.ECONNREFUSED):
		return Refused
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &n) && n.Timeout():
		return Timeout
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EADDRNOTAVAIL):
		return Unreachable
	}
	return Broken
}

// connect looks up the name and connects, each measured.
func (a *Asker) connect(ctx context.Context, in In, out *Out) (net.Conn, error) {
	d := &net.Dialer{Control: a.control(in.Inner), Resolver: a.resolver}
	var began, found time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { began = time.Now() },
		DNSDone:  func(httptrace.DNSDoneInfo) { found = time.Now() },
	})
	at := time.Now()
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(strings.TrimSuffix(in.Target, "."), strconv.Itoa(in.Port)))
	if !began.IsZero() && !found.IsZero() {
		out.Name = ms(found.Sub(began))
	}
	out.Connect = max(0, ms(time.Since(at))-out.Name)
	return c, err
}

func (a *Asker) port(ctx context.Context, in In) (out Out) {
	c, err := a.connect(ctx, in, &out)
	if err != nil {
		out.Reason = reason(err)
		return out
	}
	c.Close()
	return out
}

func (a *Asker) certificate(ctx context.Context, in In) (out Out) {
	c, err := a.connect(ctx, in, &out)
	if err != nil {
		out.Reason = reason(err)
		return out
	}
	defer c.Close()
	name := strings.TrimSuffix(in.Target, ".")
	at := time.Now()
	// It is judged below, so that the end of a bad one is known as well.
	// Nothing is sent over this connection.
	t := tls.Client(c, &tls.Config{ServerName: name, InsecureSkipVerify: true}) //nolint:gosec // verified by hand
	err = t.HandshakeContext(ctx)
	out.Encrypt = ms(time.Since(at))
	if err != nil {
		if out.Reason = reason(err); out.Reason == Broken {
			out.Reason = BadCert
		}
		return out
	}
	l := t.ConnectionState().PeerCertificates
	out.Ends = l[0].NotAfter.UTC().Format(time.RFC3339)
	between := x509.NewCertPool()
	for _, x := range l[1:] {
		between.AddCert(x)
	}
	if _, err := l[0].Verify(x509.VerifyOptions{DNSName: name, Roots: a.roots, Intermediates: between}); err != nil {
		out.Reason = BadCert
	}
	return out
}

func (a *Asker) name(ctx context.Context, in In) (out Out) {
	r := a.resolver
	if r == nil {
		r = net.DefaultResolver
	}
	at := time.Now()
	l, err := r.LookupNetIP(ctx, "ip", strings.TrimSuffix(in.Target, ".")+".")
	out.Name = ms(time.Since(at))
	if err != nil {
		out.Reason = reason(err)
		return out
	}
	if !in.Inner { // what is inside is not told, not even by yes or no
		for _, x := range l {
			if !sender.Outside(x, false) && a.permit == nil {
				out.Reason = Inside
				return out
			}
		}
	}
	if want, err := netip.ParseAddr(in.Expect); err == nil && !slices.ContainsFunc(l, func(x netip.Addr) bool { return clean(x) == clean(want) }) {
		out.Reason = BadContent
	}
	return out
}

// signs of a guard that lets browsers pass and programs not.
func guarded(r *http.Response, body []byte) bool {
	if r.StatusCode != 403 && r.StatusCode != 429 && r.StatusCode != 503 && r.StatusCode != 202 {
		return false
	}
	for _, h := range []string{"Cf-Mitigated", "X-Datadome", "X-Amzn-Waf-Action", "X-Sucuri-Block"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	b := bytes.ToLower(body)
	for _, s := range []string{"captcha", "cf-chl", "challenge-platform", "are you a robot", "are you human", "verify you are human", "enable javascript and cookies"} {
		if bytes.Contains(b, []byte(s)) {
			return true
		}
	}
	return false
}

var errLoop = errors.New("too many redirections")

func (a *Asker) web(ctx context.Context, in In) (out Out) {
	d := &net.Dialer{Control: a.control(in.Inner), Resolver: a.resolver}
	t := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, ForceAttemptHTTP2: true, MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: a.roots}} // no proxy from the environment
	defer t.CloseIdleConnections()
	c := &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > redirects {
			return errLoop
		}
		if r.URL.Scheme != "http" && r.URL.Scheme != "https" || r.URL.User != nil {
			return errInside
		}
		out.Moved = len(via)
		return nil
	}}
	// Two addresses of one name may be tried at the same time.
	var mu sync.Mutex
	var dns, dial, crypt, wrote time.Time
	add := func(to *float64, from time.Time) {
		if !from.IsZero() {
			*to += ms(time.Since(from))
		}
	}
	locked := func(fn func()) { mu.Lock(); defer mu.Unlock(); fn() }
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart:     func(httptrace.DNSStartInfo) { locked(func() { dns = time.Now() }) },
		DNSDone:      func(httptrace.DNSDoneInfo) { locked(func() { add(&out.Name, dns); dial = time.Time{} }) },
		ConnectStart: func(_, _ string) { locked(func() { dial = time.Now() }) },
		ConnectDone: func(_, _ string, err error) {
			locked(func() {
				if err == nil {
					add(&out.Connect, dial)
				}
			})
		},
		TLSHandshakeStart:    func() { locked(func() { crypt = time.Now() }) },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { locked(func() { add(&out.Encrypt, crypt) }) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { locked(func() { wrote = time.Now() }) },
		GotFirstResponseByte: func() { locked(func() { add(&out.Wait, wrote) }) },
	})
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, in.Target, nil)
	if err != nil {
		return Out{Reason: Broken}
	}
	r.Header.Set("User-Agent", "NOVA-check/1")
	r.Header.Set("Accept", "*/*")
	res, err := c.Do(r)
	if err != nil {
		mu.Lock()
		defer mu.Unlock()
		if out.Reason = reason(err); errors.Is(err, errLoop) {
			out.Reason = Loop
		}
		return out
	}
	defer res.Body.Close()
	at := time.Now()
	body, err := io.ReadAll(io.LimitReader(res.Body, most))
	mu.Lock()
	defer mu.Unlock()
	out.Read, out.Status = ms(time.Since(at)), res.StatusCode
	if res.TLS != nil && len(res.TLS.PeerCertificates) > 0 {
		out.Ends = res.TLS.PeerCertificates[0].NotAfter.UTC().Format(time.RFC3339)
	}
	switch {
	case guarded(res, body):
		out.Reason = Robots
	case res.StatusCode == 401 || res.StatusCode == 407:
		out.Reason = SignIn
	case res.StatusCode >= 400:
		out.Reason = BadStatus
	case err != nil:
		out.Reason = reason(err)
	case in.Expect != "" && !bytes.Contains(body, []byte(in.Expect)):
		out.Reason = BadContent
	}
	return out
}
