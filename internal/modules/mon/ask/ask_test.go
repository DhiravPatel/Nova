package ask

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The rule itself: what may be asked at all.
func TestMON13_WhichAddressesMayBeAsked(t *testing.T) {
	for _, c := range []struct {
		to         string
		own, inner bool
		want       bool
	}{
		{"8.8.8.8:443", false, false, true}, {"8.8.8.8:22", false, false, true}, {"[2606:4700::1111]:443", false, false, true},
		{"8.8.8.8:443", true, false, true}, {"8.8.8.8:80", true, false, true}, {"8.8.8.8:5432", true, false, false}, {"8.8.8.8:5432", true, true, true},
		{"127.0.0.1:80", true, false, false}, {"127.0.0.1:443", true, false, false}, {"127.0.0.1:5432", true, true, true}, {"[::1]:80", true, false, false}, {"[::1]:80", true, true, true},
		{"[::ffff:127.0.0.1]:80", false, false, false}, {"10.0.0.5:80", false, false, false}, {"10.0.0.5:80", false, true, true}, {"192.168.1.1:443", false, false, false}, {"172.17.0.1:443", true, false, false},
		{"[fd12::1]:80", false, false, false}, {"[fd12::1]:80", false, true, true}, {"100.64.1.1:80", false, false, false}, {"0.0.0.0:80", false, true, false}, {"[::]:80", false, true, false}, {"8.8.8.8:0", false, true, false},
		// Never, whatever right somebody has.
		{"169.254.169.254:80", false, true, false}, {"[fd00:ec2::254]:80", false, true, false}, {"168.63.129.16:80", false, true, false}, {"[fe80::1]:80", false, true, false}, {"224.0.0.1:80", false, true, false},
		{"[64:ff9b::a9fe:a9fe]:80", false, true, false}, {"[2002:a9fe:a9fe::1]:80", false, true, false}, {"[64:ff9b::7f00:1]:80", false, false, false}, {"[::ffff:169.254.169.254]:80", false, true, false},
	} {
		if got := Allowed(netip.MustParseAddrPort(c.to), c.own, c.inner); got != c.want {
			t.Errorf("%s own=%v inner=%v: %v", c.to, c.own, c.inner, got)
		}
	}
}

func TestMON13_T05_HostileQuestions(t *testing.T) {
	for _, in := range []In{
		{Kind: "shell", Target: "x"}, {Kind: Web, Target: "file:///etc/passwd"}, {Kind: Web, Target: "gopher://x/"}, {Kind: Web, Target: "https://user:pass@example.org/"}, {Kind: Web, Target: "https://"},
		{Kind: Web, Target: "http://a b/"}, {Kind: Web, Target: "http://x/\r\nHost: y"}, {Kind: Web, Target: "http://x:99999/"}, {Kind: Web, Target: "javascript:alert(1)"}, {Kind: Web, Target: strings.Repeat("http://x/", 400)},
		{Kind: Port, Target: "example.org"}, {Kind: Port, Target: "example.org", Port: 70000}, {Kind: Port, Target: "example.org/x", Port: 1}, {Kind: Port, Target: "-x", Port: 1}, {Kind: Port, Target: "", Port: 1}, {Kind: Port, Target: "fe80::1%eth0", Port: 1},
		{Kind: Name, Target: "1.2.3.4"}, {Kind: Name, Target: "example.org", Expect: "no number"}, {Kind: Web, Target: "http://x/", Expect: "a\nb"}, {Kind: Web, Target: "http://x/", Timeout: 1}, {Kind: Web, Target: "http://x/", Timeout: 1e9},
	} {
		if Check(in) == nil {
			t.Errorf("accepted %+v", in)
		}
		if _, err := (&Asker{}).Ask(context.Background(), in); err == nil {
			t.Errorf("asked %+v", in)
		}
	}
}

func open() *Asker { return &Asker{permit: func(netip.AddrPort, bool) bool { return true }} }

