package wire

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

const (
	shop   = "shop.example.com"
	macKey = "zWNDZM6eQGHWpSRTPal5eIUYFTu7EajVIoguysqZ9wG44nMEtx3MUAsUDkMTQ12W"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// signer issues certificates for tests.
type signer struct {
	cert *x509.Certificate
	key  crypto.Signer
	pem  string
}

func newSigner() signer {
	k := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test authority"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der := must(x509.CreateCertificate(rand.Reader, c, c, k.Public(), k))
	return signer{must(x509.ParseCertificate(der)), k, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func (s signer) leaf(start, end time.Time, hosts ...string) (tls.Certificate, string, string) {
	k := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: hosts[0]}, NotBefore: start, NotAfter: end, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, h := range hosts {
		if a := net.ParseIP(h); a != nil {
			c.IPAddresses = append(c.IPAddresses, a)
		} else {
			c.DNSNames = append(c.DNSNames, h)
		}
	}
	der := must(x509.CreateCertificate(rand.Reader, c, s.cert, k.Public(), s.key))
	a := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	b := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(k))}))
	return must(tls.X509KeyPair([]byte(a), []byte(b))), a, b
}

func freePort(t *testing.T) int {
	for range 200 {
		n := must(rand.Int(rand.Reader, big.NewInt(2000))).Int64()
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", 14000+n)); err == nil {
			l.Close()
			return int(14000 + n)
		}
	}
	t.Fatal("no free port")
	return 0
}

// lab is this server with a web server, name servers and an authority.
type lab struct {
	*Part
	t    *testing.T
	net  *internet
	auth names.Authority
	// web answers instead of the folder with proofs, refuse instead of the authority.
	web    atomic.Pointer[http.HandlerFunc]
	refuse atomic.Pointer[http.HandlerFunc]
	key    string
	shown  atomic.Int32 // proofs that were fetched
	orders atomic.Int32
}

func newLab(t *testing.T, own bool) *lab {
	t.Helper()
	bin := os.Getenv("NOVA_PEBBLE")
	if bin == "" {
		bin = "/tmp/nv-pebble/pebble"
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skip("pebble is not built")
	}
	p, n, _, _ := world(t)
	l := &lab{Part: p, t: t, net: n}
	p.dev = true
	p.around = func() ([]netip.Addr, []netip.Prefix) { return ips("127.0.0.1"), nil }
	p.system = func(ctx context.Context, name string) ([]netip.Addr, error) { // an authority with its own root has names of the own network
		w := p.dns.walk()
		f := w.find(ctx, name, w.zones(ctx, 0))
		return append(f.v4, f.v6...), f.err
	}
	p.inner = func(bool) netip.Addr { return netip.Addr{} }
	zone := []rr{{shop, "A", 300, "127.0.0.1"}, {"www.example.com", "A", 300, "127.0.0.1"}}
	n.at["45.0.2.1"].set("example.com", zone...)
	n.at["45.0.2.2"].set("example.com", zone...)
	d := n.add("45.0.8.9", &server{open: true, zones: map[string][]rr{"": zone}}) // what the authority asks
	files := http.FileServer(http.Dir(p.proofs.root))
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := l.web.Load(); h != nil {
			(*h)(w, r)
			return
		}
		l.shown.Add(1)
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(web.Close)
	_, p.webPort, _ = net.SplitHostPort(web.Listener.Addr().String())

	ca := newSigner()
	pair, cert, key := ca.leaf(time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "127.0.0.1")
	dir := t.TempDir()
	write := func(name, s string) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	port := freePort(t)
	c := map[string]any{"listenAddress": fmt.Sprintf("127.0.0.1:%d", port), "certificate": write("cert.pem", cert), "privateKey": write("key.pem", key),
		"httpPort": must(strconv.Atoi(p.webPort)), "tlsPort": 15999, "externalAccountBindingRequired": own, "retryAfter": map[string]int{"authz": 1, "order": 1},
		"profiles": map[string]any{"default": map[string]any{"description": "x", "validityPeriod": 7776000}, shortLived: map[string]any{"description": "x", "validityPeriod": 576000}}}
	if own {
		c["externalAccountMACKeys"] = map[string]string{"kid-1": macKey}
	}
	cmd := exec.Command(bin, "-config", write("c.json", string(must(json.Marshal(map[string]any{"pebble": c})))), "-dnsserver", "127.0.0.1:"+d.port)
	cmd.Env = append(os.Environ(), "PEBBLE_VA_NOSLEEP=1", "PEBBLE_WFE_NONCEREJECT=25", "PEBBLE_AUTHZREUSE=0")
	if testing.Verbose() && os.Getenv("NOVA_PEBBLE_LOG") != "" {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	at := must(url.Parse(fmt.Sprintf("https://127.0.0.1:%d", port)))
	for range 100 {
		if x, err := net.Dial("tcp", at.Host); err == nil {
			x.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// A door in front of the authority, which can answer in its place.
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(at); r.Out.Host = r.In.Host }, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	door := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/order-plz") {
			l.orders.Add(1)
		}
		if h := l.refuse.Load(); h != nil {
			(*h)(w, r)
			if w.Header().Get("Handled") != "" {
				return
			}
		}
		forward.ServeHTTP(w, r)
	}))
	door.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	door.StartTLS()
	t.Cleanup(door.Close)
	l.auth = names.Authority{Directory: door.URL + "/dir", Root: ca.pem}
	in := names.AccountIn{Authority: l.auth, Contact: "owner@example.com"}
	if own {
		in.KeyID, in.KeyMAC = "kid-1", macKey
	}
	a, err := p.account(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if a.Account == "" || !strings.HasPrefix(a.Terms, "data:") && !strings.HasPrefix(a.Terms, "http") {
		t.Fatalf("%+v", a)
	}
	l.key = a.Key
	return l
}

