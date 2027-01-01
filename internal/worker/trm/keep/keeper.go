package keep

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// Config is what the worker writes to the standard input of a new keeper.
type Config struct {
	Info
	Dir    string   `json:"dir"` // folder of the shell: info.json, output, socket
	Args   []string `json:"args"`
	Env    []string `json:"env"`
	Lines  int      `json:"lines"`
	KeepMs int64    `json:"keepMs"`
	// Start is typed at the first prompt.
	Start string `json:"start,omitempty"`
	// Tag comes back with the result of Start.
	Tag string `json:"tag,omitempty"`
	// Past is where commands are remembered; nil: they are not.
	Past *Past `json:"past,omitempty"`
}

type Past struct {
	Dir string `json:"dir"`
	Key []byte `json:"key"`
}

const (
	window   = 256 << 10 // output on its way to a viewer
	holdAt   = 512 << 10 // a visible viewer this far behind slows the program down
	holdFor  = 10 * time.Second
	inputMax = 4 << 20
	clients  = 64
	quiet    = 1 * time.Second
	restful  = 5 * time.Second
	early    = 5 * time.Second // an end this soon with an error blames the start files
)

type client struct {
	got  uint64
	used time.Time
}

type item struct {
	at   uint64 // sent when the output has arrived here
	kind string
	body []byte
}

type viewer struct {
	conn     *Conn
	client   string
	size     Size
	visible  bool
	pos, ack uint64
	moved    time.Time // last progress
	live     uint64
	fresh    bool
	queue    []item
	inputAt  bool // the client has to be told
	fit      string
	record   bool
	taken    bool // another view took over; this one is told and closed
}

type keeper struct {
	mu   sync.Mutex
	cond *sync.Cond

	dir      string
	info     Info
	keep     time.Duration
	log      *Log
	tty      *os.File
	cmd      *exec.Cmd
	viewers  map[*viewer]struct{}
	watchers map[chan struct{}]struct{}
	clients  map[string]*client
	input    []byte
	typed    bool
	lastOut  time.Time
	dirty    bool // info.json is old
	rested   bool
	holding  bool
	over     bool
	reason   string
	l        net.Listener
	kick     chan struct{}
	heed     heed
}

// Run is the whole life of a keeper. It reads its Config from in and answers
// with one line on out: empty when the shell runs, or what went wrong.
func Run(ctx context.Context, in io.Reader, out io.WriteCloser) error {
	debug.SetGCPercent(25)
	// SIGHUP is caught and not ignored, because ignoring it would be inherited
	// by the shell and everything in it.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	syscall.Umask(0o022)

	var c Config
	err := json.NewDecoder(in).Decode(&c)
	var k *keeper
	if err == nil {
		k, err = start(c)
	}
	if err != nil {
		fmt.Fprintln(out, strings.ReplaceAll(err.Error(), "\n", " "))
		out.Close()
		return err
	}
	fmt.Fprintln(out)
	out.Close()
	return k.run(ctx, hup)
}

func start(c Config) (*keeper, error) {
	k := &keeper{dir: c.Dir, info: c.Info, keep: time.Duration(c.KeepMs) * time.Millisecond, viewers: map[*viewer]struct{}{},
		watchers: map[chan struct{}]struct{}{}, clients: map[string]*client{}, kick: make(chan struct{}, 1)}
	k.cond = sync.NewCond(&k.mu)
	now := time.Now().UTC()
	k.info.V, k.info.State, k.info.StartedAt, k.info.ActiveAt, k.info.KeeperPid, k.info.Boot, k.info.Kills = 1, Running, now, now, os.Getpid(), BootID(), MemoryKills()
	k.info.Cols, k.info.Rows = clamp(c.Cols, c.Rows)
	k.lastOut = now
	k.log = NewLog(c.Dir, c.Lines)
	k.heed.begin(k, c)
	if err := k.listen(); err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{Path: c.Shell, Args: c.Args, Env: c.Env, Dir: c.Folder}
	tty, err := pty.StartWithAttrs(cmd, &pty.Winsize{Cols: uint16(k.info.Cols), Rows: uint16(k.info.Rows)}, &syscall.SysProcAttr{Setsid: true, Setctty: true})
	if err != nil {
		k.l.Close()
		return nil, err
	}
	k.tty, k.cmd = loose(tty), cmd
	k.info.Pid = cmd.Process.Pid
	k.info.Program = filepath.Base(c.Shell)
	_ = k.save() // a full disk is no reason not to have a shell
	return k, nil
}

