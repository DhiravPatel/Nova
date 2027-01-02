package prv

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	helperprv "github.com/nova-desktop/nova/internal/helper/prv"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
	workerprv "github.com/nova-desktop/nova/internal/worker/prv"
)

type bench struct {
	*coretest.Kit
	t    *testing.T
	m    *Module
	host string // of the gate as the desktop on localhost sees it
}

func start(t *testing.T) *bench {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gate := l.Addr().(*net.TCPAddr).Port
	t.Setenv("NOVA_PREVIEW_PORT", strconv.Itoa(gate))
	b := &bench{t: t, host: "127.0.0.1:" + strconv.Itoa(gate)}
	b.Kit = coretest.New(t, func(k *core.Kernel) error { b.m, err = register(k); return err })
	workerprv.Register(b.Worker)
	helperprv.Register(b.Helper)
	dir, err := os.MkdirTemp("/tmp", "np")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "c")
	cl, err := rpc.Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: b.Handler(uint32(os.Getuid()))}
	done := make(chan struct{}, 2)
	go func() { _ = srv.Serve(ctx, cl); done <- struct{}{} }()
	go func() { _ = preview.Serve(ctx, preview.Options{Core: rpc.Unix(p)}, l); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done; os.RemoveAll(dir) })
	return b
}

func (b *bench) try(role, action string, in any) (json.RawMessage, error) {
	b.As(role)
	raw, _ := json.Marshal(in)
	res, err := b.Do(context.Background(), core.Wish{Token: role, Action: action, Input: raw,
		Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "localhost:8443", Origin: "http://localhost:8443", Agent: "test"}})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func (b *bench) do(role, action string, in, out any) {
	b.t.Helper()
	raw, err := b.try(role, action, in)
	if err != nil {
		b.t.Fatalf("%s: %v", action, err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *bench) refused(role, action string, in any, code string) *fault.Fault {
	b.t.Helper()
	_, err := b.try(role, action, in)
	if err == nil || fault.From(err).Code != code {
		b.t.Fatalf("%s: %v, expected %s", action, err, code)
	}
	return fault.From(err)
}

func fine(crossed ...string) []Result {
	var l []Result
	for _, w := range ways {
		l = append(l, Result{Way: w, Crossed: slices.Contains(crossed, w), Detail: "TypeError"})
	}
	return l
}

func (b *bench) prove(role string) {
	b.t.Helper()
	var s struct{ ID, Address string }
	b.do(role, "previews.border.start", struct{}{}, &s)
	var r Border
	b.do(role, "previews.border.report", reportIn{s.ID, fine()}, &r)
	if !r.Passed {
		b.t.Fatalf("%+v", r)
	}
}

// browser keeps cookies as a browser does.
func browser() *http.Client {
	j, _ := cookiejar.New(nil)
	return &http.Client{Jar: loose{j}, Timeout: 30 * time.Second}
}

// loose hands out Secure cookies on the inner address, as browsers do there.
type loose struct{ j http.CookieJar }

func (l loose) SetCookies(u *url.URL, c []*http.Cookie) {
	for _, x := range c {
		x.Secure = false
	}
	l.j.SetCookies(u, c)
}
func (l loose) Cookies(u *url.URL) []*http.Cookie { return l.j.Cookies(u) }

func (b *bench) app(h http.HandlerFunc) (*httptest.Server, int) {
	s := httptest.NewServer(h)
	b.t.Cleanup(s.Close)
	return s, s.Listener.Addr().(*net.TCPAddr).Port
}

func (b *bench) get(c *http.Client, u string, head ...string) (*http.Response, string) {
	b.t.Helper()
	r, _ := http.NewRequest("GET", u, nil)
	for i := 0; i < len(head); i += 2 {
		r.Header.Set(head[i], head[i+1])
	}
	resp, err := c.Do(r)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestPRV02_T01_Open(t *testing.T) {
	b := start(t)
	var seen *http.Request
	_, port := b.app(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		switch r.URL.Path {
		case "/login":
			w.Header().Add("Set-Cookie", "sid=1; Path=/; Domain=127.0.0.1; HttpOnly; SameSite=Strict")
			w.Header().Add("Set-Cookie", "nova_session=stolen; Path=/")
			w.Header().Add("Set-Cookie", " NOVA_preview=x")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Strict-Transport-Security", "max-age=1")
			w.Header().Set("Clear-Site-Data", `"cookies"`)
			w.Header().Set("Service-Worker-Allowed", "/")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		case "/away": // PRV-02-T05
			http.Redirect(w, r, fmt.Sprintf("http://localhost:%d/target?a=1#x", portOf(r)), http.StatusFound)
			return
		case "/outside":
			http.Redirect(w, r, "https://example.org/x", http.StatusFound)
			return
		case "/echo":
			_ = http.NewResponseController(w).EnableFullDuplex()
			_, _ = io.Copy(w, r.Body)
			return
		}
		fmt.Fprintf(w, "hello %s", r.URL.RequestURI())
	})
	b.refused("Developer", "previews.open", openIn{Port: port}, "PRV-BORDER-UNTESTED")
	b.prove("Developer")
	var o Open
	b.do("Developer", "previews.open", openIn{Port: port, Path: "/start?q=%2F"}, &o)
	if o.Where != "window" || o.Name != "local" || !strings.HasPrefix(o.Address, "http://"+b.host+"/.nova-gate/open/") {
		t.Fatalf("%+v", o)
	}
	c := browser()
	resp, body := b.get(c, o.Address)
	if resp.StatusCode != 200 || body != "hello /start?q=%2F" || resp.Request.URL.Path != "/start" {
		t.Fatalf("%d %q %s", resp.StatusCode, body, resp.Request.URL)
	}
	if seen.Host != fmt.Sprintf("localhost:%d", port) || seen.Header.Get("X-Forwarded-Host") != b.host || seen.Header.Get("X-Forwarded-Proto") != "http" || seen.Header.Get("X-Forwarded-For") != "127.0.0.1" || seen.Header.Get("Cookie") != "" {
		t.Fatalf("%s %v", seen.Host, seen.Header)
	}
	if p := resp.Header.Values("Content-Security-Policy"); len(p) != 1 || p[0] != "frame-ancestors 'self' http://localhost:8443" {
		t.Fatal(p)
	}
	// The address works once.
	if resp, _ := b.get(browser(), o.Address); resp.StatusCode != 401 {
		t.Fatal(resp.Status)
	}

	at := "http://" + b.host
	resp, _ = b.get(c, at+"/login")
	if l := resp.Header.Values("Set-Cookie"); len(l) != 1 || l[0] != "sid=1; Path=/; HttpOnly; Secure; SameSite=None; Partitioned" {
		t.Fatal(l)
	}
	if p := resp.Header.Values("Content-Security-Policy"); len(p) != 2 || p[0] != "default-src 'self'" {
		t.Fatal(p)
	}
	for _, n := range []string{"X-Frame-Options", "Strict-Transport-Security", "Clear-Site-Data", "Service-Worker-Allowed"} {
		if resp.Header.Get(n) != "" {
			t.Fatal(n)
		}
	}
	// Cookies of NOVA in any spelling stay outside. (nova_session is a case of
	// its own, below.)
	r, _ := http.NewRequest("GET", at+"/x", nil)
	r.Header.Set("Cookie", `a=1; nova_device=SECRET;NOVA_x=SECRET; __Host-nova_y=SECRET; b="2; nova_z=SECRET"`)
	r.Header.Set("Origin", at)
	r.Header.Set("Referer", at+"/page")
	if resp, err := c.Do(r); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	if ck := strings.Join(seen.Header.Values("Cookie"), "|"); strings.Contains(strings.ToLower(ck), "nova") || strings.Contains(ck, "SECRET") || !strings.Contains(ck, "a=1") || !strings.Contains(ck, "sid=1") {
		t.Fatal(ck)
	}
	if want := fmt.Sprintf("http://localhost:%d", port); seen.Header.Get("Origin") != want || seen.Header.Get("Referer") != want+"/page" {
		t.Fatal(seen.Header)
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if resp, _ := b.get(c, at+"/away"); resp.Header.Get("Location") != "/target?a=1#x" {
		t.Fatal(resp.Header)
	}
	if resp, _ := b.get(c, at+"/outside"); resp.Header.Get("Location") != "https://example.org/x" {
		t.Fatal(resp.Header)
	}
	// Large bodies in both directions.
	const size = 64 << 20
	resp, err := c.Post(at+"/echo", "application/octet-stream", io.LimitReader(zeros{}, size))
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if n != size || err != nil {
		t.Fatal(n, err)
	}
	// PRV-02-T07
	b.refused("Developer", "previews.open", openIn{Port: port, Where: "moon"}, "INVALID")
	b.refused("Developer", "previews.open", openIn{Port: port, Name: "other"}, "INVALID")
	for _, p := range []string{"x", "//evil.example", `/\evil.example`, "/\r\nX: y", "/.nova-gate/ready"} {
		b.refused("Developer", "previews.open", openIn{Port: port, Path: p}, "INVALID")
	}
	for _, p := range []int{0, -1, 65536} {
		b.refused("Developer", "previews.open", openIn{Port: p}, "INVALID")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func portOf(r *http.Request) int {
	_, p, _ := net.SplitHostPort(r.Host)
	n, _ := strconv.Atoi(p)
	return n
}

func (b *bench) opened(role string, port int) (*http.Client, Open) {
	b.t.Helper()
	b.prove(role)
	var o Open
	b.do(role, "previews.open", openIn{Port: port, Replace: true}, &o)
	c := browser()
	if resp, body := b.get(c, o.Address); resp.StatusCode != 200 {
		b.t.Fatal(resp.Status, body)
	}
	return c, o
}

func TestPRV04_GateRefusesWhatIsForeign(t *testing.T) {
	b := start(t)
	hits := 0
	_, port := b.app(func(w http.ResponseWriter, _ *http.Request) { hits++; fmt.Fprint(w, "inner") })
	c, _ := b.opened("Developer", port)
	at := "http://" + b.host + "/"
	before := hits
	for _, h := range [][]string{
		{"Host", "evil.example"}, {"Origin", "http://localhost:8443"}, {"Origin", "null"},
		{"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"}, {"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "no-cors"},
		{"Service-Worker", "script"}, {"Cookie", "nova_session=abc"},
	} {
		r, _ := http.NewRequest("GET", at, nil)
		for i := 0; i < len(h); i += 2 {
			if h[i] == "Host" {
				r.Host = h[i+1]
			} else {
				r.Header.Add(h[i], h[i+1])
			}
		}
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%v: %s", h, resp.Status)
		}
	}
	// The same preview under the name of the desktop.
	r, _ := http.NewRequest("GET", strings.Replace(at, "127.0.0.1", "localhost", 1), nil)
	for _, k := range c.Jar.Cookies(&url.URL{Scheme: "http", Host: b.host, Path: "/"}) {
		r.AddCookie(k)
	}
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 401 {
		t.Error(resp, err)
	}
	// Without a cookie.
	if resp, body := b.get(browser(), at); resp.StatusCode != 401 || !strings.Contains(body, "This preview is closed") {
		t.Error(resp.Status, body)
	}
	if hits != before {
		t.Fatal("a refused request reached the application")
	}
	// A page may be opened from elsewhere.
	if resp, _ := b.get(c, at, "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate"); resp.StatusCode != 200 {
		t.Error(resp.Status)
	}
	// A script cannot fetch the address of another preview.
	if resp, _ := b.get(c, at+".nova-gate/open/abc", "Sec-Fetch-Mode", "cors", "Sec-Fetch-Site", "same-origin"); resp.StatusCode != 403 {
		t.Error(resp.Status)
	}
}

// An answer before the answer (103) must not carry cookies past the filter.
func TestPRV04_EarlyAnswersAreNotPassedOn(t *testing.T) {
	b := start(t)
	_, port := b.app(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "nova_preview=planted; Path=/")
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.WriteHeader(http.StatusEarlyHints)
		fmt.Fprint(w, "after")
	})
	c, _ := b.opened("Developer", port)
	r, _ := http.NewRequest("GET", "http://"+b.host+"/", nil)
	early := 0
	r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{Got1xxResponse: func(int, textproto.MIMEHeader) error { early++; return nil }}))
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if early != 0 || string(body) != "after" || resp.StatusCode != 200 || resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Clear-Site-Data") != "" {
		t.Fatal(early, resp.Status, resp.Header, string(body))
	}
}

