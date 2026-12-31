package carry

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/vault"
)

func random(n int) []byte { b := make([]byte, n); _, _ = rand.Read(b); return b }

func code(t *testing.T, err error, want string) *fault.Fault {
	t.Helper()
	var f *fault.Fault
	if !errors.As(err, &f) || f.Code != want {
		t.Fatalf("%v, expected %s", err, want)
	}
	for _, s := range []string{secretKey, "password-1", "Signature="} {
		if strings.Contains(err.Error()+fmt.Sprint(f.Data), s) {
			t.Fatalf("the error tells access data: %v", err)
		}
	}
	return f
}

// quick is a line for targets on this machine that does not wait long.
func quick(roots *x509.CertPool) *line {
	l := newLine(roots)
	l.anywhere, l.pause, l.stall = true, time.Millisecond, 2*time.Second
	return l
}

// serve puts the operations behind a real socket, the way Core reaches them.
func serve(t *testing.T, a *carrier) Open {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nc")
	if err != nil {
		t.Fatal(err)
	}
	s := sender.New()
	s.More = a.handlers()
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = sender.Serve(ctx, l, s, uint32(os.Getuid()), slog.New(slog.DiscardHandler), true)
	}()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return through(rpc.Unix(filepath.Join(dir, "s")))
}

func names(t *testing.T, s vault.Store, prefix string) []string {
	t.Helper()
	out := []string{}
	if err := s.List(t.Context(), prefix, func(o vault.Object) error {
		if o.At.IsZero() {
			t.Errorf("%s has no time", o.Name)
		}
		out = append(out, o.Name+"="+strconv.FormatInt(o.Size, 10))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// behave is what every kind of target has to do.
func behave(t *testing.T, s vault.Store) {
	t.Helper()
	ctx := t.Context()
	big := random(3 << 20)
	for name, b := range map[string][]byte{"data/ab/cd.1": big, "data/ac/x": []byte("hello"), "data/empty": {}, "index/1": []byte("i")} {
		if err := s.Put(ctx, name, b); err != nil {
			t.Fatal(name, err)
		}
	}
	if err := s.Put(ctx, "data/ac/x", []byte("hello")); err != nil {
		t.Fatal("the same again:", err)
	}
	for _, c := range []struct {
		name   string
		off, n int64
		want   []byte
	}{{"data/ab/cd.1", 0, -1, big}, {"data/ab/cd.1", 1 << 20, 70_000, big[1<<20 : 1<<20+70_000]}, {"data/ab/cd.1", 3<<20 - 5, -1, big[3<<20-5:]},
		{"data/ac/x", 1, 100, []byte("ello")}, {"data/ac/x", 5, 3, nil}, {"data/ac/x", 9, -1, nil}, {"data/ac/x", 0, 0, nil}, {"data/empty", 0, -1, nil}} {
		got, err := s.Get(ctx, c.name, c.off, c.n)
		if err != nil || !bytes.Equal(got, c.want) {
			t.Fatalf("%s %d %d: %d bytes, %v", c.name, c.off, c.n, len(got), err)
		}
	}
	for prefix, want := range map[string]string{"": "[data/ab/cd.1=3145728 data/ac/x=5 data/empty=0 index/1=1]", "data/a": "[data/ab/cd.1=3145728 data/ac/x=5]",
		"data/ac/": "[data/ac/x=5]", "index/1": "[index/1=1]", "nothing/": "[]"} {
		if got := fmt.Sprint(names(t, s, prefix)); got != want {
			t.Errorf("%q: %s", prefix, got)
		}
	}
	for range 2 { // what is gone already is fine
		if err := s.Delete(ctx, "data/ac/x"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"data/ac/x", "never/was"} {
		if _, err := s.Get(ctx, n, 0, -1); !errors.Is(err, vault.ErrAbsent) {
			t.Fatal(n, err)
		}
	}
	stop := errors.New("enough")
	if err := s.List(ctx, "", func(vault.Object) error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	for _, n := range []string{"", "/a", "a/", "a//b", "../a", "a/../b", "a/./b", "A", "a b", "a\x00", ".nova-part-1", "a/.nova-target", "ä", "look-1", strings.Repeat("a/", 300) + "a"} {
		code(t, s.Put(ctx, n, nil), "BKP-OBJECT")
		_, err := s.Get(ctx, n, 0, -1)
		code(t, err, "BKP-OBJECT")
		code(t, s.Delete(ctx, n), "BKP-OBJECT")
	}
	code(t, s.List(ctx, "../", nil), "BKP-OBJECT")
	code(t, s.Put(ctx, "a", make([]byte, vault.ObjectMax+1)), "BKP-TOO-LARGE")
	var wg sync.WaitGroup
	for i := range 12 { // more than there are places
		wg.Go(func() {
			n, b := fmt.Sprintf("many/%d", i), random(200_000)
			if err := s.Put(ctx, n, b); err != nil {
				t.Error(err)
			} else if got, err := s.Get(ctx, n, 0, -1); err != nil || !bytes.Equal(got, b) {
				t.Error(n, len(got), err)
			}
		})
	}
	wg.Wait()
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Put(gone, "a", nil); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

const (
	accessKey = "AKIDEXAMPLE"
	secretKey = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
)

// cloud is an object storage that checks every signature.
type cloud struct {
	t      *testing.T
	region string
	mu     sync.Mutex
	m      map[string][]byte
	// before may answer instead; it returns true if it did.
	before func(w http.ResponseWriter, r *http.Request) bool
	calls  int
	lock   bool // versions and a lock: nothing is deleted for good
	plain  bool // knows no parts of objects
}

// held runs fn while no request is answered.
func (c *cloud) held(fn func()) { c.mu.Lock(); defer c.mu.Unlock(); fn() }

func say(w http.ResponseWriter, status int, code, more string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<?xml version=\"1.0\"?><Error><Code>%s</Code><Message>%s</Message>%s</Error>", code, secretKey, more)
}

func (c *cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.calls++
	before := c.before
	c.mu.Unlock()
	auth := r.Header.Get("Authorization")
	_, rest, _ := strings.Cut(auth, "Credential="+accessKey+"/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		say(w, 403, "InvalidAccessKeyId", "")
		return
	}
	if parts[1] != c.region {
		say(w, 400, "AuthorizationHeaderMalformed", "<Region>"+c.region+"</Region>")
		return
	}
	// Only what was named may count, so a header added on the way is no fault.
	_, signed, _ := strings.Cut(auth, "SignedHeaders=")
	signed, sig, _ := strings.Cut(signed, ",Signature=")
	own := r.Clone(r.Context())
	own.Header = http.Header{}
	for _, h := range strings.Split(signed, ";") {
		if h != "host" {
			own.Header[http.CanonicalHeaderKey(h)] = r.Header.Values(h)
		}
	}
	own.URL.RawPath, own.URL.RawQuery = escape(r.URL.Path, true), r.URL.RawQuery
	if names, want := signature(own, r.Header.Get("X-Amz-Content-Sha256"), access{accessKey, secretKey, c.region}, r.Header.Get("X-Amz-Date")); want != sig || names != signed {
		say(w, 403, "SignatureDoesNotMatch", "<StringToSign>"+secretKey+"</StringToSign>")
		return
	}
	if before != nil && before(w, r) {
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/copies-1")
	if !ok {
		say(w, 404, "NoSuchBucket", "")
		return
	}
	key = strings.TrimPrefix(key, "/")
	q := r.URL.Query()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	if hashOf(body) != r.Header.Get("X-Amz-Content-Sha256") {
		say(w, 400, "XAmzContentSHA256Mismatch", "")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case r.Method == "PUT":
		if s := md5.Sum(body); r.Header.Get("Content-Md5") != base64.StdEncoding.EncodeToString(s[:]) {
			say(w, 400, "BadDigest", "")
			return
		}
		c.m[key] = body
		if c.lock {
			w.Header().Set("X-Amz-Version-Id", "v1/+ =")
		}
	case r.Method == "DELETE":
		if c.lock {
			if q.Get("versionId") != "v1/+ =" {
				c.t.Errorf("version %q", q.Get("versionId"))
			}
			say(w, 403, "AccessDenied", "")
			return
		}
		delete(c.m, key)
		w.WriteHeader(204)
	case q.Has("object-lock"):
		if c.lock {
			fmt.Fprint(w, `<ObjectLockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>`)
		} else {
			say(w, 404, "ObjectLockConfigurationNotFoundError", "")
		}
	case key == "":
		c.list(w, q)
	default:
		b, ok := c.m[key]
		if !ok {
			say(w, 404, "NoSuchKey", "")
			return
		}
		if c.plain {
			_, _ = w.Write(b)
			return
		}
		http.ServeContent(w, r, "", time.Now(), bytes.NewReader(b))
	}
}

// list gives two names at a time.
func (c *cloud) list(w io.Writer, q url.Values) {
	type item struct {
		Key          string
		Size         int
		LastModified string
	}
	type result struct {
		XMLName               xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
		EncodingType          string
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []item
	}
	var keys []string
	for k := range c.m {
		if strings.HasPrefix(k, q.Get("prefix")) && k > q.Get("continuation-token") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	res := result{EncodingType: "url"}
	for i, k := range keys {
		if i == 2 {
			res.IsTruncated, res.NextContinuationToken = true, keys[i-1]
			break
		}
		res.Contents = append(res.Contents, item{url.QueryEscape(k), len(c.m[k]), "2026-12-30T10:00:00.000Z"})
	}
	_ = xml.NewEncoder(w).Encode(res)
}

func storage(t *testing.T) (*cloud, Open, Place) {
	t.Helper()
	c := &cloud{t: t, region: "eu-test-1", m: map[string][]byte{}}
	srv := httptest.NewUnstartedServer(c)
	srv.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return c, serve(t, newCarrier(quick(roots).site)), Place{Kind: S3, Endpoint: srv.URL, Bucket: "copies-1", AccessKey: accessKey, SecretKey: secretKey, Prefix: "my server/a+b"}
}

// The examples of the documentation of Amazon S3 for Signature Version 4.
func TestBKP02_SignatureVectors(t *testing.T) {
	a := access{"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1"}
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		method, path, query, body string
		header                    map[string]string
		want                      string
	}{
		{"GET", "/test.txt", "", "", map[string]string{"Range": "bytes=0-9"}, "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT", "/test$file.text", "", "Welcome to Amazon S3.", map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "x-amz-storage-class": "REDUCED_REDUNDANCY"}, "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET", "/", query("lifecycle", ""), "", nil, "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"GET", "/", query("max-keys", "2", "prefix", "J"), "", nil, "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		r := &http.Request{Method: c.method, URL: &url.URL{Scheme: "https", Host: "examplebucket.s3.amazonaws.com", Path: c.path, RawPath: escape(c.path, true), RawQuery: c.query}, Header: http.Header{}}
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		sign(r, hashOf([]byte(c.body)), a, at)
		if _, got, _ := strings.Cut(r.Header.Get("Authorization"), "Signature="); got != c.want {
			t.Errorf("%s %s: %s", c.method, c.path, got)
		}
	}
}

func TestBKP02_Addresses(t *testing.T) {
	for _, c := range []struct{ endpoint, bucket, region, host, path string }{
		{"https://s3.amazonaws.com", "abc", "us-east-1", "abc.s3.amazonaws.com", "/k"},
		{"https://s3.eu-central-1.amazonaws.com", "a.b", "eu-central-1", "s3.eu-central-1.amazonaws.com", "/a.b/k"},
		{"https://abc.s3.eu-west-3.amazonaws.com/", "abc", "eu-west-3", "abc.s3.eu-west-3.amazonaws.com", "/k"},
		{"https://s3.us-west-004.backblazeb2.com:443", "abc", "us-west-004", "s3.us-west-004.backblazeb2.com", "/abc/k"},
		{"https://fsn1.your-objectstorage.com", "abc", "fsn1", "fsn1.your-objectstorage.com", "/abc/k"},
		{"https://s3.fr-par.scw.cloud", "abc", "fr-par", "s3.fr-par.scw.cloud", "/abc/k"},
		{"https://x.r2.cloudflarestorage.com", "abc", "auto", "x.r2.cloudflarestorage.com", "/abc/k"},
		{"https://backup.nas.example.org:9000/s3", "backup", "us-east-1", "backup.nas.example.org:9000", "/s3/backup/k"},
	} {
		s, err := newS3(newLine(nil), Place{Endpoint: c.endpoint, Bucket: c.bucket, AccessKey: "a", SecretKey: "b"})
		if err != nil {
			t.Fatal(c.endpoint, err)
		}
		if host, path := s.address("k"); host != c.host || path != c.path || s.region != c.region {
			t.Errorf("%s: %s %s %s", c.endpoint, host, path, s.region)
		}
	}
	s, _ := newS3(newLine(nil), Place{Endpoint: "https://s3.amazonaws.com", Bucket: "abc", AccessKey: "a", SecretKey: "b"})
	s.move("eu-north-1")
	if h, _ := s.address(""); h != "abc.s3.eu-north-1.amazonaws.com" {
		t.Error(h)
	}
	for _, p := range []Place{{Endpoint: "http://a.b"}, {Endpoint: "https://a:b@c.d"}, {Bucket: "../x"}, {Bucket: "a?b"}, {Region: "a/b"}, {Prefix: "../x"}, {Prefix: "/x"}, {Prefix: "a//b"}, {AccessKey: "a\nb"}} {
		q := Place{Endpoint: "https://a.b", Bucket: "abc", AccessKey: "a", SecretKey: "b"}
		if p.Endpoint != "" {
			q.Endpoint = p.Endpoint
		}
		if p.Bucket != "" {
			q.Bucket = p.Bucket
		}
		if p.AccessKey != "" {
			q.AccessKey = p.AccessKey
		}
		q.Region, q.Prefix = p.Region, p.Prefix
		if _, err := newS3(newLine(nil), q); fault.From(err).Code != "INVALID" {
			t.Errorf("%+v: %v", p, err)
		}
	}
}

func TestBKP02_ObjectStorage(t *testing.T) {
	c, open, p := storage(t)
	behave(t, New(open, p))
	c.held(func() { c.m["my server/a+b/Foreign Name"] = nil })
	if got := names(t, New(open, p), "index"); fmt.Sprint(got) != "[index/1=1]" {
		t.Error(got)
	}
	if got := names(t, New(open, p), ""); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "Foreign") }) {
		t.Error(got)
	}
	var whole []byte
	c.held(func() { c.plain, whole = true, c.m["my server/a+b/data/ab/cd.1"] })
	if b, err := New(open, p).Get(t.Context(), "index/1", 0, -1); err != nil || string(b) != "i" {
		t.Error(string(b), err)
	}
	if b, err := New(open, p).Get(t.Context(), "data/ab/cd.1", 100, 50); err != nil || !bytes.Equal(b, whole[100:150]) {
		t.Error(len(b), err)
	}
}

func TestBKP02_LookAtObjectStorage(t *testing.T) {
	c, open, p := storage(t)
	l, err := Visit(t.Context(), open, p)
	if err != nil || !l.Deletes || l.Lock != "off" || l.Up <= 0 || l.Down <= 0 || l.Region != "eu-test-1" || l.Free != -1 || !strings.HasPrefix(l.Address, "127.0.0.1:") {
		t.Fatalf("%+v %v", l, err)
	}
	c.held(func() {
		if len(c.m) != 0 {
			t.Error("something is left:", len(c.m))
		}
		c.lock = true
	})
	l, err = Visit(t.Context(), open, p)
	if err != nil || l.Deletes || l.Lock != "on" {
		t.Fatalf("%+v %v", l, err)
	}
	if got := names(t, New(open, p), ""); len(got) != 0 {
		t.Error("a list shows the test:", got)
	}
}

func TestBKP02_StorageFailures(t *testing.T) {
	c, open, p := storage(t)
	s := New(open, p)
	big := random(500_000)
	if err := s.Put(t.Context(), "big", big); err != nil {
		t.Fatal(err)
	}
	fail := func(n int, how func(w http.ResponseWriter, r *http.Request)) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.calls = 0
		c.before = func(w http.ResponseWriter, r *http.Request) bool {
			c.mu.Lock()
			n--
			now := n >= 0
			c.mu.Unlock()
			if now {
				how(w, r)
			}
			return now
		}
	}
	hang := func(w http.ResponseWriter, sent []byte, length int) {
		conn, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if length > 0 {
			fmt.Fprintf(b, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", length)
			_, _ = b.Write(sent)
			_ = b.Flush()
		}
	}

	fail(2, func(w http.ResponseWriter, _ *http.Request) { say(w, 503, "SlowDown", "") })
	if err := s.Put(t.Context(), "a", []byte("a")); err != nil {
		t.Error(err)
	}
	fail(1, func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "1"); say(w, 429, "", "") })
	start := time.Now()
	if err := s.Put(t.Context(), "a", []byte("a")); err != nil || time.Since(start) < time.Second {
		t.Error(err, time.Since(start))
	}
	fail(1, func(w http.ResponseWriter, _ *http.Request) { hang(w, nil, 0) })
	if err := s.Put(t.Context(), "a", []byte("a")); err != nil {
		t.Error(err)
	}
	// A cut answer goes on where it stopped.
	fail(1, func(w http.ResponseWriter, _ *http.Request) { hang(w, big[:200_000], len(big)) })
	if b, err := s.Get(t.Context(), "big", 0, -1); err != nil || !bytes.Equal(b, big) {
		t.Error(len(b), err)
	}
	fail(99, func(w http.ResponseWriter, _ *http.Request) { hang(w, []byte("x"), 100) })
	_, err := s.Get(t.Context(), "big", 0, -1)
	if f := code(t, err, "BKP-UNREACHABLE"); f.Data["again"] != true {
		t.Error(f.Data)
	}
	fail(99, func(w http.ResponseWriter, _ *http.Request) { say(w, 500, "InternalError", "") })
	code(t, s.Put(t.Context(), "a", nil), "BKP-BUSY")
	c.held(func() {
		if c.calls != tries {
			t.Error(c.calls, "tries")
		}
	})
	fail(99, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		say(w, 503, "", "")
	})
	f := code(t, s.Put(t.Context(), "a", nil), "BKP-BUSY")
	c.held(func() {
		if f.Data["afterMs"] != 3.6e6 || c.calls != 1 {
			t.Error(f.Data, c.calls)
		}
	})
	// Nothing is sent to another host.
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed") }))
	defer other.Close()
	fail(1, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.URL)
		w.WriteHeader(307)
	})
	code(t, s.Put(t.Context(), "a", nil), "BKP-REDIRECT")

	denied := func(w http.ResponseWriter, _ *http.Request) { say(w, 403, "AccessDenied", "") }
	fail(4, denied)
	if err := s.Delete(t.Context(), "big"); !errors.Is(err, vault.ErrKept) {
		t.Error(err)
	}
	code(t, s.Put(t.Context(), "a", nil), "BKP-NO-WRITE")
	_, err = s.Get(t.Context(), "a", 0, -1)
	code(t, err, "BKP-NO-READ")
	code(t, s.List(t.Context(), "", nil), "BKP-NO-READ")
	fail(1, func(w http.ResponseWriter, _ *http.Request) { say(w, 507, "XMinioStorageFull", "") })
	code(t, s.Put(t.Context(), "a", nil), "BKP-FULL")
	fail(1, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>Welcome") })
	code(t, s.List(t.Context(), "", nil), "BKP-LIST")

	q := p
	q.Bucket = "other"
	code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-BUCKET")
	q = p
	q.SecretKey = "wrong"
	code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-LOGIN")
	q.Kind = Folder
	code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-KIND")
}

