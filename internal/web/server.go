// Package web is the Front Door: the only part of NOVA that listens for
// browsers. It serves the interface, checks origins, limits requests and
// passes wishes on to Core. It has no power of its own.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	// Cookie holds the session, and has the prefix below on encrypted ways.
	Cookie = "nova_session"
	// DeviceCookie marks a browser that signed in before (IAM-09).
	DeviceCookie = "nova_device"
	// HostPrefix stands before the names of both on encrypted ways. A browser
	// accepts such a cookie only from this very name, so that no other name of
	// the same domain can plant one. It demands "Secure", which the tunnel to
	// http://localhost does not have; there the names stay as they are.
	HostPrefix = "__Host-"
	maxBody    = 8 << 20
	maxInput   = 32 << 10 // of an address
	csp        = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	cspContent = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; media-src 'self'; frame-ancestors 'self'"
)

type Server struct {
	Core rpc.Dialer
	UI   fs.FS
	Log  *slog.Logger
	// Hosts are names, besides the local ones, under which NOVA is reached.
	Hosts []string
	// PreviewPort is the port of the Preview Gate, whose pages may be shown in
	// frames.
	PreviewPort int
	// Shares is the socket of the gate for shared previews; empty: none (shares.go).
	Shares string
	// TLS is true when the browser's connection is encrypted by this part.
	TLS bool

	limits limiter
}

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v1/hello", s.hello)
	m.HandleFunc("GET /api/v1/description", s.description)
	m.HandleFunc("POST /api/v1/wish/{action}", s.wish)
	m.HandleFunc("POST /api/v1/up/{action}", s.up)
	m.HandleFunc("GET /api/v1/down/{action}", s.down)
	m.HandleFunc("GET /api/v1/live", s.live)
	m.HandleFunc("POST /hook/{id}", s.hook(newMessages()))
	m.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { writeFault(w, fault.NotFound()) })
	m.HandleFunc("/", s.static)
	return s.guard(m)
}