func TestPRV02_LiveConnections(t *testing.T) {
	b := start(t)
	_, port := b.app(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			s, err := websocket.Accept(w, r, nil) // checks the origin against its own name
			if err != nil {
				return
			}
			defer s.CloseNow()
			for {
				k, m, err := s.Read(r.Context())
				if err != nil || s.Write(r.Context(), k, m) != nil {
					return
				}
			}
		}
		if r.URL.Path != "/events" {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 100 {
			fmt.Fprintf(w, "data: %d\n\n", i)
			_ = http.NewResponseController(w).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	})
	dial := func(c *http.Client, origin string) (*websocket.Conn, error) {
		h := http.Header{"Origin": {origin}}
		for _, k := range c.Jar.Cookies(&url.URL{Scheme: "http", Host: b.host, Path: "/"}) {
			h.Add("Cookie", k.Name+"="+k.Value)
		}
		s, _, err := websocket.Dial(context.Background(), "ws://"+b.host+"/ws", &websocket.DialOptions{HTTPHeader: h})
		return s, err
	}
	c, _ := b.opened("Developer", port)
	resp, err := c.Get("http://" + b.host + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	begin := time.Now()
	if l, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || l != "data: 0\n" || time.Since(begin) > time.Second {
		t.Fatal(l, err, time.Since(begin))
	}
	if _, err := dial(c, "http://localhost:8443"); err == nil {
		t.Fatal("a foreign page opened a live connection")
	}
	ends := map[string]func(o Open){
		"by hand":      func(o Open) { b.do("Developer", "previews.close", idIn{o.ID}, nil) },
		"right":        func(Open) { b.As("Developer").SetRole("Nobody") },
		"session":      func(Open) { b.As("Developer").SetRole("Developer"); b.As("Developer").SignOut() },
		"other person": nil,
	}
	for _, how := range []string{"other person", "by hand", "right", "session"} {
		if how == "session" {
			b.As("Developer").SetRole("Developer")
		}
		c, o := b.opened("Developer", port)
		s, err := dial(c, "http://"+b.host)
		if err != nil {
			t.Fatal(how, err)
		}
		if err := s.Write(context.Background(), websocket.MessageText, []byte("hi")); err != nil {
			t.Fatal(err)
		}
		if _, m, err := s.Read(context.Background()); err != nil || string(m) != "hi" {
			t.Fatal(string(m), err)
		}
		if how == "other person" {
			b.do("Owner", "previews.close", idIn{o.ID}, nil)
			time.Sleep(1200 * time.Millisecond)
			if err := s.Write(context.Background(), websocket.MessageText, []byte("hi")); err != nil {
				t.Fatal("somebody else closed it")
			}
			_, _, _ = s.Read(context.Background())
			s.CloseNow()
			continue
		}
		ends[how](o)
		begin := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, err = s.Read(ctx)
		cancel()
		if took := time.Since(begin); err == nil || took > 4*time.Second {
			t.Fatalf("%s: the live connection stayed for %v", how, took)
		} else {
			t.Logf("%s: cut after %v", how, took)
		}
		if resp, _ := b.get(c, "http://"+b.host+"/"); resp.StatusCode != 401 {
			t.Fatal(how, resp.Status)
		}
	}
}

func TestPRV02_T02_NothingAnswers(t *testing.T) {
	b := start(t)
	s, port := b.app(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "first") })
	b.prove("Developer")
	s.Close()
	var o Open
	b.do("Developer", "previews.open", openIn{Port: port}, &o)
	if !o.Silent {
		t.Fatalf("%+v", o)
	}
	c := browser()
	resp, body := b.get(c, o.Address, "Sec-Fetch-Dest", "iframe", "Sec-Fetch-Mode", "navigate")
	if resp.StatusCode != 502 || !strings.Contains(body, fmt.Sprintf("Nothing answers on port %d yet", port)) || !strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatal(resp.Status, body)
	}
	// It starts, and the same page works without a new address.
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Skip("the port was taken by somebody else")
	}
	n := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "second") })}
	go func() { _ = n.Serve(l) }()
	defer n.Close()
	for end := time.Now().Add(8 * time.Second); body != "second"; time.Sleep(200 * time.Millisecond) {
		if _, body = b.get(c, "http://"+b.host+"/"); time.Now().After(end) {
			t.Fatal(body)
		}
	}
}