func TestBKP02_AddressesAreChecked(t *testing.T) {
	_, _, p := storage(t)
	l := newLine(nil) // the real rules, also with the own network
	l.pause = time.Millisecond
	open := serve(t, newCarrier(l.site))
	for _, own := range []bool{false, true} {
		p.OwnNetwork = own
		code(t, New(open, p).Put(t.Context(), "a", nil), "BKP-INSIDE")
		_, err := Visit(t.Context(), open, Place{Kind: SFTP, Host: "127.0.0.1", Port: 1, OwnNetwork: own})
		code(t, err, "BKP-INSIDE")
	}
	l = newLine(nil)
	l.anywhere = true
	open = serve(t, newCarrier(l.site))
	code(t, New(open, p).Put(t.Context(), "a", nil), "BKP-CERTIFICATE")
}

func TestBKP02_StalledAndSlowConnections(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := &live{Conn: a, stall: 100 * time.Millisecond}
	c.touch()
	go func() { // slower in all than the limit, but never still
		for range 5 {
			time.Sleep(50 * time.Millisecond)
			_, _ = b.Write([]byte("x"))
		}
	}()
	n, err := io.Copy(io.Discard, c)
	var e net.Error
	if n != 5 || !errors.As(err, &e) || !e.Timeout() {
		t.Fatal(n, err)
	}
	if fault.From(explain(err)).Code != "BKP-TIMEOUT" {
		t.Error(explain(err))
	}
}

func FuzzList(f *testing.F) {
	f.Add([]byte(`<ListBucketResult><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>x</NextContinuationToken><Contents><Key>a%2Fb</Key><Size>5</Size><LastModified>2026-12-30T10:00:00.000Z</LastModified></Contents></ListBucketResult>`))
	f.Add([]byte(`<!DOCTYPE x [<!ENTITY a "b">]><ListBucketResult><Contents><Key>&a;</Key></Contents></ListBucketResult>`))
	f.Fuzz(func(t *testing.T, b []byte) {
		l, err := parseList(b)
		if err == nil && l.More && l.Next == "" {
			t.Fatal("would never end")
		}
	})
}