// guard applies to every request: known address, own origin, limits, headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.policy(r))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), publickey-credentials-get=(self), publickey-credentials-create=(self)")
		if s.tls(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// An unknown name means that a foreign page has pointed its own name
		// at this address (DNS rebinding).
		if throughOf(r) == nil && !s.knownHost(r.Host) {
			writeFault(w, fault.New(421, "HOST", "NOVA is not reached under this address.", "Open the address that was shown after the installation."))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			if h := r.Header.Get("Authorization"); h != "" {
				// A program. A foreign page cannot send this head, because no
				// answer of NOVA allows it to, so the origin says nothing here.
				// Cookies of the same request are not looked at.
				if bearer(r) == "" {
					w.Header().Set("WWW-Authenticate", "Bearer")
					writeFault(w, fault.New(401, "TOKEN", "This access token does not work.", "Send it as “Authorization: Bearer” and the token."))
					return
				}
			} else if !s.sameOrigin(r) {
				writeFault(w, fault.New(403, "ORIGIN", "This request came from a different page.", "Open NOVA directly."))
				return
			}
			if !s.limits.allow(clientIP(r), 1) {
				w.Header().Set("Retry-After", "1")
				writeFault(w, tooMany())
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func tooMany() *fault.Fault {
	return fault.New(429, "TOO-MANY", "Too many requests in a short time.", "Wait a few seconds and try again.")
}

func (s *Server) policy(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if s.PreviewPort == 0 || throughOf(r) != nil || !s.knownHost(r.Host) { // previews need the tunnel
		return csp
	}
	scheme := "http"
	if s.TLS {
		scheme = "https"
	}
	// Both local names are allowed, because the preview deliberately uses the
	// other one than the desktop.
	list := []string{host}
	if isLocal(host) {
		list = []string{"127.0.0.1", "localhost"}
	}
	p := csp + "; frame-src"
	for _, n := range list {
		p += " " + scheme + "://" + net.JoinHostPort(n, strconv.Itoa(s.PreviewPort))
	}
	return p
}

func isLocal(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "[::1]"
}

func (s *Server) knownHost(hostport string) bool {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	if isLocal(h) {
		return true
	}
	for _, n := range s.Hosts {
		if strings.EqualFold(n, h) {
			return true
		}
	}
	return false
}

// sameOrigin demands the own origin for everything that acts, and accepts a
// missing one only for plain reading.
func (s *Server) sameOrigin(r *http.Request) bool {
	if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" && f != "none" {
		return false
	}
	o := r.Header.Get("Origin")
	ws := r.Header.Get("Upgrade") != ""
	if o == "" {
		return r.Method == http.MethodGet && !ws
	}
	u, err := url.Parse(o)
	if err != nil || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") || (s.tls(r) && u.Scheme != "https") {
		return false
	}
	return r.Method != http.MethodPost || r.Header.Get("X-Nova") == "1"
}

func clientIP(r *http.Request) netip.Addr {
	if t := throughOf(r); t != nil {
		return t.ip
	}
	a, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return a.Addr().Unmap()
}

func (s *Server) meta(r *http.Request) core.Meta {
	scheme := "http"
	if s.tls(r) {
		scheme = "https"
	}
	agent := r.UserAgent()
	if len(agent) > 300 {
		agent = agent[:300]
	}
	m := core.Meta{IP: clientIP(r), Agent: agent, Origin: scheme + "://" + r.Host, Host: r.Host, TLS: s.tls(r), Public: throughOf(r) != nil}
	if m.Program = isProgram(r); !m.Program {
		_, m.OldCookie = s.cookie(r, Cookie)
		m.Device, _ = s.cookie(r, DeviceCookie)
		m.Idle = r.Header.Get("X-Nova-Idle") == "1"
	}
	return m
}

// token is what proves who asks: the access token of a program, or the cookie
// of a browser, never one in place of the other.
func (s *Server) token(r *http.Request) string {
	if isProgram(r) {
		return bearer(r)
	}
	t, _ := s.cookie(r, Cookie)
	return t
}

// cookie reads one of our cookies. On an encrypted way one from before the
// names had a prefix counts as long as there is no other; old says so, and Core
// takes it only for a session of that time.
func (s *Server) cookie(r *http.Request, name string) (v string, old bool) {
	if !s.tls(r) {
		return cookieOf(r, name), false
	}
	if _, err := r.Cookie(HostPrefix + name); err == nil {
		return cookieOf(r, HostPrefix+name), false
	}
	v = cookieOf(r, name)
	return v, v != ""
}

func isProgram(r *http.Request) bool { return r.Header.Get("Authorization") != "" }

func bearer(r *http.Request) string {
	l := r.Header.Values("Authorization")
	if len(l) != 1 {
		return ""
	}
	kind, t, _ := strings.Cut(l[0], " ")
	if t = strings.TrimSpace(t); !strings.EqualFold(kind, "Bearer") || len(t) > 200 {
		return ""
	}
	return t
}

func cookieOf(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil || len(c.Value) > 200 {
		return ""
	}
	return c.Value
}

type reply struct {
	Data    json.RawMessage  `json:"data"`
	Session *core.NewSession `json:"session"`
	Clear   bool             `json:"clear"`
	Device  string           `json:"device"`

	Allowance *core.Allowance `json:"allowance"`
	Ends      *core.Ending    `json:"ends"`
}

// heads tells a program what is left of its requests and whether the function
// ends one day (API-05, API-07).
func (out reply) heads(h http.Header) {
	allowanceHeads(h, out.Allowance)
	if e := out.Ends; e != nil {
		h.Set("Nova-Ends", "version "+e.Version)
		if t, err := time.Parse(time.DateOnly, e.After); err == nil {
			h.Set("Sunset", t.Format(http.TimeFormat))
		}
		if e.Use != "" {
			h.Set("Nova-Use", e.Use)
		}
	}
}

func allowanceHeads(h http.Header, a *core.Allowance) {
	if a != nil {
		h.Set("RateLimit-Limit", strconv.Itoa(a.Limit))
		h.Set("RateLimit-Remaining", strconv.Itoa(a.Left))
		h.Set("RateLimit-Reset", strconv.Itoa(a.Reset))
	}
}

func (s *Server) ask(ctx context.Context, w core.Wish) (reply, error) {
	var out reply
	b, err := json.Marshal(w)
	if err != nil {
		return out, err
	}
	raw, err := rpc.Do(ctx, s.Core, rpc.Request{Op: core.OpWish, Params: b})
	if err != nil {
		return out, s.coreErr(ctx, err)
	}
	return out, json.Unmarshal(raw, &out)
}

// coreErr keeps faults and hides everything else.
func (s *Server) coreErr(ctx context.Context, err error) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.Log.Warn("core does not answer", "err", err)
	return fault.CoreAway()
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	out, err := s.ask(r.Context(), core.Wish{Token: s.token(r), Action: "ins.hello", Meta: s.meta(r)})
	if err != nil {
		writeFault(w, err)
		return
	}
	writeRaw(w, 200, out.Data)
}

// description is the interface in the form that other tools read (API-01). The
// server makes it itself, so it needs no connection to the outside.
func (s *Server) description(w http.ResponseWriter, r *http.Request) {
	out, err := s.ask(r.Context(), core.Wish{Token: s.token(r), Action: "api.describe", Meta: s.meta(r)})
	if err != nil {
		writeFault(w, err)
		return
	}
	out.heads(w.Header())
	writeRaw(w, 200, out.Data)
}

type wishBody struct {
	Input   json.RawMessage `json:"input"`
	Confirm core.Confirm    `json:"confirm"`
	Idem    string          `json:"idem"`
}

