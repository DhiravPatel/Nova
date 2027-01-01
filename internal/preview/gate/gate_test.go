package gate

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// fake is Core as far as the gate knows it.
type fake struct {
	t    testing.TB
	path string

	mu     sync.Mutex
	sites  Sites
	push   chan struct{} // closed when sites changes
	good   map[string]string
	passes map[string]Entered // single use
	pause  time.Duration

	asks, enters atomic.Int64
	last         EnterIn
	batches      chan Batch
	wishes       chan core.Wish
	stop         func()
}

const (
	tokenA  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	passA   = "ppppppppppppppppppppppppppppppppppppppppppp"
	markA   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	program = "ggggggggggggggggggggggggggggggggggggggggggg"
)

func newFake(t testing.TB) *fake {
	dir, err := os.MkdirTemp("/tmp", "ng")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fake{t: t, path: filepath.Join(dir, "core"), push: make(chan struct{}), batches: make(chan Batch, 100), wishes: make(chan core.Wish, 100),
		sites: Sites{Sites: []Site{
			{ID: "s1", Names: []string{"a.example", "www.a.example"}, Kind: "people", Home: "https://nova.example"},
			{ID: "s2", Names: []string{"b.example"}, Kind: "password", Home: "https://nova.example"},
		}},
		good:   map[string]string{"s1 " + tokenA: "ann", "s2 " + tokenB: "", "s1 program " + program: "robot"},
		passes: map[string]Entered{passA: {Token: tokenA, Until: time.Now().Add(time.Hour).Format(time.RFC3339), To: "/deep?x=1&y=2" + markSign + markA}}}
	f.start()
	t.Cleanup(func() { f.stop() })
	return f
}

func (f *fake) start() {
	l, err := rpc.Listen(f.path, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: f.answer, Log: slog.New(slog.DiscardHandler)}
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	var once sync.Once
	f.stop = func() { once.Do(func() { cancel(); <-done; os.Remove(f.path) }) }
}

func (f *fake) change(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
	close(f.push)
	f.push = make(chan struct{})
}

func (f *fake) answer(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
	no := fault.New(401, "DOM-GATE", "secret words of Core", "none")
	switch strings.TrimPrefix(r.Op, "internal.") {
	case OpSites:
		for {
			f.mu.Lock()
			v, ch := f.sites, f.push
			f.mu.Unlock()
			if err := s.Send(v); err != nil {
				return nil, err
			}
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	case core.OpWish:
		var w core.Wish
		_ = json.Unmarshal(r.Params, &w)
		f.wishes <- w
		return nil, fault.NotFound() // as for an id that nobody has
	case OpAsk:
		var in AskIn
		_ = json.Unmarshal(r.Params, &in)
		f.asks.Add(1)
		f.mu.Lock()
		k := in.Site + " " + in.Token
		if in.Program {
			k = in.Site + " program " + in.Token
		}
		name, ok := f.good[k]
		pause := f.pause
		f.mu.Unlock()
		time.Sleep(pause)
		return Verdict{Pass: ok, Name: name, ForMs: 60_000}, nil // more than allowed
	case OpEnter:
		var in EnterIn
		_ = json.Unmarshal(r.Params, &in)
		f.enters.Add(1)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.last = in
		if in.Password == "right" && in.Site == "s2" {
			return Entered{Token: tokenB, Until: time.Now().Add(time.Hour).Format(time.RFC3339)}, nil
		}
		if in.Password == "many" {
			return nil, no.WithStatus(429)
		}
		if e, ok := f.passes[in.Pass]; ok && in.Site == "s1" {
			delete(f.passes, in.Pass)
			f.good["s1 "+e.Token] = "ann"
			return e, nil
		}
		return nil, no
	case OpLeave:
		var in LeaveIn
		_ = json.Unmarshal(r.Params, &in)
		f.mu.Lock()
		defer f.mu.Unlock()
		for k := range f.good {
			if strings.HasSuffix(k, " "+in.Token) {
				delete(f.good, k)
			}
		}
		return struct{}{}, nil
	case OpTraffic:
		for {
			m, err := s.Recv()
			if err != nil {
				if err == io.EOF {
					err = nil
				}
				return struct{}{}, err
			}
			var b Batch
			_ = json.Unmarshal(m.Message, &b)
			f.batches <- b
		}
	}
	return nil, fault.NotFound()
}

type client struct {
	t testing.TB
	c *http.Client
	g *Gate
}

func open(t testing.TB, f *fake) *client {
	path := filepath.Join(filepath.Dir(f.path), "gate")
	g := New(Options{Core: rpc.Unix(f.path), Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(context.Background())
	l, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { g.follow(ctx) })
	wg.Go(func() { _ = g.Serve(ctx, l) })
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return rpc.Unix(path)(ctx) }, MaxIdleConnsPerHost: 64}
	t.Cleanup(func() { tr.CloseIdleConnections(); cancel(); wg.Wait() })
	c := &client{t, &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, g}
	until(t, func() bool { return g.sites.Load() != nil })
	return c
}

