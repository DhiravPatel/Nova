package fields

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var near = time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)

func TestLOG01_T03_TimesOfManyPrograms(t *testing.T) {
	berlin := time.FixedZone("", 3600)
	for in, want := range map[string]string{
		"2026-12-27T10:00:00.123Z x":                                        "2026-12-27T10:00:00.123Z z",
		"2026-12-27T10:00:00.123+02:00 x":                                   "2026-12-27T08:00:00.123Z z",
		"2026-12-27 10:00:00,123 - app - ERROR - x":                         "2026-12-27T09:00:00.123Z",
		"2026/12/27 10:00:00 [error] 7#7: x":                                "2026-12-27T09:00:00Z",
		`10.0.0.5 - - [27/Dec/2026:10:00:00 +0000] "GET / HTTP/1.1" 200 5`:  "2026-12-27T10:00:00Z z",
		"Dec 27 10:00:00 web sshd[1]: x":                                    "2026-12-27T09:00:00Z",
		"Dec  7 10:00:00 web sshd[1]: x":                                    "2026-12-07T09:00:00Z",
		"[Sun Dec 27 10:00:00.000001 2026] [core:error] x":                  "2026-12-27T09:00:00.000001Z",
		"E1227 10:00:00.500000 1 x.go:1] y":                                 "2026-12-27T09:00:00.5Z",
		"1:M 27 Dec 2026 10:00:00.123 * ready":                              "2026-12-27T09:00:00.123Z",
		"2026-12-27 10:00:00.000 UTC [1] LOG:  ready":                       "2026-12-27T10:00:00Z z",
		`{"level":30,"time":1798365600000,"msg":"x"}`:                       "2026-12-27T10:00:00Z z",
		`{"ts":1798365600.5,"msg":"x"}`:                                     "2026-12-27T10:00:00.5Z z",
		`{"msg":"since 2020-01-01 00:00:00","time":"2026-12-27T10:00:00Z"}`: "2026-12-27T10:00:00Z z",
		"1798365600.123 TCP_MISS/200":                                       "2026-12-27T10:00:00.123Z z",
		"no time here":                                                      "",
		"2026-02-31 10:00:00 x":                                             "",
		"2026-99-99 99:99:99 x":                                             "",
		"order 12345678901 for 10:00:00":                                    "",
		"":                                                                  "",
	} {
		m, ok := Time(in, berlin, near)
		got := ""
		if ok {
			got = m.T.UTC().Format(time.RFC3339Nano)
			if m.Zoned {
				got += " z"
			}
		}
		if got != want {
			t.Errorf("%q: %q, expected %q", in, got, want)
		}
	}
	// A line of last December, read in January, belongs to the last year.
	if m, _ := Time("Dec 31 23:59:59 web x: y", time.UTC, time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC)); m.T.Year() != 2026 {
		t.Error(m.T)
	}
}

func TestLOG01_T03_ZoneFromTheMomentOfWriting(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 3, 0, time.UTC)
	for hours, want := range map[float64]int{0: 0, 5.5: 19800, -8: -28800, 2: 7200} {
		stated := now.Add(time.Duration(hours*3600)*time.Second - 3*time.Second)
		loc, sure := Zone(stated, now)
		if _, off := now.In(loc).Zone(); !sure || off != want {
			t.Errorf("%v: %v %v", hours, off, sure)
		}
	}
	if _, sure := Zone(now.Add(-7*time.Minute), now); sure {
		t.Error("an old line says nothing about the zone")
	}
}

