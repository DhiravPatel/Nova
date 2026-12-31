package web

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Real web servers from the packages of the system, installed and removed
// again. Only on a machine that can be thrown away, with ports 80 and 443 free:
//
//	tools/vm testroot ./internal/helper/entrance/ -test.run Real -test.timeout 20m -web all
var wanted = flag.String("web", "", "install these web servers: all, caddy, nginx, apache")

func asked(t *testing.T, kind string) {
	t.Helper()
	if os.Getuid() != 0 || *wanted != "all" && !slices.Contains(strings.Split(*wanted, ","), kind) {
		t.Skip("not asked for")
	}
}

func sh(t *testing.T, line string) string {
	t.Helper()
	b, err := exec.Command("/bin/sh", "-c", line).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v %s", line, err, b)
	}
	return strings.TrimSpace(string(b))
}

func why(err error) string {
	b, _ := json.Marshal(err)
	return fmt.Sprint(err, " ", string(b))
}

// clean proves that the machine is as before, whatever a test did.
func clean(t *testing.T) {
	t.Helper()
	list := func() string {
		return sh(t, "dpkg -l | grep ^ii | awk '{print $2}'; ls /etc | sort; ls /etc/systemd/system | sort")
	}
	before := list()
	t.Cleanup(func() {
		_ = exec.Command("/bin/sh", "-c", "systemctl stop caddy nginx apache2; rm -rf /etc/systemd/system/caddy.service.d /etc/systemd/system/nginx.service.d; apt-get purge -y caddy nginx nginx-common apache2 apache2-bin apache2-data apache2-utils; apt-get autoremove -y --purge; rm -rf /etc/nova-entrance /etc/caddy /etc/nginx /etc/apache2 /srv/enttest; systemctl daemon-reload; systemctl reset-failed").Run()
		if after := list(); after != before {
			t.Errorf("the machine is not as before: %q", differ(before, after))
		}
	})
}

// differ lists the lines that only one of two texts has.
func differ(a, b string) (l []string) {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for _, s := range x {
		if !slices.Contains(y, s) {
			l = append(l, "-"+s)
		}
	}
	for _, s := range y {
		if !slices.Contains(x, s) {
			l = append(l, "+"+s)
		}
	}
	return l
}

type page struct {
	status int
	body   string
	cert   *x509.Certificate
}

// get opens an address of this machine under a name.
func get(url string) (p page, err error) {
	c := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
				_, port, _ := net.SplitHostPort(a)
				return new(net.Dialer).DialContext(ctx, n, "127.0.0.1:"+port)
			}}}
	r, err := c.Get(url)
	if err != nil {
		return p, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	p = page{status: r.StatusCode, body: string(b)}
	if r.TLS != nil {
		p.cert = r.TLS.PeerCertificates[0]
	}
	return p, err
}

func want(t *testing.T, url string, status int, body string) page {
	t.Helper()
	p, err := get(url)
	for range 20 { // nginx exchanges its workers a moment after the reload
		if err == nil && p.status == status && strings.Contains(p.body, body) {
			return p
		}
		time.Sleep(50 * time.Millisecond)
		p, err = get(url)
	}
	t.Fatalf("%s: %d %.300q %v, expected %d %q", url, p.status, p.body, err, status, body)
	return p
}

// live asks the running server which state it uses.
func live(t *testing.T, version int64) {
	t.Helper()
	want(t, "http://"+entrance.LiveName+entrance.LivePath, 200, strconv.FormatInt(version, 10))
}

