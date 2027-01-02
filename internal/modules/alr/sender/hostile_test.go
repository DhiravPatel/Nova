package sender

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Some services repeat what they refuse. Their words are stored and shown, so
// the address and the key are taken out first.
func TestALR03_ReplyRepeatsTheSecret(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(403)
		fmt.Fprintf(w, `no %s %s %s %s`, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), b)
	}))
	defer srv.Close()
	s := trusting(srv)
	for _, p := range []Post{
		{URL: srv.URL + "/services/T0/SECRETPART?token=SECRETQUERY", Headers: map[string]string{"Authorization": "Bearer SECRETKEY"}, Body: []byte(`{"routing_key":"SECRETROUTE"}`)},
		{URL: srv.URL + "/bot12345:SECRETBOT/sendMessage", Body: []byte(`{}`)},
		{URL: srv.URL + "/a%20SECRETSPACE/x", Body: []byte(`{}`)},
	} {
		out, err := s.Post(t.Context(), p)
		f := code(t, err, "ALR-REFUSED")
		if strings.Contains(f.Detail+out.Reply, "SECRET") {
			t.Errorf("%q %q", f.Detail, out.Reply)
		}
		if !strings.HasPrefix(f.Detail, "no ") {
			t.Errorf("nothing is left: %q", f.Detail)
		}
	}
}

