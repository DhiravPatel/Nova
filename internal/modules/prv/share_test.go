package prv

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
)

const outside = "preview.example.com"

// bureau stands for the sign-in: it knows ended sessions and counts guesses.
type bureau struct {
	ended   map[string]bool
	guesses int
}

func (b *bureau) Live(_ context.Context, s string) bool { return !b.ended[s] }
func (b *bureau) Digest(_ context.Context, p string) (string, error) {
	return "digest of " + digest(p), nil
}
func (b *bureau) Guess(_ context.Context, what string, ip netip.Addr, stored, p string) (bool, int, error) {
	if !strings.HasPrefix(what, "share:") || !ip.IsValid() {
		return false, 0, errors.New("asked wrongly")
	}
	if b.guesses++; b.guesses > 5 {
		return false, b.guesses, fault.New(429, "SLOW", "Too many wrong passwords.", "Wait.")
	}
	return stored == "digest of "+digest(p), b.guesses, nil
}

// book stands for the app for addresses.
type book struct {
	good   bool
	open   []string
	closed []string
}

func (b *book) OwnNames(_ context.Context, l []string) ([]string, error) {
	if strings.ContainsAny(l[0], " /:@'\n") {
		return nil, fault.Invalid("names", "This is no name.")
	}
	return l, nil
}
func (b *book) OwnOpen(_ *core.Ctx, l []string, port int) (string, error) {
	if port != 443 {
		return "", errors.New("another port")
	}
	b.open = append(b.open, l[0])
	return "own-" + l[0], nil
}
func (b *book) OwnSee(_ context.Context, id string) (dom.Own, bool) {
	return dom.Own{ID: id, State: "on", Good: b.good, Port: 443}, true
}
func (b *book) OwnClose(_ *core.Ctx, id string) error { b.closed = append(b.closed, id); return nil }

// nova stands for NOVA's own names.
type nova struct{ l atomic.Pointer[[]string] }

func (w *nova) OwnHosts() []string { return *w.l.Load() }

type shareBench struct {
	nova *nova
	*coretest.Kit
	t     *testing.T
	m     *Module
	now   atomic.Int64 // added to the real time
	doors atomic.Pointer[[]ports.Entry]
	desk  *bureau
	book  *book
	gate  string
}

// inside is a program that listens only on this server.
func inside(port int, program string, inode uint64) ports.Entry {
	e := door(port, program, "server")
	e.Addresses, e.UID, e.Inodes = []string{"127.0.0.1"}, 1000, []uint64{inode}
	return e
}

func (b *shareBench) set(l ...ports.Entry) { b.doors.Store(&l) }
func (b *shareBench) after(d time.Duration) {
	b.now.Add(int64(d))
	b.m.sweepShares(context.Background())
}

func sharingIn(t *testing.T, dir string) *shareBench {
	t.Helper()
	b := &shareBench{t: t, desk: &bureau{ended: map[string]bool{}}, book: &book{good: true}}
	b.nova = &nova{}
	b.nova.l.Store(&[]string{})
	b.set()
	b.Kit = coretest.NewIn(t, dir, func(k *core.Kernel) (err error) {
		k.Provide("iam", b.desk)
		k.Provide("dom", b.book)
		k.Provide("ins", b.nova)
		if b.m, err = register(k); err != nil {
			return err
		}
		b.m.now = func() time.Time { return time.Now().Add(time.Duration(b.now.Load())) }
		b.m.table = func() ([]ports.Listener, error) {
			var l []ports.Listener
			for _, e := range *b.doors.Load() {
				l = append(l, ports.Listener{Address: netip.MustParseAddr("127.0.0.1"), Port: e.Port, UID: e.UID, Inode: e.Inodes[0]})
			}
			return l, nil
		}
		return nil
	})
	ops.Handle(b.Worker, "prv.ports", func(*ops.Call, struct{}) (workerList, error) {
		return workerList{UID: 1000, Entries: *b.doors.Load()}, nil
	})
	ops.Handle(b.Helper, "prv.ports", func(*ops.Call, struct{}) ([]ports.Entry, error) { return nil, nil })
	short, err := os.MkdirTemp("/tmp", "ns")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(short, "c")
	cl, err := rpc.Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b.gate = l.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: b.Handler(uint32(os.Getuid()))}
	done := make(chan struct{}, 2)
	go func() { _ = srv.Serve(ctx, cl); done <- struct{}{} }()
	go func() { _ = preview.ServeShares(ctx, preview.Options{Core: rpc.Unix(p)}, l); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done; os.RemoveAll(short) })
	return b
}