// backend is an application that says its name, and one endless answer.
func backend(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slow" {
			fmt.Fprint(w, "application ", r.URL.Path)
			return
		}
		for i := range 400 {
			fmt.Fprintf(w, "line %d\n", i)
			w.(http.Flusher).Flush()
			select {
			case <-time.After(10 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	})}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { s.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

const site = "/srv/enttest/shop"

func stateWith(v int64, port int, certificate string) entrance.State {
	return entrance.State{Version: v, Oldest: "1.2", Sites: []entrance.Site{{ID: "shop", Names: []string{"shop.example", "www.shop.example"}, ToMain: true, Certificate: certificate, Headers: "basic", Redirects: []entrance.Redirect{},
		Routes: []entrance.Route{
			{ID: "r1", Path: "/", Target: entrance.Target{Kind: entrance.Ports, Ports: []entrance.Backend{{Address: "127.0.0.1", Port: port, Weight: 1}}}},
			{ID: "r2", Path: "/files", Strip: true, Target: entrance.Target{Kind: entrance.Folder, Folder: site}},
		}}}}
}

func apply(t *testing.T, c *client, s entrance.State, park, back []string) time.Duration {
	t.Helper()
	a, k, err := c.exchangeWith(api.ApplyIn{State: s, Park: park, Return: back}, yes)
	if err != nil || k.Version != s.Version {
		t.Fatal(k, why(err))
	}
	return time.Duration(a.TookMs) * time.Millisecond
}

// all is what every kind has to do once NOVA is in.
func all(t *testing.T, h *helper, c *client, kind string) {
	port := backend(t)
	sh(t, "mkdir -p "+site+"/.git; echo hello > "+site+"/index.html; echo hidden > "+site+"/.git/config; chmod -R a+rX /srv/enttest")
	a := newAuthority(t)
	first := a.issue(t, c, "shop1", "shop.example", "www.shop.example")
	chain := func(l *x509.Certificate) string { return string(chainPEM([]*x509.Certificate{l, a.cert})) }
	if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "shop1", Chain: chain(first)}); err != nil {
		t.Fatal(why(err))
	}
	t.Log("first state took", apply(t, c, stateWith(1, port, "shop1"), nil, nil))
	live(t, 1)
	if p := want(t, "https://shop.example/x", 200, "application /x"); !p.cert.Equal(first) {
		t.Fatal("another certificate")
	}
	want(t, "https://shop.example/files/", 200, "hello")
	if p, err := get("https://shop.example/files/.git/config"); err != nil || strings.Contains(p.body, "hidden") {
		t.Fatal("a hidden file was served", p, err)
	}

	t.Run("KeysAreClosed", func(t *testing.T) { // DOM-R4
		key := "/etc/nova-entrance/certificates/shop1/current/key.pem"
		for _, who := range []string{"nobody", "nova-core", "www-data"} {
			if exec.Command("/usr/sbin/runuser", "-u", who, "--", "/bin/cat", key).Run() == nil {
				t.Error(who, "can read the key")
			}
		}
		t.Log(sh(t, "stat -L -c '%A %U:%G %n' /etc/nova-entrance /etc/nova-entrance/certificates "+key+" /etc/nova-entrance/current /etc/nova-entrance/current/*"))
	})

	t.Run("BrokenStateAndRefusal", func(t *testing.T) { // DOM-R1
		good := h.lang
		h.lang.render = func(k string, s *entrance.State, l entrance.Layout) (map[string][]byte, error) {
			m, err := good.render(k, s, l)
			for n := range m {
				if strings.HasSuffix(n, ".conf") || strings.HasSuffix(n, ".caddy") {
					m[n] = append(m[n], "\nthis is no rule {\n"...)
				}
			}
			return m, err
		}
		_, _, err := c.exchangeWith(api.ApplyIn{State: stateWith(2, port, "shop1")}, yes)
		h.lang = good
		if code(err) != "DOM-UNHEALTHY" {
			t.Fatal(why(err))
		}
		t.Log(err)
		live(t, 1)
		for name, answer := range map[string]func(*rpc.Call){"no": no, "gone": gone} {
			_, _, _ = c.exchangeWith(api.ApplyIn{State: stateWith(3, port, "shop1")}, func(call *rpc.Call) { live(t, 3); answer(call) })
			live(t, 1)
			t.Log(name, "came back")
		}
	})

	t.Run("KilledHelper", func(t *testing.T) {
		in, _ := json.Marshal(api.ApplyIn{State: stateWith(4, port, "shop1")})
		x := exec.Command(os.Args[0], "-test.run", "TestRealChild")
		x.Env = append(os.Environ(), "ENT_CHILD="+string(in))
		if err := x.Start(); err != nil {
			t.Fatal(err)
		}
		for i := 0; !exists(h.at(openFile)) && i < 200; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		live(t, 4)
		_ = x.Process.Kill()
		_ = x.Wait()
		live(t, 4)
		if err := shim().recover(t.Context(), true); err != nil {
			t.Fatal(why(err))
		}
		live(t, 1)
		if exists(h.at(openFile)) {
			t.Fatal("the mark stayed")
		}
	})

	t.Run("LongConnectionSurvives", func(t *testing.T) { // DOM-02, limits
		conn, err := tls.Dial("tcp", "127.0.0.1:443", &tls.Config{InsecureSkipVerify: true, ServerName: "shop.example", NextProtos: []string{"http/1.1"}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprint(conn, "GET /slow HTTP/1.1\r\nHost: shop.example\r\nConnection: close\r\n\r\n")
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		r := bufio.NewReader(conn)
		if _, err := r.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		second := a.issue(t, c, "shop1", "shop.example", "www.shop.example")
		if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "shop1", Chain: chain(second)}); err != nil {
			t.Fatal(why(err))
		}
		took := apply(t, c, stateWith(5, port, "shop1"), nil, nil)
		if took > time.Second {
			t.Error("the change took", took)
		}
		t.Log("took", took)
		if p := want(t, "https://shop.example/x", 200, "application"); !p.cert.Equal(second) {
			t.Error("the new certificate is not shown")
		}
		if b, err := io.ReadAll(r); err != nil || !strings.Contains(string(b), "line 399") {
			t.Fatal("the connection was cut", len(b), err)
		}
	})

	t.Run("Folders", func(t *testing.T) {
		if out, err := do[api.FolderOut](c, api.OpProbe, api.FolderIn{Folder: site}); err != nil || !out.Readable || !out.Index || out.Hidden != 1 {
			t.Fatal(out, why(err))
		}
		sh(t, "mkdir -p /srv/enttest/closed/in; chmod 700 /srv/enttest/closed; ln -sfn /etc/ssl /srv/enttest/link")
		if out, err := do[api.FolderOut](c, api.OpProbe, api.FolderIn{Folder: "/srv/enttest/closed/in"}); err != nil || out.Readable || out.Blocked != "/srv/enttest/closed" {
			t.Fatal(out, why(err))
		}
		for _, p := range []string{"/srv/enttest/link", "/etc", "/srv/enttest/shop/.git", "/srv/../etc", "/root", "/home/" + os.Getenv("SUDO_USER")} {
			if _, err := do[api.FolderOut](c, api.OpProbe, api.FolderIn{Folder: p}); code(err) != "DOM-FOLDER" {
				t.Errorf("%s: %v", p, err)
			}
		}
		// Somebody who may write in the folder puts links there.
		sh(t, "ln -sfn /etc/shadow "+site+"/shadow; ln -sfn /etc/nova-entrance/certificates/shop1/current/key.pem "+site+"/key; ln -sfn /etc/nova-entrance/current/state.json "+site+"/state")
		for _, n := range []string{"shadow", "key", "state"} {
			p, err := get("https://shop.example/files/" + n)
			if err != nil || strings.Contains(p.body, "PRIVATE KEY") || strings.Contains(p.body, "root:") || strings.Contains(p.body, "version") {
				t.Errorf("SERVED %s through a link: %d %.60q %v", n, p.status, p.body, err)
			}
		}
	})

	s, err := h.server(t.Context(), kind)
	if err != nil || s == nil || s.State != 5 || s.Broken != nil || !s.Running {
		t.Fatalf("%+v %v", s, err)
	}
	for _, f := range s.Sites {
		if strings.HasPrefix(f.File, "/etc/nova-entrance") || slices.Contains(f.Names, "shop.example") {
			t.Errorf("own site is shown as a found one: %+v", f)
		}
	}
}

