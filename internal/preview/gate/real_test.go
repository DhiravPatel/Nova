package gate

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/release/hook"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	realHTTP, realHTTPS = 19080, 19443
	realApp, realPort   = 19010, 19050
)

// The renderers cannot import this package, so they name the fields again.
func TestFieldsAsRendered(t *testing.T) {
	s := &entrance.State{Version: 1, Oldest: "1.2", Sites: []entrance.Site{protected("s1", "a.example")}}
	for _, kind := range []string{entrance.Nginx, entrance.Caddy} {
		l := entrance.System("2.6.2")
		if kind == entrance.Nginx {
			l = entrance.System("1.24.0")
		}
		files, err := entrance.Render(kind, s, l)
		if err != nil {
			t.Fatal(err)
		}
		all := ""
		for _, b := range files {
			all += string(b)
		}
		for _, f := range []string{CheckPath, FieldSite, FieldMethod, FieldURI, FieldAddress, FieldToken, AnswerName} {
			if !strings.Contains(all, f) {
				t.Errorf("%s does not know %s", kind, f)
			}
		}
		if !strings.Contains(strings.ReplaceAll(strings.ToLower(all), "_", "-"), strings.ToLower(AnswerTo)) {
			t.Errorf("%s does not know %s", kind, AnswerTo)
		}
	}
}

func protected(id, name string) entrance.Site {
	return entrance.Site{ID: id, Names: []string{name}, Certificate: "c1", Headers: "off", Record: true, Redirects: []entrance.Redirect{},
		Gate:   &entrance.Gate{Open: []string{"/hooks"}, PassName: true},
		Routes: []entrance.Route{{ID: "r", Path: "/", Target: entrance.Target{Kind: entrance.Ports, Ports: []entrance.Backend{{Address: "127.0.0.1", Port: realApp, Weight: 1}}}}}}
}

// TestDOM08_T01_RealWebServers goes the whole way: browser, web server, gate,
// Core (invented) and application. The servers lie unpacked below
// $NOVA_SERVERS or ~/ws-a/root, see internal/entrance.
func TestDOM08_T01_RealWebServers(t *testing.T) {
	root := os.Getenv("NOVA_SERVERS")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, "ws-a", "root")
	}
	for _, x := range []struct{ kind, file, version string }{{entrance.Nginx, "usr/sbin/nginx", "1.24.0"}, {entrance.Caddy, "usr/bin/caddy", "2.6.2"}} {
		t.Run(x.kind, func(t *testing.T) {
			bin := filepath.Join(root, x.file)
			if _, err := os.Stat(bin); err != nil {
				t.Skip("no " + bin)
			}
			real1(t, root, x.kind, bin, x.version)
		})
	}
}