func TestPRV02_T03_T04_NameAndLanguage(t *testing.T) {
	b := start(t)
	_, port := b.app(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		fmt.Fprint(w, `Blocked request. This host ("127.0.0.1") is not allowed.`)
	})
	b.prove("Developer")
	var o Open
	b.do("Developer", "previews.open", openIn{Port: port, Name: "outside"}, &o)
	c := browser()
	if _, body := b.get(c, o.Address); !strings.Contains(body, "This development server accepts only certain names") || !strings.Contains(body, "allowedHosts: [&#39;127.0.0.1&#39;]") || !strings.Contains(body, "vite.config") {
		t.Fatal(body)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("J\x00\x00\x00\x0a8.0.36<script>\n\n"))
			time.Sleep(50 * time.Millisecond)
			c.Close()
		}
	}()
	b.do("Developer", "previews.open", openIn{Port: l.Addr().(*net.TCPAddr).Port, Replace: true}, &o)
	resp, body := b.get(browser(), o.Address)
	if resp.StatusCode != 502 || !strings.Contains(body, "This port is not a web page") || strings.Contains(body, "8.0.36") {
		t.Fatal(resp.Status, body)
	}
}

// Core decides from what listens. Here the list is invented.
func TestPRV_R3_WhoMayPreviewWhat(t *testing.T) {
	b := start(t)
	me := uint32(os.Getuid())
	e := func(uid uint32, prog, kind, unit string, addr ...string) ports.Entry {
		return ports.Entry{Port: 4000, UID: uid, Program: prog, Certain: prog != "", Unit: procs.Unit{ID: unit, Kind: kind, Name: unit}, Addresses: addr}
	}
	c, err := b.ForPerson(context.Background(), "Developer", "x", "PRV-02")
	if _, terr := b.try("Developer", "previews.list", struct{}{}); terr != nil {
		t.Fatal(terr)
	}
	if err != nil {
		c, err = b.ForPerson(context.Background(), "Developer", "x", "PRV-02")
	}
	if err != nil {
		t.Fatal(err)
	}
	b.As("Administrator")
	admin, err := b.ForPerson(context.Background(), "Administrator", "x", "PRV-02")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		who  *core.Ctx
		e    ports.Entry
		want string
	}{
		{c, e(me, "node", "session", "s", "127.0.0.1"), ""},
		{c, e(me+1, "node", "session", "s", "127.0.0.1"), "foreign"},
		{admin, e(me+1, "node", "session", "s", "127.0.0.1"), ""},
		{c, e(0, "docker-proxy", "service", "docker.service", "0.0.0.0"), "foreign"},
		{admin, e(0, "containerd", "service", "containerd.service", "127.0.0.1"), "engine"},
		{admin, ports.Entry{Port: 4000, Unit: procs.Unit{Kind: "service"}, Maybe: []string{"dockerd", "x"}, Addresses: []string{"0.0.0.0"}}, "engine"},
		{admin, e(990, "nova", "nova", "nova", "127.0.0.1"), "nova"},
		{admin, e(105, "postgres", "service", "postgresql.service", "127.0.0.1"), "database"},
		{c, e(me, "node", "session", "s", "192.168.1.4"), "outer"},
		{c, e(me, "node", "session", "s", "169.254.169.254"), "outer"},
	} {
		if got := b.m.closed(x.who, me, x.e); got != x.want {
			t.Errorf("%s of %d: %q, expected %q", x.e.Program, x.e.UID, got, x.want)
		}
	}
	for _, p := range []int{8443, b.m.gate} {
		b.prove("Owner")
		b.refused("Owner", "previews.open", openIn{Port: p}, "PRV-NOVA")
	}
	b.refused("Owner", "previews.open", openIn{Port: 2375}, "PRV-ENGINE")
}

