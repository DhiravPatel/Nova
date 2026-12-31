package entrance

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
)

// Nothing hostile gets past Check into settings that belong to root (DOM-04-E2).
func TestDOM04_E2_CheckRefuses(t *testing.T) {
	rules := Rules{OwnPorts: []int{8443}, Folders: []string{"/srv"}, Certificates: map[string]bool{"c1": true}}
	if err := Check(sample("/srv", true), rules); err != nil {
		t.Fatal(err)
	}
	to := func(address string, port int) func(*State) {
		return func(s *State) { s.Sites[0].Routes[0].Target.Ports = []Backend{{address, port, 1}} }
	}
	folder := func(f string) func(*State) {
		return func(s *State) { s.Sites[0].Routes[4].Target.Folder = f }
	}
	path := func(p string) func(*State) { return func(s *State) { s.Sites[0].Routes[1].Path = p } }
	name := func(n string) func(*State) { return func(s *State) { s.Sites[0].Names[1] = n } }
	lead := func(u string) func(*State) { return func(s *State) { s.Sites[0].Redirects[0].To = u } }
	for what, change := range map[string]func(*State){
		"name with a line":          name("a.example;\n}\nserver{"),
		"name with a quote":         name("a\".example"),
		"name in capitals":          name("A.example"),
		"name twice":                name("two.example"),
		"no name":                   func(s *State) { s.Sites[0].Names = nil },
		"live name":                 name(LiveName),
		"id with a path":            func(s *State) { s.Sites[0].ID = "../x" },
		"id twice":                  func(s *State) { s.Sites[1].ID = "shop" },
		"unknown certificate":       func(s *State) { s.Sites[0].Certificate = "c2" },
		"certificate with a path":   func(s *State) { s.Sites[0].Certificate = "../c1" },
		"foreign target":            to("8.8.8.8", 80),
		"address of the cloud":      to("169.254.169.254", 80),
		"name as a target":          to("localhost", 3000),
		"target with settings":      to("127.0.0.1;", 3000),
		"all addresses":             to("0.0.0.0", 3000),
		"NOVA itself":               to("127.0.0.1", 8443),
		"NOVA by the newer address": to("::1", 8443),
		"NOVA in disguise":          to("::ffff:127.0.0.1", 8443),
		"another loopback":          to("127.0.0.2", 8443),
		"the web server":            to("127.0.0.1", 443),
		"port 0":                    to("127.0.0.1", 0),
		"port too high":             to("127.0.0.1", 65536),
		"weight 0":                  func(s *State) { s.Sites[0].Routes[0].Target.Ports[0].Weight = 0 },
		"no target":                 func(s *State) { s.Sites[0].Routes[0].Target.Ports = nil },
		"kind of target":            func(s *State) { s.Sites[0].Routes[0].Target.Kind = "unix" },
		"folder of the system":      folder("/etc"),
		"folder beside":             folder("/srvx"),
		"folder with dots":          folder("/srv/../etc"),
		"relative folder":           folder("srv"),
		"folder with a line":        folder("/srv/a\n"),
		"folder with a variable":    folder("/srv/$host"),
		"folder with a placeholder": folder("/srv/{http.request.host}"),
		"path without a slash":      path("api"),
		"path with a line":          path("/a\n"),
		"path with a variable":      path("/a${x}"),
		"path with dots":            path("/a/../b"),
		"path twice":                path("/files"),
		"path of the gate":          path(GatePath),
		"path of the gate, coded":   path("/%2enova-gate/x"),
		"path of the proof":         path(ProofPath + "x"),
		"two stars":                 path("/a/*/b/*/c"),
		"redirect to a script":      lead("javascript:alert(1)"),
		"redirect with a line":      lead("/a\r\nSet-Cookie: x=1"),
		"redirect without a scheme": lead("//evil.example"),
		"redirect with a backslash": lead(`/\evil.example`),
		"redirect with a password":  lead("https://a:b@evil.example/"),
		"redirect to itself":        lead("/old"),
		"oldest version":            func(s *State) { s.Oldest = "1.0" },
		"key with a line":           func(s *State) { s.Traffic.Key = "abcdefghijklmnop\n" },
		"port of reports":           func(s *State) { s.Traffic.Port = 0 },
		"visitors":                  func(s *State) { s.Traffic.Visitors = "all" },
		"headers":                   func(s *State) { s.Sites[0].Headers = "X: y" },
		"text with a control code":  func(s *State) { s.Sites[3].Notice.Text = "a\x00b" },
		"long text":                 func(s *State) { s.Sites[3].Notice.Text = strings.Repeat("a", 100_000) },
		"open path with dots":       func(s *State) { s.Sites[4].Gate.Open = []string{"/a/.."} },
		"too many names":            func(s *State) { s.Sites[0].Names = make([]string, MaxNames+1) },
		"too many routes":           func(s *State) { s.Sites[0].Routes = make([]Route, MaxRoutes+1) },
		"too many redirects":        func(s *State) { s.Sites[0].Redirects = make([]Redirect, MaxRedirects+1) },
		"too many sites":            func(s *State) { s.Sites = make([]Site, MaxSites+1) },
	} {
		s := sample("/srv", true)
		change(s)
		err := Check(s, rules)
		if err == nil {
			t.Errorf("%s is accepted", what)
			continue
		}
		if f := fault.From(err); f.Code == "" || f.Message == "" || strings.ContainsAny(f.Message, "\n\x00") {
			t.Errorf("%s: %+v", what, f)
		}
		// Render is the second lock: it checks by itself that it can write the values.
		if strings.Contains(what, "line") || strings.Contains(what, "quote") {
			for _, kind := range kinds {
				if files, err := Render(kind, s, System("2.4.0")); err == nil {
					for name, b := range files {
						if strings.Contains(string(b), "\nserver{") || strings.Contains(string(b), "\nSet-Cookie") {
							t.Errorf("%s stands in %s of %s", what, name, kind)
						}
					}
				}
			}
		}
	}
	if err := Check(nil, rules); err == nil {
		t.Error("nothing is accepted")
	}
}