var samples = map[string][]string{
	JSON:     {`{"level":"error","msg":"payment failed","status_code":500,"user":{"id":7,"tags":["a"]}}`},
	Pairs:    {`time=2026-12-27T10:00:00Z level=warn msg="low disk" path=/srv status=507`},
	Access:   {`10.0.0.5 - bob [27/Dec/2026:10:00:00 +0000] "GET /shop?id=5 HTTP/1.1" 500 5123 "https://example.org/" "curl/8"`, `shop.example.org 2001:db8::1 - - [27/Dec/2026:10:00:00 +0000] "POST / HTTP/2.0" 404 0`},
	NginxErr: {`2026/12/27 10:00:00 [error] 7#7: *12 connect() failed (111: Connection refused) while connecting to upstream, client: 10.0.0.5, server: shop, request: "GET /x HTTP/1.1", upstream: "http://127.0.0.1:3000/x", host: "shop"`},
	ApacheEr: {`[Sun Dec 27 10:00:00.000001 2026] [proxy:error] [pid 7:tid 8] [client 10.0.0.5:5000] AH01114: HTTP: failed`},
	Java:     {`2026-12-27 10:00:00.123  INFO 1234 --- [           main] c.x.shop.Application : Started`, `2026-12-27 10:00:00,123 [main] ERROR c.x.Shop - broken`},
	Monolog:  {`[2026-12-27 10:00:00] production.ERROR: Undefined variable {"userId":7}`},
	Ruby:     {`E, [2026-12-27T10:00:00.123456 #123] ERROR -- : broken`},
	Postgres: {`2026-12-27 10:00:00.000 UTC [71] shop@shop ERROR:  relation "x" does not exist`},
	MySQL:    {`2026-12-27T10:00:00.123456Z 0 [Warning] [MY-010068] [Server] CA certificate is self signed.`},
	Redis:    {`1:M 27 Dec 2026 10:00:00.123 # oom`},
	Klog:     {`E1227 10:00:00.000000       1 reflector.go:150] failed`},
	Python:   {`2026-12-27 10:00:00,123 - shop.cart - ERROR - broken`, `WARNING:root:low`},
	Syslog:   {`Dec 27 10:00:00 web sshd[123]: Accepted publickey for bob`},
}

func TestLOG04_T01_KnownForms(t *testing.T) {
	r := &Reader{}
	for f, l := range samples {
		for _, s := range l {
			x, ok := r.Read(s)
			if !ok || x.Format != f || x.Message == "" {
				t.Errorf("%s: %+v", f, x)
			}
		}
		if d := Detect(append(l, l...)); d.Format != f || d.Fits != d.Of {
			t.Errorf("%s was detected as %+v", f, d)
		}
	}
	for s, want := range map[string]map[string]string{
		samples[JSON][0]:     {"status": "500", "user.id": "7", "level": "error"},
		samples[Pairs][0]:    {"status_code": "507", "level": "warning", "message": "low disk"},
		samples[Access][0]:   {"http_status": "500", "client_ip": "10.0.0.5", "user": "bob", "agent": "curl/8", "level": "error"},
		samples[NginxErr][0]: {"path": "/x", "client": "10.0.0.5", "level": "error"},
	} {
		x, _ := r.Read(s)
		for n, v := range want {
			if got := x.Get(n); len(got) == 0 || got[0] != v {
				t.Errorf("%s of %.30s: %v", n, s, got)
			}
		}
	}
}

func TestLOG04_T02_OwnPatternFitsSomeLines(t *testing.T) {
	var lines []string
	for i := range 100 {
		if i < 64 {
			lines = append(lines, "order=7 customer KD-1")
		} else {
			lines = append(lines, "something else")
		}
	}
	r := &Reader{Format: Own, Own: regexp.MustCompile(`^order=(?P<order>\d+) customer (?P<customer>\S+)`)}
	f, not := r.Fits(lines)
	if f.Fits != 64 || f.Of != 100 || len(not) != 20 {
		t.Errorf("%+v %d", f, len(not))
	}
	if l, _ := r.Read(lines[0]); l.Get("customer")[0] != "KD-1" {
		t.Errorf("%+v", l)
	}
}

const pythonTrace = `Traceback (most recent call last):
  File "/srv/shop/cart.py", line 12, in pay
    charge(user)
  File "/usr/lib/python3/dist-packages/stripe/api.py", line 90, in charge
    raise ValueError("no card for 77")
ValueError: no card for 77`