func until(t testing.TB, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !fn(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited in vain")
		}
	}
}

// do sends a request; fields are "Name: value", and Host changes the name.
func (c *client) do(method, path, body string, fields ...string) (*http.Response, string) {
	c.t.Helper()
	r, err := http.NewRequest(method, "http://a.example"+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	for _, f := range fields {
		n, v, _ := strings.Cut(f, ": ")
		if n == "Host" {
			r.Host = v
		} else {
			r.Header.Add(n, v)
		}
	}
	res, err := c.c.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

var (
	atA      = []string{FieldSite + ": s1", FieldAddress + ": 192.0.2.7", "Sec-Fetch-Mode: navigate", "Sec-Fetch-Dest: document"}
	atB      = append([]string{"Host: b.example"}, replace(atA, FieldSite, "s2")...)
	formAtB  = append([]string{"Origin: https://b.example", "Sec-Fetch-Site: same-origin", "Content-Type: application/x-www-form-urlencoded"}, atB...)
	cookieA  = "Cookie: x=1; " + entrance.GateCookie + "=" + tokenA + "; y=2"
	beganA   = "Cookie: " + markCookie + "=" + markA
	askedGet = []string{FieldMethod + ": GET", FieldURI + ": /deep?x=1&y=2"}
)

func replace(l []string, name, value string) []string {
	out := slices.DeleteFunc(slices.Clone(l), func(s string) bool { return strings.HasPrefix(s, name+": ") })
	return append(out, name+": "+value)
}

func with(l []string, more ...string) []string { return append(slices.Clone(l), more...) }

func (c *client) check(want int, fields ...string) *http.Response {
	c.t.Helper()
	r, _ := c.do("GET", CheckPath, "", fields...)
	if r.StatusCode != want {
		c.t.Fatalf("%v: %d instead of %d", fields, r.StatusCode, want)
	}
	if want != 200 && len(r.Header[AnswerName]) > 0 {
		c.t.Fatal("a name without a yes")
	}
	return r
}

func TestDOM08_T01_Check(t *testing.T) {
	c := open(t, newFake(t))
	ask := with(atA, askedGet...)
	r := c.check(401, ask...)
	if to := r.Header.Get(AnswerTo); to != "/.nova-gate/start?to=%2Fdeep%3Fx%3D1%26y%3D2" {
		t.Fatal(to)
	}
	if r := c.check(200, with(ask, cookieA)...); r.Header.Get(AnswerName) != "ann" {
		t.Fatal(r.Header)
	}
	c.check(200, with(ask, cookieA, "Host: WWW.a.example:443")...)

	// What is no page view gets no way to a page.
	for _, l := range [][]string{
		replace(ask, FieldMethod, "POST"), replace(ask, "Sec-Fetch-Mode", "cors"), replace(ask, "Sec-Fetch-Dest", "iframe"),
		with(ask, "Upgrade: websocket"), with(ask, "X-Requested-With: XMLHttpRequest"),
		{FieldSite + ": s1", FieldMethod + ": GET", "Accept: application/json"},
	} {
		if r := c.check(401, l...); r.Header.Get(AnswerTo) != "" {
			t.Fatal(l, "was led to a page")
		}
	}
	if r := c.check(401, FieldSite+": s1", FieldMethod+": GET", FieldURI+": /", "Accept: text/html,*/*"); r.Header.Get(AnswerTo) == "" {
		t.Fatal("an older browser finds no way")
	}
}

func TestDOM08_HeaderTricks(t *testing.T) {
	c := open(t, newFake(t))
	ask := with(atA, askedGet...)
	for name, l := range map[string][]string{
		"token of another site":                 with(atB, cookieA),
		"name of another site":                  with(ask, cookieA, "Host: b.example"),
		"unknown site":                          with(replace(ask, FieldSite, "s9"), cookieA),
		"site twice":                            with(ask, cookieA, FieldSite+": s2"),
		"no site":                               {cookieA},
		"cookie with another case":              with(ask, "Cookie: __host-nova-gate="+tokenA),
		"cookie of a program":                   with(ask, "Cookie: "+entrance.GateCookie+"="+program),
		"token of a person as one of a program": with(ask, FieldToken+": "+tokenA),
		"two programs":                          with(ask, FieldToken+": "+program, FieldToken+": "+program),
		"bad program beside cookie":             with(ask, cookieA, FieldToken+": "+tokenB),
		"name sent by the visitor":              with(ask, AnswerName+": root"),
		"very long token":                       with(ask, "Cookie: "+entrance.GateCookie+"="+strings.Repeat("a", 5000)),
	} {
		r, _ := c.do("GET", CheckPath, "", l...)
		if r.StatusCode != 401 || r.Header.Get(AnswerName) != "" {
			t.Errorf("%s: %d %q", name, r.StatusCode, r.Header.Get(AnswerName))
		}
	}
	// The check is not to be had below the public paths.
	if r, _ := c.do("GET", entrance.GatePath+"check", "", with(ask, cookieA)...); r.StatusCode != 404 {
		t.Fatal(r.StatusCode)
	}
	for _, x := range []struct {
		want int
		l    []string
	}{{404, replace(atA, FieldSite, "s9")}, {421, with(atA, "Host: evil.example")}} {
		if r, _ := c.do("GET", entrance.GatePath+"start", "", x.l...); r.StatusCode != x.want {
			t.Fatal(r.StatusCode, x)
		}
	}
}

func TestDOM08_T04_Programs(t *testing.T) {
	c := open(t, newFake(t))
	r := c.check(200, FieldSite+": s1", FieldMethod+": POST", FieldToken+": "+program)
	if r.Header.Get(AnswerName) != "robot" {
		t.Fatal(r.Header)
	}
}

func TestDOM08_AskedOnceAndClosedWithinFiveSeconds(t *testing.T) {
	f := newFake(t)
	f.pause = 50 * time.Millisecond
	c := open(t, f)
	ask := with(atA, with(askedGet, cookieA)...)
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if r, _ := c.do("GET", CheckPath, "", ask...); r.StatusCode != 200 {
				t.Error(r.StatusCode)
			}
		})
	}
	wg.Wait()
	if n := f.asks.Load(); n != 1 {
		t.Fatalf("Core was asked %d times", n)
	}
	// The session ends at NOVA. Core had said a minute, the gate knows better.
	f.mu.Lock()
	delete(f.good, "s1 "+tokenA)
	f.mu.Unlock()
	begun := time.Now()
	for {
		r, _ := c.do("GET", CheckPath, "", ask...)
		if r.StatusCode == 401 {
			break
		}
		if time.Since(begun) > 5*time.Second+100*time.Millisecond {
			t.Fatal("still open")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("closed after %v", time.Since(begun).Round(time.Millisecond))
	// A new list of sites counts at once.
	f.mu.Lock()
	f.good["s1 "+tokenA] = "ann"
	f.mu.Unlock()
	until(t, func() bool { r, _ := c.do("GET", CheckPath, "", ask...); return r.StatusCode == 200 })
	f.change(func() { delete(f.good, "s1 "+tokenA); f.sites.Sites = slices.Clone(f.sites.Sites) })
	begun = time.Now()
	until(t, func() bool { r, _ := c.do("GET", CheckPath, "", ask...); return r.StatusCode == 401 })
	if d := time.Since(begun); d > time.Second {
		t.Fatal("a change of the sites took", d)
	}
}

func TestDOM08_CoreAway(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	ask := with(atA, askedGet...)
	c.check(200, with(ask, cookieA)...)
	f.stop()
	c.check(503, with(replace(atB, FieldMethod, "GET"), "Cookie: "+entrance.GateCookie+"="+tokenB)...)
	begun := time.Now()
	until(t, func() bool { r, _ := c.do("GET", CheckPath, "", with(ask, cookieA)...); return r.StatusCode == 503 })
	if d := time.Since(begun); d > 5100*time.Millisecond {
		t.Fatal("open without Core for", d)
	}
	r, body := c.do("POST", entrance.GatePath+"start", "password=right", formAtB...)
	if r.StatusCode != 503 || r.Header.Get("Set-Cookie") != "" || !strings.Contains(body, texts["core"].title) {
		t.Fatal(r.StatusCode, body)
	}
	// Core comes back with other sites.
	f.sites.Sites = append(slices.Clone(f.sites.Sites), Site{ID: "s3", Names: []string{"c.example"}, Kind: "password"})
	f.start()
	until(t, func() bool {
		r, _ := c.do("GET", entrance.GatePath+"start", "", replace(with(atA, "Host: c.example"), FieldSite, "s3")...)
		return r.StatusCode == 200
	})
	c.check(200, with(ask, cookieA)...)

	// A gate that has never heard Core is closed too.
	g := New(Options{Core: rpc.Unix("/nowhere"), Log: slog.New(slog.DiscardHandler)})
	for _, p := range []string{CheckPath, entrance.GatePath + "start"} {
		w := &recorder{h: http.Header{}}
		q, _ := http.NewRequest("GET", p, nil)
		g.ServeHTTP(w, q)
		if w.code != 503 {
			t.Fatal(p, w.code)
		}
	}
}

type recorder struct {
	h    http.Header
	code int
}

func (r *recorder) Header() http.Header         { return r.h }
func (r *recorder) Write(b []byte) (int, error) { return len(b), nil }
func (r *recorder) WriteHeader(c int)           { r.code = c }

func TestDOM08_People(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	r, _ := c.do("GET", entrance.GatePath+"start?to="+url.QueryEscape("/deep?x=1&y=ü"), "", atA...)
	if r.StatusCode != 302 || r.Header.Get("Location") != "https://nova.example/gate/s1?to="+url.QueryEscape("/deep?x=1&y=%C3%BC"+markSign+markOf(r)) {
		t.Fatal(r.StatusCode, r.Header)
	}
	if r, _ := c.do("GET", entrance.GatePath+"start", "", replace(atA, "Sec-Fetch-Mode", "cors")...); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
	if r, _ := c.do("POST", entrance.GatePath+"start", "password=right", atA...); r.StatusCode != 405 {
		t.Fatal(r.StatusCode)
	}
	// Looking ahead does not use up the pass, nor does another site get it.
	in := entrance.GatePath + "in?pass=" + passA
	if r, _ := c.do("HEAD", in, "", atA...); r.StatusCode != 405 {
		t.Fatal(r.StatusCode)
	}
	if r, _ := c.do("GET", in, "", replace(atA, "Sec-Fetch-Dest", "image")...); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
	if r, _ := c.do("GET", in, "", atB...); r.StatusCode != 401 || f.enters.Load() != 0 {
		t.Fatal(r.StatusCode)
	}
	r, _ = c.do("GET", in, "", with(atA, beganA)...)
	if r.StatusCode != 303 || r.Header.Get("Referrer-Policy") != "no-referrer" || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(r.StatusCode, r.Header)
	}
	ck := slices.DeleteFunc(r.Cookies(), func(c *http.Cookie) bool { return c.Name == markCookie && c.MaxAge < 0 })
	if len(r.Cookies()) != 2 || len(ck) != 1 || ck[0].Name != "__Host-nova-gate" || !ck[0].Secure || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteLaxMode || ck[0].Path != "/" || ck[0].Domain != "" || ck[0].Value != tokenA {
		t.Fatal(r.Header["Set-Cookie"])
	}
	next := r.Header.Get("Location")
	r, body := c.do("GET", next, "", atA...)
	if r.StatusCode != 401 || !strings.Contains(body, "cookies") {
		t.Fatal("a browser without cookies would go in circles", r.StatusCode)
	}
	if r, _ = c.do("GET", next, "", with(atA, cookieA)...); r.StatusCode != 303 || r.Header.Get("Location") != "/deep?x=1&y=2" {
		t.Fatal(r.StatusCode, r.Header)
	}
	if r, _ = c.do("GET", in, "", atA...); r.StatusCode != 401 || r.Header.Get("Set-Cookie") != "" {
		t.Fatal("a pass worked twice")
	}
	// Leaving needs the own form and counts at once.
	ask := with(atA, with(askedGet, cookieA)...)
	c.check(200, ask...)
	if r, _ = c.do("GET", entrance.GatePath+"out", "", with(atA, cookieA)...); r.StatusCode != 200 || r.Header.Get("Set-Cookie") != "" {
		t.Fatal(r.StatusCode)
	}
	if r, _ = c.do("POST", entrance.GatePath+"out", "", with(atA, cookieA, "Origin: https://evil.example", "Sec-Fetch-Site: cross-site")...); r.StatusCode != 403 {
		t.Fatal(r.StatusCode)
	}
	c.check(200, ask...)
	r, _ = c.do("POST", entrance.GatePath+"out", "", with(atA, cookieA, "Origin: https://a.example")...)
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatal(r.StatusCode, r.Header)
	}
	c.check(401, ask...)
}