func TestPRV02_OneAtATime(t *testing.T) {
	b := start(t)
	_, one := b.app(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "one") })
	_, two := b.app(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "two") })
	c, _ := b.opened("Developer", one)
	if f := b.refused("Developer", "previews.open", openIn{Port: two}, "PRV-ONE-AT-A-TIME"); f.Data["port"] != one {
		t.Fatal(f.Data)
	}
	var o Open
	// The same port in a tab as well is no conflict.
	b.do("Developer", "previews.open", openIn{Port: one, Where: "tab"}, &o)
	b.do("Developer", "previews.open", openIn{Port: two, Replace: true}, &o)
	cleared := ""
	c.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if v := r.Response.Header.Get("Clear-Site-Data"); v != "" {
			cleared = v
		}
		return nil
	}
	if _, body := b.get(c, o.Address); body != "two" || cleared != `"cache", "cookies", "storage"` {
		t.Fatal(body, cleared)
	}
	cleared = ""
	b.do("Developer", "previews.open", openIn{Port: two}, &o)
	if _, body := b.get(c, o.Address); body != "two" || cleared != "" {
		t.Fatal(body, cleared) // the same application keeps its storage
	}
	var l []Open
	if b.do("Developer", "previews.list", struct{}{}, &l); len(l) != 2 || l[0].Port != two {
		t.Fatalf("%+v", l)
	}
}

