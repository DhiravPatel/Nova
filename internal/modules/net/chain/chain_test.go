package chain

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, fn func(net.Conn)) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); fn(c) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func portOf(t *testing.T, s *httptest.Server) int {
	t.Helper()
	p, err := strconv.Atoi(s.URL[strings.LastIndexByte(s.URL, ':')+1:])
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func link(o Out, step string) Link {
	for _, l := range o.Links {
		if l.Step == step {
			return l
		}
	}
	return Link{}
}

func TestNET02_T05_Targets(t *testing.T) {
	for s, want := range map[string]In{
		"example.com":                     {Host: "example.com", Port: 443, Speak: "webs"},
		"Example.COM.:80":                 {Host: "example.com", Port: 80, Speak: "web"},
		"db:5432":                         {Host: "db", Port: 5432, Speak: "postgres"},
		"10.0.0.5":                        {Host: "10.0.0.5", Port: 443, Speak: "webs"},
		"[2001:db8::1]:22":                {Host: "2001:db8::1", Port: 22, Speak: "ssh"},
		"2001:db8::1":                     {Host: "2001:db8::1", Port: 443, Speak: "webs"},
		"https://a.example/x?token=geh":   {Host: "a.example", Port: 443, Speak: "webs"},
		"postgres://me:secret@db.lan/app": {Host: "db.lan", Port: 5432, Speak: "postgres"},
		"host.example:4000":               {Host: "host.example", Port: 4000, Speak: "any"},
	} {
		in, err := Parse(s, 0)
		if err != nil || in.Host != want.Host || in.Port != want.Port || in.Speak != want.Speak {
			t.Errorf("%s: %+v %v", s, in, err)
		}
	}
	for _, s := range []string{"", " ", "a b", "-oProxyCommand=x", "--help", "a;id", "$(id)", "`id`", "a\nb", "file:///etc/passwd", "gopher://a", "a:0", "a:70000", "a:22,23", "a:1-1000",
		"10.0.0.0/24", "fe80::1%eth0", "a..b", "/etc/passwd", "ä.example", "a\x00b", strings.Repeat("a", 300), "http://", "a/../b", "%2e", "*"} {
		if in, err := Parse(s, 0); err == nil {
			t.Errorf("%q was accepted: %+v", s, in)
		}
	}
	if _, err := Parse("a.example", -1); err == nil {
		t.Error("a negative port was accepted")
	}
}

// No test of a description service, of groups of receivers, or of one of both in
// another form.
func TestNET_R2_ForbiddenAddresses(t *testing.T) {
	for _, s := range []string{"169.254.169.254", "169.254.1.1", "::ffff:169.254.169.254", "64:ff9b::a9fe:a9fe", "2002:a9fe:a9fe::1", "fd00:ec2::254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "239.1.1.1",
		"255.255.255.255", "240.0.0.1", "ff02::1", "100.100.100.200", "168.63.129.16", "192.0.0.192", "0.1.2.3", "::169.254.169.254"} {
		if Allowed(netip.MustParseAddr(s)) {
			t.Errorf("%s was allowed", s)
		}
		x := Tester{}
		if out, err := x.Test(t.Context(), In{Host: netip.MustParseAddr(s).Unmap().String(), Port: 80, Speak: "web"}); err == nil {
			t.Errorf("%s was tested: %+v", s, out)
		}
	}
	for _, s := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.0.1", "172.17.0.1", "100.64.0.1", "8.8.8.8", "2606:4700::1111", "fd12::1"} {
		if !Allowed(netip.MustParseAddr(s)) {
			t.Errorf("%s was refused", s)
		}
	}
}

// Numbers in unusual forms are names for the system's resolver, and what comes
// out is judged like any address.
func TestNET_R2_DisguisedNumbers(t *testing.T) {
	for _, s := range []string{"2852039166", "0xa9fea9fe", "0251.0376.0251.0376", "169.16689662"} {
		x := Tester{}
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		out, err := x.Test(ctx, In{Host: s, Port: 80, Speak: "web"})
		cancel()
		if err == nil && len(out.Addresses) > 0 {
			t.Errorf("%s was tested: %+v", s, out)
		}
	}
}