func sharingBench(t *testing.T) *shareBench {
	b := sharingIn(t, t.TempDir())
	b.named()
	return b
}

func (b *shareBench) named() {
	b.t.Helper()
	b.As("Owner").Confirmed().Do("previews.name.set", nameIn{outside}, "previews", nil)
}

func (b *shareBench) share(role string, in shareIn) (out shareOut) {
	b.t.Helper()
	b.As(role).Confirmed().Do("previews.share", in, fmt.Sprint(in.Port), &out)
	return out
}

func (b *shareBench) program(h http.HandlerFunc) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.t.Fatal(err)
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(l) }()
	b.t.Cleanup(func() { s.Close() })
	port := l.Addr().(*net.TCPAddr).Port
	b.set(append(*b.doors.Load(), inside(port, "node", uint64(port)))...)
	return port
}

// visitor is a browser that reaches the gate like the Front Door does.
func (b *shareBench) visitor() *http.Client {
	j, _ := cookiejar.New(nil)
	return &http.Client{Jar: loose{j}, Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", b.gate)
	}}}
}

func (b *shareBench) ask(c *http.Client, method, path, body string, head ...string) (*http.Response, string) {
	b.t.Helper()
	r, _ := http.NewRequest(method, "http://"+outside+path, strings.NewReader(body))
	r.Header.Set(preview.VisitorField, "203.0.113.9")
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(head); i += 2 {
		if r.Header.Set(head[i], head[i+1]); head[i] == "Host" {
			r.Host = head[i+1]
		}
	}
	resp, err := c.Do(r)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	x, _ := io.ReadAll(resp.Body)
	return resp, string(x)
}

func secretOf(l string) string { _, s, _ := strings.Cut(l, "#"); return s }

// follow opens a link as a person does: the page, then the button.
func (b *shareBench) follow(c *http.Client, l, password string) (*http.Response, string) {
	b.t.Helper()
	return b.ask(c, "POST", preview.SharePrefix+"s", url.Values{"token": {secretOf(l)}, "password": {password}}.Encode(), "Origin", "https://"+outside)
}

func (b *shareBench) mine(role string) []Share {
	b.t.Helper()
	var l struct{ Shares []Share }
	b.As(role).Do("previews.shares", struct{}{}, "", &l)
	return l.Shares
}