func clamp(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return min(max(cols, 10), 1000), min(max(rows, 2), 500)
}

func (k *keeper) listen() error {
	_ = os.Remove(k.info.Sock)
	l, err := net.Listen("unix", k.info.Sock)
	if err != nil {
		return err
	}
	if err := os.Chmod(k.info.Sock, 0o600); err != nil {
		l.Close()
		return err
	}
	k.l = l
	return nil
}

func (k *keeper) run(ctx context.Context, hup <-chan os.Signal) error {
	go k.accept(k.l)
	go k.typist()
	go k.minder()
	go k.heed.remember()
	go func() { // the worker cannot reach the socket
		for range hup {
			k.poke()
		}
	}()
	read := make(chan struct{})
	go func() { defer close(read); k.reader() }()
	stop := context.AfterFunc(ctx, func() { k.end(ByStop, 2*time.Second) })
	defer stop()

	_ = k.cmd.Wait()
	// Programs in the background can hold the line open for ever. What the
	// shell has written until now is still read.
	k.drain(read)
	k.finish()
	// Viewers receive the rest of the output and the result.
	k.mu.Lock()
	t := time.AfterFunc(10*time.Second, func() {
		k.mu.Lock()
		clear(k.viewers)
		k.mu.Unlock()
		k.cond.Broadcast()
	})
	for len(k.viewers) > 0 {
		k.cond.Wait()
	}
	k.mu.Unlock()
	t.Stop()
	time.Sleep(50 * time.Millisecond) // for the watchers
	k.l.Close()
	_ = os.Remove(k.info.Sock)
	return nil
}

func (k *keeper) drain(read chan struct{}) {
	for {
		k.mu.Lock()
		at := k.log.End()
		k.mu.Unlock()
		select {
		case <-read:
			return
		case <-time.After(150 * time.Millisecond):
		}
		k.mu.Lock()
		same := at == k.log.End() && !k.holding
		k.mu.Unlock()
		if same {
			_ = k.tty.Close()
			return
		}
	}
}

func (k *keeper) finish() {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now().UTC()
	i := &k.info
	i.State, i.EndedAt, i.Reason, i.Busy, i.EndsAt, i.Overdue = Ended, &now, k.reason, false, nil, false
	st := k.cmd.ProcessState
	if st != nil {
		code := st.ExitCode()
		if w, ok := st.Sys().(syscall.WaitStatus); ok && w.Signaled() {
			i.Signal, code = signalName(w.Signal()), 128+int(w.Signal())
			if w.Signal() == syscall.SIGKILL && i.Reason == "" && MemoryKills() > k.info.Kills {
				i.Reason = ByMemory
			}
		}
		i.ExitCode = &code
		if i.Reason == "" && code != 0 && !k.typed && now.Sub(i.StartedAt) < early {
			i.Reason = ByStart
		}
	}
	if i.Reason == "" {
		i.Reason = ByProgram
	}
	for more := true; more; {
		more = k.log.Rest()
	}
	k.log.Close()
	k.ringAtEnd()
	close(k.heed.past)
	k.over = true
	_ = k.save()
	k.changed()
}

func (k *keeper) save() error {
	k.dirty = false
	return WriteInfo(k.dir, k.info)
}

// WriteInfo stores info.json of a shell in one step.
func WriteInfo(dir string, i Info) error {
	b, err := json.Marshal(i)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, "info.json")
	if err := os.WriteFile(p+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".new", p)
}

// ---- output ----------------------------------------------------------------

