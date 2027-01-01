package entrance

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// These tests start the real web servers with what Render writes and compare
// their answers with Match. The programs are looked for below $NOVA_SERVERS
// or ~/ws-a/root (unpacked packages, nothing installed):
//
//	apt-get download caddy nginx nginx-common apache2 apache2-bin libapr1t64 libaprutil1t64 …
//	for d in *.deb; do dpkg -x $d ~/ws-a/root; done

type bench struct {
	kind  string
	dir   string // files of this run
	l     Layout
	s     *State
	proc  *exec.Cmd
	log   *os.File
	start func() *exec.Cmd
	again func(t testing.TB) // makes the running server read its files anew
}

func serversRoot(t testing.TB) string {
	root := os.Getenv("NOVA_SERVERS")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, "ws-a", "root")
	}
	if _, err := os.Stat(root); err != nil {
		t.Skip("no web servers in " + root)
	}
	return root
}

func program(t testing.TB, root, kind string) (path string) {
	path = filepath.Join(root, map[string]string{Caddy: "usr/bin/caddy", Nginx: "usr/sbin/nginx", Apache: "usr/sbin/apache2"}[kind])
	if _, err := os.Stat(path); err != nil {
		t.Skip("no " + kind)
	}
	return path
}

func versionOf(t testing.TB, kind, path string, env []string) string {
	arg := map[string]string{Caddy: "version", Nginx: "-v", Apache: "-v"}[kind]
	c := exec.Command(path, arg)
	c.Env = env
	b, _ := c.CombinedOutput()
	for f := range strings.FieldsSeq(strings.NewReplacer("/", " ", "v", " ").Replace(string(b))) {
		if f[0] >= '0' && f[0] <= '9' && strings.Contains(f, ".") {
			return f
		}
	}
	t.Fatalf("version of %s: %s", kind, b)
	return ""
}