func TestPRV03_T01_T02_LinkIsOpenedAndEnds(t *testing.T) {
	b := sharingBench(t)
	var seen http.Header
	port := b.program(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", Domain: "example.com"})
		http.SetCookie(w, &http.Cookie{Name: "__Host-nova_share", Value: "planted"})
		fmt.Fprint(w, "inner "+r.URL.Path)
	})
	var got core.Event
	o := b.share("Developer", shareIn{Port: port, Audience: link, Path: "/start"})
	if !regexp.MustCompile(`^https://preview\.example\.com/\.nova-share/s#[A-Za-z0-9_-]{43}$`).MatchString(o.Link) || o.Share.May != "use" || !o.Share.Mine || o.Share.Most != 25 {
		t.Fatalf("%+v %+v", o, got)
	}
	if d := core.ParseTime(o.Share.Until).Sub(core.ParseTime(o.Share.At)); d != 4*time.Hour {
		t.Fatal(d)
	}
	// The page before it neither shows the application nor counts.
	c := b.visitor()
	resp, body := b.ask(c, "GET", preview.SharePrefix+"s", "")
	if resp.StatusCode != 200 || strings.Contains(body, "inner") || !strings.Contains(body, "Open the preview") || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatal(resp.Status, body)
	}
	if b.mine("Developer")[0].Visits != 0 {
		t.Fatal("the page counted as a visit")
	}
	if resp, body = b.follow(c, o.Link, ""); resp.StatusCode != 200 || body != "inner /start" {
		t.Fatal(resp.Status, body)
	}
	if seen.Get("X-Forwarded-For") != "203.0.113.9" || seen.Get("X-Forwarded-Proto") != "https" || seen.Get(preview.VisitorField) != "" {
		t.Fatal(seen)
	}
	// A cookie of the application stays under this name and cannot replace ours.
	for _, k := range resp.Header.Values("Set-Cookie") {
		if strings.Contains(strings.ToLower(k), "domain") || strings.Contains(k, "planted") {
			t.Fatal(k)
		}
	}
	if _, body = b.ask(c, "GET", "/more", ""); body != "inner /more" || strings.Contains(seen.Get("Cookie"), "nova") || !strings.Contains(seen.Get("Cookie"), "sid=1") {
		t.Fatal(body, seen)
	}
	if l := b.mine("Developer"); len(l) != 1 || l[0].Visits != 1 || l[0].Guests != 1 {
		t.Fatalf("%+v", l)
	}
	// Only the digest is stored, and nothing of the secret is said anywhere.
	var n int
	if err := b.DB().QueryRow(`SELECT count(*) FROM prv_share WHERE digest = ?`, digest(secretOf(o.Link))).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// Coming again with the same browser is no other visitor.
	b.follow(c, o.Link, "")
	if l := b.mine("Developer"); l[0].Visits != 1 {
		t.Fatalf("%+v", l)
	}
	b.after(4*time.Hour + time.Second)
	time.Sleep(1100 * time.Millisecond) // the gate asks again after a second
	if resp, _ = b.ask(c, "GET", "/more", ""); resp.StatusCode < 400 {
		t.Fatal(resp.Status)
	}
	if resp, body = b.follow(b.visitor(), o.Link, ""); resp.StatusCode != 410 || !strings.Contains(body, "has ended") {
		t.Fatal(resp.Status, body)
	}
	if l := b.mine("Developer"); l[0].Why != whyTime || l[0].Ended == "" {
		t.Fatalf("%+v", l)
	}
	// No trace a week later.
	b.after(7*24*time.Hour + time.Minute)
	if err := b.DB().QueryRow(`SELECT count(*) FROM prv_share`).Scan(&n); err != nil || n != 0 || len(b.mine("Developer")) != 0 {
		t.Fatal(n, err)
	}
}

func TestPRV03_T03_OnlyLooking(t *testing.T) {
	b := sharingBench(t)
	var hits atomic.Int32
	var seen http.Header
	port := b.program(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seen = r.Header.Clone()
		fmt.Fprint(w, "inner")
	})
	o := b.share("Developer", shareIn{Port: port, Audience: link, May: mayLook})
	c := b.visitor()
	if resp, body := b.follow(c, o.Link, ""); body != "inner" {
		t.Fatal(resp.Status, body)
	}
	before := hits.Load()
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "PROPFIND", "get"} {
		if resp, _ := b.ask(c, m, "/", "a=1", "Origin", "https://"+outside); resp.StatusCode < 400 {
			t.Errorf("%s: %s", m, resp.Status)
		}
	}
	if resp, _ := b.ask(c, "GET", "/", "", "Connection", "Upgrade", "Upgrade", "websocket", "Sec-WebSocket-Version", "13", "Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ=="); resp.StatusCode != 403 {
		t.Error(resp.Status)
	}
	if hits.Load() != before {
		t.Fatal("something reached the application")
	}
	b.ask(c, "GET", "/", "", "X-Http-Method-Override", "DELETE", "X-Method-Override", "PUT", "X-Http-Method", "PATCH")
	for n := range seen {
		if strings.Contains(strings.ToLower(n), "method") {
			t.Fatal(n)
		}
	}
}