func TestLOG04_T01_TracesAreOneEntry(t *testing.T) {
	for name, s := range map[string]string{
		"python": "2026-12-27 10:00:00,123 - shop - ERROR - broken\n" + pythonTrace,
		"java":   "2026-12-27 10:00:00.123 ERROR 1 --- [main] c.x.Shop : broken\njava.lang.IllegalStateException: no\n\tat com.shop.Cart.pay(Cart.java:12)\n\t... 12 more\nCaused by: java.io.IOException: x\n\tat com.shop.A.b(A.java:1)",
		"go":     "panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n\t/srv/shop/main.go:7 +0x1d\nexit status 2",
		"node":   "Error: boom\n    at pay (/srv/shop/cart.js:12:5)\n    at node:internal/process:1:1",
	} {
		var j Joiner
		heads := 0
		for _, l := range strings.Split(s+"\n2026-12-27 10:00:01 INFO next", "\n") {
			if !j.Continues(l) {
				heads++
			}
		}
		want := 2
		if name == "java" { // the line with the exception stands alone in some layouts
			want = 3
		}
		if heads != want {
			t.Errorf("%s: %d entries", name, heads)
		}
	}
}

func TestLOG05_T01_EqualErrorsAreOneGroup(t *testing.T) {
	r := &Reader{}
	key := func(s string) string { return Group(r, s, false).Key }
	same := [][2]string{
		{"2026-12-27 10:00:00 ERROR could not connect to 10.0.0.5:5432 after 31 ms", "2026-12-27 11:00:00 ERROR could not connect to 10.0.0.9:5432 after 7 ms"},
		{`ERROR user "bob" not found`, `ERROR user "eve" not found`},
		{"Error: no card for 77\n    at pay (/srv/shop/r1/app/src/cart.js:12:5)", "Error: declined\n    at pay (/srv/shop/r2/app/src/cart.js:14:5)"},
		{pythonTrace, strings.ReplaceAll(pythonTrace, "77", "78")},
	}
	for _, x := range same {
		if key(x[0]) != key(x[1]) {
			t.Errorf("not the same: %q %q", Group(r, x[0], false).Title, Group(r, x[1], false).Title)
		}
	}
	for _, x := range [][2]string{{"ERROR disk is full", "ERROR disk is slow"}, {"upstream answered 502", "upstream answered 504"},
		{"Error: x\n    at pay (/srv/shop/cart.js:12:5)", "Error: x\n    at send (/srv/shop/mail.js:12:5)"}} {
		if key(x[0]) == key(x[1]) {
			t.Errorf("the same: %q", x)
		}
	}
	p := Group(r, pythonTrace, false)
	if p.Spot == nil || p.Spot.File != "/srv/shop/cart.py" || p.Spot.Line != 12 || !strings.HasPrefix(p.Title, "ValueError: no card for …") {
		t.Errorf("%+v %+v", p, p.Spot)
	}
	// LOG-05-T02: a split group keeps the names apart.
	if Group(r, same[1][0], true).Key == Group(r, same[1][1], true).Key {
		t.Error("split has no effect")
	}
}

func FuzzRead(f *testing.F) {
	for _, l := range samples {
		f.Add(l[0])
	}
	f.Add(pythonTrace)
	f.Fuzz(func(t *testing.T, s string) {
		l, _ := (&Reader{}).Read(s)
		if len(l.Fields) > mostFields+1 {
			t.Fatal(len(l.Fields))
		}
		Group(&Reader{}, s, false)
		Time(s, nil, near)
	})
}

// Long and hostile lines take a time that grows with their length only.
func TestLOG04_HostileLinesAreQuick(t *testing.T) {
	for _, s := range []string{strings.Repeat(`\"`, 30_000), strings.Repeat("a=", 30_000), strings.Repeat("{", 60_000), strings.Repeat("[", 60_000), strings.Repeat("1 ", 30_000),
		`10.0.0.5 - - [27/Dec/2026:10:00:00 +0000] "` + strings.Repeat(`\`, 60_000), strings.Repeat("/a", 30_000), strings.Repeat("a.", 30_000) + "@", `{"a":` + strings.Repeat(`{"a":`, 9000) + "1" + strings.Repeat("}", 9001)} {
		at := time.Now()
		(&Reader{}).Read(s)
		Group(&Reader{}, s, false)
		if d := time.Since(at); d > 2*time.Second {
			t.Errorf("%.20q: %v", s, d)
		}
	}
}