func (k *keeper) reader() {
	buf := make([]byte, MaxPiece)
	for {
		k.mu.Lock()
		for k.held() {
			k.cond.Wait()
		}
		k.mu.Unlock()
		n, err := k.tty.Read(buf)
		if n > 0 {
			k.mu.Lock()
			now := time.Now()
			for v := range k.viewers {
				if v.ack >= k.log.End() {
					v.moved = now // there was nothing to do before
				}
			}
			k.log.Append(buf[:n])
			woke := now.Sub(k.lastOut) > quiet
			k.listenTo(buf[:n], now)
			k.lastOut, k.info.ActiveAt, k.rested = now, now.UTC(), false
			k.mu.Unlock()
			k.cond.Broadcast()
			if woke {
				k.poke()
			}
		}
		if err != nil {
			return
		}
	}
}

// held reports whether the program has to wait for somebody who is looking.
// Whoever makes no progress for a while is no longer waited for; the output is
// saved for them.
func (k *keeper) held() bool {
	now := time.Now()
	k.holding = false
	for v := range k.viewers {
		if (v.visible || v.record) && k.log.End()-v.ack > holdAt && now.Sub(v.moved) < holdFor {
			k.holding = true
			time.AfterFunc(holdFor-now.Sub(v.moved)+10*time.Millisecond, k.cond.Broadcast)
			return true
		}
	}
	return false
}

func (k *keeper) serve(v *viewer) error {
	buf := make([]byte, bytesHead+MaxPiece)
	for {
		body, err := k.nextFor(v, buf)
		if err != nil || body == nil {
			return err
		}
		if err := v.conn.Write(body); err != nil {
			return err
		}
	}
}

// nextFor waits for something to send. nil without an error is the end.
func (k *keeper) nextFor(v *viewer, buf []byte) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for {
		if _, here := k.viewers[v]; !here {
			if v.taken {
				v.taken = false
				return message(Message{Taken: true}), nil
			}
			return nil, nil
		}
		if v.inputAt {
			v.inputAt = false
			at := k.clients[v.client].got
			return message(Message{InputAt: &at}), nil
		}
		if len(v.queue) > 0 && v.pos >= v.queue[0].at {
			b := v.queue[0].body
			v.queue = v.queue[1:]
			return b, nil
		}
		if s := k.log.Start(); v.pos < s {
			return k.jump(v, s, k.log.Pre(), s-v.pos), nil
		}
		lim := k.log.End()
		if v.fresh {
			if v.pos >= v.live {
				v.fresh = false
			} else if to, pre, ok := k.log.skipTo(v.pos); ok {
				return k.jump(v, to, pre, 0), nil
			} else if a := k.log.last().alt; a > v.pos {
				lim = min(lim, a)
			}
		}
		if len(v.queue) > 0 {
			lim = min(lim, v.queue[0].at)
		}
		if v.pos < lim && v.pos-min(v.ack, v.pos) < window {
			n, err := k.log.ReadAt(buf[bytesHead:bytesHead+min(MaxPiece, int(min(lim-v.pos, MaxPiece)))], v.pos)
			if err != nil || n == 0 {
				// The piece cannot be read. Go on with what is in memory.
				return k.jump(v, max(k.log.hotAt, v.pos+1), "", max(k.log.hotAt, v.pos+1)-v.pos), nil
			}
			buf[0] = KBytes
			binary.BigEndian.PutUint64(buf[1:], v.pos)
			v.pos += uint64(n)
			return buf[:bytesHead+n], nil
		}
		if k.over && v.pos >= k.log.End() && len(v.queue) == 0 {
			return nil, nil
		}
		k.cond.Wait()
	}
}

// jump continues at another position and prepares the screen for it. It is no
// sign of life, so it does not make the program wait for this viewer again.
func (k *keeper) jump(v *viewer, to uint64, pre string, lost uint64) []byte {
	v.pos, v.ack = to, to
	for i := range v.queue {
		v.queue[i].at = max(v.queue[i].at, to)
	}
	if lost > 0 {
		v.queue = append([]item{{at: to, body: message(Message{Skipped: lost})}}, v.queue...)
	}
	return append([]byte{KRaw}, "\x1b[!p\x1b[0m"+pre...)
}

