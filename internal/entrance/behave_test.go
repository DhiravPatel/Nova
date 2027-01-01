package entrance

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func each(t *testing.T, gate bool, f func(t *testing.T, b *bench)) {
	dir := folders(t)
	applications(t, 18101, 18102, 18103, 18104)
	for _, kind := range kinds {
		if gate && kind == Apache {
			continue
		}
		t.Run(kind, func(t *testing.T) { f(t, bring(t, kind, sample(dir, kind != Apache), t.TempDir())) })
	}
}

func TestDOM08_T01_GateFailsClosed(t *testing.T) {
	each(t, true, func(t *testing.T, b *bench) {
		expect := func(what string, status int, host, uri string, fields ...string) *reply {
			t.Helper()
			r, err := b.get(true, host, uri, fields...)
			if err != nil {
				t.Fatal(what, err)
			}
			if r.StatusCode != status || r.echo != nil && status >= 400 && !strings.Contains(uri, "status=") {
				t.Errorf("%s: %d %s, want %d", what, r.StatusCode, clip(r.body, 200), status)
			}
			return r
		}
		yes := "Cookie: " + GateCookie + "=yes"
		for _, uri := range []string{"/", "/go", "/was", "/f/a.txt", "/f/sub", "/x"} {
			r := expect("no gate at all", 503, "tool.example", uri, yes)
			if r.Header.Get("Retry-After") == "" || !strings.Contains(r.Header.Get("Content-Type"), "html") {
				t.Errorf("no page: %v", r.Header)
			}
		}
		expect("open path without gate", 200, "tool.example", "/hooks/x")
		g := openGate(t, b.l.GateSocket)
		if r := expect("yes", 200, "tool.example", "/x", yes); r.echo.Fields["Cookie"] != nil {
			t.Errorf("cookie %q is left", r.echo.Fields["Cookie"])
		}
		expect("broken gate", 503, "tool.example", "/x", "Cookie: "+GateCookie+"=broken")
		expect("other answer", 503, "tool.example", "/x", "Cookie: "+GateCookie+"=forbidden")
		expect("no page view", 401, "tool.example", "/x")
		expect("no page view, invented name", 401, "tool.example", "/x", "Nova-User: anna", "Nova-Gate-To: /x")
		if r := expect("token", 200, "tool.example", "/x", "Nova-Gate-Token: yes"); r.echo.Fields.Get(UserField) != "anna" || r.echo.Fields.Get(gateToken) != "" {
			t.Errorf("fields %v", r.echo.Fields)
		}
		if r := expect("nobody named", 200, "tool.example", "/x", "Cookie: "+GateCookie+"=nameless", "Nova-User: evil"); len(r.echo.Fields[UserField]) > 0 && r.echo.Fields.Get(UserField) != "" {
			t.Errorf("name %q", r.echo.Fields[UserField])
		}
		if r := expect("PassName is off", 200, "quiet.example", "/app", yes); r.echo.Fields.Get(UserField) != "" {
			t.Errorf("name %q", r.echo.Fields[UserField])
		}
		// What the application answers is not mistaken for the gate's word.
		for _, s := range []int{401, 403, 500, 502, 503} {
			if r := expect("own status", s, "tool.example", fmt.Sprintf("/x?status=%d", s), yes); r.echo == nil {
				t.Errorf("status %d was replaced", s)
			}
		}
		r, err := b.send("POST", true, "tool.example", "/x//y%2Fz?q=1", "the body", yes)
		if err != nil || r.echo == nil || r.echo.Body != 8 || r.echo.Method != "POST" {
			t.Fatalf("POST: %v %+v", err, r)
		}
		h := g.last()
		for k, v := range map[string]string{"Method": "GET", "Host": "tool.example", gateSite: "tool", gateMethod: "POST", gateURI: "/x//y%2Fz?q=1", gateAddress: "127.0.0.1"} {
			if strings.TrimSuffix(h.Get(k), ":18443") != v || len(h[http.CanonicalHeaderKey(k)]) != 1 {
				t.Errorf("the gate got %s = %q", k, h[k])
			}
		}
		n := g.count.Load()
		expect("open path", 200, "tool.example", "/hooks/x")
		expect("open pattern", 200, "tool.example", "/pub/a.js")
		if g.count.Load() != n {
			t.Error("the gate was asked about an open path")
		}
		g.srv.Close()
		expect("gate went away", 503, "tool.example", "/x", yes)
		expect("page of the gate that went away", 503, "tool.example", "/.nova-gate/start")
	})
}

