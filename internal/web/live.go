package web

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	maxWishes  = 64
	maxSubs    = 256
	pingEvery  = 15 * time.Second
	pingWait   = 10 * time.Second
	sendWait   = 30 * time.Second
	liveBudget = 8 << 20
)

// Priorities of the live channel, most urgent first (chapter 2.5). What the
// browser types is read by its own loop and never waits for output.
const (
	pControl  = iota // answers, ends, pongs
	pTerminal        // raw bytes
	pMessage         // measurements, logs, news
	pLevels
)

type clientFrame struct {
	T       string          `json:"t"`
	ID      uint32          `json:"id"`
	Action  string          `json:"action"`
	Stream  string          `json:"stream"`
	Input   json.RawMessage `json:"input"`
	Confirm core.Confirm    `json:"confirm"`
	Idem    string          `json:"idem"`
	After   *int64          `json:"after"`
	Data    json.RawMessage `json:"data"`
	At      json.RawMessage `json:"at"`
	// Idle marks what the page does by itself. It is no activity (IAM-08).
	Idle bool `json:"idle"`
}

type serverFrame struct {
	T     string          `json:"t"`
	ID    uint32          `json:"id,omitempty"`
	Seq   int64           `json:"seq,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error *fault.Fault    `json:"error,omitempty"`
	At    json.RawMessage `json:"at,omitempty"`
}

type outFrame struct {
	kind websocket.MessageType
	b    []byte
}

type liveConn struct {
	s     *Server
	ws    *websocket.Conn
	ctx   context.Context
	stop  context.CancelFunc
	token string
	meta  core.Meta
	out   [pLevels]chan outFrame
	slots chan struct{}

	mu   sync.Mutex
	subs map[uint32]*rpc.Call
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	if isProgram(r) {
		writeFault(w, fault.New(403, "NOT-FOR-PROGRAMS", "Programs cannot open the live channel.", "Ask for the state again after a while, or follow a job by its number."))
		return
	}
	t := s.token(r)
	if t == "" {
		writeFault(w, fault.SignedOut())
		return
	}
	// The origin was compared by guard. The library compares it again.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(liveBudget)
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	meta := s.meta(r)
	meta.Live, meta.Idle = true, false
	c := &liveConn{s: s, ws: ws, ctx: ctx, stop: stop, token: t, meta: meta, slots: make(chan struct{}, maxWishes), subs: map[uint32]*rpc.Call{}}
	for i := range c.out {
		c.out[i] = make(chan outFrame, 16)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	wg.Go(c.writer)
	wg.Go(c.pinger)
	c.reader(&wg)
}

func (c *liveConn) pinger() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(c.ctx, pingWait)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.stop()
				return
			}
		}
	}
}

func (c *liveConn) writer() {
	defer c.stop()
	for {
		var f outFrame
		select {
		case f = <-c.out[pControl]:
		default:
			select {
			case f = <-c.out[pControl]:
			case f = <-c.out[pTerminal]:
			default:
				select {
				case <-c.ctx.Done():
					return
				case f = <-c.out[pControl]:
				case f = <-c.out[pTerminal]:
				case f = <-c.out[pMessage]:
				}
			}
		}
		ctx, cancel := context.WithTimeout(c.ctx, sendWait)
		err := c.ws.Write(ctx, f.kind, f.b)
		cancel()
		if err != nil {
			return
		}
	}
}

// put waits if the browser is slow. The waiting goes back through Core to the
// source, so that a terminal program slows down instead of filling memory.
func (c *liveConn) put(level int, f outFrame) bool {
	select {
	case c.out[level] <- f:
		return true
	case <-c.ctx.Done():
		return false
	}
}

func (c *liveConn) send(level int, f serverFrame) bool {
	b, err := json.Marshal(f)
	if err != nil {
		return false
	}
	return c.put(level, outFrame{websocket.MessageText, b})
}

func (c *liveConn) reader(wg *sync.WaitGroup) {
	for {
		kind, b, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageBinary {
			if len(b) < 4 {
				continue
			}
			if call := c.sub(binary.BigEndian.Uint32(b)); call != nil {
				_, _ = call.Write(b[4:])
			}
			continue
		}
		if !c.s.limits.allow(c.meta.IP, 1) {
			c.send(pControl, serverFrame{T: "result", Error: tooMany()})
			time.Sleep(100 * time.Millisecond)
		}
		var f clientFrame
		if json.Unmarshal(b, &f) != nil {
			_ = c.ws.Close(websocket.StatusUnsupportedData, "unreadable frame")
			return
		}
		switch f.T {
		case "ping":
			c.send(pControl, serverFrame{T: "pong", At: f.At})
		case "wish":
			select {
			case c.slots <- struct{}{}:
				wg.Go(func() { defer func() { <-c.slots }(); c.wish(f) })
			default:
				c.send(pControl, serverFrame{T: "result", ID: f.ID, Error: tooMany()})
			}
		case "sub":
			c.subscribe(wg, f)
		case "in":
			if call := c.sub(f.ID); call != nil {
				_ = call.Send(f.Data)
			}
		case "unsub":
			if call := c.sub(f.ID); call != nil {
				call.Close()
			}
		}
	}
}

func (c *liveConn) sub(id uint32) *rpc.Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.subs[id]
}

func (c *liveConn) wish(f clientFrame) {
	meta := c.meta
	meta.Idle = f.Idle
	out, err := c.s.ask(c.ctx, core.Wish{Token: c.token, Action: f.Action, Input: f.Input, Confirm: f.Confirm, Idem: f.Idem, Meta: meta})
	if err == nil && (out.Session != nil || out.Clear) {
		// A cookie can only travel with an ordinary answer.
		err = fault.New(400, "USE-HTTP", "This step has to be sent as an ordinary request.", "Reload the page and try again.")
	}
	if err != nil {
		c.send(pControl, serverFrame{T: "result", ID: f.ID, Error: fault.From(err)})
		return
	}
	if out.Data == nil {
		out.Data = json.RawMessage("null")
	}
	c.send(pControl, serverFrame{T: "result", ID: f.ID, Data: out.Data})
}

func (c *liveConn) subscribe(wg *sync.WaitGroup, f clientFrame) {
	c.mu.Lock()
	_, dup := c.subs[f.ID]
	n := len(c.subs)
	c.mu.Unlock()
	if dup || n >= maxSubs {
		c.send(pControl, serverFrame{T: "end", ID: f.ID, Error: tooMany()})
		return
	}
	meta := c.meta
	meta.Idle = f.Idle
	call, err := c.s.openStream(c.ctx, core.Wish{Token: c.token, Action: f.Stream, Input: f.Input, After: f.After, Meta: meta})
	if err != nil {
		c.send(pControl, serverFrame{T: "end", ID: f.ID, Error: fault.From(err)})
		return
	}
	c.mu.Lock()
	c.subs[f.ID] = call
	c.mu.Unlock()
	wg.Go(func() {
		err := c.forward(f.ID, call)
		call.Close()
		if err == rpc.ErrLost { //nolint:errorlint // this very one; a part behind Core has the same code
			err = fault.CoreAway()
		}
		c.mu.Lock()
		delete(c.subs, f.ID)
		c.mu.Unlock()
		end := serverFrame{T: "end", ID: f.ID}
		// net.ErrClosed: this side closed it, because the browser wanted no more.
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			end.Error = fault.From(c.s.coreErr(c.ctx, err))
		}
		// The end follows the last output on the same level, never before it.
		c.send(pMessage, end)
		if end.Error != nil {
			switch end.Error.Code {
			case "SIGNED-OUT":
				c.send(pControl, serverFrame{T: "signedOut"})
			case "LOCKED":
				c.send(pControl, serverFrame{T: "locked"})
			}
		}
	})
}

func (c *liveConn) forward(id uint32, call *rpc.Call) error {
	var n int64
	for {
		f, err := call.Recv()
		if err != nil {
			return err
		}
		if f.Data != nil {
			b := make([]byte, 4+len(f.Data))
			binary.BigEndian.PutUint32(b, id)
			copy(b[4:], f.Data)
			if !c.put(pTerminal, outFrame{websocket.MessageBinary, b}) {
				return c.ctx.Err()
			}
			continue
		}
		var own struct {
			Seq int64 `json:"seq"`
			Gap bool  `json:"gap"`
		}
		_ = json.Unmarshal(f.Message, &own) // messages that are no objects have neither
		if own.Gap {
			if !c.send(pMessage, serverFrame{T: "gap", ID: id}) {
				return c.ctx.Err()
			}
			continue
		}
		if n++; own.Seq != 0 {
			n = own.Seq
		}
		if !c.send(pMessage, serverFrame{T: "msg", ID: id, Seq: n, Data: f.Message}) {
			return c.ctx.Err()
		}
	}
}
