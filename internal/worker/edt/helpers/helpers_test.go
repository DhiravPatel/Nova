package helpers

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 {
		switch os.Args[1] {
		case "part":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
			err := unit.Run(ctx, os.Args[2])
			stop()
			if err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case enter.Role:
			_, _ = os.Stderr.WriteString(enter.Run(os.Args[2:]).Error())
			os.Exit(1)
		case "speak":
			speak()
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// speak is a small language server: every "bad" is a problem, "zero" is the
// definition of everything, and the word "die" ends it.
func speak() {
	in := bufio.NewReader(os.Stdin)
	out := &sync.Mutex{}
	send := func(v any) {
		b, _ := json.Marshal(v)
		out.Lock()
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(b), b)
		out.Unlock()
	}
	texts := map[string][]uint16{}
	wrong := func(uri string, v int) {
		l := []any{}
		for i, x := range splitLines(string(utf16.Decode(texts[uri]))) {
			if c := strings.Index(x, "bad"); c >= 0 {
				l = append(l, map[string]any{"range": Range{Pos{i, c}, Pos{i, c + 3}}, "severity": 1, "code": 7, "message": "bad word"})
			}
			if strings.Contains(x, "die") {
				fmt.Fprintln(os.Stderr, "I cannot go on")
				os.Exit(9)
			}
		}
		send(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "version": v, "diagnostics": l}})
	}
	for {
		n := 0
		for {
			l, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if l = strings.TrimSpace(l); l == "" {
				break
			}
			_, _ = fmt.Sscanf(l, "Content-Length: %d", &n)
		}
		b := make([]byte, n)
		_, _ = io.ReadFull(in, b)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Params struct {
				Doc struct {
					URI     string `json:"uri"`
					Text    string `json:"text"`
					Version int    `json:"version"`
				} `json:"textDocument"`
				Changes []struct {
					Range *Range `json:"range"`
					Text  string `json:"text"`
				} `json:"contentChanges"`
				New   string `json:"newName"`
				Label string `json:"label"`
			} `json:"params"`
		}
		_ = json.Unmarshal(b, &m)
		answer := func(v any) { send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": v}) }
		u := m.Params.Doc.URI
		switch m.Method {
		case "initialize":
			answer(map[string]any{"capabilities": map[string]any{"textDocumentSync": 2, "completionProvider": map[string]any{"resolveProvider": true, "triggerCharacters": []string{"."}}}})
			send(map[string]any{"jsonrpc": "2.0", "id": "x1", "method": "workspace/applyEdit", "params": map[string]any{}})
		case "textDocument/didOpen":
			texts[u] = utf16.Encode([]rune(m.Params.Doc.Text))
			wrong(u, m.Params.Doc.Version)
		case "textDocument/didChange":
			for _, c := range m.Params.Changes {
				if c.Range == nil {
					texts[u] = utf16.Encode([]rune(c.Text))
					continue
				}
				texts[u], _ = change(texts[u], []edt.Edit{c.Range.edit(c.Text)})
			}
			wrong(u, m.Params.Doc.Version)
		case "textDocument/completion":
			answer([]any{map[string]any{"label": "one", "kind": 3, "data": 1}, map[string]any{"label": "two"}})
		case "completionItem/resolve":
			answer(map[string]any{"label": m.Params.Label, "documentation": map[string]any{"kind": "markdown", "value": "**doc**"}, "additionalTextEdits": []any{map[string]any{"range": Range{}, "newText": "import x\n"}}})
		case "textDocument/definition":
			answer(map[string]any{"uri": u, "range": Range{Pos{0, 1}, Pos{0, 2}}})
		case "textDocument/rename":
			dir := filepath.Dir(pathOf(u))
			l := map[string]any{u: []any{map[string]any{"range": Range{Pos{0, 0}, Pos{0, 1}}, "newText": m.Params.New}}, uriOf(dir + "/other.ts"): []any{map[string]any{"range": Range{Pos{0, 0}, Pos{0, 1}}, "newText": m.Params.New}}}
			if m.Params.New == "far" {
				l[uriOf(dir+"/node_modules/a.ts")] = []any{map[string]any{"range": Range{}, "newText": "x"}}
			}
			answer(map[string]any{"changes": l})
		case "textDocument/codeAction":
			answer([]any{map[string]any{"title": "Run", "command": map[string]any{"title": "x", "command": "rm"}}, map[string]any{"title": "Fix", "isPreferred": true, "edit": map[string]any{"changes": map[string]any{u: []any{map[string]any{"range": Range{}, "newText": "ok"}}}}}})
		default:
			if m.ID != nil && m.Method != "" {
				answer(nil)
			}
		}
	}
}

