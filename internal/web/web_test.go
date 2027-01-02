package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// fakeCore answers like Core, behind a real socket.
func fakeCore(t *testing.T) rpc.Dialer {
	dir, err := os.MkdirTemp("/tmp", "nw")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "s")
	l, err := rpc.Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		var w core.Wish
		if err := json.Unmarshal(r.Params, &w); err != nil {
			return nil, err
		}
		switch w.Action {
		case "ins.hello":
			return core.Reply{Data: map[string]any{"claimed": true}}, nil
		case "sign-in":
			return core.Reply{Data: "ok", Session: &core.NewSession{Token: "secret", MaxAge: time.Hour}}, nil
		case "who":
			if w.Token == "" {
				return nil, fault.SignedOut()
			}
			return core.Reply{Data: w.Token}, nil
		case "meta":
			return core.Reply{Data: map[string]any{"program": w.Meta.Program, "idle": w.Meta.Idle, "device": w.Meta.Device, "idem": w.Idem}}, nil
		case "program":
			return core.Reply{Data: 1, Session: &core.NewSession{Token: "secret", MaxAge: time.Hour}, Allowance: &core.Allowance{Limit: 300, Left: 7, Reset: 9},
				Ends: &core.Ending{Version: "2.0", After: "2028-03-01", Use: "better.thing"}}, nil
		case "busy":
			return nil, fault.New(429, "API-05-E1", "Too many requests.", "Wait.").With("wait", 12)
		case "api.describe":
			return core.Reply{Data: map[string]any{"openapi": "3.1.0", "for": w.Token}}, nil
		case "echo":
			_, err := io.Copy(s, s.Reader())
			return nil, err
		case "count":
			b, err := io.ReadAll(s.Reader())
			if err != nil {
				t.Log("upload ended early:", err)
				return nil, err
			}
			return nil, s.Send(map[string]int{"n": len(b)})
		case "html":
			n := int64(5)
			_ = s.Send(fileHead{Name: "a\"\r\nX: y.html", Size: &n, Type: "text/html", Inline: true})
			_, err := s.Write([]byte("<b>x "))
			return nil, err
		case "file":
			const all = "0123456789"
			from := int64(0)
			if w.After != nil {
				from = *w.After
			}
			if from >= int64(len(all)) {
				return nil, fault.New(416, "FIL-RANGE", "The file is shorter than what you already have.", "")
			}
			n := int64(len(all)) - from
			_ = s.Send(fileHead{Name: "a.bin", Size: &n, Type: "application/zip", Version: "v2", From: from, Full: int64(len(all))})
			_, err := s.Write([]byte(all[from:]))
			return nil, err
		case "refused":
			return nil, fault.Spec("FIL-04-E2").WithStatus(507)
		case "short":
			n := int64(50)
			_ = s.Send(fileHead{Name: "a", Size: &n, Type: "text/plain"})
			_, _ = s.Write([]byte("part"))
			return nil, fault.Spec("FIL-05-E1")
		case "numbers":
			start := int64(0)
			if w.After != nil {
				start = *w.After
			}
			_ = s.Send(core.Gap{Gap: true})
			for i := start + 1; i <= start+3; i++ {
				_ = s.Send(map[string]int64{"seq": i})
			}
			return nil, fault.SignedOut()
		}
		return nil, fault.NotFound()
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return rpc.Unix(p)
}

