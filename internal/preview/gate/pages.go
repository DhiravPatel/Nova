package gate

import (
	"crypto/rand"
	"crypto/subtle"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
)

const (
	kindPassword = "password"
	kindPeople   = "people"

	maxBody     = 8 << 10
	maxPassword = 1000
	maxStay     = 30 * 24 * time.Hour

	// Attempts that wait for Core at the same time. Core slows them down, and
	// this keeps the waiting ones from piling up here.
	triesOfOne  = 2
	triesOfSite = 32
)

// pages answers everything below GatePath on the address of the site.
func (g *Gate) pages(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Referrer-Policy", "no-referrer")
	s, status := g.site(r)
	what, ok := strings.CutPrefix(r.URL.Path, entrance.GatePath)
	if status == 0 && !ok {
		status = http.StatusNotFound
	}
	if status == 0 {
		switch what {
		case "start":
			g.start(w, r, s)
			return
		case "in":
			g.in(w, r, s)
			return
		case "ready":
			g.ready(w, r, s)
			return
		case "out":
			g.out(w, r, s)
			return
		}
		status = http.StatusNotFound
	}
	kind := "nothing"
	if status == http.StatusServiceUnavailable {
		kind = "core"
	}
	show(w, r, status, view{Kind: kind})
}

func looks(r *http.Request) bool { return r.Method == http.MethodGet || r.Method == http.MethodHead }

func method(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	plain(w, http.StatusMethodNotAllowed)
}

func query(r *http.Request, name string) string { return r.URL.Query().Get(name) }

func redirect(w http.ResponseWriter, status int, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(status)
}

// start is where a visitor without a valid cookie arrives.
func (g *Gate) start(w http.ResponseWriter, r *http.Request, s *Site) {
	way, _, _ := strings.Cut(query(r, "to"), "#")
	to := onSite(way)
	switch {
	case s.Kind == kindPassword && r.Method == http.MethodPost:
		g.password(w, r, s, to)
	case !looks(r):
		if s.Kind == kindPassword {
			method(w, "GET, HEAD, POST")
		} else {
			method(w, "GET, HEAD")
		}
	case !pageView(r.Method, r.Header):
		plain(w, http.StatusUnauthorized)
	case s.Kind == kindPassword:
		show(w, r, http.StatusOK, view{Kind: "password", To: to, Ask: true})
	case s.Kind == kindPeople && homeLike(s.Home):
		// NOVA sends people back to the main name, and the mark belongs to one name.
		if !strings.EqualFold(hostOf(r), s.Names[0]) {
			redirect(w, http.StatusFound, "https://"+s.Names[0]+startAt(to))
			return
		}
		redirect(w, http.StatusFound, strings.TrimSuffix(s.Home, "/")+"/gate/"+url.PathEscape(s.ID)+"?to="+url.QueryEscape(to+markSign+begin(w, r)))
	default:
		g.log.Error("a protected address has no way to sign in", "site", s.ID, "kind", s.Kind)
		show(w, r, http.StatusServiceUnavailable, view{Kind: "core"})
	}
}

func homeLike(home string) bool {
	u, err := url.Parse(home)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.Fragment == ""
}

// ownForm tells whether a form was sent from a page of this very address. A
// browser says at least one of both; what says nothing is refused.
func ownForm(r *http.Request) bool {
	site, origin := r.Header["Sec-Fetch-Site"], r.Header["Origin"]
	if len(site) > 1 || len(origin) > 1 || len(site)+len(origin) == 0 {
		return false
	}
	return (len(site) == 0 || site[0] == "same-origin") && (len(origin) == 0 || strings.EqualFold(origin[0], "https://"+r.Host))
}

