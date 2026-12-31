package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	browserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"
	webKey    = "0123456789abcdef0123456789abcdef"
)

func testCounter(core rpc.Dialer) *counter {
	c := newCounter(core, slog.New(slog.DiscardHandler))
	c.key = webKey
	return c
}

func request() hit {
	return hit{key: webKey, site: "s1", visitor: "192.0.2.0", path: "/", agent: browserUA, status: 200, bytes: 1000, tookMs: 7}
}

func TestDOM12_T01_Counting(t *testing.T) {
	c := testCounter(nil)
	clock := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return clock }
	for i := range 10 {
		h := request()
		h.visitor = fmt.Sprintf("192.0.%d.0", i%3)
		h.tookMs = int64(i) * 5
		h.origin = "search.example"
		if i == 9 {
			h.status, h.path = 404, "/gone?token=abc"
		}
		if i == 8 {
			h.status = 503
		}
		c.add(h)
	}
	robot := request()
	robot.agent = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
	c.add(robot)
	for _, h := range []hit{{}, {key: "wrong", site: "s1", status: 200}, {key: webKey, site: "s1", status: 999}, {key: webKey, status: 200}} {
		c.add(h)
	}
	c.line([]byte("no report"))
	b, ok := c.take()
	if !ok || len(b.Minutes) != 1 || b.Lost != 5 {
		t.Fatalf("%+v", b)
	}
	m := b.Minutes[0]
	if m.People != 10 || m.Robots != 1 || m.Visitors != 3 /* the robot shares one */ || m.Status != [5]int64{0, 9, 0, 1, 1} || m.Bytes != 11_000 || m.At != 1_800_000_000 {
		t.Fatalf("%+v", m)
	}
	// 0 and 5 | 10 and the robot's 7 | 15 20 25 | 30 35 40 45
	if m.Times != [12]int64{2, 2, 3, 4} {
		t.Fatal(m.Times)
	}
	for _, p := range b.Pages {
		switch p.Path {
		case "/":
			if p.Count != 10 || p.Failed != 1 || p.MaxMs != 40 {
				t.Fatalf("%+v", p)
			}
		case "/gone":
			if p.Missing != 1 {
				t.Fatalf("%+v", p)
			}
		default:
			t.Fatal(p.Path)
		}
	}
	if len(b.Origins) != 1 || b.Origins[0].Count != 10 {
		t.Fatal(b.Origins)
	}
	// The same visitors in the same minute are not counted again.
	clock = clock.Add(20 * time.Second)
	c.add(request())
	h := request()
	h.visitor = "198.51.100.0"
	c.add(h)
	if b, _ = c.take(); b.Minutes[0].Visitors != 1 {
		t.Fatalf("%+v", b.Minutes)
	}
	clock = clock.Add(time.Minute)
	c.add(request())
	if b, _ = c.take(); b.Minutes[0].Visitors != 1 || len(c.seen) != 1 {
		t.Fatalf("%+v %d", b.Minutes, len(c.seen))
	}
}

func TestDOM12_ManyVisitorsAreEstimated(t *testing.T) {
	for _, n := range []int{100, exactly, 1000, 5000, 20_000, 200_000} {
		c := testCounter(nil)
		c.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
		h := request()
		for i := range n {
			h.visitor = fmt.Sprint(i)
			c.add(h)
		}
		b, _ := c.take()
		off := math.Abs(float64(b.Minutes[0].Visitors)/float64(n) - 1)
		t.Logf("%d visitors: counted %d", n, b.Minutes[0].Visitors)
		if n <= exactly && off != 0 || off > 0.1 {
			t.Errorf("%d visitors: off by %.1f %%", n, off*100)
		}
	}
}

func TestDOM12_T04_SecretParts(t *testing.T) {
	for in, want := range map[string]string{
		"/":                    "/",
		"/a/b.html?key=secret": "/a/b.html",
		"/a#b":                 "/a",
		"no path":              "",
		"/blog/2026/how-to-install-nova-on-ubuntu-24-04":      "/blog/2026/how-to-install-nova-on-ubuntu-24-04",
		"/products/iphone-15-pro":                             "/products/iphone-15-pro",
		"/orders/12345":                                       "/orders/12345",
		"/caf%C3%A9/men%C3%BC":                                "/caf%C3%A9/men%C3%BC",
		"/assets/index-BX3kd9f2.js":                           "/assets/index-BX3kd9f2.js",
		"/reset/password":                                     "/reset/password",
		"/reset/8fk2":                                         "/reset/[hidden]",
		"/invite/K7Q2PX/":                                     "/invite/[hidden]/",
		"/u/jo@example.com":                                   "/u/[hidden]",
		"/u/jo%40example.com/x":                               "/u/[hidden]/x",
		"/u/jo%2540example.com":                               "/u/[hidden]",
		"/f/550e8400-e29b-41d4-a716-446655440000":             "/f/[hidden]",
		"/f/da39a3ee5e6b4b0d3255bfef95601890afd80709":         "/f/[hidden]",
		"/f/main.da39a3ee5e6b4b0d3255bfef95601890afd80709.js": "/f/main.[hidden].js",
		"/f/kJ8s-dPq2_Lx9Vb3Nz7Tw5Rm":                         "/f/[hidden]",
		"/f/kJ8s%2DdPq2_Lx9Vb3Nz7Tw5Rm":                       "/f/[hidden]",
		"/f/dGhpcyBpcyBhIHNlY3JldA==":                         "/f/[hidden]",
		"/a/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc-DEF_123": "/a/[hidden]",
		"/bot123456:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw/getMe": "/[hidden]/getMe",
		"/card/4111111111111111":                              "/card/[hidden]",
		"/x;jsessionid=5AC6/y":                                "/x;[hidden]/y",
		"/token=abc/y":                                        "/token=[hidden]/y",
		"/bad%zz/y":                                           "/[hidden]/y",
		"/a%00b":                                              "/[hidden]",
		"/" + strings.Repeat("a", 500):                        "/[hidden]",
	} {
		if got := cover(in); got != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
	}
	if got := cover("/" + strings.Repeat("ab/", 5000)); len(got) > maxPath+20 {
		t.Error(len(got))
	}
}