// bring starts a web server with a state.
func bring(t testing.TB, kind string, s *State, dir string) *bench {
	t.Helper()
	root := serversRoot(t)
	bin := program(t, root, kind)
	os.Chmod(dir, 0o755)
	env := append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME="+dir, "XDG_CONFIG_HOME="+dir)
	if libs, _ := filepath.Glob(root + "/usr/lib/*-linux-gnu"); len(libs) > 0 {
		env = append(env, "LD_LIBRARY_PATH="+libs[0])
	}
	b := &bench{kind: kind, dir: dir, s: s}
	b.l = Layout{Root: dir + "/root", Proof: dir + "/proof", GateSocket: dir + "/gate.sock", DoorSocket: dir + "/door.sock", HTTP: 18080, HTTPS: 18443, Alone: true, Version: versionOf(t, kind, bin, env)}
	if _, err := os.Stat("/proc/net/if_inet6"); err != nil {
		b.l.NoIPv6 = true
	}
	if kind == Apache {
		b.l.Listen = []int{18080, 18443}
	}
	os.MkdirAll(dir+"/proof"+ProofPath, 0o755)
	os.WriteFile(dir+"/proof"+ProofPath+"token_-1", []byte("the proof"), 0o644)
	certificate(t, b.l, s)
	b.write(t, s)
	var main string
	var args []string
	inc := string(Include(kind, b.l))
	switch kind {
	case Nginx:
		os.MkdirAll(dir+"/logs", 0o755)
		main = dir + "/nginx.conf"
		text := "pid " + dir + "/nginx.pid;\nworker_processes 1;\ndaemon off;\nerror_log " + dir + "/logs/error.log info;\nevents { worker_connections 1024; }\nhttp {\naccess_log off;\ntypes { text/html html; application/pdf pdf; text/javascript js; }\n"
		for _, x := range []string{"client_body", "proxy", "fastcgi", "uwsgi", "scgi"} {
			text += x + "_temp_path " + dir + "/tmp_" + x + ";\n"
		}
		os.WriteFile(main, []byte(text+inc+"}\n"), 0o644)
		args = []string{"-p", dir, "-c", main}
		if b.l.has(1, 19, 5) {
			args = append(args, "-e", dir+"/logs/start.log")
		}
	case Caddy:
		main = dir + "/Caddyfile"
		os.WriteFile(main, []byte("{\n\tadmin "+b.admin()+"\n\thttp_port 18080\n\thttps_port 18443\n\tauto_https disable_redirects\n}\n"+inc), 0o644)
		args = []string{"run", "--config", main, "--adapter", "caddyfile"}
	case Apache:
		main = dir + "/apache.conf"
		mods := root + "/usr/lib/apache2/modules/mod_"
		text := "ServerRoot " + dir + "\nPidFile " + dir + "/httpd.pid\nMutex file:" + dir + "\nDefaultRuntimeDir " + dir + "\nErrorLog " + dir + "/error.log\nLogLevel warn\nServerName localhost\n"
		for _, m := range append([]string{"mpm_event", "http2", "dir"}, ApacheModules...) {
			text += "LoadModule " + m + "_module " + mods + m + ".so\n"
		}
		text += "TypesConfig /etc/mime.types\n<Directory />\nRequire all denied\n</Directory>\n"
		os.WriteFile(main, []byte(text+inc), 0o644)
		args = []string{"-f", main, "-DFOREGROUND"}
	}
	b.start = func() *exec.Cmd {
		c := exec.Command(bin, args...)
		c.Env, c.Dir = env, dir
		c.Stdout, c.Stderr = b.log, b.log
		return c
	}
	b.log, _ = os.Create(dir + "/output.log")
	b.again = func(t testing.TB) {
		if kind != Caddy {
			b.proc.Process.Signal(map[string]syscall.Signal{Nginx: syscall.SIGHUP, Apache: syscall.SIGUSR1}[kind])
			return
		}
		c := exec.Command(bin, "reload", "--config", main, "--adapter", "caddyfile", "--address", b.admin())
		c.Env = env
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("reload: %v %s", err, out)
		}
	}
	test := map[string][]string{Nginx: {"-t"}, Caddy: {"validate", "--config", main, "--adapter", "caddyfile"}, Apache: {"-t", "-f", main}}[kind]
	if kind == Nginx {
		test = append(test, args...)
	}
	c := exec.Command(bin, test...)
	c.Env = env
	began := time.Now()
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s refuses its settings: %v\n%s", kind, err, clip(string(out), 4000))
	}
	t.Logf("%s %s: own test took %v", kind, b.l.Version, time.Since(began).Round(time.Millisecond))
	// A server left over from a stopped run would answer instead of this one.
	for _, port := range []string{"18080", "18443"} {
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatalf("port %s is taken: %v", port, err)
		}
		l.Close()
	}
	b.proc = b.start()
	if err := b.proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		b.proc.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { b.proc.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			b.proc.Process.Kill()
			<-done
		}
		if t.Failed() {
			for _, f := range []string{"output.log", "error.log", "logs/error.log"} {
				x, _ := os.ReadFile(dir + "/" + f)
				if len(x) > 2500 {
					x = x[len(x)-2500:]
				}
				t.Logf("%s:\n%s", f, x)
			}
		}
	})
	for range 1200 {
		r, err := b.raw(false, LiveName, "GET /live HTTP/1.1\r\nHost: "+LiveName+"\r\nConnection: close\r\n\r\n")
		if err == nil && r.StatusCode == 200 && r.body == strconv.FormatInt(s.Version, 10) {
			return b
		}
		time.Sleep(50 * time.Millisecond)
	}
	x, _ := os.ReadFile(dir + "/output.log")
	t.Fatalf("%s does not show the live mark\n%s", kind, clip(string(x), 3000))
	return nil
}

// admin is where Caddy takes orders. A socket cannot have a long path.
func (b *bench) admin() string {
	if at := b.dir + "/admin.sock"; len(at) < 100 {
		return "unix/" + at
	}
	return "off"
}

