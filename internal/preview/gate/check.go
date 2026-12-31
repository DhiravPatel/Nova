package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/entrance"
)

const (
	longest = 5 * time.Second // that a withdrawn right still works
	badFor  = time.Second
	keepOld = time.Minute // a good token whose time is over is still preferred

	maxGood = 20_000
	maxBad  = 5_000
	// maxFlying are questions that wait for Core. Their visitors may have
	// left, so the number of connections does not limit them.
	maxFlying = 2_000

	maxTo = 4000
)

// check is the web server's question before each request.
func (g *Gate) check(w http.ResponseWriter, r *http.Request) {
	s, status := g.site(r)
	if status == http.StatusServiceUnavailable {
		plain(w, status)
		return
	}
	if status != 0 {
		plain(w, http.StatusUnauthorized)
		return
	}
	if token, program, ok := tokenOf(r); ok {
		v, err := g.ask(r.Context(), s.ID, token, program, address(r))
		if err != nil {
			plain(w, http.StatusServiceUnavailable)
			return
		}
		if v.Pass {
			if v.Name != "" {
				w.Header()[AnswerName] = []string{v.Name}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	method, _ := one(r.Header, FieldMethod)
	if pageView(method, r.Header) {
		uri, _ := one(r.Header, FieldURI)
		w.Header().Set(AnswerTo, startAt(onSite(uri)))
	}
	plain(w, http.StatusUnauthorized)
}

func plain(w http.ResponseWriter, status int) {
	text := "Sign in first.\n"
	if status == http.StatusServiceUnavailable {
		text = "This cannot be checked right now. Try again in a few seconds.\n"
		w.Header().Set("Retry-After", "5")
	} else if status != http.StatusUnauthorized {
		text = http.StatusText(status) + "\n"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}

// tokenOf reads the token of a program or of a browser. A program that sends
// one is judged by it alone.
func tokenOf(r *http.Request) (token string, program, ok bool) {
	if v := r.Header[FieldToken]; len(v) > 0 {
		return v[0], true, len(v) == 1 && tokenLike(v[0])
	}
	t := cookie(r.Header)
	return t, false, tokenLike(t)
}

// cookie reads the cookie with the token.
func cookie(h http.Header) string { return cookieOf(h, entrance.GateCookie) }

// cookieOf reads the first cookie with a name. Browsers let nobody else set a
// name with __Host-, so there is only one.
func cookieOf(h http.Header, name string) string {
	for _, line := range h["Cookie"] {
		for part := range strings.SplitSeq(line, ";") {
			if n, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && n == name {
				return v
			}
		}
	}
	return ""
}

// tokenLike saves Core the questions about what cannot be a token.
func tokenLike(s string) bool {
	if len(s) < 20 || len(s) > 200 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func address(r *http.Request) string {
	a, _ := one(r.Header, FieldAddress)
	if ip := net.ParseIP(a); ip != nil {
		return ip.String()
	}
	return ""
}

// pageView tells whether a person would see the answer. Everything else gets
// a plain 401, because a page would be taken for data there.
func pageView(method string, h http.Header) bool {
	// nginx keeps Upgrade to itself, but not the key of a WebSocket.
	if method != http.MethodGet && method != http.MethodHead || h.Get("Upgrade") != "" || h.Get("Sec-WebSocket-Key") != "" || h.Get("X-Requested-With") != "" || len(h[FieldToken]) > 0 {
		return false
	}
	if m := h.Get("Sec-Fetch-Mode"); m != "" {
		d := h.Get("Sec-Fetch-Dest")
		return m == "navigate" && (d == "" || d == "document")
	}
	return strings.Contains(h.Get("Accept"), "text/html") // an older browser
}

// onSite returns a path that stays on the same site whatever a browser makes
// of it, or "/". The result is ASCII without spaces.
func onSite(to string) string {
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || len(to) > maxTo || !utf8.ValidString(to) || strings.HasPrefix(to, entrance.GatePath) {
		return "/"
	}
	odd := false
	for i := range len(to) {
		switch c := to[i]; {
		case c < ' ' || c == 0x7f || c == '\\':
			return "/"
		case c == ' ' || c == '"' || c == '<' || c == '>' || c >= 0x80:
			odd = true
		}
	}
	if !odd {
		return to
	}
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(to) {
		if c := to[i]; c == ' ' || c == '"' || c == '<' || c == '>' || c >= 0x80 {
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// A key is a digest, so the list of known answers holds no tokens.
type key [32]byte

func keyOf(site, token string, program bool) key {
	var a [512]byte
	b := append(a[:0], site...)
	b = append(b, 0)
	b = append(b, token...)
	if program {
		b = append(b, 1)
	}
	return sha256.Sum256(b)
}

type answer struct {
	Verdict
	until time.Time
}

type flight struct {
	done chan struct{}
	v    Verdict
	err  error
}

var errBusy = errors.New("too many questions wait for Core")

// known are the answers of Core that still count. Good and bad ones are kept
// apart, so that somebody who tries invented tokens pushes out nobody.
type known struct {
	mu     sync.Mutex
	good   map[key]answer
	bad    map[key]time.Time
	flying map[key]*flight
	age    uint64 // grows with forget

	// Questions to Core at the same time: those about tokens that were good
	// a moment ago do not wait behind the others.
	first, other chan struct{}
}

func (k *known) init() {
	k.good, k.bad, k.flying = map[key]answer{}, map[key]time.Time{}, map[key]*flight{}
	k.first, k.other = make(chan struct{}, 32), make(chan struct{}, 32)
}

func (k *known) forget() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.age++
	clear(k.good)
	clear(k.bad)
	clear(k.flying) // who waits gets the answer, but nobody joins any more
}

func (k *known) drop(id key) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.age++
	delete(k.good, id)
	delete(k.flying, id)
}

// ask returns Core's word about a token, at most five seconds old. An error
// means that Core did not decide.
func (g *Gate) ask(ctx context.Context, site, token string, program bool, address string) (Verdict, error) {
	k, id, now := &g.known, keyOf(site, token, program), time.Now()
	k.mu.Lock()
	old, was := k.good[id]
	if was && now.Before(old.until) {
		k.mu.Unlock()
		return old.Verdict, nil
	}
	if t, ok := k.bad[id]; ok && now.Before(t) {
		k.mu.Unlock()
		return Verdict{}, nil
	}
	f := k.flying[id]
	if f == nil {
		if !was && len(k.flying) >= maxFlying {
			k.mu.Unlock()
			return Verdict{}, errBusy
		}
		f = &flight{done: make(chan struct{})}
		k.flying[id] = f
		slots := k.other
		if was {
			slots = k.first
		}
		// Not in this request: a visitor who leaves must not spoil the
		// answer for the others who wait for it.
		go g.fly(f, id, k.age, slots, AskIn{Site: site, Token: token, Program: program, Address: address}) //nolint:gosec // see above
	}
	k.mu.Unlock()
	select {
	case <-f.done:
		return f.v, f.err
	case <-ctx.Done():
		return Verdict{}, ctx.Err()
	}
}

func (g *Gate) fly(f *flight, id key, age uint64, slots chan struct{}, in AskIn) {
	k := &g.known
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	var asked time.Time
	select {
	case slots <- struct{}{}:
		asked = time.Now() // the answer may be as old as the question
		f.v, f.err = ask[Verdict](ctx, g, patience, OpAsk, in)
		<-slots
	case <-ctx.Done():
		f.err = ctx.Err()
	}
	if _, no := refused(f.err); no {
		f.v, f.err = Verdict{}, nil
	}
	if f.err != nil {
		f.v = Verdict{}
	}
	f.v.Name = nameFor(f.v.Name)
	k.mu.Lock()
	if k.flying[id] == f {
		delete(k.flying, id)
	}
	if f.err == nil && k.age == age {
		if f.v.Pass {
			k.room(asked)
			k.good[id] = answer{f.v, asked.Add(min(max(time.Duration(f.v.ForMs)*time.Millisecond, 0), longest))}
			delete(k.bad, id)
		} else {
			if len(k.bad) >= maxBad {
				clear(k.bad)
			}
			k.bad[id] = asked.Add(badFor)
			delete(k.good, id)
		}
	}
	k.mu.Unlock()
	close(f.done)
}

// room keeps the list of good answers within its limit. It needs the lock.
func (k *known) room(now time.Time) {
	if len(k.good) < maxGood {
		return
	}
	for id, a := range k.good {
		if now.After(a.until) {
			delete(k.good, id)
		}
	}
	for id := range k.good { // any; they are only asked again
		if len(k.good) < maxGood*7/8 {
			return
		}
		delete(k.good, id)
	}
}

// sweep forgets good tokens that nobody has used for a while.
func (k *known) sweep(now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for id, a := range k.good {
		if now.Sub(a.until) > keepOld {
			delete(k.good, id)
		}
	}
	for id, t := range k.bad {
		if now.After(t) {
			delete(k.bad, id)
		}
	}
}

// nameFor lets only printable ASCII into the field for the application.
func nameFor(s string) string {
	if len(s) > 200 || strings.TrimSpace(s) != s {
		return ""
	}
	for i := range len(s) {
		if s[i] < ' ' || s[i] > '~' {
			return ""
		}
	}
	return s
}