func TestPRV02_GrantIsBound(t *testing.T) {
	b := start(t)
	_, port := b.app(func(http.ResponseWriter, *http.Request) {})
	b.prove("Developer")
	now := time.Now()
	b.m.now = func() time.Time { return now }
	var o Open
	b.do("Developer", "previews.open", openIn{Port: port}, &o)
	grant := o.Address[strings.LastIndex(o.Address, "/")+1:]
	ctx := context.Background()
	if _, err := b.m.redeem(ctx, preview.RedeemIn{Grant: grant, Host: strings.Replace(b.host, "127.0.0.1", "localhost", 1)}); err == nil {
		t.Fatal("the name of the desktop was accepted")
	}
	if _, err := b.m.redeem(ctx, preview.RedeemIn{Grant: grant, Host: b.host}); err == nil {
		t.Fatal("a second try was accepted")
	}
	b.do("Developer", "previews.open", openIn{Port: port}, &o)
	now = now.Add(31 * time.Second)
	if _, err := b.m.redeem(ctx, preview.RedeemIn{Grant: o.Address[strings.LastIndex(o.Address, "/")+1:], Host: b.host}); err == nil {
		t.Fatal("an old address was accepted")
	}
	// No answer for a browser.
	if _, err := b.try("Owner", preview.OpRedeem, struct{}{}); fault.From(err).Code != "NOT-FOUND" {
		t.Fatal(err)
	}
}