func start(t *testing.T) *httptest.Server {
	s := &Server{Core: fakeCore(t), Log: slog.New(slog.DiscardHandler), PreviewPort: 8444, UI: fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html>nova")}, "assets/a.js": {Data: []byte("1")}, ".keep": {}}}
	h := httptest.NewServer(s.Handler())
	t.Cleanup(h.Close)
	return h
}

func do(t *testing.T, method, url, body string, h map[string]string) (*http.Response, string) {
	t.Helper()
	r, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range h {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestForeignPagesAreRefused(t *testing.T) {
	h := start(t)
	own := h.URL
	wish := own + "/api/v1/wish/sign-in"
	for name, c := range map[string]struct {
		method, url string
		head        map[string]string
		status      int
	}{
		"own page":           {"POST", wish, map[string]string{"Origin": own, "X-Nova": "1"}, 200},
		"no origin":          {"POST", wish, map[string]string{"X-Nova": "1"}, 403},
		"no mark":            {"POST", wish, map[string]string{"Origin": own}, 403},
		"foreign origin":     {"POST", wish, map[string]string{"Origin": "http://evil.example", "X-Nova": "1"}, 403},
		"preview origin":     {"POST", wish, map[string]string{"Origin": "http://127.0.0.1:8444", "X-Nova": "1"}, 403},
		"null origin":        {"POST", wish, map[string]string{"Origin": "null", "X-Nova": "1"}, 403},
		"rebinding":          {"GET", own + "/api/v1/hello", map[string]string{"Host": "evil.example"}, 421},
		"rebinding, page":    {"GET", own + "/", map[string]string{"Host": "evil.example:8443"}, 421},
		"foreign read":       {"GET", own + "/api/v1/down/html", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"sister port":        {"GET", own + "/api/v1/down/html", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		"live, foreign page": {"GET", own + "/api/v1/live", map[string]string{"Upgrade": "websocket", "Origin": "http://evil.example"}, 403},
		"live, no origin":    {"GET", own + "/api/v1/live", map[string]string{"Upgrade": "websocket"}, 403},
	} {
		if res, b := do(t, c.method, c.url, `{}`, c.head); res.StatusCode != c.status {
			t.Errorf("%s: %d %s", name, res.StatusCode, b)
		}
	}
}

func TestCookieAndHeaders(t *testing.T) {
	h := start(t)
	res, b := do(t, "POST", h.URL+"/api/v1/wish/sign-in", `{"input":{}}`, map[string]string{"Origin": h.URL, "X-Nova": "1"})
	c := res.Cookies()
	// http://localhost: without the prefix, which needs "Secure".
	if len(c) != 1 || c[0].Name != Cookie || c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode || strings.Contains(b, "secret") {
		t.Fatal(c, b)
	}
	res, _ = do(t, "GET", h.URL+"/", "", nil)
	p := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(p, "script-src 'self';") || !strings.Contains(p, "frame-ancestors 'none'") || strings.Contains(p, "unsafe-eval") {
		t.Error(p)
	}
	for path, want := range map[string]int{"/files/home": 200, "/assets/none.js": 404, "/.keep": 404, "/../../etc/passwd": 200, "/api/v2": 404} {
		if res, _ := do(t, "GET", h.URL+path, "", nil); res.StatusCode != want {
			t.Error(path, res.StatusCode)
		}
	}
}

// A protected address sends its visitors to /gate/<site>?to=<path> (DOM-08).
func TestDOM08_PageForReturningVisitors(t *testing.T) {
	h := start(t)
	res, b := do(t, "GET", h.URL+"/gate/shop1?to=%2Freports%2Fyear.html%3Fpage%3D2", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"})
	if res.StatusCode != 200 || !strings.Contains(b, "nova") || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Error(res.Status, b)
	}
}

func TestDownloadsCannotBecomePages(t *testing.T) {
	h := start(t)
	res, b := do(t, "GET", h.URL+"/api/v1/down/html", "", nil)
	if res.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") ||
		res.Header.Get("X") != "" || !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "sandbox") || b != "<b>x " {
		t.Fatal(res.Header, b)
	}
	r, err := http.Get(h.URL + "/api/v1/down/short")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if _, err := io.ReadAll(r.Body); err == nil {
		t.Error("an incomplete file looked complete")
	}
}

func TestUpload(t *testing.T) {
	h := start(t)
	body := strings.Repeat("x", 3_000_000)
	res, b := do(t, "POST", h.URL+"/api/v1/up/count", body, map[string]string{"Origin": h.URL, "X-Nova": "1"})
	if res.StatusCode != 200 || b != `{"data":{"n":3000000}}` {
		t.Fatal(res.StatusCode, b)
	}
}

func TestLiveChannel(t *testing.T) {
	h := start(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, h.URL+"/api/v1/live", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {h.URL}, "Cookie": {Cookie + "=tok"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	send := func(s string) {
		if err := ws.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	send(`{"t":"wish","id":1,"action":"who"}`)
	if s := read(); s != `{"t":"result","id":1,"data":"tok"}` {
		t.Fatal(s)
	}
	send(`{"t":"wish","id":2,"action":"sign-in"}`)
	if s := read(); !strings.Contains(s, "USE-HTTP") || strings.Contains(s, "secret") {
		t.Fatal(s)
	}
	send(`{"t":"ping","at":5}`)
	if s := read(); s != `{"t":"pong","at":5}` {
		t.Fatal(s)
	}
	send(`{"t":"sub","id":7,"stream":"echo"}`)
	in := append([]byte{0, 0, 0, 7}, bytes.Repeat([]byte("k"), 1000)...)
	if err := ws.Write(ctx, websocket.MessageBinary, in); err != nil {
		t.Fatal(err)
	}
	if s := read(); s != string(in) {
		t.Fatal(len(s))
	}
	send(`{"t":"unsub","id":7}`)
	send(`{"t":"sub","id":8,"stream":"numbers","after":41}`)
	got := ""
	for !strings.Contains(got, "signedOut") || !strings.Contains(got, `"end","id":8`) || !strings.Contains(got, `"end","id":7`) {
		got += read() + "\n"
	}
	if !strings.Contains(got, `{"t":"end","id":7}`) {
		t.Error("a stream that the browser ended itself is no fault:", got)
	}
	for _, want := range []string{`{"t":"gap","id":8}`, `"id":8,"seq":42`, `"id":8,"seq":44`} {
		if !strings.Contains(got, want) {
			t.Error("missing", want, "in", got)
		}
	}
}

func TestLimit(t *testing.T) {
	var l limiter
	n := 0
	for range 1000 {
		if l.allow(clientIP(&http.Request{RemoteAddr: "192.0.2.1:1"}), 1) {
			n++
		}
	}
	if n < burst || n > burst+50 {
		t.Fatal(n)
	}
	if !l.allow(clientIP(&http.Request{RemoteAddr: "192.0.2.2:1"}), 1) {
		t.Fatal("a different address was limited as well")
	}
}

// FIL-05 step 3: an interrupted download of a single file goes on.
func TestDownloadsContinue(t *testing.T) {
	h := start(t)
	for name, c := range map[string]struct {
		head   map[string]string
		status int
		body   string
		span   string
	}{
		"whole":              {nil, 200, "0123456789", ""},
		"rest":               {map[string]string{"Range": "bytes=4-"}, 206, "456789", "bytes 4-9/10"},
		"rest, same file":    {map[string]string{"Range": "bytes=4-", "If-Range": `"v2"`}, 206, "456789", "bytes 4-9/10"},
		"rest, changed file": {map[string]string{"Range": "bytes=4-", "If-Range": `"v1"`}, 200, "0123456789", ""},
		"from the beginning": {map[string]string{"Range": "bytes=0-"}, 200, "0123456789", ""},
		"other forms":        {map[string]string{"Range": "bytes=2-3"}, 200, "0123456789", ""},
		"nonsense":           {map[string]string{"Range": "bytes=x-"}, 200, "0123456789", ""},
		"negative":           {map[string]string{"Range": "bytes=-5"}, 200, "0123456789", ""},
	} {
		res, body := do(t, "GET", h.URL+"/api/v1/down/file", "", c.head)
		if res.StatusCode != c.status || body != c.body || res.Header.Get("Content-Range") != c.span || res.Header.Get("ETag") != `"v2"` || res.Header.Get("Accept-Ranges") != "bytes" {
			t.Error(name, res.StatusCode, body, res.Header)
		}
	}
	if res, _ := do(t, "GET", h.URL+"/api/v1/down/file", "", map[string]string{"Range": "bytes=50-"}); res.StatusCode != 416 {
		t.Error(res.StatusCode)
	}
}

// A browser that is still sending would only see a broken connection and
// could not say that the disk is full.
func TestRefusedUploadIsExplained(t *testing.T) {
	h := start(t)
	res, body := do(t, "POST", h.URL+"/api/v1/up/refused", strings.Repeat("x", 8<<20), map[string]string{"Origin": h.URL, "X-Nova": "1"})
	if !strings.Contains(body, "FIL-04-E2") {
		t.Error(res.StatusCode, body)
	}
}