// change brings another state to the running server and returns when it
// answers with it.
func (b *bench) change(t testing.TB, s *State) {
	t.Helper()
	b.write(t, s)
	b.again(t)
	for range 400 {
		r, err := b.raw(false, LiveName, "GET /live HTTP/1.1\r\nHost: "+LiveName+"\r\nConnection: close\r\n\r\n")
		if err == nil && r.body == strconv.FormatInt(s.Version, 10) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the new state does not show")
}

func (b *bench) write(t testing.TB, s *State) {
	t.Helper()
	files, err := Render(b.kind, s, b.l)
	if err != nil {
		t.Fatal(err)
	}
	v := fmt.Sprintf("%s/versions/%012d", b.l.Root, s.Version)
	os.MkdirAll(v, 0o755)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(v, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Remove(b.l.Current())
	if err := os.Symlink(v, b.l.Current()); err != nil {
		t.Fatal(err)
	}
}

func certificate(t testing.TB, l Layout, s *State) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour * 24)}
	for _, x := range s.Sites {
		c.DNSNames = append(c.DNSNames, x.Names...)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := x509.MarshalPKCS8PrivateKey(key)
	os.MkdirAll(filepath.Dir(l.Chain("c1")), 0o755)
	os.WriteFile(l.Chain("c1"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(l.Key("c1"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), 0o644)
}

type reply struct {
	*http.Response
	body string
	echo *echo
}

// raw sends bytes as they are, because clients tidy addresses up.
func (b *bench) raw(secure bool, sni, text string) (*reply, error) {
	var c net.Conn
	var err error
	if secure {
		c, err = tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", "127.0.0.1:18443", &tls.Config{InsecureSkipVerify: true, ServerName: sni, NextProtos: []string{"http/1.1"}})
	} else {
		c, err = net.DialTimeout("tcp", "127.0.0.1:18080", 5*time.Second)
	}
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(c, text); err != nil {
		return nil, err
	}
	method, _, _ := strings.Cut(text, " ")
	r, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: method})
	if err != nil {
		return nil, err
	}
	x, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	out := &reply{Response: r, body: string(x)}
	if r.Header.Get("X-Echo") != "" {
		out.echo = &echo{}
		if err := json.Unmarshal(x, out.echo); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (b *bench) get(secure bool, host, uri string, fields ...string) (*reply, error) {
	return b.send("GET", secure, host, uri, "", fields...)
}

func (b *bench) send(method string, secure bool, host, uri, body string, fields ...string) (*reply, error) {
	text := method + " " + uri + " HTTP/1.1\r\nHost: " + host + "\r\nConnection: close\r\n"
	for _, f := range fields {
		text += f + "\r\n"
	}
	if body != "" {
		text += "Content-Length: " + strconv.Itoa(len(body)) + "\r\n"
	}
	name, _, _ := strings.Cut(host, ":")
	return b.raw(secure, name, text+"\r\n"+body)
}

// echo is what an application has received.
type echo struct {
	Port   int
	Method string
	URI    string
	Host   string
	Fields http.Header
	Body   int64
}

func applications(t testing.TB, ports ...int) {
	serversRoot(t) // without servers no port is opened
	for _, port := range ports {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				c, rw, _ := w.(http.Hijacker).Hijack()
				defer c.Close()
				rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Path: " + r.RequestURI + "\r\n\r\n")
				rw.Flush()
				io.Copy(c, rw)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				for i := range 3 {
					fmt.Fprintf(w, "data: %d\n\n", i)
					w.(http.Flusher).Flush()
					time.Sleep(300 * time.Millisecond)
				}
				return
			}
			n, _ := io.Copy(io.Discard, r.Body)
			w.Header().Set("X-Echo", "1")
			if s := r.URL.Query().Get("status"); s != "" {
				c, _ := strconv.Atoi(s)
				w.Header().Set("X-Frame-Options", "DENY")
				w.WriteHeader(c)
			}
			json.NewEncoder(w).Encode(echo{port, r.Method, r.RequestURI, r.Host, r.Header, n})
		})
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: h, ErrorLog: log.New(io.Discard, "", 0)}
		go srv.Serve(l)
		t.Cleanup(func() { srv.Close() })
	}
}

// fakeGate says yes to the cookie or token "yes".
type fakeGate struct {
	mu    sync.Mutex
	asked []http.Header
	srv   *http.Server
	count atomic.Int64
}

func (g *fakeGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != gateCheck {
		w.Header().Set("X-Gate", "page")
		fmt.Fprintf(w, "gate %s %s %s %s", r.Method, r.RequestURI, strings.Join(r.Header[gateSite], ","), strings.Join(r.Header[gateAddress], ","))
		return
	}
	g.count.Add(1)
	g.mu.Lock()
	h := r.Header.Clone()
	h.Set("Method", r.Method)
	h.Set("Host", r.Host)
	g.asked = append(g.asked, h)
	g.mu.Unlock()
	c, _ := r.Cookie(GateCookie)
	switch {
	case c != nil && c.Value == "yes" || r.Header.Get(gateToken) == "yes":
		w.Header().Set(UserField, "anna")
	case c != nil && c.Value == "nameless":
	case c != nil && c.Value == "broken":
		w.WriteHeader(500)
	case c != nil && c.Value == "forbidden":
		w.WriteHeader(403)
	case r.Header.Get("Accept") == "text/html":
		w.Header().Set(gateTo, GatePath+"start?to="+url.QueryEscape(r.Header.Get(gateURI)))
		w.WriteHeader(401)
	default:
		w.WriteHeader(401)
	}
}