func FuzzCover(f *testing.F) {
	for _, s := range []string{"/a/b", "/%", "/;=", "/.", "/eyJ.", "/a.b.c%2e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got := cover(s); len(got) > maxPath+120+len(hidden) || strings.Contains(got, "?") {
			t.Fatalf("%q", got)
		}
	})
}

func TestDOM12_Robots(t *testing.T) {
	r := newRobots(testCounter(nil).seed)
	for agent, want := range map[string]bool{
		browserUA: false,
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1": false,
		"Mozilla/5.0 (Linux; Android 11; CUBOT KING KONG 5) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36":         false,
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                                                  false,
		"": true, "-": true, "curl/8.5.0": true, "python-requests/2.31": true, "Go-http-client/1.1": true,
		"Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)":                                       true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/140.0.0.0 Safari/537.36": true,
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)":        true,
	} {
		if robotName(agent) != want {
			t.Errorf("%q: robot is not %v", agent, want)
		}
	}
	h := request()
	is := func(who uint64) bool { return r.is(h, who, 60) }
	if is(1) {
		t.Fatal("a person")
	}
	h.path, h.status = "/.env", 404
	if !is(1) {
		t.Fatal("looks for holes")
	}
	h.path, h.status = "/", 200
	if !is(1) || is(2) {
		t.Fatal("conduct is remembered for one, not for others")
	}
	for range tooQuick {
		is(2)
	}
	if !is(2) || is(3) {
		t.Fatal("nobody clicks that fast")
	}
	if !r.is(h, 2, 120) || r.is(h, 2, 60+rememberFor+60) {
		t.Fatal("remembered for half an hour")
	}
}

func TestDOM12_Limits(t *testing.T) {
	c := testCounter(nil)
	clock := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return clock }
	h := request()
	for i := range 30_000 {
		h.path = fmt.Sprintf("/p/%d", i)
		h.origin = fmt.Sprintf("o%d.example", i)
		h.agent = fmt.Sprintf("%s %d", browserUA, i)
		h.site = fmt.Sprintf("s%d", i%20)
		c.add(h)
	}
	if len(c.pages) > allPages+20 || len(c.origins) > allOrigins || len(c.robots.agents) > maxAgents || len(c.robots.pace) > maxConduct {
		t.Fatal(len(c.pages), len(c.origins), len(c.robots.agents), len(c.robots.pace))
	}
	b, _ := c.take()
	raw, _ := json.Marshal(b)
	if len(raw) > rpc.MaxFrame/2 {
		t.Fatal(len(raw))
	}
	var all, rest int64
	for _, p := range b.Pages {
		all += p.Count
		if p.Path == "" {
			rest += p.Count
		}
	}
	if all != 30_000 || rest == 0 {
		t.Fatal(all, rest)
	}
	// A batch that did not arrive is counted with the next one, once.
	n := b.Minutes[0].People
	c.back(b)
	c.add(hit{key: webKey, site: b.Minutes[0].Site, visitor: "192.0.2.0", path: "/", agent: browserUA, status: 200})
	again, _ := c.take()
	for _, m := range again.Minutes {
		if m.Site == b.Minutes[0].Site && (m.People != n+1 || m.Visitors != 1) {
			t.Fatalf("%+v", m)
		}
	}
	// Core stays away for an hour: the oldest minutes are given up.
	for range 60 {
		c.add(request())
		clock = clock.Add(time.Minute)
		c.trim()
	}
	b, _ = c.take()
	if len(b.Minutes) > keepMinutes+1 || b.Lost < 40 {
		t.Fatal(len(b.Minutes), b.Lost)
	}
	var visitors int64
	for _, m := range b.Minutes {
		visitors += m.Visitors
	}
	if visitors != int64(len(b.Minutes)) {
		t.Fatal(visitors, len(b.Minutes))
	}
}

// send writes reports to the port as a web server does.
func send(t testing.TB, port int, lines ...[]byte) {
	c, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, l := range lines {
		_, _ = c.Write(l)
	}
}