func TestPRV04_BorderTest(t *testing.T) {
	b := start(t)
	_, port := b.app(func(http.ResponseWriter, *http.Request) {})
	var s struct{ ID, Address, Canary string }
	b.do("Owner", "previews.border.start", struct{}{}, &s)
	resp, body := b.get(browser(), s.Address, "Cookie", "nova_session=abc")
	if resp.StatusCode != 200 || !strings.Contains(body, s.Canary) || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors http://localhost:8443") {
		t.Fatal(resp.Status, body)
	}
	b.refused("Owner", "previews.border.report", reportIn{s.ID, fine()[1:]}, "PRV-TEST-INCOMPLETE")
	// PRV-04-T02: the server saw NOVA's cookie, whatever the page says.
	b.do("Owner", "previews.border.start", struct{}{}, &s)
	b.get(browser(), s.Address, "Cookie", "__Host-nova_session=abc")
	var r Border
	b.do("Owner", "previews.border.report", reportIn{s.ID, fine()}, &r)
	if r.Passed || !r.Results[0].Crossed {
		t.Fatalf("%+v", r)
	}
	if f := b.refused("Developer", "previews.open", openIn{Port: port}, "PRV-04-E1"); f.Message != "A preview could reach NOVA in this setup." {
		t.Fatal(f)
	}
	// Only a good test of the Owner opens it again.
	b.prove("Developer")
	b.refused("Developer", "previews.open", openIn{Port: port}, "PRV-04-E1")
	b.prove("Owner")
	var o Open
	b.do("Developer", "previews.open", openIn{Port: port}, &o)
	// A failure in another person's browser counts for that person alone.
	b.do("Developer", "previews.border.start", struct{}{}, &s)
	b.do("Developer", "previews.border.touch", map[string]string{"canary": s.Canary}, nil)
	b.do("Developer", "previews.border.report", reportIn{s.ID, fine()}, &r)
	if r.Passed {
		t.Fatal("a wish of the page arrived and nobody noticed")
	}
	b.refused("Developer", "previews.open", openIn{Port: port}, "PRV-BORDER-UNTESTED")
	b.do("Owner", "previews.open", openIn{Port: port}, &o)

	// PRV-04-T03, T05, T06, T07, T09
	owner := b.As("Owner").Confirmed()
	owner.Refused("previews.separation.set", switchIn{"wildcard-name", true}, "previews", "PRV-04-E2")
	owner.Confirmed().Refused("previews.separation.set", switchIn{"moon", true}, "previews", "INVALID")
	b.As("Administrator").Confirmed().Refused("previews.separation.set", switchIn{"local-ports", false}, "previews", "NO-PERMISSION")
	owner.Confirmed().Refused("previews.separation.set", switchIn{"local-ports", false}, "", "CONFIRM")
	owner.Confirmed().Do("previews.separation.set", switchIn{"local-ports", false}, "previews", nil)
	b.refused("Owner", "previews.open", openIn{Port: port}, "PRV-OFF")
	b.m.off = nil
	if err := b.m.loadOff(context.Background()); err != nil || b.m.off == nil {
		t.Fatal("forgotten after a restart", err)
	}
	owner.Confirmed().Do("previews.separation.set", switchIn{"local-ports", true}, "previews", nil)
	b.do("Owner", "previews.open", openIn{Port: port}, &o)
}