func one(t *testing.T, a *Asker, in In) Out {
	t.Helper()
	o, err := a.Ask(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func at(t *testing.T, raw string) (string, int) {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := strconv.Atoi(u.Port())
	return u.Hostname(), p
}

func TestMON13_TheRealGuard(t *testing.T) {
	hit := false
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer s.Close()
	host, port := at(t, s.URL)
	strict := &Asker{}
	for _, in := range []In{{Kind: Web, Target: s.URL}, {Kind: Web, Target: fmt.Sprintf("http://localhost:%d/", port)}, {Kind: Port, Target: host, Port: port}, {Kind: Certificate, Target: "localhost", Port: port}} {
		if o := one(t, strict, in); o.OK || o.Reason != Inside {
			t.Errorf("%+v: %+v", in, o)
		}
	}
	if hit {
		t.Fatal("the inner server was asked")
	}
	if o := one(t, strict, In{Kind: Web, Target: s.URL, Inner: true}); !o.OK || !hit {
		t.Fatalf("with the right: %+v", o)
	}
	if o := one(t, strict, In{Kind: Name, Target: "localhost"}); o.Reason != Inside && o.Reason != BadName {
		t.Fatalf("an inner name was told: %+v", o)
	}
}

// A page outside sends the check to an inner service.
func TestMON13_RedirectToTheInside(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the inner server was asked") }))
	defer inner.Close()
	_, port := at(t, inner.URL)
	outer := httptest.NewServer(http.RedirectHandler(inner.URL+"/secret", http.StatusFound))
	defer outer.Close()
	a := &Asker{permit: func(p netip.AddrPort, _ bool) bool { return int(p.Port()) != port }}
	if o := one(t, a, In{Kind: Web, Target: outer.URL}); o.Reason != Inside {
		t.Fatalf("%+v", o)
	}
}

func TestMON13_Answers(t *testing.T) {
	mux := http.NewServeMux()
	say := func(path string, status int, body string, h ...string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			if len(h) == 2 {
				w.Header().Set(h[0], h[1])
			}
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		})
	}
	say("/ok", 200, "All is well")
	say("/error", 500, "")
	say("/forbidden", 403, "no")
	say("/robots", 403, "x", "Cf-Mitigated", "challenge")
	say("/captcha", 503, "<title>Please solve this CAPTCHA</title>")
	say("/door", 401, "")
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", 301) })
	mux.HandleFunc("/slow", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	for path, want := range map[string]string{"/ok": "", "/moved": "", "/error": BadStatus, "/forbidden": BadStatus, "/robots": Robots, "/captcha": Robots, "/door": SignIn, "/loop": Loop, "/slow": Timeout} {
		if o := one(t, open(), In{Kind: Web, Target: s.URL + path, Timeout: 1000}); o.Reason != want || o.OK != (want == "") {
			t.Errorf("%s: %+v", path, o)
		}
	}
	if o := one(t, open(), In{Kind: Web, Target: s.URL + "/ok", Expect: "well"}); !o.OK || o.Total <= 0 {
		t.Errorf("%+v", o)
	}
	if o := one(t, open(), In{Kind: Web, Target: s.URL + "/ok", Expect: "broken"}); o.Reason != BadContent {
		t.Errorf("%+v", o)
	}
}

func TestMON13_CertificateAndPort(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	host, port := at(t, s.URL)
	a := open()
	if o := one(t, a, In{Kind: Certificate, Target: host, Port: port}); o.Reason != BadCert || o.Ends == "" {
		t.Fatalf("an unknown authority: %+v", o)
	}
	a.roots = s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	if o := one(t, a, In{Kind: Certificate, Target: host, Port: port}); !o.OK || o.Ends == "" {
		t.Fatalf("%+v", o)
	}
	if o := one(t, a, In{Kind: Port, Target: host, Port: port}); !o.OK {
		t.Fatalf("%+v", o)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if o := one(t, a, In{Kind: Port, Target: host, Port: free}); o.Reason != Refused {
		t.Fatalf("%+v", o)
	}
}