func TestDOM02_T03_LongestWins(t *testing.T) {
	s := sample("/srv", false).Sites[0]
	for url, want := range map[string]string{
		"https://shop.example/":                    "all",
		"https://shop.example/api":                 "api",
		"https://shop.example/apix":                "all",
		"https://shop.example/api/admin/x":         "admin",
		"https://shop.example/files/a.pdf":         "pdf",
		"https://shop.example/files/a.txt":         "files",
		"https://shop.example/%C3%BCber%20uns/wer": "ueber",
	} {
		a, err := Match(&s, url)
		if err != nil || a.Rule != want {
			t.Errorf("%s: %q, want %q (%v)", url, a.Rule, want, err)
		}
	}
	// The order on the screen is the order in which they are tried.
	r, err := Order(s.Routes)
	if err != nil || len(r) != len(s.Routes) || r[len(r)-1].ID != "all" {
		t.Errorf("%+v", r)
	}
	at := func(id string) int { return slices.IndexFunc(r, func(x Route) bool { return x.ID == id }) }
	if at("admin") > at("api") || at("pdf") > at("files") {
		t.Errorf("%+v", r)
	}
}

func TestDOM02_E2_SamePaths(t *testing.T) {
	tg := Target{Kind: Folder, Folder: "/srv/a"}
	for _, x := range []struct {
		a, b string
		same bool
	}{{"/api", "/api/", true}, {"/api", "/api/*", true}, {"/api", "/%61pi", true}, {"/api", "/api2", false}, {"/api", "/API", false}, {"/a/*.js", "/a/*.js", true}, {"/a/*.js", "/a/*.jsx", false}} {
		if got := len(Same([]Route{{ID: "1", Path: x.a, Target: tg}, {ID: "2", Path: x.b, Target: tg}})) > 0; got != x.same {
			t.Errorf("%s and %s: %v", x.a, x.b, got)
		}
	}
}

func TestDOM06_E1_CirclesAndChains(t *testing.T) {
	s := &Site{ID: "s", Names: []string{"a.example"}, Routes: []Route{}, Headers: HeadersOff}
	s.Redirects = []Redirect{{From: "/a", To: "/b"}, {From: "/b", To: "https://a.example/c"}, {From: "/c", To: "/a"}}
	if l, err := Loops(s); err != nil || len(l) == 0 {
		t.Error("a circle of three is not found")
	}
	s.Redirects = []Redirect{{From: "/x/*", To: "/x/y/{rest}"}}
	if l, err := Loops(s); err != nil || len(l) == 0 {
		t.Error("a path that grows for ever is not found")
	}
	s.Redirects = []Redirect{{From: "/a", To: "/b"}, {From: "/b", To: "/c"}, {From: "/c", To: "/d"}}
	if l, err := Loops(s); err != nil || len(l) != 0 {
		t.Errorf("a chain is no circle: %q", l)
	}
	short, chains, err := Direct(s)
	if err != nil || len(chains) == 0 {
		t.Fatalf("%v %v", chains, err)
	}
	for _, r := range short {
		if !strings.HasSuffix(r.To, "/d") {
			t.Errorf("%s still leads to %s", r.From, r.To)
		}
	}
}

func FuzzParseReport(f *testing.F) {
	f.Add([]byte(`{"k":"key","s":"shop"}`))
	f.Add([]byte("<14>Jan  1 00:00:00 host nginx: {}"))
	f.Add([]byte(`{"request":{"headers":{"KEY":["x"]}},"user_id":"a b c"}`))
	f.Fuzz(func(t *testing.T, b []byte) { ParseReport(b) })
}