func module(t testing.TB) *Module {
	exe, _ := os.Executable()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	u := &unit.Units{Root: filepath.Join(d, "u"), Program: []string{exe, "part"}, Plain: true}
	_ = os.MkdirAll(u.Root, 0o700)
	old := Kinds
	Kinds = []Kind{{ID: "typescript", Title: "TypeScript", Exts: []string{"ts"}, Need: 100, Programs: []string{filepath.Base(exe)}, Free: true, Command: func(string) []string { return []string{"speak", "x"} }}}
	m := &Module{House: &guest.House{Units: u, Program: []string{exe, enter.Role}, Free: true}, Store: store{root: d + "/h"}, Peaks: d + "/peaks.json",
		Room: func() (int64, int64) { return 2 << 30, 4 << 30 }, Waits: func() float64 { return 0 }, all: map[key]*helper{}}
	t.Cleanup(func() {
		m.Pause(time.Minute)
		for end := time.Now().Add(10 * time.Second); len(u.List("")) > 0 && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		Kinds = old
	})
	return m
}

// window plays the browser.
type window struct {
	t    testing.TB
	say  chan Say
	news chan News
	stop context.CancelFunc
	over chan error
}

func (m *Module) window(t testing.TB, in OpenIn) *window {
	ctx, cancel := context.WithCancel(t.Context())
	w := &window{t, make(chan Say), make(chan News, 1000), cancel, make(chan error, 1)}
	exe, _ := os.Executable()
	in.Kind, in.Bins = "typescript", append(in.Bins, filepath.Dir(exe))
	go func() {
		w.over <- m.Open(ctx, in, func() (Say, error) {
			select {
			case x := <-w.say:
				return x, nil
			case <-ctx.Done():
				return Say{}, io.EOF
			}
		}, func(n News) error { w.news <- n; return nil })
	}()
	t.Cleanup(cancel)
	return w
}

func (w *window) until(what string, fn func(News) bool) News {
	w.t.Helper()
	end := time.After(25 * time.Second)
	for {
		select {
		case n := <-w.news:
			if fn(n) {
				return n
			}
		case err := <-w.over:
			w.t.Fatal(what, "the stream ended:", err)
		case <-end:
			w.t.Fatal("waited too long for", what)
		}
	}
}

func (w *window) ask(x Say) Answer {
	w.t.Helper()
	x.Do = "ask"
	w.say <- x
	return *w.until(x.What, func(n News) bool { return n.Answer != nil && n.Answer.ID == x.ID }).Answer
}

func text(s string) *string { return &s }