func TestPRV03_HostileVisitors(t *testing.T) {
	b := sharingBench(t)
	var hits atomic.Int32
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); fmt.Fprint(w, "inner") })
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	own := b.share("Developer", shareIn{Port: port})
	if own.Link != "" {
		t.Fatal("a link for members")
	}
	form := func(token string) string { return url.Values{"token": {token}}.Encode() }
	good := secretOf(o.Link)
	for what, f := range map[string]func(c *http.Client) *http.Response{
		"no link": func(c *http.Client) *http.Response { r, _ := b.ask(c, "GET", "/", ""); return r },
		"foreign form": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "POST", preview.SharePrefix+"s", form(good), "Origin", "https://evil.example")
			return r
		},
		"form without origin": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "POST", preview.SharePrefix+"s", form(good))
			return r
		},
		"script": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "POST", preview.SharePrefix+"s", form(good), "Origin", "https://"+outside, "Sec-Fetch-Mode", "cors")
			return r
		},
		"other name": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "POST", preview.SharePrefix+"s", form(good), "Origin", "https://nova.example.com", "Host", "nova.example.com")
			return r
		},
		"wrong secret": func(c *http.Client) *http.Response {
			r, _ := b.follow(c, "#"+strings.Repeat("A", 43), "")
			return r
		},
		"empty secret": func(c *http.Client) *http.Response { r, _ := b.follow(c, "#", ""); return r },
		"long form": func(c *http.Client) *http.Response {
			r, _ := b.follow(c, "#"+strings.Repeat("A", 9000), "")
			return r
		},
		"digest": func(c *http.Client) *http.Response { r, _ := b.follow(c, "#"+digest(good)[:43], ""); return r },
		"grant": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "GET", preview.SharePrefix+"m/"+good, "")
			return r
		},
		"enter": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "GET", preview.SharePrefix+"enter/"+good, "")
			return r
		},
		"cookie": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "GET", "/", "", "Cookie", "__Host-nova_share="+good)
			return r
		},
		"cookie of a neighbour": func(c *http.Client) *http.Response {
			r, _ := b.ask(c, "GET", "/", "", "Cookie", "nova_share="+good)
			return r
		},
	} {
		if r := f(b.visitor()); r.StatusCode < 400 {
			t.Errorf("%s: %s", what, r.Status)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("something reached the application")
	}
	// A page of somebody else cannot use what the visitor may do.
	c := b.visitor()
	b.follow(c, o.Link, "")
	before := hits.Load()
	for _, h := range [][]string{{"Origin", "https://evil.example"}, {"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"}, {"Service-Worker", "script"}, {"Host", "nova.example.com"}} {
		if r, _ := b.ask(c, "POST", "/", "a=1", h...); r.StatusCode < 400 {
			t.Errorf("%v: %s", h, r.Status)
		}
	}
	if hits.Load() != before {
		t.Fatal("something reached the application")
	}
}

func TestPRV03_T04_Password(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	d := b.As("Developer").Confirmed()
	sure := fmt.Sprint(port)
	d.Refused("previews.share", shareIn{Port: port, Audience: link, Password: "short"}, sure, "INVALID")
	d.Refused("previews.share", shareIn{Port: port, Audience: link, Password: "password123"}, sure, "INVALID")
	d.Refused("previews.share", shareIn{Port: port, Audience: members, Password: "a long and good one"}, sure, "INVALID")
	o := b.share("Developer", shareIn{Port: port, Audience: link, Password: "a long and good one"})
	c := b.visitor()
	resp, body := b.follow(c, o.Link, "")
	if resp.StatusCode != 401 || !strings.Contains(body, `type="password"`) || strings.Contains(body, "not right") || b.desk.guesses != 0 {
		t.Fatal(resp.Status, body)
	}
	if resp, body = b.follow(c, o.Link, "wrong one"); resp.StatusCode != 401 || !strings.Contains(body, "not right") {
		t.Fatal(resp.Status, body)
	}
	if resp, body = b.follow(c, o.Link, "a long and good one"); body != "inner" {
		t.Fatal(resp.Status, body)
	}
	for range 5 {
		resp, _ = b.follow(b.visitor(), o.Link, "wrong one")
	}
	if resp.StatusCode != 429 {
		t.Fatal(resp.Status)
	}
	if l := b.mine("Developer"); l[0].Visits != 1 || !l[0].Password {
		t.Fatalf("%+v", l)
	}
}