// The expression that the web servers run and the rule of Match say the same.
func FuzzExpression(f *testing.F) {
	for _, p := range []string{"/", "/a", "/a/*", "/a*", "/*.pdf", "/a/*/b", "/ü b", "/a.b+c(d)[e]|f^g$"} {
		f.Add(p, "/a/b/c.pdf")
		f.Add(p, p)
	}
	f.Fuzz(func(t *testing.T, pattern, uri string) {
		l, err := lanes([]Route{{ID: "r", Path: pattern, Target: Target{Kind: Folder, Folder: "/srv"}}})
		if err != nil {
			return
		}
		p, ok := canon(uri)
		if !ok {
			return
		}
		r := l[0].rule
		if got := regexp.MustCompile(r.expr()).MatchString(p); got != r.matches(p) {
			t.Fatalf("%q with %q: the expression says %v", pattern, p, got)
		}
		if !r.matches(p) || r.pattern && strings.Contains(r.path, "*") || r.pattern && !r.star {
			return
		}
		m := regexp.MustCompile(r.restExpr()).FindStringSubmatch(uri)
		if m == nil || m[1] != r.rest(uri) {
			t.Fatalf("%q with %q: rest %q, the expression says %q", pattern, uri, r.rest(uri), m)
		}
	})
}

var write = flag.Bool("write", false, "write the files that TestGolden compares with")

// What NOVA writes for the web servers stands in testdata/golden, so that every
// change of it is seen in a review.
func TestDOM04_T01_Golden(t *testing.T) {
	if _, err := os.Stat("testdata"); err != nil && !*write {
		t.Skip("the files to compare with are not here (a test program without its folder)")
	}
	for what, l := range map[string]Layout{
		Nginx: {Version: "1.24.0"}, Caddy: {Version: "2.6.2"}, Apache: {Version: "2.4.58", Modules: ApacheModules, Listen: []int{443}},
		"nginx-alone": {Version: "1.31.0", Alone: true, NoIPv6: true}, "nginx-old": {Version: "1.18.0", Addresses: []string{"192.0.2.7:443", "[2001:db8::1]:443"}},
		"caddy-own": {Version: "2.11.9", AdminSocket: "/run/x/admin.sock", Global: "/etc/x/*.global", Automatic: true},
	} {
		t.Run(what, func(t *testing.T) {
			kind, _, _ := strings.Cut(what, "-")
			full := System(l.Version)
			full.Modules, full.Listen, full.Alone, full.NoIPv6, full.Addresses, full.AdminSocket, full.Global, full.Automatic = l.Modules, l.Listen, l.Alone, l.NoIPv6, l.Addresses, l.AdminSocket, l.Global, l.Automatic
			s := sample("/srv", kind != Apache)
			if what == "nginx-alone" {
				s.Oldest = TLS13
			}
			files, err := Render(kind, s, full)
			if err != nil {
				t.Fatal(err)
			}
			again, _ := Render(kind, s, full)
			files["include"] = Include(kind, full)
			dir := filepath.Join("testdata", "golden", what)
			for name, b := range files {
				if name != "include" && string(again[name]) != string(b) {
					t.Errorf("%s is another one each time", name)
				}
				p := filepath.Join(dir, name)
				if *write {
					os.MkdirAll(filepath.Dir(p), 0o755)
					if err := os.WriteFile(p, b, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				old, err := os.ReadFile(p)
				if err != nil || string(old) != string(b) {
					t.Errorf("%s has changed; look at the difference and run the test with -write (%v)", p, err)
				}
				if l.Automatic && strings.Contains(string(b), "privkey") || l.Automatic && strings.Contains(string(b), full.Key("c1")) {
					t.Errorf("%s names a key though Caddy looks after certificates itself", name)
				}
			}
			if e, _ := os.ReadDir(dir); len(e) != len(files) {
				t.Errorf("%d files in %s, but %d are written", len(e), dir, len(files))
			}
		})
	}
}

// The same state as JSON and back gives the same files.
func TestDOM04_T01_JSON(t *testing.T) {
	s := sample("/srv", true)
	b, _ := json.Marshal(s)
	var again State
	if err := json.Unmarshal(b, &again); err != nil {
		t.Fatal(err)
	}
	x, _ := Render(Caddy, s, System("2.6.2"))
	y, err := Render(Caddy, &again, System("2.6.2"))
	if err != nil || len(x) != len(y) {
		t.Fatal(err)
	}
	for name := range x {
		if string(x[name]) != string(y[name]) {
			t.Errorf("%s differs", name)
		}
	}
}
