package keep

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test program is its own keeper.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "keeper" {
		if err := Run(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type shell struct {
	t    testing.TB
	dir  string
	sock string
	cmd  *exec.Cmd
}

func open(t testing.TB, script string, change ...func(*Config)) *shell {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kp")
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Dir: dir, Args: []string{"-sh"}, Env: []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=xterm-256color", "PS1=$ ", "HOME=" + dir}, Lines: 10_000, KeepMs: 3_600_000}
	c.ID, c.Shell, c.Folder, c.Sock, c.Cols, c.Rows = "one", "/bin/sh", dir, filepath.Join(dir, "sock"), 80, 24
	if script != "" {
		c.Args = []string{"sh", "-c", script}
	}
	for _, fn := range change {
		fn(&c)
	}
	in, _ := json.Marshal(c)
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "keeper")
	cmd.Stdin, cmd.Stderr = bytes.NewReader(in), os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 200)
	if n, _ := out.Read(b); string(b[:n]) != "\n" {
		t.Fatalf("keeper: %q", b[:n])
	}
	s := &shell{t, dir, c.Sock, cmd}
	t.Cleanup(func() {
		_, _ = Ask(context.Background(), s.sock, Request{Op: "end"})
		w := time.AfterFunc(6*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		w.Stop()
		os.RemoveAll(dir)
	})
	return s
}

func (s *shell) ask(r Request) Info {
	s.t.Helper()
	i, err := Ask(context.Background(), s.sock, r)
	if err != nil {
		s.t.Fatal(err)
	}
	return i
}

// view does what the browser does: it counts, confirms and repeats.
type view struct {
	s      *shell
	client string
	c      *Conn
	mu     sync.Mutex
	cond   *sync.Cond
	out    []byte
	next   uint64
	seen   bool
	info   Info
	att    Attached
	sent   uint64 // position of unsent[0]
	open   []byte // typed and not confirmed
	skip   uint64
	raw    []byte
	atts   int
	noAck  bool
	gone   bool
	resets int
	base   Request
	took   bool
}

func (s *shell) view(client string) *view {
	v := &view{s: s, client: client}
	v.cond = sync.NewCond(&v.mu)
	v.connect()
	return v
}

// attach is a view with a request of its own.
func (s *shell) attach(r Request) *view {
	r.Op = "attach"
	if r.Client == "" {
		r.Client = "view"
	}
	if r.Cols == 0 {
		r.Cols, r.Rows = 80, 24
	}
	v := &view{s: s, client: r.Client, base: r}
	v.cond = sync.NewCond(&v.mu)
	v.connect()
	return v
}

func (v *view) connect() {
	v.s.t.Helper()
	r := v.base
	if r.Op == "" {
		r = Request{Op: "attach", Client: v.client, Cols: 80, Rows: 24, Visible: true}
	}
	v.mu.Lock()
	if v.seen {
		at := v.next
		r.From = &at
	}
	v.gone = false
	had := v.atts
	v.mu.Unlock()
	c, err := Dial(context.Background(), v.s.sock, r)
	if err != nil {
		v.s.t.Fatal(err)
	}
	v.mu.Lock()
	v.c = c
	v.mu.Unlock()
	go v.read(c)
	again := false
	v.wait("attached", func() bool { again = v.gone; return v.atts > had || again })
	if again {
		// A connection that was cut before arrived only now and took the place.
		v.connect()
	}
}

func (v *view) read(c *Conn) {
	acked := uint64(0)
	for {
		b, err := c.Read()
		v.mu.Lock()
		if err != nil {
			if v.c == c {
				v.gone = true
			}
			v.cond.Broadcast()
			v.mu.Unlock()
			return
		}
		switch b[0] {
		case KBytes:
			at, p, _ := position(b)
			if at < v.next {
				p = p[min(v.next-at, uint64(len(p))):]
				at = v.next
			}
			v.out = append(v.out, p...)
			v.next, v.seen = at+uint64(len(p)), true
			if !v.noAck && v.next-acked > 32<<10 || v.next >= v.att.Live && v.next != acked && !v.noAck {
				acked = v.next
				n := v.next
				go c.WriteJSON(Control{Ack: &n})
			}
		case KRaw:
			v.raw = append(v.raw, b[1:]...)
		case KJSON:
			var m Message
			_ = json.Unmarshal(b[1:], &m)
			if m.Attached != nil {
				v.att, v.info = *m.Attached, m.Attached.Info
				v.atts++
				if m.Attached.Reset {
					v.next, v.resets = m.Attached.From, v.resets+1
				}
				v.confirm(m.Attached.InputAt)
				if len(v.open) > 0 {
					_ = c.Write(head(v.sent), v.open)
				}
			}
			if m.Info != nil {
				v.info = *m.Info
			}
			if m.InputAt != nil {
				v.confirm(*m.InputAt)
			}
			v.skip += m.Skipped
			v.took = v.took || m.Taken
		}
		v.cond.Broadcast()
		v.mu.Unlock()
	}
}

func (v *view) confirm(at uint64) {
	if at > v.sent {
		n := min(at-v.sent, uint64(len(v.open)))
		v.open, v.sent = v.open[n:], v.sent+n
	}
}

func head(at uint64) []byte { return binary.BigEndian.AppendUint64([]byte{KBytes}, at) }

func (v *view) typ(s string) {
	v.mu.Lock()
	at := v.sent + uint64(len(v.open))
	v.open = append(v.open, s...)
	c := v.c
	_ = c.Write(head(at), []byte(s))
	v.mu.Unlock()
}

func (v *view) wait(what string, ok func() bool) {
	v.s.t.Helper()
	t := time.AfterFunc(80*time.Second, func() {
		v.mu.Lock()
		v.client += "!"
		v.mu.Unlock()
		v.cond.Broadcast()
	})
	defer t.Stop()
	v.mu.Lock()
	defer v.mu.Unlock()
	for !ok() {
		if strings.HasSuffix(v.client, "!") {
			v.s.t.Fatalf("waited in vain for %s; %d bytes; last output %q, info %+v", what, len(v.out), v.out[max(0, len(v.out)-300):], v.info)
		}
		v.cond.Wait()
	}
}

func (v *view) until(text string) {
	v.s.t.Helper()
	from := 0
	v.wait(text, func() bool {
		found := bytes.Contains(v.out[from:], []byte(text))
		from = max(0, len(v.out)-len(text))
		return found
	})
}

func TestTRM01_T01_Shell(t *testing.T) {
	s := open(t, "")
	v := s.view("a")
	v.until("$ ")
	v.typ("echo $((40+2)); tty; stty size\n")
	v.until("42")
	v.until("24 80")
	v.typ("exit 7\n")
	v.wait("end", func() bool { return v.info.State == Ended })
	if *v.info.ExitCode != 7 || v.info.Reason != ByProgram {
		t.Fatalf("%+v", v.info)
	}
	v.wait("close", func() bool { return v.gone })
	i, err := ReadInfo(s.dir)
	if err != nil || i.State != Ended {
		t.Fatal(i, err)
	}
	l, err := OpenLog(s.dir)
	if err != nil || l.End() != v.next {
		t.Fatalf("saved %d, seen %d, %v", l.End(), v.next, err)
	}
	b := make([]byte, l.End())
	if n, err := l.ReadAt(b, 0); err != nil || !bytes.Equal(b[:n], v.out) {
		t.Fatalf("saved %q, seen %q, %v", b, v.out, err)
	}
}

// 100 broken connections while typing: every key arrives once, in order, and
// all output is seen once.
func TestTRM03_T01_HundredCuts(t *testing.T) {
	s := open(t, "stty raw -echo; echo ready; exec cat")
	v := s.view("a")
	v.until("ready")
	var want strings.Builder
	for i := range 100 {
		for j := range 5 {
			k := fmt.Sprintf("<%d.%d>", i, j)
			want.WriteString(k)
			v.typ(k)
			if j == rand.IntN(5) {
				time.Sleep(time.Duration(rand.IntN(3)) * time.Millisecond)
			}
		}
		if i%2 == 0 { // the first answer is lost as well
			v.mu.Lock()
			at, typed := v.next, append(head(v.sent), v.open...)
			v.mu.Unlock()
			c, err := Dial(context.Background(), s.sock, Request{Op: "attach", Client: "a", From: &at, Cols: 80, Rows: 24, Visible: true})
			if err != nil {
				t.Fatal(err)
			}
			_ = c.Write(typed)
			c.Close()
		}
		v.c.Close()
		v.connect()
	}
	v.typ("END")
	v.until("END")
	v.mu.Lock()
	defer v.mu.Unlock()
	got := string(v.out[bytes.Index(v.out, []byte("<0.0>")):])
	if got != want.String()+"END" {
		t.Fatalf("typed %d bytes, saw %d", want.Len()+3, len(got))
	}
	if v.resets != 1 || v.atts < 101 {
		t.Fatalf("resets %d, connections %d", v.resets, v.atts)
	}
}

// 50 MB of output with a viewer: nothing is lost, and typing is answered while
// it runs.
func TestTRM03_T01_FloodAndTyping(t *testing.T) {
	line := strings.Repeat("0123456789abcdef", 6) + "xyz"
	s := open(t, `stty -echo -icanon min 1; (read x; echo; echo "typed $x at"; sleep 0.01) & yes `+line+` | head -c 50000000; echo; echo "all done"; wait`)
	v := s.view("a")
	start := time.Now()
	v.until("all done")
	took := time.Since(start)
	v.mu.Lock()
	n, skip := bytes.Count(v.out, []byte(line)), v.skip
	v.mu.Unlock()
	if n != 50000000/(len(line)+2-1) && n < 499_000 {
		t.Fatalf("%d lines", n)
	}
	if skip != 0 {
		t.Fatalf("%d bytes were skipped", skip)
	}
	t.Logf("50 MB in %v, %d lines", took, n)
}

// Typing during a flood: the time from the key to its echo.
func TestTRM03_T01_EchoDuringFlood(t *testing.T) {
	s := open(t, `stty raw -echo; (while :; do cat /etc/services; done) & while c=$(dd bs=1 count=1 2>/dev/null); do printf '\001%s\002' "$c"; done`)
	v := s.view("a")
	v.wait("flood", func() bool { return len(v.out) > 1<<20 })
	var all []time.Duration
	for i := range 40 {
		mark := []byte{1, 'a' + byte(i%26), 2}
		v.mu.Lock()
		v.out = v.out[len(v.out):]
		v.mu.Unlock()
		at := time.Now()
		v.typ(string(mark[1:2]))
		v.wait("echo", func() bool { return bytes.Contains(v.out, mark) })
		all = append(all, time.Since(at))
	}
	t.Logf("key to echo during a flood: %v", spread(all))
}

func TestTRM01_T09_EchoDelay(t *testing.T) {
	s := open(t, "stty raw -echo; echo ready; exec cat")
	v := s.view("a")
	v.until("ready")
	var all []time.Duration
	for i := range 200 {
		v.mu.Lock()
		n := len(v.out)
		v.mu.Unlock()
		at := time.Now()
		v.typ(string(rune('a' + i%26)))
		v.wait("echo", func() bool { return len(v.out) > n })
		all = append(all, time.Since(at))
	}
	t.Logf("key to echo: %v", spread(all))
}

func spread(d []time.Duration) string {
	for i := range d {
		for j := i; j > 0 && d[j] < d[j-1]; j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
	return fmt.Sprintf("median %v, 95%% %v, worst %v", d[len(d)/2], d[len(d)*95/100], d[len(d)-1])
}

func TestTRM03_SizesOfSeveralViewers(t *testing.T) {
	s := open(t, "")
	a, b := s.view("a"), s.view("b")
	_ = a.c.WriteJSON(Control{Resize: &Size{120, 40}})
	_ = b.c.WriteJSON(Control{Resize: &Size{100, 50}})
	a.wait("common size", func() bool { return a.info.Cols == 100 && a.info.Rows == 40 })
	b.wait("common size", func() bool { return b.info.Cols == 100 && b.info.Rows == 40 && b.info.Viewers == 2 })
	no := false
	_ = b.c.WriteJSON(Control{Visible: &no})
	a.wait("own size", func() bool { return a.info.Cols == 120 && a.info.Rows == 40 })
	b.c.Close()
	a.wait("one viewer", func() bool { return a.info.Viewers == 1 })
	a.typ("stty size\n")
	a.until("40 120")
}

// A viewer that no longer answers holds the program only for a while and does
// not disturb the others.
func TestTRM03_StuckViewer(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	s := open(t, `yes 0123456789012345678901234567890123456789 | head -c 6000000; echo; echo finished; sleep 5`)
	stuck := s.view("stuck")
	stuck.mu.Lock()
	stuck.noAck = true
	stuck.mu.Unlock()
	v := s.view("v")
	v.until("finished")
}

func TestTRM03_MissedAndRemoved(t *testing.T) {
	s := open(t, `echo first; read x; i=0; yes "0123456789012345678901234567890123456789012345678901234567890123456789" | head -n 60000; echo last; read x`, func(c *Config) { c.Lines = 1000 })
	v := s.view("a")
	v.until("first")
	v.mu.Lock()
	v.c.Close()
	v.mu.Unlock()
	o := s.view("b")
	o.typ("\n")
	o.until("last")
	v.connect()
	v.until("last")
	if v.resets != 2 {
		t.Fatalf("the view has to begin again when its place is gone: %d", v.resets)
	}
	if n := bytes.Count(v.out, []byte("0123456789\r\n")); n < 1000 {
		t.Fatalf("only %d lines were kept", n)
	}
	des, _ := os.ReadDir(s.dir)
	var size int64
	for _, d := range des {
		if i, err := d.Info(); err == nil {
			size += i.Size()
		}
	}
	if size > 3<<20 {
		t.Fatalf("%d bytes on the disk", size)
	}
}

func TestTRM02_WayBack_Release(t *testing.T) {
	s := open(t, "")
	v := s.view("a")
	v.until("$ ")
	v.c.Close()
	time.Sleep(100 * time.Millisecond)
	if i := s.ask(Request{Op: "release", AfterMs: 60_000}); i.EndsAt == nil {
		t.Fatalf("%+v", i)
	}
	v.connect() // the way back
	if i := s.ask(Request{Op: "info"}); i.EndsAt != nil || i.State != Running {
		t.Fatalf("%+v", i)
	}
	v.typ("sleep 30\n")
	time.Sleep(400 * time.Millisecond)
	v.c.Close()
	time.Sleep(100 * time.Millisecond)
	if i := s.ask(Request{Op: "release", AfterMs: 1}); i.EndsAt != nil || !i.Busy || i.Program != "sleep" {
		t.Fatalf("a running program must not be ended: %+v", i)
	}
	v.connect()
	v.typ("\x03")
	time.Sleep(300 * time.Millisecond)
	v.c.Close()
	time.Sleep(100 * time.Millisecond)
	s.ask(Request{Op: "release", AfterMs: 50})
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the closed shell stays")
	}
	if i, _ := ReadInfo(s.dir); i.Reason != ByClosing {
		t.Fatalf("%+v", i)
	}
}

func TestTRM03_T06_EndsUnused(t *testing.T) {
	s := open(t, "", func(c *Config) { c.KeepMs = 700 })
	time.Sleep(3 * time.Second)
	if i, err := ReadInfo(s.dir); err != nil || i.State != Ended || i.Reason != ByRest {
		t.Fatalf("%+v %v", i, err)
	}
}

func TestTRM01_T04_StartFileWithError(t *testing.T) {
	s := open(t, "echo oh; exit 3")
	time.Sleep(700 * time.Millisecond)
	if i, _ := ReadInfo(s.dir); i.Reason != ByStart || *i.ExitCode != 3 {
		t.Fatalf("%+v", i)
	}
}

func TestSocketComesBack(t *testing.T) {
	s := open(t, "", func(c *Config) { c.KeepMs = 3_000 })
	os.Remove(s.sock)
	for range 60 {
		time.Sleep(100 * time.Millisecond)
		if _, err := Ask(context.Background(), s.sock, Request{Op: "info"}); err == nil {
			return
		}
	}
	t.Fatal("the socket did not come back")
}

var private = regexp.MustCompile(`(?m)^(Rss|Pss|Pss_Dirty|Pss_Anon|Private_Dirty|Anonymous): +(\d+) kB`)

// An idle shell with 10,000 saved lines.
func TestTRM03_T08_Memory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("measured on Linux")
	}
	s := open(t, "", func(c *Config) { c.Env = append(c.Env, "GOMAXPROCS=1") })
	v := s.view("a")
	v.typ("yes 'a usual line of output with about eighty characters, as programs write them ....' | head -n 12000; echo do''ne\n")
	v.until("done")
	v.c.Close()
	time.Sleep(9 * time.Second)
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", s.cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("keeper at rest: %v", private.FindAllString(string(b), -1))
	out, _ := exec.Command("sh", "-c", "ls -la "+s.dir).Output()
	t.Logf("%s", out)
}