func TestEDT06_T01_TalksWithTheHelper(t *testing.T) {
	m := module(t)
	d, _ := filepath.EvalSymlinks(t.TempDir())
	_ = os.WriteFile(d+"/other.ts", []byte("x = 1"), 0o644)
	w := m.window(t, OpenIn{Person: "p", Dir: safefs.Name(d)})
	if s := w.until("state", func(n News) bool { return n.State != nil }).State; s.Phase != Off {
		t.Fatalf("nothing starts without a demand: %+v", s)
	}
	w.say <- Say{Do: "open", Path: "a.ts", Version: 1, Text: text("x 😀 bad\n")}
	p := w.until("problems", func(n News) bool { return n.Problems != nil }).Problems
	if p.Path != "a.ts" || p.Version != 1 || len(p.Items) != 1 || p.Items[0].Message != "bad word" || p.Items[0].Code != "7" {
		t.Fatalf("%+v", p)
	}
	// Small changes travel alone; a wrong one is noticed.
	w.say <- Say{Do: "change", Path: "a.ts", Version: 2, Edits: []edt.Edit{{Line: 0, Col: 5, EndLine: 0, EndCol: 8, Text: "good"}}, Size: 10}
	w.until("no problems", func(n News) bool { return n.Problems != nil && n.Problems.Version == 2 && len(n.Problems.Items) == 0 })
	w.say <- Say{Do: "change", Path: "a.ts", Version: 3, Edits: []edt.Edit{{Line: 9}}, Size: 10}
	w.until("again", func(n News) bool { return n.Again == "a.ts" })

	if a := w.ask(Say{ID: 1, What: "complete", Path: "a.ts"}); len(a.Items) != 2 || a.Items[0].Label != "one" || a.Items[0].Kind != 3 {
		t.Fatalf("%+v", a)
	}
	if a := w.ask(Say{ID: 2, What: "details", N: 0}); a.Item == nil || a.Item.Docs != "**doc**" || len(a.Item.More) != 1 {
		t.Fatalf("%+v", a)
	}
	if a := w.ask(Say{ID: 3, What: "define", Path: "a.ts"}); len(a.Places) != 1 || a.Places[0].Path != "a.ts" || a.Places[0].Text != "x 😀 good" {
		t.Fatalf("%+v", a)
	}
	a := w.ask(Say{ID: 4, What: "rename", Path: "a.ts", Name: "y"})
	if len(a.Files) != 2 || a.Files[0].Version != "" || a.Files[1].Path != "other.ts" || a.Files[1].Version != edt.Version([]byte("x = 1")) {
		t.Fatalf("%+v", a)
	}
	if a := w.ask(Say{ID: 5, What: "rename", Path: "a.ts", Name: "far"}); a.Error == "" {
		t.Fatal("dependencies are never changed")
	}
	if a := w.ask(Say{ID: 6, What: "actions", Path: "a.ts"}); len(a.Actions) != 1 || a.Actions[0].Title != "Fix" || !a.Actions[0].Preferred {
		t.Fatalf("commands are not offered: %+v", a)
	}
	if a := w.ask(Say{ID: 7, What: "act", N: 0}); len(a.Files) != 1 || a.Files[0].Edits[0].Text != "ok" {
		t.Fatalf("%+v", a)
	}
	for i, x := range []Say{{What: "act", N: 9}, {What: "details", N: -1}, {What: "shell"}, {What: "rename", Name: "a\nb"}} {
		x.ID = 20 + i
		if a := w.ask(x); a.Error == "" {
			t.Errorf("%+v", x)
		}
	}
	// A person stops it, and only a person starts it again.
	w.say <- Say{Do: "stop"}
	w.until("stopped", func(n News) bool { return n.State != nil && n.State.Reason == Person })
	if a := w.ask(Say{ID: 30, What: "hover", Path: "a.ts"}); a.Error == "" {
		t.Fatal("it came back by itself")
	}
	w.say <- Say{Do: "start", MemoryMB: 300}
	if s := w.until("ready", func(n News) bool { return n.State != nil && n.State.Phase == Ready }).State; s.LimitMB != 300 {
		t.Fatalf("%+v", s)
	}
	w.until("the open text again", func(n News) bool { return n.Problems != nil && n.Problems.Path == "a.ts" })
}

func TestEDT06_CrashPauseAndIdle(t *testing.T) {
	m := module(t)
	d, _ := filepath.EvalSymlinks(t.TempDir())
	w := m.window(t, OpenIn{Person: "p", Dir: safefs.Name(d)})
	w.say <- Say{Do: "open", Path: "a.ts", Version: 1, Text: text("x")}
	w.until("ready", func(n News) bool { return n.State != nil && n.State.Phase == Ready })
	m.Pause(time.Minute)
	w.until("paused", func(n News) bool { return n.State != nil && n.State.Reason == Paused })
	if a := w.ask(Say{ID: 1, What: "hover", Path: "a.ts"}); a.Error == "" {
		t.Fatal("it does not wait for the build")
	}
	m.Pause(0)
	w.until("back", func(n News) bool { return n.State != nil && n.State.Phase == Ready })

	// The server as a whole becomes short of memory.
	var free atomic.Int64
	free.Store(10 << 20)
	m.Room = func() (int64, int64) { return free.Load(), 4 << 30 }
	m.round([]*helper{m.only()}, false, m.tight())
	w.until("pressure", func(n News) bool { return n.State != nil && n.State.Reason == Pressure })
	if a := w.ask(Say{ID: 2, What: "hover", Path: "a.ts"}); a.Error == "" {
		t.Fatal("there is still no memory")
	}
	free.Store(2 << 30)
	w.ask(Say{ID: 3, What: "hover", Path: "a.ts"})

	h := m.only()
	h.mu.Lock()
	h.used = time.Now().Add(-time.Hour)
	h.mu.Unlock()
	m.round([]*helper{h}, false, false)
	w.until("idle", func(n News) bool { return n.State != nil && n.State.Reason == Idle })
	w.ask(Say{ID: 4, What: "hover", Path: "a.ts"}) // on demand it comes back

	w.say <- Say{Do: "change", Path: "a.ts", Version: 2, Text: text("die")}
	for range 3 {
		n := w.until("crash", func(n News) bool { return n.State != nil && n.State.Reason == Crash })
		if !strings.Contains(n.State.Detail, "I cannot go on") {
			t.Fatalf("%+v", n.State)
		}
		w.say <- Say{Do: "ask", ID: 99, What: "hover", Path: "a.ts"}
	}
	if a := w.ask(Say{ID: 5, What: "hover", Path: "a.ts"}); a.Error == "" {
		t.Fatal("it crashes for ever")
	}
}