func request(l ...string) []byte {
	k := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	q := &x509.CertificateRequest{}
	for _, n := range l {
		if a := net.ParseIP(n); a != nil {
			q.IPAddresses = append(q.IPAddresses, a)
		} else {
			q.DNSNames = append(q.DNSNames, n)
		}
	}
	return must(x509.CreateCertificateRequest(rand.Reader, q, k))
}

// get orders as Core does.
func (l *lab) get(in names.OrderIn) (steps []string, chain string, f *fault.Fault) {
	l.t.Helper()
	in.Authority, in.Key = l.auth, l.key
	if in.Names == nil {
		in.Names = []string{shop}
	}
	if in.Expect == nil {
		in.Expect = []string{"127.0.0.1"}
	}
	in.Request = request(in.Names...)
	err := l.order(l.t.Context(), in, func(s names.OrderStep) error {
		steps = append(steps, strings.TrimSpace(s.Step+" "+s.Name))
		chain = s.Chain
		if s.Step == "done" && s.Rehearsed != in.Rehearse {
			l.t.Error("rehearsed:", s.Rehearsed)
		}
		return nil
	})
	if left, _ := os.ReadDir(filepath.Join(l.proofs.root, entrance.ProofPath)); len(left) > 0 {
		l.t.Error("proofs are left:", left)
	}
	if err != nil {
		f = fault.From(err)
	}
	return steps, chain, f
}

func (l *lab) answers(match, kind string, status int, detail string, head ...string) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, match) {
			return
		}
		w.Header().Set("Handled", "1")
		for i := 0; i < len(head); i += 2 {
			w.Header().Set(head[i], head[i+1])
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "urn:ietf:params:acme:error:" + kind, "detail": detail, "status": status})
	})
	l.refuse.Store(&h)
}

