package preview

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// eachCookie yields the names (in small letters) and values of all cookies of
// a request, split only at semicolons.
func eachCookie(h http.Header) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, line := range h.Values("Cookie") {
			for part := range strings.SplitSeq(line, ";") {
				n, v, _ := strings.Cut(part, "=")
				if !yield(cookieName(n), strings.TrimSpace(v)) {
					return
				}
			}
		}
	}
}

func cookieName(n string) string {
	n = strings.ToLower(strings.TrimFunc(n, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '"' }))
	return strings.TrimPrefix(strings.TrimPrefix(n, "__host-"), "__secure-")
}

func ours(name string) bool { return strings.HasPrefix(cookieName(name), Reserved) }

// keepCookies removes everything of NOVA from the cookies of a request.
func keepCookies(h http.Header) {
	var out []string
	for _, line := range h.Values("Cookie") {
		for part := range strings.SplitSeq(line, ";") {
			n, _, _ := strings.Cut(part, "=")
			if s := strings.TrimSpace(part); s != "" && !ours(n) {
				out = append(out, s)
			}
		}
	}
	h.Del("Cookie")
	if len(out) > 0 {
		h.Set("Cookie", strings.Join(out, "; "))
	}
}

// ownCookies examines the cookies that an application sets: no name of NOVA,
// no wider area than this one name, and inside a frame the attributes without
// which the browser would drop them.
func ownCookies(h http.Header, where string) {
	framed := where == Window
	list := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, line := range list {
		parts := strings.Split(line, ";")
		n, _, _ := strings.Cut(parts[0], "=")
		if ours(n) {
			continue
		}
		out := []string{parts[0]}
		for _, p := range parts[1:] {
			a, _, _ := strings.Cut(p, "=")
			switch strings.ToLower(strings.TrimSpace(a)) {
			case "domain":
				continue
			case "samesite", "secure", "partitioned":
				if framed {
					continue
				}
			}
			out = append(out, p)
		}
		s := strings.Join(out, ";")
		if framed {
			s += "; Secure; SameSite=None; Partitioned"
		}
		h.Add("Set-Cookie", s)
	}
}

func loopName(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// translate turns an address of the application inside the server into the
// same place of the preview. Other addresses stay as they are.
func translate(s string, port int) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || !loopName(u.Hostname()) || u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return s
	}
	p := u.Port()
	if p == "" {
		p = map[string]string{"https": "443"}[u.Scheme]
		if p == "" {
			p = "80"
		}
	}
	if p != strconv.Itoa(port) {
		return s
	}
	u.Scheme, u.Host, u.User = "", "", nil
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	if t := u.String(); !strings.HasPrefix(t, "//") {
		return t
	}
	return "/"
}

// withoutAncestors takes the application's own rule about frames out of its
// policy; the gate sets a stricter one.
func withoutAncestors(policy string) string {
	var out []string
	for d := range strings.SplitSeq(policy, ";") {
		if n, _, _ := strings.Cut(strings.TrimSpace(d), " "); n != "" && !strings.EqualFold(n, "frame-ancestors") {
			out = append(out, strings.TrimSpace(d))
		}
	}
	return strings.Join(out, "; ")
}

var errName = errors.New("the application refuses the name")

type nameError struct{ framework string }

func (*nameError) Error() string { return errName.Error() }

// Answers of development servers to a name that they do not know. They are
// texts for people, but there is no other sign; a missed one is only shown as
// it is.
var refusals = []struct{ text, framework string }{
	{"Blocked request. This host", "vite"},
	{"Invalid Host header", "webpack"},
	{"DisallowedHost", "django"},
	{"Invalid HTTP_HOST header", "django"},
	{"Blocked hosts", "rails"},
	{"Blocked host:", "rails"},
}

func refusesName(resp *http.Response) error {
	if resp.StatusCode != 400 && resp.StatusCode != 403 && resp.StatusCode != 421 || resp.Body == nil || resp.Header.Get("Content-Encoding") != "" {
		return nil
	}
	head := make([]byte, 8<<10)
	n, err := io.ReadFull(resp.Body, head)
	head = head[:n]
	rest := resp.Body
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), &after{rest, err}), rest}
	for _, r := range refusals {
		if bytes.Contains(head, []byte(r.text)) {
			return &nameError{r.framework}
		}
	}
	return nil
}

// after continues a body whose beginning was read, with the same error.
type after struct {
	r   io.Reader
	err error
}

func (a *after) Read(p []byte) (int, error) {
	if a.err != nil && !errors.Is(a.err, io.ErrUnexpectedEOF) {
		return 0, a.err
	}
	return a.r.Read(p)
}