func (s *Server) wish(w http.ResponseWriter, r *http.Request) {
	var b wishBody
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil {
		writeFault(w, fault.New(422, "INVALID", "The request could not be read.", "Reload the page and try again."))
		return
	}
	if h := r.Header.Get("Idempotency-Key"); h != "" && b.Idem == "" {
		b.Idem = h
	}
	out, err := s.ask(r.Context(), core.Wish{Token: s.token(r), Action: r.PathValue("action"), Input: b.Input, Confirm: b.Confirm, Idem: b.Idem, Meta: s.meta(r)})
	if err != nil {
		writeFault(w, err)
		return
	}
	out.heads(w.Header())
	if isProgram(r) {
		out.Session, out.Clear, out.Device = nil, false, "" // a program has no cookies
	}
	switch {
	case out.Session != nil:
		s.setCookie(w, r, Cookie, out.Session.Token, int(out.Session.MaxAge/time.Second))
	case out.Clear:
		s.setCookie(w, r, Cookie, "", -1)
	}
	if out.Device != "" {
		s.setCookie(w, r, DeviceCookie, out.Device, 400*24*3600)
	}
	if out.Data == nil {
		out.Data = json.RawMessage("null")
	}
	writeJSON(w, 200, map[string]json.RawMessage{"data": out.Data})
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, v string, age int) {
	if s.tls(r) {
		if _, err := r.Cookie(name); err == nil {
			// The one from before the prefix is over.
			http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		}
		name = HostPrefix + name
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: v, Path: "/", MaxAge: age, HttpOnly: true, Secure: s.tls(r), SameSite: http.SameSiteStrictMode}) //nolint:gosec // every flag is set; Secure follows the connection
}

func (s *Server) openStream(ctx context.Context, w core.Wish) (*rpc.Call, error) {
	b, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	c, err := rpc.Open(ctx, s.Core, rpc.Request{Op: core.OpStream, Params: b})
	if err != nil {
		return nil, s.coreErr(ctx, err)
	}
	return c, nil
}

func inputOf(r *http.Request) (json.RawMessage, error) {
	in := r.URL.Query().Get("input")
	if in == "" {
		in = "{}"
	}
	if len(in) > maxInput || !json.Valid([]byte(in)) {
		return nil, fault.New(422, "INVALID", "The request could not be read.", "Reload the page and try again.")
	}
	return json.RawMessage(in), nil
}

// drainUp is the most that is read from a refused upload.
const drainUp = 64 << 20

// up passes a body on as the bytes of a stream.
func (s *Server) up(w http.ResponseWriter, r *http.Request) {
	in, err := inputOf(r)
	if err != nil {
		writeFault(w, err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c, err := s.openStream(ctx, core.Wish{Token: s.token(r), Action: r.PathValue("action"), Input: in, Idem: r.Header.Get("X-Nova-Idem"), Meta: s.meta(r)})
	if err != nil {
		writeFault(w, err)
		return
	}
	defer c.Close()
	sent := make(chan error, 1)
	go func() {
		browser, err := pass(c, r.Body)
		if browser != nil {
			// The browser has gone: the receiver must not take a part for
			// the whole.
			cancel()
			err = browser
		} else if err == nil {
			err = c.CloseSend()
		}
		// Any other error means that the receiver has already answered.
		sent <- err
	}()
	var last json.RawMessage = []byte("null")
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A browser that is still sending reads the answer only after
			// the body has been taken, so a bounded rest is read and thrown
			// away.
			c.Close()
			select {
			case <-sent: //nolint:errcheck // only waits; the fault is known already
			case <-time.After(5 * time.Second):
			}
			_, _ = io.CopyN(io.Discard, r.Body, drainUp)
			writeFault(w, s.coreErr(r.Context(), err))
			return
		}
		if f.Message != nil {
			last = f.Message
		}
	}
	writeJSON(w, 200, map[string]json.RawMessage{"data": last})
}