// A redirection learns neither the first address nor the keys.
func TestALR03_RedirectLearnsNothing(t *testing.T) {
	var head http.Header
	other := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { head = r.Header.Clone() }))
	defer other.Close()
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+"/x", 307) }))
	defer first.Close()
	s := trusting(first)
	s.roots.AddCert(other.Certificate())
	if _, err := s.Post(t.Context(), Post{URL: first.URL + "/services/SECRETPART", Headers: map[string]string{"Authorization": "Bearer SECRETKEY", "X-Nova-Signature": "SECRETSIGN"}, Body: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprint(head); head == nil || strings.Contains(s, "SECRET") {
		t.Fatal(s)
	}
}

// A redirection from outside to the machine itself, or to an address without
// encryption, ends there.
func TestALR03_RedirectToTheInside(t *testing.T) {
	inner := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the inner server was asked") }))
	defer inner.Close()
	_, port, _ := net.SplitHostPort(inner.Listener.Addr().String())
	for _, to := range []string{"https://[::ffff:127.0.0.1]:" + port + "/", "https://127.0.0.1:" + port + "/", "http://127.0.0.1:" + port + "/", "https://169.254.169.254/latest", "https://u:p@example.org/", "file:///etc/passwd"} {
		outer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Location", to); w.WriteHeader(308) }))
		s := trusting(outer)
		calls := 0
		s.permit = func(a netip.Addr) bool { calls++; return calls == 1 } // only the first counts as outside
		_, err := s.Post(t.Context(), Post{URL: outer.URL, Body: []byte("{}")})
		var f *fault.Fault
		if !errors.As(err, &f) || f.Code != "ALR-INSIDE" && f.Code != "INVALID" {
			t.Errorf("%s: %v", to, err)
		}
		outer.Close()
	}
}

func TestALR03_HeadersCannotBeAdded(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Error("asked", r.Header) }))
	defer srv.Close()
	s := trusting(srv)
	for k, v := range map[string]string{"Authorization": "Bearer x\r\nX-Evil: 1", "X-A\r\nX-Evil": "1", "X-B": "a\nb"} {
		if _, err := s.Post(t.Context(), Post{URL: srv.URL, Headers: map[string]string{k: v}, Body: []byte("{}")}); err == nil || strings.ContainsAny(err.Error(), "\r\n") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// The other side can neither fill the memory nor hold the sender for long.
func TestALR03_EndlessAnswers(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/body", func(w http.ResponseWriter, r *http.Request) {
		for r.Context().Err() == nil {
			if _, err := w.Write(bytes.Repeat([]byte("x"), 32<<10)); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/head", func(w http.ResponseWriter, _ *http.Request) {
		for i := range 300 {
			w.Header().Set("X-"+strconv.Itoa(i), strings.Repeat("x", 1000))
		}
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	s := trusting(srv)
	out, err := s.Post(t.Context(), Post{URL: srv.URL + "/body", Body: []byte("{}")})
	if err != nil || len(out.Reply) > 1000 {
		t.Fatal(len(out.Reply), err)
	}
	if _, err := s.Post(t.Context(), Post{URL: srv.URL + "/head", Body: []byte("{}")}); err == nil {
		t.Fatal("300 KB of headers were read")
	}
}

// talk answers every line of a mail client with fn.
func talk(t *testing.T, hello string, fn func(line string) string) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.WriteString(c, hello); err != nil {
			return
		}
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if _, err := io.WriteString(c, fn(line)); err != nil {
				return
			}
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestALR03_HostileMailServer(t *testing.T) {
	s := &Sender{permit: func(netip.Addr) bool { return true }}
	m := Mail{Host: "127.0.0.1", Security: "none", OwnNetwork: true, From: "nova@example.org", To: []string{"sam@example.org"}, Message: []byte("x")}
	ok := func(string) string { return "250 ok\r\n" }
	// A greeting without end.
	m.Port = talk(t, strings.Repeat("220-"+strings.Repeat("x", 996)+"\r\n", 4000), ok)
	if _, err := s.Mail(t.Context(), m); err == nil || len(err.Error()) > 2000 {
		t.Fatalf("%v", err)
	}
	// One line without end.
	m.Port = talk(t, "220 "+strings.Repeat("x", 3<<20), ok)
	if _, err := s.Mail(t.Context(), m); err == nil {
		t.Fatal("accepted")
	}
	// Recipients and senders cannot carry further commands.
	m.Port = talk(t, "220 hi\r\n", ok)
	for _, x := range []string{"a@example.org>\r\nRCPT TO:<evil@example.org", "a@example.org\r\nDATA"} {
		n := m
		n.From = x
		if _, err := s.Mail(t.Context(), n); err == nil {
			t.Errorf("sender %q", x)
		}
		n = m
		n.To = []string{x}
		n.Port = talk(t, "220 hi\r\n", ok)
		if _, err := s.Mail(t.Context(), n); err == nil {
			t.Errorf("recipient %q", x)
		}
	}
	for _, h := range []string{"mail.example.org\r\nx", "a b", "a/b", "u@h", ""} {
		n := m
		n.Host = h
		if _, err := s.Mail(t.Context(), n); err == nil {
			t.Errorf("host %q", h)
		}
	}
}

// A mail server that repeats the password in its refusal.
func TestALR03_MailServerRepeatsThePassword(t *testing.T) {
	web := httptest.NewTLSServer(nil)
	defer web.Close()
	s := trusting(web)
	plain := base64.StdEncoding.EncodeToString([]byte("\x00u\x00SECRETWORD"))
	if got := scrub("535 bad "+plain+" SECRETWORD", "SECRETWORD", plain); strings.Contains(got, "SECRET") || strings.Contains(got, plain) {
		t.Fatal(got)
	}
	cert := web.TLS.Certificates[0]
	port, _ := server(t, &cert, "AUTH")
	_, err := s.Mail(t.Context(), Mail{Host: "127.0.0.1", Port: port, Security: "tls", User: "u", Password: "5.7.1 sender", From: "a@b.c", To: []string{"a@b.c"}})
	if f := code(t, err, "ALR-LOGIN"); strings.Contains(f.Detail, "5.7.1 sender") {
		t.Fatal(f.Detail)
	}
}

// The log of the process names neither addresses nor secrets.
func TestALR03_LogOfTheSender(t *testing.T) {
	var log bytes.Buffer
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	s := New()
	ctx := t.Context()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, s, 1<<30, slog.New(slog.NewTextHandler(&log, nil)), true) }()
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, `{"op":"post","params":{"url":"https://127.0.0.1/SECRET"}}`+"\n")
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	b, _ := io.ReadAll(c) // another account is refused
	c.Close()
	l.Close()
	<-done
	if strings.Contains(log.String()+string(b), "SECRET") {
		t.Fatal(log.String(), string(b))
	}
}