func (g *fakeGate) last() http.Header {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.asked[len(g.asked)-1]
}

func openGate(t testing.TB, path string) *fakeGate {
	g := &fakeGate{}
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(path, 0o666)
	g.srv = &http.Server{Handler: g}
	go g.srv.Serve(l)
	t.Cleanup(func() { g.srv.Close() })
	return g
}

func folders(t testing.TB) string {
	dir := t.TempDir()
	os.Chmod(filepath.Dir(dir), 0o755)
	for name, text := range map[string]string{
		"shop/files/index.html": "files index", "shop/files/a.txt": "a", "shop/files/sub/index.html": "sub index", "shop/files/empty/x.txt": "x", "shop/files/.env": "SECRET", "shop/files/sub/.git/config": "SECRET",
		"shop/files/.well-known/x": "hidden", "shop/files/mit leer.txt": "space", "shop/files/[id].js": "id", "shop/files/a+b.txt": "plus", "shop/files/über.txt": "ü", "shop/files/run.php": "<?php", "shop/index.html": "f index", "shop/a.txt": "f a",
		"docs/index.html": "docs index", "docs/a.html": "docs a", "docs/sub/index.html": "docs sub", "docs/.secret": "SECRET",
		releaseFolder + "/index.html": "start page", releaseFolder + "/about.html": "about", releaseFolder + "/data.json": "{}", releaseFolder + "/assets/app.js": "app", releaseFolder + "/assets/page.html": "page",
		releaseFolder + "/a b/x.css": "css", releaseFolder + "/img/logo-3f9a2b1c.png": "logo", releaseFolder + "/img/photo-20240131.png": "photo", releaseFolder + "/.env": "SECRET", releaseFolder + "/sub/index.html": "sub", releaseFolder + "/x-3f9a2b1c.html": "print",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
	return dir
}

var kinds = []string{Nginx, Caddy, Apache}

// onDisk says what a folder has to answer.
func onDisk(tg *Target, file string) (status int, body string) {
	if st, err := os.Stat(file); err == nil && st.IsDir() && !strings.HasSuffix(file, "/") {
		return 301, ""
	}
	if strings.HasSuffix(file, "/") {
		file += "index.html"
	}
	b, err := os.ReadFile(file)
	if err != nil && tg.Whole && !tg.keeps(strings.TrimPrefix(file, tg.Folder)) {
		b, err = os.ReadFile(tg.Folder + "/index.html")
	}
	if err != nil {
		return 404, ""
	}
	return 200, string(b)
}

var pieces = []string{"/", "//", "/", "/", "%2F", "%2f", "api", "API", "ap", "%61pi", "admin", "%61dmin", "Admin", "files", "file%73", "a.txt", "x.pdf", ".pdf", "docs", "sub", "..", ".", "%2e%2e", "%2E", ".%2e", "..;", "%2e%2e%3b", ";x=1", ".env", ".git",
	".well-known", "old", "Old", "OLD", "page.html", "blog", "2012", "gone", "goner", "away", "x", "y", "%00", "%0a", "%7f", "%", "%zz", "%25", "%252e", "%5c", "\\", "|", "%7C", "#", "%23", "%3F", "+", "%20", "[id].js", "mit%20leer.txt", "a+b.txt", "%C3%BCber.txt", "%C3%BCber%20uns", "%FF",
	"hooks", "pub", "z.js", "app", "end", "f", "go", "was", "index.html", "~", "'", "$1", "{x}", "\"", "<", "é", ".nova-gate", "start", "check", "-check", "caf%C3%A9%20bar", "a/very/long/path/that/needs/mor", "e/than/one/step/in/the/tables/of/nginx/index.php", "evil.example", "mix", "one", "many", "assets", "soon", "but", "team", "shut", "nova-hook", "logo-3f9a2b1c.png", "empty", "secret", ".secret", "*"}

func randomURI(r *mrand.Rand) string {
	u := "/"
	for range r.Intn(7) {
		u += pieces[r.Intn(len(pieces))]
		if r.Intn(2) == 0 {
			u += "/"
		}
	}
	switch r.Intn(6) {
	case 0:
		u += "?a=1&b=%2F"
	case 1:
		u += "?"
	case 2:
		u += "?/../x"
	}
	return u
}

var fixedURIs = []string{"/", "/api", "/api/", "/api/x%2Fy?z=1", "/apix", "/API/x", "/api/admin", "/api/admin/x", "/api//admin", "/api%2Fadmin/x", "/%61pi/%61dmin", "/api/./admin", "/api/../api/admin", "/api/%2e%2e/admin", "/api/..;/admin", "/api/admin%2f..%2f..", "//api/admin", "/api/x/..", "/.", "/..",
	"/files", "/files/", "/files/a.txt", "/files//a.txt", "/files/sub", "/files/sub/", "/files/sub?x=1", "/files/empty", "/files/empty/", "/files/.env", "/files/%2eenv", "/files/sub/.git/config", "/files/.well-known/x", "/files/x.pdf", "/files/a/b.pdf", "/files/.pdf", "/files/a.pdf/x", "/files/mit%20leer.txt", "/files/[id].js", "/files/%5Bid%5D.js", "/files/a+b.txt", "/files/%C3%BCber.txt", "/files/run.php", "/files/run.php/x", "/files/a.txt/", "/files/index.html", "/files/none", "/files/a.txt%3Fx",
	"/docs", "/docs/", "/docs/a.html", "/docs/none", "/docs/none/", "/docs/sub", "/docs/.secret", "/docs//sub//", "/docs%2Fa.html", "/%64ocs/a.html", "/docs/%5ca.html", "/docs/%5c.secret", "/docs/%5csub", "/docs/*", "/docs/*.html", "/docs/%3F.html", "/docs/[a].html", "/files/%5ca.txt", "/files/%5c.env", "/files/%5csub", "/files/sub%5c", "/files/*", "/files/{a,b}.txt", "/files/%7Ba%7D.txt",
	"/old", "/Old", "/OLD", "/old/", "//old", "/%6Fld", "/old?x=1&y", "/old/page.html", "/old/page.html?z=2", "/caf%C3%A9%20bar", "/caf%c3%a9%20bar?z", "/a/very/long/path/that/needs/more/than/one/step/in/the/tables/of/nginx/index.php", "/a/very/long/path/that/needs/more/than/one/step/in/the/tables/of/nginx/index.php5", "/a/very/long/path/that/needs/mor", "/a/very/long/path/that/needs/mor%7C", "/a/very/long/path/that/needs/more",
	"/x%7Cy%7Cz%7C/old%7Cc%7Chttps:%2F%2Fevil.example%7C%23/old", "/old%7Cc%7Cevil%7C%23/old",
	"/blog", "/blog/", "/blog/a%2Fb/c?d=e", "/blog//evil.example", "/blog%2F%2Fevil.example/x", "/blog/2012/x", "/blog/2012/", "/gone", "/goner/x?y=1", "/away", "/away/", "/away/a/b?c", "/awayx", "/%C3%BCber%20uns/a", "/%C3%BCber%20uns",
	"/.nova-gate/start?to=%2F", "/.nova-gate", "/.nova-gatex", "/%2Enova-gate/x", "//.nova-gate//start", "/x/end", "/x/a/b/end", "/x//end", "/app", "/app/x",
	"/hooks", "/hooks/a", "/hooks/admin", "/hooks/%61dmin", "/hooks/..%2fadmin", "/hooks/%2e%2e/x", "/hooks/..;/x", "/hooks;x/y", "/hooks//x", "/hooks/a%2Fb", "/hooks/a%252e", "/hooks/a%5cb", "/HOOKS", "/hooksx", "/pub/z.js", "/pub/a/z.js", "/pub/z.js/x", "/pub/z.jsx", "/pub/z%2ejs", "/hooks/old/x", "/hooks/old/x%2Fy", "/was", "/was?q", "/go", "/f/a.txt", "/f/", "/f", "/f/files", "/f/.env",
	"/one", "/one/", "/one/none", "/one/none/deep", "/one/assets/app.js", "/one/assets/none.js", "/one/assets/", "/one/assets/page.html", "/one/assets/none.html", "/one/a%20b/x.css", "/one/a%20b/none.css", "/one/img/logo-3f9a2b1c.png", "/one/img/logo-3f9a2b1d.png", "/one/.env", "/one/sub", "/one/data.json", "/one/none.json", "/many/assets/app.js", "/many/none", "/many/about.html",
	"/soon", "/soon/x?y=1", "/soon/but", "/soon/but/x", "/soon/butter", "/soon/old", "/%73oon", "/team", "/team/x%2Fy?z=1", "/team/old", "/teams", "/shut", "/shut/x", "/shutter",
	"/.well-known/nova-hook/abc", "/.well-known/nova-hook/", "/.well-known/nova-hook", "/.well-known/nova-hooks", "/.well-known/nova-hook/a?b=c", "/.well-known/%6eova-hook/a"}

func TestConformance(t *testing.T) {
	dir := folders(t)
	applications(t, 18101, 18102, 18103, 18104)
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			s := sample(dir, kind != Apache)
			if err := Check(s, Rules{OwnPorts: []int{8443, 8444}, Folders: []string{filepath.Dir(dir)}, Certificates: map[string]bool{"c1": true}}); err != nil {
				t.Fatal(err)
			}
			b := bring(t, kind, s, t.TempDir())
			openGate(t, b.l.GateSocket)
			r := seed(7)
			uris := slices.Clone(fixedURIs)
			for range 450 {
				uris = append(uris, randomURI(r))
			}
			type job struct {
				x      *site
				secure bool
				host   string
				uri    string
				cookie string
			}
			jobs := make(chan job)
			var wg sync.WaitGroup
			var n, bad atomic.Int64
			for range 8 {
				wg.Go(func() {
					for j := range jobs {
						if m := b.compare(j.x, j.secure, j.host, j.uri, j.cookie); m != "" {
							if bad.Add(1) <= 25 {
								t.Errorf("%v %s %s [%s]: %s", j.secure, j.host, j.uri, j.cookie, m)
							}
						}
						n.Add(1)
					}
				})
			}
			all, err := understand(s)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range all {
				for k, u := range uris {
					jobs <- job{x, true, x.Names[k%len(x.Names)], u, ""}
					if x.Gate != nil || x.asks() {
						jobs <- job{x, true, x.Names[0], u, "yes"}
					}
					if k%5 == 0 {
						jobs <- job{x, false, x.Names[k%len(x.Names)], u, ""}
					}
				}
			}
			close(jobs)
			wg.Wait()
			t.Logf("%s %s: %d requests, %d differ from Match", kind, b.l.Version, n.Load(), bad.Load())
		})
	}
}