func markOf(r *http.Response) string {
	for _, c := range r.Cookies() {
		if c.Name == markCookie {
			return c.Value
		}
	}
	return "none"
}

// Somebody sends a person the address with a pass of their own, so that the
// person works under a foreign account.
func TestDOM08_ForeignPass(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	const theirs = "mallorymallorymallorymallory"
	in := entrance.GatePath + "in?pass="
	ends := func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.good["s1 "+theirs] == "" }
	give := func(to string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.passes[passA] = Entered{Token: theirs, To: to}
	}
	lured := "/x" + markSign + "MALLORYMALLORYMALLORYMALLO"
	for name, x := range map[string]struct {
		to, cookie, location string
		status               int
	}{
		"never began":       {lured, "", "", 401},
		"began by itself":   {lured, markCookie + "=" + markA, "", 401},
		"is signed in":      {lured, entrance.GateCookie + "=" + tokenA, "/x", 303},
		"empty mark":        {"/x" + markSign, markCookie + "=", "", 401},
		"link of NOVA":      {"/x", "", "/.nova-gate/start?to=%2Fx", 303},
		"no mark, own mark": {"/x", markCookie + "=" + markA, "", 401},
	} {
		give(x.to)
		r, _ := c.do("GET", in+passA, "", with(atA, "Cookie: "+x.cookie)...)
		if r.StatusCode != x.status || r.Header.Get("Location") != x.location || len(r.Cookies()) != 0 || !ends() {
			t.Errorf("%s: %d %v", name, r.StatusCode, r.Header)
		}
	}
	// A second tab keeps the mark of the first, and nobody chooses it from outside.
	r, _ := c.do("GET", entrance.GatePath+"start?to="+url.QueryEscape("/x"+markSign+"MALLORYMALLORYMALLORYMALLO"), "", with(atA, beganA)...)
	if r.Header.Get("Location") != "https://nova.example/gate/s1?to="+url.QueryEscape("/x"+markSign+markA) {
		t.Fatal(r.Header)
	}
	// The mark belongs to one name, so the way begins at the main one.
	r, _ = c.do("GET", entrance.GatePath+"start?to=%2Fx", "", with(atA, "Host: www.a.example")...)
	if r.Header.Get("Location") != "https://a.example/.nova-gate/start?to=%2Fx" {
		t.Fatal(r.Header)
	}
}