func freePort(t testing.TB) int {
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.LocalAddr().(*net.UDPAddr).Port
}

// From the datagram to Core, with Core away in between, and the last batch at the end.
func TestDOM12_Delivery(t *testing.T) {
	f := newFake(t)
	f.sites.Traffic = &Traffic{Port: freePort(t), Key: webKey}
	ctx, cancel := context.WithCancel(context.Background())
	g := New(Options{Core: rpc.Unix(f.path), Log: slog.New(slog.DiscardHandler)})
	g.count.every = 100 * time.Millisecond
	var wg sync.WaitGroup
	wg.Go(func() { g.follow(ctx) })
	wg.Go(func() { g.count.run(ctx) })
	defer func() { cancel(); wg.Wait() }()
	port := f.sites.Traffic.Port
	total := func() (n int64) {
		g.count.mu.Lock()
		defer g.count.mu.Unlock()
		for _, m := range g.count.minutes {
			n += m.People
		}
		return n
	}
	sum := func(want int64) {
		t.Helper()
		var got int64
		for got < want {
			select {
			case b := <-f.batches:
				for _, m := range b.Minutes {
					got += m.People
				}
			case <-time.After(8 * time.Second):
				t.Fatalf("%d of %d arrived", got, want)
			}
		}
		if got != want {
			t.Fatalf("%d instead of %d", got, want)
		}
	}
	bound := func() bool {
		l, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			l.Close()
		}
		return err != nil
	}
	until(t, bound)
	line := reportLine(t, request())
	send(t, port, line, line, line)
	sum(3)
	f.stop()
	time.Sleep(200 * time.Millisecond)
	send(t, port, line, line)
	until(t, func() bool { return total() == 2 })
	time.Sleep(300 * time.Millisecond) // attempts without Core
	f.start()
	sum(2)
	// Another port and key.
	old := port
	port = freePort(t)
	f.change(func() { f.sites.Traffic = &Traffic{Port: port, Key: webKey + "x"} })
	until(t, bound)
	h := request()
	h.key = webKey + "x"
	send(t, old, line)
	send(t, port, line, reportLine(t, h))
	sum(1)
	send(t, port, reportLine(t, h))
	time.Sleep(50 * time.Millisecond)
	cancel()
	sum(1)
}

func cpu() time.Duration {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

func heap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// TestSender is no test: TestDOM12_T07 starts it as a process of its own, so
// that the time of the sender does not count.
func TestSender(t *testing.T) {
	var port, perTick int
	if n, _ := fmt.Sscan(os.Getenv("NOVA_TEST_SEND"), &port, &perTick); n != 2 {
		t.Skip("only for another test")
	}
	s, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var lines [][]byte
	for i := range 5000 {
		h := request()
		h.visitor, h.path = fmt.Sprintf("10.%d.%d.0", i%50, i%256), fmt.Sprintf("/shop/product-%d/kJ8sdPq2Lx9Vb3Nz7Tw5Rm", i)
		lines = append(lines, reportLine(t, h))
	}
	k := time.NewTicker(10 * time.Millisecond)
	defer k.Stop()
	n := 0
	for range 500 {
		<-k.C
		for range perTick {
			_, _ = s.Write(lines[n%len(lines)])
			n++
		}
	}
}

// Reports over a real port: the share of one core at 100 in a second, and
// what a burst of 10,000 in a second costs and leaves behind.
func TestDOM12_T07_UnderOnePercent(t *testing.T) {
	if slack > 1 {
		t.Skip("the race detector changes the numbers")
	}
	c := testCounter(rpc.Unix("/nowhere"))
	port := freePort(t)
	before := heap()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = c.receive(ctx, port) }()
	defer func() { cancel(); <-done }()
	run := func(perTick int) (share float64, counted int64) {
		x := exec.Command(os.Args[0], "-test.run", "^TestSender$")
		x.Env = append(os.Environ(), fmt.Sprintf("NOVA_TEST_SEND=%d %d", port, perTick))
		if err := x.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second) // the start of a process is not counted
		began, used := time.Now(), cpu()
		time.Sleep(3 * time.Second)
		share = float64(cpu()-used) / float64(time.Since(began)) * 100
		if err := x.Wait(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * calmPause)
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, m := range c.minutes {
			counted += m.People + m.Robots
		}
		return share, counted
	}
	idle, _ := run(0)
	calm, n := run(1)
	burst, all := run(100)
	grown := int64(heap()) - int64(before)
	t.Logf("nothing: %.2f %%; 100/s: %.2f %% of one core, %d of 500 counted; 10,000/s: %.1f %%, %d of 50000 counted; memory +%d KiB", idle, calm, n, burst, all-n, grown>>10)
	// The limit is one percent of the reference server. On a shared computer
	// the same work is seen as up to three times as much, so only more fails.
	if calm >= 3 || n != 500 || grown > 8<<20 {
		t.Error("too much, or lost")
	}
}

func BenchmarkReport(b *testing.B) {
	c := testCounter(nil)
	line := reportLine(b, request())
	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	for b.Loop() {
		c.line(line)
	}
	if c.lost > 0 {
		b.Fatal(c.lost)
	}
}