func real1(t *testing.T, root, kind, bin, version string) {
	f := newFake(t)
	f.sites.Traffic = &Traffic{Port: realPort, Key: webKey}
	f.sites.Sites = append(f.sites.Sites, Site{ID: "s4", Names: []string{"work.example"}, Kind: "people", Home: "https://nova.example"})
	f.good["s4 "+tokenA] = "ann"
	dir := filepath.Dir(f.path)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	g := New(Options{Core: rpc.Unix(f.path), Log: slog.New(slog.DiscardHandler)})
	g.count.every = 200 * time.Millisecond
	sock, err := listen(filepath.Join(dir, "gate"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { g.follow(ctx) })
	wg.Go(func() { g.count.run(ctx) })
	wg.Go(func() { _ = g.Serve(ctx, sock) })
	t.Cleanup(func() { cancel(); wg.Wait() })

	// The application tells what it received.
	app, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", realApp))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "websocket" {
			c, rw, _ := w.(http.Hijacker).Hijack()
			defer c.Close()
			fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Saw: %s|%s\r\n\r\n", r.Header.Get("Nova-User"), r.Header.Get("Cookie"))
			_ = rw.Flush()
			line, _ := rw.ReadString('\n')
			_, _ = c.Write([]byte("echo " + line))
			return
		}
		fmt.Fprintf(w, "app %s user=%q cookie=%q", r.RequestURI, r.Header.Get("Nova-User"), r.Header.Get("Cookie"))
		for n := range r.Header {
			if strings.HasPrefix(strings.ToLower(strings.ReplaceAll(n, "_", "-")), "nova-gate") {
				fmt.Fprintf(w, " LEAK %s", n)
			}
		}
	})}
	go srv.Serve(app)
	t.Cleanup(func() { srv.Close() })

	// A site without protection, during maintenance.
	work := protected("s4", "work.example")
	work.Gate, work.Hooks = nil, true
	work.Routes[0].Notice = &entrance.Notice{Title: "Back <soon>", Text: "New shelves.", Retry: 300, People: true}
	state := &entrance.State{Version: 7, Oldest: "1.2", Traffic: &entrance.Traffic{Port: realPort, Key: webKey, Visitors: entrance.Shortened},
		Sites: []entrance.Site{protected("s1", "a.example"), protected("s2", "b.example"), work}}
	l := entrance.Layout{Root: dir + "/root", Proof: dir + "/proof", GateSocket: dir + "/gate", HTTP: realHTTP, HTTPS: realHTTPS, Alone: true, Version: version}
	startServer(t, root, kind, bin, dir, l, state)

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", realHTTPS))
		}}}
	t.Cleanup(c.CloseIdleConnections)
	get := func(method, u, body string, fields ...string) (*http.Response, string) {
		t.Helper()
		r, _ := http.NewRequest(method, u, strings.NewReader(body))
		r.Header.Set("Accept", "text/html")
		r.Header.Set("User-Agent", browserUA)
		for _, f := range fields {
			n, v, _ := strings.Cut(f, ": ")
			r.Header.Add(n, v)
		}
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}
	until(t, func() bool {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", realHTTPS))
		if err == nil {
			c.Close()
		}
		return err == nil
	})
	expect := func(what string, r *http.Response, body string, status int, location, text string) {
		t.Helper()
		if r.StatusCode != status || r.Header.Get("Location") != location || !strings.Contains(body, text) || strings.Contains(body, "LEAK") {
			t.Fatalf("%s: %d, Location %q, %s", what, r.StatusCode, r.Header.Get("Location"), body)
		}
	}

	// Caddy 2.6 writes the report of a port other than 443 only if the visitor
	// names that port. nginx does not pass the port on. With 443 both agree.
	siteA, siteB := "https://a.example", "https://b.example"
	if kind == entrance.Caddy {
		siteA, siteB = siteA+fmt.Sprint(":", realHTTPS), siteB+fmt.Sprint(":", realHTTPS)
	}

	// People.
	r, body := get("GET", siteA+"/deep?x=1&y=2", "")
	expect("stranger", r, body, 302, "/.nova-gate/start?to=%2Fdeep%3Fx%3D1%26y%3D2", "")
	r, body = get("GET", siteA+r.Header.Get("Location"), "")
	mark := markOf(r)
	expect("start", r, body, 302, "https://nova.example/gate/s1?to="+url.QueryEscape("/deep?x=1&y=2"+markSign+mark), "")
	f.mu.Lock() // NOVA gives a pass for exactly this path
	f.passes[passA] = Entered{Token: tokenA, Until: time.Now().Add(time.Hour).Format(time.RFC3339), To: "/deep?x=1&y=2" + markSign + mark}
	f.mu.Unlock()
	r, body = get("GET", siteA+"/data", "", "Sec-Fetch-Mode: cors")
	expect("script", r, body, 401, "", "")
	r, body = get("POST", siteA+"/data", "x=1")
	expect("form", r, body, 401, "", "")
	r, body = get("GET", siteA+"/hooks/x", "", "Nova-User: root", "Nova-Gate-Site: s2")
	expect("open path", r, body, 200, "", `user=""`)
	r, body = get("GET", siteA+"/", "", "Nova-User: root", "Nova-Gate-Site: s2", "Nova-Gate-Method: GET", "Nova-Gate-Address: 127.0.0.1")
	expect("invented fields", r, body, 302, "/.nova-gate/start?to=%2F", "")
	r, body = get("GET", siteA+"/.nova-gate/in?pass="+passA, "")
	expect("pass", r, body, 303, "/.nova-gate/ready?to=%2Fdeep%3Fx%3D1%26y%3D2", "")
	r, body = get("GET", siteA+r.Header.Get("Location"), "")
	expect("ready", r, body, 303, "/deep?x=1&y=2", "")
	r, body = get("GET", siteA+"/deep?x=1&y=2", "", "Nova-User: root", "Cookie: mine=1")
	expect("signed in", r, body, 200, "", `app /deep?x=1&y=2 user="ann"`)
	if strings.Contains(body, "nova-gate") || !strings.Contains(body, "mine=1") {
		t.Fatal(body)
	}
	// A live connection needs the same token.
	live := func(cookie string) (string, *http.Response) {
		t.Helper()
		c, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", realHTTPS), &tls.Config{InsecureSkipVerify: true, ServerName: "a.example", NextProtos: []string{"http/1.1"}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "GET /live HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nAccept: text/html\r\nCookie: %s\r\n\r\n", strings.TrimPrefix(siteA, "https://"), cookie)
		b := bufio.NewReader(c)
		r, err := http.ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != 101 {
			return "", r
		}
		fmt.Fprint(c, "hello\n")
		line, _ := b.ReadString('\n')
		return line, r
	}
	if _, r := live("mine=1"); r.StatusCode != 401 {
		t.Fatal("live connection of a stranger:", r.StatusCode)
	}
	if line, r := live("mine=1; " + entrance.GateCookie + "=" + tokenA); line != "echo hello\n" || r.Header.Get("X-Saw") != "ann|mine=1" {
		t.Fatalf("live connection: %q %v", line, r)
	}
	// The same token at another site, and a program.
	r, body = get("GET", siteB+"/", "", "Cookie: "+entrance.GateCookie+"="+tokenA)
	expect("stolen token", r, body, 302, "/.nova-gate/start?to=%2F", "")
	if r, body = get("POST", siteA+"/api", "x=1", "Nova-Gate-Token: "+program); r.StatusCode != 200 || !strings.Contains(body, `user="robot"`) || strings.Contains(body, "LEAK") {
		t.Fatal(r.StatusCode, body)
	}
	// Password.
	at := siteB + "/.nova-gate/start?to=%2Fpage"
	r, body = get("GET", at, "")
	expect("password page", r, body, 200, "", `type="password"`)
	form := []string{"Origin: " + siteB, "Content-Type: application/x-www-form-urlencoded"}
	r, body = get("POST", at, "password=wrong", form...)
	expect("wrong password", r, body, 401, "", textWrong)
	r, body = get("POST", at, "password=right", "Origin: https://evil.example", form[1])
	expect("foreign form", r, body, 403, "", "another page")
	r, body = get("POST", at, "password=right", form...)
	expect("password", r, body, 303, "/.nova-gate/ready?to=%2Fpage", "")
	f.mu.Lock()
	if f.last.Address != "127.0.0.1" {
		t.Error("address of the visitor:", f.last.Address)
	}
	f.mu.Unlock()
	r, body = get("GET", siteB+"/page", "")
	expect("after the password", r, body, 200, "", "app /page")

	// DEP-20: the notice, and people who pass it. DEP-03: messages of a code host.
	siteW := strings.Replace(siteA, "a.example", "work.example", 1)
	r, body = get("GET", siteW+"/cart", "")
	expect("notice", r, body, 503, "", "Back &#60;soon&#62;")
	if r.Header.Get("Retry-After") != "300" {
		t.Error("Retry-After:", r.Header.Get("Retry-After"))
	}
	r, body = get("GET", siteW+"/cart", "", "Nova-Gate-Token: "+tokenA)
	expect("a token in a field", r, body, 503, "", "New shelves.")
	r, body = get("GET", siteW+"/.nova-gate/start?to=/cart", "")
	if to := r.Header.Get("Location"); r.StatusCode != 302 || !strings.HasPrefix(to, "https://nova.example/gate/s4?to=%2Fcart") {
		t.Fatal(r.StatusCode, to, body)
	}
	r, body = get("GET", siteW+"/cart", "", "Cookie: mine=1; "+entrance.GateCookie+"="+tokenA)
	expect("signed in during maintenance", r, body, 200, "", "app /cart")
	if strings.Contains(body, "nova-gate") || !strings.Contains(body, "mine=1") {
		t.Fatal(body)
	}
	r, body = get("GET", siteW+"/cart", "", "Cookie: "+entrance.GateCookie+"="+tokenB)
	expect("a wrong token during maintenance", r, body, 503, "", "New shelves.")
	id := "abcdefghijklmnopqrstuvwxyz"
	r, body = get("POST", siteW+entrance.HookPath+id, `{"ref":"refs/heads/main"}`, "X-Hub-Signature-256: sha256=00", "Cookie: secret=1")
	expect("message", r, body, 204, "", "")
	select {
	case w := <-f.wishes:
		if w.Action != hook.Action || !strings.Contains(string(w.Input), id) || !strings.Contains(string(w.Input), "sha256=00") || strings.Contains(string(w.Input), "secret=1") || w.Meta.IP.String() != "127.0.0.1" {
			t.Fatalf("%+v %s", w, w.Input)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message did not arrive")
	}
	r, body = get("GET", siteW+entrance.HookPath+id, "")
	expect("a browser at the place for messages", r, body, 404, "", "")
	r, body = get("POST", siteW+entrance.HookPath+id, strings.Repeat("x", hook.MaxBody+1))
	if r.StatusCode != 413 {
		t.Fatal("too large:", r.StatusCode, body)
	}
	r, _ = get("POST", siteB+entrance.HookPath+id, "{}")
	if r.StatusCode == 204 {
		t.Fatal("a site without releases takes messages")
	}

	// What the question adds to a request.
	speed := func(u string) time.Duration {
		var took []time.Duration
		for range 400 {
			began := time.Now()
			if r, _ := get("GET", u, ""); r.StatusCode != 200 {
				t.Fatal(r.StatusCode)
			}
			took = append(took, time.Since(began))
		}
		slices.Sort(took)
		t.Logf("%s: median %v, 95 of 100 below %v", u, took[200], took[380])
		return took[200]
	}
	free, asked := speed(siteA+"/hooks/x"), speed(siteA+"/x")
	t.Logf("%s: the gate adds %v", kind, asked-free)
	if asked-free > 3*slack*time.Millisecond {
		t.Error("too slow")
	}

	// Numbers of all this arrive.
	var got, pages int64
	for end := time.After(10 * time.Second); got < 800; {
		select {
		case b := <-f.batches:
			for _, m := range b.Minutes {
				got += m.People + m.Robots
			}
			for _, p := range b.Pages {
				if p.Path == "/hooks/x" {
					pages += p.Count
				}
			}
		case <-end:
			t.Fatalf("%d requests were reported", got)
		}
	}
	t.Logf("%s reported %d requests, %d of /hooks/x", kind, got, pages)

	// Leaving, and then nobody at the gate at all.
	r, body = get("POST", siteA+"/.nova-gate/out", "", "Origin: "+siteA)
	expect("out", r, body, 200, "", "signed out")
	r, body = get("GET", siteA+"/", "")
	expect("after leaving", r, body, 302, "/.nova-gate/start?to=%2F", "")
	// Core goes away: closed when the last answer is five seconds old.
	f.stop()
	away := time.Now()
	for {
		if r, body = get("GET", siteB+"/page", ""); r.StatusCode != 200 {
			break
		}
		if time.Since(away) > 5500*time.Millisecond {
			t.Fatal("open without Core")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if r.StatusCode < 500 || strings.Contains(body, "app ") {
		t.Fatal("without Core:", r.StatusCode, body)
	}
	t.Logf("%s: %d after %v without Core", kind, r.StatusCode, time.Since(away).Round(10*time.Millisecond))
	cancel()
	wg.Wait()
	if r, body = get("GET", siteB+"/page", ""); r.StatusCode < 500 || strings.Contains(body, "app ") {
		t.Fatal("open without the gate:", r.StatusCode, body)
	}
	if r, _ = get("GET", siteB+"/hooks/x", ""); r.StatusCode != 200 {
		t.Fatal("an open path needs no gate", r.StatusCode)
	}
	u, _ := url.Parse(siteA)
	if len(jar.Cookies(u)) != 0 {
		t.Fatal("the cookie stayed in the browser")
	}
}

func startServer(t *testing.T, root, kind, bin, dir string, l entrance.Layout, s *entrance.State) {
	files, err := entrance.Render(kind, s, l)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, b []byte) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for n, b := range files {
		write(filepath.Join(l.Current(), n), b)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	crt := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"a.example", "b.example"}}
	der, err := x509.CreateCertificate(rand.Reader, crt, crt, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := x509.MarshalPKCS8PrivateKey(k)
	write(l.Chain("c1"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	write(l.Key("c1"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
	inc := string(entrance.Include(kind, l))
	var args []string
	if kind == entrance.Nginx {
		text := "pid " + dir + "/pid;\nworker_processes 1;\ndaemon off;\nerror_log " + dir + "/error.log;\nevents {}\nhttp {\naccess_log off;\n"
		for _, x := range []string{"client_body", "proxy", "fastcgi", "uwsgi", "scgi"} {
			text += x + "_temp_path " + dir + "/tmp_" + x + ";\n"
		}
		write(dir+"/conf", []byte(text+inc+"}\n"))
		args = []string{"-p", dir, "-c", dir + "/conf", "-e", dir + "/error.log"}
	} else {
		write(dir+"/conf", []byte(fmt.Sprintf("{\n\tadmin off\n\thttp_port %d\n\thttps_port %d\n\tauto_https disable_redirects\n}\n", l.HTTP, l.HTTPS)+inc))
		args = []string{"run", "--config", dir + "/conf", "--adapter", "caddyfile"}
	}
	out, _ := os.Create(dir + "/output")
	c := exec.Command(bin, args...)
	c.Env, c.Dir, c.Stdout, c.Stderr = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME="+dir, "XDG_CONFIG_HOME="+dir), dir, out, out
	if libs, _ := filepath.Glob(root + "/usr/lib/*-linux-gnu"); len(libs) > 0 {
		c.Env = append(c.Env, "LD_LIBRARY_PATH="+libs[0])
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.Process.Signal(syscall.SIGTERM)
		time.AfterFunc(5*time.Second, func() { _ = c.Process.Kill() })
		_ = c.Wait()
		if t.Failed() {
			for _, n := range []string{"output", "error.log"} {
				b, _ := os.ReadFile(filepath.Join(dir, n))
				t.Logf("%s: %s", n, b[max(0, len(b)-2500):])
			}
		}
	})
}
