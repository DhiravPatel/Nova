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

	"golang.org/x/sys/unix"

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

const packagesNow = "dpkg-query -W -f '${db:Status-Abbrev} ${Package}\\n' | grep '^ii' | awk '{print $2}'"

// mine are the folders that a test makes and deletes.
const mine = "/etc/systemd/system/caddy.service.d /etc/systemd/system/nginx.service.d /etc/caddy /etc/nginx /etc/apache2 /var/lib/caddy /srv/enttest"

// clean proves that the machine is as before, whatever a test did. The machine
// is shared: only packages that the web servers bring, and that were not there,
// are removed, and no folder that existed before the test.
func clean(t *testing.T) {
	t.Helper()
	if s := sh(t, "ls -d "+mine+" /etc/nova-entrance/entrance.json 2>/dev/null || true"); s != "" {
		t.Fatal("this was here before the test, so it stays, and the test does not run: ", s)
	}
	had := strings.Fields(sh(t, packagesNow))
	ours := strings.Fields(sh(t, "for p in caddy nginx apache2; do apt-get -s install $p; done | awk '$1 == \"Inst\" {print $2}'"))
	list := func() string {
		var l []string
		for _, p := range strings.Fields(sh(t, packagesNow)) {
			if slices.Contains(had, p) || slices.Contains(ours, p) {
				l = append(l, p)
			}
		}
		return strings.Join(l, "\n") + "\n" + sh(t, "ls /etc /etc/systemd/system /var/lib")
	}
	before := list()
	account := exec.Command("/usr/bin/id", "caddy").Run() == nil
	t.Cleanup(func() {
		_ = exec.Command("/bin/sh", "-c", "systemctl stop caddy nginx apache2").Run()
		var came []string
		for _, p := range strings.Fields(sh(t, packagesNow)) {
			if !slices.Contains(had, p) && slices.Contains(ours, p) {
				came = append(came, p)
			}
		}
		if len(came) > 0 {
			t.Log("removing what came: ", came)
			sh(t, "DEBIAN_FRONTEND=noninteractive dpkg --purge "+strings.Join(came, " "))
		}
		sh(t, "rm -rf /etc/nova-entrance "+mine+"; systemctl daemon-reload; systemctl reset-failed caddy nginx apache2 2>/dev/null || true")
		if !account { // the package leaves it behind
			_ = exec.Command("/usr/sbin/userdel", "caddy").Run()
		}
		if after := list(); after != before {
			t.Errorf("the machine is not as before: %q", differ(before, after))
		}
	})
}

// offline keeps Caddy on this machine for as long as it exists, because no
// test may ever reach a real certificate authority. It is there before Caddy is.
func offline(t *testing.T) {
	t.Helper()
	const dir = "/etc/systemd/system/caddy.service.d"
	sh(t, "mkdir -p "+dir)
	// Not even the name of an authority is asked for outside of this machine.
	write(t, dir+"/hosts.test", "127.0.0.1 localhost acme-v02.api.letsencrypt.org acme-staging-v02.api.letsencrypt.org acme.zerossl.com api.zerossl.com\n")
	write(t, dir+"/10-test-offline.conf", "[Service]\nIPAddressDeny=any\nIPAddressAllow=127.0.0.1 ::1\nBindReadOnlyPaths="+dir+"/hosts.test:/etc/hosts\n")
	sh(t, "systemctl daemon-reload")
	// The block itself is tried with the packages' own server, not with an authority.
	try := "/usr/bin/curl -sS -m 8 -o /dev/null http://ports.ubuntu.com/"
	sh(t, "systemd-run -q --wait --collect "+try)
	if exec.Command("/bin/sh", "-c", "systemd-run -q --wait --collect -p IPAddressDeny=any -p IPAddressAllow=127.0.0.1 -p IPAddressAllow=::1 "+try).Run() == nil {
		t.Fatal("this machine cannot keep Caddy away from the network")
	}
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

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not seen: ", what)
		}
	}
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

// asNobody runs a line as an account without any rights.
func asNobody(t *testing.T, line string) {
	t.Helper()
	if b, err := exec.Command("/usr/sbin/runuser", "-u", "nobody", "--", "/bin/sh", "-c", line).CombinedOutput(); err != nil {
		t.Fatal(line, err, string(b))
	}
}