func TestPRV03_T05_Members(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	o := b.share("Developer", shareIn{Port: port})
	viewer := b.As("Viewer")
	var l struct{ Shares []SharedWith }
	viewer.Do("previews.shared", struct{}{}, "", &l)
	if len(l.Shares) != 1 || l.Shares[0].By != "Developer" || l.Shares[0].Port != port {
		t.Fatalf("%+v", l)
	}
	viewer.Refused("previews.share.end", idIn{o.Share.ID}, "", "NO-PERMISSION")
	var a struct{ Address string }
	viewer.Do("previews.share.pass", idIn{o.Share.ID}, "", &a)
	path := strings.TrimPrefix(a.Address, "https://"+outside)
	c := b.visitor()
	if resp, body := b.ask(c, "GET", path, ""); body != "inner" {
		t.Fatal(resp.Status, body)
	}
	if resp, _ := b.ask(b.visitor(), "GET", path, ""); resp.StatusCode != 401 {
		t.Fatal("the address worked twice", resp.Status)
	}
	if s := b.mine("Developer"); len(s[0].Now) != 1 || s[0].Now[0] != "Viewer" || s[0].Guests != 0 {
		t.Fatalf("%+v", s)
	}
	// An address that waited too long.
	viewer.Do("previews.share.pass", idIn{o.Share.ID}, "", &a)
	b.now.Add(int64(membersGrant + time.Second))
	if resp, _ := b.ask(b.visitor(), "GET", strings.TrimPrefix(a.Address, "https://"+outside), ""); resp.StatusCode != 401 {
		t.Fatal(resp.Status)
	}
	// With the session ends the look.
	b.desk.ended["session-Viewer"] = true
	time.Sleep(1100 * time.Millisecond)
	if resp, _ := b.ask(c, "GET", "/", ""); resp.StatusCode < 400 {
		t.Fatal(resp.Status)
	}
	// Nobody opens a link as if it were for members.
	x := b.share("Developer", shareIn{Port: port, Audience: link})
	viewer.Refused("previews.share.pass", idIn{x.Share.ID}, "", preview.CodeShareEnded)
	viewer.Refused("previews.share.pass", idIn{"none"}, "", preview.CodeShareEnded)
}

func TestPRV03_T06_ProgramStopsOrIsReplaced(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	c := b.visitor()
	b.follow(c, o.Link, "")
	b.set()
	time.Sleep(1100 * time.Millisecond)
	resp, body := b.ask(c, "GET", "/", "")
	if resp.StatusCode != 503 || !strings.Contains(body, "not running at the moment") {
		t.Fatal(resp.Status, body)
	}
	if l := b.mine("Developer"); !l[0].Silent {
		t.Fatalf("%+v", l)
	}
	// The same program came back.
	b.set(inside(port, "node", 7))
	time.Sleep(1100 * time.Millisecond)
	if resp, body = b.ask(c, "GET", "/", ""); body != "inner" {
		t.Fatal(resp.Status, body)
	}
	// Another one at the same number is never shown.
	b.set(inside(port, "python3", 8))
	time.Sleep(1100 * time.Millisecond)
	if resp, body = b.ask(c, "GET", "/", ""); resp.StatusCode < 400 || strings.Contains(body, "inner") {
		t.Fatal(resp.Status, body)
	}
	if l := b.mine("Developer"); l[0].Why != whyOther {
		t.Fatalf("%+v", l)
	}
	// Ten minutes without the program are an end.
	b.set(inside(port, "node", 9))
	b.share("Developer", shareIn{Port: port, Audience: link})
	b.set()
	b.after(time.Second)
	b.after(9 * time.Minute)
	if l := b.mine("Developer"); l[0].Ended != "" {
		t.Fatalf("%+v", l)
	}
	b.after(2 * time.Minute)
	if l := b.mine("Developer"); l[0].Why != whyProgram && l[1].Why != whyProgram {
		t.Fatalf("%+v", l)
	}
}