func (g *Gate) password(w http.ResponseWriter, r *http.Request, s *Site, to string) {
	if !ownForm(r) {
		show(w, r, http.StatusForbidden, view{Kind: "foreign", To: to})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		show(w, r, http.StatusBadRequest, view{Kind: "password", To: to, Ask: true, Wrong: textWrong})
		return
	}
	pass := r.PostForm.Get("password")
	if pass == "" || len(pass) > maxPassword {
		show(w, r, http.StatusUnauthorized, view{Kind: "password", To: to, Ask: true, Wrong: textWrong})
		return
	}
	from := address(r)
	if !g.tries.begin(s.ID, from) {
		w.Header().Set("Retry-After", "10")
		show(w, r, http.StatusTooManyRequests, view{Kind: "password", To: to, Ask: true, Wrong: textSlow})
		return
	}
	defer g.tries.end(s.ID, from)
	e, err := ask[Entered](r.Context(), g, slow, OpEnter, EnterIn{Site: s.ID, Password: pass, Address: from, Agent: agent(r)})
	if err != nil {
		f, no := refused(err)
		switch {
		case !no:
			show(w, r, http.StatusServiceUnavailable, view{Kind: "core"})
		case f.Status == http.StatusTooManyRequests:
			w.Header().Set("Retry-After", "30")
			show(w, r, f.Status, view{Kind: "password", To: to, Ask: true, Wrong: textSlow})
		default:
			show(w, r, http.StatusUnauthorized, view{Kind: "password", To: to, Ask: true, Wrong: textWrong})
		}
		return
	}
	g.admit(w, r, e, to)
}

// in exchanges a pass, with which NOVA sent the person here, for the cookie.
func (g *Gate) in(w http.ResponseWriter, r *http.Request, s *Site) {
	// A look ahead (HEAD, a script, a picture) must not use up the pass.
	if r.Method != http.MethodGet {
		method(w, "GET")
		return
	}
	if !pageView(r.Method, r.Header) {
		plain(w, http.StatusUnauthorized)
		return
	}
	pass := query(r, "pass")
	if s.Kind != kindPeople || !tokenLike(pass) {
		show(w, r, http.StatusUnauthorized, view{Kind: "used", To: "/"})
		return
	}
	e, err := ask[Entered](r.Context(), g, slow, OpEnter, EnterIn{Site: s.ID, Pass: pass, Address: address(r), Agent: agent(r)})
	if err != nil {
		if _, no := refused(err); no {
			show(w, r, http.StatusUnauthorized, view{Kind: "used", To: "/"})
		} else {
			show(w, r, http.StatusServiceUnavailable, view{Kind: "core"})
		}
		return
	}
	way, mark, marked := strings.Cut(e.To, markSign)
	to, own := onSite(way), cookieOf(r.Header, markCookie)
	if marked && markLike(own) && subtle.ConstantTimeCompare([]byte(mark), []byte(own)) == 1 {
		setMark(w, "", -1)
		g.admit(w, r, e, to)
		return
	}
	// This browser did not begin this sign-in. The pass may be that of
	// somebody who wants the person to work under a foreign account, so
	// nobody gets what it was exchanged for.
	if tokenLike(e.Token) {
		if _, err := ask[struct{}](r.Context(), g, patience, OpLeave, LeaveIn{Token: e.Token}); err != nil {
			g.log.Warn("a sign-in that was not used could not be ended", "site", s.ID, "err", err)
		}
	}
	if t := cookie(r.Header); tokenLike(t) {
		if v, err := g.ask(r.Context(), s.ID, t, false, address(r)); err == nil && v.Pass {
			redirect(w, http.StatusSeeOther, to) // signed in already, for example in another tab
			return
		}
	}
	switch {
	case own != "":
		show(w, r, http.StatusUnauthorized, view{Kind: "used", To: to})
	case marked:
		show(w, r, http.StatusUnauthorized, view{Kind: "blocked", To: to})
	default:
		// The person came by a link of NOVA itself. The way begins here now
		// and needs no further click, as NOVA knows the person.
		redirect(w, http.StatusSeeOther, startAt(to))
	}
}

// A mark ties a sign-in to the browser that began it: start sets it as a
// cookie and hangs it on the path that travels through NOVA and comes back with
// the pass, where in compares both. The cookie must not contain the name of the
// other one, by which the web servers cut.
const (
	markCookie = "__Host-nova-begin"
	markSign   = "#nova-begin="
	markFor    = 3600 // seconds to sign in at NOVA
)

func markLike(s string) bool { return len(s) == 26 && tokenLike(s) }

// begin returns the mark of this browser. Several tabs share one.
func begin(w http.ResponseWriter, r *http.Request) string {
	m := cookieOf(r.Header, markCookie)
	if !markLike(m) {
		m = rand.Text()
	}
	setMark(w, m, markFor)
	return m
}

