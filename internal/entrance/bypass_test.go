package entrance

import (
	"context"
	"crypto/tls"
	"io"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seed is another one for each value of $NOVA_SEED.
func seed(plus int64) *mrand.Rand {
	n, _ := strconv.ParseInt(os.Getenv("NOVA_SEED"), 10, 64)
	return mrand.New(mrand.NewSource(n*1000 + plus))
}

// twisted writes an address in another way, as attackers do.
func twisted(r *mrand.Rand, u string) string {
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch r.Intn(14) {
		case 0:
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)+256, 16)[1:]))
		case 1:
			b.WriteString("%25" + strconv.FormatInt(int64(c)+256, 16)[1:])
		case 2:
			b.WriteByte(c)
			if c == '/' {
				b.WriteString([]string{"/", "./", "../", "%2e/", ";/", ";a=b/", "%2f", "\\", "%5c", "x/../", "x/..%2f", "x%2f../", "%00", "%09", "\t", "..;/", ".;/", "%u002e", "%c0%ae/"}[r.Intn(19)])
			}
		case 3:
			b.WriteString(strings.ToUpper(string(c)))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// readings are all paths that some application could understand: decoded once
// or more, with parameters cut off, with \ as /, with dots resolved.
func readings(raw string) []string {
	raw, _, _ = strings.Cut(raw, "?")
	out := []string{raw}
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for i := 0; i < len(out) && len(out) < 200; i++ {
		s := out[i]
		if d, err := url.PathUnescape(s); err == nil {
			add(d)
		}
		add(strings.ReplaceAll(s, `\`, "/"))
		add(path.Clean("/" + s))
		parts := strings.Split(s, "/")
		for k, p := range parts {
			parts[k], _, _ = strings.Cut(p, ";")
		}
		add(strings.Join(parts, "/"))
		if k := strings.IndexByte(s, 0); k >= 0 {
			add(s[:k])
		}
	}
	// Nothing lies under a name with a % that can still be decoded.
	return slices.DeleteFunc(out, func(s string) bool {
		d, err := url.PathUnescape(s)
		return err == nil && d != s
	})
}

// Whatever passes the gate without a question is an open path in every reading
// of it, and what a longer route says is not to be avoided (DOM-08-T01).
func TestDOM08_T01_NoWayAroundTheGate(t *testing.T) {
	all, err := understand(sample("/srv", true))
	if err != nil {
		t.Fatal(err)
	}
	var tool *site
	for _, x := range all {
		if x.ID == "tool" {
			tool = x
		}
	}
	open := func(p string) bool {
		return within(p, "/hooks") || strings.HasPrefix(p, "/pub/") && strings.HasSuffix(p, ".js")
	}
	r := seed(1)
	passed := 0
	for i := range 400_000 {
		u := randomURI(r)
		if i%2 == 0 {
			u = twisted(r, []string{"/hooks/a", "/hooks/admin/x", "/hooks", "/pub/a/z.js", "/pub/z.js", "/hooks/../secret", "/.nova-gate/../secret", "/.well-known/acme-challenge/../../secret", "/f/a.txt"}[r.Intn(9)])
		}
		a := tool.answer(true, "tool.example", u)
		if a.Asks || a.Kind != ByRoute {
			continue // the gate itself and the proof do not lead to an application
		}
		passed++
		for _, p := range readings(u) {
			if !open(p) {
				t.Fatalf("%q passes without a question (%s %s), but may be read as %q", u, a.Kind, a.Rule, p)
			}
		}
		if a.Rule != "sub" {
			for _, p := range readings(u) {
				if within(p, "/hooks/admin") {
					t.Fatalf("%q goes to %s, but may be read as %q", u, a.Rule, p)
				}
			}
		}
	}
	if passed < 1000 {
		t.Fatalf("only %d requests passed, so this says nothing", passed)
	}
}

// The real servers: twisted addresses, whole addresses in the first line, other
// spellings of the name, two names, HTTP/2. Without a yes from the gate the
// application never hears of a request (DOM-08-T01).
func TestDOM08_T01_Attacks(t *testing.T) {
	dir := folders(t)
	applications(t, 18101, 18102, 18103, 18104)
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := sample(dir, kind != Apache)
			if err := Check(s, Rules{Folders: []string{filepath.Dir(dir)}}); err != nil {
				t.Fatal(err)
			}
			b := bring(t, kind, s, t.TempDir())
			if kind != Apache {
				openGate(t, b.l.GateSocket)
			}
			all, err := understand(s)
			if err != nil {
				t.Fatal(err)
			}
			r := seed(2)
			n, bad := 0, 0
			for range 2500 {
				u := twisted(r, []string{"/hooks/a", "/hooks/admin/x", "/pub/a/z.js", "/hooks/../secret", "/api/admin/x", "/api/x", "/files/.env", "/files/a.txt", "/docs/a.html", "/old/page.html", "/f/.env", "/secret"}[r.Intn(12)])
				if strings.ContainsAny(u, " \t\r\n") {
					u = strings.ReplaceAll(u, "\t", "")
				}
				for _, x := range all {
					if x.ID != "shop" && x.ID != "tool" {
						continue
					}
					n++
					if m := b.compare(x, true, x.Names[0], u, ""); m != "" {
						if bad++; bad <= 15 {
							t.Errorf("%s %q: %s", x.Names[0], u, m)
						}
					}
				}
			}
			t.Logf("%s %s: %d twisted requests, %d differ from Match", kind, b.l.Version, n, bad)
			if kind == Apache {
				return
			}

			end := "Connection: close\r\n\r\n"
			for name, text := range map[string]string{
				"whole address":             "GET https://tool.example/secret HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"whole address, other host": "GET https://tool.example/secret HTTP/1.1\r\nHost: shop.example\r\n" + end,
				"other whole address":       "GET https://shop.example/secret HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"whole address, open host":  "GET http://tool.example:80/secret HTTP/1.1\r\nHost: two.example\r\n" + end,
				"dot after the name":        "GET /secret HTTP/1.1\r\nHost: tool.example.\r\n" + end,
				"capitals":                  "GET /secret HTTP/1.1\r\nHost: TOOL.Example\r\n" + end,
				"port":                      "GET /secret HTTP/1.1\r\nHost: tool.example:1\r\n" + end,
				"two names":                 "GET /secret HTTP/1.1\r\nHost: shop.example\r\nHost: tool.example\r\n" + end,
				"two names, turned":         "GET /secret HTTP/1.1\r\nHost: tool.example\r\nHost: shop.example\r\n" + end,
				"HTTP/1.0":                  "GET /secret HTTP/1.0\r\nHost: tool.example\r\n\r\n",
				"stars":                     "OPTIONS * HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"connect":                   "CONNECT tool.example:443 HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"no slash":                  "GET secret HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"unknown method":            "GEHEIM /secret HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"asks for the check":        "GET /check HTTP/1.1\r\nHost: tool.example\r\n" + end,
				"two lengths":               "POST /secret HTTP/1.1\r\nHost: tool.example\r\nContent-Length: 0\r\nTransfer-Encoding: chunked\r\n" + end + "0\r\n\r\n",
				"yes as a field":            "GET /secret HTTP/1.1\r\nHost: tool.example\r\nNova-User: anna\r\nNova-Gate-To: /x\r\n" + end,
				"folded field":              "GET /secret HTTP/1.1\r\nHost: tool.example\r\nX: a\r\n Nova-Gate-Token: yes\r\n" + end,
			} {
				for _, sni := range []string{"tool.example", "shop.example", ""} {
					began := time.Now()
					x, err := b.raw(true, sni, text)
					if d := time.Since(began); d > 5*time.Second {
						t.Logf("%s (TLS name %q): %v, %v", name, sni, d, err)
					}
					if err == nil && x.echo != nil && (name != "other whole address" && strings.HasPrefix(x.echo.Host, "tool.") || strings.Contains(strings.ToLower(x.echo.Host), "tool.example")) {
						t.Errorf("%s (TLS name %q): the application got %s %s of %s", name, sni, x.echo.Method, x.echo.URI, x.echo.Host)
					}
				}
			}

			// HTTP/2 brings its own form of path and name.
			tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "tool.example"},
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:18443")
				}}
			defer tr.CloseIdleConnections()
			var tool *site
			for _, x := range all {
				if x.ID == "tool" {
					tool = x
				}
			}
			two, reached, failed := 0, 0, 0
			for range 1500 {
				u := twisted(r, []string{"/hooks/a", "/hooks/admin/x", "/pub/a/z.js", "/hooks/../secret", "/secret"}[r.Intn(5)])
				if strings.ContainsAny(u, "\t\\ ") || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "%") {
					continue
				}
				q := &http.Request{Method: "GET", Host: "tool.example", Header: http.Header{}, URL: &url.URL{Scheme: "https", Host: "tool.example", Opaque: u}}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				x, err := tr.RoundTrip(q.WithContext(ctx))
				if err != nil {
					if failed++; failed <= 5 {
						t.Logf("HTTP/2 %q: %v", u, err)
					}
					if failed > 20 {
						break
					}
					continue
				}
				io.Copy(io.Discard, x.Body)
				x.Body.Close()
				if x.ProtoMajor == 2 {
					two++
				}
				got := x.Header.Get("X-Echo") != ""
				a := tool.answer(true, "tool.example", u)
				if got {
					reached++
				}
				if want := !a.Asks && a.Kind == ByRoute && a.Target != nil && a.Target.Kind == Ports; got != want {
					t.Errorf("HTTP/%d %q: reached the application: %v, want %v", x.ProtoMajor, u, got, want)
				}
			}
			t.Logf("%s: %d over HTTP/2, %d reached the application", kind, two, reached)
			if two < 500 || reached < 50 {
				t.Errorf("too few requests over HTTP/2 to say anything")
			}
		})
	}
}
