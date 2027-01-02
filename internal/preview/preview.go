// Package preview is the Preview Gate: it passes requests to allowed local
// ports, on a web origin of its own. The reasons for its rules stand in
// docs/decisions/preview-origin.md.
//
// The gate decides nothing. Core gives out one-time addresses and is asked
// again at least every second while a preview is in use. The gate connects to
// inner addresses only, and NOVA's own cookies never pass it in either
// direction.
package preview

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	recheck   = time.Second // the longest time that a withdrawn right still works for new requests
	enterLife = 30 * time.Second
	maxLive   = 2000
)

type Options struct {
	Core rpc.Dialer
	Log  *slog.Logger
}

// Gate serves all previews.
type Gate struct {
	core rpc.Dialer
	// shared: the visitors come through the web server of this server, over an
	// encrypted connection, and have a link instead of a desktop (share.go).
	shared bool
	log    *slog.Logger
	key    []byte // for marks; new at every start

	mu    sync.Mutex
	live  map[string]*live
	enter map[string]entering
	begun map[string]entering // by ID: on the way to the check of the cookie
}

type entering struct {
	pass  Pass
	until time.Time
}

func New(o Options) *Gate {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	g := &Gate{core: o.Core, log: o.Log, key: random(32), live: map[string]*live{}, enter: map[string]entering{}, begun: map[string]entering{}}
	return g
}

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func ask[Out any](ctx context.Context, g *Gate, op string, in any) (out Out, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := rpc.Do(ctx, g.core, rpc.Request{Op: "internal." + op, Params: b})
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// live is one preview that is in use.
type live struct {
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	proxy  http.Handler
	idle   func()

	mu      sync.Mutex // held during a check, so that requests wait for one answer
	pass    Pass
	checked time.Time
	err     error

	users int // under Gate.mu
	last  time.Time
}

// find returns the preview behind a cookie value, freshly checked.
func (g *Gate) find(ctx context.Context, token, host string) (*live, Pass, error) {
	if len(token) != 43 {
		return nil, Pass{}, errClosed
	}
	g.mu.Lock()
	l := g.live[token]
	if l == nil {
		if len(g.live) >= maxLive {
			g.mu.Unlock()
			return nil, Pass{}, fault.New(503, "PRV-BUSY", "Too many previews are open.", "Close some of them.")
		}
		l = &live{token: token}
		l.ctx, l.cancel = context.WithCancel(context.Background())
		l.proxy, l.idle = g.newProxy(l)
		g.live[token] = l
	}
	l.users++
	l.last = time.Now()
	g.mu.Unlock()
	p, err := g.check(ctx, l, host)
	if err != nil {
		g.leave(l)
		return nil, p, err
	}
	return l, p, nil
}

var errClosed = fault.New(401, "PRV-CLOSED", "This preview is closed.", "Open it again from NOVA.")

func (g *Gate) check(ctx context.Context, l *live, host string) (Pass, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil {
		return Pass{}, errClosed
	}
	if time.Since(l.checked) < recheck && l.err == nil && l.pass.Host == host {
		return l.pass, nil
	}
	// A browser that leaves must not spoil the answer for the others.
	p, err := ask[Pass](context.WithoutCancel(ctx), g, g.op(), CheckIn{l.token, host})
	if err != nil {
		var f *fault.Fault
		if errors.As(err, &f) && f.Status < 500 {
			g.end(l)
			return Pass{}, f
		}
		// Without Core nothing new is let through; what already runs may go
		// on for a moment (watch).
		g.log.Warn("core did not answer about a preview", "err", err)
		return Pass{}, fault.Unavailable("NOVA's core")
	}
	if p.Address != "" {
		if a := net.ParseIP(p.Address); a == nil || !a.IsLoopback() {
			g.end(l)
			g.log.Error("core named an outer address, the preview was closed")
			return Pass{}, errClosed
		}
	}
	if l.pass.Address != "" && l.pass.Address != p.Address {
		l.idle()
	}
	l.pass, l.checked, l.err = p, time.Now(), nil
	return p, nil
}

// end cuts all connections of a preview at once.
func (g *Gate) end(l *live) {
	l.cancel()
	l.idle()
	g.mu.Lock()
	if g.live[l.token] == l {
		delete(g.live, l.token)
	}
	g.mu.Unlock()
}

func (g *Gate) leave(l *live) {
	g.mu.Lock()
	l.users--
	l.last = time.Now()
	g.mu.Unlock()
}

// watch asks again about previews with open connections, so that a live
// connection ends with the session. Without an answer of Core for ten seconds
// everything is closed.
func (g *Gate) watch(ctx context.Context) {
	t := time.NewTicker(recheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			for _, l := range g.live {
				l.cancel()
			}
			g.mu.Unlock()
			return
		case <-t.C:
		}
		var used []*live
		g.mu.Lock()
		for tok, l := range g.live {
			if l.users > 0 {
				used = append(used, l)
			} else if time.Since(l.last) > time.Minute {
				delete(g.live, tok)
				l.cancel()
				go l.idle()
			}
		}
		for n, e := range g.enter {
			if time.Now().After(e.until) {
				delete(g.enter, n)
			}
		}
		for n, e := range g.begun {
			if time.Now().After(e.until) {
				delete(g.begun, n)
			}
		}
		g.mu.Unlock()
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for _, l := range used {
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				l.mu.Lock()
				host, since := l.pass.Host, l.checked
				l.mu.Unlock()
				if _, err := g.check(ctx, l, host); err != nil && time.Since(since) > 10*time.Second {
					g.end(l)
				}
			})
		}
		wg.Wait()
	}
}