func message(m Message) []byte {
	b, _ := json.Marshal(m)
	return append([]byte{KJSON}, b...)
}

// changed tells everybody about the present state, in order with the output.
func (k *keeper) changed() {
	k.info.Viewers = k.people()
	b := message(Message{Info: &k.info})
	at := k.log.End()
	for v := range k.viewers {
		if n := len(v.queue); n > 0 && v.queue[n-1].kind == "info" && v.queue[n-1].at == at {
			v.queue[n-1].body = b
		} else {
			v.queue = append(v.queue, item{at, "info", b})
		}
	}
	for w := range k.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
	k.cond.Broadcast()
}

// ---- input -----------------------------------------------------------------

// typist writes to the terminal. A program that does not read makes it wait,
// and nobody else.
func (k *keeper) typist() {
	for {
		k.mu.Lock()
		n := k.passes()
		for ; n == 0 && !k.over; n = k.passes() {
			k.cond.Wait()
		}
		if k.over {
			k.mu.Unlock()
			return
		}
		p := slices.Clone(k.input[:n])
		k.mu.Unlock()
		w, err := k.tty.Write(p)
		k.mu.Lock()
		k.input = k.input[w:]
		if len(k.input) == 0 {
			k.input = nil
		}
		if err != nil {
			k.input = nil
		}
		k.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// take accepts typed bytes exactly once: the client counts them, repeats what
// was not confirmed after a broken connection, and the repetition is left out.
func (k *keeper) take(v *viewer, at uint64, p []byte) {
	c := k.clients[v.client]
	v.inputAt = true
	if at > c.got {
		return // something before it is missing; the answer tells what
	}
	if done := c.got - at; done < uint64(len(p)) {
		p = p[done:]
	} else {
		return
	}
	n := uint64(min(len(p), inputMax-len(k.input)))
	k.input = append(k.input, k.allowed(p[:n])...)
	c.got += n
	k.typed = true
	k.info.ActiveAt = time.Now().UTC()
	k.poke()
}

// ---- connections -----------------------------------------------------------

func (k *keeper) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			if uid, err := peerUID(c); err != nil || uid != os.Getuid() {
				return
			}
			k.handle(NewConn(c))
		}()
	}
}

func (k *keeper) handle(c *Conn) {
	var r Request
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if c.ReadJSON(&r) != nil {
		return
	}
	_ = c.c.SetReadDeadline(time.Time{})
	switch r.Op {
	case "attach":
		k.attach(c, r)
		return
	case "watch":
		k.watch(c)
		return
	case "set":
		k.mu.Lock()
		if r.Name != nil {
			k.info.Name = *r.Name
		}
		if r.KeepMs > 0 {
			k.keep = time.Duration(r.KeepMs) * time.Millisecond
		}
		_ = k.save()
		k.changed()
		k.mu.Unlock()
	case "release":
		k.mu.Lock()
		k.look()
		if k.people() == 0 && !k.info.Busy && !k.over {
			t := time.Now().Add(time.Duration(r.AfterMs) * time.Millisecond).UTC()
			k.info.EndsAt = &t
			k.changed()
			k.poke()
		}
		k.mu.Unlock()
	case "end":
		reason := r.Reason
		if reason == "" {
			reason = ByPerson
		}
		switch {
		case r.Now:
			k.end(reason, 0)
		case r.Polite:
			k.end(reason, -1)
		default:
			k.end(reason, 3*time.Second)
		}
	case "info":
	case "bell", "type", "extend":
		k.mu.Lock()
		k.look()
		no := k.order(r)
		k.mu.Unlock()
		k.cond.Broadcast()
		if no != "" {
			_ = c.WriteJSON(Message{Error: no})
			return
		}
	default:
		_ = c.WriteJSON(Message{Error: "unknown request"})
		return
	}
	k.mu.Lock()
	k.look()
	i := k.info
	k.mu.Unlock()
	_ = c.WriteJSON(Message{Info: &i})
}

