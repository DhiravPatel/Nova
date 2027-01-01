package entrance

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func all(t *testing.T, f func(t *testing.T, b *bench)) {
	dir := folders(t)
	applications(t, 18101, 18102, 18103, 18104)
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := sample(dir, kind != Apache)
			s.Sites = append(s.Sites[:0:0], *siteOf(s, "rel"))
			f(t, bring(t, kind, s, t.TempDir()))
		})
	}
}

func siteOf(s *State, id string) *Site {
	for i := range s.Sites {
		if s.Sites[i].ID == id {
			return &s.Sites[i]
		}
	}
	return nil
}

func TestDEP20_T01_Maintenance(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		get := func(uri string, fields ...string) *reply {
			t.Helper()
			r, err := b.get(true, "rel.example", uri, fields...)
			if err != nil {
				t.Fatal(uri, err)
			}
			return r
		}
		yes := "Cookie: " + GateCookie + "=yes"
		look := func(what, uri string, fields ...string) {
			t.Helper()
			r := get(uri, append(fields, "Accept: text/html,application/json;q=0.5")...)
			if r.StatusCode != 503 || r.Header.Get("Retry-After") != "Mon, 03 Feb 2031 04:05:06 GMT" || r.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") ||
				!strings.Contains(r.body, "<h1 style='font-size:1.6rem'>Soon &#8220;&#60;b&#62;&#8221;</h1><p>Say &#34;&#123;ok&#125;&#34; for &#36;5 &#92; 100 &#37;<br>&#252;ber &#128512;</p><p>2031&#45;02&#45;03 04&#58;05 UTC</p>") {
				t.Errorf("%s: page %d %v %s", what, r.StatusCode, r.Header, clip(r.body, 900))
			}
			for _, accept := range []string{"application/json", "application/problem+json, */*;q=0.1", "APPLICATION/JSON"} {
				r = get(uri, append(fields, "Accept: "+accept)...)
				var x struct {
					Status                     int
					Reason, Title, Text, Until string
				}
				err := json.Unmarshal([]byte(r.body), &x)
				if err != nil || r.StatusCode != 503 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.Header.Get("Retry-After") != "Mon, 03 Feb 2031 04:05:06 GMT" || r.Header.Get("Cache-Control") != "no-store" ||
					x.Status != 503 || x.Reason != "maintenance" || x.Title != "Soon “<b>”" || x.Text != "Say \"{ok}\" for $5 \\ 100 %\nüber 😀" || x.Until != "2031-02-03T04:05:06Z" {
					t.Errorf("%s: data %v %d %v %s", what, err, r.StatusCode, r.Header, clip(r.body, 900))
				}
			}
		}
		look("closed", "/soon/x")
		look("closed for people too", "/soon/x", yes)
		look("without the gate", "/team/x", yes)
		g := openGate(t, b.l.GateSocket)
		look("stranger", "/team/x")
		look("broken gate", "/team/x", "Cookie: "+GateCookie+"=broken")
		look("a token is no person", "/team/x", "Nova-Gate-Token: yes")
		if b.kind == Apache {
			look("Apache lets nobody through", "/team/x", yes)
		} else {
			if r := get("/team/x%2Fy?z=1", yes, "Accept: application/json"); r.echo == nil || r.echo.URI != "/x%2Fy?z=1" || r.echo.Fields.Get("Cookie") != "" {
				t.Errorf("a person: %d %+v", r.StatusCode, r.echo)
			}
			if r, err := b.send("POST", true, "rel.example", "/team/x", "the body", yes); err != nil || r.echo == nil || r.echo.Body != 8 {
				t.Errorf("a person sends: %v %+v", err, r)
			}
		}
		g.srv.Close()
		look("the gate went away", "/team/x", yes)
		if r := get("/x"); r.echo == nil {
			t.Errorf("another route: %d", r.StatusCode)
		}
	})
}