func TestDOM08_Password(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	start := entrance.GatePath + "start?to=%2Fdeep"
	r, body := c.do("GET", start, "", atB...)
	if r.StatusCode != 200 || strings.Contains(strings.ToLower(strings.ReplaceAll(body, entrance.GatePath, "")), "nova") || strings.Contains(body, "b.example") || strings.Contains(body, "<script") {
		t.Fatal(r.StatusCode, body)
	}
	if !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'none'") || r.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatal(r.Header)
	}
	if !strings.Contains(body, "<style>"+style+"</style>") {
		t.Fatal("the template changed the style, so its digest in the policy is wrong")
	}
	for name, l := range map[string][]string{
		"foreign origin": with(replace(formAtB, "Origin", "https://evil.example")),
		"null origin":    replace(formAtB, "Origin", "null"),
		"no encryption":  replace(formAtB, "Origin", "http://b.example"),
		"same site":      replace(formAtB, "Sec-Fetch-Site", "same-site"),
		"says nothing":   with(atB, "Content-Type: application/x-www-form-urlencoded"),
		"two origins":    with(formAtB, "Origin: https://b.example"),
	} {
		if r, _ := c.do("POST", start, "password=right", l...); r.StatusCode != 403 || r.Header.Get("Set-Cookie") != "" {
			t.Error(name, r.StatusCode)
		}
	}
	if f.enters.Load() != 0 {
		t.Fatal("a foreign form reached Core")
	}
	for body, want := range map[string]int{"password=wrong": 401, "password=": 401, "": 401, "password=many": 429, "password=" + strings.Repeat("x", 2000): 401, "password=" + strings.Repeat("x", 20_000): 400} {
		r, text := c.do("POST", start, body, formAtB...)
		if r.StatusCode != want || r.Header.Get("Set-Cookie") != "" || strings.Contains(text, "secret words") || !strings.Contains(text, `role="alert"`) {
			t.Errorf("%.20s: %d", body, r.StatusCode)
		}
	}
	r, _ = c.do("POST", start, "password=right", formAtB...)
	if r.StatusCode != 303 || r.Header.Get("Location") != entrance.GatePath+"ready?to=%2Fdeep" || len(r.Cookies()) != 1 || r.Cookies()[0].Value != tokenB {
		t.Fatal(r.StatusCode, r.Header)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last.Address != "192.0.2.7" {
		t.Fatal(f.last)
	}
}