func (b *bench) upgrade(host, uri, proto string, fields ...string) (net.Conn, *bufio.Reader, *http.Response, error) {
	c, err := tls.Dial("tcp", "127.0.0.1:18443", &tls.Config{InsecureSkipVerify: true, ServerName: host})
	if err != nil {
		return nil, nil, nil, err
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade, HTTP2-Settings\r\nHTTP2-Settings: x\r\nUpgrade: %s\r\n%s\r\n", uri, host, proto, strings.Join(append(fields, ""), "\r\n"))
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	return c, r, resp, err
}

func TestDOM02_T04_LastingConnections(t *testing.T) {
	each(t, false, func(t *testing.T, b *bench) {
		if b.kind != Apache {
			openGate(t, b.l.GateSocket)
		}
		for _, x := range [][3]string{{"shop.example", "/ws?a=1", "/ws?a=1"}, {"shop.example", "/api/ws", "/ws"}, {"tool.example", "/ws", "/ws"}} {
			if x[0] == "tool.example" && b.kind == Apache {
				continue
			}
			c, r, resp, err := b.upgrade(x[0], x[1], "websocket", "Sec-WebSocket-Version: 13", "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==", "Cookie: "+GateCookie+"=yes")
			if err != nil || resp.StatusCode != 101 || resp.Header.Get("X-Path") != x[2] {
				t.Fatalf("%v: %v %+v", x, err, resp)
			}
			io.WriteString(c, "hello")
			got := make([]byte, 5)
			if _, err := io.ReadFull(r, got); err != nil || string(got) != "hello" {
				t.Errorf("%v: %q %v", x, got, err)
			}
			c.Close()
		}
		if b.kind != Apache {
			c, _, resp, err := b.upgrade("tool.example", "/ws", "websocket")
			if err != nil || resp.StatusCode == 101 {
				t.Errorf("without the gate's yes: %v %v", resp, err)
			}
			c.Close()
		}
		// A tunnel with another protocol would go past the rules.
		c, _, resp, err := b.upgrade("shop.example", "/x", "h2c")
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("h2c: %v %v", resp, err)
		}
		x, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(x), "h2c") {
			t.Errorf("h2c is passed on: %s", x)
		}
		c.Close()
	})
}

func TestDOM02_T01_StreamsAndUploads(t *testing.T) {
	each(t, false, func(t *testing.T, b *bench) {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true}, Timeout: 40 * time.Second}
		tr := c.Transport.(*http.Transport)
		tr.TLSClientConfig.ServerName = "shop.example"
		do := func(method, uri string, body io.Reader) *http.Response {
			r, _ := http.NewRequest(method, "https://127.0.0.1:18443"+uri, body)
			r.Host = "shop.example"
			x, err := c.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			return x
		}
		r := do("GET", "/stream", nil)
		if r.ProtoMajor != 2 {
			t.Errorf("HTTP/%d instead of 2", r.ProtoMajor)
		}
		began := time.Now()
		first := make([]byte, 8)
		io.ReadFull(r.Body, first)
		if d := time.Since(began); d > 250*time.Millisecond {
			t.Errorf("the first event came after %v", d)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		const size = 100 << 20
		for _, known := range []bool{true, false} {
			var body io.Reader = io.LimitReader(zeros{}, size)
			q, _ := http.NewRequest("PUT", "https://127.0.0.1:18443/up", body)
			q.Host = "shop.example"
			if known {
				q.ContentLength = size
			}
			began = time.Now()
			r, err := c.Do(q)
			if err != nil {
				t.Fatal(err)
			}
			x, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if !strings.Contains(string(x), fmt.Sprintf(`"Body":%d`, size)) {
				t.Errorf("upload (length known: %v): %d %s", known, r.StatusCode, clip(string(x), 300))
			}
			t.Logf("%s: 100 MB in %v", b.kind, time.Since(began).Round(time.Millisecond))
		}
	})
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

func TestDOM02_T01_WeightsFieldsAndNames(t *testing.T) {
	each(t, false, func(t *testing.T, b *bench) {
		n := map[int]int{}
		for range 200 {
			r, err := b.get(true, "shop.example", "/mix")
			if err != nil || r.echo == nil {
				t.Fatal(err, r)
			}
			n[r.echo.Port]++
		}
		if n[18101] < 145 || n[18101] > 155 {
			t.Errorf("weights 30 and 10: %v", n)
		}
		r, _ := b.get(true, "shop.example", "/x")
		if r.Header.Get("X-Frame-Options") != "SAMEORIGIN" || r.Header.Get("X-Content-Type-Options") != "nosniff" || r.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("basic: %v", r.Header)
		}
		r, _ = b.get(true, "shop.example", "/x?status=404")
		if v := r.Header["X-Frame-Options"]; len(v) != 1 || v[0] != "DENY" {
			t.Errorf("the application's own field was changed: %q", v)
		}
		r, _ = b.get(true, "two.example", "/app")
		_ = r
		r, err := b.get(true, "rest.example", "/any%20thing?x")
		if err != nil || r.StatusCode != 503 || r.Header.Get("Retry-After") != "600" || !strings.Contains(r.body, "We&#39;re working &#123;on&#125; it&#58; &#36;5 &#92; 100 &#37;<br>Thanks &#38; bye") {
			t.Errorf("notice: %v %+v", err, r)
		}
		if strings.Contains(r.Header.Get("Content-Type"), "html") == false {
			t.Errorf("notice type %v", r.Header)
		}
		// Unknown names show nothing of a site.
		if r, err := b.get(false, "unknown.example", "/"); err == nil && (r.echo != nil || strings.Contains(r.body, "certificate") || r.Header.Get("Location") != "") {
			t.Errorf("unknown name on port 80: %d %s", r.StatusCode, r.body)
		}
		if r, err := b.raw(true, "shop.example", "GET / HTTP/1.1\r\nHost: unknown.example\r\nConnection: close\r\n\r\n"); err == nil && r.echo != nil {
			t.Error("unknown name shows a site")
		}
		// The site is chosen by Host, never by the name in the handshake.
		if b.kind != Apache {
			if r, err := b.raw(true, "shop.example", "GET / HTTP/1.1\r\nHost: tool.example\r\nConnection: close\r\n\r\n"); err == nil && r.echo != nil {
				t.Error("the name in the handshake opens the gate")
			}
		}
		if _, err := tls.Dial("tcp", "127.0.0.1:18443", &tls.Config{InsecureSkipVerify: true, ServerName: "shop.example", MaxVersion: tls.VersionTLS11, MinVersion: tls.VersionTLS10}); err == nil {
			t.Error("TLS 1.1 is accepted")
		}
	})
}