func TestDOM03_T01_T06_CertificateAndRenewal(t *testing.T) {
	l := newLab(t, false)
	steps, chain, f := l.get(names.OrderIn{Names: []string{shop, "www.example.com"}})
	if f != nil {
		t.Fatal(f)
	}
	if steps[0] != "ready" || !slices.Contains(steps, "proof "+shop) || !slices.Contains(steps, "proven www.example.com") || steps[len(steps)-2] != "issuing" || steps[len(steps)-1] != "done" {
		t.Error(steps)
	}
	leaf := must(leafOf(chain))
	if leaf.VerifyHostname(shop) != nil || leaf.VerifyHostname("www.example.com") != nil || strings.Count(chain, "BEGIN CERTIFICATE") < 2 {
		t.Error(chain)
	}

	// When to renew, and the renewal that names its predecessor.
	a, err := l.advice(t.Context(), names.AdviceIn{Authority: l.auth, Leaf: chain})
	if err != nil || !a.Known || a.Start >= a.End || a.Again <= time.Now().UTC().Format(time.RFC3339) {
		t.Errorf("%+v %v", a, err)
	}
	n := l.orders.Load()
	if _, chain2, f := l.get(names.OrderIn{Names: []string{shop, "www.example.com"}, Replaces: chain}); f != nil || chain2 == chain || chain2 == "" {
		t.Fatal(f)
	}
	if k := l.orders.Load() - n; k > 4 { // capitals of badNonce are repeated
		t.Error("orders:", k)
	}
	// Named twice is refused by the authority; then it is an ordinary order.
	if _, c, f := l.get(names.OrderIn{Names: []string{shop, "www.example.com"}, Replaces: chain}); f != nil || c == "" {
		t.Fatal(f)
	}
	// A certificate of somebody else.
	_, foreign, _ := newSigner().leaf(time.Now(), time.Now().Add(time.Hour), shop)
	if a, err = l.advice(t.Context(), names.AdviceIn{Authority: l.auth, Leaf: foreign}); err != nil || a.Known || a.Again == "" {
		t.Errorf("%+v %v", a, err)
	}
}

func TestDOM03_RehearsalAndContact(t *testing.T) {
	l := newLab(t, true)
	n := l.shown.Load()
	steps, chain, f := l.get(names.OrderIn{Rehearse: true})
	if f != nil || chain != "" || steps[len(steps)-1] != "done" || slices.Contains(steps, "issuing") || l.shown.Load() < n+2 {
		t.Fatal(steps, f)
	}
	a, err := l.account(t.Context(), names.AccountIn{Authority: l.auth, Key: l.key, Contact: "new@example.com"})
	if err != nil || a.Key != l.key || a.Account == "" {
		t.Fatal(a, err)
	}
	_, err = l.account(t.Context(), names.AccountIn{Authority: l.auth, Contact: "new@example.com"})
	if f := fault.From(err); f.Code != names.FaultRefused || f.Data["type"] != "externalAccountRequired" {
		t.Error(err)
	}
	_, err = l.account(t.Context(), names.AccountIn{Authority: l.auth, KeyID: "kid-1", KeyMAC: "AAAA"})
	if f := fault.From(err); f.Code != names.FaultRefused {
		t.Error(err)
	}
	_, other, _ := newKey()
	_, err = l.account(t.Context(), names.AccountIn{Authority: l.auth, Key: other})
	if f := fault.From(err); f.Data["type"] != "accountDoesNotExist" {
		t.Error(err)
	}
}

// TestDOM03_T02: failures that can be seen from here never reach the authority.
func TestDOM03_T02_SeenBeforeTheAuthorityIsAsked(t *testing.T) {
	l := newLab(t, false)
	check := func(cause string, in names.OrderIn) *fault.Fault {
		t.Helper()
		n := l.orders.Load()
		_, _, f := l.get(in)
		if f == nil || f.Code != names.FaultProof || f.Data["cause"] != cause || f.Data["name"] != shop {
			t.Fatalf("%s: %+v", cause, f)
		}
		if l.orders.Load() != n {
			t.Error(cause, "has cost an order")
		}
		return f
	}
	page := func(h http.HandlerFunc) { l.web.Store(&h) }
	page(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	if f := check(wrong, names.OrderIn{}); f.Data["said"] != "HTTP 404" {
		t.Error(f.Data)
	}
	page(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
	check(wrong, names.OrderIn{})
	page(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example/", http.StatusMovedPermanently)
	})
	check(redirect, names.OrderIn{})
	page(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Path, http.StatusFound) })
	check(redirect, names.OrderIn{})
	l.web.Store(nil)
	if f := check(elsewhere, names.OrderIn{Expect: []string{"45.0.9.9"}}); !slices.Equal(f.Data["leads"].([]string), []string{"127.0.0.1"}) {
		t.Error(f.Data)
	}
	port := l.webPort
	l.webPort = "9"
	check(closed, names.OrderIn{})
	l.webPort = port
	for _, s := range []string{"45.0.2.1", "45.0.2.2"} { // T03 of DOM-01: a forgotten record of version 6
		l.net.at[s].set("example.com", rr{shop, "A", 1, "127.0.0.1"}, rr{shop, "AAAA", 1, "::1"})
	}
	check(elsewhere, names.OrderIn{})
	for _, s := range []string{"45.0.2.1", "45.0.2.2"} {
		l.net.at[s].set("example.com")
	}
	check(noName, names.OrderIn{})
}

