package trm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"crypto/ed25519"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// The test program is keeper and worker as well.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "keeper":
			if keep.Run(context.Background(), os.Stdin, os.Stdout) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "test-worker":
			serve(os.Args[2], os.Args[3], os.Args[4])
			os.Exit(0)
		}
	}
	if os.Getenv("SHELL") == "" {
		os.Setenv("SHELL", "/bin/sh")
	}
	os.Exit(m.Run())
}

func serve(root, sock, key string) {
	pub, _ := base64.RawURLEncoding.DecodeString(key)
	r := ops.New("worker")
	register(r, newShells(root))
	l, err := rpc.Listen(sock, 0o600)
	if err != nil {
		panic(err)
	}
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "worker", "me"), slog.New(slog.DiscardHandler))}
	_ = srv.Serve(context.Background(), l)
}

// bench is a worker in a process of its own that can be killed.
type bench struct {
	t      testing.TB
	root   string
	sock   string
	pub    string
	issuer *ticket.Issuer
	cmd    *exec.Cmd
}

func newBench(t testing.TB) *bench {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tw")
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	b := &bench{t: t, root: filepath.Join(dir, "s"), sock: filepath.Join(dir, "w.sock"), pub: base64.RawURLEncoding.EncodeToString(pub), issuer: ticket.NewIssuer(key)}
	b.start()
	t.Cleanup(func() {
		names, _ := os.ReadDir(b.root)
		for _, n := range names {
			if i, err := keep.ReadInfo(filepath.Join(b.root, n.Name())); err == nil && i.State == keep.Running && isKeeper(i.KeeperPid, i.ID) {
				_ = syscall.Kill(i.KeeperPid, syscall.SIGKILL)
				_ = syscall.Kill(-i.Pid, syscall.SIGKILL)
			}
		}
		b.kill()
		os.RemoveAll(dir)
	})
	return b
}

