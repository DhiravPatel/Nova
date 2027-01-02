package preview

import (
	"context"
	"crypto/hmac"
	_ "embed"
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Shared previews (PRV-03). The web server passes the name of the previews to
// the Front Door, and the Front Door passes it on to a socket of this gate. So
// no port is opened for it (PRV-R4), and the rules for applications are those
// of the other previews. What differs: the connection is encrypted, a visitor
// has a link instead of a desktop, and "only look" lets nothing through that
// could change something.
//
// The secret of a link stands behind "#". A browser keeps that part to itself,
// so the secret is in no log of a web server, and a chat that fetches the page
// to show a little picture of it neither sees the preview nor counts as a visitor.

const (
	// ShareSocket is where the Front Door reaches the gate for shared previews.
	ShareSocket = "/run/nova-gate/share.sock"
	// SharePrefix holds the gate's own pages under the name of shared previews.
	// It is not Prefix: the web servers keep that path for protected addresses
	// and answer 404 to it in front of the Front Door.
	SharePrefix = "/.nova-share/"
	// VisitorField carries the address of the visitor from the Front Door.
	VisitorField = "Nova-Visitor"

	OpShareHost  = "prv.share.host" // a stream with the name that is served
	OpShareEnter = "prv.share.enter"
	OpShareCheck = "prv.share.check"

	// Share is a browser that came with a link.
	Share = "share"

	cookieShare = "__Host-nova_share"
	markShare   = "__Host-nova_share_mark"
	formMost    = 4 << 10
)

// ShareHost is what the Front Door has to know. An empty name: nothing is shared.
type ShareHost struct {
	Host string `json:"host"`
}

// Clash tells whether foreign code under a name could reach the cookies of NOVA
// under another: if both are the same, or one lies below the other.
func Clash(name, nova string) bool {
	return name != "" && nova != "" && (name == nova || strings.HasSuffix(nova, "."+name) || strings.HasSuffix(name, "."+nova))
}

// ShareEnterIn is a visitor at the door, with a link or with the one-time
// address that NOVA has given to a member.
type ShareEnterIn struct {
	Token    string `json:"token,omitempty"`
	Grant    string `json:"grant,omitempty"`
	Password string `json:"password,omitempty"`
	Host     string `json:"host"`
	IP       string `json:"ip"`
	// Was are tokens that this browser still has, so that the same one coming
	// again does not count as another visitor.
	Was []string `json:"was,omitempty"`
}

// Codes that have a page of their own.
const (
	CodeSharePassword = "PRV-SHARE-PASSWORD" //nolint:gosec // the name of an error
	CodeShareEnded    = "PRV-SHARE-ENDED"
)

func (g *Gate) op() string {
	if g.shared {
		return OpShareCheck
	}
	return OpCheck
}

func (g *Gate) scheme() string {
	if g.shared {
		return "https"
	}
	return "http"
}

func init() {
	texts["share-none"] = words{"This preview needs its link", "Somebody has to share a preview with you first.", "Open the whole link that you were given."}
	texts["share-ended"] = words{"This preview has ended", "Shared previews are there for a limited time.", "Ask the person who sent you the link."}
	texts["share-look"] = words{"This preview is only for looking", "Whoever shared it has switched off sending data.", "Go back to the page before."}
	texts["share-silent"] = words{"The application is not running at the moment", "Somebody has stopped it, or it is just starting again.", "This page tries again by itself. You do not need a new link."}
}

// visitorOf believes the field, because only the Front Door reaches the socket.
func visitorOf(r *http.Request) string {
	if l := r.Header.Values(VisitorField); len(l) == 1 {
		if a, err := netip.ParseAddr(l[0]); err == nil {
			return a.Unmap().WithZone("").String()
		}
	}
	return ""
}

func shareHeaders(in *http.Request, h http.Header) {
	h.Set("X-Forwarded-Proto", "https")
	h.Set("X-Forwarded-Port", "443")
	h.Del("X-Forwarded-For")
	if v := visitorOf(in); v != "" {
		h.Set("X-Forwarded-For", v)
	}
	h.Del(VisitorField)
}

// reads tells whether a request only reads, as the web has agreed on it.
func reads(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions) && r.Header.Get("Upgrade") == ""
}