func localName(host string) bool {
	h, _, err := net.SplitHostPort(host)
	return err == nil && (h == "localhost" || h == "127.0.0.1")
}

// foreign tells whether a request was caused by a page of another origin.
// Pages may be opened from elsewhere, everything else may not.
func (g *Gate) foreign(r *http.Request) bool {
	own := g.scheme() + "://" + r.Host
	o := r.Header.Get("Origin")
	if r.Header.Get("Upgrade") != "" {
		return o != own // a live connection is not protected by the browser
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "cross-site", "same-site":
		return !(r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate")
	}
	return o != "" && o != own // an older browser, or no browser
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Host = strings.ToLower(r.Host)
	if g.shared {
		g.serveShare(w, r)
		return
	}
	switch {
	case !localName(r.Host):
		// A foreign name that points here (DNS rebinding).
		g.page(w, r, 421, Pass{}, "host")
		return
	case r.Method == http.MethodConnect || r.Method == http.MethodTrace || r.URL.Host != "" && r.URL.Host != r.Host:
		g.page(w, r, 405, Pass{}, "method")
		return
	case r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker":
		// It would stay in the browser and stand between the next preview
		// and its person.
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Service workers are switched off in previews.", http.StatusForbidden)
		return
	case strings.HasPrefix(r.URL.Path, Prefix):
		g.own(w, r)
		return
	}
	desktop, token := cookies(r)
	var l *live
	var p Pass
	err := error(errClosed)
	for _, t := range token {
		if l, p, err = g.find(r.Context(), t, r.Host); err == nil {
			break
		}
	}
	if err != nil {
		f := fault.From(err)
		kind := "closed"
		if f.Status >= 500 {
			kind = "core"
		} else if f.Code != "PRV-CLOSED" {
			kind = "refused"
		}
		g.pageWith(w, r, f.Status, Pass{}, kind, f.Message, f.Next)
		return
	}
	defer g.leave(l)
	if desktop {
		// NOVA itself is in use under this name in this browser.
		g.page(w, r, 403, p, "desktop")
		return
	}
	if g.foreign(r) {
		g.page(w, r, 403, p, "foreign")
		return
	}
	g.through(w, r, l, p)
}

// through passes a permitted request on to the application.
func (g *Gate) through(w http.ResponseWriter, r *http.Request, l *live, p Pass) {
	if u := r.Header.Get("Upgrade"); u != "" && !strings.EqualFold(u, "websocket") {
		r.Header.Del("Upgrade")
		r.Header.Del("Connection")
	}
	if p.Address == "" {
		g.page(w, r, 502, p, "silent")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(l.ctx, cancel)()
	// An answer may begin while the upload is still running.
	_ = http.NewResponseController(w).EnableFullDuplex()
	l.proxy.ServeHTTP(final{w}, r.WithContext(context.WithValue(ctx, passKey{}, p)))
}

type passKey struct{}

// final leaves out the answers before the answer (100 to 199, such as 103).
// The proxy would pass their headers on as they are, past all the rules for
// cookies.
type final struct{ http.ResponseWriter }

func (f final) Unwrap() http.ResponseWriter { return f.ResponseWriter }

func (f final) WriteHeader(code int) {
	if code < 200 && code != http.StatusSwitchingProtocols {
		return
	}
	f.ResponseWriter.WriteHeader(code)
}

// cookies reads the gate's own cookies by hand: the parser of the library
// leaves out what it does not like, and here nothing may be overlooked.
func cookies(r *http.Request) (desktop bool, tokens []string) {
	for name, value := range eachCookie(r.Header) {
		switch name {
		case cookieWindow, cookieTab:
			if len(tokens) < 4 {
				tokens = append(tokens, value)
			}
		case "nova_session": // also with the prefix "__Host-"
			desktop = desktop || value != ""
		}
	}
	return desktop, tokens
}

func mark(r *http.Request, name string) string {
	for n, v := range eachCookie(r.Header) {
		if n == name {
			return v
		}
	}
	return ""
}

func (g *Gate) markOf(p Pass) string {
	h := hmac.New(sha256.New, g.key)
	h.Write([]byte(p.Owner + "\x00" + p.Host + "\x00" + p.Where + "\x00" + strconv.Itoa(p.Port)))
	return hex.EncodeToString(h.Sum(nil))
}

func names(where string) (cookie, mark string) {
	if where == Tab {
		return cookieTab, markTab
	}
	return cookieWindow, markWindow
}

func (g *Gate) set(w http.ResponseWriter, p Pass, name, value string) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if p.Where != Tab {
		// Inside the frame of the desktop this is a foreign cookie. It is
		// kept apart for each page that shows the frame.
		c.SameSite, c.Secure, c.Partitioned = http.SameSiteNoneMode, true, true
	}
	http.SetCookie(w, c)
}

// own answers for the pages of the gate itself.
func (g *Gate) own(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	what, arg, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix), "/")
	if d := r.Header.Get("Sec-Fetch-Mode"); r.Method != http.MethodGet || d != "" && d != "navigate" {
		// A script of another preview must not fetch an address of this one.
		g.page(w, r, 403, Pass{}, "foreign")
		return
	}
	switch what {
	case "open", "border":
		desktop, _ := cookies(r)
		p, err := ask[Pass](r.Context(), g, OpRedeem, RedeemIn{Grant: arg, Host: r.Host, Desktop: desktop})
		if err != nil {
			f := fault.From(err)
			if f.Status >= 500 {
				g.page(w, r, 503, Pass{}, "core")
				return
			}
			g.page(w, r, 401, Pass{}, "used")
			return
		}
		if p.Border != (what == "border") || p.Host != r.Host {
			g.page(w, r, 401, Pass{}, "used")
			return
		}
		if p.Border {
			g.border(w, p)
			return
		}
		_, m := names(p.Where)
		if hmac.Equal([]byte(mark(r, m)), []byte(g.markOf(p))) {
			g.admit(w, r, p) // the same application as last time keeps its storage
			return
		}
		// Another application was here before, or an unknown one. What it
		// left behind is removed before the new one begins, including a
		// sign-in of NOVA under this name.
		n := base64.RawURLEncoding.EncodeToString(random(32))
		g.mu.Lock()
		g.enter[n] = entering{p, time.Now().Add(enterLife)}
		g.mu.Unlock()
		h.Set("Clear-Site-Data", `"cache", "cookies", "storage"`)
		http.Redirect(w, r, Prefix+"enter/"+n, http.StatusSeeOther)
	case "enter":
		g.mu.Lock()
		e, ok := g.enter[arg]
		delete(g.enter, arg)
		g.mu.Unlock()
		if !ok || time.Now().After(e.until) || e.pass.Host != r.Host {
			g.page(w, r, 401, Pass{}, "used")
			return
		}
		g.admit(w, r, e.pass)
	case "ready":
		g.mu.Lock()
		e := g.begun[arg]
		delete(g.begun, arg)
		g.mu.Unlock()
		_, tokens := cookies(r)
		for _, t := range tokens {
			if l, p, err := g.find(r.Context(), t, r.Host); err == nil {
				g.leave(l)
				if arg != p.ID {
					continue // of an older preview
				}
				to := p.Path
				if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") {
					to = "/"
				}
				http.Redirect(w, r, to, http.StatusSeeOther)
				return
			}
		}
		if e.pass.ID == "" {
			g.page(w, r, 401, Pass{}, "used")
			return
		}
		g.page(w, r, 401, e.pass, "blocked")
	default:
		g.page(w, r, 404, Pass{}, "used")
	}
}

func (g *Gate) admit(w http.ResponseWriter, r *http.Request, p Pass) {
	g.mu.Lock()
	known := p
	known.Token = ""
	g.begun[p.ID] = entering{known, time.Now().Add(enterLife)}
	g.mu.Unlock()
	c, m := names(p.Where)
	g.set(w, p, c, p.Token)
	g.set(w, p, m, g.markOf(p))
	http.Redirect(w, r, Prefix+"ready/"+url.PathEscape(p.ID), http.StatusSeeOther)
}

// Serve answers on the listeners until ctx ends.
func Serve(ctx context.Context, o Options, ls ...net.Listener) error {
	g := New(o)
	go g.watch(ctx)
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 256 << 10,
		ErrorLog: slog.NewLogLogger(g.log.Handler(), slog.LevelDebug)}
	errc := make(chan error, len(ls))
	for _, l := range ls {
		go func() { errc <- srv.Serve(l) }()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		// Previews are long connections, so nothing is waited for.
		return srv.Close()
	}
}