func TestDOM03_T02_T03_T04_WhatTheAuthoritySays(t *testing.T) {
	l := newLab(t, false)
	// Seen well from here, but not by the authority.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.UserAgent(), "NOVA") {
			http.FileServer(http.Dir(l.proofs.root)).ServeHTTP(w, r)
			return
		}
		_, _ = w.Write([]byte("wrong"))
	})
	l.web.Store(&h)
	if _, _, f := l.get(names.OrderIn{}); f == nil || f.Code != names.FaultProof || f.Data["cause"] != wrong || f.Data["name"] != shop || f.Data["said"] == "" {
		t.Errorf("%+v", f)
	}
	l.web.Store(nil)

	again := func(f *fault.Fault) time.Duration {
		return time.Until(must(time.Parse(time.RFC3339, f.Data["again"].(string)))).Round(time.Minute)
	}
	l.answers("/order-plz", "rateLimited", 429, "too many certificates", "Retry-After", "7200")
	if _, _, f := l.get(names.OrderIn{}); f == nil || f.Code != names.FaultLimit || again(f) != 2*time.Hour {
		t.Errorf("%+v", f)
	}
	at := time.Now().Add(50 * time.Hour).UTC().Format("2006-01-02 15:04:05")
	l.answers("/order-plz", "rateLimited", 429, "too many certificates (5) already issued, retry after "+at+" UTC: see https://example.com")
	if _, _, f := l.get(names.OrderIn{}); f == nil || again(f) != 50*time.Hour {
		t.Errorf("%+v", f)
	}
	l.answers("/order-plz", "rateLimited", 429, "x", "Retry-After", "99999999999")
	if _, _, f := l.get(names.OrderIn{}); f == nil || again(f) != againMost {
		t.Errorf("%+v", f)
	}
	l.answers("/finalize-order", "caa", 403, "CAA record for shop.example.com prevents issuance")
	if _, _, f := l.get(names.OrderIn{}); f == nil || f.Code != names.FaultForbids || !strings.Contains(fmt.Sprint(f.Data["said"]), "CAA") {
		t.Errorf("%+v", f)
	}
	l.answers("/order-plz", "rejectedIdentifier", 400, "policy")
	if _, _, f := l.get(names.OrderIn{}); f == nil || f.Code != names.FaultRefused || f.Data["type"] != "rejectedIdentifier" {
		t.Errorf("%+v", f)
	}
	l.answers("/order-plz", "serverInternal", 503, "maintenance", "Retry-After", "60")
	if _, _, f := l.get(names.OrderIn{}); f == nil || f.Code != names.FaultAway {
		t.Errorf("%+v", f)
	}
}

func TestDOM03_T04_RecordsForbidTheAuthority(t *testing.T) {
	p, n, _, _ := world(t)
	p.dev = true
	set := func(v string) {
		for _, s := range []string{"45.0.2.1", "45.0.2.2"} {
			n.at[s].set("example.com", rr{shop, "A", 1, "127.0.0.1"}, rr{"example.com", "CAA", 1, v})
		}
	}
	try := func() error {
		return p.leadsHere(t.Context(), shop, wanted{names: []string{shop}, expect: ips("127.0.0.1")}, []string{"letsencrypt.org"}, false, "/x", "y")
	}
	p.webPort = "9"
	set("issue other.example")
	f := fault.From(try())
	if f.Code != names.FaultForbids || f.Data["records"].([]names.CAA)[0].Name != "example.com" {
		t.Fatalf("%+v", f)
	}
	set("issue ;")
	if f = fault.From(try()); f.Code != names.FaultForbids {
		t.Fatalf("%+v", f)
	}
	set("issue LetsEncrypt.org ; accounturi=x")
	if f = fault.From(try()); f.Code != names.FaultProof || f.Data["cause"] != closed {
		t.Fatalf("%+v", f)
	}
}