func (g *Gate) newProxy(l *live) (http.Handler, func()) {
	d := &net.Dialer{Timeout: 5 * time.Second}
	t := &http.Transport{
		// No proxy of the environment, no names, no other place than the one
		// that Core has permitted.
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			p, _ := ctx.Value(passKey{}).(Pass)
			ip := net.ParseIP(p.Address)
			if ip == nil || !ip.IsLoopback() || p.Port < 1 {
				return nil, errors.New("preview: no permitted address")
			}
			return d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(p.Port)))
		},
		DisableCompression: true, MaxIdleConns: 32, MaxIdleConnsPerHost: 32, MaxConnsPerHost: 512, IdleConnTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second, MaxResponseHeaderBytes: 1 << 20,
	}
	px := &httputil.ReverseProxy{
		Transport: t, FlushInterval: -1, // every piece at once, for live answers
		ErrorLog: slog.NewLogLogger(g.log.Handler(), slog.LevelDebug),
		Rewrite: func(r *httputil.ProxyRequest) {
			p, _ := r.In.Context().Value(passKey{}).(Pass)
			host := net.JoinHostPort("localhost", strconv.Itoa(p.Port))
			r.Out.URL.Scheme, r.Out.URL.Host = "http", host
			r.SetXForwarded()
			h := r.Out.Header
			h.Set("X-Forwarded-Port", port(r.In.Host))
			if g.shared {
				shareHeaders(r.In, h)
			}
			keepCookies(h)
			own := g.scheme() + "://" + r.In.Host
			if r.Out.Host = r.In.Host; p.Name != NameOutside {
				r.Out.Host = host
				// The application compares these with its own name.
				if h.Get("Origin") == own {
					h.Set("Origin", "http://"+host)
				}
				if rest, ok := strings.CutPrefix(h.Get("Referer"), own+"/"); ok {
					h.Set("Referer", "http://"+host+"/"+rest)
				}
			}
			if x := h.Get("Referer"); strings.Contains(x, Prefix) || strings.Contains(x, SharePrefix) {
				h.Del("Referer")
			}
			// The query is passed on byte for byte.
			r.Out.URL.RawQuery = r.In.URL.RawQuery
		},
		ModifyResponse: func(resp *http.Response) error {
			p, _ := resp.Request.Context().Value(passKey{}).(Pass)
			if err := refusesName(resp); err != nil {
				return err
			}
			h := resp.Header
			ownCookies(h, p.Where)
			for _, n := range []string{"Clear-Site-Data", "Strict-Transport-Security", "Alt-Svc", "Service-Worker-Allowed", "Public-Key-Pins", "X-Frame-Options"} {
				h.Del(n) // they would reach beyond this preview, or are replaced below
			}
			for _, n := range []string{"Location", "Content-Location"} {
				if v := h.Get(n); v != "" {
					h.Set(n, translate(v, p.Port))
				}
			}
			var csp []string
			for _, v := range h.Values("Content-Security-Policy") {
				if v = withoutAncestors(v); v != "" {
					csp = append(csp, v)
				}
			}
			h["Content-Security-Policy"] = append(csp, ancestors(p))
			// Pages opened from a preview get no handle on it from elsewhere,
			// and its documents never share a process with others.
			h.Set("Origin-Agent-Cluster", "?1")
			if g.shared {
				h.Set("X-Robots-Tag", "noindex, nofollow")
				if h.Get("Referrer-Policy") == "" {
					h.Set("Referrer-Policy", "same-origin")
				}
			}
			return nil
		},
		ErrorHandler: g.failed,
	}
	return px, t.CloseIdleConnections
}

func ancestors(p Pass) string {
	if p.Where != Window || p.Desktop == "" {
		return "frame-ancestors 'self'"
	}
	return "frame-ancestors 'self' " + p.Desktop
}

func port(host string) string {
	_, p, _ := net.SplitHostPort(host)
	return p
}

// speaksFirst: a web server waits for a question. Databases and mail servers
// greet everybody who connects.
func speaksFirst(ctx context.Context, p Pass) bool {
	ip := net.ParseIP(p.Address)
	if ip == nil || !ip.IsLoopback() || p.Port < 1 {
		return false
	}
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(p.Port)))
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	n, _ := c.Read(make([]byte, 1))
	return n > 0
}

// failed explains why there is no page.
func (g *Gate) failed(w http.ResponseWriter, r *http.Request, err error) {
	p, _ := r.Context().Value(passKey{}).(Pass)
	if r.Context().Err() != nil {
		// The browser has left, or the preview was ended.
		g.page(w, r, 401, Pass{}, "closed")
		return
	}
	var ne *nameError
	var op *net.OpError
	switch {
	case errors.As(err, &ne):
		g.framework(w, r, p, ne.framework)
	case errors.As(err, &op) && op.Op == "dial":
		g.page(w, r, 502, p, "silent")
	case strings.Contains(err.Error(), "malformed HTTP"):
		g.page(w, r, 502, p, "language")
	case speaksFirst(r.Context(), p):
		// It depends on the moment whether its greeting is taken for an
		// answer (above) or for a broken connection.
		g.page(w, r, 502, p, "language")
	default:
		g.log.Debug("preview failed", "port", p.Port, "err", err)
		g.page(w, r, 502, p, "broken")
	}
}