func TestDOM08_NotSentElsewhere(t *testing.T) {
	c := open(t, newFake(t))
	for _, to := range []string{"//evil.example", "https://evil.example", `/\evil.example`, `\/evil.example`, "/\t/evil.example", "/\n/evil.example", "javascript:alert(1)",
		"evil.example", "", "/a\r\nSet-Cookie: x=1", "/a\x00", "/.nova-gate/out", " //evil.example", "/\x7f", "/\xff", "/" + strings.Repeat("a", 5000), "///evil.example"} {
		r, _ := c.do("GET", entrance.GatePath+"start?to="+url.QueryEscape(to), "", atA...)
		if l := r.Header.Get("Location"); r.StatusCode != 302 || l != "https://nova.example/gate/s1?to="+url.QueryEscape("/"+markSign+markOf(r)) {
			t.Errorf("%q leads to %q", to, l)
		}
		r, _ = c.do("GET", entrance.GatePath+"ready?to="+url.QueryEscape(to), "", with(atA, cookieA)...)
		if l := r.Header.Get("Location"); r.StatusCode != 303 || l != "/" {
			t.Errorf("%q leads to %q", to, l)
		}
	}
}

func FuzzOnSite(f *testing.F) {
	for _, s := range []string{"/", "//x", "/a?b=c#d", "/ü", `/\x`, "/%2f%2fx", "/a b", "/..//x"} {
		f.Add(s)
	}
	base, _ := url.Parse("https://a.example/.nova-gate/ready")
	f.Fuzz(func(t *testing.T, s string) {
		to := onSite(s)
		if onSite(to) != to {
			t.Fatalf("%q is not stable: %q", to, onSite(to))
		}
		for i := range len(to) {
			if to[i] <= ' ' || to[i] >= 0x7f || to[i] == '\\' {
				t.Fatalf("%q", to)
			}
		}
		if u, err := base.Parse(to); err == nil && (u.Host != "a.example" || u.Scheme != "https") {
			t.Fatalf("%q leads to %s", s, u)
		}
	})
}