// TestRealChild is the helper that is killed. It never gets an answer.
func TestRealChild(t *testing.T) {
	var in api.ApplyIn
	if json.Unmarshal([]byte(os.Getenv("ENT_CHILD")), &in) != nil {
		t.Skip("only as a child")
	}
	_, _, _ = serve(t, shim()).exchangeWith(in, func(*rpc.Call) { time.Sleep(time.Minute) })
}

func install(t *testing.T, c *client, kind string, stop string) (steps []string, err error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(api.OpInstall, api.InstallIn{Kind: kind}))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	for {
		m, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return steps, nil
		} else if err != nil {
			return steps, err
		}
		var s api.Step
		_ = json.Unmarshal(m.Message, &s)
		if steps = append(steps, s.Step); s.Step == stop {
			return steps, nil // and the connection ends
		}
	}
}

// only hides Caddy from the sources, so that nginx is offered.
type only struct{ linux }

func (o only) Ask(ctx context.Context, argv ...string) (string, error) {
	if argv[len(argv)-1] == "caddy" {
		return "", errors.New("no such package")
	}
	return o.linux.Ask(ctx, argv...)
}

func fresh(t *testing.T, kind string) (*helper, *client) {
	h := shim()
	if kind == entrance.Nginx {
		h.sys = only{}
	}
	c := serve(t, h)
	l, err := do[api.Look](c, api.OpLook, struct{}{})
	if err != nil || !slices.Equal(l.Offers, []string{kind}) || len(l.Servers) != 0 {
		t.Fatalf("%+v %v", l, why(err))
	}
	before := sh(t, "dpkg -l | grep ^ii | awk '{print $2}'; ls /etc /etc/systemd/system")
	for _, at := range []string{"packages", "settings", "start"} { // cancel leaves nothing
		if _, err := install(t, c, kind, at); err != nil {
			t.Fatal(why(err))
		}
		free, err := h.lock(t.Context(), 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		free()
		if left := sh(t, "rm -f /etc/nova-entrance/lock; rmdir /etc/nova-entrance 2>/dev/null; dpkg -l | grep ^ii | awk '{print $2}'; ls /etc /etc/systemd/system"); left != before {
			t.Fatalf("stopped at %q, and something stayed: %q", at, differ(before, left))
		}
	}
	steps, err := install(t, c, kind, "")
	if err != nil || !slices.Equal(steps, []string{"packages", "settings", "start", "done"}) {
		t.Fatal(steps, why(err))
	}
	if n := sh(t, "ss -Hltn 'sport = :80 or sport = :443 or sport = :2019'"); n != "" {
		t.Fatal("something listens without a site: ", n)
	}
	return h, c
}

func TestRealDOM10_InstallCaddy(t *testing.T) {
	asked(t, "caddy")
	clean(t)
	h, c := fresh(t, entrance.Caddy)
	for _, who := range []string{"nobody", "nova-core"} {
		if b, err := exec.Command("/usr/sbin/runuser", "-u", who, "--", "/usr/bin/curl", "-sS", "--unix-socket", adminSocket, "http://localhost/config/").CombinedOutput(); err == nil {
			t.Fatal(who, "reaches the door for settings: ", string(b))
		}
	}
	all(t, h, c, entrance.Caddy)

	// NOVA is removed: Caddy gets certificates by itself.
	var out strings.Builder
	if err := h.farewell(t.Context(), true, &out); err != nil {
		t.Fatal(why(err))
	}
	t.Log(out.String())
	if b := sh(t, "cat /etc/nova-entrance/current/*.caddy"); strings.Contains(b, "/certificates/") || !strings.Contains(out.String(), "by itself") {
		t.Fatal(b)
	}
	if s := sh(t, "systemctl is-active caddy"); s != "active" {
		t.Fatal(s)
	}
}

func TestRealDOM10_InstallNginx(t *testing.T) {
	asked(t, "nginx")
	clean(t)
	h, c := fresh(t, entrance.Nginx)
	all(t, h, c, entrance.Nginx)
	var out strings.Builder
	if err := h.farewell(t.Context(), false, &out); err != nil {
		t.Fatal(why(err))
	}
	t.Log(out.String())
	want(t, "https://shop.example/x", 200, "application")
}

// beside is a present web server with a site of its own (DOM-10).
func beside(t *testing.T, kind, pkg, unit, tree, file, content string) {
	clean(t)
	sh(t, "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "+pkg+" >/dev/null 2>&1; mkdir -p /srv/enttest/old; echo old site > /srv/enttest/old/index.html; chmod -R a+rX /srv/enttest")
	if kind == entrance.Apache {
		sh(t, "rm -f /etc/apache2/sites-enabled/000-default.conf")
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl restart "+unit)
	want(t, "http://old.example/", 200, "old site")
	h := shim()
	c := serve(t, h)
	before := contents(t, tree)
	l, err := do[api.Look](c, api.OpLook, struct{}{})
	if err != nil || len(l.Servers) != 1 || l.Servers[0].Role != api.Watch || l.Servers[0].Broken != nil || len(l.Offers) != 0 || len(l.Holders) == 0 || l.Holders[0].Unit != unit+".service" {
		t.Fatalf("%+v %v", l, why(err))
	}
	i := slices.IndexFunc(l.Servers[0].Sites, func(f entrance.FoundSite) bool { return slices.Contains(f.Names, "old.example") })
	if i < 0 || l.Servers[0].Sites[i].As == nil || l.Servers[0].Sites[i].File != file {
		b, _ := json.MarshalIndent(l.Servers[0], "", " ")
		t.Fatal(string(b))
	}
	if !same(before, contents(t, tree)) {
		t.Fatal("reading changed something")
	}

	// DOM-10-E2
	broken := filepath.Join(tree, "x")
	switch kind {
	case entrance.Caddy:
		broken = file
	case entrance.Nginx:
		broken = "/etc/nginx/conf.d/broken.conf"
	case entrance.Apache:
		broken = "/etc/apache2/conf-enabled/broken.conf"
	}
	was := text(broken)
	write(t, broken, was+"\n\nnonsense {{{\n")
	_, err = do[api.Server](c, api.OpJoin, api.JoinIn{Kind: kind})
	if code(err) != "DOM-10-E2" {
		t.Fatal(why(err))
	}
	t.Log(why(err))
	if was == "" {
		_ = os.Remove(broken)
	} else {
		write(t, broken, was)
	}

	s, err := do[api.Server](c, api.OpJoin, api.JoinIn{Kind: kind})
	if err != nil || s.Role != api.Add {
		t.Fatalf("%+v %v", s, why(err))
	}
	want(t, "http://old.example/", 200, "old site")
	want(t, "http://unknown.example/", 200, "old site") // still the one for unknown names
	all(t, h, c, kind)
	want(t, "http://old.example/", 200, "old site")
	want(t, "http://unknown.example/", 200, "old site")

	// Taken over, and given back byte for byte.
	middle := contents(t, tree)
	st := stateWith(6, backend(t), "shop1")
	old := *l.Servers[0].Sites[i].As
	old.ID, old.Headers = "old", "off"
	st.Sites = append(st.Sites, old)
	apply(t, c, st, []string{file}, nil)
	if kind != entrance.Caddy && exists(file) {
		t.Fatal("the file is still there")
	}
	want(t, "http://old.example/", 200, "")
	st.Version, st.Sites = 7, st.Sites[:1]
	apply(t, c, st, nil, []string{file})
	if !same(middle, contents(t, tree)) {
		t.Fatal("not given back byte for byte")
	}
	want(t, "http://old.example/", 200, "old site")
	if _, err := do[struct{}](c, api.OpPart, struct{}{}); err != nil {
		t.Fatal(why(err))
	}
	if after := contents(t, tree); !same(before, after) {
		for p, s := range after {
			if before[p] != s {
				t.Errorf("%s: %q", p, s)
			}
		}
		t.Fatal("part left something")
	}
	want(t, "http://old.example/", 200, "old site")
	if p, err := get("http://shop.example/"); err == nil && strings.Contains(p.body, "application") {
		t.Fatal("NOVA's address still works")
	}
}

func TestRealDOM10_BesideNginx(t *testing.T) {
	asked(t, "nginx")
	beside(t, entrance.Nginx, "nginx", "nginx", "/etc/nginx", "/etc/nginx/sites-enabled/default", "server {\n    listen 80;\n    server_name old.example;\n    root /srv/enttest/old;\n    index index.html;\n}\n")
}

func TestRealDOM10_BesideApache(t *testing.T) {
	asked(t, "apache")
	beside(t, entrance.Apache, "apache2", "apache2", "/etc/apache2", "/etc/apache2/sites-enabled/old.conf", "<VirtualHost *:80>\n    ServerName old.example\n    DocumentRoot /srv/enttest/old\n    <Directory /srv/enttest/old>\n        Require all granted\n    </Directory>\n</VirtualHost>\n")
}

func TestRealDOM10_BesideCaddy(t *testing.T) {
	asked(t, "caddy")
	beside(t, entrance.Caddy, "caddy", "caddy", "/etc/caddy", "/etc/caddy/Caddyfile", "http://old.example, :80 {\n\troot * /srv/enttest/old\n\tfile_server\n}")
}

func shim() *helper {
	h := here()
	h.lang.read = func(kind, first string, f fs.FS) ([]entrance.FoundSite, error) {
		l, err := entrance.Read(kind, first, f)
		if code(err) == "UNSUPPORTED" {
			return nil, nil
		}
		return l, err
	}
	return h
}
