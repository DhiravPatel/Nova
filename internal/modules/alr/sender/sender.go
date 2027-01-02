// Package sender is the only part of NOVA that speaks with foreign servers
// for alerts. It is an own process without any rights: it knows no records,
// no keys and no people. Core hands it one finished message with its address,
// and learns only whether it was accepted.
//
// Addresses come from people, so they could point at the server itself or at
// machines behind it. The address is therefore checked after the name was
// resolved, at the moment of connecting, and again for every redirection.
package sender

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	OpPost = "post"
	OpMail = "mail"

	connectTime = 10 * time.Second
	wholeTime   = 25 * time.Second
	redirects   = 3

	mostHeader = 64 << 10 // of an answer from the web
	mostMail   = 1 << 20  // that a mail server may say in one conversation
)

// Socket is where the sender listens.
func Socket(d paths.Dirs) string { return d.Run + "/sender.sock" }

type Post struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}

type Mail struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security string   `json:"security"` // tls, starttls or none
	User     string   `json:"user"`
	Password string   `json:"password"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	Message  []byte   `json:"message"`
	// OwnNetwork permits a mail server with a private address, for servers
	// without access to the internet. Never the machine itself.
	OwnNetwork bool `json:"ownNetwork"`
}

// Sent is the answer of the other side.
type Sent struct {
	Status int    `json:"status"`
	Reply  string `json:"reply"`
}

type Sender struct {
	// permit replaces the check of addresses in tests.
	permit func(netip.Addr) bool
	roots  *x509.CertPool
	// More are operations of other modules that also need the network.
	More map[string]rpc.Handler
}

func New() *Sender { return &Sender{} }

var refused = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"), // the inner service of one provider
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("fec0::/10"),
}

var embedded = []struct {
	p  netip.Prefix
	at int
}{{netip.MustParsePrefix("64:ff9b::/96"), 12}, {netip.MustParsePrefix("64:ff9b:1::/48"), 12}, {netip.MustParsePrefix("2002::/16"), 2}, {netip.MustParsePrefix("::/96"), 12}}

// Outside tells whether an address belongs to the open internet. own also
// accepts private networks.
func Outside(a netip.Addr, own bool) bool {
	a = a.Unmap().WithZone("")
	if a.Is6() {
		b := a.As16()
		for _, e := range embedded { // an address of version 4 in disguise
			if e.p.Contains(a) {
				return Outside(netip.AddrFrom4([4]byte(b[e.at:e.at+4])), own)
			}
		}
	}
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	if a.IsPrivate() {
		// The description address of one provider lies in a private range.
		return own && a != netip.MustParseAddr("fd00:ec2::254")
	}
	return !slices.ContainsFunc(refused, func(p netip.Prefix) bool { return p.Contains(a) })
}

// itself tells whether an address belongs to this machine.
func itself(a netip.Addr) bool {
	l, err := net.InterfaceAddrs()
	if err != nil {
		return true // not known, so nothing is sent
	}
	return slices.ContainsFunc(l, func(x net.Addr) bool {
		p, err := netip.ParsePrefix(x.String())
		return err == nil && p.Addr().WithZone("") == a.Unmap().WithZone("")
	})
}

var errInside = errors.New("address inside")

func insideFault() *fault.Fault {
	return fault.New(422, "ALR-INSIDE", "This address leads to the server itself or into its private network, so nothing was sent.", "Use an address on the internet. For a mail server in the own network, choose that in the channel.")
}

// Dialer connects to the internet only, with own also to private networks, and
// never to this machine.
func Dialer(own bool) *net.Dialer { return New().dialer(own) }

// IsInside tells whether a Dialer has refused the address.
func IsInside(err error) bool { return errors.Is(err, errInside) }

// dialer checks the address that is really used, after the name was resolved.
func (s *Sender) dialer(own bool) *net.Dialer {
	return &net.Dialer{Timeout: connectTime, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil {
			return errInside
		}
		if s.permit != nil {
			if !s.permit(a.Addr()) {
				return errInside
			}
			return nil
		}
		if !Outside(a.Addr(), own) || itself(a.Addr()) {
			return errInside
		}
		return nil
	}}
}

func explain(err error) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f
	}
	if errors.Is(err, errInside) {
		return insideFault()
	}
	// The error of the web client repeats the address, which can be a secret.
	if u := new(url.Error); errors.As(err, &u) {
		err = u.Err
	}
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return fault.New(502, "ALR-NAME", "The name of the other side does not exist.", "Check the address.")
	case errors.As(err, &cert):
		return fault.New(502, "ALR-CERTIFICATE", "The other side has no valid certificate, so nothing was sent.", "Check the address, or have the certificate renewed there.").WithDetail(cert.Err.Error())
	case errors.Is(err, context.DeadlineExceeded), isTimeout(err):
		return fault.New(504, "ALR-TIMEOUT", "The other side does not answer.", "Many cloud providers block ports for mail, above all 25. Use port 587 or 465 of an existing mail account.").With("again", true)
	}
	return fault.New(502, "ALR-UNREACHABLE", "The other side cannot be reached.", "NOVA tries again by itself.").With("again", true).WithDetail(short(err.Error()))
}

func isTimeout(err error) bool {
	var n net.Error
	return errors.As(err, &n) && n.Timeout()
}

func short(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return strings.TrimSpace(s)
}

// scrub takes what is secret out of the words of the other side. Some repeat
// the address or the key that they refuse, and these words are kept and shown.
func scrub(s string, secrets ...string) string {
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, x := range secrets {
		if len(x) >= 4 {
			s = strings.ReplaceAll(s, x, "…")
		}
	}
	return s
}

// secretsOf are the parts of a request that nobody may read afterwards.
func secretsOf(p Post) []string {
	out := []string{p.URL}
	add := func(s string) {
		out = append(out, s, url.PathEscape(s), url.QueryEscape(s), strings.ReplaceAll(s, "/", `\/`))
	}
	if u, err := url.Parse(p.URL); err == nil {
		add(u.Path)
		add(u.EscapedPath())
		add(u.RawQuery)
		for _, x := range strings.Split(u.Path, "/") {
			if len(x) >= 8 { // shorter ones are words such as "hooks"
				add(x)
				add(strings.TrimPrefix(x, "bot"))
			}
		}
		for _, l := range u.Query() {
			for _, v := range l {
				add(v)
			}
		}
	}
	for k, v := range p.Headers {
		if strings.EqualFold(k, "Authorization") {
			_, v, _ = strings.Cut(v, " ")
		}
		add(v)
	}
	var key struct {
		Key string `json:"routing_key"`
	}
	if json.Unmarshal(p.Body, &key) == nil && key.Key != "" {
		add(key.Key)
	}
	return out
}

// few limits how much the other side may say.
type few struct {
	net.Conn
	left int
}

var errMuch = errors.New("the other side says too much")

func (f *few) Read(b []byte) (int, error) {
	if f.left <= 0 {
		return 0, errMuch
	}
	n, err := f.Conn.Read(b[:min(len(b), f.left)])
	f.left -= n
	return n, err
}

// CheckURL accepts only encrypted addresses without a name and password.
func CheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return nil, fault.Invalid("url", "Enter a complete address that begins with https://.")
	}
	return u, nil
}

// Post sends one message to an address on the web.
func (s *Sender) Post(ctx context.Context, p Post) (Sent, error) {
	if _, err := CheckURL(p.URL); err != nil {
		return Sent{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, wholeTime)
	defer cancel()
	t := &http.Transport{DialContext: s.dialer(false).DialContext, TLSHandshakeTimeout: connectTime, ResponseHeaderTimeout: wholeTime, DisableKeepAlives: true, MaxResponseHeaderBytes: mostHeader,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: s.roots}} // no proxy from the environment
	defer t.CloseIdleConnections()
	c := &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > redirects {
			return fault.New(502, "ALR-REDIRECT", "The address passes on too often.", "Enter the final address.")
		}
		if r.Method != http.MethodPost {
			return fault.New(502, "ALR-REDIRECT", "The address has moved.", "Enter the new address.").WithDetail(short(r.URL.Host))
		}
		r.Header.Del("Referer") // it names the first address, which can be a secret
		_, err := CheckURL(r.URL.String())
		if r.URL.Host != via[0].URL.Host {
			// Keys are meant for the first address only.
			for h := range p.Headers {
				r.Header.Del(h)
			}
			r.Header.Set("Content-Type", "application/json")
		}
		return err
	}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(p.Body))
	if err != nil {
		return Sent{}, fault.Invalid("url", "This address cannot be used.")
	}
	for k, v := range p.Headers {
		r.Header.Set(k, v)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "NOVA")
	secrets := secretsOf(p)
	res, err := c.Do(r)
	if err != nil {
		err = explain(err)
		if f := new(fault.Fault); errors.As(err, &f) && f.Detail != "" {
			return Sent{}, f.WithDetail(scrub(f.Detail, secrets...))
		}
		return Sent{}, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	out := Sent{Status: res.StatusCode, Reply: short(scrub(string(b), secrets...))}
	switch {
	case res.StatusCode < 300:
		return out, nil
	case res.StatusCode == 429 || res.StatusCode == 408 || res.StatusCode >= 500:
		f := fault.New(502, "ALR-BUSY", "The other side does not accept the message right now.", "NOVA tries again by itself.").With("again", true).With("status", res.StatusCode).WithDetail(out.Reply)
		if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && n > 0 && n < 86_400 {
			f = f.With("afterMs", n*1000)
		}
		return out, f
	}
	return out, fault.New(502, "ALR-REFUSED", "The other side refuses the message.", "Check the address and the key of the channel.").With("status", res.StatusCode).WithDetail(out.Reply)
}

// Mail hands one message to a mail server.
func (s *Sender) Mail(ctx context.Context, m Mail) (Sent, error) {
	out, err := s.mail(ctx, m)
	if f := new(fault.Fault); errors.As(err, &f) && f.Detail != "" {
		b64 := base64.StdEncoding.EncodeToString
		return out, f.WithDetail(scrub(f.Detail, m.Password, b64([]byte(m.Password)), b64([]byte("\x00"+m.User+"\x00"+m.Password))))
	}
	return out, err
}

func (s *Sender) mail(ctx context.Context, m Mail) (Sent, error) {
	from, err := mail.ParseAddress(m.From)
	if err != nil {
		return Sent{}, fault.Invalid("from", "This is not an email address.")
	}
	if len(m.To) == 0 || len(m.To) > 20 {
		return Sent{}, fault.Invalid("to", "Enter between 1 and 20 addresses.")
	}
	if m.Host == "" || strings.ContainsAny(m.Host, " /@\r\n") {
		return Sent{}, fault.Invalid("host", "Enter the name of the mail server.")
	}
	if !slices.Contains([]int{25, 465, 587, 2465, 2525, 2587}, m.Port) && s.permit == nil {
		return Sent{}, fault.Invalid("port", "Use a port for mail: 587, 465, 2525 or 25.")
	}
	if m.Security == "none" && !m.OwnNetwork {
		return Sent{}, fault.Invalid("security", "Mail is only sent without encryption inside the own network.")
	}
	ctx, cancel := context.WithTimeout(ctx, wholeTime)
	defer cancel()
	conn, err := s.dialer(m.OwnNetwork).DialContext(ctx, "tcp", net.JoinHostPort(m.Host, strconv.Itoa(m.Port)))
	if err != nil {
		return Sent{}, explain(err)
	}
	defer conn.Close()
	raw := conn // the other one changes below
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	end, _ := ctx.Deadline()
	_ = conn.SetDeadline(end)
	conn = &few{conn, mostMail}
	conf := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12, RootCAs: s.roots}
	if m.Security == "tls" {
		tc := tls.Client(conn, conf)
		if err := tc.HandshakeContext(ctx); err != nil {
			return Sent{}, explain(err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return Sent{}, answer(err)
	}
	defer c.Close()
	if err := c.Hello("nova.invalid"); err != nil {
		return Sent{}, answer(err)
	}
	if m.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return Sent{}, fault.New(502, "ALR-NO-TLS", "The mail server offers no encryption on this port.", "Use port 465 with TLS from the beginning.")
		}
		if err := c.StartTLS(conf); err != nil {
			return Sent{}, answer(err)
		}
	}
	if m.User != "" {
		if m.Security == "none" {
			return Sent{}, fault.Invalid("security", "A password is never sent without encryption.")
		}
		_, methods := c.Extension("AUTH")
		var a smtp.Auth = smtp.PlainAuth("", m.User, m.Password, m.Host)
		if !strings.Contains(strings.ToUpper(methods), "PLAIN") && strings.Contains(strings.ToUpper(methods), "LOGIN") {
			a = &login{m.User, m.Password}
		}
		if err := c.Auth(a); err != nil {
			var t *textproto.Error
			if errors.As(err, &t) && t.Code >= 500 {
				return Sent{}, fault.New(502, "ALR-LOGIN", "The mail server refuses the name or the password.", "Many providers need a password that was made for one program.").WithDetail(short(err.Error()))
			}
			return Sent{}, answer(err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return Sent{}, answer(err)
	}
	for _, t := range m.To {
		a, err := mail.ParseAddress(t)
		if err != nil {
			return Sent{}, fault.Invalid("to", "This is not an email address.")
		}
		if err := c.Rcpt(a.Address); err != nil {
			return Sent{}, answer(err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return Sent{}, answer(err)
	}
	if _, err := w.Write(m.Message); err != nil {
		return Sent{}, answer(err)
	}
	if err := w.Close(); err != nil {
		return Sent{}, answer(err)
	}
	_ = c.Quit()
	return Sent{Status: 250}, nil
}

// answer explains what a mail server said. Numbers from 500 are final.
func answer(err error) error {
	var t *textproto.Error
	if !errors.As(err, &t) {
		return explain(err)
	}
	f := fault.Spec("ALR-03-E1").WithStatus(502).WithDetail(short(err.Error())).With("status", t.Code)
	if t.Code < 500 {
		f = f.With("again", true)
	}
	return f
}

// login is the older way of signing in that some servers still need.
type login struct{ user, password string }

func (l *login) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, errors.New("not encrypted")
	}
	return "LOGIN", nil, nil
}

func (l *login) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(from))) {
	case "username:":
		return []byte(l.user), nil
	case "password:":
		return []byte(l.password), nil
	}
	return nil, fmt.Errorf("unexpected question")
}

// Serve answers Core until the context ends. core is Core's account; stay
// keeps the process although nothing is to be sent.
func Serve(ctx context.Context, l net.Listener, s *Sender, core uint32, log *slog.Logger, stay bool) error {
	idle := time.Minute
	if stay {
		idle = 0
	}
	srv := &rpc.Server{Allow: rpc.AllowUIDs(core), Log: log, Idle: idle, MaxCalls: 32, Handler: func(ctx context.Context, p rpc.Peer, r rpc.Request, st *rpc.Stream) (any, error) {
		switch r.Op {
		case OpPost:
			var p Post
			if err := ops.Decode(r.Params, &p); err != nil {
				return nil, err
			}
			return s.Post(ctx, p)
		case OpMail:
			var m Mail
			if err := ops.Decode(r.Params, &m); err != nil {
				return nil, err
			}
			return s.Mail(ctx, m)
		}
		if h := s.More[r.Op]; h != nil {
			return h(ctx, p, r, st)
		}
		return nil, fault.NotFound()
	}}
	return srv.Serve(ctx, l)
}