func FuzzFields(f *testing.F) {
	f.Add("s1", "a.example", "GET", "/", "192.0.2.1", entrance.GateCookie+"="+tokenB, "")
	f.Add("s2", "b.example:1:2", "", "//", "::1%x", ";;=;__Host-nova-gate", "x")
	g := New(Options{Core: func(context.Context) (net.Conn, error) { return nil, net.ErrClosed }, Log: slog.New(slog.DiscardHandler)})
	g.set(Sites{Sites: []Site{{ID: "s1", Names: []string{"a.example"}, Kind: "people", Home: "https://n.example"}}})
	f.Fuzz(func(t *testing.T, site, host, method, uri, address, cookies, token string) {
		for _, p := range []string{CheckPath, entrance.GatePath + "start", entrance.GatePath + "ready", entrance.GatePath + "in"} {
			r := &http.Request{Method: "GET", Host: host, URL: &url.URL{Path: p, RawQuery: "to=" + url.QueryEscape(uri) + "&pass=" + url.QueryEscape(token)}, Header: http.Header{FieldSite: {site}, FieldMethod: {method}, FieldURI: {uri},
				FieldAddress: {address}, "Cookie": {cookies}, "Accept": {"text/html"}}}
			if token != "" {
				r.Header[FieldToken] = []string{token}
			}
			w := &recorder{h: http.Header{}}
			g.ServeHTTP(w, r)
			if p == CheckPath && w.code == 200 || strings.Contains(w.h.Get("Set-Cookie"), entrance.GateCookie) {
				t.Fatal("passed without Core")
			}
			for _, v := range w.h {
				if strings.ContainsAny(v[0], "\r\n\x00") {
					t.Fatalf("%q", v)
				}
			}
		}
	})
}