func (b *bench) start() {
	exe, _ := os.Executable()
	b.cmd = exec.Command(exe, "test-worker", b.root, b.sock, b.pub)
	b.cmd.Stderr = os.Stderr
	if err := b.cmd.Start(); err != nil {
		b.t.Fatal(err)
	}
	for range 200 {
		if c, err := rpc.Unix(b.sock)(context.Background()); err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.t.Fatal("the worker does not start")
}

func (b *bench) kill() {
	_ = b.cmd.Process.Kill()
	_ = b.cmd.Wait()
}

func (b *bench) stream(person, op string, in any) *rpc.Call {
	b.t.Helper()
	p, _ := json.Marshal(in)
	tk, err := b.issuer.Issue(ticket.Claims{Audience: "worker", Op: op, Account: "me", Person: person}, p)
	if err != nil {
		b.t.Fatal(err)
	}
	c, err := rpc.Open(context.Background(), rpc.Unix(b.sock), rpc.Request{Op: op, Ticket: tk, Params: p})
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(c.Close)
	return c
}

func call[Out any](b *bench, person, op string, in any) (out Out, err error) {
	c := b.stream(person, op, in)
	defer c.Close()
	raw, err := c.Result()
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func (b *bench) open(person string, change ...func(*OpenIn)) keep.Info {
	b.t.Helper()
	in := OpenIn{Limit: 32, Lines: 10_000, KeepMs: 3_600_000, Shell: "/bin/sh", Cols: 80, Rows: 24}
	for _, fn := range change {
		fn(&in)
	}
	i, err := call[keep.Info](b, person, "term.open", in)
	if err != nil {
		b.t.Fatal(err)
	}
	return i
}

type screen struct {
	c    *rpc.Call
	out  []byte
	next uint64
	last keep.Info
	att  *keep.Attached
	sent uint64
	err  error
}

func (b *bench) attach(person, id string, from *uint64) *screen {
	return &screen{c: b.stream(person, "term.attach", AttachIn{ID: id, Client: "c", From: from, Cols: 80, Rows: 24, Visible: true})}
}

func (s *screen) step() bool {
	f, err := s.c.Recv()
	if err != nil {
		s.err = err
		return false
	}
	switch f.Data[0] {
	case keep.KBytes:
		at := binary.BigEndian.Uint64(f.Data[1:])
		s.out = append(s.out, f.Data[9:]...)
		s.next = at + uint64(len(f.Data)-9)
		_ = s.c.Send(keep.Control{Ack: &s.next})
	case keep.KJSON:
		var m keep.Message
		_ = json.Unmarshal(f.Data[1:], &m)
		if m.Attached != nil {
			s.att, s.last, s.next, s.sent = m.Attached, m.Attached.Info, m.Attached.From, m.Attached.InputAt
		}
		if m.Info != nil {
			s.last = *m.Info
		}
	}
	return true
}

func (s *screen) until(t testing.TB, text string) {
	t.Helper()
	w := time.AfterFunc(40*time.Second, s.c.Close)
	defer w.Stop()
	for !bytes.Contains(s.out, []byte(text)) {
		if !s.step() {
			t.Fatalf("no %q in %q: %v", text, s.out, s.err)
		}
	}
}

func (s *screen) typ(text string) {
	// Only after the first message it is known at which position typing goes on.
	for s.att == nil && s.step() {
	}
	b := binary.BigEndian.AppendUint64([]byte{keep.KBytes}, s.sent)
	_, _ = s.c.Write(append(b, text...))
	s.sent += uint64(len(text))
}

// The worker is killed while a program runs. The next one finds the shell, and
// the viewer continues where it was.
func TestTRM03_T01_WorkerKilled(t *testing.T) {
	b := newBench(t)
	i := b.open("anna")
	s := b.attach("anna", i.ID, nil)
	for s.att == nil {
		s.step()
	}
	s.typ("n=0; while [ $n -lt 40 ]; do n=$((n+1)); echo tick $n; sleep 0.05; done; echo fin''ished\n")
	s.until(t, "tick 5\r\n")
	b.kill()
	for s.step() {
	}
	time.Sleep(300 * time.Millisecond)
	b.start()
	l, err := call[ListOut](b, "anna", "term.list", struct{}{})
	if err != nil || len(l.Shells) != 1 || l.Shells[0].ID != i.ID || l.Shells[0].State != keep.Running {
		t.Fatalf("%+v %v", l, err)
	}
	again := b.attach("anna", i.ID, &s.next)
	again.until(t, "finished")
	if again.att.Reset {
		t.Fatal("the view had to begin again")
	}
	whole := string(s.out) + string(again.out)
	at := 0
	for n := range 40 {
		mark := "tick " + itoa(n+1) + "\r\n"
		if strings.Count(whole, mark) != 1 {
			t.Fatalf("%q appears %d times", mark, strings.Count(whole, mark))
		}
		if p := strings.Index(whole, mark); p < at {
			t.Fatal("wrong order")
		} else {
			at = p
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

// A shell of one person does not exist for another one, even if both share the
// Linux account.
func TestTRM03_OtherPerson(t *testing.T) {
	b := newBench(t)
	i := b.open("anna")
	for _, op := range []string{"term.info", "term.end"} {
		if _, err := call[keep.Info](b, "ben", op, IDIn{i.ID}); code(err) != "NOT-FOUND" {
			t.Fatalf("%s: %v", op, err)
		}
	}
	s := b.attach("ben", i.ID, nil)
	for s.step() {
	}
	if code(s.err) != "NOT-FOUND" || s.att != nil {
		t.Fatalf("%v %+v", s.err, s.att)
	}
	if l, _ := call[ListOut](b, "ben", "term.list", struct{}{}); len(l.Shells) != 0 {
		t.Fatalf("%+v", l)
	}
	if _, err := call[keep.Info](b, "anna", "term.info", IDIn{"../" + i.ID}); code(err) != "NOT-FOUND" {
		t.Fatal(err)
	}
	st, err := os.Stat(b.root)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatal(st.Mode(), err)
	}
}

func TestTRM01_T03_Limit(t *testing.T) {
	b := newBench(t)
	three := func(in *OpenIn) { in.Limit = 3 }
	for range 3 {
		b.open("anna", three)
	}
	_, err := call[keep.Info](b, "anna", "term.open", OpenIn{Limit: 3, Lines: 1000, KeepMs: 1000})
	if f := fault.From(err); f.Code != "TRM-01-E2" || !strings.HasPrefix(f.Message, "You have 3 shells open") {
		t.Fatal(err)
	}
	l, _ := call[ListOut](b, "anna", "term.list", struct{}{})
	if _, err := call[keep.Info](b, "anna", "term.end", IDIn{l.Shells[0].ID}); err != nil {
		t.Fatal(err)
	}
	b.open("anna", three)
}

func TestTRM01_T07_UnfittingValues(t *testing.T) {
	b := newBench(t)
	file := filepath.Join(filepath.Dir(b.root), "file")
	_ = os.WriteFile(file, nil, 0o600)
	for _, in := range []OpenIn{
		{Folder: "relative"}, {Folder: "/no/such/folder"}, {Folder: "/tmp/../etc"}, {Shell: "/bin/ls"}, {Shell: "sh"},
	} {
		in.Limit, in.Lines, in.KeepMs = 32, 1000, 1000
		if _, err := call[keep.Info](b, "anna", "term.open", in); code(err) != "INVALID" {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	if usable("/usr/sbin/nologin") || usable("/bin/false") || !usable("/bin/sh") {
		t.Fatal("wrong shells are allowed")
	}
}

// After a restart of the server the output is readable and the reason is named.
func TestTRM03_T02_ServerRestarted(t *testing.T) {
	b := newBench(t)
	i := b.open("anna", func(in *OpenIn) { in.Folder = "/tmp" })
	s := b.attach("anna", i.ID, nil)
	for s.att == nil {
		s.step()
	}
	s.typ("echo wo''rk\n")
	s.until(t, "work")
	time.Sleep(1500 * time.Millisecond) // written to the disk after a second of rest
	dir := filepath.Join(b.root, i.ID)
	was, _ := keep.ReadInfo(dir)
	_ = syscall.Kill(was.KeeperPid, syscall.SIGKILL)
	time.Sleep(200 * time.Millisecond)
	was.Boot = "another start"
	_ = keep.WriteInfo(dir, was)
	got, err := call[keep.Info](b, "anna", "term.info", IDIn{i.ID})
	if err != nil || got.State != keep.Ended || got.Reason != keep.ByRestart || !got.EndedAt.Equal(keep.BootTime()) {
		t.Fatalf("%+v %v", got, err)
	}
	again := b.attach("anna", i.ID, nil)
	for again.step() {
	}
	if !errors.Is(again.err, io.EOF) || !bytes.Contains(again.out, []byte("work")) || again.last.Reason != keep.ByRestart {
		t.Fatalf("%v %q %+v", again.err, again.out, again.last)
	}
}

func TestTRM03_KeeperLost(t *testing.T) {
	b := newBench(t)
	i := b.open("anna")
	w := b.stream("anna", "term.watch", struct{}{})
	next := func() WatchOut {
		f, err := w.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var o WatchOut
		_ = json.Unmarshal(f.Message, &o)
		return o
	}
	if o := next(); o.Shell.ID != i.ID || o.Shell.State != keep.Running {
		t.Fatalf("%+v", o)
	}
	was, _ := keep.ReadInfo(filepath.Join(b.root, i.ID))
	_ = syscall.Kill(was.KeeperPid, syscall.SIGKILL)
	for {
		if o := next(); o.Shell.State == keep.Ended {
			if o.Shell.Reason != keep.ByLoss {
				t.Fatalf("%+v", o)
			}
			break
		}
	}
	// A shell that is opened later is watched as well.
	j := b.open("anna")
	for o := next(); o.Shell.ID != j.ID; o = next() {
	}
	if _, err := call[keep.Info](b, "anna", "term.end", IDIn{j.ID}); err != nil {
		t.Fatal(err)
	}
	for {
		if o := next(); o.Shell.State == keep.Ended {
			if o.Shell.Reason != keep.ByPerson {
				t.Fatalf("%+v", o)
			}
			return
		}
	}
}

func TestTRM06_T05_Picture(t *testing.T) {
	b := newBench(t)
	dir := filepath.Join(filepath.Dir(b.root), "it's here")
	_ = os.Mkdir(dir, 0o755)
	i := b.open("anna", func(in *OpenIn) { in.Folder = safefs.Name(dir) })
	c := b.stream("anna", "term.picture", PictureIn{ID: i.ID, Type: "image/png"})
	_, _ = c.Write([]byte("not really a picture"))
	_ = c.CloseSend()
	f, err := c.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var o PictureOut
	_ = json.Unmarshal(f.Message, &o)
	got, err := os.ReadFile(string(o.Path))
	if err != nil || string(got) != "not really a picture" || !strings.HasPrefix(o.Insert, `'`) || !strings.Contains(o.Insert, `it'\''s here/pasted-`) {
		t.Fatalf("%+v %q %v", o, got, err)
	}
	c = b.stream("anna", "term.picture", PictureIn{ID: i.ID, Type: "text/html"})
	if _, err := c.Result(); code(err) != "INVALID" {
		t.Fatal(err)
	}
}

func TestTRM01_T09_OpeningTime(t *testing.T) {
	b := newBench(t)
	var worst time.Duration
	for range 10 {
		at := time.Now()
		i := b.open("anna")
		s := b.attach("anna", i.ID, nil)
		for len(s.out) == 0 && s.step() {
		}
		worst = max(worst, time.Since(at))
	}
	t.Logf("from the wish to the first output: at most %v", worst)
}

func TestTidy(t *testing.T) {
	b := newBench(t)
	i := b.open("anna")
	_, _ = call[keep.Info](b, "anna", "term.end", IDIn{i.ID})
	s := newShells(b.root)
	s.clean(time.Now())
	if _, _, err := s.find("anna", i.ID); err != nil {
		t.Fatal("removed too early")
	}
	s.clean(time.Now().Add(25 * time.Hour))
	if _, err := os.Stat(s.dir(i.ID)); err == nil {
		t.Fatal("still there")
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{"/a/b.png": "/a/b.png", "/a b": "'/a b'", "/it's": `'/it'\''s'`, "/$(rm)": "'/$(rm)'", "/a\x03": "", "/ü": "'/ü'"} {
		if got := quote(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