func TestDOM03_T07_UnfittingValuesAndAddresses(t *testing.T) {
	p, _, _, _ := world(t)
	for _, d := range []string{"http://example.com/dir", "", "https://", "https://u:p@example.com/", "ftp://x/"} {
		if _, err := p.advice(t.Context(), names.AdviceIn{Authority: names.Authority{Directory: d}, Leaf: newSigner().pem}); fault.From(err).Code != "INVALID" {
			t.Error(d, err)
		}
	}
	for _, d := range []string{"https://127.0.0.1:1/", "https://[::1]:1/", "https://169.254.169.254/latest", "https://localhost:1/", "https://0.0.0.0/"} {
		if _, err := p.account(t.Context(), names.AccountIn{Authority: names.Authority{Directory: d}}); fault.From(err).Code != "INVALID" {
			t.Error(d, err)
		}
	}
	_, key, _ := newKey()
	good := names.OrderIn{Authority: names.Authority{Directory: "https://127.0.0.1:1/"}, Key: key, Names: []string{shop}, Request: request(shop)}
	for i, f := range []func(*names.OrderIn){
		func(o *names.OrderIn) { o.Names = nil }, func(o *names.OrderIn) { o.Names = []string{"*.example.com"} }, func(o *names.OrderIn) { o.Names = []string{"www.example.com"} },
		func(o *names.OrderIn) { o.Request = []byte("x") }, func(o *names.OrderIn) { o.Key = "x" }, func(o *names.OrderIn) { o.Expect = []string{"x"} }, func(o *names.OrderIn) { o.Replaces = "x" },
	} {
		o := good
		f(&o)
		if _, err := readOrder(o); err == nil {
			t.Error(i)
		}
	}
	if _, err := readOrder(good); err != nil {
		t.Error(err)
	}
	for _, c := range []string{"x", "a@b.c, d@e.f", "A <a@b.c>", "a@b.c?x"} {
		if _, err := contacts(c); err == nil {
			t.Error(c)
		}
	}
}

func TestDOM03_ProofsNeverLeaveTheirFolder(t *testing.T) {
	root := t.TempDir()
	p := proofs{root}
	for _, s := range []string{"", "../../../etc/passwd1", "aaaaaaaaaaaaaaaa/b", "short", "aaaaaaaaaaaaaaaa.html", strings.Repeat("a", 300)} {
		if _, err := p.put(s, "x"); err == nil {
			t.Error(s)
		}
	}
	remove, err := p.put("aaaaaaaaaaaaaaaaaaaaaa", "text")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, entrance.ProofPath)
	f := filepath.Join(dir, "aaaaaaaaaaaaaaaaaaaaaa")
	if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o644 {
		t.Error(st, err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
		t.Error(st.Mode())
	}
	remove()
	if _, err := os.Stat(f); err == nil {
		t.Error("still there")
	}
	_, _ = p.put("bbbbbbbbbbbbbbbbbbbbbb", "left by a crash")
	if err := p.sweep(); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.ReadDir(dir); len(l) != 0 {
		t.Error(l)
	}
	// A link in place of the folder does not lead out.
	out := t.TempDir()
	_ = os.RemoveAll(filepath.Join(root, ".well-known"))
	_ = os.Symlink(out, filepath.Join(root, ".well-known"))
	if _, err := p.put("cccccccccccccccccccccc", "x"); err == nil {
		t.Error("followed a link")
	}
}

// A bare address gets a certificate of some days, and only a public one may
// be asked for outside of tests.
func TestINS09_T01_BareAddress(t *testing.T) {
	l := newLab(t, false)
	_, chain, f := l.get(names.OrderIn{Names: []string{"127.0.0.1"}})
	if f != nil {
		t.Fatal(f)
	}
	leaf := must(leafOf(chain))
	if life := leaf.NotAfter.Sub(leaf.NotBefore); leaf.VerifyHostname("127.0.0.1") != nil || life > 8*24*time.Hour {
		t.Errorf("%v %v %v", leaf.IPAddresses, leaf.DNSNames, life)
	}
	l.dev = false
	if _, _, f := l.get(names.OrderIn{Names: []string{"127.0.0.1"}}); f == nil || f.Code != "INVALID" {
		t.Error(f)
	}
	for _, n := range []string{"10.0.0.1", "192.168.1.1", "169.254.169.254", "fe80::1", "::ffff:8.8.8.8", "2001:DB8::1"} {
		if _, err := readOrder(names.OrderIn{Names: []string{n}, Request: request(n), Key: l.key}); err == nil {
			t.Error(n)
		}
	}
}