// The whole way over the socket, as the web server sees it.
func TestDOM08_T08_UnderThreeMilliseconds(t *testing.T) {
	c := open(t, newFake(t))
	ask := with(atA, with(askedGet, cookieA)...)
	c.check(200, ask...)
	measure := func(what string, limit time.Duration, before func()) {
		var took []time.Duration
		for range 400 {
			before()
			begun := time.Now()
			c.check(200, ask...)
			took = append(took, time.Since(begun))
		}
		slices.Sort(took)
		t.Logf("%s: median %v, 95 of 100 below %v", what, took[200], took[380])
		if took[380] > limit*slack {
			t.Errorf("%s: %v", what, took[380])
		}
	}
	measure("known", 3*time.Millisecond, func() {})
	// One request in five seconds of a visitor. The limit holds here as well on
	// a quiet computer; on a shared one it may take longer.
	measure("with a question to Core", 15*time.Millisecond, c.g.known.forget)
}

func BenchmarkCheck(b *testing.B) {
	g := New(Options{Core: rpc.Unix("/nowhere"), Log: slog.New(slog.DiscardHandler)})
	g.set(Sites{Sites: []Site{{ID: "s1", Names: []string{"a.example"}, Kind: "people"}}})
	g.known.good[keyOf("s1", tokenA, false)] = answer{Verdict{Pass: true, Name: "ann"}, time.Now().Add(time.Hour)}
	r := &http.Request{Method: "GET", Host: "a.example", URL: &url.URL{Path: CheckPath}, Header: http.Header{FieldSite: {"s1"}, "Cookie": {"a=b; " + entrance.GateCookie + "=" + tokenA}}}
	b.ReportAllocs()
	for b.Loop() {
		w := recorder{h: http.Header{}}
		g.ServeHTTP(&w, r)
		if w.code != 200 {
			b.Fatal(w.code)
		}
	}
}

func TestKnownStaysSmall(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	k := &c.g.known
	now := time.Now()
	k.mu.Lock()
	for i := range maxGood {
		k.good[key{byte(i), byte(i >> 8), byte(i >> 16), 1}] = answer{Verdict{Pass: true}, now.Add(time.Hour)}
	}
	for i := range maxBad {
		k.bad[key{byte(i), byte(i >> 8), 2}] = now.Add(time.Hour)
	}
	k.mu.Unlock()
	c.check(200, with(atA, cookieA)...)
	c.check(401, with(atA, "Cookie: "+entrance.GateCookie+"="+tokenB)...)
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.good) > maxGood || len(k.bad) > maxBad {
		t.Fatal(len(k.good), len(k.bad))
	}
}