func TestNET_R2_SparedPorts(t *testing.T) {
	hit := make(chan struct{}, 1)
	p := serve(t, func(net.Conn) { hit <- struct{}{} })
	x := Tester{}
	if _, err := x.Test(t.Context(), In{Host: "127.0.0.1", Port: p, Speak: "any", Spare: []int{p}}); err == nil {
		t.Fatal("a port of NOVA was tested")
	}
	select {
	case <-hit:
		t.Fatal("it was opened all the same")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNET02_T01_RefusedAndSilentAreDifferent(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	x := Tester{}
	o, err := x.Test(t.Context(), In{Host: "127.0.0.1", Port: p, Speak: "web"})
	if err != nil || o.Works() || o.Cause().Step != Door || o.Cause().Why != Refused {
		t.Fatalf("%+v %v", o, err)
	}
	if doorWord(context.DeadlineExceeded) != Silent {
		t.Fatal("a time limit is no refusal")
	}
	o = Out{Addresses: []Tried{{Door: Silent, EchoMs: 3}, {Door: Silent, EchoMs: -1}}}
	if x.way(&o) != -1 || o.Cause().Why != Silent || o.Links[0].State != Good {
		t.Fatalf("%+v", o)
	}
	// NET-02-T02: no delay is normal, and the door counts.
	o = Out{Addresses: []Tried{{Door: "open", EchoMs: -1}}}
	if x.way(&o) != 0 || !o.Works() || o.Links[0].Why != NoEcho {
		t.Fatalf("%+v", o)
	}
	o = Out{Addresses: []Tried{{Door: NoWay, EchoMs: -1}, {Door: "open", EchoMs: 1}}}
	if x.way(&o) != 1 || link(o, Door).Why != Half {
		t.Fatalf("%+v", o)
	}
	o = Out{Addresses: []Tried{{Door: NoWay, EchoMs: -1}}}
	if x.way(&o) != -1 || o.Cause().Step != Way {
		t.Fatalf("%+v", o)
	}
}

func TestNET02_Web(t *testing.T) {
	var asked []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		switch r.Host[:strings.IndexByte(r.Host, ':')] {
		case "localhost":
			http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "secret of the page")
		}
	}))
	defer s.Close()
	x := Tester{}
	o, err := x.Test(t.Context(), In{Host: "127.0.0.1", Port: portOf(t, s), Speak: "web"})
	if l := link(o, Service); err != nil || l.State != Bad || l.Why != Error || l.Status != 500 {
		t.Fatalf("%+v %v", o, err)
	}
	// A redirection is told and never followed.
	o, err = x.Test(t.Context(), In{Host: "localhost", Port: portOf(t, s), Speak: "web"})
	if l := link(o, Service); err != nil || l.Why != Redirected || l.Leads != "169.254.169.254" || len(asked) != 2 {
		t.Fatalf("%+v %v %v", o, err, asked)
	}
}

func TestNET02_Certificates(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer s.Close()
	in := In{Host: "127.0.0.1", Port: portOf(t, s), Speak: "webs"}
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	for name, c := range map[string]struct {
		x     Tester
		state string
		why   string
	}{
		"good":    {Tester{Roots: roots}, Good, ""},
		"unknown": {Tester{Roots: x509.NewCertPool()}, Bad, Unknown},
		"bare":    {Tester{Bare: true}, Good, ""},
		"expired": {Tester{Roots: roots, Now: func() time.Time { return s.Certificate().NotAfter.Add(time.Hour) }}, Bad, Expired},
		"soon":    {Tester{Roots: roots, Now: func() time.Time { return s.Certificate().NotAfter.Add(-time.Hour) }}, Note, Soon},
		"early":   {Tester{Roots: roots, Now: func() time.Time { return s.Certificate().NotBefore.Add(-time.Hour) }}, Bad, Early},
	} {
		o, err := c.x.Test(t.Context(), in)
		if l := link(o, TLS); err != nil || l.State != c.state || l.Why != c.why || o.Certificate == nil {
			t.Errorf("%s: %+v %v", name, l, err)
		}
	}
	y := Tester{Roots: roots}
	o, err := y.Test(t.Context(), In{Host: "localhost", Port: in.Port, Speak: "webs"})
	if l := link(o, TLS); err != nil || l.Why != OtherName {
		t.Fatalf("%+v %v", l, err)
	}
	// Not encrypted at all.
	p := serve(t, func(c net.Conn) { _, _ = io.WriteString(c, "hello\r\n") })
	if o, _ := y.Test(t.Context(), In{Host: "127.0.0.1", Port: p, Speak: "webs"}); o.Cause() == nil || o.Cause().Why != Broken {
		t.Fatalf("%+v", o)
	}
	// Encrypted, but asked without.
	if o, _ := y.Test(t.Context(), In{Host: "127.0.0.1", Port: in.Port, Speak: "web"}); o.Cause() == nil || o.Cause().Step != Service {
		t.Fatalf("%+v", o)
	}
	_ = tls.VersionTLS13
}