func (m *Module) only() *helper {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, h := range m.all {
		return h
	}
	return nil
}

func TestEDT06_Budget(t *testing.T) {
	m := &Module{Waits: func() float64 { return 0 }}
	for _, c := range [][4]int{{0, 2000, 4000, 500}, {0, 200, 2000, 128}, {9000, 2000, 4000, 2000}, {300, 2000, 4000, 300}, {50, 2000, 4000, 128}} {
		m.Room = func() (int64, int64) { return int64(c[1]) << 20, int64(c[2]) << 20 }
		if n := m.budget(c[0]); n != c[3] {
			t.Error(c, n)
		}
	}
}

func TestEDT06_T06_HostileValues(t *testing.T) {
	m := module(t)
	d, _ := filepath.EvalSymlinks(t.TempDir())
	for name, in := range map[string]OpenIn{"kind": {Dir: safefs.Name(d), Kind: "sh"}, "relative": {Dir: "x", Kind: "typescript"}, "part": {Dir: safefs.Name(d), Kind: "typescript", Part: "../.."}, "absent": {Dir: safefs.Name(d), Kind: "typescript", Part: "no"}, "memory": {Dir: safefs.Name(d), Kind: "typescript", MemoryMB: -5}} {
		if err := m.Open(t.Context(), in, func() (Say, error) { return Say{}, io.EOF }, func(News) error { return nil }); err == nil {
			t.Error(name)
		}
	}
	w := m.window(t, OpenIn{Person: "p", Dir: safefs.Name(d)})
	for _, p := range []string{"../a.ts", "/etc/passwd", ""} {
		w.say <- Say{Do: "open", Path: p, Text: text("x")}
	}
	w.say <- Say{Do: "close", Path: "never"}
	if h := m.only(); h != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(h.docs) != 0 {
			t.Error(h.docs)
		}
	}
	for u, want := range map[string]string{"file:///a/b": "/a/b", "file:///a/../b": "/b", "http://x/a": "", "file://host/a": "", "file:///a%00": "", "x": ""} {
		if p := pathOf(u); p != want {
			t.Errorf("%s: %s", u, p)
		}
	}
	// A helper that announces a huge message is cut off.
	wi := newWire(io.Discard, strings.NewReader("Content-Length: 99999999999\r\n\r\n"))
	wi.run()
	if err := wi.ask(t.Context(), "x", nil, nil); err == nil {
		t.Error("the helper should be gone")
	}
}

func archive(t *testing.T, files map[string]string) ([]byte, File) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for n, s := range files {
		_ = w.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(s))})
		_, _ = w.Write([]byte(s))
	}
	w.Close()
	z.Close()
	h := sha512.Sum512(b.Bytes())
	return b.Bytes(), File{SHA512: base64.StdEncoding.EncodeToString(h[:]), Size: int64(b.Len()), Unpacked: 1 << 20}
}

