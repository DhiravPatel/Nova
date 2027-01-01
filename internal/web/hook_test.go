package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release/hook"
	"github.com/nova-desktop/nova/internal/rpc"
)

const hookID = "abcdefgh1234"

// hookCore stands in for Core and hands over every wish. It answers with a new
// session or a fault, and neither may reach the host.
func hookCore(t *testing.T) (*httptest.Server, chan core.Wish) {
	dir, err := os.MkdirTemp("/tmp", "nh")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "s")
	l, err := rpc.Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan core.Wish, 1000)
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(_ context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		var w core.Wish
		if err := json.Unmarshal(r.Params, &w); err != nil {
			return nil, err
		}
		if r.Op != core.OpWish {
			t.Error("op", r.Op)
		}
		got <- w
		var in hook.In
		if json.Unmarshal(w.Input, &in) == nil && in.ID == "unknown1" {
			return nil, fault.NotFound()
		}
		return core.Reply{Data: "secret", Session: &core.NewSession{Token: "secret", MaxAge: time.Hour}, Device: "device"}, nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	s := &Server{Core: rpc.Unix(p), Log: slog.New(slog.DiscardHandler), UI: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>nova")}}}
	h := httptest.NewServer(s.Handler())
	t.Cleanup(h.Close)
	return h, got
}

func next(t *testing.T, got chan core.Wish) core.Wish {
	t.Helper()
	select {
	case w := <-got:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("Core was not asked")
		return core.Wish{}
	}
}

func none(t *testing.T, got chan core.Wish) {
	t.Helper()
	select {
	case w := <-got:
		t.Error("Core was asked for", w.Action)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestDEP03_T01_MessageReachesCore(t *testing.T) {
	h, got := hookCore(t)
	body := `{"ref":"refs/heads/main"}`
	res, b := do(t, "POST", h.URL+"/hook/"+hookID, body, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=ab", "Content-Type": "application/json",
		"Cookie": Cookie + "=tok; " + DeviceCookie + "=dev", "Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", "X-Nova-Idem": "x"})
	if res.StatusCode != 204 || b != "" || len(res.Cookies()) != 0 {
		t.Error(res.Status, b, res.Header)
	}
	w := next(t, got)
	var in hook.In
	if err := json.Unmarshal(w.Input, &in); err != nil || in.ID != hookID || string(in.Body) != body || in.Headers != (hook.Headers{Type: "application/json", GitHub: "push", Signature: "sha256=ab"}) {
		t.Errorf("%+v %v", in, err)
	}
	if w.Action != hook.Action || w.Token != "" || w.Meta.Device != "" || w.Idem != "" || w.Confirm.Object != "" || !w.Meta.IP.IsLoopback() {
		t.Errorf("%+v", w)
	}
}

func TestDEP03_T03_AlwaysTheSameAnswer(t *testing.T) {
	h, got := hookCore(t)
	var first string
	for i, id := range []string{hookID, "unknown1", "x", "UPPERCASE", "..%2F..%2Fapi%2Fv1", "a%00bcdefgh"} {
		res, b := do(t, "POST", h.URL+"/hook/"+id, "{", nil)
		res.Header.Del("Date")
		s, _ := json.Marshal(res.Header)
		all := res.Status + b + string(s)
		if first == "" {
			first = all
		}
		if res.StatusCode != 204 || all != first {
			t.Errorf("%s: %s\n%s", id, all, first)
		}
		if i < 2 {
			next(t, got)
		} else {
			none(t, got)
		}
	}
	// Also when Core does not answer at all.
	s := &Server{Core: rpc.Unix("/tmp/nova-none/s"), Log: slog.New(slog.DiscardHandler), UI: fstest.MapFS{}}
	dead := httptest.NewServer(s.Handler())
	defer dead.Close()
	if res, _ := do(t, "POST", dead.URL+"/hook/"+hookID, "{}", nil); res.StatusCode != 204 {
		t.Error(res.Status)
	}
}

func TestDEP03_MessageCannotReachOtherActions(t *testing.T) {
	h, got := hookCore(t)
	// Neither the path nor the body nor the query choose an action.
	do(t, "POST", h.URL+"/hook/iamconfirm1?action=iam.confirm&input={}", `{"action":"iam.confirm","input":{},"token":"x"}`, map[string]string{"X-Nova": "1"})
	if w := next(t, got); w.Action != hook.Action {
		t.Error(w.Action)
	}
	for _, p := range []string{"/hook/", "/hook", "/hook/" + hookID + "/api", "/hook/" + hookID + "/"} {
		if res, _ := do(t, "POST", h.URL+p, "{}", nil); res.StatusCode == 204 {
			t.Error(p, res.Status)
		}
	}
	// Going up leads to the usual rules.
	c, err := net.Dial("tcp", strings.TrimPrefix(h.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "POST /hook/../api/v1/wish/sign-in HTTP/1.1\r\nHost: localhost\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
	b, _ := io.ReadAll(c)
	if s := string(b); strings.HasPrefix(s, "HTTP/1.1 2") {
		t.Error(s)
	}
	for _, m := range []string{"PUT", "DELETE", "PATCH", "OPTIONS"} {
		if res, _ := do(t, m, h.URL+"/hook/"+hookID, "{}", nil); res.StatusCode != 405 {
			t.Error(m, res.Status)
		}
	}
	none(t, got)
	if res, b := do(t, "GET", h.URL+"/hook/"+hookID, "", nil); res.StatusCode != 200 || !strings.Contains(b, "nova") {
		t.Error("a page of the desktop is no longer one:", res.Status)
	}
	if res, _ := do(t, "POST", h.URL+"/hook/"+hookID, "{}", map[string]string{"Host": "evil.example"}); res.StatusCode != 421 {
		t.Error("another name:", res.Status)
	}
}

func TestDEP03_MessageLimits(t *testing.T) {
	h, got := hookCore(t)
	if res, _ := do(t, "POST", h.URL+"/hook/"+hookID, strings.Repeat("x", hook.MaxBody), nil); res.StatusCode != 204 {
		t.Error(res.Status)
	}
	next(t, got)
	if res, b := do(t, "POST", h.URL+"/hook/"+hookID, strings.Repeat("x", hook.MaxBody+1), nil); res.StatusCode != 413 || b != "" {
		t.Error(res.Status, b)
	}
	// Without a length before.
	r, _ := http.NewRequest("POST", h.URL+"/hook/"+hookID, io.MultiReader(strings.NewReader(strings.Repeat("x", hook.MaxBody)), strings.NewReader("x")))
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Error(res.Status)
	}
	none(t, got)
	n := 0
	for ; n < 100; n++ {
		if res, _ := do(t, "POST", h.URL+"/hook/"+hookID, "{}", nil); res.StatusCode == 429 {
			if res.Header.Get("Retry-After") == "" {
				t.Error("no time")
			}
			break
		}
	}
	if n < 15 || n > 60 {
		t.Error("for one address of messages:", n)
	}
	if res, _ := do(t, "POST", h.URL+"/hook/another12", "{}", nil); res.StatusCode != 204 {
		t.Error("another one was limited as well:", res.Status)
	}
	// The limit of messages does not touch the desktop.
	if res, _ := do(t, "GET", h.URL+"/api/v1/hello", "", nil); res.StatusCode != 200 {
		t.Error(res.Status)
	}
}

func TestRates(t *testing.T) {
	l := rates[string]{perSecond: 1, burst: 3}
	now := time.Unix(1000, 0)
	n := 0
	for range 10 {
		if l.allow("a", now) {
			n++
		}
	}
	if n != 3 || !l.allow("b", now) || l.allow("a", now.Add(500*time.Millisecond)) || !l.allow("a", now.Add(2*time.Second)) {
		t.Error(n)
	}
	for i := range maxKnown + 5 {
		l.allow(string(rune(i+1000)), now)
	}
	if len(l.m) > maxKnown || l.allow("new", now) || !l.allow("new", now.Add(time.Minute)) {
		t.Error("full", len(l.m))
	}
}

// The rules of all other ways are the ones from before.
func TestDEP03_OtherRoutesAreUnchanged(t *testing.T) {
	h, got := hookCore(t)
	own := map[string]string{"Origin": h.URL, "X-Nova": "1"}
	for name, c := range map[string]struct {
		method, path string
		head         map[string]string
		status       int
	}{
		"wish":            {"POST", "/api/v1/wish/sign-in", own, 200},
		"wish, foreign":   {"POST", "/api/v1/wish/sign-in", map[string]string{"Origin": "http://evil.example", "X-Nova": "1"}, 403},
		"wish, no origin": {"POST", "/api/v1/wish/releases.hook", map[string]string{"X-Nova": "1"}, 403},
		"wish, no mark":   {"POST", "/api/v1/wish/sign-in", map[string]string{"Origin": h.URL}, 403},
		"up, no origin":   {"POST", "/api/v1/up/count", nil, 403},
		"page":            {"GET", "/", nil, 200},
		"post to a page":  {"POST", "/files", nil, 405},
	} {
		res, _ := do(t, c.method, h.URL+c.path, "{}", c.head)
		if res.StatusCode != c.status {
			t.Error(name, res.Status)
		}
		if len(res.Cookies()) > 0 != (name == "wish") {
			t.Error(name, res.Cookies())
		}
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin", "Content-Security-Policy": csp} {
			if res.Header.Get(k) != v {
				t.Error(name, k, res.Header.Get(k))
			}
		}
	}
	if w := next(t, got); w.Action != "sign-in" {
		t.Error(w.Action)
	}
	none(t, got)
}