// TestRealDOM10_Sealed is the border itself, on real files.
func TestRealDOM10_Sealed(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	const top = "/srv/entsealed"
	if exists(top) {
		t.Fatal(top, " is in use")
	}
	t.Cleanup(func() { _ = os.RemoveAll(top) })
	for _, x := range []struct{ name, make, folder, where, why string }{
		{"root's own", "", "a", "", ""},
		{"links inside", "ln -s b/in a/l; ln -s nowhere a/dead; ln -s a cur", "cur", "", ""},
		{"a file of others", "touch a/f; chown nobody a/f; chmod 666 a/f", "a", "", ""},
		{"itself", "chown nobody a", "a", "a", "writable"},
		{"below", "chown nobody a/b/in", "a", "a/b/in", "writable"},
		{"group", "chmod g+w a/b", "a", "a/b", "writable"},
		{"everybody, sticky", "chmod 1777 a/b", "a", "a/b", "writable"},
		{"on the way", "mkdir -p u/x; chown nobody u", "u/x", "u", "writable"},
		{"through a link", "mkdir -p u/x; chown nobody u; ln -s u/x cur", "cur", "u", "writable"},
		{"out", "ln -s /etc/ssl a/l", "a", "a/l", "link"},
		{"out by dots", "ln -s ../../../etc a/b/l", "a", "a/b/l", "link"},
		{"out by two links", "ln -s b/in a/b1; ln -s b1/../../.. a/l", "a", "a/l", "link"},
		{"proc", "ln -s /proc/self/root a/l", "a", "a/l", "link"},
	} {
		sh(t, "rm -rf "+top+"; mkdir -p "+top+"/a/b/in; cd "+top+"; chmod -R 755 .; "+x.make)
		where, why, err := sealed(top + "/" + x.folder)
		if x.where != "" {
			x.where = top + "/" + x.where
		}
		if err != nil || where != x.where || why != x.why {
			t.Errorf("%s: %q %q %v, expected %q %q", x.name, where, why, err, x.where, x.why)
		}
	}
	// Lists of access, written as the kernel keeps them, so that no tool is needed.
	list := "\x02\x00\x00\x00" + "\x01\x00\x07\x00\xff\xff\xff\xff" + "\x02\x00\x07\x00\xfe\xff\x00\x00" + "\x04\x00\x05\x00\xff\xff\xff\xff" + "\x10\x00\x07\x00\xff\xff\xff\xff" + "\x20\x00\x05\x00\xff\xff\xff\xff"
	for _, kind := range []string{"access", "default"} {
		sh(t, "rm -rf "+top+"; mkdir -p "+top+"/a/b; chmod -R 755 "+top)
		if err := unix.Setxattr(top+"/a/b", "system.posix_acl_"+kind, []byte(list), 0); err != nil {
			t.Fatal(kind, err)
		}
		if kind == "access" { // the list is real: nobody can write
			asNobody(t, "ln -s /etc "+top+"/a/b/x; rm "+top+"/a/b/x")
		}
		if where, why, err := sealed(top + "/a"); why != "writable" || where != top+"/a/b" {
			t.Error("list of access", kind, where, why, err)
		}
	}
	sh(t, "rm -rf "+top+"; mkdir -p "+top+"/a; cd "+top+"/a; seq 1 100100 | xargs touch")
	began := time.Now()
	if _, why, err := sealed(top + "/a"); why != "large" || err != nil {
		t.Error("too large", why, err)
	}
	t.Log("100000 files took ", time.Since(began))
}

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
		key := h.at(h.vault(), "shop1/current/key.pem")
		for _, who := range []string{"nobody", "nova-core", "www-data"} {
			if exec.Command("/usr/sbin/runuser", "-u", who, "--", "/bin/cat", key).Run() == nil {
				t.Error(who, "can read the key")
			}
		}
		t.Log(sh(t, "stat -L -c '%A %U:%G %n' /etc/nova-entrance "+h.at(h.vault())+" "+key+" /etc/nova-entrance/current /etc/nova-entrance/current/*"))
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
		defer x.Process.Kill() // it holds the lock
		for i := 0; !exists(h.at(openFile)) && i < 200; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		eventually(t, "the new state", func() bool {
			p, err := get("http://" + entrance.LiveName + entrance.LivePath)
			return err == nil && p.status == 200 && strings.Contains(p.body, "4")
		})
		_ = x.Process.Kill()
		_ = x.Wait()
		live(t, 4)
		if err := here().recover(t.Context(), true); err != nil {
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
		r := bufio.NewReader(conn)
		if _, err := r.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		second := a.issue(t, c, "shop1", "shop.example", "www.shop.example")
		if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "shop1", Chain: chain(second)}); err != nil {
			t.Fatal(why(err))
		}
		took := apply(t, c, stateWith(5, port, "shop1"), nil, nil)
		eventually(t, "the new certificate", func() bool { // the former workers of nginx answer for a moment
			p, err := get("https://shop.example/x")
			return err == nil && p.status == 200 && p.cert.Equal(second)
		})
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		if b, err := io.ReadAll(r); err != nil || !strings.Contains(string(b), "line 399") {
			t.Fatal("the connection was cut", len(b), err)
		}
		all := []time.Duration{took}
		for i := range 5 { // back and forth, and version 5 is the last one
			all = append(all, apply(t, c, stateWith([]int64{6, 5, 6, 7, 5}[i], port, "shop1"), nil, nil))
		}
		load, _ := os.ReadFile("/proc/loadavg")
		t.Logf("changes took %v; load of the machine %.4s", all, load)
		busy, _, _ := strings.Cut(string(load), " ")
		now, _ := strconv.ParseFloat(busy, 64) // others use this machine too
		if slices.Sort(all); all[3] > time.Second && now < 1.5 {
			t.Error("the usual change took", all[3])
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
		// Somebody who may write in the folder puts links there. They know the
		// numbers of sites and certificates, but cannot list NOVA's folder.
		for _, who := range []string{"nobody", "www-data"} {
			if exec.Command("/usr/sbin/runuser", "-u", who, "--", "/bin/ls", "/etc/nova-entrance").Run() == nil {
				t.Error(who, "can list NOVA's folder")
			}
		}
		links(t, h, kind, port)
		if s := sh(t, "find /var/lib/caddy /run/caddy -name '*.json' 2>/dev/null || true"); s != "" && h.table[kind].kind == entrance.Caddy {
			t.Log("files with settings of Caddy: ", s)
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

// links is the attack: an account without rights that may write in a published
// folder puts links there, to everything whose path can be known, and then to
// the real files, as if it had guessed their names.
func links(t *testing.T, h *helper, kind string, port int) {
	t.Helper()
	const own = "/var/lib/caddy/.local/share/caddy/"
	known := map[string]string{"shadow": "/etc/shadow", "key": "/etc/nova-entrance/certificates/shop1/current/key.pem", "state": "/etc/nova-entrance/current/state.json",
		"site": "/etc/nova-entrance/current/site-shop.caddy", "conf": "/etc/nova-entrance/current/site-shop.conf", "note": "/etc/nova-entrance/entrance.json", "folder": "/etc/nova-entrance",
		"now": "/etc/nova-entrance/current", "global": "/etc/nova-entrance/global", "auto": "/var/lib/caddy/.config/caddy/autosave.json", "mem": "/proc/self/environ", "admin": adminSocket,
		"ownkey": own + "certificates/local/own.example/own.example.key", "ownca": own + "pki/authorities/local/root.key", "home": "/var/lib/caddy"}
	present := h.table[kind].kind == entrance.Caddy && !installed(t, h)
	exact := map[string]string{}
	if h.table[kind].kind != entrance.Caddy || present {
		real, err := filepath.Glob("/etc/nova-entrance/current/site-shop*")
		if err != nil || len(real) == 0 {
			t.Fatal(real, err)
		}
		exact = map[string]string{"realkey": h.at(h.vault(), "shop1/current/key.pem"), "realsite": real[0]}
	}
	served := func() (l []string) {
		for _, m := range []map[string]string{known, exact} {
			for n, to := range m {
				for _, end := range []string{"", "/"} {
					if p, err := get("https://shop.example/files/" + n + end); err == nil && p.status == 200 && p.body != "" {
						l = append(l, to)
					}
				}
			}
		}
		return l
	}
	sh(t, "chown -R nobody "+site)
	for _, m := range []map[string]string{known, exact} {
		for n, to := range m {
			asNobody(t, "ln -s "+to+" "+site+"/"+n)
		}
	}
	asNobody(t, "ln -s /etc/passwd "+site+"/passwd")
	c := serve(t, h)
	if present {
		// The attack is real: root gave the folder away, and until the next change Caddy follows.
		if l := served(); !slices.Contains(l, exact["realkey"]) {
			t.Error("this test does not show the danger any more", l)
		} else {
			t.Log("before the folder is closed, Caddy serves ", l)
		}
		out, err := do[api.FolderOut](c, api.OpProbe, api.FolderIn{Folder: site})
		if err != nil || out.Open != "writable" || out.OpenAt != site {
			t.Errorf("%+v %v", out, err)
		}
		// A new site cannot have this folder, and nothing changes.
		st := stateWith(8, port, "shop1")
		st.Sites[0].Routes[1].ID, st.Sites[0].ID = "r9", "other"
		if _, _, err := c.exchangeWith(api.ApplyIn{State: st}, yes); code(err) != "DOM-FOLDER-OPEN" {
			t.Error(why(err))
		} else {
			t.Log(why(err))
		}
		// An unrelated change works, and closes the folder.
		a, k, err := c.exchangeWith(api.ApplyIn{State: stateWith(8, port, "shop1")}, yes)
		if err != nil || k.Version != 8 || len(a.Closed) != 1 || a.Closed[0].Folder != site {
			t.Fatalf("%+v %+v %v", a, k, why(err))
		}
		want(t, "https://shop.example/x", 200, "application")
		if p, err := get("https://shop.example/files/"); err != nil || p.status != 404 {
			t.Error("the folder is not closed", p, err)
		}
	}
	if l := served(); len(l) > 0 {
		t.Error("SERVED through a link: ", l)
	}
	if kind != entrance.Caddy {
		if p, err := get("https://shop.example/files/passwd"); err != nil || p.status == 200 {
			t.Error("a link to a file of somebody else was served", p.status, err)
		}
	}
	sh(t, "chown -R root "+site+"; find "+site+" -type l -delete")
	if present { // root has it back, so visitors do too
		apply(t, c, stateWith(5, port, "shop1"), nil, nil)
		want(t, "https://shop.example/files/", 200, "hello")
	}
}

// TestRealChild is the helper that is killed. It never gets an answer.
func TestRealChild(t *testing.T) {
	var in api.ApplyIn
	if json.Unmarshal([]byte(os.Getenv("ENT_CHILD")), &in) != nil {
		t.Skip("only as a child")
	}
	_, _, _ = serve(t, here()).exchangeWith(in, func(*rpc.Call) { time.Sleep(time.Minute) })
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
	h := here()
	if kind == entrance.Nginx {
		h.sys = only{}
	}
	c := serve(t, h)
	l, err := do[api.Look](c, api.OpLook, struct{}{})
	if err != nil || !slices.Equal(l.Offers, []string{kind}) || len(l.Servers) != 0 {
		t.Fatalf("%+v %v", l, why(err))
	}
	before := sh(t, ""+packagesNow+"; ls /etc /etc/systemd/system")
	for _, at := range []string{"packages", "settings", "start"} { // cancel leaves nothing
		if _, err := install(t, c, kind, at); err != nil {
			t.Fatal(why(err))
		}
		free, err := h.lock(t.Context(), 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		free()
		if left := sh(t, "rm -f /etc/nova-entrance/lock; rmdir /etc/nova-entrance 2>/dev/null; "+packagesNow+"; ls /etc /etc/systemd/system"); left != before {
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
	offline(t)
	h, c := fresh(t, entrance.Caddy)
	if s := sh(t, "systemctl show -p IPAddressDeny --value caddy"); s == "" {
		t.Fatal("Caddy is not cut off")
	}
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
	if b := sh(t, "cat /etc/nova-entrance/current/*.caddy"); strings.Contains(b, "/certificates") || !strings.Contains(out.String(), "by itself") {
		t.Fatal(b)
	}
	if s := sh(t, "systemctl is-active caddy"); s != "active" {
		t.Fatal(s)
	}
	// Caddy's own keys: a line in one of the files that stay makes it create some.
	sh(t, `f=$(ls /etc/nova-entrance/current/site-shop*); printf '\nown.example {\n\ttls internal\n\trespond own\n}\n' >> $f; systemctl restart caddy`)
	eventually(t, "a certificate of Caddy's own", func() bool { p, err := get("https://own.example/"); return err == nil && p.body == "own" })
	where := sh(t, "find /var/lib/caddy -name '*.key'")
	t.Log("Caddy's own keys: ", where)
	for l := range strings.Lines(where) {
		if !secretPart.MatchString(l) {
			t.Error("a key at a path that can be guessed: ", l)
		}
	}
	if s := sh(t, "find /var/lib/caddy -name autosave.json; systemctl show -p Environment --value caddy"); s != "XDG_CONFIG_HOME=/dev/null" {
		t.Error(s)
	}
	links(t, h, entrance.Caddy, 0)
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
	if kind == entrance.Caddy {
		offline(t)
	}
	sh(t, "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "+pkg+" >/dev/null 2>&1; mkdir -p /srv/enttest/old; echo old site > /srv/enttest/old/index.html; chmod -R a+rX /srv/enttest")
	if kind == entrance.Apache {
		sh(t, "rm -f /etc/apache2/sites-enabled/000-default.conf")
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl restart "+unit)
	want(t, "http://old.example/", 200, "old site")
	h := here()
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

	// Taken over, and given back byte for byte. NOVA leaves a file alone that has
	// the site with Caddy's own certificate, so that one goes first.
	if kind == entrance.Caddy {
		if _, _, err := c.exchangeWith(api.ApplyIn{State: stateWith(6, 1, "shop1"), Park: []string{file}}, yes); code(err) != "DOM-10-E1" {
			t.Fatal(why(err))
		}
		b := text(file)
		i := strings.Index(b, "own.example {")
		j := i + strings.Index(b[i:], "}")
		write(t, file, b[:i]+b[j+1:])
		before[file] = before[file][:strings.Index(before[file], "own.example {")] + before[file][strings.LastIndex(before[file], "}")+1:]
		sh(t, "systemctl reload caddy")
	}
	middle := contents(t, tree)
	st := stateWith(6, backend(t), "shop1")
	old := *l.Servers[0].Sites[i].As
	old.ID, old.Headers, old.Certificate = "old", "off", "old1"
	a := newAuthority(t)
	if _, err := do[api.Stored](c, api.OpStore, api.StoreIn{ID: "old1", Chain: string(chainPEM([]*x509.Certificate{a.issue(t, c, "old1", "old.example"), a.cert}))}); err != nil {
		t.Fatal(why(err))
	}
	st.Sites = append(st.Sites, old)
	apply(t, c, st, []string{file}, nil)
	if kind != entrance.Caddy && exists(file) {
		t.Fatal("the file is still there")
	}
	want(t, "https://old.example/", 200, "old site")
	if p, err := get("http://old.example/"); err != nil || p.status/100 != 3 {
		t.Fatal("port 80 does not lead to the closed one", p, err)
	}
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
	beside(t, entrance.Caddy, "caddy", "caddy", "/etc/caddy", "/etc/caddy/Caddyfile", "http://old.example, :80 {\n\troot * /srv/enttest/old\n\tfile_server\n}\nown.example {\n\ttls internal\n\trespond own\n}")
}

func installed(t *testing.T, h *helper) bool {
	t.Helper()
	n, err := h.note()
	if err != nil {
		t.Fatal(err)
	}
	return n.Installed
}

// Root copies, so a file of somebody else must never get into a copy, however
// the owner of the home brought it there.
func TestRealDEP18_ForeignFiles(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	home := dir + "/anna"
	h := &helper{layout: entrance.Layout{Root: dir + "/etc"}, shows: dir + "/shows", roots: func() []string { return []string{home} }}
	for name, do := range map[string]func(f string) error{
		"second1234": func(f string) error { return os.Link(dir+"/secret", f+"/index.html") },
		"folder1234": func(f string) error { return os.Mkdir(f+"/sub", 0o700) },
		"whole12345": func(f string) error { return os.Chown(f, 0, 0) },
		"good123456": func(string) error { return nil },
	} {
		if err := os.WriteFile(dir+"/secret", []byte("SECRET"), 0o600); err != nil {
			t.Fatal(err)
		}
		f := home + "/.local/share/nova/releases/shop12345678/" + name
		if err := os.MkdirAll(f, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Chown(home, 4321, 4321), os.Chown(f, 4321, 4321), do(f)); err != nil {
			t.Fatal(err)
		}
		if err := h.publish(t.Context(), f); (err == nil) != (name == "good123456") || exists(h.shown(f)) != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