func (k *keeper) watch(c *Conn) {
	w := make(chan struct{}, 1)
	w <- struct{}{}
	k.mu.Lock()
	k.watchers[w] = struct{}{}
	k.mu.Unlock()
	defer func() { k.mu.Lock(); delete(k.watchers, w); k.mu.Unlock() }()
	gone := make(chan struct{})
	go func() { defer close(gone); _, _ = c.Read() }()
	for {
		select {
		case <-gone:
			return
		case <-w:
		}
		k.mu.Lock()
		i, over := k.info, k.over
		k.mu.Unlock()
		if c.WriteJSON(Message{Info: &i}) != nil || over {
			return
		}
	}
}

func (k *keeper) attach(c *Conn, r Request) {
	k.mu.Lock()
	if r.Client == "" || len(r.Client) > 64 {
		k.mu.Unlock()
		_ = c.WriteJSON(Message{Error: "a client name is needed"})
		return
	}
	now := time.Now()
	// The same view after a broken connection: its former connection may not
	// have noticed yet.
	for o := range k.viewers {
		if o.client == r.Client {
			delete(k.viewers, o)
			o.conn.Close()
		} else if r.Take && !r.Record && !o.record {
			o.taken = true
			delete(k.viewers, o)
		}
	}
	cl := k.clients[r.Client]
	if cl == nil {
		k.forget()
		cl = &client{}
		k.clients[r.Client] = cl
	}
	cl.used = now
	v := &viewer{conn: c, client: r.Client, visible: r.Visible && !r.Record, moved: now, live: k.log.End(), record: r.Record}
	k.fit(v, r.Size)
	v.size.Cols, v.size.Rows = clamp(r.Cols, r.Rows)
	v.pos = k.log.Start()
	reset := true
	if r.From != nil && *r.From >= v.pos && *r.From <= v.live {
		v.pos, reset = *r.From, false
	}
	v.fresh = reset && !r.Record
	v.ack = v.pos
	k.viewers[v] = struct{}{}
	if !r.Record {
		k.info.EndsAt, k.info.Overdue = nil, false
		k.info.ActiveAt = now.UTC()
	}
	k.resize()
	k.look()
	k.info.Viewers = k.people()
	first := message(Message{Attached: &Attached{From: v.pos, Live: v.live, InputAt: cl.got, Reset: reset, Info: k.info}})
	v.queue = append([]item{{body: first}}, v.queue...)
	if reset {
		if p := k.log.Pre(); p != "" {
			v.queue = slices.Insert(v.queue, 1, item{at: v.pos, body: append([]byte{KRaw}, p...)})
		}
	}
	redraw := reset && k.log.m.alt() && !r.Record
	k.changed()
	k.mu.Unlock()
	k.poke()
	if redraw {
		go k.redraw()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = k.serve(v)
		c.Close()
	}()
	for {
		b, err := c.Read()
		if err != nil {
			break
		}
		k.mu.Lock()
		if _, here := k.viewers[v]; !here {
			k.mu.Unlock()
			break
		}
		switch b[0] {
		case KBytes:
			if at, p, ok := position(b); ok && !v.record {
				k.take(v, at, p)
			}
		case KJSON:
			var m Control
			if json.Unmarshal(b[1:], &m) == nil {
				k.control(v, m)
			}
		}
		k.mu.Unlock()
		k.cond.Broadcast()
	}
	k.mu.Lock()
	if _, here := k.viewers[v]; here {
		delete(k.viewers, v)
		cl.used = time.Now()
		k.resize()
		k.changed()
	}
	k.mu.Unlock()
	k.cond.Broadcast()
	<-done
}

// forget removes the client that was away for the longest time.
func (k *keeper) forget() {
	if len(k.clients) < clients {
		return
	}
	here := map[string]bool{}
	for v := range k.viewers {
		here[v.client] = true
	}
	oldest := ""
	for n, c := range k.clients {
		if !here[n] && (oldest == "" || c.used.Before(k.clients[oldest].used)) {
			oldest = n
		}
	}
	delete(k.clients, oldest)
}