func setMark(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: markCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func (g *Gate) admit(w http.ResponseWriter, r *http.Request, e Entered, to string) {
	if !tokenLike(e.Token) {
		g.log.Error("core gave a token of an unknown form")
		show(w, r, http.StatusServiceUnavailable, view{Kind: "core"})
		return
	}
	c := http.Cookie{Name: entrance.GateCookie, Value: e.Token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode} //nolint:gosec // every flag is set; Secure follows the connection
	if t, err := time.Parse(time.RFC3339, e.Until); err == nil {
		c.MaxAge = int(min(time.Until(t), maxStay) / time.Second)
		if c.MaxAge <= 0 {
			show(w, r, http.StatusUnauthorized, view{Kind: "used", To: to})
			return
		}
	}
	http.SetCookie(w, &c)
	// Without this step a browser that keeps no cookies would go round in
	// circles between the application and the sign-in.
	redirect(w, http.StatusSeeOther, entrance.GatePath+"ready?to="+url.QueryEscape(to))
}

func (g *Gate) ready(w http.ResponseWriter, r *http.Request, s *Site) {
	if !looks(r) {
		method(w, "GET, HEAD")
		return
	}
	to := onSite(query(r, "to"))
	token := cookie(r.Header)
	if !tokenLike(token) {
		show(w, r, http.StatusUnauthorized, view{Kind: "blocked", To: to})
		return
	}
	v, err := g.ask(r.Context(), s.ID, token, false, address(r))
	switch {
	case err != nil:
		show(w, r, http.StatusServiceUnavailable, view{Kind: "core"})
	case !v.Pass:
		show(w, r, http.StatusUnauthorized, view{Kind: "used", To: to})
	default:
		redirect(w, http.StatusSeeOther, to)
	}
}

// out ends the stay at this address. A look only shows the button, because
// any foreign page can cause one.
func (g *Gate) out(w http.ResponseWriter, r *http.Request, s *Site) {
	if looks(r) {
		show(w, r, http.StatusOK, view{Kind: "leave", Leave: true})
		return
	}
	if r.Method != http.MethodPost {
		method(w, "GET, HEAD, POST")
		return
	}
	if !ownForm(r) {
		show(w, r, http.StatusForbidden, view{Kind: "foreign", To: "/"})
		return
	}
	token := cookie(r.Header)
	http.SetCookie(w, &http.Cookie{Name: entrance.GateCookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	if tokenLike(token) {
		_, err := ask[struct{}](r.Context(), g, patience, OpLeave, LeaveIn{Token: token})
		g.known.drop(keyOf(s.ID, token, false))
		if _, no := refused(err); err != nil && !no {
			// The browser has forgotten it, but Core has not.
			show(w, r, http.StatusServiceUnavailable, view{Kind: "half"})
			return
		}
	}
	show(w, r, http.StatusOK, view{Kind: "left", To: "/"})
}

func agent(r *http.Request) string {
	a := strings.ToValidUTF8(r.UserAgent(), "")
	if len(a) > 300 {
		a = strings.ToValidUTF8(a[:300], "")
	}
	return a
}

// tries counts the attempts with a password that are under way.
type tries struct {
	mu sync.Mutex
	n  map[string]int
}

func tryKeys(site, address string) (of, at string) {
	if a, err := netip.ParseAddr(address); err == nil && a.Is6() && !a.Is4In6() {
		p, _ := a.Prefix(64) // one connection of a home has all of these
		address = p.String()
	}
	return site, site + " " + address
}

func (t *tries) begin(site, address string) bool {
	of, at := tryKeys(site, address)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n[of] >= triesOfSite || t.n[at] >= triesOfOne {
		return false
	}
	if t.n == nil {
		t.n = map[string]int{}
	}
	t.n[of]++
	t.n[at]++
	return true
}

func (t *tries) end(site, address string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	of, at := tryKeys(site, address)
	for _, k := range []string{of, at} {
		if t.n[k]--; t.n[k] <= 0 {
			delete(t.n, k)
		}
	}
}

func startAt(to string) string {
	return entrance.GatePath + "start?to=" + url.QueryEscape(to)
}