func TestPRV03_T07_Limits(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	d, sure := b.As("Developer").Confirmed(), fmt.Sprint(port)
	for _, n := range []int{-1, 14, 1441} {
		d.Refused("previews.share", shareIn{Port: port, Minutes: n}, sure, "INVALID")
	}
	d.Refused("previews.share", shareIn{Port: port, Audience: "world"}, sure, "INVALID")
	d.Refused("previews.share", shareIn{Port: port, May: "all"}, sure, "INVALID")
	for _, p := range []string{"x", "//evil.example", `/\evil.example`, "/.nova-gate/s", "/.nova-share/s"} {
		d.Refused("previews.share", shareIn{Port: port, Path: p}, sure, "INVALID")
	}
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	first := b.visitor()
	b.follow(first, o.Link, "")
	for range visitorsMost - 1 {
		if resp, _ := b.follow(b.visitor(), o.Link, ""); resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
	}
	resp, body := b.follow(b.visitor(), o.Link, "")
	if resp.StatusCode != 403 || !strings.Contains(body, "as many visitors") {
		t.Fatal(resp.Status, body)
	}
	if l := b.mine("Developer"); l[0].Visits != visitorsMost || l[0].Turned != 1 {
		t.Fatalf("%+v", l)
	}
	if resp, _ := b.follow(first, o.Link, ""); resp.StatusCode != 200 {
		t.Fatal("who is in stays in", resp.Status)
	}
	for range sharesMost - 1 {
		b.share("Developer", shareIn{Port: port, Audience: link})
	}
	b.As("Developer").Confirmed().Refused("previews.share", shareIn{Port: port}, sure, "PRV-SHARES-MANY")
	b.As("Developer").Do("previews.share.end", idIn{o.Share.ID}, "", nil)
	b.share("Developer", shareIn{Port: port})
}

func TestPRV03_T08_Rights(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	sure := fmt.Sprint(port)
	for _, r := range []string{"Viewer", "Operator"} {
		b.As(r).Confirmed().Refused("previews.share", shareIn{Port: port}, sure, "NO-PERMISSION")
	}
	b.As("Admin2").SetRole("Developer")
	b.As("Admin2").Refused("previews.share", shareIn{Port: port}, sure, "IDENTITY")
	for _, e := range []struct {
		port int
		code string
	}{{2375, "PRV-ENGINE"}, {b.m.gate, "PRV-NOVA"}, {5432, "PRV-02-E3"}, {port + 1, "PRV-SHARE-SILENT"}} {
		b.set(inside(port, "node", 1), inside(5432, "postgres", 2))
		b.As("Developer").Confirmed().Refused("previews.share", shareIn{Port: e.port}, fmt.Sprint(e.port), e.code)
	}
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	c := b.visitor()
	b.follow(c, o.Link, "")
	// Extending asks for the port and stays inside the limit.
	d := b.As("Developer").Confirmed()
	d.Refused("previews.share.extend", extendIn{o.Share.ID, port, 100000}, sure, "INVALID")
	d.Confirmed().Refused("previews.share.extend", extendIn{o.Share.ID, port + 1, 60}, fmt.Sprint(port+1), preview.CodeShareEnded)
	var s Share
	d.Confirmed().Do("previews.share.extend", extendIn{o.Share.ID, port, 600}, sure, &s)
	if left := time.Until(core.ParseTime(s.Until)); left < 9*time.Hour {
		t.Fatal(left)
	}
	// Whoever loses the right loses the shares.
	d.SetRole("Viewer")
	time.Sleep(1100 * time.Millisecond)
	if resp, _ := b.ask(c, "GET", "/", ""); resp.StatusCode < 400 {
		t.Fatal(resp.Status)
	}
	if l := b.mine("Owner"); len(l) != 1 || l[0].Why != whyRight || l[0].Mine {
		t.Fatalf("%+v", l)
	}
}