func TestDEP18_T01_StaticRules(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		folder := siteOf(b.s, "rel").Routes[1].Target.Folder
		os.WriteFile(folder+"/../../../../../../outside.txt", []byte("SECRET"), 0o644)
		os.Symlink("/etc/passwd", folder+"/passwd.txt")
		os.Symlink("../../../../../../outside.txt", folder+"/outside.txt")
		long, not := "public, max-age=31536000, immutable", "no-cache"
		for uri, want := range map[string]string{
			"/one/": not, "/one/about.html": not, "/one/data.json": not, "/one/none/deep": not, "/one/img/photo-20240131.png": not, "/one/x-3f9a2b1c.html": not, "/one/assets/page.html": not,
			"/one/assets/app.js": long, "/one/a%20b/x.css": long, "/one/img/logo-3f9a2b1c.png": long,
		} {
			r, err := b.get(true, "rel.example", uri)
			if err != nil || r.StatusCode != 200 || strings.Join(r.Header["Cache-Control"], "|") != want || r.Header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s: %v %+v", uri, err, r)
				continue
			}
			// The browser asks again and gets a short answer with the same rule.
			tag := r.Header.Get("ETag")
			r, err = b.get(true, "rel.example", uri, "If-None-Match: "+tag)
			if tag == "" || err != nil || r.StatusCode != 304 || r.Header.Get("Cache-Control") != want {
				t.Errorf("%s again: %q %v %+v", uri, tag, err, r)
			}
		}
		for _, uri := range []string{"/one/assets/none.js", "/one/img/logo-3f9a2b1d.png", "/one/.env", "/one/passwd.txt", "/one/outside.txt", "/many/none", "/many/assets/none.js"} {
			r, err := b.get(true, "rel.example", uri)
			missing := err == nil && r.StatusCode == 404
			if strings.HasSuffix(uri, ".txt") {
				if b.kind == Caddy {
					continue // it follows every link; see ops.go of the helper
				}
				missing = missing || r.StatusCode == 403 || r.body == "start page"
			}
			if !missing || strings.Contains(r.body, "SECRET") || strings.Contains(r.body, "root:") || r.Header.Get("Cache-Control") == long {
				t.Errorf("%s: %v %+v", uri, err, r)
			}
		}
	})
}

func TestDEP23_ClosedAndSentAway(t *testing.T) {
	dir := folders(t)
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := sample(dir, kind != Apache)
			x := *siteOf(s, "rel")
			x.Routes = []Route{{ID: "gone", Path: "/gone", Target: Target{Kind: Gone}}, {ID: "away", Path: "/", Target: Target{Kind: Leads, To: "https://new.example/start"}}}
			s.Sites, s.Traffic = []Site{x}, nil
			b := bring(t, kind, s, t.TempDir())
			if r, err := b.get(true, "rel.example", "/gone/x"); err != nil || r.StatusCode != 410 || strings.Contains(r.body, "NOVA") {
				t.Errorf("closed: %v %+v", err, r)
			}
			if r, err := b.get(true, "rel.example", "/a/b?c=d"); err != nil || r.StatusCode != 302 || r.Header.Get("Location") != "https://new.example/start?c=d" {
				t.Errorf("sent away: %v %+v", err, r)
			}
		})
	}
}

func TestDEP07_T05_Trial(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		sides := map[int]int{}
		moved := 0
		for i := range 300 {
			agent := fmt.Sprintf("User-Agent: visitor %d", i)
			r, err := b.get(true, "rel.example", "/x", agent)
			if err != nil || r.echo == nil {
				t.Fatal(err, r)
			}
			first := r.echo.Port
			sides[first]++
			cookie := ""
			for _, c := range r.Cookies() {
				if c.Name == WayCookie {
					cookie = c.Name + "=" + c.Value
				}
			}
			if cookie == "" || strings.Contains(cookie, "181") {
				t.Fatalf("cookie %v", r.Header["Set-Cookie"])
			}
			if i%10 > 0 && first != 18103 {
				continue
			}
			for range 5 { // another network, the same browser
				if r, err = b.get(true, "rel.example", "/y", agent+" later", "Cookie: "+cookie); err != nil || r.echo == nil || r.echo.Port != first {
					moved++
				}
			}
		}
		t.Logf("%s: 9 to 1 became %v", b.kind, sides)
		if b.kind == Apache {
			// It counts all requests and not only the first ones of visitors.
			sides[18101], sides[18103] = sides[18101]+5*((sides[18101]+9)/10), 6*sides[18103]
			if n := sides[18103]; n < 20 || n > 80 {
				t.Errorf("shares of requests %v", sides)
			}
		} else if n := sides[18103]; n < 12 || n > 52 {
			t.Errorf("shares %v", sides)
		}
		if moved > 0 {
			t.Errorf("%d requests came to the other side", moved)
		}
		// An invented cookie is no error.
		if r, err := b.get(true, "rel.example", "/x", "Cookie: "+WayCookie+"=zzz"); err != nil || r.echo == nil {
			t.Errorf("%v %+v", err, r)
		}
	})
}

