package wire

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mholt/acmez/v3/acme"

	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/names"
)

const (
	requestsMax = 1000    // of one wish; an order for 50 names needs about 300
	bodyMax     = 1 << 20 // of one answer
	accountTime = time.Minute
	adviceTime  = 30 * time.Second
)

var (
	errPlain   = errors.New("the authority names an address without encryption")
	errTooMuch = errors.New("the authority asks for too many requests")
	errTooLong = errors.New("the answer of the authority is too large")
)

// talk is a conversation with an authority for one wish.
type talk struct {
	*acme.Client
	line    *line
	proving bool
}

// line watches the connections: only https, bounded in number and size. It
// also remembers the status of the last answer (0: none came) and when to try
// again, because the client does not pass that on.
type line struct {
	rt     http.RoundTripper
	mu     sync.Mutex
	left   int
	status int
	later  time.Time
}

func (l *line) state() (status int, later time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status, l.later
}

func (l *line) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, errPlain
	}
	l.mu.Lock()
	l.left--
	over := l.left < 0
	l.status, l.later = 0, time.Time{}
	l.mu.Unlock()
	if over {
		return nil, errTooMuch
	}
	res, err := l.rt.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.status = res.StatusCode; l.status >= 400 {
		l.later = retryAfter(res.Header.Get("Retry-After"))
	}
	l.mu.Unlock()
	res.Body = &limited{res.Body, bodyMax}
	return res, nil
}

func retryAfter(s string) time.Time {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
		return time.Now().Add(time.Duration(min(n, math.MaxInt32)) * time.Second)
	}
	t, _ := http.ParseTime(s)
	return t
}

type limited struct {
	io.ReadCloser
	left int
}

func (l *limited) Read(b []byte) (int, error) {
	if l.left <= 0 {
		// Exactly the limit is fine, one byte more is not.
		if n, err := l.ReadCloser.Read(make([]byte, 1)); n == 0 {
			return 0, err
		}
		return 0, errTooLong
	}
	n, err := l.ReadCloser.Read(b[:min(len(b), l.left)])
	l.left -= n
	return n, err
}

// authority prepares a conversation. An authority of one's own may stand in
// the private network, but never on this machine or where a cloud hands out
// its secrets. The address is checked at the moment of connecting.
func (p *Part) authority(a names.Authority) (*talk, error) {
	u, err := url.Parse(a.Directory)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(a.Directory) > 2000 {
		return nil, invalid("directory", "The address of the authority has to begin with https://.")
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if a.Root != "" && (len(a.Root) > 64<<10 || !roots.AppendCertsFromPEM([]byte(a.Root))) {
		return nil, invalid("root", "This is not a certificate in the form PEM.")
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		x, err := netip.ParseAddrPort(address)
		if err != nil || !sender.Outside(x.Addr(), true) && (!p.dev || !x.Addr().IsLoopback()) {
			return errForbidden
		}
		return nil
	}}
	l := &line{left: requestsMax, rt: &http.Transport{
		DialContext: d.DialContext, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, ForceAttemptHTTP2: true, MaxConnsPerHost: 4,
	}}
	c := &http.Client{Transport: l, Timeout: 45 * time.Second, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return &talk{Client: &acme.Client{Directory: a.Directory, HTTPClient: c, UserAgent: "NOVA", PollInterval: time.Second, PollTimeout: 90 * time.Second}, line: l}, nil
}

func (t *talk) close() { t.line.rt.(*http.Transport).CloseIdleConnections() }

func parseKey(s string) (crypto.Signer, error) {
	bad := invalid("key", "The key of the account at the authority cannot be read.")
	b, _ := pem.Decode([]byte(s))
	if b == nil {
		return nil, bad
	}
	if k, err := x509.ParseECPrivateKey(b.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, bad
	}
	if s, ok := k.(crypto.Signer); ok {
		return s, nil
	}
	return nil, bad
}

func newKey() (crypto.Signer, string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, "", err
	}
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})), nil
}

func contacts(s string) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	if a, err := mail.ParseAddress(s); err != nil || a.Address != s || strings.ContainsAny(s, "?,\"") {
		return nil, invalid("contact", "This is not a mail address.")
	}
	return []string{"mailto:" + s}, nil
}