func (g *Gate) serveShare(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect || r.Method == http.MethodTrace || r.URL.Host != "" && r.URL.Host != r.Host:
		g.page(w, r, 405, Pass{}, "method")
		return
	case r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker":
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Service workers are switched off in previews.", http.StatusForbidden)
		return
	case strings.HasPrefix(r.URL.Path, SharePrefix):
		g.shareOwn(w, r)
		return
	}
	// The browser guards the form with "__Host-" only under exactly this name.
	// Under any other one it could come from a neighbour of the same domain.
	var l *live
	var p Pass
	err := error(nil)
	found := false
	for _, t := range exact(r, cookieShare) {
		found = true
		if l, p, err = g.find(r.Context(), t, r.Host); err == nil {
			break
		}
	}
	if !found {
		g.page(w, r, 401, Pass{}, "share-none")
		return
	}
	if err != nil {
		g.shareRefused(w, r, err)
		return
	}
	defer g.leave(l)
	switch {
	case g.foreign(r):
		g.page(w, r, 403, p, "foreign")
	case p.Look && !reads(r):
		g.page(w, r, 403, p, "share-look")
	case p.Address == "":
		g.page(w, r, 503, p, "share-silent")
	default:
		if p.Look {
			// Some frameworks read another method out of these.
			for _, n := range []string{"X-Http-Method-Override", "X-Http-Method", "X-Method-Override"} {
				r.Header.Del(n)
			}
		}
		g.through(w, r, l, p)
	}
}

// exact are the values of a cookie with exactly this name, at most four.
func exact(r *http.Request, name string) (out []string) {
	for _, line := range r.Header.Values("Cookie") {
		for part := range strings.SplitSeq(line, ";") {
			if n, v, _ := strings.Cut(strings.TrimSpace(part), "="); n == name && len(out) < 4 {
				out = append(out, v)
			}
		}
	}
	return out
}

func (g *Gate) shareRefused(w http.ResponseWriter, r *http.Request, err error) {
	f := fault.From(err)
	switch {
	case f.Status >= 500:
		g.page(w, r, 503, Pass{}, "core")
	case f.Code == CodeShareEnded:
		g.page(w, r, 410, Pass{}, "share-ended")
	case f.Code == "PRV-CLOSED":
		g.page(w, r, 401, Pass{}, "share-none")
	default:
		g.pageWith(w, r, f.Status, Pass{}, "refused", f.Message, f.Next)
	}
}

//go:embed share.js
var shareJS string

