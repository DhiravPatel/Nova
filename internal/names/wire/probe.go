package wire

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/names"
)

const (
	probeTime  = 5 * time.Second
	probesMost = 10       // at the same time
	pageMost   = 64 << 10 // is read, to find a sign-in
	bodyShown  = 200
	namesShown = 100
)

// password finds a field for a password in a page.
var password = regexp.MustCompile(`(?is)<input\b[^>]{0,500}\btype\s*=\s*["']?password\b`)

func (p *Part) probe(ctx context.Context, in names.ProbeIn) (names.ProbeOut, error) {
	if len(in.Probes) > names.MaxProbes {
		return names.ProbeOut{}, invalid("probes", "At most fifty addresses can be opened at once.")
	}
	at := make([]netip.Addr, len(in.Probes))
	for i, x := range in.Probes {
		a, err := netip.ParseAddr(x.Address)
		if err != nil || x.Port < 1 || x.Port > 65535 {
			return names.ProbeOut{}, invalid("address", "This is not an address with a port.")
		}
		if x.Name != "" {
			if _, ok := hostname(x.Name); !ok && x.Name != "localhost" {
				return names.ProbeOut{}, invalid("name", "This is not a full name.")
			}
		}
		if x.Path != "" && (x.Path[0] != '/' || len(x.Path) > 4096 || strings.ContainsFunc(x.Path, func(r rune) bool { return r <= ' ' || r == 0x7f })) {
			return names.ProbeOut{}, invalid("path", "This is not a path.")
		}
		at[i] = clean(a)
	}
	own, containers := p.around()
	here := func(a netip.Addr) bool {
		return a.IsLoopback() || !a.IsLinkLocalUnicast() && (slices.Contains(own, a) || inside(containers, a))
	}
	if slices.ContainsFunc(at, func(a netip.Addr) bool { return !here(a) }) {
		// Behind a router or in a cloud the public address is on no card.
		self, err := p.self(ctx)
		if err != nil {
			return names.ProbeOut{}, err
		}
		for _, s := range append(slices.Clone(self.V4), self.V6...) {
			own = append(own, netip.MustParseAddr(s))
		}
	}
	out := names.ProbeOut{Results: make([]names.Probed, len(at))}
	slots := make(chan struct{}, probesMost)
	var wg sync.WaitGroup
	for i, x := range in.Probes {
		if !here(at[i]) {
			out.Results[i] = names.Probed{Failed: names.ProbeForbidden}
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			out.Results[i] = p.open(ctx, at[i], x)
		})
	}
	wg.Wait()
	return out, ctx.Err()
}

func (p *Part) open(ctx context.Context, at netip.Addr, x names.Probe) (out names.Probed) {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	start := time.Now()
	defer func() { out.TookMs = time.Since(start).Milliseconds() }()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", netip.AddrPortFrom(at, uint16(x.Port)).String()) //nolint:gosec // checked by probe
	if err != nil {
		out.Failed = names.ProbeClosed
		if timedOut(err) || ctx.Err() != nil || errors.Is(err, syscall.EHOSTUNREACH) {
			out.Failed = names.ProbeSilent
		}
		return out
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	out.Open = true
	scheme := "http"
	if x.TLS {
		scheme = "https"
		c := tls.Client(conn, &tls.Config{ServerName: x.Name, InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}}) //nolint:gosec // judged below, because the reason is wanted
		if err := c.HandshakeContext(ctx); err != nil {
			out.Failed = names.ProbeTLS
			if ctx.Err() != nil {
				out.Failed = names.ProbeSilent
			}
			return out
		}
		p.judge(&out, c.ConnectionState().PeerCertificates, x.Name)
		conn = c
	}
	if x.Path == "" {
		return out
	}
	host := x.Name
	if host == "" {
		host = at.String()
	}
	u, err := url.Parse(scheme + "://" + net.JoinHostPort(host, strconv.Itoa(x.Port)) + x.Path)
	if err != nil {
		out.Failed = names.ProbeProtocol
		return out
	}
	if x.Port == 80 && !x.TLS || x.Port == 443 && x.TLS {
		u.Host = strings.TrimSuffix(u.Host, ":"+strconv.Itoa(x.Port))
	}
	used := false
	// The connection is already there; the client only speaks over it.
	one := func(context.Context, string, string) (net.Conn, error) {
		if used {
			return nil, errors.New("only one connection")
		}
		used = true
		return conn, nil
	}
	t := &http.Transport{DialContext: one, DialTLSContext: one, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		out.Failed = names.ProbeProtocol
		return out
	}
	req.Header.Set("User-Agent", "NOVA")
	req.Header.Set("Accept", "text/html,*/*;q=0.8")
	res, err := t.RoundTrip(req)
	if err != nil {
		out.Failed = names.ProbeProtocol
		if ctx.Err() != nil {
			out.Failed = names.ProbeSilent
		}
		return out
	}
	defer res.Body.Close()
	out.Status = res.StatusCode
	out.Location = printable(res.Header.Get("Location"), 2000)
	// A page that never ends gives what has come until then.
	page, _ := io.ReadAll(io.LimitReader(res.Body, pageMost))
	out.SignIn = res.StatusCode == http.StatusUnauthorized || password.Match(page)
	b := page[:min(len(page), bodyShown)]
	for len(b) > 0 && len(b) < len(page) && !utf8.Valid(b) && len(page[:bodyShown])-len(b) < utf8.UTFMax {
		b = b[:len(b)-1] // do not cut a letter in two
	}
	out.Body = strings.ToValidUTF8(string(b), "�")
	return out
}

// judge says whether browsers would accept the certificate, and if not, why.
func (p *Part) judge(out *names.Probed, l []*x509.Certificate, name string) {
	if len(l) == 0 {
		out.Failed = names.ProbeTLS
		return
	}
	leaf := l[0]
	out.Issuer = printable(leaf.Issuer.CommonName, 200)
	if out.Issuer == "" {
		out.Issuer = printable(strings.Join(leaf.Issuer.Organization, ", "), 200)
	}
	out.End = leaf.NotAfter.UTC().Format(time.RFC3339)
	for _, n := range leaf.DNSNames[:min(len(leaf.DNSNames), namesShown)] {
		out.Names = append(out.Names, printable(n, 253))
	}
	between := x509.NewCertPool()
	for _, c := range l[1:] {
		between.AddCert(c)
	}
	now := time.Now()
	_, err := leaf.Verify(x509.VerifyOptions{Intermediates: between, Roots: p.roots, CurrentTime: now})
	switch {
	case now.After(leaf.NotAfter):
		out.Failed = names.ProbeExpired
	case now.Before(leaf.NotBefore):
		out.Failed = names.ProbeEarly
	case name != "" && leaf.VerifyHostname(name) != nil:
		out.Failed = names.ProbeName
	case err != nil:
		out.Failed = names.ProbeIssuer
	default:
		out.Trusted = name != ""
	}
}