func TestDOM12_T01_Reports(t *testing.T) {
	each(t, true, func(t *testing.T, b *bench) {
		hit := func(agent string) {
			r, err := b.get(true, "shop.example:18443", "/seen//%2Fx?token=secret", "Referer: https://User:pw@Ref.Example:81/p?secret=1", "User-Agent: "+agent)
			if err != nil || r.echo == nil {
				t.Fatal(err, r)
			}
		}
		// Nobody listens: visitors notice nothing, and nothing is written.
		size := func() int64 {
			n := int64(0)
			for _, f := range []string{"/output.log", "/logs/error.log"} {
				if st, err := os.Stat(b.dir + f); err == nil {
					n += st.Size()
				}
			}
			return n
		}
		began, before := time.Now(), size()
		for range 200 {
			hit("nobody listens")
		}
		grown := size() - before
		t.Logf("%s without a receiver: 200 requests in %v, %d bytes in its log", b.kind, time.Since(began).Round(time.Millisecond), grown)
		if b.kind == Nginx {
			x, _ := os.ReadFile(b.dir + "/logs/error.log")
			for line := range strings.Lines(string(x)) {
				if !strings.Contains(line, "[info]") && !strings.Contains(line, "[notice]") {
					t.Log(line)
					break
				}
			}
		}
		// A few lines about the start may still come; 200 requests must not add one each.
		if x, _ := os.ReadFile(b.dir + "/output.log"); b.kind == Caddy && strings.Count(string(x[before:]), "\n") > 20 {
			t.Errorf("the journal is flooded: %s", clip(string(x[before:]), 1500))
		}
		l, err := net.ListenPacket("udp", "127.0.0.1:18500")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		agent := `Agent "x" \ ü {env.HOME} ` + strings.Repeat("a", 5000)
		next := func() Report {
			t.Helper()
			buf := make([]byte, 65536)
			l.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, _, err := l.ReadFrom(buf)
			if err != nil {
				t.Fatal(err)
			}
			r, ok := ParseReport(buf[:n])
			if !ok {
				t.Fatalf("not understood: %s", buf[:n])
			}
			if strings.Contains(string(buf[:n]), "secret") || strings.Contains(strings.Replace(string(buf[:n]), `"u":"127.0.0.1:`, "", 1), "127.0.0.1") {
				t.Errorf("too much is reported: %s", buf[:n])
			}
			return r
		}
		began = time.Now()
		hit(agent)
		r := next()
		want := Report{Key: "key-of-the-reports-1", Site: "shop", At: r.At, Method: "GET", Path: "/seen//%2Fx", Status: 200, Bytes: r.Bytes, Took: r.Took, Visitor: "127.0.0.0", Origin: "ref.example", Agent: r.Agent, Port: 18101}
		if r != want || r.Bytes < 100 || r.Took < 0 || r.Took == 0 && b.kind != Nginx || r.Took > 2*time.Second || r.At.Sub(began).Abs() > 3*time.Second || !strings.HasPrefix(r.Agent, `Agent "x" \ ü {env.HOME} aaa`) || len(r.Agent) > 200 {
			t.Errorf("%+v", r)
		}
		b.get(true, "shop.example:18443", "/"+strings.Repeat("%41", 5000), "Referer: about:blank")
		if r = next(); len(r.Path) != 1000 || r.Origin != "" || r.Agent != "" {
			t.Errorf("%d %q %q", len(r.Path), r.Origin, r.Agent)
		}
		b.get(true, "shop.example:18443", "/old")
		if r = next(); r.Status != 302 {
			t.Errorf("%+v", r)
		}
		b.get(true, "tool.example:18443", "/x")
		if r = next(); r.Status != 503 || r.Site != "tool" {
			t.Errorf("%+v", r)
		}
		b.get(true, "two.example:18443", "/app") // is not recorded
		b.get(false, "shop.example:18443", "/")  // only leads on
		b.get(true, "tool.example:18443", "/last")
		if r = next(); r.Path != "/last" {
			t.Errorf("%+v", r)
		}
	})
}