func TestDEP03_HookPassesToTheGate(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		post := func(uri, body string) *reply {
			t.Helper()
			r, err := b.send("POST", true, "rel.example", uri, body, "Nova-Gate-Site: evil", "Nova-Gate-Address: 6.6.6.6", "Nova_Gate_Site: evil")
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		if r := post(HookPath+"abc", "x"); r.StatusCode < 500 || r.echo != nil {
			t.Errorf("no gate: %d", r.StatusCode)
		}
		openGate(t, b.l.GateSocket)
		for range 20 { // Apache may remember for a moment that the gate was away
			if post(HookPath+"abc", "x").StatusCode == 200 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if r := post(HookPath+"abc", "x"); r.body != "gate POST "+HookPath+"abc rel 127.0.0.1" {
			t.Errorf("the gate got %d %s", r.StatusCode, r.body)
		}
		if r := post("/x", "x"); r.echo == nil || r.echo.Fields.Get(gateSite) != "" || r.echo.Fields.Get(gateAddress) != "" {
			t.Errorf("an application learns of the gate: %+v", r)
		}
	})
}

// A switch while many visitors are there: no request may fail, and whoever
// begins after it gets the new side. A connection that is open stays as long
// as the web server lets it.
func TestDEP07_T01_SwitchUnderLoad(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		var sent, lost, kept, resets atomic.Int64
		var after atomic.Bool
		stop := make(chan struct{})
		var wg sync.WaitGroup
		fail := func(format string, args ...any) {
			if lost.Add(1) <= 5 {
				t.Errorf(format, args...)
			}
		}
		for i := range 8 {
			wg.Go(func() {
				tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "rel.example"}, DisableKeepAlives: i%2 == 0, ForceAttemptHTTP2: i%4 == 1}
				defer tr.CloseIdleConnections()
				c := &http.Client{Transport: tr, Timeout: 10 * time.Second}
				for {
					select {
					case <-stop:
						return
					case <-time.After(5 * time.Millisecond):
					}
					method, body := "GET", io.Reader(nil)
					if i%2 == 0 {
						method, body = "POST", strings.NewReader("the body")
					}
					r, _ := http.NewRequest(method, "https://127.0.0.1:18443/x", body)
					r.Host = "rel.example"
					begun := after.Load()
					x, err := c.Do(r)
					sent.Add(1)
					if err != nil {
						// Apache closes kept connections without a word when it
						// reads its settings anew, so what is under way there is lost.
						// Caddy drops connections that wait in the queue of its old
						// socket; see docs/decisions/releases.md. Nothing else is
						// tolerated, and nothing at all where Linux moves them.
						switch reset := errors.Is(err, syscall.ECONNRESET); {
						case b.kind == Apache && i%2 == 1:
							kept.Add(1)
						case b.kind == Caddy && reset && !moves():
							resets.Add(1)
						default:
							fail("lost: %v", err)
						}
						continue
					}
					text, err := io.ReadAll(x.Body)
					x.Body.Close()
					var e echo
					if json.Unmarshal(text, &e); err != nil || x.StatusCode != 200 || e.Port == 0 {
						fail("lost: %v %d %s", err, x.StatusCode, clip(string(text), 200))
					}
					if begun && e.Port != 18104 {
						fail("after the switch, port %d", e.Port)
					}
				}
			})
		}
		ws, r, resp, err := b.upgrade("rel.example", "/ws", "websocket", "Sec-WebSocket-Version: 13", "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==")
		if err != nil || resp.StatusCode != 101 {
			t.Fatal(err, resp)
		}
		defer ws.Close()
		time.Sleep(500 * time.Millisecond)
		s := *b.s
		var took time.Duration
		for i := range 6 {
			s.Sites = []Site{*siteOf(b.s, "rel")}
			x := &s.Sites[0]
			x.Routes = append([]Route{}, x.Routes...)
			x.Routes[0].Target = Target{Kind: Ports, Ports: []Backend{{"127.0.0.1", []int{18102, 18103, 18101, 18102, 18103, 18104}[i], 1}}}
			s.Version++
			began := time.Now()
			b.change(t, &s)
			took = max(took, time.Since(began))
			time.Sleep(150 * time.Millisecond)
		}
		// The old processes of nginx accept for a moment longer, so one new
		// answer is not enough. DOM looks in the same way.
		for good := 0; good < 25; good++ {
			if r, err := b.get(false, LiveName, LivePath); err != nil || r.body != fmt.Sprint(s.Version) {
				good = 0
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(time.Second) // for connections that an old process still holds
		after.Store(true)
		time.Sleep(500 * time.Millisecond)
		close(stop)
		wg.Wait()
		t.Logf("%s: %d requests during 6 switches, %d lost, %d on kept connections, %d resets by Caddy, the slowest switch took %v, the open connection %s", b.kind, sent.Load(), lost.Load(), kept.Load(), resets.Load(), took.Round(time.Millisecond), alive(ws, r))
	})
}