func TestNET02_Services(t *testing.T) {
	first := func(s string) func(net.Conn) { return func(c net.Conn) { _, _ = io.WriteString(c, s) } }
	after := func(s string) func(net.Conn) {
		return func(c net.Conn) { b := make([]byte, 64); _, _ = c.Read(b); _, _ = io.WriteString(c, s) }
	}
	for name, c := range map[string]struct {
		do         func(net.Conn)
		speak      string
		state, why string
		is         string
	}{
		"ssh":         {first("SSH-2.0-OpenSSH_9.6\r\n"), "ssh", Good, "", "ssh"},
		"mail":        {first("220 mx.example ESMTP\r\n"), "mail", Good, "", "mail"},
		"mail busy":   {first("421 too many\r\n"), "mail", Bad, Error, "mail"},
		"postgres":    {after("S"), "postgres", Good, "", "postgres"},
		"redis":       {after("+PONG\r\n"), "redis", Good, "", "redis"},
		"redis login": {after("-NOAUTH Authentication required.\r\n"), "redis", Good, SignIn, "redis"},
		"mysql":       {first("\x4a\x00\x00\x00\x0a8.0.1\x00"), "mysql", Good, "", "mysql"},
		"mysql no":    {first("\x46\x00\x00\x00\xffj\x04Host is not allowed"), "mysql", Bad, Error, "mysql"},
		"wrong":       {first("SSH-2.0-x\r\n"), "postgres", Bad, Other, "ssh"},
		"closes":      {func(net.Conn) {}, "ssh", Bad, Closed, ""},
		"any":         {first("<hello>"), "any", Good, "", "other"},
	} {
		x := Tester{}
		o, err := x.Test(t.Context(), In{Host: "127.0.0.1", Port: serve(t, c.do), Speak: c.speak})
		if l := link(o, Service); err != nil || l.State != c.state || l.Why != c.why || l.Speaks != c.is {
			t.Errorf("%s: %+v %v", name, l, err)
		}
	}
}

// A service that never ends its answer, or never begins one, does not hold the
// test longer than the specification permits (NET-02-T07).
func TestNET02_T07_Time(t *testing.T) {
	endless := serve(t, func(c net.Conn) {
		for {
			if _, err := io.WriteString(c, "x"); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	mute := serve(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	for _, in := range []In{{Port: endless, Speak: "web"}, {Port: mute, Speak: "web"}, {Port: mute, Speak: "webs"}, {Port: endless, Speak: "webs"}} {
		in.Host = "127.0.0.1"
		begun := time.Now()
		x := Tester{}
		o, err := x.Test(t.Context(), in)
		if d := time.Since(begun); err != nil || d > 8*time.Second || o.Works() {
			t.Errorf("%+v: %v %+v %v", in, d, o, err)
		}
	}
}

func TestNET02_DifferingNameServers(t *testing.T) {
	a := Said{Addresses: []string{"203.0.113.1"}}
	if differ([]Said{a, {Addresses: []string{"203.0.113.9"}}}) {
		t.Error("two addresses of one site are no contradiction")
	}
	for _, b := range []Said{{Why: Missing}, {Why: NoAnswer}, {Addresses: []string{"10.0.0.3"}}} {
		if !differ([]Said{a, b}) {
			t.Errorf("%+v", b)
		}
	}
	if l := readServers("# x\nnameserver 1.1.1.1\nnameserver evil\nsearch a\nnameserver 1.1.1.1\nnameserver fd00::1\n"); len(l) != 2 {
		t.Error(l)
	}
}

func TestPick(t *testing.T) {
	var l []netip.Addr
	for i := range 200 {
		l = append(l, netip.AddrFrom4([4]byte{10, 0, 0, byte(i + 1)}), netip.AddrFrom16([16]byte{0xfd, 15: byte(i + 1)}))
	}
	if n := len(pick(l)); n != addresses {
		t.Fatal(n)
	}
}