var shareT = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>Shared preview</title>
<style nonce="{{.Nonce}}">:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;margin:0;display:grid;min-height:100vh;place-items:center;background:Canvas;color:CanvasText}
main{max-width:34rem;padding:24px}h1{font-size:1.375rem;line-height:1.3;margin:0 0 8px}p{margin:0 0 12px;overflow-wrap:anywhere}label{display:block;margin:0 0 4px}
input,button{font:inherit;padding:8px 12px;border-radius:6px;border:1px solid GrayText;box-sizing:border-box}input[type=password]{width:100%;margin:0 0 12px}button{cursor:pointer}
:focus-visible{outline:3px solid Highlight;outline-offset:2px}</style></head><body><main><h1>Somebody shares a preview with you</h1>
<p>This is an application that is still being worked on. Do not enter anything here that has to stay secret.</p>
{{if .Wrong}}<p role="alert"><strong>{{.Wrong}}</strong></p>{{end}}
<form method="post" action="{{.Action}}"><input type="hidden" name="token" id="token" value="{{.Token}}">
{{if .Password}}<label for="password">Password</label><input type="password" name="password" id="password" autocomplete="off" required autofocus>{{end}}
<button>Open the preview</button></form>
<p id="missing" hidden role="alert">This link is not complete. Open the whole link that you were given.</p>
<noscript><p>This page needs scripts to read the link.</p></noscript></main><script nonce="{{.Nonce}}">{{.Script}}</script></body></html>`))

type sharePage struct {
	Nonce, Token, Wrong, Action string
	Password                    bool
	Script                      template.JS
}

func (g *Gate) landing(w http.ResponseWriter, status int, v sharePage) {
	v.Nonce, v.Action, v.Script = nonce(), SharePrefix+"s", template.JS(shareJS) //nolint:gosec // made here, not by visitors
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; form-action 'self'; style-src 'nonce-"+v.Nonce+"'; script-src 'nonce-"+v.Nonce+"'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = shareT.Execute(w, v)
}

func (g *Gate) shareOwn(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	what, arg, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, SharePrefix), "/")
	if d := r.Header.Get("Sec-Fetch-Mode"); d != "" && d != "navigate" {
		// A script of an application must not go through these pages.
		g.page(w, r, 403, Pass{}, "foreign")
		return
	}
	in := ShareEnterIn{Host: r.Host, IP: visitorOf(r), Was: exact(r, cookieShare)}
	switch {
	case what == "s" && arg == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		g.landing(w, 200, sharePage{})
	case what == "s" && arg == "" && r.Method == http.MethodPost:
		// With "no-referrer" a browser may call the origin of a form "null".
		o, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
		if site != "same-origin" && o != "https://"+r.Host {
			g.page(w, r, 403, Pass{}, "foreign")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, formMost)
		if err := r.ParseForm(); err != nil {
			g.page(w, r, 400, Pass{}, "share-none")
			return
		}
		in.Token, in.Password = r.PostForm.Get("token"), r.PostForm.Get("password")
		if len(in.Token) != 43 {
			g.page(w, r, 401, Pass{}, "share-none")
			return
		}
		p, err := ask[Pass](r.Context(), g, OpShareEnter, in)
		if f := fault.From(err); err != nil && f.Code == CodeSharePassword {
			v := sharePage{Token: in.Token, Password: true}
			if in.Password != "" {
				v.Wrong = f.Message
			}
			g.landing(w, 401, v)
			return
		}
		g.shareIn(w, r, p, err)
	case what == "m" && arg != "" && r.Method == http.MethodGet:
		in.Grant = arg
		p, err := ask[Pass](r.Context(), g, OpShareEnter, in)
		g.shareIn(w, r, p, err)
	case what == "enter" && r.Method == http.MethodGet:
		g.mu.Lock()
		e, ok := g.enter[arg]
		delete(g.enter, arg)
		g.mu.Unlock()
		if !ok || time.Now().After(e.until) || e.pass.Host != r.Host {
			g.page(w, r, 401, Pass{}, "share-none")
			return
		}
		g.shareAdmit(w, r, e.pass)
	default:
		g.page(w, r, 404, Pass{}, "share-none")
	}
}

// shareIn lets a visitor in. What another application has left behind under
// this name is removed first.
func (g *Gate) shareIn(w http.ResponseWriter, r *http.Request, p Pass, err error) {
	if err == nil && (p.Host != r.Host || p.Where != Share || len(p.Token) != 43) {
		err = errClosed
	}
	if err != nil {
		g.shareRefused(w, r, err)
		return
	}
	for _, m := range exact(r, markShare) {
		if hmac.Equal([]byte(m), []byte(g.markOf(p))) {
			g.shareAdmit(w, r, p)
			return
		}
	}
	n := base64.RawURLEncoding.EncodeToString(random(32))
	g.mu.Lock()
	g.enter[n] = entering{p, time.Now().Add(enterLife)}
	g.mu.Unlock()
	w.Header().Set("Clear-Site-Data", `"cache", "cookies", "storage"`)
	http.Redirect(w, r, SharePrefix+"enter/"+n, http.StatusSeeOther)
}

func (g *Gate) shareAdmit(w http.ResponseWriter, r *http.Request, p Pass) {
	for n, v := range map[string]string{cookieShare: p.Token, markShare: g.markOf(p)} {
		http.SetCookie(w, &http.Cookie{Name: n, Value: v, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	}
	to := p.Path
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.Contains(to, `\`) {
		to = "/"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// RunShares serves shared previews at a socket until ctx ends. A failure here
// must not end the other previews, so everything is tried again.
func RunShares(ctx context.Context, o Options, path string) {
	pause, said := 250*time.Millisecond, ""
	for ctx.Err() == nil {
		err := serveShares(ctx, o, path)
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != said {
			said = err.Error()
			o.Log.Warn("the gate for shared previews was interrupted and is tried again", "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(2*pause, 5*time.Second)
	}
}

func serveShares(ctx context.Context, o Options, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer l.Close()
	// Only the Front Door, which runs under the same account, may say where a
	// visitor comes from.
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return ServeShares(ctx, o, &same{l, o.Log})
}

// ServeShares answers on a listener until ctx ends.
func ServeShares(ctx context.Context, o Options, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := New(o)
	g.shared = true
	go g.watch(ctx)
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 256 << 10,
		ErrorLog: slog.NewLogLogger(g.log.Handler(), slog.LevelDebug)}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	return srv.Serve(l)
}

// same lets only programs of the own account in.
type same struct {
	net.Listener
	log *slog.Logger
}

func (l *same) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := rpc.PeerOf(c)
		if err == nil && (p.UID == uint32(os.Getuid()) || p.UID == 0) { //nolint:gosec // an account number
			return c, nil
		}
		c.Close()
	}
}
