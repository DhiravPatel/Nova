// Package host speaks with the interface of a code host: GitHub, GitLab, and
// Gitea with its sister Forgejo. It asks for the checks of a commit, reports
// how a release went, and orders messages about pushes (DEP-03).
//
// The access data go to the host of the repository and nowhere else: over
// https only, never along with a redirect to another host, and only after the
// host was recognized without them. They are in no error and no log.
package host

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
	"github.com/nova-desktop/nova/internal/worker/git"
)

const (
	connectTime = 10 * time.Second
	callTime    = 20 * time.Second
	wholeTime   = time.Minute
	maxAnswer   = 8 << 20
	maxPages    = 20
	keepKind    = time.Hour
	redirects   = 3
)

// place is where the interface of a host answers.
type place struct {
	kind string
	base string // without a slash at the end
	cut  int    // parts of the path before the repository, for hosts below a folder
}

type known struct {
	place
	until time.Time
}

type client struct {
	http *http.Client
	// fixed are hosts whose kind needs no question.
	fixed map[string]place
	mu    sync.Mutex
	kinds map[string]known
}

var std = newClient(allowed, nil)

// allowed: a code host may stand in the own network or be this machine under
// its public address, as git may reach it there too. The inner addresses of
// this machine and the description service of a cloud are no code hosts.
func allowed(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	// Private networks between machines, such as Tailscale, use this range.
	overlay := netip.MustParsePrefix("100.64.0.0/10").Contains(a) && a != netip.MustParseAddr("100.100.100.200")
	return overlay || sender.Outside(a, true)
}

var (
	errInside = errors.New("address inside")
	errAway   = errors.New("redirect to another place")
)

func newClient(permit func(netip.Addr) bool, roots *x509.CertPool) *client {
	d := &net.Dialer{Timeout: connectTime, Control: func(_, address string, _ syscall.RawConn) error {
		// The address that is really used, after the name was resolved.
		if a, err := netip.ParseAddrPort(address); err != nil || !permit(a.Addr()) {
			return errInside
		}
		return nil
	}}
	t := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: connectTime, ResponseHeaderTimeout: callTime, IdleConnTimeout: 15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}} // no proxy from the environment
	return &client{kinds: map[string]known{}, http: &http.Client{Transport: t, CheckRedirect: stay},
		fixed: map[string]place{
			"github.com":   {kind: hook.GitHub, base: "https://api.github.com"},
			"gitlab.com":   {kind: hook.GitLab, base: "https://gitlab.com/api/v4"},
			"codeberg.org": {kind: hook.Gitea, base: "https://codeberg.org/api/v1"},
			"gitea.com":    {kind: hook.Gitea, base: "https://gitea.com/api/v1"},
		}}
}

// stay follows a redirect only on the same host and in the same manner. Hosts
// use them for repositories that have moved.
func stay(r *http.Request, via []*http.Request) error {
	if len(via) > redirects || r.URL.Scheme != "https" || !strings.EqualFold(r.URL.Host, via[0].URL.Host) || r.Method != via[0].Method {
		return errAway
	}
	return nil
}

// other names of the large hosts.
var aliases = map[string]string{"www.github.com": "github.com", "ssh.github.com": "github.com", "www.gitlab.com": "gitlab.com", "altssh.gitlab.com": "gitlab.com"}

// webHost is the name under which a host is asked. The port of SSH is not the
// one of its web address.
func webHost(at git.Address) string {
	h := at.Host
	if at.Kind == "ssh" {
		if n, _, err := net.SplitHostPort(h); err == nil {
			h = n
			if strings.Contains(h, ":") {
				h = "[" + h + "]"
			}
		}
	}
	h = strings.TrimSuffix(h, ".")
	if a := aliases[h]; a != "" {
		return a
	}
	return h
}

// find recognizes the kind of a host. It never shows the access data.
func (c *client) find(ctx context.Context, at git.Address) (place, error) {
	h := webHost(at)
	if p, ok := c.fixed[h]; ok {
		return p, nil
	}
	if sub, ok := strings.CutSuffix(h, ".ghe.com"); ok && !strings.Contains(sub, ".") {
		return place{kind: hook.GitHub, base: "https://api." + h}, nil
	}
	roots := []string{h}
	parts := strings.Split(at.Path, "/")
	if at.Kind == "https" && len(parts) > 2 {
		roots = append(roots, h+"/"+url.PathEscape(parts[0])) // the host lives below a folder
	}
	for i, root := range roots {
		c.mu.Lock()
		k, ok := c.kinds[root]
		c.mu.Unlock()
		if ok && time.Now().Before(k.until) {
			return k.place, nil
		}
		p, err := c.probe(ctx, root)
		if err != nil {
			return place{}, err
		}
		if p.kind == "" {
			continue
		}
		p.cut = i
		c.mu.Lock()
		if len(c.kinds) > 200 {
			clear(c.kinds)
		}
		c.kinds[root] = known{p, time.Now().Add(keepKind)}
		c.mu.Unlock()
		return p, nil
	}
	return place{}, nil
}

