package wire

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/rpc"
)

func portOf(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }

func TestDOM02_T02_Probes(t *testing.T) {
	p := New(Options{Proofs: t.TempDir()})
	p.around = func() ([]netip.Addr, []netip.Prefix) {
		return ips("127.0.0.1", "169.254.1.1"), []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	}
	p.me.until = time.Now().Add(time.Hour)
	p.me.last = names.Self{V4: []string{here}}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(r.Host + strings.Repeat("ä", 300)))
		case "/login":
			_, _ = w.Write([]byte(strings.Repeat(" ", 5000) + `<form><INPUT name=p Type='password'>`))
		case "/basic":
			w.WriteHeader(401)
		case "/away":
			http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
		case "/endless":
			for {
				if _, err := w.Write(make([]byte, 1000)); err != nil {
					return
				}
			}
		case "/slow":
			_, _ = w.Write([]byte("begin"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer web.Close()
	raw, _ := net.Listen("tcp", "127.0.0.1:0")
	defer raw.Close()
	go func() {
		for {
			c, err := raw.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-x\r\n"))
			c.Close()
		}
	}()
	gone, _ := net.Listen("tcp", "127.0.0.1:0")
	gone.Close()
	plain := portOf(web.Listener)
	at := func(port int, path string) names.Probe {
		return names.Probe{Address: "127.0.0.1", Port: port, Name: shop, Path: path}
	}
	in := []names.Probe{at(plain, "/"), at(plain, "/login"), at(plain, "/basic"), at(plain, "/away"), at(plain, "/endless"), at(plain, "/slow"), at(plain, ""), at(portOf(raw), "/"), at(portOf(gone), "/")}
	for _, a := range []string{"169.254.169.254", "169.254.1.1", "10.0.0.1", "8.8.8.8", "0.0.0.0", "::", "192.168.1.1", "::ffff:10.0.0.1"} {
		in = append(in, names.Probe{Address: a, Port: 80, Path: "/"})
	}
	start := time.Now()
	out, err := p.probe(t.Context(), names.ProbeIn{Probes: in})
	if err != nil || time.Since(start) > 7*time.Second {
		t.Fatal(err, time.Since(start))
	}
	r := out.Results
	if !r[0].Open || r[0].Status != 200 || !strings.HasPrefix(r[0].Body, shop) || len(r[0].Body) > 200 || strings.Contains(r[0].Body, "�") || r[0].SignIn {
		t.Errorf("%+v", r[0])
	}
	if !r[1].SignIn || !r[2].SignIn || r[2].Status != 401 || r[3].Status != 302 || r[3].Location != "http://169.254.169.254/latest" || r[4].Status != 200 || r[5].Body != "begin" {
		t.Errorf("%+v", r[1:6])
	}
	if !r[6].Open || r[6].Failed != "" || r[6].Status != 0 || r[7].Failed != names.ProbeProtocol || r[8].Open || r[8].Failed != names.ProbeClosed {
		t.Errorf("%+v", r[6:9])
	}
	for i, x := range r[9:] {
		if x.Failed != names.ProbeForbidden || x.Open {
			t.Errorf("%s %+v", in[9+i].Address, x)
		}
	}
	for i, x := range []names.Probe{{Address: "x", Port: 1}, {Address: "127.0.0.1", Port: 0}, {Address: "127.0.0.1", Port: 1, Path: "x"}, {Address: "127.0.0.1", Port: 1, Path: "/ HTTP/1.1\r\n"}, {Address: "127.0.0.1", Port: 1, Name: "a\r\nb"}} {
		if _, err := p.probe(t.Context(), names.ProbeIn{Probes: []names.Probe{x}}); err == nil {
			t.Error(i)
		}
	}
	if _, err := p.probe(t.Context(), names.ProbeIn{Probes: make([]names.Probe, 51)}); err == nil {
		t.Error("51")
	}
}

func TestDOM02_ProbeJudgesCertificates(t *testing.T) {
	p := New(Options{Proofs: t.TempDir()})
	p.around = func() ([]netip.Addr, []netip.Prefix) { return ips("127.0.0.1"), nil }
	ca := newSigner()
	p.roots = x509.NewCertPool()
	p.roots.AddCert(ca.cert)
	now := time.Now()
	try := func(want string, c tls.Certificate) {
		t.Helper()
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.Host)) }))
		s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
		s.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
		s.StartTLS()
		defer s.Close()
		o, err := p.probe(t.Context(), names.ProbeIn{Probes: []names.Probe{{Address: "127.0.0.1", Port: portOf(s.Listener), TLS: true, Name: shop, Path: "/"}, {Address: "127.0.0.1", Port: portOf(s.Listener), TLS: true, Name: shop}}})
		if err != nil {
			t.Fatal(err)
		}
		r := o.Results[0]
		if r.Failed != want || r.Trusted != (want == "") || r.Status != 200 || r.End == "" || !strings.HasPrefix(r.Body, shop) || o.Results[1].Failed != want {
			t.Errorf("%s: %+v", want, r)
		}
	}
	good, _, _ := ca.leaf(now.Add(-time.Hour), now.Add(time.Hour), shop)
	try("", good)
	c, _, _ := ca.leaf(now.Add(-2*time.Hour), now.Add(-time.Hour), shop)
	try(names.ProbeExpired, c)
	c, _, _ = ca.leaf(now.Add(time.Hour), now.Add(2*time.Hour), shop)
	try(names.ProbeEarly, c)
	c, _, _ = ca.leaf(now.Add(-time.Hour), now.Add(time.Hour), "other.example.com")
	try(names.ProbeName, c)
	c, _, _ = newSigner().leaf(now.Add(-time.Hour), now.Add(time.Hour), shop)
	try(names.ProbeIssuer, c)
}

