package entrance

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func doorSite(id, cert string, port int, names ...string) Site {
	return Site{ID: id, Names: names, Certificate: cert, Headers: HeadersBasic, Port: port, Routes: []Route{{ID: "r", Path: "/", Target: Target{Kind: Door}}}}
}

func TestINS08_DoorSitesAreChecked(t *testing.T) {
	good := func(l ...Site) error { return Check(&State{Oldest: TLS12, Sites: l}, Rules{OwnPorts: []int{8443}}) }
	plain := func(change func(*Site)) Site {
		s := doorSite("a", "c1", 0, "nova.example.com")
		change(&s)
		return s
	}
	for what, l := range map[string][]Site{
		"a name":                   {doorSite("a", "c1", 0, "nova.example.com")},
		"a port":                   {doorSite("a", "c1", 9443, "nova.example.com")},
		"a number":                 {doorSite("a", "c1", 0, "203.0.113.5", "2001:db8::5")},
		"old and new address":      {doorSite("a", "c1", 0, "203.0.113.5"), doorSite("b", "c2", 0, "nova.example.com")},
		"two numbers on two ports": {doorSite("a", "c1", 0, "203.0.113.5"), doorSite("b", "c2", 9443, "203.0.113.6")},
	} {
		if err := good(l...); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, l := range map[string][]Site{
		"loopback":                 {doorSite("a", "c1", 0, "127.0.0.1")},
		"not canonical":            {doorSite("a", "c1", 0, "2001:DB8::5")},
		"zone":                     {doorSite("a", "c1", 0, "fe80::1%eth0")},
		"mapped":                   {doorSite("a", "c1", 0, "::ffff:203.0.113.5")},
		"name and number":          {doorSite("a", "c1", 0, "nova.example.com", "203.0.113.5")},
		"two numbers on one port":  {doorSite("a", "c1", 0, "203.0.113.5"), doorSite("b", "c2", 0, "203.0.113.6")},
		"port of the web server":   {doorSite("a", "c1", 80, "nova.example.com")},
		"port of SSH":              {doorSite("a", "c1", 22, "nova.example.com")},
		"own port":                 {doorSite("a", "c1", 8443, "nova.example.com")},
		"port too large":           {doorSite("a", "c1", 70000, "nova.example.com")},
		"port below zero":          {doorSite("a", "c1", -1, "nova.example.com")},
		"same port":                {doorSite("a", "c1", 9443, "a.example.com"), doorSite("b", "c1", 9443, "b.example.com")},
		"path":                     {plain(func(s *Site) { s.Routes[0].Path = "/nova" })},
		"second route":             {plain(func(s *Site) { s.Routes = append(s.Routes, Route{ID: "x", Path: "/x", Target: Target{Kind: Gone}}) })},
		"gate":                     {plain(func(s *Site) { s.Gate = &Gate{Open: []string{}} })},
		"hooks":                    {plain(func(s *Site) { s.Hooks = true })},
		"record":                   {plain(func(s *Site) { s.Record = true })},
		"redirects":                {plain(func(s *Site) { s.Redirects = []Redirect{{From: "/a", To: "/b"}} })},
		"values of another kind":   {plain(func(s *Site) { s.Routes[0].Target.Folder = "/etc" })},
		"port for an ordinary one": {plain(func(s *Site) { s.Port, s.Routes[0].Target.Kind = 9443, Gone })},
		"number for ordinary one":  {{ID: "a", Names: []string{"203.0.113.5"}, Headers: HeadersBasic, Routes: []Route{{ID: "r", Path: "/", Target: Target{Kind: Gone}}}}},
	} {
		if err := good(l...); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	// Beside other sites a bare address would get a foreign certificate.
	for _, kind := range []string{Nginx, Apache} {
		if _, err := Render(kind, &State{Oldest: TLS12, Sites: []Site{doorSite("a", "c1", 0, "203.0.113.5")}}, Layout{Root: "/r", Proof: "/p", DoorSocket: "/d", HTTP: 80, HTTPS: 443, Version: "2.0.0"}); err == nil {
			t.Error(kind + " shares port 443")
		}
	}
}

func certificateFor(t testing.TB, l Layout, id string, names ...string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: id}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	for _, n := range names {
		if a, err := netip.ParseAddr(n); err == nil {
			c.IPAddresses = append(c.IPAddresses, a.AsSlice())
		} else {
			c.DNSNames = append(c.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := x509.MarshalPKCS8PrivateKey(key)
	_ = os.MkdirAll(filepath.Dir(l.Chain(id)), 0o755)
	_ = os.WriteFile(l.Chain(id), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	_ = os.WriteFile(l.Key(id), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), 0o644)
}

// The real web servers lead to the Front Door, with the visitor's address from
// the connection and without believing what the visitor says about it.
func TestINS08_INS09_DoorBehindRealServers(t *testing.T) {
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := &State{Version: 7, Oldest: TLS12, Sites: []Site{
				doorSite("name", "c1", 0, "nova.example.com"),
				doorSite("number", "c2", 0, "203.0.113.5", "2001:db8::5"),
				doorSite("other", "c3", 18445, "203.0.113.6"),
				{ID: "site", Names: []string{"shop.example.com"}, Certificate: "c1", Headers: HeadersBasic, Routes: []Route{{ID: "r", Path: "/", Target: Target{Kind: Gone}}}},
			}}
			dir := t.TempDir()
			l := Layout{Root: dir + "/root"}
			certificateFor(t, l, "c2", "203.0.113.5", "2001:db8::5")
			certificateFor(t, l, "c3", "203.0.113.6")
			b := bring(t, kind, s, dir)
			sock, err := net.Listen("unix", b.l.DoorSocket)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Chmod(b.l.DoorSocket, 0o666)
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
					c, rw, _ := w.(http.Hijacker).Hijack()
					defer c.Close()
					_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Path: " + r.RequestURI + "\r\n\r\n")
					_ = rw.Flush()
					_, _ = io.Copy(c, rw)
					return
				}
				w.Header().Set("Strict-Transport-Security", "max-age=1")
				_ = json.NewEncoder(w).Encode(echo{Method: r.Method, URI: r.RequestURI, Host: r.Host, Fields: r.Header})
			})}
			go func() { _ = srv.Serve(sock) }()
			defer srv.Close()

			ask := func(addr, sni, host, more string) (*http.Response, *echo, *x509.Certificate) {
				t.Helper()
				c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true, ServerName: sni, NextProtos: []string{"http/1.1"}})
				if err != nil {
					t.Fatalf("%s %s: %v", sni, host, err)
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				_, _ = io.WriteString(c, "GET /api/x?y=1 HTTP/1.1\r\nHost: "+host+"\r\n"+more+"\r\n")
				r, err := http.ReadResponse(bufio.NewReader(c), nil)
				if err != nil {
					t.Fatalf("%s: %v", host, err)
				}
				e := &echo{}
				if r.StatusCode == 200 {
					_ = json.NewDecoder(r.Body).Decode(e)
				}
				return r, e, c.ConnectionState().PeerCertificates[0]
			}
			lies := "X-Forwarded-For: 198.51.100.9\r\nX-Real-IP: 198.51.100.8\r\nNova-Forwarded-For: 198.51.100.7\r\nConnection: close\r\n"
			for _, x := range []struct{ addr, sni, host, cert string }{
				{"127.0.0.1:18443", "nova.example.com", "nova.example.com:18443", "test"},
				{"127.0.0.1:18443", "", "203.0.113.5:18443", "c2"},
				{"127.0.0.1:18443", "", "[2001:db8::5]:18443", "c2"},
				{"127.0.0.1:18445", "", "203.0.113.6:18445", "c3"},
			} {
				r, e, c := ask(x.addr, x.sni, x.host, lies)
				if r.StatusCode != 200 || e.Host != x.host || e.URI != "/api/x?y=1" {
					t.Errorf("%s: %d, got %q %q", x.host, r.StatusCode, e.Host, e.URI)
				}
				if c.Subject.CommonName != x.cert {
					t.Errorf("%s shows the certificate %s, want %s", x.host, c.Subject.CommonName, x.cert)
				}
				if got := e.Fields.Get("X-Real-IP"); got != "127.0.0.1" {
					t.Errorf("%s: the visitor is %q", x.host, got)
				}
				if got := e.Fields.Values(DoorField); len(got) != 1 || got[0] != "198.51.100.9" {
					t.Errorf("%s: %s is %q", x.host, DoorField, got)
				}
				if r.Header.Get("Strict-Transport-Security") != "max-age=1" {
					t.Errorf("%s: fields of NOVA are missing: %v", x.host, r.Header)
				}
			}
			// A name that leads nowhere does not reach NOVA.
			if c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", "127.0.0.1:18443", &tls.Config{InsecureSkipVerify: true, ServerName: "foreign.example.com", NextProtos: []string{"http/1.1"}}); err == nil {
				_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: foreign.example.com\r\nConnection: close\r\n\r\n")
				if r, err := http.ReadResponse(bufio.NewReader(c), nil); err == nil && r.StatusCode == 200 {
					if x, _ := io.ReadAll(r.Body); strings.Contains(string(x), "URI") {
						t.Errorf("an unknown name reaches NOVA: %s", x)
					}
				}
				c.Close()
			}
			// WebSocket.
			c, err := tls.Dial("tcp", "127.0.0.1:18443", &tls.Config{InsecureSkipVerify: true, ServerName: "nova.example.com", NextProtos: []string{"http/1.1"}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			_, _ = io.WriteString(c, "GET /api/v1/live HTTP/1.1\r\nHost: nova.example.com:18443\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			in := bufio.NewReader(c)
			r, err := http.ReadResponse(in, nil)
			if err != nil || r.StatusCode != 101 || r.Header.Get("X-Path") != "/api/v1/live" {
				t.Fatalf("websocket: %v %+v", err, r)
			}
			_, _ = io.WriteString(c, "hello")
			got := make([]byte, 5)
			if _, err := io.ReadFull(in, got); err != nil || string(got) != "hello" {
				t.Errorf("websocket: %q %v", got, err)
			}
			// Port 80 leads to the right port.
			p, err := b.get(false, "203.0.113.6", "/a?b")
			if err != nil || p.StatusCode != 301 || p.Header.Get("Location") != "https://203.0.113.6:18445/a?b" {
				t.Errorf("port 80: %v %+v", err, p)
			}
		})
	}
}