func (k *keeper) control(v *viewer, m Control) {
	if m.Ack != nil && *m.Ack > v.ack && *m.Ack <= v.pos {
		v.ack, v.moved = *m.Ack, time.Now()
	}
	if m.Resize != nil {
		v.size.Cols, v.size.Rows = clamp(m.Resize.Cols, m.Resize.Rows)
	}
	if m.Visible != nil {
		v.visible = *m.Visible
	}
	if m.Size != nil {
		k.fit(v, *m.Size)
	}
	if m.Resize != nil || m.Visible != nil || m.Size != nil {
		if k.resize() {
			k.changed()
		}
	}
}

// resize gives the terminal the largest size that fits into every visible
// window, so that nobody sees a cut or broken screen. A view can ask that its
// own window decides alone, or that it changes nothing and scrolls.
func (k *keeper) resize() bool {
	var s Size
	for v := range k.viewers {
		if !v.visible || v.fit == FitKeep {
			continue
		}
		if v.fit == FitMine {
			s = v.size
			break
		}
		if s.Cols == 0 {
			s = v.size
		}
		s.Cols, s.Rows = min(s.Cols, v.size.Cols), min(s.Rows, v.size.Rows)
	}
	if s.Cols == 0 || s.Cols == k.info.Cols && s.Rows == k.info.Rows {
		return false
	}
	k.info.Cols, k.info.Rows = s.Cols, s.Rows
	k.setSize(s)
	return true
}

func (k *keeper) setSize(s Size) {
	if k.tty != nil && !k.over {
		_ = setSize(k.tty, s)
	}
}

// redraw makes a program on the second screen paint everything again.
func (k *keeper) redraw() {
	time.Sleep(50 * time.Millisecond)
	k.mu.Lock()
	k.setSize(Size{k.info.Cols, k.info.Rows - 1})
	k.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	k.mu.Lock()
	k.setSize(Size{k.info.Cols, k.info.Rows})
	k.mu.Unlock()
}

// ---- care ------------------------------------------------------------------

func (k *keeper) poke() {
	select {
	case k.kick <- struct{}{}:
	default:
	}
}

// look finds out what runs in the foreground and where.
func (k *keeper) look() (changed bool) {
	if k.over || k.tty == nil {
		return false
	}
	busy, name, dir := false, k.info.Program, k.info.Folder
	if k.info.Raised != nil {
		// Its programs belong to root in a unit of their own, behind two other
		// terminals. Only the marks tell what happens there.
		busy, name, dir = k.heed.seen()
	} else if g, err := foreground(k.tty); err == nil && g > 0 {
		if busy = g != k.info.Pid; !busy {
			// Programs in the background count as well.
			if c := firstChild(g); c > 0 {
				busy, g = true, c
			}
		}
		if n := processName(g); n != "" {
			name = strings.TrimPrefix(n, "-")
		}
	}
	if d := processFolder(k.info.Pid); d != "" && k.info.Raised == nil {
		dir = d
	}
	if busy == k.info.Busy && name == k.info.Program && dir == k.info.Folder {
		return false
	}
	k.info.Busy, k.info.Program, k.info.Folder = busy, name, dir
	k.dirty = true
	return true
}

// minder does what depends on time. It wakes up often only while something
// happens and somebody looks.
func (k *keeper) minder() {
	for {
		k.mu.Lock()
		if k.over {
			k.mu.Unlock()
			return
		}
		now := time.Now()
		if k.look() {
			k.changed()
		}
		still := now.Sub(k.lastOut)
		if still >= quiet {
			k.log.Flush()
		}
		if still >= restful && k.dirty {
			_ = k.save()
		}
		more := false
		if still >= restful && !k.rested {
			more = k.log.Rest()
			k.rested = !more
		}
		freed := k.rested && !more
		wait := time.Minute
		switch {
		case more:
			wait = 20 * time.Millisecond
		case !k.rested:
			wait = time.Second
		case k.people() > 0 && now.Sub(k.info.ActiveAt) < restful:
			wait = time.Second
		}
		wait = min(wait, k.duties(now), k.watchful(now))
		k.mu.Unlock()
		if freed && wait > time.Second {
			debug.FreeOSMemory()
		}
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-k.kick:
			t.Stop()
			time.Sleep(100 * time.Millisecond) // the program that was just started appears
		}
	}
}