// probe asks for the version, once for each kind. Hosts that show it only to
// people who are signed in are recognized by their refusal.
func (c *client) probe(ctx context.Context, root string) (place, error) {
	ask := func(p string) (*answer, error) {
		a, err := c.send(ctx, http.MethodGet, "https://"+root+p, nil, nil)
		if errors.Is(err, errAway) {
			return &answer{}, nil // a page for signing in, not an interface
		}
		if err == nil && a.busy(time.Now()) != nil {
			return nil, a.busy(time.Now())
		}
		return a, err
	}
	a, err := ask("/api/v4/version")
	if err != nil {
		return place{}, c.explain(ctx, root, err)
	}
	if a.header.Get("X-Gitlab-Meta") != "" || a.status == 200 && a.field("version") != "" || a.status == 401 && strings.HasPrefix(a.field("message"), "401") {
		return place{kind: hook.GitLab, base: "https://" + root + "/api/v4"}, nil
	}
	if a, err = ask("/api/v1/version"); err != nil {
		return place{}, c.explain(ctx, root, err)
	}
	if a.status == 200 && a.field("version") != "" || (a.status == 401 || a.status == 403) && strings.Contains(strings.ToLower(a.field("message")), "signed in") {
		return place{kind: hook.Gitea, base: "https://" + root + "/api/v1"}, nil
	}
	if a, err = ask("/api/v3/meta"); err != nil {
		return place{}, c.explain(ctx, root, err)
	}
	if a.header.Get("X-GitHub-Request-Id") != "" || a.status == 200 && a.field("installed_version") != "" {
		return place{kind: hook.GitHub, base: "https://" + root + "/api/v3"}, nil
	}
	return place{}, nil
}

// answer of a host.
type answer struct {
	status int
	header http.Header
	body   []byte
}

// field reads one text of an answer.
func (a *answer) field(name string) string {
	var m map[string]json.RawMessage
	var s string
	if json.Unmarshal(a.body, &m) != nil || json.Unmarshal(m[name], &s) != nil {
		return ""
	}
	return s
}

// says is the explanation of a refusal, in whatever form it comes.
func (a *answer) says() string {
	var m map[string]json.RawMessage
	if json.Unmarshal(a.body, &m) != nil {
		return ""
	}
	l := []string{}
	for _, n := range []string{"message", "error", "errors"} {
		if len(m[n]) == 0 || string(m[n]) == "null" {
			continue
		}
		if s := a.field(n); s != "" {
			l = append(l, s)
		} else {
			l = append(l, string(m[n]))
		}
	}
	return strings.Join(l, " ")
}

func (a *answer) busy(now time.Time) *fault.Fault {
	h := a.header
	limited := a.status == 429 || a.status == 403 && (h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != "" || strings.Contains(strings.ToLower(a.says()), "rate limit"))
	if !limited {
		return nil
	}
	until := now.Add(time.Minute)
	if s := h.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && n < 1e6 {
			until = now.Add(time.Duration(n) * time.Second)
		} else if t, err := http.ParseTime(s); err == nil {
			until = t
		}
	} else if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset")+h.Get("RateLimit-Reset"), 10, 64); err == nil && n > 0 && n < 1<<40 {
		until = time.Unix(n, 0)
	}
	if until.Before(now) {
		until = now.Add(time.Second)
	}
	if m := now.Add(time.Hour); until.After(m) {
		until = m
	}
	return fault.New(429, "DEP-HOST-BUSY", "The code host asks for patience, because it was asked too often.", "NOVA asks again at the time that the host names.").With("until", until.UTC().Truncate(time.Second))
}

// send makes one call. Its errors are not for people yet.
func (c *client) send(ctx context.Context, method, address string, header http.Header, in any) (*answer, error) {
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	if r.URL.Scheme != "https" {
		return nil, errAway
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", "NOVA")
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		r.Header[k] = v
	}
	res, err := c.http.Do(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxAnswer {
		return nil, errLong
	}
	return &answer{res.StatusCode, res.Header, b}, nil
}

var errLong = errors.New("the answer is too long")

func strange(host, detail string) *fault.Fault {
	return fault.New(502, "DEP-HOST-ANSWER", "The answer of “"+host+"” was not understood.", "Try again later. If it stays, use regular asking.").WithDetail(detail)
}

// explain turns an error of the network into a sentence.
func (c *client) explain(ctx context.Context, host string, err error) error {
	host, _, _ = strings.Cut(host, "/")
	var f *fault.Fault
	var cert *tls.CertificateVerificationError
	var name *net.DNSError
	switch {
	case errors.As(err, &f):
		return f
	case errors.Is(ctx.Err(), context.Canceled):
		return context.Canceled
	case errors.Is(err, errInside):
		return fault.New(422, "DEP-HOST-INSIDE", "The address “"+host+"” leads to the inside of this server, so nothing was sent.", "Use the public address of the code host.")
	case errors.Is(err, errAway):
		return fault.New(502, "DEP-HOST-MOVED", "“"+host+"” passes on to another place, so the access was not sent.", "Enter the present address of the repository.")
	case errors.Is(err, errLong):
		return strange(host, err.Error())
	case errors.As(err, &cert):
		return fault.New(502, "DEP-HOST-CERTIFICATE", "The certificate of “"+host+"” is not valid.", "Ask the operator of the host.").WithDetail(cert.Error())
	case errors.As(err, &name) && name.IsNotFound:
		return fault.New(502, "DEP-HOST-NETWORK", "The host “"+host+"” was not found.", "Look at the address of the repository and at the connection of the server.")
	}
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err // without the address that was asked
	}
	return fault.New(502, "DEP-HOST-NETWORK", "The code host “"+host+"” cannot be reached.", "Try again in a moment.").WithDetail(err.Error())
}

