package builder

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

func archive(t testing.TB, l ...tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, h := range l {
		body := h.Linkname
		if h.Typeflag == 0 || h.Typeflag == tar.TypeReg {
			h.Typeflag, h.Size, h.Linkname = tar.TypeReg, int64(len(body)), ""
		}
		if h.Mode == 0 {
			h.Mode = 0o755
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = io.WriteString(w, body)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// file has its content in the name of the link, which archive understands.
func file(name, text string) tar.Header { return tar.Header{Name: name, Linkname: text} }

func bytesOf(b []byte, known bool) Opener {
	return func(context.Context) (io.ReadCloser, int64, error) {
		if known {
			return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
		}
		return io.NopCloser(bytes.NewReader(b)), -1, nil
	}
}

func input(steps ...string) release.BuildIn {
	in := release.BuildIn{Release: "r1234567890", MemoryMB: 256, DiskMB: 200, Limit: 30 * time.Second,
		Plan: release.Plan{Style: release.Folder, Method: release.Commands, Start: "x", Runtimes: []release.Runtime{}, Steps: []release.Step{}, Kept: []release.Kept{}, Assets: []string{}}}
	for i, s := range steps {
		in.Plan.Steps = append(in.Plan.Steps, release.Step{ID: fmt.Sprintf("s%d", i+1), Command: s})
	}
	return in
}

// seen collects what a build tells.
type seen struct {
	news   []release.News
	text   strings.Builder
	ends   []release.StepEnd
	tools  []release.Runtime
	result bytes.Buffer
	store  bytes.Buffer
}

func (s *seen) take(n release.News) {
	s.news = append(s.news, n)
	for _, l := range n.Lines {
		s.text.WriteString(l.Step + "|" + l.Text + "\n")
	}
	if n.End != nil {
		s.ends = append(s.ends, *n.End)
	}
	s.tools = append(s.tools, n.Tools...)
}

func contents(t testing.TB, b []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	r := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		x, _ := io.ReadAll(r)
		out[h.Name] = string(x) + h.Linkname
	}
}

func socket(t testing.TB) string {
	d, err := os.MkdirTemp("/tmp", "bld")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "b.sock")
}

func devBuilder(t testing.TB) rpc.Dialer {
	t.Helper()
	p := socket(t)
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Serve(ctx, l, uint32(os.Getuid()), slog.New(slog.DiscardHandler), Options{Dev: true})
	}()
	t.Cleanup(func() { cancel(); <-done })
	return rpc.Unix(p)
}

func TestDEP05_T01_Build(t *testing.T) {
	t.Parallel()
	dial := devBuilder(t)
	in := input(
		`echo "hello $PLAIN from $(basename "$PWD")"; lang; cat ../rootfile; echo "token $TOKEN"; printf "$TOKEN" | base64; cat "$KEYFILE"`,
		`mkdir -p out && printf built > out/r && echo oops >&2 && printf .env > .env && echo x >> "$PIP_CACHE_DIR"`,
	)
	in.Plan.Dir = "web"
	in.Plan.Runtimes = []release.Runtime{{Lang: "lang", Version: "1.2"}}
	in.Plan.Store, in.KeepMB = true, 10
	in.Env = map[string]string{"PLAIN": "world", "PATH": "/nowhere"}
	in.Hand = &unit.Hand{Env: map[string]string{"TOKEN": "tok-abcdef-123456"}, Files: map[string]string{"KEYFILE": "filesecretvalue"}, Hide: []string{"hello-hidden"}}
	var s seen
	built, err := Build(t.Context(), dial, in, Sources{
		Source:   bytesOf(archive(t, file("rootfile", "root\n"), file("web/a.txt", "A"), file("web/.git/x", "g")), true),
		Runtimes: map[string]Opener{"lang": bytesOf(archive(t, file("bin/lang", "#!/bin/sh\necho lang runs\n")), false)},
		Store:    bytesOf(archive(t, file("pip", "kept\n")), false),
	}, s.take, &s.result, &s.store)
	if err != nil {
		t.Fatal(err, s.text.String())
	}
	for _, want := range []string{"s1|hello world from web\n", "s1|lang runs\n", "s1|root\n", "s1|token [hidden: secret]\n", "s2|oops\n", "[Left out of the result: .env]"} {
		if !strings.Contains(s.text.String(), want) {
			t.Errorf("%q is missing in\n%s", want, s.text.String())
		}
	}
	for _, bad := range []string{"tok-abc", "dG9rLWFi", "filesecret"} {
		if strings.Contains(s.text.String(), bad) {
			t.Errorf("%q can be read in\n%s", bad, s.text.String())
		}
	}
	got := contents(t, s.result.Bytes())
	if len(got) != 3 || got["a.txt"] != "A" || got["out/r"] != "built" {
		t.Errorf("%v", got)
	}
	if built.Files != 2 || built.Bytes != 6 {
		t.Errorf("%+v", built)
	}
	if c := contents(t, s.store.Bytes()); c["pip"] != "kept\nx\n" {
		t.Errorf("store %v", c)
	}
	if len(s.ends) != 2 || s.ends[0].Reason != "" || len(s.tools) != 1 || s.tools[0].Lang != "lang" {
		t.Errorf("%+v %+v", s.ends, s.tools)
	}
	if s.news[1].Begin != "s1" {
		t.Errorf("%+v", s.news)
	}
}

