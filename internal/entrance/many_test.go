package entrance

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// many are 50,000 redirects as from an old shop, with 400 patterns.
func many(n int) []Redirect {
	out := make([]Redirect, 0, n)
	words := []string{"schuhe", "jacken", "b%C3%BCcher", "Angebote", "blog/2012/05", "катег", "index.php/catalog/product/view/id"}
	for i := range n {
		w := words[i%len(words)]
		if i%125 == 0 {
			out = append(out, Redirect{From: fmt.Sprintf("/alt-%d/*", i), To: "/neu/{rest}"})
			continue
		}
		out = append(out, Redirect{From: fmt.Sprintf("/%s/artikel-%d-mit-einem-langen-namen.html", w, i*7919), To: fmt.Sprintf("/p/%d", i), Permanent: i%2 == 0})
	}
	return out
}

func TestDOM06_T07_FiftyThousand(t *testing.T) {
	applications(t, 18101)
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := &State{Version: 1, Oldest: TLS12, Sites: []Site{{ID: "big", Names: []string{"big.example"}, Certificate: "c1", Headers: HeadersOff,
				Routes: []Route{{ID: "r", Path: "/", Target: Target{Kind: Ports, Ports: []Backend{{"127.0.0.1", 18101, 1}}}}}, Redirects: many(MaxRedirects)}}}
			began := time.Now()
			if err := Check(s, Rules{}); err != nil {
				t.Fatal(err)
			}
			checked := time.Since(began)
			began = time.Now()
			files, err := Render(kind, s, Layout{Root: "/x", Version: "1.24.0", HTTP: 18080, HTTPS: 18443})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("Check %v, Render %v, %d kB", checked.Round(time.Millisecond), time.Since(began).Round(time.Millisecond), len(files["redirects-big.map"])/1000)
			b := bring(t, kind, s, t.TempDir())
			all, err := understand(s)
			if err != nil {
				t.Fatal(err)
			}
			for i, r := range s.Sites[0].Redirects {
				if i%997 != 0 && i != MaxRedirects-1 {
					continue
				}
				uri := r.From
				if strings.HasSuffix(uri, "*") {
					uri = strings.TrimSuffix(uri, "*") + "a/b"
				}
				if m := b.compare(all[0], true, "big.example", asBrowser(uri)+"?q=1", ""); m != "" {
					t.Fatalf("%s: %s", uri, m)
				}
			}
			c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "big.example"}, MaxIdleConnsPerHost: 1}}
			measure := func(what string, uri func(i int) string) {
				var all []time.Duration
				for i := range 500 {
					r, _ := http.NewRequest("GET", "https://127.0.0.1:18443"+uri(i), nil)
					r.Host = "big.example"
					began := time.Now()
					x, err := c.Do(r)
					if err != nil {
						t.Fatal(err)
					}
					io.Copy(io.Discard, x.Body)
					x.Body.Close()
					all = append(all, time.Since(began))
				}
				slices.Sort(all)
				t.Logf("%s: median %v, 95 of 100 under %v", what, all[250].Round(time.Microsecond), all[475].Round(time.Microsecond))
			}
			measure("found", func(i int) string { return asBrowser(s.Sites[0].Redirects[1+i*99].From) })
			measure("pattern", func(i int) string { return fmt.Sprintf("/alt-%d/x", i%400*125) })
			measure("not found, application", func(i int) string { return fmt.Sprintf("/schuhe/artikel-%d", i) })
			x, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", b.proc.Process.Pid))
			for line := range strings.Lines(string(x)) {
				if strings.HasPrefix(line, "VmRSS") {
					t.Log(strings.TrimSpace(line))
				}
			}
		})
	}
}