// account makes an account at the authority, or changes the contact of one.
func (p *Part) account(ctx context.Context, in names.AccountIn) (out names.AccountOut, err error) {
	contact, err := contacts(in.Contact)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, accountTime)
	defer cancel()
	t, err := p.authority(in.Authority)
	if err != nil {
		return out, err
	}
	defer t.close()
	dir, err := t.GetDirectory(ctx)
	if err != nil {
		return out, t.fault(ctx, err, "")
	}
	if dir.Meta != nil {
		out.Terms = printable(dir.Meta.TermsOfService, 500)
	}
	if in.Key != "" {
		k, err := parseKey(in.Key)
		if err != nil {
			return out, err
		}
		a, err := t.GetAccount(ctx, acme.Account{PrivateKey: k})
		if err != nil {
			return out, t.fault(ctx, err, "")
		}
		if len(contact) > 0 || len(a.Contact) == 0 {
			if len(contact) > 0 {
				if _, err = t.UpdateAccount(ctx, acme.Account{PrivateKey: k, Location: a.Location, Contact: contact}); err != nil {
					return out, t.fault(ctx, err, "")
				}
			}
			out.Key, out.Account = in.Key, a.Location
			return out, nil
		}
		// The client library cannot take a contact away again. A new account
		// without one does the same; the old one is simply not used any more.
	}
	if in.KeyID == "" && dir.Meta != nil && dir.Meta.ExternalAccountRequired {
		return out, refusedFault(strings.TrimPrefix(acme.ProblemTypeExternalAccountRequired, acme.ProblemTypeNamespace), "this authority needs a key id and a key of your customer account there")
	}
	k, text, err := newKey()
	if err != nil {
		return out, err
	}
	a := acme.Account{PrivateKey: k, Contact: contact, TermsOfServiceAgreed: true}
	if in.KeyID != "" {
		// Authorities show the key in both forms of base 64.
		mac := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimRight(strings.TrimSpace(in.KeyMAC), "="))
		if err := a.SetExternalAccountBinding(ctx, t.Client, acme.EAB{KeyID: strings.TrimSpace(in.KeyID), MACKey: mac}); err != nil {
			return out, invalid("keyMac", "The key of the customer account cannot be read.")
		}
	}
	if a, err = t.NewAccount(ctx, a); err != nil {
		return out, t.fault(ctx, err, "")
	}
	out.Key, out.Account = text, a.Location
	return out, nil
}

func leafOf(s string) (*x509.Certificate, error) {
	if b, _ := pem.Decode([]byte(s)); b != nil && b.Type == "CERTIFICATE" {
		return x509.ParseCertificate(b.Bytes)
	}
	return nil, errors.New("no certificate")
}

// Bounds of RFC 9773 for the time until the next question.
const (
	adviceLeast = time.Minute
	adviceMost  = 24 * time.Hour
	adviceElse  = 6 * time.Hour
)

func (p *Part) advice(ctx context.Context, in names.AdviceIn) (names.Advice, error) {
	none := names.Advice{Again: time.Now().Add(adviceMost).UTC().Format(time.RFC3339)}
	leaf, err := leafOf(in.Leaf)
	if err != nil {
		return names.Advice{}, invalid("leaf", "This is not a certificate in the form PEM.")
	}
	ctx, cancel := context.WithTimeout(ctx, adviceTime)
	defer cancel()
	t, err := p.authority(in.Authority)
	if err != nil {
		return names.Advice{}, err
	}
	defer t.close()
	if _, err = t.GetDirectory(ctx); err != nil {
		return names.Advice{}, t.fault(ctx, err, "")
	}
	if len(leaf.AuthorityKeyId) == 0 {
		return none, nil // cannot be named in the question
	}
	r, err := t.GetRenewalInfo(ctx, leaf)
	switch status, _ := t.line.state(); {
	case errors.Is(err, acme.ErrUnsupported):
		return none, nil
	case err != nil && ctx.Err() == nil && status >= 400 && status < 500 && status != http.StatusTooManyRequests:
		return none, nil // a certificate that this authority does not know
	case err != nil && ctx.Err() == nil && status == http.StatusOK:
		none.Again = time.Now().Add(adviceElse).UTC().Format(time.RFC3339)
		return none, nil // an answer without sense; Core's own plan counts
	case err != nil:
		return names.Advice{}, t.fault(ctx, err, "")
	}
	wait := adviceElse
	if r.RetryAfter != nil {
		wait = min(max(time.Until(*r.RetryAfter), adviceLeast), adviceMost)
	}
	out := names.Advice{Known: true, Start: r.SuggestedWindow.Start.UTC().Format(time.RFC3339), End: r.SuggestedWindow.End.UTC().Format(time.RFC3339),
		Again: time.Now().Add(wait).UTC().Format(time.RFC3339)}
	if u, err := url.Parse(r.ExplanationURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && len(r.ExplanationURL) <= 500 {
		out.Why = printable(r.ExplanationURL, 500)
	}
	return out, nil
}
