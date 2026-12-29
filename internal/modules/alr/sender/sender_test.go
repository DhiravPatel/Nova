package sender

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func TestALR03_InnerAddressesAreRefused(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "::1", "0.0.0.0", "::", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "fd00:ec2::254", "fe80::1", "100.64.0.1", "224.0.0.1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::", "::7f00:1", "168.63.129.16", "255.255.255.255", "fd12::1", "192.0.0.192", "ff02::1", "2001:db8::1"} {
		if Outside(netip.MustParseAddr(a), false) {
			t.Errorf("%s was accepted", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2606:4700::1111", "172.32.0.1", "64:ff9b::101:101"} {
		if !Outside(netip.MustParseAddr(a), false) {
			t.Errorf("%s was refused", a)
		}
	}
	// A mail server in the own network, but never the machine or its description.
	for a, want := range map[string]bool{"10.1.2.3": true, "fd12::1": true, "127.0.0.1": false, "169.254.169.254": false, "fd00:ec2::254": false} {
		if Outside(netip.MustParseAddr(a), true) != want {
			t.Errorf("own network: %s", a)
		}
	}
}

func code(t *testing.T, err error, want string) *fault.Fault {
	t.Helper()
	var f *fault.Fault
	if !errors.As(err, &f) || f.Code != want {
		t.Fatalf("%v, expected %s", err, want)
	}
	return f
}

func TestALR03_NameThatLeadsInside(t *testing.T) {
	s := New()
	for _, u := range []string{"https://localhost:1/x", "https://127.0.0.1/x", "https://[::1]/x", "https://2130706433/x"} {
		_, err := s.Post(t.Context(), Post{URL: u, Body: []byte("{}")})
		var f *fault.Fault
		if !errors.As(err, &f) || f.Code != "ALR-INSIDE" && f.Code != "ALR-NAME" {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"http://example.org/", "https://a:b@example.org/", "file:///etc/passwd", "https:///x", "gopher://x"} {
		_, err := s.Post(t.Context(), Post{URL: u})
		code(t, err, "INVALID")
	}
	_, err := s.Mail(t.Context(), Mail{Host: "localhost", Port: 587, Security: "none", OwnNetwork: true, From: "a@b.c", To: []string{"a@b.c"}})
	code(t, err, "ALR-INSIDE")
	_, err = s.Mail(t.Context(), Mail{Host: "localhost", Port: 6379, Security: "tls", From: "a@b.c", To: []string{"a@b.c"}})
	code(t, err, "INVALID")
}

func trusting(srv *httptest.Server) *Sender {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return &Sender{permit: func(netip.Addr) bool { return true }, roots: pool}
}

func TestALR03_PostAndRedirects(t *testing.T) {
	var got []string
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Host+" "+r.Header.Get("X-Key")+" "+string(b))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "7"); w.WriteHeader(429) })
	mux.HandleFunc("/no", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("bad\x1b[31m key"))
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", 302) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 307) })
	mux.HandleFunc("/plain", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://example.org/", 307) })
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+strings.Replace(r.Host, "127.0.0.1", "127.0.0.2", 1)+"/ok", 307)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	s := trusting(srv)
	p := func(path string) error {
		_, err := s.Post(t.Context(), Post{URL: srv.URL + path, Headers: map[string]string{"X-Key": "k"}, Body: []byte(`{"a":1}`)})
		return err
	}
	if err := p("/ok"); err != nil || len(got) != 1 || !strings.HasSuffix(got[0], ` k {"a":1}`) {
		t.Fatal(err, got)
	}
	f := code(t, p("/slow"), "ALR-BUSY")
	if f.Data["afterMs"] != 7000 || f.Data["again"] != true {
		t.Fatalf("%+v", f)
	}
	if f = code(t, p("/no"), "ALR-REFUSED"); f.Detail != "bad [31m key" || f.Data["again"] != nil {
		t.Fatalf("%+v", f)
	}
	code(t, p("/moved"), "ALR-REDIRECT")
	code(t, p("/loop"), "ALR-REDIRECT")
	code(t, p("/plain"), "INVALID")
	// Every redirection is checked at the moment of connecting.
	s.permit = func(a netip.Addr) bool { return a.String() == "127.0.0.1" }
	code(t, p("/other"), "ALR-INSIDE")
	if len(got) != 1 {
		t.Fatal(got)
	}
	// An address can itself be a secret and never appears in an error.
	srv.Close()
	if err := p("/services/SECRET"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal(err)
	}
}

// server speaks as much of the mail protocol as is needed.
func server(t *testing.T, cert *tls.Certificate, refuse string) (port int, got func() string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if cert != nil {
			c = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert}})
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		r := bufio.NewReader(c)
		say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
		say("220 hello")
		all := ""
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				break
			}
			all += l
			if refuse != "" && strings.HasPrefix(l, refuse) {
				say("550 5.7.1 sender rejected")
				continue
			}
			switch {
			case strings.HasPrefix(l, "EHLO"):
				say("250-x\r\n250 AUTH PLAIN LOGIN")
			case strings.HasPrefix(l, "AUTH"):
				say("235 ok")
			case strings.HasPrefix(l, "DATA"):
				say("354 go")
				for !strings.HasSuffix(all, "\r\n.\r\n") {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					all += l
				}
				say("250 ok")
			case strings.HasPrefix(l, "QUIT"):
				say("221 bye")
				done <- all
				return
			default:
				say("250 ok")
			}
		}
	}()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	port, _ = strconv.Atoi(p)
	return port, func() string {
		select {
		case s := <-done:
			return s
		case <-time.After(5 * time.Second):
			return ""
		}
	}
}

func TestALR03_T02_MailServer(t *testing.T) {
	web := httptest.NewTLSServer(nil)
	defer web.Close()
	s := trusting(web)
	cert := web.TLS.Certificates[0]
	m := Mail{Host: "127.0.0.1", Security: "tls", User: "u", Password: "p", From: "NOVA <nova@example.org>", To: []string{"sam@example.org"}, Message: []byte("Subject: x\r\n\r\nhello\r\n.dot\r\n")}
	port, got := server(t, &cert, "")
	m.Port = port
	if _, err := s.Mail(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if a := got(); !strings.Contains(a, "MAIL FROM:<nova@example.org>") || !strings.Contains(a, "RCPT TO:<sam@example.org>") || !strings.Contains(a, "\r\n..dot\r\n") {
		t.Fatalf("%q", a)
	}
	m.Port, _ = server(t, &cert, "MAIL")
	_, err := s.Mail(t.Context(), m)
	f := code(t, err, "ALR-03-E1")
	if f.Message != "The mail server does not accept this sender." || !strings.Contains(f.Next, "port 25") || f.Data["again"] != nil {
		t.Fatalf("%+v", f)
	}
	m.Port, _ = server(t, &cert, "AUTH")
	_, err = s.Mail(t.Context(), m)
	code(t, err, "ALR-LOGIN")
	// No encryption: neither a password nor a way outside of the own network.
	m.Security = "none"
	_, err = s.Mail(t.Context(), m)
	code(t, err, "INVALID")
	m.OwnNetwork = true
	m.Port, _ = server(t, nil, "")
	_, err = s.Mail(t.Context(), m)
	code(t, err, "INVALID")
	// Not even with the promise of encryption by the server.
	m.Security = "starttls"
	m.Port, _ = server(t, nil, "")
	_, err = s.Mail(t.Context(), m)
	code(t, err, "ALR-NO-TLS")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Mail(ctx, m); err == nil {
		t.Fatal("sent although stopped")
	}
}
