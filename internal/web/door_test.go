package web

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web/ways"
)

// wayCore is a Core that names ways and tells back what it heard of a request.
type wayCore struct {
	t      *testing.T
	dir    string
	sock   string
	stop   func()
	mu     sync.Mutex
	list   []ways.Way
	ears   []chan struct{}
	waits  chan struct{} // closed when the context of a long wish ends
	kinds  []string
	server *Server
}

func newWayCore(t *testing.T) *wayCore {
	dir, err := os.MkdirTemp("/tmp", "nwd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	c := &wayCore{t: t, dir: dir, sock: filepath.Join(dir, "core"), waits: make(chan struct{})}
	c.server = &Server{Core: rpc.Unix(c.sock), Log: slog.New(slog.DiscardHandler), PreviewPort: 8444, UI: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>nova")}}}
	c.start()
	t.Cleanup(func() { c.stop() })
	return c
}

func (c *wayCore) start() {
	_ = os.Remove(c.sock)
	l, err := rpc.Listen(c.sock, 0o600)
	if err != nil {
		c.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		if r.Op == "internal."+ways.Op {
			var in ways.In
			_ = json.Unmarshal(r.Params, &in)
			ear := make(chan struct{}, 1)
			c.mu.Lock()
			c.ears, c.kinds = append(c.ears, ear), append(c.kinds, in.Kind)
			c.mu.Unlock()
			for {
				c.mu.Lock()
				l := ways.List{Ways: slices.Clone(c.list)}
				c.mu.Unlock()
				if err := s.Send(l); err != nil {
					return nil, err
				}
				select {
				case <-ctx.Done():
					return nil, nil
				case <-ear:
				}
			}
		}
		var w core.Wish
		if err := json.Unmarshal(r.Params, &w); err != nil {
			return nil, err
		}
		if w.Action == "long" {
			_ = s.Send(map[string]int{"n": 1})
			<-ctx.Done()
			close(c.waits)
			return nil, nil
		}
		return core.Reply{Data: w.Meta, Session: &core.NewSession{Token: "secret", MaxAge: time.Hour}}, nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	c.stop = sync.OnceFunc(func() { cancel(); <-done })
}

func (c *wayCore) set(l ...ways.Way) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = l
	for _, e := range c.ears {
		select {
		case e <- struct{}{}:
		default:
		}
	}
}

func (c *wayCore) door() (path string) {
	path = filepath.Join(c.dir, "door")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.server.ServeDoor(ctx, path, uint32(os.Getuid())) }()
	c.t.Cleanup(func() { cancel(); <-done })
	return path
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatal("never: " + what)
}

// ask sends a request as the web server does.
func ask(t *testing.T, path, method, uri, host, ip string, fields ...string) (*http.Response, string) {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		return &http.Response{}, err.Error()
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	text := method + " " + uri + " HTTP/1.1\r\nHost: " + host + "\r\nConnection: close\r\n"
	if ip != "" {
		text += "X-Real-IP: " + ip + "\r\n"
	}
	for _, f := range fields {
		text += f + "\r\n"
	}
	if method == "POST" {
		text += "X-Nova: 1\r\nContent-Length: 2\r\n\r\n{}"
	}
	_, _ = io.WriteString(c, text+"\r\n")
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return &http.Response{}, err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r, string(b)
}

func prefixes(l ...string) (out []netip.Prefix) {
	for _, s := range l {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func TestINS06_DoorOpensOnlyWhatCoreNames(t *testing.T) {
	c := newWayCore(t)
	path := c.door()
	const name = "nova.example.com"
	hello := "/api/v1/hello"
	eventually(t, "the door answers", func() bool { r, _ := ask(t, path, "GET", "/", name, "198.51.100.1"); return r.StatusCode == 404 })
	r, body := ask(t, path, "GET", "/", name, "198.51.100.1")
	if strings.Contains(strings.ToLower(body+fmt.Sprint(r.Header)), "nova") {
		t.Errorf("a closed door tells what stands behind it: %q %v", body, r.Header)
	}
	way := ways.Way{ID: "a", Kind: ways.Door, Hosts: []string{name}, Port: 443}
	c.set(way)
	eventually(t, "open", func() bool { r, _ := ask(t, path, "GET", "/", name, "198.51.100.1"); return r.StatusCode == 200 })

	r, body = ask(t, path, "POST", "/api/v1/wish/x", name, "198.51.100.1", "Origin: https://"+name, "Nova-Forwarded-For: 10.1.1.1")
	var got struct{ Data core.Meta }
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(body)
	}
	m := got.Data
	if m.IP.String() != "198.51.100.1" || !m.TLS || !m.Public || m.Origin != "https://"+name || m.Host != name {
		t.Errorf("%+v", m)
	}
	if k := r.Header.Get("Set-Cookie"); !strings.Contains(k, "Secure") || !strings.Contains(k, "HttpOnly") {
		t.Error(k)
	}
	if r.Header.Get("Strict-Transport-Security") == "" || strings.Contains(r.Header.Get("Content-Security-Policy"), "frame-src") {
		t.Errorf("%v", r.Header)
	}
	for what, x := range map[string]struct {
		host, ip string
		fields   []string
		want     int
	}{
		"another name":       {"other.example.com", "198.51.100.1", nil, 404},
		"another port":       {name + ":9443", "198.51.100.1", nil, 404},
		"the local name":     {"localhost", "198.51.100.1", nil, 404},
		"the local number":   {"127.0.0.1:8443", "198.51.100.1", nil, 404},
		"no visitor":         {name, "", nil, 404},
		"a wrong visitor":    {name, "x", nil, 404},
		"two visitors":       {name, "198.51.100.1", []string{"X-Real-IP: 127.0.0.1"}, 404},
		"capitals":           {"NOVA.example.com", "198.51.100.1", nil, 200},
		"a foreign page":     {name, "198.51.100.1", []string{"Origin: https://evil.example"}, 403},
		"without encryption": {name, "198.51.100.1", []string{"Origin: http://" + name}, 403},
	} {
		if r, b := ask(t, path, "GET", hello, x.host, x.ip, x.fields...); r.StatusCode != x.want {
			t.Errorf("%s: %d %s, want %d", what, r.StatusCode, b, x.want)
		}
	}
}

func TestINS08_AllowedAddressesAndServicesInFront(t *testing.T) {
	c := newWayCore(t)
	path := c.door()
	const name = "nova.example.com"
	c.set(ways.Way{ID: "a", Kind: ways.Door, Hosts: []string{name}, Port: 443, Allow: prefixes("198.51.100.0/24", "2001:db8:1::/48"), Proxies: prefixes("203.0.113.0/24")})
	eventually(t, "open", func() bool { r, _ := ask(t, path, "GET", "/", name, "198.51.100.1"); return r.StatusCode == 200 })
	for _, x := range []struct {
		ip, field string
		want      int
	}{
		{"198.51.100.7", "", 200},
		{"2001:db8:1::5", "", 200},
		{"192.0.2.1", "", 404},
		{"192.0.2.1", "198.51.100.7", 404},                       // nobody believes a stranger
		{"203.0.113.9", "198.51.100.7", 200},                     // the service in front
		{"203.0.113.9", "192.0.2.1", 404},                        //
		{"203.0.113.9", "198.51.100.7, 192.0.2.1", 404},          // the first one was invented
		{"203.0.113.9", "192.0.2.1, 198.51.100.7", 200},          //
		{"203.0.113.9", "198.51.100.7, 203.0.113.5", 200},        // two hops of the service
		{"203.0.113.9", "198.51.100.7, rubbish", 404},            // the service itself is no visitor that is allowed
		{"203.0.113.9", "", 404},                                 //
		{"203.0.113.9", "198.51.100.7:5000", 200},                //
		{"203.0.113.9", "[2001:db8:1::9]:443", 200},              //
		{"203.0.113.9", "::ffff:198.51.100.7", 200},              //
		{"203.0.113.9", strings.Repeat("203.0.113.1,", 50), 404}, //
	} {
		r, _ := ask(t, path, "GET", "/", name, x.ip, "Nova-Forwarded-For: "+x.field)
		if r.StatusCode != x.want {
			t.Errorf("%s with %q: %d, want %d", x.ip, x.field, r.StatusCode, x.want)
		}
	}
}

// Closing a way, a shorter list of visitors and the end of the time cut
// connections that are open, and the end of the time does not need Core.
func TestINS06_ClosedWaysAreCut(t *testing.T) {
	way := ways.Way{ID: "a", Kind: ways.Door, Hosts: []string{"nova.example.com"}, Port: 443}
	less := way
	less.Allow = prefixes("192.0.2.0/24")
	short := way
	short.Left = 400
	for what, change := range map[string]func(*wayCore){
		"closed":                func(c *wayCore) { c.set() },
		"fewer visitors":        func(c *wayCore) { c.set(less) },
		"time over, Core away":  func(c *wayCore) { c.set(short); time.Sleep(50 * time.Millisecond); c.stop() },
		"time over, Core there": func(c *wayCore) { c.set(short) },
	} {
		t.Run(what, func(t *testing.T) {
			c := newWayCore(t)
			path := c.door()
			c.set(way)
			eventually(t, "open", func() bool {
				r, _ := ask(t, path, "GET", "/", "nova.example.com", "198.51.100.1")
				return r.StatusCode == 200
			})
			con, err := net.Dial("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer con.Close()
			_, _ = io.WriteString(con, "GET /api/v1/down/long HTTP/1.1\r\nHost: nova.example.com\r\nConnection: close\r\nX-Real-IP: 198.51.100.1\r\n\r\n")
			time.Sleep(100 * time.Millisecond)
			change(c)
			_ = con.SetReadDeadline(time.Now().Add(4 * time.Second))
			if _, err := io.Copy(io.Discard, con); err != nil && strings.Contains(err.Error(), "timeout") {
				t.Error("the connection is still open")
			}
			eventually(t, "closed for new ones", func() bool {
				r, _ := ask(t, path, "GET", "/", "nova.example.com", "198.51.100.1")
				return r.StatusCode == 404
			})
		})
	}
}

// A confirmed way loses its end, and nobody notices.
func TestINS06_ConfirmedWayStays(t *testing.T) {
	var e entries
	w := ways.Way{ID: "a", Hosts: []string{"h"}, Port: 443, Left: 60}
	e.set([]ways.Way{w})
	_, ctx, _ := e.find("h")
	w.Left = 0
	e.set([]ways.Way{w})
	time.Sleep(120 * time.Millisecond)
	if _, _, ok := e.find("h"); !ok || ctx.Err() != nil {
		t.Error("the way was closed")
	}
	w.Left = 30
	e.set([]ways.Way{w})
	eventually(t, "ended", func() bool { _, _, ok := e.find("h"); return !ok && ctx.Err() != nil })
}

func pair(t *testing.T, names ...string) (chain, key string) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
}

func TestINS10_FollowsTheCard(t *testing.T) {
	for what, l := range map[string][]string{"public beside": {"10.1.1.1", "8.8.8.8"}, "public version 6": {"10.1.1.1", "2606:4700::1"}, "only local": {"fe80::1"}, "loopback": {"127.0.0.1"}} {
		var a []netip.Addr
		for _, s := range l {
			a = append(a, netip.MustParseAddr(s))
		}
		if u := usable(a); len(u) > 0 {
			t.Errorf("%s: %v", what, u)
		}
	}
	// A card of this computer that is private. Without one only the rules above
	// can be tested.
	var card string
	var at netip.Addr
	cards, _ := net.Interfaces()
	for _, c := range cards {
		if l := usable(cardAddrs(c.Name)); len(l) > 0 && l[0].Is4() && card == "" {
			card, at = c.Name, l[0]
		}
	}
	if card == "" {
		t.Skip("no private card here")
	}
	real := cardAddrs
	var mu sync.Mutex
	up := false
	cardAddrs = func(n string) []netip.Addr {
		mu.Lock()
		defer mu.Unlock()
		if !up || n != card {
			return nil
		}
		return []netip.Addr{at}
	}
	t.Cleanup(func() { cardAddrs = real })
	free, err := net.Listen("tcp", net.JoinHostPort(at.String(), "0"))
	if err != nil {
		t.Skip(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()

	c := newWayCore(t)
	chain, key := pair(t, "first")
	w := ways.Way{ID: "p", Kind: ways.Private, Hosts: []string{at.String()}, Port: port, Card: card, Chain: chain, Key: key}
	c.set(w)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.server.ServePrivate(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	hc := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	url := fmt.Sprintf("https://%s/", netip.AddrPortFrom(at, uint16(port)))
	get := func() (int, string) {
		r, err := hc.Get(url)
		if err != nil {
			return 0, ""
		}
		defer r.Body.Close()
		return r.StatusCode, r.TLS.PeerCertificates[0].Subject.CommonName
	}
	time.Sleep(300 * time.Millisecond)
	if n, _ := get(); n != 0 {
		t.Error("it answers although the card is down")
	}
	mu.Lock()
	up = true
	mu.Unlock()
	eventually(t, "up", func() bool { n, _ := get(); return n == 200 })
	c.mu.Lock()
	kind := c.kinds[0]
	c.mu.Unlock()
	if kind != ways.Private {
		t.Error(kind)
	}
	// Another certificate comes into use without closing anything.
	w.Chain, w.Key = pair(t, "second")
	c.set(w)
	eventually(t, "the new certificate", func() bool { _, n := get(); return n == "second" })
	mu.Lock()
	up = false
	mu.Unlock()
	began := time.Now()
	eventually(t, "down", func() bool { n, _ := get(); return n == 0 })
	if d := time.Since(began); d > time.Second {
		t.Errorf("closing took %v", d)
	}
	mu.Lock()
	up = true
	mu.Unlock()
	began = time.Now()
	eventually(t, "up again", func() bool { n, _ := get(); return n == 200 })
	if d := time.Since(began); d > time.Second {
		t.Errorf("opening took %v (INS-10-T08)", d)
	}
	c.set()
	eventually(t, "closed", func() bool { n, _ := get(); return n == 0 })
}