func fails(t *testing.T, dial rpc.Dialer, in release.BuildIn, src Sources, code string) (*fault.Fault, *seen) {
	t.Helper()
	s := &seen{}
	_, err := Build(t.Context(), dial, in, src, s.take, &s.result, nil)
	var f *fault.Fault
	if !errors.As(err, &f) || f.Code != code {
		t.Fatalf("%v, not %s\n%s", err, code, s.text.String())
	}
	return f, s
}

func TestDEP05_T03_TimeLimit(t *testing.T) {
	t.Parallel()
	in := input("echo one", "sleep 60 & echo waits; sleep 60")
	in.Limit = time.Second
	began := time.Now()
	f, s := fails(t, devBuilder(t), in, Sources{Source: bytesOf(archive(t, file("a", "a")), true)}, "DEP-05-E2")
	if f.Data["step"] != "s2" || len(s.ends) != 2 || s.ends[1].Reason != "time" || time.Since(began) > 10*time.Second {
		t.Errorf("%+v %+v after %s", f, s.ends, time.Since(began))
	}
}

func TestStepsEndAndStop(t *testing.T) {
	t.Parallel()
	dial := devBuilder(t)
	src := Sources{Source: bytesOf(archive(t, file("a", "a")), true)}
	f, s := fails(t, dial, input("exit 7", "echo never"), src, "BUILD-STEP")
	if f.Data["code"] != float64(7) || len(s.ends) != 1 || s.ends[0].Code != 7 || s.ends[0].Reason != "exit" {
		t.Errorf("%+v %+v", f, s.ends)
	}
	// Too much on the disk.
	in := input("head -c 30000000 /dev/zero > x; sleep 20")
	in.DiskMB = 20
	if f, _ := fails(t, dial, in, src, "BUILD-DISK"); f.Data["step"] != "s1" {
		t.Errorf("%+v", f)
	}
	// Nobody waits any more.
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(500*time.Millisecond, cancel)
	began := time.Now()
	if _, err := Build(ctx, dial, input("sleep 30"), src, nil, io.Discard, nil); err == nil || time.Since(began) > 5*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

func TestHostileArchives(t *testing.T) {
	t.Parallel()
	dial := devBuilder(t)
	for name, c := range map[string]struct {
		b    []byte
		code string
	}{
		"up":     {archive(t, file("../x", "x")), "BUILD-UNSAFE"},
		"root":   {archive(t, file("/tmp/x", "x")), "BUILD-UNSAFE"},
		"link":   {archive(t, tar.Header{Name: "l", Linkname: "/etc", Typeflag: tar.TypeSymlink}), "BUILD-UNSAFE"},
		"hard":   {archive(t, tar.Header{Name: "l", Linkname: "../../etc/passwd", Typeflag: tar.TypeLink}), "BUILD-UNSAFE"},
		"device": {archive(t, tar.Header{Name: "d", Typeflag: tar.TypeChar, Devmajor: 1}), "BUILD-UNSAFE"},
		"large":  {archive(t, file("a", strings.Repeat("x", 3<<20))), "BUILD-DISK"},
	} {
		in := input()
		in.DiskMB = 2
		for _, known := range []bool{true, false} {
			t.Run(fmt.Sprint(name, known), func(t *testing.T) { fails(t, dial, in, Sources{Source: bytesOf(c.b, known)}, c.code) })
		}
	}
	in := input()
	in.Plan.Dir = "not/there"
	fails(t, dial, in, Sources{Source: bytesOf(archive(t, file("a", "a")), true)}, "BUILD-FOLDER")
	in = input("ln -s /etc/passwd out")
	fails(t, dial, in, Sources{Source: bytesOf(archive(t, file("a", "a")), true)}, "BUILD-LINK")
	in = input()
	in.Plan.Style, in.Plan.Output = release.Static, "dist"
	f, _ := fails(t, dial, in, Sources{Source: bytesOf(archive(t, file("a", "a"), file("build/index.html", "x")), true)}, "DEP-18-E1")
	if fmt.Sprint(f.Data["folders"]) != "[build]" {
		t.Errorf("%+v", f)
	}
	// A source that breaks off is the cause that Core hears of.
	broken := errors.New("the disk is broken")
	_, err := Build(t.Context(), dial, input(), Sources{Source: func(context.Context) (io.ReadCloser, int64, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("abc"), failing{broken})), -1, nil
	}}, nil, io.Discard, nil)
	if !errors.Is(err, broken) {
		t.Error(err)
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

func TestInputIsChecked(t *testing.T) {
	for name, change := range map[string]func(*release.BuildIn){
		"release": func(i *release.BuildIn) { i.Release = "../x" }, "memory": func(i *release.BuildIn) { i.MemoryMB = 10 },
		"limit": func(i *release.BuildIn) { i.Limit = 3 * time.Hour }, "disk": func(i *release.BuildIn) { i.DiskMB = 0 },
		"variable": func(i *release.BuildIn) { i.Env = map[string]string{"A=B": "x"} },
		"file":     func(i *release.BuildIn) { i.Hand = &unit.Hand{Files: map[string]string{"../x": "x"}} },
		"languages": func(i *release.BuildIn) {
			i.Plan.Runtimes = []release.Runtime{{Lang: "node", Version: "22"}, {Lang: "node", Version: "24"}}
		},
		"container": func(i *release.BuildIn) {
			i.Plan.Style, i.Plan.Method, i.Plan.Port = release.Container, release.File, 80
		},
	} {
		in := input("true")
		if err := check(in); err != nil {
			t.Fatal(err)
		}
		if change(&in); check(in) == nil {
			t.Errorf("%s passed", name)
		}
	}
}

type counted struct {
	r io.Reader
	n *atomic.Int64
}

func (c counted) Read(b []byte) (int, error) { n, err := c.r.Read(b); c.n.Add(int64(n)); return n, err }

func TestArchivesAreNotCollected(t *testing.T) {
	const size = 20 << 20
	var made atomic.Int64
	p := socket(t)
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := &rpc.Server{Allow: func(rpc.Peer) bool { return true }, Handler: func(_ context.Context, _ rpc.Peer, _ rpc.Request, s *rpc.Stream) (any, error) {
		return nil, sendPiece(s, "x", -1, counted{io.LimitReader(zero{}, size), &made})
	}}
	go srv.Serve(ctx, ln)
	call, err := rpc.Open(ctx, rpc.Unix(p), rpc.Request{Op: "x"})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	r, err := nextPiece(call.Recv)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if n := made.Load(); n > 4<<20 {
		t.Errorf("%d bytes were made for nobody", n)
	}
	if n, err := io.Copy(io.Discard, r); n != size || err != nil {
		t.Error(n, err)
	}
}

type zero struct{}

func (zero) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestMuchOutputIsCut(t *testing.T) {
	dir := socket(t)
	ln, err := net.Listen("unix", dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go (&rpc.Server{Allow: func(rpc.Peer) bool { return true }, Handler: func(_ context.Context, _ rpc.Peer, _ rpc.Request, s *rpc.Stream) (any, error) {
		n := &news{s: s, first: 2000, last: 1000}
		l := n.log("s", newForms(nil))
		var b strings.Builder
		for i := range 500 {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		b.WriteString("a\rb\r\n\n" + strings.Repeat("x", lineMax+5) + "\nend")
		l.read(false, strings.NewReader(b.String()))
		l.close()
		return nil, n.send(release.News{Begin: "over"})
	}}).Serve(ctx, ln)
	call, err := rpc.Open(ctx, rpc.Unix(dir), rpc.Request{Op: "x"})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	var lines []string
	for {
		f, err := call.Recv()
		if err != nil {
			break
		}
		var n release.News
		if err := json.Unmarshal(f.Message, &n); err != nil {
			t.Fatal(err)
		}
		for _, l := range n.Lines {
			lines = append(lines, l.Text)
		}
	}
	i := slices.IndexFunc(lines, func(s string) bool { return strings.Contains(s, "lines were left out") })
	if lines[0] != "line 0" || i < 10 || lines[len(lines)-1] != "end" {
		t.Errorf("%d: %q", i, lines)
	}
}

func TestLinesOfAnOutput(t *testing.T) {
	var got []string
	n := &news{first: 1 << 20, last: 1 << 20}
	l := n.log("s", newForms(nil))
	l.read(true, strings.NewReader("a\n\nb\r50%\r100%\r\nc\x1b[31md\x1b[0m\n"+strings.Repeat("x", lineMax)+"\ny"))
	for _, x := range n.lines {
		got = append(got, x.Text)
	}
	close(l.stop)
	if want := []string{"a", "", "b", "50%", "100%", "cd", strings.Repeat("x", lineMax), "y"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestWayLeadsOnlyToPackages(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	w, err := openWay()
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	// The real dialer never opens an address of this server.
	if _, err := w.dial(t.Context(), "tcp", echo.Addr().String()); err == nil {
		t.Error("the way leads to this server")
	}
	w.dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, echo.Addr().String())
	}
	ask := func(host string) (int, net.Conn) {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", w.port))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
		b := make([]byte, 400)
		n, _ := c.Read(b)
		var code int
		fmt.Sscanf(string(b[:n]), "HTTP/1.1 %d", &code)
		return code, c
	}
	code, c := ask("registry.npmjs.org:443")
	if code != 200 {
		t.Fatal(code)
	}
	fmt.Fprint(c, "ping")
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ping" {
		t.Error(err, string(b))
	}
	for _, h := range []string{"registry.npmjs.org:80", "example.org:443", "registry.npmjs.org.example.org:443", "127.0.0.1:443"} {
		if code, _ := ask(h); code != 403 {
			t.Errorf("%s: %d", h, code)
		}
	}
	u, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", w.port))
	res, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}}).Get("http://registry.npmjs.org/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 403 {
		t.Error(res.StatusCode)
	}
}