// compare asks the web server and Match and names the first difference.
func (b *bench) compare(x *site, secure bool, host, uri, cookie string) string {
	a := x.answer(secure, host, uri)
	if secure && x.Certificate == "" {
		return ""
	}
	if a.Kind == ByNotice && a.People && cookie == "yes" {
		p, _ := canon(uri)
		a = x.inside(host, uri, p)
	}
	fields := []string{"Nova-User: evil", "nova_user: evil", "Nova_User: evil", "X-Forwarded-For: 6.6.6.6", "X-Forwarded-Proto: http", "X_Forwarded_For: 6.6.6.6", "X-Forwarded-Host: evil.example", "Forwarded: for=6.6.6.6", "X-Real-IP: 6.6.6.6", "X-Original-URL: /admin", "Nova-Gate-Site: evil", "Accept: text/html"}
	if cookie != "" {
		fields = append(fields, "Cookie: a=1; "+GateCookie+"="+cookie+"; b=2")
	} else {
		fields = append(fields, "Cookie: a=1; b=2")
	}
	r, err := b.get(secure, host, uri, fields...)
	if err != nil {
		return err.Error()
	}
	loc := r.Header.Get("Location")
	if strings.HasPrefix(loc, "/") {
		loc = "https://" + host + ":18443" + loc
	}
	want := func(status int, location string) string {
		if strings.HasPrefix(location, "/") {
			location = "https://" + host + location
		}
		if strings.HasPrefix(location, "https://"+host+"/") || strings.HasPrefix(location, "https://"+x.Names[0]+"/") && a.Kind != ByRedirect && a.Kind != ByRoute {
			location = strings.Replace(location, ".example/", ".example:18443/", 1)
		}
		if r.StatusCode != status || strings.TrimSuffix(loc, "?") != strings.TrimSuffix(location, "?") { // an empty query says nothing
			return fmt.Sprintf("%s %s: got %d %q %s, want %d %q", a.Kind, a.Rule, r.StatusCode, loc, clip(r.body, 200), status, location)
		}
		return ""
	}
	if a.Kind == ByRefusal {
		if r.echo != nil || r.StatusCode != 400 && !(b.kind == Apache && r.StatusCode == 404) {
			return fmt.Sprintf("refused, but got %d %s", r.StatusCode, clip(r.body, 200))
		}
		return ""
	}
	if a.Asks && cookie == "" {
		path := GatePath + "start?to=" + url.QueryEscape(uri)
		return want(302, "https://"+host+path)
	}
	switch a.Kind {
	case ByProof:
		if p, _ := canon(uri); p == ProofPath+"token_-1" {
			return want(200, "")
		}
		return want(404, "")
	case ByGate, ByHook:
		if s := "gate GET " + uri + " " + x.ID + " 127.0.0.1"; r.body != s && !strings.Contains(uri, "-check") {
			return fmt.Sprintf("gate got %d %q, want %q", r.StatusCode, r.body, s)
		}
		return ""
	case ByRoute:
		if a.Status == 0 {
			break
		}
		fallthrough
	default:
		return want(a.Status, a.Location)
	}
	if a.Target.Kind == Folder {
		status, body := onDisk(a.Target, a.File)
		if status == 301 {
			p, q, asks := strings.Cut(uri, "?")
			if asks && q != "" {
				q = "?" + q
			}
			return want(301, "https://"+host+":18443"+p+"/"+q)
		}
		if m := want(status, ""); m != "" {
			return "file " + a.File + ": " + m
		}
		if status == 200 && r.body != body {
			return fmt.Sprintf("file %s: %q instead of %q", a.File, r.body, body)
		}
		return ""
	}
	e := r.echo
	if e == nil {
		return fmt.Sprintf("the application was not asked: %d %s", r.StatusCode, clip(r.body, 200))
	}
	path := a.Path
	got := e.URI
	if b.kind == Caddy {
		// If nothing in the path is left to decode after the beginning is cut off,
		// Caddy 2.6 writes these few characters in the other spelling.
		same := strings.NewReplacer("%5B", "[", "%5D", "]", "%27", "'", "%2A", "*", "%21", "!", "%28", "(", "%29", ")")
		got, path = same.Replace(got), same.Replace(path)
	}
	if strings.TrimSuffix(got, "?") != strings.TrimSuffix(path, "?") {
		return fmt.Sprintf("the application got %q, want %q", e.URI, path)
	}
	if !slices.ContainsFunc(a.Target.Ports, func(b Backend) bool { return b.Port == e.Port }) {
		return fmt.Sprintf("port %d instead of route %s", e.Port, a.Rule)
	}
	for name := range e.Fields {
		k := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
		if strings.HasPrefix(k, "nova-gate") || k == "forwarded" || k == "x-original-url" || k == "nova-user" && (cookie == "" || name != UserField) || strings.Contains(name, "_") {
			return "the application got " + name
		}
	}
	for name, v := range map[string]string{"X-Forwarded-For": "127.0.0.1", "X-Forwarded-Proto": "https", "X-Real-Ip": "127.0.0.1"} {
		if got := e.Fields[name]; len(got) != 1 || got[0] != v {
			return fmt.Sprintf("%s: %q", name, got)
		}
	}
	for _, v := range []string{e.Host, e.Fields.Get("X-Forwarded-Host")} {
		if strings.TrimSuffix(v, ":18443") != host {
			return "host " + v
		}
	}
	name := ""
	if x.Gate != nil && x.Gate.PassName && a.Asks {
		name = "anna"
	}
	if got := e.Fields.Get(UserField); got != name {
		return fmt.Sprintf("name %q instead of %q", got, name)
	}
	if c := e.Fields.Get("Cookie"); strings.Contains(c, GateCookie) && (x.Gate != nil || x.asks()) || !strings.Contains(c, "a=1; ") || !strings.HasSuffix(c, "; b=2") {
		return fmt.Sprintf("cookie %q", c)
	}
	return ""
}