// moves tells whether Linux gives waiting connections of a closed socket to
// another one on the same port.
func moves() bool {
	b, _ := os.ReadFile("/proc/sys/net/ipv4/tcp_migrate_req")
	return strings.TrimSpace(string(b)) == "1"
}

func alive(c net.Conn, r *bufio.Reader) string {
	c.SetDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(c, "hello")
	x := make([]byte, 5)
	if _, err := io.ReadFull(r, x); err != nil {
		return "was closed"
	}
	return "goes on"
}

func TestDEP07_T05_PortInReports(t *testing.T) {
	all(t, func(t *testing.T, b *bench) {
		if b.kind == Apache {
			t.Skip("Apache reports nothing")
		}
		l, err := net.ListenPacket("udp", "127.0.0.1:18500")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		for uri, port := range map[string]int{"/soon/but": 18104, "/soon/x": 0, "/one/": 0, "/soon/but?status=500": 18104} {
			b.get(true, "rel.example:18443", uri)
			buf := make([]byte, 65536)
			l.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, _, err := l.ReadFrom(buf)
			if err != nil {
				t.Fatal(err)
			}
			if r, ok := ParseReport(buf[:n]); !ok || r.Port != port || r.Site != "rel" {
				t.Errorf("%s: %v %+v %s", uri, ok, r, buf[:n])
			}
		}
	})
}

func TestDEP18_FoldersOfReleases(t *testing.T) {
	at := func(f string) error {
		s := sample("/srv", false)
		x := siteOf(s, "rel")
		x.Routes[1].Target.Folder = f
		return Check(s, Rules{Folders: []string{"/srv"}, Homes: []string{"/srv/home", "/home/anna"}})
	}
	for _, f := range []string{"/home/anna/" + strings.TrimPrefix(releaseFolder, "home/")} {
		if err := at(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	good := "/home/anna/.local/share/nova/releases/shop12345678/release12345"
	for _, f := range []string{"", "/home/anna", "/home/anna/.ssh", filepath.Dir(good), filepath.Dir(filepath.Dir(good)), good + "/", good + "/sub", good + "/..", "/home/bert" + strings.TrimPrefix(good, "/home/anna"), "/root" + strings.TrimPrefix(good, "/home/anna"),
		"/home/anna/x/../.local/share/nova/releases/shop12345678/release12345", "/home/anna/.local/share/nova/releases/shop12345678/.elease12345", "/home/anna/.local/share/nova/releases/SHOP12345678/release12345", "/srv/shop"} {
		if at(f) == nil {
			t.Errorf("%q is allowed", f)
		}
	}
	// The kind that people choose never opens such a place.
	s := sample("/srv", false)
	siteOf(s, "rel").Routes[1].Target = Target{Kind: Folder, Folder: good}
	if Check(s, Rules{Folders: []string{"/srv", "/home/anna"}, Homes: []string{"/srv/home", "/home/anna"}}) == nil {
		t.Error("a chosen folder may lie in .local")
	}
}