func TestPRV01_List(t *testing.T) {
	b := start(t)
	_, port := b.app(func(http.ResponseWriter, *http.Request) {})
	var l listOut
	b.do("Developer", "ports.list", listIn{}, &l)
	i := slices.IndexFunc(l.Ports, func(p Port) bool { return p.Port == port })
	if i < 0 || !l.Ports[i].Own || l.Ports[i].Closed != "" || l.Ports[i].New || l.Ports[i].Reach != "inside" || l.Gate != b.m.gate {
		t.Fatalf("%+v", l)
	}
	b.refused("Developer", "ports.list", listIn{Show: "x"}, "INVALID") // PRV-01-T05
	b.refused("Developer", "ports.list", listIn{Sort: "x"}, "INVALID")
	b.refused("Viewer", "ports.list", listIn{}, "NO-PERMISSION") // PRV-01-T06
	// PRV-01-T07: a new door is seen by itself and marked.
	st := b.As("Developer").Stream("ports.watch", listIn{})
	if _, err := st.Recv(); err != nil {
		t.Fatal(err)
	}
	_, port = b.app(func(http.ResponseWriter, *http.Request) {})
	begin := time.Now()
	for {
		f, err := st.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var l listOut
		_ = json.Unmarshal(f.Message, &l)
		if i := slices.IndexFunc(l.Ports, func(p Port) bool { return p.Port == port }); i >= 0 {
			if !l.Ports[i].New {
				t.Fatal("not marked as new")
			}
			break
		}
	}
	t.Logf("seen after %v", time.Since(begin))
	ev, _, err := b.Events.Since(context.Background(), 0, 100)
	if err != nil || !slices.ContainsFunc(ev, func(e core.Event) bool { return e.Name == "port.opened" && e.Object.ID == strconv.Itoa(port) }) {
		t.Fatalf("%+v %v", ev, err)
	}
}

// PRV-01-T02: the name of another person's program needs the right.
func TestPRV01_T02_HiddenName(t *testing.T) {
	b := start(t)
	b.As("Developer")
	b.As("Administrator")
	e := ports.Entry{Port: 4000, UID: 4711, Account: "sam", Program: "secret-project", Line: "secret-project --x", Certain: true, ID: 9, Unit: procs.Unit{ID: "session:4711", Kind: "session"}, Addresses: []string{"127.0.0.1"}}
	for who, hidden := range map[string]bool{"Developer": true, "Administrator": false} {
		c, err := b.ForPerson(context.Background(), who, "x", "PRV-01")
		if err != nil {
			t.Fatal(err)
		}
		p := b.m.view(c, 1, e)
		raw, _ := json.Marshal(p)
		if p.Hidden != hidden || strings.Contains(string(raw), "secret") == hidden || strings.Contains(string(raw), "sam") == hidden {
			t.Errorf("%s: %s", who, raw)
		}
	}
}

func TestPRV02_T08_Speed(t *testing.T) {
	b := start(t)
	s, port := b.app(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "x") })
	c, _ := b.opened("Developer", port)
	took := func(u string) time.Duration {
		var l []time.Duration
		for range 300 {
			at := time.Now()
			b.get(c, u)
			l = append(l, time.Since(at))
		}
		slices.Sort(l)
		return l[len(l)*95/100]
	}
	through, direct := took("http://"+b.host+"/"), took(s.URL)
	t.Logf("95 of 100: %v through the gate, %v without", through, direct)
	if through-direct > 5*time.Millisecond {
		t.Errorf("the gate adds %v", through-direct)
	}
}