func TestEDT06_T03_InstallChecksWhatItGets(t *testing.T) {
	good, f := archive(t, map[string]string{"package/lib/tsc": "#!/bin/sh\n"})
	bad, g := archive(t, map[string]string{"package/../../lib/tsc": "x"})
	answer := good
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "https://example.invalid/x", http.StatusFound)
			return
		}
		_, _ = w.Write(answer)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	s := store{t.TempDir(), srv.Client(), []string{u.Host}}
	kind := func(f File, path string) Kind {
		f.URL = srv.URL + path
		return Kind{ID: "x", Title: "X", Package: &Package{"1", map[string]File{"": f}}, Command: func(d string) []string { return []string{d + "/lib/tsc"} }}
	}
	none := func(int64, int64) {}
	for name, c := range map[string]struct {
		k Kind
		b []byte
	}{"checksum": {kind(g, "/a"), good}, "elsewhere": {kind(f, "/away"), good}, "unsafe": {kind(g, "/a"), bad}, "empty": {kind(f, "/a"), nil}} {
		answer = c.b
		if err := s.install(t.Context(), c.k, none); fault.From(err).Code != "EDT-06-E2" {
			t.Errorf("%s: %v", name, err)
		}
		if l, _ := os.ReadDir(s.root); len(l) != 0 {
			t.Errorf("%s left %v", name, l)
		}
	}
	answer = good
	k := kind(f, "/a")
	_ = os.MkdirAll(s.root+"/x-0", 0o755)
	if err := s.install(t.Context(), k, none); err != nil || !s.has(k) {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.root + "/x-0"); err == nil {
		t.Error("the old version is still there")
	}
}

// The real TypeScript helper in its sandbox with a limit of the kernel. It
// needs NOVA_HELPERS, a folder with an installed helper, or the network.
func TestEDT06_T08_RealHelper(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getuid() == 0 || os.Getenv("NOVA_REAL") == "" {
		t.Skip("set NOVA_REAL on a Linux server")
	}
	exe, _ := os.Executable()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	u := &unit.Units{Root: d + "/u", Program: []string{exe, "part"}}
	_ = os.MkdirAll(u.Root, 0o700)
	m := Default()
	m.House = &guest.House{Units: u, Program: []string{exe, enter.Role}}
	m.Store.root, m.Peaks = d+"/h", d+"/p.json"
	k := Kinds[0]
	if err := m.Store.install(t.Context(), k, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	p := d + "/project"
	_ = os.Mkdir(p, 0o755)
	_ = os.WriteFile(p+"/tsconfig.json", []byte(`{"compilerOptions":{"strict":true}}`), 0o644)
	_ = os.WriteFile(p+"/b.ts", []byte("export function add(a: number, b: number) { return a + b }\n"), 0o644)
	w := m.window(t, OpenIn{Person: "p", Dir: safefs.Name(p), MemoryMB: 300})
	at := time.Now()
	w.say <- Say{Do: "open", Path: "a.ts", Version: 1, Text: text("import { add } from './b'\nconst x = add(1, '2')\nx.to\nad\n")}
	n := w.until("problems", func(n News) bool { return n.Problems != nil && n.Problems.Path == "a.ts" && len(n.Problems.Items) > 0 })
	t.Logf("problems after %v: %+v", time.Since(at), n.Problems.Items)
	if a := w.ask(Say{ID: 1, What: "define", Path: "a.ts", At: Pos{1, 11}}); len(a.Places) != 1 || a.Places[0].Path != "b.ts" {
		t.Errorf("%+v", a)
	}
	if a := w.ask(Say{ID: 2, What: "complete", Path: "a.ts", At: Pos{2, 4}, Word: "to"}); len(a.Items) == 0 {
		t.Errorf("%+v", a)
	}
	if a := w.ask(Say{ID: 3, What: "rename", Path: "b.ts", At: Pos{0, 17}, Name: "plus"}); len(a.Files) != 2 {
		t.Errorf("%+v", a)
	}
	h := m.only()
	m.round([]*helper{h}, false, false)
	h.mu.Lock()
	t.Logf("%+v limited %v", h.state(), h.g != nil && h.g.Limited)
	if h.g == nil || !h.g.Limited || h.memory == 0 {
		t.Error("without a limit of the kernel")
	}
	h.mu.Unlock()
	h.halt(Person)
	if l := u.List(""); len(l) != 0 {
		t.Error("something stays behind:", l)
	}
}