// TestPartOnDemand: only Core is answered, unknown wishes are refused, and the
// part ends when nobody needs it.
func TestPartOnDemand(t *testing.T) {
	run := func(core uint32, idle time.Duration) (names.Client, chan error, string) {
		dir, err := os.MkdirTemp("/tmp", "nvn") // the path of a socket has to be short
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		l, err := net.Listen("unix", filepath.Join(dir, "names.sock"))
		if err != nil {
			t.Fatal(err)
		}
		p := New(Options{Proofs: dir})
		_, _ = p.proofs.put("aaaaaaaaaaaaaaaaaaaaaa", "left by a crash")
		p.me.until, p.me.last = time.Now().Add(time.Hour), names.Self{V4: []string{here}, V6: []string{}}
		ended := make(chan error, 1)
		go func() { ended <- p.serve(t.Context(), l, core, slog.New(slog.DiscardHandler), idle) }()
		return names.Client{Dial: rpc.Unix(filepath.Join(dir, "names.sock"))}, ended, dir
	}
	c, ended, dir := run(uint32(os.Getuid()), 300*time.Millisecond)
	s, err := c.Self(t.Context())
	if err != nil || s.V4[0] != here {
		t.Fatal(s, err)
	}
	if l, _ := os.ReadDir(filepath.Join(dir, ".well-known/acme-challenge")); len(l) != 0 {
		t.Error("old proofs are still there")
	}
	if _, err = c.Look(t.Context(), names.LookIn{Name: "x y"}); fault.From(err).Code != "INVALID" {
		t.Error(err)
	}
	if _, err = c.Order(t.Context(), names.OrderIn{}, nil); fault.From(err).Code != "INVALID" {
		t.Error(err)
	}
	if _, err = rpc.Do(t.Context(), c.Dial, rpc.Request{Op: "names.other"}); fault.From(err).Code != "NOT-FOUND" {
		t.Error(err)
	}
	if _, err = rpc.Do(t.Context(), c.Dial, rpc.Request{Op: names.OpLook, Params: []byte(`{"name":"a.b","server":"10.0.0.1"}`)}); fault.From(err).Code != "INVALID" {
		t.Error(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("still running without work")
	}
	c, _, _ = run(uint32(os.Getuid())+1, 0)
	if _, err = c.Self(t.Context()); err == nil {
		t.Error("another account was answered")
	}
}