// duties ends what nobody needs and keeps the socket reachable. It returns
// when it wants to be asked again.
func (k *keeper) duties(now time.Time) time.Duration {
	if _, err := os.Lstat(k.info.Sock); errors.Is(err, os.ErrNotExist) {
		// The folder of the socket was tidied away. Without it the shell would
		// be alive and lost.
		if os.MkdirAll(filepath.Dir(k.info.Sock), 0o700) != nil || k.relisten() != nil {
			k.info.Sock = filepath.Join(k.dir, "sock")
			_ = k.relisten()
		}
		_ = k.save()
	}
	next := k.deadline(now)
	if k.people() > 0 || k.info.Raised != nil {
		return next
	}
	if k.info.EndsAt != nil {
		if k.info.Busy {
			k.info.EndsAt = nil
			k.changed()
		} else if d := k.info.EndsAt.Sub(now); d > 0 {
			next = min(next, d)
		} else {
			go k.end(ByClosing, 3*time.Second)
		}
	}
	if k.keep > 0 {
		if d := k.keep - now.Sub(k.info.ActiveAt); d > 0 {
			next = min(next, d)
		} else if !k.info.Busy {
			go k.end(ByRest, 3*time.Second)
		} else if !k.info.Overdue {
			// A running program is never ended without a warning; here it is
			// never ended at all, only shown.
			k.info.Overdue = true
			k.changed()
		}
	}
	return max(next, 50*time.Millisecond)
}

func (k *keeper) relisten() error {
	old := k.l
	if err := k.listen(); err != nil {
		return err
	}
	if u, ok := old.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false)
	}
	old.Close()
	go k.accept(k.l)
	return nil
}

// end hangs up, as a lost line does. What does not listen is killed after the
// grace, or never if it is negative.
func (k *keeper) end(reason string, grace time.Duration) {
	k.mu.Lock()
	if k.over || k.reason != "" && grace != 0 {
		k.mu.Unlock()
		return
	}
	k.reason = reason
	if k.info.Raised != nil {
		// Nothing there listens to this account. Without its terminal the unit
		// of the shell ends, and systemd ends everything in it.
		tty, pid := k.tty, k.info.Pid
		k.mu.Unlock()
		_ = tty.Close()
		_ = syscall.Kill(-pid, syscall.SIGHUP) // refused once sudo is root
		return
	}
	pid := k.info.Pid
	group, _ := foreground(k.tty)
	k.mu.Unlock()
	hang := func(s syscall.Signal) {
		if group > 0 && group != pid {
			_ = syscall.Kill(-group, s)
		}
		_ = syscall.Kill(-pid, s)
	}
	if grace == 0 {
		hang(syscall.SIGKILL)
		return
	}
	hang(syscall.SIGHUP)
	hang(syscall.SIGCONT)
	if grace < 0 {
		time.AfterFunc(10*time.Second, func() {
			// It went on. If it ends later, then for a reason of its own.
			k.mu.Lock()
			if !k.over && k.reason == reason {
				k.reason = ""
			}
			k.mu.Unlock()
		})
		return
	}
	time.AfterFunc(grace, func() {
		k.mu.Lock()
		over := k.over
		k.mu.Unlock()
		if !over {
			hang(syscall.SIGKILL)
		}
	})
}

func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGHUP:
		return "HUP"
	case syscall.SIGINT:
		return "INT"
	case syscall.SIGKILL:
		return "KILL"
	case syscall.SIGTERM:
		return "TERM"
	case syscall.SIGSEGV:
		return "SEGV"
	}
	return s.String()
}

// ReadInfo reads info.json of a shell.
func ReadInfo(dir string) (Info, error) {
	var i Info
	b, err := os.ReadFile(filepath.Join(dir, "info.json"))
	if err == nil {
		err = json.Unmarshal(b, &i)
	}
	return i, err
}