// repo is one repository at one host, with the access of one call.
type repo struct {
	c      *client
	kind   string
	host   string
	base   string // of the interface
	path   string // of the repository in it
	header http.Header
	hide   []string // never in an error
}

func (c *client) open(ctx context.Context, remote string, in release.HostIn) (*repo, error) {
	at, err := git.ParseAddress(remote)
	if err != nil {
		return nil, err
	}
	token := in.Access.Secret
	if len(token) > 4096 || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return nil, fault.Invalid("secret", "An access token is a single word.")
	}
	p, err := c.find(ctx, at)
	if err != nil || p.kind == "" {
		return nil, err
	}
	parts := strings.Split(strings.TrimSuffix(at.Path, ".git"), "/")
	parts = parts[min(p.cut, len(parts)):]
	r := &repo{c: c, kind: p.kind, host: webHost(at), base: p.base, header: http.Header{}, hide: []string{token, in.Secret}}
	if p.kind == hook.GitLab {
		r.path = "/projects/" + url.PathEscape(strings.Join(parts, "/"))
	} else {
		if len(parts) != 2 {
			return nil, fault.Invalid("address", "The address does not name a repository.")
		}
		r.path = "/repos/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1])
	}
	if token != "" {
		how := "Bearer "
		if p.kind == hook.Gitea {
			how = "token "
		}
		r.header.Set("Authorization", how+token)
	}
	if p.kind == hook.GitHub {
		r.header.Set("Accept", "application/vnd.github+json")
	}
	return r, nil
}

// call asks below the repository and reads a good answer into out.
func (r *repo) call(ctx context.Context, method, path string, in, out any) (*answer, error) {
	return r.at(ctx, method, r.path+path, in, out)
}

func (r *repo) at(ctx context.Context, method, path string, in, out any) (*answer, error) {
	a, err := r.c.send(ctx, method, r.base+path, r.header, in)
	if err != nil {
		return nil, r.c.explain(ctx, r.host, err)
	}
	if a.status/100 != 2 {
		return a, r.refusal(a)
	}
	if out != nil && json.Unmarshal(a.body, out) != nil {
		return a, strange(r.host, "no JSON")
	}
	return a, nil
}

// Codes that callers tell apart.
const (
	noAccess = "DEP-HOST-ACCESS"
	noRight  = "DEP-HOST-RIGHT"
	noThing  = "DEP-HOST-MISSING"
)

func is(err error, codes ...string) bool {
	var f *fault.Fault
	if errors.As(err, &f) {
		for _, c := range codes {
			if f.Code == c {
				return true
			}
		}
	}
	return false
}

// refusal explains an answer that is not good.
func (r *repo) refusal(a *answer) error {
	if f := a.busy(time.Now()); f != nil {
		return f
	}
	detail := "HTTP " + strconv.Itoa(a.status)
	if s := r.clean(a.says()); s != "" {
		detail += ": " + s
	}
	switch {
	case a.status == 401:
		return fault.New(403, noAccess, "“"+r.host+"” refuses the access data.", "Create a new token at the host and enter it here.").WithDetail(detail)
	case a.status == 403:
		return r.right("").WithDetail(detail)
	case a.status == 404:
		return fault.New(404, noThing, "“"+r.host+"” does not know this, or the access is not enough to see it.", "Look at the address of the repository and at the rights of the token.").WithDetail(detail)
	}
	return strange(r.host, detail)
}

// right says that the access is good but not enough. what is a key for the
// interface: checks, report, message.
func (r *repo) right(what string) *fault.Fault {
	f := fault.New(403, noRight, "The access for “"+r.host+"” is not enough for this.", "Give the token more rights at the host, or enter another one.")
	if what != "" {
		f = f.With("need", what)
	}
	return f
}

// clean makes a text of the host fit for an error.
func (r *repo) clean(s string) string {
	for _, h := range r.hide {
		if h != "" {
			s = strings.ReplaceAll(s, h, "…")
		}
	}
	s = strings.Join(strings.Fields(logline.Clean(s)), " ")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}