// pass copies a body and tells apart which side has ended it.
func pass(w io.Writer, r io.Reader) (read, write error) {
	b := make([]byte, rpc.ChunkSize)
	for {
		n, err := r.Read(b)
		if n > 0 {
			if _, werr := w.Write(b[:n]); werr != nil {
				return nil, werr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return err, nil
		}
	}
}

type fileHead struct {
	Name   string `json:"name"`
	Size   *int64 `json:"size"`
	Type   string `json:"type"`
	Inline bool   `json:"inline"`
	// Version, From and Full are given for things that can be continued: a
	// mark that changes with the content, the first byte that follows, and
	// the whole size.
	Version string `json:"version"`
	From    int64  `json:"from"`
	Full    int64  `json:"full"`
}

// rangeFrom reads "bytes=N-", the form with which browsers continue a
// download. Other forms are answered with the whole, as HTTP allows.
func rangeFrom(r *http.Request) *int64 {
	s, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes=")
	if !ok {
		return nil
	}
	if s, ok = strings.CutSuffix(s, "-"); !ok {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

// harmless types may be shown inside the page. SVG and HTML are not among
// them, because they can contain programs.
var harmless = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
	"application/pdf": true, "video/mp4": true, "video/webm": true, "audio/mpeg": true, "audio/ogg": true, "audio/wav": true, "audio/mp4": true,
	"text/plain; charset=utf-8": true}

func (s *Server) down(w http.ResponseWriter, r *http.Request) {
	in, err := inputOf(r)
	if err != nil {
		writeFault(w, err)
		return
	}
	wish := core.Wish{Token: s.token(r), Action: r.PathValue("action"), Input: in, Meta: s.meta(r), After: rangeFrom(r)}
again:
	c, err := s.openStream(r.Context(), wish)
	if err != nil {
		writeFault(w, err)
		return
	}
	defer c.Close()
	f, err := c.Recv()
	var head fileHead
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = fault.NotFound()
		}
		writeFault(w, s.coreErr(r.Context(), err))
		return
	}
	if f.Message == nil || json.Unmarshal(f.Message, &head) != nil {
		writeFault(w, errors.New("stream without a head"))
		return
	}
	tag := ""
	if head.Version != "" {
		tag = strconv.Quote(head.Version)
	}
	if want := r.Header.Get("If-Range"); wish.After != nil && want != "" && want != tag {
		// Changed since the first part: the browser needs all of it.
		c.Close()
		wish.After = nil
		goto again
	}
	h := w.Header()
	h.Set("Content-Security-Policy", cspContent)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	if head.Type == "text/plain" {
		head.Type = "text/plain; charset=utf-8"
	}
	disp := "attachment"
	if harmless[head.Type] {
		h.Set("Content-Type", head.Type)
		if head.Inline {
			disp = "inline"
		}
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	if d := mime.FormatMediaType(disp, map[string]string{"filename": head.Name}); d != "" {
		disp = d
	}
	h.Set("Content-Disposition", disp)
	if head.Size != nil {
		h.Set("Content-Length", strconv.FormatInt(*head.Size, 10))
	}
	status := 200
	if tag != "" {
		h.Set("ETag", tag)
		h.Set("Accept-Ranges", "bytes")
		if head.From > 0 && head.Size != nil {
			status = http.StatusPartialContent
			h.Set("Content-Range", "bytes "+strconv.FormatInt(head.From, 10)+"-"+strconv.FormatInt(head.Full-1, 10)+"/"+strconv.FormatInt(head.Full, 10))
		}
	}
	w.WriteHeader(status)
	rc := http.NewResponseController(w)
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// The answer has begun. Breaking the connection is the only way to
			// tell the browser that the file is not complete.
			panic(http.ErrAbortHandler)
		}
		if f.Data != nil {
			if _, err := w.Write(f.Data); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == "" || p == "." {
		p = "index.html"
	}
	if st, err := fs.Stat(s.UI, p); err != nil || st.IsDir() || strings.HasPrefix(path.Base(p), ".") {
		if path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
		p = "index.html" // addresses inside the desktop
	}
	if strings.HasPrefix(p, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	// Compressed at build time.
	if strings.Contains(r.Header.Get("Accept-Encoding"), "br") {
		if _, err := fs.Stat(s.UI, p+".br"); err == nil {
			w.Header().Set("Content-Encoding", "br")
			w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(p)))
			w.Header().Set("Vary", "Accept-Encoding")
			p += ".br"
		}
	}
	http.ServeFileFS(w, r, s.UI, p)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		status, b = 500, []byte(`{"error":{"code":"INTERNAL","message":"The answer could not be written."}}`)
	}
	writeRaw(w, status, b)
}

func writeRaw(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeFault(w http.ResponseWriter, err error) {
	f := fault.From(err)
	if n, ok := f.Data["wait"].(float64); ok && n > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(n)))
	}
	st := f.Status
	if st < 400 || st > 599 {
		st = 500
	}
	writeJSON(w, st, map[string]*fault.Fault{"error": f})
}

// Serve listens until ctx ends.
func (s *Server) Serve(ctx context.Context, ls ...net.Listener) error {
	return s.serve(ctx, s.Handler(), ls...)
}

func (s *Server) serve(ctx context.Context, h http.Handler, ls ...net.Listener) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		ErrorLog: slog.NewLogLogger(s.Log.Handler(), slog.LevelDebug), BaseContext: func(net.Listener) context.Context { return ctx }}
	errc := make(chan error, len(ls))
	for _, l := range ls {
		go func() { errc <- srv.Serve(l) }()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
		return nil
	}
}