func TestPRV03_T09_Name(t *testing.T) {
	b := sharingIn(t, t.TempDir())
	port := b.program(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") })
	f := b.As("Developer").Confirmed().Refused("previews.share", shareIn{Port: port}, fmt.Sprint(port), "PRV-03-E1")
	if !strings.Contains(f.Next, "test release") {
		t.Fatal(f.Next)
	}
	b.As("Developer").Confirmed().Refused("previews.name.set", nameIn{outside}, "previews", "NO-PERMISSION")
	try := func(name string) error {
		b.As("Owner").Confirmed()
		raw, _ := json.Marshal(nameIn{name})
		_, err := b.Do(context.Background(), core.Wish{Token: "Owner", Action: "previews.name.set", Input: raw, Confirm: core.Confirm{Object: "previews"},
			Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "nova.example.com", Origin: "https://nova.example.com"}})
		return err
	}
	for _, n := range []string{"nova.example.com", "NOVA.example.com", "example.com", "x.nova.example.com", "192.0.2.1", "a b", "a/b", "a\nb"} {
		if err := try(n); err == nil || fault.From(err).Code != "INVALID" {
			t.Errorf("%q: %v", n, err)
		}
	}
	// Somebody in the tunnel must not take the public name of NOVA either.
	b.nova.l.Store(&[]string{"desk.example.net", "203.0.113.5"})
	for _, n := range []string{"desk.example.net", "DESK.example.net", "example.net", "x.desk.example.net"} {
		if err := try(n); err == nil || fault.From(err).Code != "INVALID" {
			t.Errorf("%q: %v", n, err)
		}
	}
	if len(b.book.open) != 0 {
		t.Fatal(b.book.open)
	}
	if err := try(outside); err != nil {
		t.Fatal(err)
	}
	b.book.good = false
	b.As("Developer").Confirmed().Refused("previews.share", shareIn{Port: port}, fmt.Sprint(port), "PRV-03-E1")
	b.book.good = true
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	// NOVA gets a name that does not go together with it: nothing is served.
	b.nova.l.Store(&[]string{outside})
	if resp, _ := b.follow(b.visitor(), o.Link, ""); resp.StatusCode < 400 {
		t.Fatal(resp.Status)
	}
	b.nova.l.Store(&[]string{})
	if resp, _ := b.follow(b.visitor(), o.Link, ""); resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	if err := try("other.example.com"); err != nil || len(b.book.closed) != 1 {
		t.Fatal(err, b.book.closed)
	}
	if resp, _ := b.follow(b.visitor(), o.Link, ""); resp.StatusCode < 400 {
		t.Fatal("the old name still works", resp.Status)
	}
	b.nova.l.Store(&[]string{"other.example.com"})
	if err := try("third.example.com"); err != nil || len(b.book.closed) != 1 {
		t.Fatal("an address of NOVA was closed", err, b.book.closed)
	}
	if err := try(""); err != nil || len(b.book.closed) != 2 || b.m.host() != "" {
		t.Fatal(err, b.book.closed)
	}
}

func TestPRV03_StaysAfterARestart(t *testing.T) {
	dir := t.TempDir()
	var o shareOut
	port := 0
	t.Run("before", func(t *testing.T) {
		b := sharingIn(t, dir)
		b.named()
		port = b.program(func(http.ResponseWriter, *http.Request) {})
		o = b.share("Developer", shareIn{Port: port, Audience: link})
	})
	b := sharingIn(t, dir)
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Skip("the port was taken by somebody else")
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inner") }), ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { s.Close() })
	b.As("Developer")
	b.set(inside(port, "node", 77))
	if resp, body := b.follow(b.visitor(), o.Link, ""); body != "inner" {
		t.Fatal(resp.Status, body)
	}
}

// A live connection is cut when the preview ends.
func TestPRV03_EndCutsConnections(t *testing.T) {
	b := sharingBench(t)
	port := b.program(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	})
	o := b.share("Developer", shareIn{Port: port, Audience: link})
	c := b.visitor()
	b.follow(c, o.Link, "")
	r, _ := http.NewRequest("GET", "http://"+outside+"/live", nil)
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	in := bufio.NewReader(resp.Body)
	if x, _ := in.ReadString('\n'); x != "data: 1\n" {
		t.Fatal(x)
	}
	at := time.Now()
	b.As("Developer").Do("previews.share.end", idIn{o.Share.ID}, "", nil)
	_, _ = io.Copy(io.Discard, in)
	if d := time.Since(at); d > 10*time.Second {
		t.Fatal(d)
	}
}

// The web servers keep some paths for themselves and never pass them on to the
// Front Door. The pages of the gate must not lie there.
func TestPRV03_PathsAreNotKeptByTheWebServer(t *testing.T) {
	for _, p := range []string{entrance.GatePath, entrance.HookPath, entrance.ProofPath} {
		if strings.HasPrefix(preview.SharePrefix, strings.TrimSuffix(p, "/")) {
			t.Errorf("%s lies below %s", preview.SharePrefix, p)
		}
	}
}
